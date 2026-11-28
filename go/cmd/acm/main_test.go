package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "acm-e2e-")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "acm")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type base struct {
	db  string
	env []string
}

// newBase prepares a clean base with the real init.sh, as the bash suite does.
func newBase(t *testing.T) *base {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "proyecto")
	env := append(os.Environ(),
		"XDG_CONFIG_HOME="+filepath.Join(root, "config"),
		"XDG_STATE_HOME="+filepath.Join(root, "state"),
		"ACM_HOME="+home,
		"ACM_ALIAS=mem-test",
		"OPENCODE_SESSION_ID=aif-session",
	)
	initPath, err := filepath.Abs("../../../init.sh")
	if err != nil {
		t.Fatalf("resolve init.sh: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "bash", initPath)
	command.Env = env
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("init.sh: %v\n%s", err, output)
	}
	return &base{db: filepath.Join(home, ".agent-memory", "memory.db"), env: env}
}

// run executes the binary and returns stdout, stderr and the exit code.
func (b *base) run(t *testing.T, stdin string, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, binary, args...)
	command.Env = b.env
	command.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("run %v: %v\n%s", args, err, stderr.String())
		}
		code = exit.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

func (b *base) aif(t *testing.T, request string) (map[string]any, int) {
	t.Helper()
	stdout, stderr, code := b.run(t, request, "aif")
	var response map[string]any
	if err := json.Unmarshal([]byte(stdout), &response); err != nil {
		t.Fatalf("aif answer is not JSON: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	return response, code
}

func (b *base) count(t *testing.T, query string) int {
	t.Helper()
	output, err := exec.Command("sqlite3", b.db, query).Output()
	if err != nil {
		t.Fatalf("sqlite3 %q: %v", query, err)
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(output)))
	if err != nil {
		t.Fatalf("count %q: %v", output, err)
	}
	return count
}

func TestVersion(t *testing.T) {
	base := newBase(t)
	stdout, _, code := base.run(t, "", "--version")
	if code != 0 || stdout != "acm "+version+" ("+commit+")\n" {
		t.Errorf("--version: code=%d stdout=%q", code, stdout)
	}
}

func TestStartHelp(t *testing.T) {
	base := newBase(t)
	stdout, stderr, code := base.run(t, "", "start", "--help")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "--session") {
		t.Errorf("start --help: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestStartClosedSessionNamesTheFlag(t *testing.T) {
	base := newBase(t)
	if _, stderr, code := base.run(t, "", "start", "--session", "closed-start"); code != 0 {
		t.Fatalf("start: code=%d stderr=%s", code, stderr)
	}
	if _, code := base.aif(t,
		`{"aif":"0.2","operation":"close","input":{"session":"closed-start","summary":"ciclo cerrado"}}`); code != 0 {
		t.Fatalf("close: code=%d", code)
	}
	// La identidad se hereda de OPENCODE_SESSION_ID: el mensaje debe nombrar el flag.
	base.env = append(withoutEnv(base.env, "OPENCODE_SESSION_ID"), "OPENCODE_SESSION_ID=closed-start")
	response, code := base.aif(t,
		`{"aif":"0.2","operation":"checkpoint","input":{"state":"x","next_steps":"y"}}`)
	if code != 4 || response["result"] != "denied" {
		t.Fatalf("checkpoint on closed session: code=%d response=%v", code, response)
	}
	if reason, _ := response["reason"].(string); !strings.Contains(reason, "--session") {
		t.Errorf("el mensaje no nombra el flag: %q", reason)
	}
}

func TestStartMarkdown(t *testing.T) {
	base := newBase(t)
	stdout, stderr, code := base.run(t, "", "start", "--session", "start-a", "--goal", "migrar")
	if code != 0 {
		t.Fatalf("start: code=%d stderr=%s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "Sesión iniciada.\n\nObjetivo: migrar\n") {
		t.Errorf("first start:\n%s", stdout)
	}
	restored, _, code := base.run(t, "", "start", "--session", "start-a")
	if code != 0 || !strings.HasPrefix(restored, "Sesión restaurada.") {
		t.Errorf("restored start: code=%d\n%s", code, restored)
	}
	if got := base.count(t, "SELECT count(*) FROM sessions WHERE id='start-a'"); got != 1 {
		t.Errorf("session rows: got %d, want 1", got)
	}
}

func TestDiscovery(t *testing.T) {
	base := newBase(t)
	response, code := base.aif(t, `{"aif":"0.2"}`)
	if code != 0 {
		t.Fatalf("discovery exit: %d", code)
	}
	operations, ok := response["operations"].([]any)
	if !ok || len(operations) == 0 {
		t.Fatalf("discovery operations: %v", response["operations"])
	}
	if _, hasResult := response["result"]; hasResult {
		t.Errorf("discovery must not carry result: %v", response)
	}
	ids := map[string]bool{}
	for _, entry := range operations {
		info := entry.(map[string]any)
		ids[info["id"].(string)] = true
	}
	for _, want := range []string{"decision", "learning", "discovery", "bugfix",
		"pattern", "architecture", "preference", "recall", "checkpoint", "close",
		"inspect", "correct", "deactivate"} {
		if !ids[want] {
			t.Errorf("discovery misses operation %q: %v", want, ids)
		}
	}
}

func TestInputNeeded(t *testing.T) {
	base := newBase(t)
	response, code := base.aif(t,
		`{"aif":"0.2","operation":"learning","input":{"title":"Solo el título"}}`)
	if code != 2 || response["result"] != "input_needed" {
		t.Fatalf("input_needed: code=%d response=%v", code, response)
	}
	missing, _ := response["missing"].([]any)
	found := false
	for _, entry := range missing {
		if entry == "body" {
			found = true
		}
	}
	if !found {
		t.Errorf("missing body: %v", response["missing"])
	}
}

func TestInvalid(t *testing.T) {
	base := newBase(t)
	response, code := base.aif(t,
		`{"aif":"0.2","operation":"learning","input":{"title":"T","body":"B","confidence":"quizá"}}`)
	if code != 2 || response["result"] != "invalid" {
		t.Fatalf("invalid: code=%d response=%v", code, response)
	}
	invalid, ok := response["invalid"].(map[string]any)
	if !ok || invalid["confidence"] == nil {
		t.Errorf("invalid confidence: %v", response["invalid"])
	}
}

func TestExecutedAndConsolidated(t *testing.T) {
	base := newBase(t)
	if _, stderr, code := base.run(t, "", "start", "--session", "aif-exec"); code != 0 {
		t.Fatalf("start: code=%d stderr=%s", code, stderr)
	}
	request := `{"aif":"0.2","operation":"learning","input":{` +
		`"session":"aif-exec","title":"El parser exige UTC",` +
		`"body":"Las fechas sin zona se leen como UTC."}}`
	response, code := base.aif(t, request)
	if code != 0 || response["result"] != "executed" {
		t.Fatalf("executed: code=%d response=%v", code, response)
	}
	outcome := response["outcome"].(map[string]any)
	if outcome["result"] != "created" || outcome["session"] != "aif-exec" {
		t.Errorf("created outcome: %v", outcome)
	}
	response, code = base.aif(t, request)
	if code != 0 || response["result"] != "executed" {
		t.Fatalf("consolidated: code=%d response=%v", code, response)
	}
	if result := response["outcome"].(map[string]any)["result"]; result != "consolidated" {
		t.Errorf("consolidated outcome: %v", result)
	}
	if got := base.count(t, "SELECT count(*) FROM observations"); got != 1 {
		t.Errorf("observation rows: got %d, want 1", got)
	}
}

func TestRecordingAfterCloseIsAllowed(t *testing.T) {
	base := newBase(t)
	if _, stderr, code := base.run(t, "", "start", "--session", "aif-closed"); code != 0 {
		t.Fatalf("start: code=%d stderr=%s", code, stderr)
	}
	closed, code := base.aif(t,
		`{"aif":"0.2","operation":"close","input":{"session":"aif-closed","summary":"ciclo cerrado"}}`)
	if code != 0 || closed["result"] != "executed" {
		t.Fatalf("close: code=%d response=%v", code, closed)
	}
	response, code := base.aif(t,
		`{"aif":"0.2","operation":"learning","input":{"session":"aif-closed","title":"T","body":"B"}}`)
	if code != 0 || response["result"] != "executed" {
		t.Fatalf("recording after close: code=%d response=%v", code, response)
	}
	outcome := response["outcome"].(map[string]any)
	if outcome["result"] != "created" || outcome["session"] != "aif-closed" {
		t.Errorf("created outcome: %v", outcome)
	}
	// The closed session is provenance: the row stays linked to it.
	query := "SELECT count(*) FROM observations WHERE title='T' AND session_id='aif-closed'"
	if got := base.count(t, query); got != 1 {
		t.Errorf("observation linked to closed session: got %d, want 1", got)
	}
}

func TestMissingSessionFailsWithUsage(t *testing.T) {
	base := newBase(t)
	base.env = withoutEnv(base.env, "OPENCODE_SESSION_ID")
	response, code := base.aif(t,
		`{"aif":"0.2","operation":"learning","input":{"title":"T","body":"B"}}`)
	if code != 1 || response["result"] != "failed" {
		t.Fatalf("missing session: code=%d response=%v", code, response)
	}
	if response["code"] != "E_USAGE" {
		t.Errorf("missing session code: %v", response["code"])
	}
}

func (b *base) doctor(t *testing.T) (map[string]any, int) {
	t.Helper()
	stdout, stderr, code := b.run(t, "", "doctor", "--json")
	var response struct {
		OK      bool           `json:"ok"`
		Command string         `json:"command"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &response); err != nil {
		t.Fatalf("doctor answer is not JSON: %v\nstdout: %s\nstderr: %s",
			err, stdout, stderr)
	}
	if !response.OK || response.Command != "doctor" {
		t.Fatalf("doctor envelope: %+v", response)
	}
	return response.Data, code
}

func TestDoctorHealthy(t *testing.T) {
	base := newBase(t)
	if _, stderr, code := base.run(t, "", "start", "--session", "doctor-open",
		"--goal", "revisar la base"); code != 0 {
		t.Fatalf("start: code=%d stderr=%s", code, stderr)
	}
	data, code := base.doctor(t)
	if code != 0 {
		t.Fatalf("doctor: code=%d data=%v", code, data)
	}
	if data["healthy"] != true || data["accessible"] != true {
		t.Errorf("healthy report: %v", data)
	}
	if data["integrity"] != "ok" || data["foreign_keys"] != "ok" {
		t.Errorf("integrity: %v", data)
	}
	schema := data["schema"].(map[string]any)
	if schema["compatible"] != true || schema["version"] != "1" {
		t.Errorf("schema: %+v", schema)
	}
	stats := data["statistics"].(map[string]any)
	if stats["available"] != true || stats["sessions"] != float64(1) {
		t.Errorf("statistics: %+v", stats)
	}
	sessions := data["open_sessions"].([]any)
	if len(sessions) != 1 {
		t.Fatalf("open sessions: %v", sessions)
	}
	if sessions[0].(map[string]any)["id"] != "doctor-open" {
		t.Errorf("open session: %v", sessions[0])
	}
	if incidents := data["incidents"].([]any); len(incidents) != 0 {
		t.Errorf("open session must not be an incident: %v", incidents)
	}

	stdout, stderr, code := base.run(t, "", "doctor")
	if code != 0 {
		t.Fatalf("doctor text: code=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{"Acceso: ok (solo lectura)", "Integridad: ok",
		"Sesiones abiertas: 1", "Incidencias: ninguna", "Estado: sano"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("doctor text misses %q:\n%s", want, stdout)
		}
	}
}

func TestDoctorMissingDatabaseDoesNotCreate(t *testing.T) {
	base := newBase(t)
	if err := os.Remove(base.db); err != nil {
		t.Fatalf("remove db: %v", err)
	}
	data, code := base.doctor(t)
	if code != 4 {
		t.Fatalf("missing database: code=%d data=%v", code, data)
	}
	if data["accessible"] != false || data["healthy"] != false {
		t.Errorf("missing database report: %v", data)
	}
	incidents := data["incidents"].([]any)
	if len(incidents) != 1 ||
		incidents[0].(map[string]any)["code"] != "database_missing" {
		t.Errorf("missing database incidents: %v", incidents)
	}
	if _, err := os.Stat(base.db); !os.IsNotExist(err) {
		t.Errorf("doctor created the database: %v", err)
	}
}

func TestDoctorCorruptDatabase(t *testing.T) {
	base := newBase(t)
	original := []byte("this is not a SQLite database")
	if err := os.WriteFile(base.db, original, 0o644); err != nil {
		t.Fatalf("corrupt db: %v", err)
	}
	data, code := base.doctor(t)
	if code != 4 {
		t.Fatalf("corrupt database: code=%d data=%v", code, data)
	}
	incidents := data["incidents"].([]any)
	if len(incidents) == 0 {
		t.Errorf("corrupt database without incidents: %v", data)
	}
	after, err := os.ReadFile(base.db)
	if err != nil || !bytes.Equal(after, original) {
		t.Errorf("doctor modified the database: err=%v got=%q", err, after)
	}
}

func TestDoctorIncompatibleSchema(t *testing.T) {
	base := newBase(t)
	if output, err := exec.Command("sqlite3", base.db,
		"DROP TABLE preferences;").CombinedOutput(); err != nil {
		t.Fatalf("drop table: %v\n%s", err, output)
	}
	data, code := base.doctor(t)
	if code != 4 {
		t.Fatalf("incompatible schema: code=%d data=%v", code, data)
	}
	schema := data["schema"].(map[string]any)
	if schema["compatible"] != false {
		t.Errorf("schema compatible: %+v", schema)
	}
	stats := data["statistics"].(map[string]any)
	if stats["available"] != false {
		t.Errorf("statistics available: %+v", stats)
	}
	found := false
	for _, entry := range data["incidents"].([]any) {
		incident := entry.(map[string]any)
		if incident["code"] == "schema_missing_table" &&
			strings.Contains(incident["message"].(string), "preferences") {
			found = true
		}
	}
	if !found {
		t.Errorf("missing preferences incident: %v", data["incidents"])
	}
}

func TestDoctorUsage(t *testing.T) {
	base := newBase(t)
	for _, args := range [][]string{{"doctor", "--unknown"}, {"doctor", "extra"}} {
		if _, stderr, code := base.run(t, "", args...); code != 2 {
			t.Errorf("%v: code=%d stderr=%s", args, code, stderr)
		}
	}
}

func withoutEnv(env []string, name string) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		if !strings.HasPrefix(entry, name+"=") {
			kept = append(kept, entry)
		}
	}
	return kept
}
