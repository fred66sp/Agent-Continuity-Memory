package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

var uuidPattern = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestUUIDv7Shape(t *testing.T) {
	moment := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	first := newID(moment)
	second := newID(moment.Add(time.Millisecond))
	for name, id := range map[string]string{"first": first, "second": second} {
		if !uuidPattern.MatchString(id) {
			t.Errorf("%s id %q is not a UUIDv7", name, id)
		}
	}
	if first >= second {
		t.Errorf("UUIDv7 does not sort by time: %q >= %q", first, second)
	}
}

// tempStore prepares a clean base with the real init.sh and returns the store
// over it, as tests/run-tests.sh does.
func tempStore(t *testing.T) *Store {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("ACM_HOME", filepath.Join(root, "proyecto"))
	t.Setenv("ACM_ALIAS", "mem-test")
	initPath, err := filepath.Abs("../../../init.sh")
	if err != nil {
		t.Fatalf("resolve init.sh: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "bash", initPath)
	command.Env = os.Environ()
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("init.sh: %v\n%s", err, output)
	}
	return New("mem-test", "go-test", nil)
}

func tableRows(t *testing.T, store *Store, table string, wheres ...string) []Row {
	t.Helper()
	rows, err := store.rows(context.Background(), table, wheres, "", 1000)
	if err != nil {
		t.Fatalf("find %s %v: %v", table, wheres, err)
	}
	return rows
}

func errorCode(t *testing.T, err error) string {
	t.Helper()
	var contract *Error
	if !errors.As(err, &contract) {
		t.Fatalf("want a contract error, got %v", err)
	}
	return contract.Code
}

func TestStartOpensAndRestores(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()

	markdown, err := store.Start(ctx, "suite-a", "")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if !strings.HasPrefix(markdown, "Sesión iniciada.") {
		t.Errorf("first start:\n%s", markdown)
	}
	if strings.Contains(markdown, "Objetivo:") {
		t.Errorf("default goal must not be shown:\n%s", markdown)
	}
	restored, err := store.Start(ctx, "suite-a", "otro")
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !strings.HasPrefix(restored, "Sesión restaurada.") {
		t.Errorf("second start:\n%s", restored)
	}
	if rows := tableRows(t, store, "sessions"); len(rows) != 1 {
		t.Errorf("sessions: got %d, want 1", len(rows))
	}

	withGoal, err := store.Start(ctx, "suite-b", "migrar el parser")
	if err != nil {
		t.Fatalf("start with goal: %v", err)
	}
	if !strings.Contains(withGoal, "Objetivo: migrar el parser") {
		t.Errorf("goal missing:\n%s", withGoal)
	}
}

func TestObservationDedupAndConsolidation(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	observation := Observation{
		Title: "El parser exige UTC", Body: "Las fechas sin zona se leen como UTC.",
		Topic: "parser/fechas",
	}
	if result, err := store.RecordObservation(ctx, "suite-a", "learning", observation); err != nil || result != "created" {
		t.Fatalf("first capture: result=%q err=%v", result, err)
	}
	observation.Title = "  El parser exige UTC  "
	observation.Body = "Las  fechas sin zona se leen como UTC."
	if result, err := store.RecordObservation(ctx, "suite-a", "learning", observation); err != nil || result != "consolidated" {
		t.Fatalf("second capture: result=%q err=%v", result, err)
	}
	rows := tableRows(t, store, "observations")
	if len(rows) != 1 {
		t.Fatalf("observations: got %d, want 1", len(rows))
	}
	if count := rows[0].Values()["duplicate_count"]; count != "2" {
		t.Errorf("duplicate_count: got %q, want 2", count)
	}
}

func TestPreferenceSupersession(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if result, _ := store.SetPreference(ctx, "suite-a", "tools/editor", "vim", "", "human"); result != "created" {
		t.Fatalf("first preference: %q", result)
	}
	if result, _ := store.SetPreference(ctx, "suite-a", "tools/editor", "vim", "", "human"); result != "existing" {
		t.Fatalf("repeated preference: %q", result)
	}
	if result, err := store.SetPreference(ctx, "suite-a", "tools/editor", "helix", "", "human"); err != nil || result != "created" {
		t.Fatalf("second value: result=%q err=%v", result, err)
	}
	active := tableRows(t, store, "preferences", "pref_key=tools/editor", "status=active")
	if len(active) != 1 || active[0].Values()["value"] != "helix" {
		t.Fatalf("active preference: %v", active)
	}
	if superseded := tableRows(t, store, "preferences", "pref_key=tools/editor", "status=superseded"); len(superseded) != 1 {
		t.Errorf("superseded rows: got %d, want 1", len(superseded))
	}
	if total := tableRows(t, store, "preferences"); len(total) != 2 {
		t.Errorf("total preferences: got %d, want 2", len(total))
	}
}

func TestCheckpointSupersessionAndClose(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", "cerrar el ciclo"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if result, _, err := store.WriteCheckpoint(ctx, "suite-a", "estado uno", "paso uno", "", ""); err != nil || result != "created" {
		t.Fatalf("first checkpoint: result=%q err=%v", result, err)
	}
	if result, _, err := store.WriteCheckpoint(ctx, "suite-a", "estado uno", "paso uno", "", ""); err != nil || result != "existing" {
		t.Fatalf("duplicate checkpoint: result=%q err=%v", result, err)
	}
	if result, _, err := store.WriteCheckpoint(ctx, "suite-a", "estado dos", "paso dos", "", ""); err != nil || result != "created" {
		t.Fatalf("second checkpoint: result=%q err=%v", result, err)
	}
	if active := tableRows(t, store, "checkpoints", "status=active"); len(active) != 1 {
		t.Errorf("active checkpoints: got %d, want 1", len(active))
	}
	if superseded := tableRows(t, store, "checkpoints", "status=superseded"); len(superseded) != 1 {
		t.Errorf("superseded checkpoints: got %d, want 1", len(superseded))
	}

	endedAt, checkpointID, err := store.CloseSession(ctx, "suite-a", "ciclo cerrado", "", "", "", "")
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if endedAt == "" || checkpointID == "" {
		t.Fatalf("close answer: ended_at=%q checkpoint=%q", endedAt, checkpointID)
	}
	if _, err := store.OpenSession(ctx, "suite-a"); errorCode(t, err) != codeConstraint {
		t.Fatalf("closed session must be refused, got %v", err)
	}
	if _, err := store.Start(ctx, "suite-a", ""); errorCode(t, err) != codeConstraint {
		t.Fatalf("start on a closed session must be refused, got %v", err)
	}
	sessions := tableRows(t, store, "sessions")
	if status := sessions[0].Values()["status"]; status != "closed" {
		t.Errorf("session status: got %q, want closed", status)
	}
}

// The session link is provenance: a record written after the close keeps the
// session, and a missing session is still refused.
func TestRecordAfterCloseKeepsClosedSession(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-c", "conservar tras cerrar"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, _, err := store.CloseSession(ctx, "suite-c", "cerrada", "", "", "", ""); err != nil {
		t.Fatalf("close: %v", err)
	}

	result, err := store.RecordObservation(ctx, "suite-c", "learning", Observation{
		Title: "post-cierre", Body: "Se conserva vinculado a la sesión cerrada.",
	})
	if err != nil || result != "created" {
		t.Fatalf("record after close: result=%q err=%v", result, err)
	}
	rows := tableRows(t, store, "observations", "session_id=suite-c")
	if len(rows) != 1 || rows[0].Values()["title"] != "post-cierre" {
		t.Errorf("observed rows: %v", rows)
	}
	if result, err := store.SetPreference(ctx, "suite-c", "docs/cierre", "vincular",
		"", "agent"); err != nil || result != "created" {
		t.Errorf("preference after close: result=%q err=%v", result, err)
	}
	if _, err := store.RecordObservation(ctx, "sesion-inexistente", "learning", Observation{
		Title: "x", Body: "y",
	}); errorCode(t, err) != codeNotFound {
		t.Errorf("missing session must stay E_NOT_FOUND, got %v", err)
	}
}

func TestBatchRollback(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	session, etag, err := store.loadSession(ctx, "suite-a")
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	operations := []any{
		map[string]any{
			"op": "write", "path": store.aliasPath("sessions") + "/" + session.ID,
			"if_match": etag,
			"data":     map[string]any{"summary": "no debe quedar"},
		},
		map[string]any{
			"op": "write", "path": store.aliasPath("sessions") + "/" + session.ID,
			"if_match": etag,
			"data":     map[string]any{"columna_inexistente": "x"},
		},
	}
	if err := store.batch(ctx, operations); err == nil {
		t.Fatal("batch with an invalid operation must fail")
	}
	after, _, err := store.loadSession(ctx, "suite-a")
	if err != nil {
		t.Fatalf("reload session: %v", err)
	}
	if after.Summary != "" {
		t.Errorf("batch did not roll back: summary=%q", after.Summary)
	}
}

func TestWriteWithStaleETagConflicts(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	row := tableRows(t, store, "sessions", "id=suite-a")[0]
	path := store.aliasPath("sessions") + "/suite-a"
	if err := store.write(ctx, path, row.ETag, map[string]any{"summary": "uno"}); err != nil {
		t.Fatalf("write with the current ETag: %v", err)
	}
	if err := store.write(ctx, path, row.ETag, map[string]any{"summary": "dos"}); errorCode(t, err) != codeConflict {
		t.Fatalf("stale ETag must be E_CONFLICT, got %v", err)
	}
	if summary := tableRows(t, store, "sessions", "id=suite-a")[0].Values()["summary"]; summary != "uno" {
		t.Errorf("summary after the conflict: got %q, want uno", summary)
	}
}

func TestRecallFoldingAndRelaxation(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	mustRecord := func(kind, title, body, topic string) {
		t.Helper()
		rationale := ""
		if kind == "decision" {
			rationale = "para que el parser no dependa de la máquina"
		}
		if _, err := store.RecordObservation(ctx, "suite-a", kind, Observation{
			Title: title, Body: body, Topic: topic, Rationale: rationale,
		}); err != nil {
			t.Fatalf("record %q: %v", title, err)
		}
	}
	mustRecord("decision", "Decisión sobre el parser", "Las fechas usan UTC.",
		"parser/fechas")
	mustRecord("discovery", "Otro hallazgo", "El caché se invalida al escribir.", "")

	folded, err := store.Recall(ctx, "suite-a", "DECISIÓN", 10)
	if err != nil {
		t.Fatalf("recall folded: %v", err)
	}
	if folded.Count != 1 || folded.Relaxed {
		t.Errorf("folded recall: count=%d relaxed=%v", folded.Count, folded.Relaxed)
	}
	exact, err := store.Recall(ctx, "suite-a", "parser fechas utc", 10)
	if err != nil || exact.Count != 1 || exact.Relaxed {
		t.Fatalf("exact recall: %+v err=%v", exact, err)
	}
	relaxed, err := store.Recall(ctx, "suite-a", "parser fechas desaparecido", 10)
	if err != nil || relaxed.Count != 1 || !relaxed.Relaxed {
		t.Fatalf("relaxed recall: %+v err=%v", relaxed, err)
	}
	empty, err := store.Recall(ctx, "suite-a", "zzz", 10)
	if err != nil || empty.Count != 0 || empty.Message == "" {
		t.Fatalf("empty recall: %+v err=%v", empty, err)
	}
	stopword, err := store.Recall(ctx, "suite-a", "the parser", 10)
	if err != nil || stopword.Count != 1 || !stopword.Relaxed {
		t.Fatalf("stopword recall: %+v err=%v", stopword, err)
	}
	if _, err := store.Recall(ctx, "suite-a", "...", 10); errorCode(t, err) != codeUsage {
		t.Fatalf("empty query must be E_USAGE, got %v", err)
	}
}

func TestDecisionOneActivePerTopic(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	capture := func(title, body, rationale string) (string, error) {
		t.Helper()
		return store.RecordObservation(ctx, "suite-a", "decision", Observation{
			Title: title, Body: body, Topic: "unico/tema", Rationale: rationale,
		})
	}
	if result, err := capture("Decisión única", "Se adopta X.", "motivo"); err != nil ||
		result != "created" {
		t.Fatalf("first decision: result=%q err=%v", result, err)
	}
	firstID := observationID(t, store, "Decisión única")

	if _, err := capture("Decisión duplicada", "Se adopta Y.", "otro motivo"); errorCode(t, err) != codeConstraint {
		t.Fatalf("second decision on the same topic: got %v, want E_CONSTRAINT", err)
	} else {
		var contract *Error
		switch {
		case !errors.As(err, &contract):
			t.Errorf("refusal: got %v, want a contract error", err)
		case !strings.Contains(contract.Message, "resource=decision"):
			t.Errorf("refusal message: got %q, want a resource=decision hint",
				contract.Message)
		}
	}
	active := tableRows(t, store, "observations", "kind=decision", "topic_key=unico/tema",
		"status=active")
	if len(active) != 1 || valuesID(active[0]) != firstID {
		t.Fatalf("active decisions after the refusal: got %d, want only %s",
			len(active), firstID)
	}

	result, newID, err := store.ReplaceDecision(ctx, firstID, Observation{
		Title: "Decisión única v2", Body: "Se adopta X2.", Rationale: "motivo revisado",
	})
	if err != nil || result != "created" || newID == "" {
		t.Fatalf("replace decision: result=%q new=%q err=%v", result, newID, err)
	}
	active = tableRows(t, store, "observations", "kind=decision", "topic_key=unico/tema",
		"status=active")
	if len(active) != 1 || valuesID(active[0]) != newID {
		t.Errorf("active decisions after the replace: got %d, want only %s",
			len(active), newID)
	}
}

func TestSchemaRejectsDuplicateActiveDecision(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	db := testDBPath()
	insert := `INSERT INTO observations
  (id, session_id, agent_id, source, kind, title, body, rationale, topic_key,
   confidence, status, duplicate_count, last_seen_at, content_hash,
   created_at, updated_at)
  VALUES ('%s', 'suite-a', 'go-test', 'agent', 'decision', '%s', 'cuerpo',
          'motivo', 'esquema/tema', 'confirmed', 'active', 1,
          '2026-01-01T00:00:00Z', 'sha256:%s', '2026-01-01T00:00:00Z',
          '2026-01-01T00:00:00Z');`
	testSQLite(t, db, fmt.Sprintf(insert, "dup-a", "primera", strings.Repeat("a", 64)))
	// Direct SQL bypasses assert_absent: the rejection must come from the index.
	output, err := exec.Command("sqlite3", db,
		fmt.Sprintf(insert, "dup-b", "segunda", strings.Repeat("b", 64))).CombinedOutput()
	if err == nil {
		t.Fatalf("the schema accepted a second active decision: %s", output)
	}
	if !strings.Contains(string(output), "UNIQUE constraint failed: observations.topic_key") {
		t.Errorf("unexpected error: %s", output)
	}
}

func TestRecallTruncated(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	timestamp := store.now()
	const total = 1001
	operations := make([]any, 0, total)
	for index := 0; index < total; index++ {
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(fmt.Sprintf("truncado %d", index))))
		operations = append(operations, map[string]any{
			"op": "touch", "path": store.aliasPath("observations"),
			"data": map[string]any{
				"id": newID(store.Now()), "session_id": "suite-a", "agent_id": "go-test",
				"source": "agent", "kind": "learning",
				"title": fmt.Sprintf("Truncado %d", index), "body": "cuerpo truncado",
				"confidence": "confirmed", "status": "active", "duplicate_count": 1,
				"last_seen_at": timestamp, "content_hash": digest,
				"created_at": timestamp, "updated_at": timestamp,
			},
		})
	}
	if err := store.batch(ctx, operations); err != nil {
		t.Fatalf("insert %d observations: %v", total, err)
	}

	const limit = 50
	result, err := store.Recall(ctx, "suite-a", "truncado", limit)
	if err != nil {
		t.Fatalf("recall: %v", err)
	}
	if !result.Truncated {
		t.Errorf("truncated: got false, want true")
	}
	if len(result.Results) != limit {
		t.Errorf("results: got %d, want %d", len(result.Results), limit)
	}
	if result.Message == "" {
		t.Errorf("message: got empty, want the truncation warning")
	}
}

func TestBatchDeferredForeignKeyIsConstraint(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	timestamp := store.now()
	observation := func(session, title string) map[string]any {
		return map[string]any{
			"id": newID(store.Now()), "session_id": session, "agent_id": "go-test",
			"source": "agent", "kind": "learning",
			"title": title, "body": "cuerpo",
			"confidence": "confirmed", "status": "active", "duplicate_count": 1,
			"last_seen_at": timestamp,
			"content_hash": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(title))),
			"created_at":   timestamp, "updated_at": timestamp,
		}
	}
	touch := func(data map[string]any) []any {
		return []any{map[string]any{
			"op": "touch", "path": store.aliasPath("observations"), "data": data,
		}}
	}

	err := store.batch(ctx, touch(observation("sesion-inexistente", "Clave foránea rota")))
	if code := errorCode(t, err); code != codeConstraint {
		t.Fatalf("deferred foreign key: got %q (%v), want E_CONSTRAINT", code, err)
	}
	if rows := tableRows(t, store, "observations", "title=Clave foránea rota"); len(rows) != 0 {
		t.Errorf("observations after the refused batch: got %d, want 0", len(rows))
	}
	if err := store.batch(ctx, touch(observation("suite-a", "Conexión utilizable"))); err != nil {
		t.Fatalf("batch after the refused one: %v", err)
	}
	if rows := tableRows(t, store, "observations", "title=Conexión utilizable"); len(rows) != 1 {
		t.Errorf("follow-up batch: got %d rows, want 1", len(rows))
	}
}

func TestCommitUnknownIsNotRetried(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	store.db = sqliteStore{commit: func(*sql.Tx) error {
		return errors.New("commit falló")
	}}
	result, _, err := store.WriteCheckpoint(ctx, "suite-a", "estado", "paso", "", "")
	if err == nil {
		t.Fatal("WriteCheckpoint with a failed commit must fail")
	}
	if code := errorCode(t, err); code != codeCommitUnknown {
		t.Errorf("code: got %q, want E_COMMIT_UNKNOWN", code)
	}
	if result != "" {
		t.Errorf("result: got %q, want empty", result)
	}
	// The transaction was rolled back: nothing was published.
	if rows := tableRows(t, store, "checkpoints"); len(rows) != 0 {
		t.Errorf("checkpoints after a failed commit: got %d, want 0", len(rows))
	}
}

func TestStartConcurrentRestores(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()

	type outcome struct {
		markdown string
		err      error
	}
	results := make(chan outcome, 2)
	var ready, goStart sync.WaitGroup
	ready.Add(2)
	goStart.Add(1)
	for i := 0; i < 2; i++ {
		go func() {
			ready.Done()
			goStart.Wait()
			markdown, err := store.Start(ctx, "suite-race", "carrera")
			results <- outcome{markdown, err}
		}()
	}
	ready.Wait()
	goStart.Done()
	started, restored := 0, 0
	for i := 0; i < 2; i++ {
		outcome := <-results
		if outcome.err != nil {
			t.Fatalf("start concurrente: %v", outcome.err)
		}
		switch {
		case strings.HasPrefix(outcome.markdown, "Sesión iniciada."):
			started++
		case strings.HasPrefix(outcome.markdown, "Sesión restaurada."):
			restored++
		default:
			t.Fatalf("salida inesperada:\n%s", outcome.markdown)
		}
	}
	if started != 1 || restored != 1 {
		t.Errorf("carrera: %d iniciadas y %d restauradas, want exactly 1 + 1", started, restored)
	}
	if rows := tableRows(t, store, "sessions"); len(rows) != 1 {
		t.Errorf("sessions: got %d rows, want 1", len(rows))
	}
}
