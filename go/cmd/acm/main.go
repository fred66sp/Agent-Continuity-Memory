// Command acm is the ACM memory CLI: it opens or restores a session with its
// continuity Markdown, serves the AIF 0.2 operations over a local SQLite
// database and diagnoses that database without modifying it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/fred66sp/agent-continuity-memory/internal/aifops"
	"github.com/fred66sp/agent-continuity-memory/internal/memory"
	interaction "github.com/fred66sp/agent-interaction-forms"
)

// version carries the module version; the ldflags -X at deploy time add the
// source commit so `acm --version` traces the exact build.
var (
	version = "0.2.0"
	commit  = "dev"
)

const usageText = `acm — memoria de continuidad sobre SQLite

Uso:
  acm start [--goal G] [--session S]   abre o restaura la sesión y muestra el contexto
  acm aif                              sirve una petición AIF 0.2 por la entrada estándar
  acm doctor [--json]                  diagnostica la memoria sin modificarla
  acm --version                        muestra la versión

Identidad: --session o OPENCODE_SESSION_ID. Base: ACM_HOME/.agent-memory/memory.db
(o el directorio actual). Agente: ACM_AGENT_ID (opencode).
doctor sale 0 si no hay incidencias y 4 si las hay; nunca crea ni repara la base.
`

// startExitCodes is the code the old adapter gave each contract error. It is
// kept so a consumer of `acm start` keeps its exit-code switch.
var startExitCodes = map[string]int{
	"E_USAGE": 2, "E_VALIDATION": 2, "E_NOT_FOUND": 3, "E_STALE_SESSION": 3,
	"E_DENIED": 4, "E_CONFLICT": 5, "E_CONSTRAINT": 6, "E_BUSY": 7,
	"E_TIMEOUT": 7, "E_UNSUPPORTED": 8, "E_LIMIT": 8, "E_INTERNAL": 9,
	"E_COMMIT_UNKNOWN": 10,
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// run is the whole CLI, testable without launching the process.
func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer,
	getenv func(string) string) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	switch args[0] {
	case "--version", "-version", "version":
		fmt.Fprintf(stdout, "acm %s (%s)\n", version, commit)
		return 0
	case "--help", "-h", "-help", "help":
		fmt.Fprint(stdout, usageText)
		return 0
	case "start":
		return runStart(ctx, args[1:], stdout, stderr, getenv)
	case "aif":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "acm aif: no admite argumentos\n")
			return 2
		}
		return runAIF(ctx, stdin, stdout, stderr, getenv)
	case "doctor":
		return runDoctor(ctx, args[1:], stdout, stderr, getenv)
	default:
		fmt.Fprintf(stderr, "acm: comando desconocido %q\n", args[0])
		fmt.Fprint(stderr, usageText)
		return 2
	}
}

func newStore(getenv func(string) string) *memory.Store {
	return memory.New(getenv("ACM_ALIAS"), getenv("ACM_AGENT_ID"), getenv)
}

func runStart(ctx context.Context, args []string, stdout, stderr io.Writer,
	getenv func(string) string) int {
	flags := flag.NewFlagSet("start", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	goal := flags.String("goal", "", "objetivo de la sesión")
	session := flags.String("session", "", "identificador de sesión")
	if err := flags.Parse(args); err != nil {
		// -h/--help no es un uso inválido: la ayuda de start es su propia salida.
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, "Uso: acm start [--goal G] [--session S]")
			flags.SetOutput(stdout)
			flags.PrintDefaults()
			return 0
		}
		return startFailure(stdout, &memory.Error{Code: "E_USAGE", Message: err.Error()})
	}
	if flags.NArg() > 0 {
		return startFailure(stdout, &memory.Error{
			Code: "E_USAGE", Message: "start no admite argumentos posicionales"})
	}
	store := newStore(getenv)
	resolved, err := store.ResolveSession(*session)
	if err != nil {
		return startFailure(stdout, err)
	}
	markdown, err := store.Start(ctx, resolved, *goal)
	if err != nil {
		return startFailure(stdout, err)
	}
	fmt.Fprintln(stdout, markdown)
	return 0
}

// startFailure answers the JSON envelope the Python adapter printed and maps
// its code to the same exit code.
func startFailure(stdout io.Writer, err error) int {
	code := "E_INTERNAL"
	var contract *memory.Error
	if errors.As(err, &contract) {
		code = contract.Code
	}
	_ = writeJSON(stdout, struct {
		OK      bool   `json:"ok"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}{false, code, err.Error()})
	exit, ok := startExitCodes[code]
	if !ok {
		return 1
	}
	return exit
}

// runAIF reads one request, answers one object and returns the exit code the
// AIF CLI profile fixes for its result.
func runAIF(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer,
	getenv func(string) string) int {
	raw, err := io.ReadAll(io.LimitReader(stdin, interaction.MaxInputBytes+1))
	if err != nil {
		return writeAIF(stdout, stderr, &interaction.Response{
			AIF: interaction.Version, Result: interaction.ResultFailed,
			Message: "no se pudo leer la petición", Code: "stdin_unavailable",
		})
	}
	return writeAIF(stdout, stderr, aifops.New(ctx, newStore(getenv)).Handle(raw))
}

func writeAIF(stdout, stderr io.Writer, response *interaction.Response) int {
	if err := writeJSON(stdout, response); err != nil {
		if errors.Is(err, syscall.EPIPE) {
			return 0
		}
		fmt.Fprintf(stderr, "acm: no se pudo escribir la respuesta: %v\n", err)
		return 1
	}
	return exitCodeOf(response)
}

func exitCodeOf(response *interaction.Response) int {
	if response.Discovery != nil {
		return 0
	}
	switch response.Result {
	case interaction.ResultExecuted:
		return 0
	case interaction.ResultInputNeeded, interaction.ResultInvalid:
		return 2
	case interaction.ResultDenied:
		return 4
	case interaction.ResultFailed:
		return 1
	default:
		return 3
	}
}

// runDoctor renders the read-only diagnosis. Incidents are data, not a failed
// command, so the JSON envelope stays ok:true and the exit code carries the
// verdict: 0 healthy, 4 with incidents.
func runDoctor(ctx context.Context, args []string, stdout, stderr io.Writer,
	getenv func(string) string) int {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "salida JSON")
	if err := flags.Parse(args); err != nil {
		fmt.Fprintf(stderr, "acm doctor: %v\n", err)
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "acm doctor: no admite argumentos posicionales\n")
		return 2
	}
	report := memory.Doctor(ctx, getenv)
	if *asJSON {
		err := writeJSON(stdout, struct {
			OK      bool                `json:"ok"`
			Command string              `json:"command"`
			Data    memory.DoctorReport `json:"data"`
		}{true, "doctor", report})
		if err != nil {
			if errors.Is(err, syscall.EPIPE) {
				return 0
			}
			fmt.Fprintf(stderr, "acm: no se pudo escribir la respuesta: %v\n", err)
			return 1
		}
	} else {
		printDoctor(stdout, report)
	}
	if ctx.Err() != nil {
		return 3
	}
	if !report.Healthy {
		return 4
	}
	return 0
}

// printDoctor renders the same typed report as stable, ordered text.
func printDoctor(w io.Writer, report memory.DoctorReport) {
	fmt.Fprintf(w, "Base: %s\n", report.Path)
	switch report.Access {
	case "ok":
		fmt.Fprintln(w, "Acceso: ok (solo lectura)")
	case "missing":
		fmt.Fprintln(w, "Acceso: no existe la base")
	case "not_a_file":
		fmt.Fprintln(w, "Acceso: el camino no es un fichero")
	default:
		fmt.Fprintln(w, "Acceso: no se pudo abrir la base")
	}
	fmt.Fprintf(w, "Integridad: %s\n", doctorStatus(report.Integrity,
		"ok (quick_check)", "fallida", "no comprobada"))
	if report.Schema.Compatible {
		if report.Schema.Version == "" {
			fmt.Fprintln(w, "Esquema: compatible")
		} else {
			fmt.Fprintf(w, "Esquema: compatible (schema_version %s)\n",
				report.Schema.Version)
		}
	} else if report.Accessible {
		if report.Schema.Version == "" {
			fmt.Fprintln(w, "Esquema: incompatible")
		} else {
			fmt.Fprintf(w, "Esquema: incompatible (schema_version %s)\n",
				report.Schema.Version)
		}
	} else {
		fmt.Fprintln(w, "Esquema: no comprobado")
	}
	fmt.Fprintf(w, "Integridad referencial: %s\n", doctorStatus(report.ForeignKeys,
		"ok", "con violaciones", "no comprobada"))
	if report.Statistics.Available {
		fmt.Fprintf(w, "Entidades: sesiones=%d observaciones=%d checkpoints=%d preferencias=%d\n",
			report.Statistics.Sessions, report.Statistics.Observations,
			report.Statistics.Checkpoints, report.Statistics.Preferences)
	} else if report.Accessible {
		fmt.Fprintf(w, "Entidades: sesiones=%d observaciones=%d checkpoints=%d preferencias=%d (parcial)\n",
			report.Statistics.Sessions, report.Statistics.Observations,
			report.Statistics.Checkpoints, report.Statistics.Preferences)
	} else {
		fmt.Fprintln(w, "Entidades: no disponible")
	}
	fmt.Fprintf(w, "Sesiones abiertas: %d\n", len(report.OpenSessions))
	for _, session := range report.OpenSessions {
		fmt.Fprintf(w, "  - %s (%s) %s", session.ID, session.AgentID, session.StartedAt)
		if session.Goal != "" {
			fmt.Fprintf(w, ": %s", session.Goal)
		}
		fmt.Fprintln(w)
	}
	if len(report.Incidents) == 0 {
		fmt.Fprintln(w, "Incidencias: ninguna")
	} else {
		fmt.Fprintf(w, "Incidencias: %d\n", len(report.Incidents))
		for _, incident := range report.Incidents {
			fmt.Fprintf(w, "  - %s: %s", incident.Code, incident.Message)
			if len(incident.Details) > 0 {
				fmt.Fprintf(w, " (%s)", strings.Join(incident.Details, "; "))
			}
			fmt.Fprintln(w)
		}
	}
	if report.Healthy {
		fmt.Fprintln(w, "Estado: sano")
	} else {
		fmt.Fprintln(w, "Estado: con incidencias")
	}
}

func doctorStatus(value, ok, bad, skipped string) string {
	switch value {
	case "ok":
		return ok
	case "skipped":
		return skipped
	case "unavailable":
		return "no disponible"
	default:
		return bad
	}
}

// writeJSON writes one compact JSON document with the same escaping Python's
// json.dumps(ensure_ascii=False) uses for the members it controls.
func writeJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}
