package memory

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func testSQLite(t *testing.T, db, statement string) string {
	t.Helper()
	output, err := exec.Command("sqlite3", db, statement).CombinedOutput()
	if err != nil {
		t.Fatalf("sqlite3 %q: %v\n%s", statement, err, output)
	}
	return string(output)
}

func testDBPath() string {
	return filepath.Join(os.Getenv("ACM_HOME"), ".agent-memory", "memory.db")
}

func runInitMigrate(t *testing.T) (string, error) {
	t.Helper()
	initPath, err := filepath.Abs("../../../init.sh")
	if err != nil {
		t.Fatalf("resolve init.sh: %v", err)
	}
	command := exec.Command("bash", initPath, "--migrate")
	command.Env = os.Environ()
	output, err := command.CombinedOutput()
	return string(output), err
}

const oldHistorySignature = "id:1,observation_id:1,old_confidence:1,new_confidence:1," +
	"content_hash:1,agent_id:1,source:1,session_id:1,changed_at:1"

const newHistorySignature = "id:1,observation_id:1,old_confidence:1,new_confidence:1," +
	"content_hash:1,agent_id:1,source:1,session_id:0,origin_agent_id:1," +
	"origin_source:1,origin_session_id:1,changed_at:1"

func historySignature(t *testing.T, db string) string {
	t.Helper()
	output := testSQLite(t, db, `SELECT group_concat(name || ':' || "notnull", ',') FROM `+
		`(SELECT name, "notnull" FROM pragma_table_info('observation_confidence_history') ORDER BY cid);`)
	return strings.TrimSpace(output)
}

const oldHistoryDDL = `
CREATE TABLE observation_confidence_history (
  id              TEXT NOT NULL PRIMARY KEY,
  observation_id  TEXT NOT NULL REFERENCES observations(id),
  old_confidence  TEXT NOT NULL CHECK (old_confidence IN ('confirmed','inference','hypothesis','proposal','unknown')),
  new_confidence  TEXT NOT NULL CHECK (new_confidence IN ('confirmed','inference','hypothesis','proposal','unknown')),
  content_hash    TEXT NOT NULL CHECK (content_hash LIKE 'sha256:%'),
  agent_id        TEXT NOT NULL,
  source          TEXT NOT NULL CHECK (source IN ('agent','human','import')),
  session_id      TEXT NOT NULL REFERENCES sessions(id),
  changed_at      TEXT NOT NULL,
  CHECK (old_confidence <> new_confidence)
);
CREATE INDEX ix_confidence_history_observation
  ON observation_confidence_history (observation_id, changed_at);
`

func observationID(t *testing.T, store *Store, title string) string {
	t.Helper()
	rows := tableRows(t, store, "observations", "title="+title)
	if len(rows) != 1 {
		t.Fatalf("observation %q: got %d rows, want 1", title, len(rows))
	}
	return rows[0].Values()["id"]
}

func preferenceID(t *testing.T, store *Store, key string) string {
	t.Helper()
	rows := tableRows(t, store, "preferences", "pref_key="+key)
	if len(rows) != 1 {
		t.Fatalf("preference %q: got %d rows, want 1", key, len(rows))
	}
	return rows[0].Values()["id"]
}

func TestAdminInspectSessions(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "legacy-a", "objetivo a"); err != nil {
		t.Fatalf("start legacy-a: %v", err)
	}
	if _, err := store.Start(ctx, "legacy-b", "objetivo b"); err != nil {
		t.Fatalf("start legacy-b: %v", err)
	}
	if _, _, err := store.CloseSession(ctx, "legacy-b", "cierre b", "", "", "", ""); err != nil {
		t.Fatalf("close legacy-b: %v", err)
	}

	all, err := store.ListSessions(ctx, "", 0, "")
	if err != nil || len(all.Items) != 2 {
		t.Fatalf("all sessions: got %d err=%v, want 2", len(all.Items), err)
	}
	open, err := store.ListSessions(ctx, "open", 0, "")
	if err != nil || len(open.Items) != 1 || open.Items[0].ID != "legacy-a" {
		t.Fatalf("open sessions: got %+v err=%v, want legacy-a", open.Items, err)
	}
	closed, err := store.ListSessions(ctx, "closed", 0, "")
	if err != nil || len(closed.Items) != 1 || closed.Items[0].ID != "legacy-b" {
		t.Fatalf("closed sessions: got %+v err=%v, want legacy-b", closed.Items, err)
	}
	got, err := store.GetSession(ctx, "legacy-a")
	if err != nil {
		t.Fatalf("get legacy-a: %v", err)
	}
	if got.Goal != "objetivo a" || got.Status != "open" {
		t.Errorf("session: got goal=%q status=%q, want objetivo a/open", got.Goal, got.Status)
	}
	if _, err := store.GetSession(ctx, "missing"); errorCode(t, err) != codeNotFound {
		t.Errorf("missing session: got %v, want E_NOT_FOUND", err)
	}
}

func TestAdminInspectMemoriesAndPreferences(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", Observation{
		Title: "El parser exige UTC", Body: "Las fechas sin zona se leen como UTC.",
		Topic: "parser/fechas",
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
	if _, err := store.SetPreference(ctx, "suite-a", "tools/editor", "vim", "", "human"); err != nil {
		t.Fatalf("preference: %v", err)
	}

	observations, err := store.ListObservations(ctx, "active", "suite-a", 0, "")
	if err != nil || len(observations.Items) != 1 {
		t.Fatalf("active observations: got %d err=%v, want 1", len(observations.Items), err)
	}
	got, err := store.GetObservation(ctx, observations.Items[0].ID)
	if err != nil {
		t.Fatalf("get observation: %v", err)
	}
	if got.Title != "El parser exige UTC" || got.TopicKey != "parser/fechas" ||
		got.SessionID != "suite-a" {
		t.Errorf("observation: got %+v", got)
	}
	if noSession, err := store.ListObservations(ctx, "active", "other", 0, ""); err != nil ||
		len(noSession.Items) != 0 {
		t.Errorf("session filter: got %d err=%v, want 0", len(noSession.Items), err)
	}

	preferences, err := store.ListPreferences(ctx, "active", 0, "")
	if err != nil || len(preferences.Items) != 1 {
		t.Fatalf("active preferences: got %d err=%v, want 1", len(preferences.Items), err)
	}
	preference, err := store.GetPreference(ctx, preferences.Items[0].ID)
	if err != nil {
		t.Fatalf("get preference: %v", err)
	}
	if preference.PrefKey != "tools/editor" || preference.Value != "vim" {
		t.Errorf("preference: got %+v", preference)
	}
}

func TestAdminCheckpointHistory(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", "reanudar"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, first, err := store.WriteCheckpoint(ctx, "suite-a", "estado uno", "paso uno", "", ""); err != nil {
		t.Fatalf("first checkpoint: %v", err)
	} else if _, second, err := store.WriteCheckpoint(ctx, "suite-a", "estado dos", "paso dos", "", ""); err != nil {
		t.Fatalf("second checkpoint: %v", err)
	} else {
		history, err := store.ListCheckpoints(ctx, "suite-a", "", 0, "")
		if err != nil || len(history.Items) != 2 {
			t.Fatalf("checkpoint history: got %d err=%v, want 2", len(history.Items), err)
		}
		active, superseded := 0, 0
		for _, checkpoint := range history.Items {
			switch checkpoint.Status {
			case "active":
				active++
			case "superseded":
				superseded++
			}
		}
		if active != 1 || superseded != 1 {
			t.Errorf("checkpoint states: active=%d superseded=%d, want 1/1", active, superseded)
		}
		got, err := store.GetCheckpoint(ctx, first)
		if err != nil {
			t.Fatalf("get first checkpoint: %v", err)
		}
		if got.State != "estado uno" || got.SupersededBy != second {
			t.Errorf("first checkpoint: got state=%q superseded_by=%q, want estado uno/%s",
				got.State, got.SupersededBy, second)
		}
	}
}

func TestAdminReplaceObservation(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	originalBody := "Las fechas sin zona se leen como UTC."
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", Observation{
		Title: "El parser exige UTC", Body: originalBody, Topic: "parser/fechas",
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
	originalID := observationID(t, store, "El parser exige UTC")

	result, newID, err := store.ReplaceObservation(ctx, originalID, Observation{
		Title: "El parser exige UTC (corregido)",
		Body:  "Las fechas sin zona se leen como UTC; el resto, hora local.",
	})
	if err != nil || result != "created" || newID == "" {
		t.Fatalf("replace: result=%q new=%q err=%v", result, newID, err)
	}
	original, err := store.GetObservation(ctx, originalID)
	if err != nil {
		t.Fatalf("get original: %v", err)
	}
	if original.Status != "superseded" || original.SupersededBy != newID {
		t.Errorf("original: got status=%q superseded_by=%q, want superseded/%s",
			original.Status, original.SupersededBy, newID)
	}
	if original.Body != originalBody {
		t.Errorf("original body: got %q, want the preserved %q", original.Body, originalBody)
	}
	replacement, err := store.GetObservation(ctx, newID)
	if err != nil {
		t.Fatalf("get replacement: %v", err)
	}
	if replacement.Status != "active" || replacement.SessionID != "suite-a" ||
		replacement.Kind != "learning" || replacement.TopicKey != "parser/fechas" {
		t.Errorf("replacement: got %+v", replacement)
	}
	active, err := store.ListObservations(ctx, "active", "suite-a", 0, "")
	if err != nil || len(active.Items) != 1 || active.Items[0].ID != newID {
		t.Errorf("active after replace: got %+v err=%v, want only %s", active.Items, err, newID)
	}

	if result, id, err := store.ReplaceObservation(ctx, newID, Observation{
		Title: replacement.Title, Body: replacement.Body,
	}); err != nil || result != "existing" || id != newID {
		t.Errorf("unchanged replace: result=%q id=%q err=%v, want existing/%s", result, id, err, newID)
	}
	if _, _, err := store.ReplaceObservation(ctx, originalID, Observation{
		Title: "Otra", Body: "Otra",
	}); errorCode(t, err) != codeConstraint {
		t.Errorf("replace superseded: got %v, want E_CONSTRAINT", err)
	}
}

func TestAdminReplaceDecision(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	recordDecision := func(topic, title, body, rationale string) {
		t.Helper()
		if _, err := store.RecordObservation(ctx, "suite-a", "decision", Observation{
			Title: title, Body: body, Topic: topic, Rationale: rationale,
		}); err != nil {
			t.Fatalf("record decision %q: %v", title, err)
		}
	}
	recordDecision("parser/zona", "Zona UTC", "Las fechas se guardan en UTC.",
		"Evita ambigüedad.")
	recordDecision("parser/fechas", "Fechas ISO", "Se aceptan fechas ISO.",
		"Un solo formato.")
	originalID := observationID(t, store, "Zona UTC")

	if _, _, err := store.ReplaceDecision(ctx, originalID, Observation{
		Title: "Zona UTC", Body: "Las fechas se guardan en UTC.", Topic: "parser/fechas",
		Rationale: "Evita ambigüedad.",
	}); errorCode(t, err) != codeConstraint {
		t.Fatalf("replace onto an occupied topic: got %v, want E_CONSTRAINT", err)
	}

	result, newID, err := store.ReplaceDecision(ctx, originalID, Observation{
		Title: "Zona UTC v2", Body: "Las fechas se guardan en UTC o con zona explícita.",
		Rationale: "La zona local es válida si se declara.",
	})
	if err != nil || result != "created" || newID == "" {
		t.Fatalf("replace decision: result=%q new=%q err=%v", result, newID, err)
	}
	original, err := store.GetObservation(ctx, originalID)
	if err != nil {
		t.Fatalf("get original decision: %v", err)
	}
	if original.Status != "superseded" || original.SupersededBy != newID ||
		original.Rationale != "Evita ambigüedad." {
		t.Errorf("original decision: got %+v", original)
	}
	replacement, err := store.GetObservation(ctx, newID)
	if err != nil {
		t.Fatalf("get replacement decision: %v", err)
	}
	if replacement.Status != "active" || replacement.Kind != "decision" ||
		replacement.TopicKey != "parser/zona" ||
		replacement.Rationale != "La zona local es válida si se declara." {
		t.Errorf("replacement decision: got %+v", replacement)
	}
}

func TestAdminDeactivate(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", Observation{
		Title: "Recuerdo vivo", Body: "Contenido que debe conservarse.",
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
	observation := observationID(t, store, "Recuerdo vivo")
	if result, err := store.DeactivateObservation(ctx, observation); err != nil || result != "deactivated" {
		t.Fatalf("deactivate observation: result=%q err=%v", result, err)
	}
	if result, err := store.DeactivateObservation(ctx, observation); err != nil || result != "existing" {
		t.Errorf("second deactivate: result=%q err=%v, want existing", result, err)
	}
	retired, err := store.GetObservation(ctx, observation)
	if err != nil {
		t.Fatalf("get retired observation: %v", err)
	}
	if retired.Status != "obsolete" || retired.Body != "Contenido que debe conservarse." {
		t.Errorf("retired observation: got %+v", retired)
	}
	if active, err := store.ListObservations(ctx, "active", "", 0, ""); err != nil ||
		len(active.Items) != 0 {
		t.Errorf("active after deactivate: got %d err=%v, want 0", len(active.Items), err)
	}

	if _, err := store.SetPreference(ctx, "suite-a", "tools/editor", "vim", "", "human"); err != nil {
		t.Fatalf("preference: %v", err)
	}
	preference := preferenceID(t, store, "tools/editor")
	if result, err := store.DeactivatePreference(ctx, preference); err != nil || result != "deactivated" {
		t.Fatalf("deactivate preference: result=%q err=%v", result, err)
	}
	retiredPreference, err := store.GetPreference(ctx, preference)
	if err != nil || retiredPreference.Status != "obsolete" ||
		retiredPreference.Value != "vim" {
		t.Errorf("retired preference: got %+v err=%v", retiredPreference, err)
	}

	if _, err := store.RecordObservation(ctx, "suite-a", "decision", Observation{
		Title: "Decisión revocable", Body: "Se adopta X.", Topic: "parser/zona",
		Rationale: "Encaja con el modelo.",
	}); err != nil {
		t.Fatalf("decision: %v", err)
	}
	decision := observationID(t, store, "Decisión revocable")
	if result, err := store.DeactivateDecision(ctx, decision); err != nil || result != "deactivated" {
		t.Fatalf("revoke decision: result=%q err=%v", result, err)
	}
	revoked, err := store.GetObservation(ctx, decision)
	if err != nil || revoked.Status != "obsolete" || revoked.Rationale != "Encaja con el modelo." {
		t.Errorf("revoked decision: got %+v err=%v", revoked, err)
	}
	if _, err := store.DeactivateObservation(ctx, decision); errorCode(t, err) != codeConstraint {
		t.Errorf("deactivate a decision as a memory: got %v, want E_CONSTRAINT", err)
	}
	if _, err := store.DeactivateDecision(ctx, observation); errorCode(t, err) != codeConstraint {
		t.Errorf("revoke a memory as a decision: got %v, want E_CONSTRAINT", err)
	}
}

func TestAdminDecisionKind(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", Observation{
		Title: "Un recuerdo", Body: "No es una decisión.",
	}); err != nil {
		t.Fatalf("record memory: %v", err)
	}
	memoryID := observationID(t, store, "Un recuerdo")
	if _, err := store.GetDecision(ctx, memoryID); errorCode(t, err) != codeNotFound {
		t.Errorf("get decision on a memory: got %v, want E_NOT_FOUND", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "decision", Observation{
		Title: "Una decisión", Body: "Se adopta X.", Topic: "parser/zona",
		Rationale: "Encaja con el modelo.",
	}); err != nil {
		t.Fatalf("record decision: %v", err)
	}
	got, err := store.GetDecision(ctx, observationID(t, store, "Una decisión"))
	if err != nil || got.Kind != "decision" {
		t.Errorf("get decision: got %+v err=%v", got, err)
	}
}

// collectAdminPages walks a listing with its own continuation cursor.
func collectAdminPages[T any](t *testing.T, fetch func(string) (AdminPage[T], error),
	id func(T) string) []T {
	t.Helper()
	var all []T
	after := ""
	for page := 0; page < 100; page++ {
		result, err := fetch(after)
		if err != nil {
			t.Fatalf("page %d (after %q): %v", page, after, err)
		}
		all = append(all, result.Items...)
		if result.Next == "" {
			return all
		}
		if result.Next == after {
			t.Fatalf("page %d: cursor did not advance from %q", page, after)
		}
		after = result.Next
	}
	t.Fatalf("pagination did not finish after 100 pages")
	return nil
}

func checkAdminPage(t *testing.T, name string, ids []string, want int) {
	t.Helper()
	if len(ids) != want {
		t.Errorf("%s: got %d ids, want %d", name, len(ids), want)
		return
	}
	seen := make(map[string]bool, len(ids))
	for index, id := range ids {
		if seen[id] {
			t.Errorf("%s: duplicate id %q", name, id)
		}
		seen[id] = true
		if index > 0 && ids[index-1] <= id {
			t.Errorf("%s: order at %d: %q <= %q", name, index, ids[index-1], id)
		}
	}
}

func TestAdminPaginationOver200(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	const total = 205
	const pageSize = 100

	for index := 0; index < total; index++ {
		id := fmt.Sprintf("page-%03d", index)
		if _, err := store.Start(ctx, id, "objetivo de paginación"); err != nil {
			t.Fatalf("start %s: %v", id, err)
		}
	}
	session := "page-000"
	decisionSession := "page-001"
	for index := 0; index < total; index++ {
		if _, err := store.RecordObservation(ctx, session, "learning", Observation{
			Title: fmt.Sprintf("memoria %03d", index),
			Body:  fmt.Sprintf("cuerpo %03d", index),
		}); err != nil {
			t.Fatalf("record %d: %v", index, err)
		}
		if _, err := store.RecordObservation(ctx, decisionSession, "decision", Observation{
			Title:     fmt.Sprintf("decisión %03d", index),
			Body:      fmt.Sprintf("se adopta %03d", index),
			Topic:     fmt.Sprintf("page/tema-%03d", index),
			Rationale: "motivo de paginación",
		}); err != nil {
			t.Fatalf("record decision %d: %v", index, err)
		}
		if _, err := store.SetPreference(ctx, session,
			fmt.Sprintf("page/pref-%03d", index), "valor", "", "agent"); err != nil {
			t.Fatalf("preference %d: %v", index, err)
		}
		if _, _, err := store.WriteCheckpoint(ctx, session,
			fmt.Sprintf("estado %03d", index), "seguir", "", ""); err != nil {
			t.Fatalf("checkpoint %d: %v", index, err)
		}
	}

	first, err := store.ListObservations(ctx, "active", session, pageSize, "")
	if err != nil || len(first.Items) != pageSize || first.Next == "" {
		t.Fatalf("first page: got %d items next=%q err=%v",
			len(first.Items), first.Next, err)
	}
	lastID := first.Items[len(first.Items)-1].ID
	if first.Next == lastID || !strings.Contains(first.Next, "|") {
		t.Errorf("next: got %q, want a timestamp|id cursor distinct from %q",
			first.Next, lastID)
	}
	defaultPage, err := store.ListObservations(ctx, "active", session, 0, "")
	if err != nil || len(defaultPage.Items) != adminDefaultLimit || defaultPage.Next == "" {
		t.Errorf("default page: got %d items next=%q err=%v",
			len(defaultPage.Items), defaultPage.Next, err)
	}

	sessions := collectAdminPages(t, func(after string) (AdminPage[SessionInfo], error) {
		return store.ListSessions(ctx, "open", pageSize, after)
	}, func(item SessionInfo) string { return item.ID })
	sessionIDs := make([]string, len(sessions))
	for i, item := range sessions {
		sessionIDs[i] = item.ID
	}
	checkAdminPage(t, "sessions", sessionIDs, total)

	observations := collectAdminPages(t, func(after string) (AdminPage[ObservationInfo], error) {
		return store.ListObservations(ctx, "active", session, pageSize, after)
	}, func(item ObservationInfo) string { return item.ID })
	observationIDs := make([]string, len(observations))
	for i, item := range observations {
		if item.Kind != "learning" {
			t.Errorf("observation %d: got kind %q, want learning", i, item.Kind)
		}
		observationIDs[i] = item.ID
	}
	checkAdminPage(t, "observations", observationIDs, total)

	decisions := collectAdminPages(t, func(after string) (AdminPage[ObservationInfo], error) {
		return store.ListDecisions(ctx, "active", "", pageSize, after)
	}, func(item ObservationInfo) string { return item.ID })
	decisionIDs := make([]string, len(decisions))
	for i, item := range decisions {
		if item.Kind != "decision" {
			t.Errorf("decision %d: got kind %q, want decision", i, item.Kind)
		}
		decisionIDs[i] = item.ID
	}
	checkAdminPage(t, "decisions", decisionIDs, total)

	preferences := collectAdminPages(t, func(after string) (AdminPage[PreferenceInfo], error) {
		return store.ListPreferences(ctx, "active", pageSize, after)
	}, func(item PreferenceInfo) string { return item.ID })
	preferenceIDs := make([]string, len(preferences))
	for i, item := range preferences {
		preferenceIDs[i] = item.ID
	}
	checkAdminPage(t, "preferences", preferenceIDs, total)

	checkpoints := collectAdminPages(t, func(after string) (AdminPage[CheckpointInfo], error) {
		return store.ListCheckpoints(ctx, session, "", pageSize, after)
	}, func(item CheckpointInfo) string { return item.ID })
	checkpointIDs := make([]string, len(checkpoints))
	for i, item := range checkpoints {
		checkpointIDs[i] = item.ID
	}
	checkAdminPage(t, "checkpoints", checkpointIDs, total)

	if _, err := store.ListObservations(ctx, "active", session, pageSize, "not-a-cursor"); errorCode(t, err) != codeUsage {
		t.Errorf("invalid cursor: got %v, want E_USAGE", err)
	}
}

func TestAdminRetiredContentIsNotReactivated(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}

	retired := Observation{Title: "Recuerdo retirado", Body: "Cuerpo retirado."}
	if result, err := store.RecordObservation(ctx, "suite-a", "learning", retired); err != nil ||
		result != "created" {
		t.Fatalf("record retired: result=%q err=%v", result, err)
	}
	retiredID := observationID(t, store, retired.Title)
	if result, err := store.DeactivateObservation(ctx, retiredID); err != nil || result != "deactivated" {
		t.Fatalf("deactivate: result=%q err=%v", result, err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", retired); errorCode(t, err) != codeConstraint {
		t.Errorf("re-record obsolete observation: got %v, want E_CONSTRAINT", err)
	}
	if got, err := store.GetObservation(ctx, retiredID); err != nil || got.Status != "obsolete" {
		t.Errorf("retired observation changed: got %+v err=%v", got, err)
	}

	live := Observation{Title: "Recuerdo vivo", Body: "Cuerpo vivo."}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", live); err != nil {
		t.Fatalf("record live: %v", err)
	}
	liveID := observationID(t, store, live.Title)
	if _, _, err := store.ReplaceObservation(ctx, liveID, Observation{
		Title: "Recuerdo vivo v2", Body: "Cuerpo vivo v2.",
	}); err != nil {
		t.Fatalf("replace live: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", live); errorCode(t, err) != codeConstraint {
		t.Errorf("re-record superseded observation: got %v, want E_CONSTRAINT", err)
	}
	if got, err := store.GetObservation(ctx, liveID); err != nil || got.Status != "superseded" {
		t.Errorf("superseded observation changed: got %+v err=%v", got, err)
	}

	if _, err := store.SetPreference(ctx, "suite-a", "page/retirada", "valor", "", "human"); err != nil {
		t.Fatalf("preference: %v", err)
	}
	preference := preferenceID(t, store, "page/retirada")
	if result, err := store.DeactivatePreference(ctx, preference); err != nil || result != "deactivated" {
		t.Fatalf("deactivate preference: result=%q err=%v", result, err)
	}
	if _, err := store.SetPreference(ctx, "suite-a", "page/retirada", "valor", "", "human"); errorCode(t, err) != codeConstraint {
		t.Errorf("re-set obsolete preference: got %v, want E_CONSTRAINT", err)
	}
	if got, err := store.GetPreference(ctx, preference); err != nil || got.Status != "obsolete" {
		t.Errorf("retired preference changed: got %+v err=%v", got, err)
	}

	if _, err := store.SetPreference(ctx, "suite-a", "page/vigente", "uno", "", "human"); err != nil {
		t.Fatalf("first preference: %v", err)
	}
	if _, err := store.SetPreference(ctx, "suite-a", "page/vigente", "dos", "", "human"); err != nil {
		t.Fatalf("second preference: %v", err)
	}
	if _, err := store.SetPreference(ctx, "suite-a", "page/vigente", "uno", "", "human"); errorCode(t, err) != codeConstraint {
		t.Errorf("re-set superseded preference: got %v, want E_CONSTRAINT", err)
	}

	active := Observation{Title: "Recuerdo activo", Body: "Cuerpo activo."}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", active); err != nil {
		t.Fatalf("record active: %v", err)
	}
	if result, err := store.RecordObservation(ctx, "suite-a", "learning", active); err != nil ||
		result != "consolidated" {
		t.Errorf("re-record active observation: result=%q err=%v, want consolidated", result, err)
	}
	if _, err := store.SetPreference(ctx, "suite-a", "page/activa", "v", "", "agent"); err != nil {
		t.Fatalf("active preference: %v", err)
	}
	if result, err := store.SetPreference(ctx, "suite-a", "page/activa", "v", "", "agent"); err != nil ||
		result != "existing" {
		t.Errorf("re-set active preference: result=%q err=%v, want existing", result, err)
	}
}

func TestAdminCorrectionPreservesProvenance(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	timestamp := store.now()
	content := map[string]any{
		"kind": "learning", "title": "Saber humano", "body": "Cuerpo humano.",
		"rationale": "", "alternatives": "", "consequences": "", "topic_key": "",
	}
	digest, err := ContentHash("observations", content)
	if err != nil {
		t.Fatalf("content hash: %v", err)
	}
	originalID := newID(store.Now())
	if err := store.touch(ctx, store.aliasPath("observations"), map[string]any{
		"id": originalID, "session_id": "suite-a", "agent_id": "alfredo",
		"source": "human", "kind": "learning", "title": "Saber humano",
		"body": "Cuerpo humano.", "confidence": "confirmed", "status": "active",
		"duplicate_count": 1, "last_seen_at": timestamp, "content_hash": digest,
		"created_at": timestamp, "updated_at": timestamp,
	}); err != nil {
		t.Fatalf("insert human observation: %v", err)
	}

	result, newID, err := store.ReplaceObservation(ctx, originalID, Observation{
		Title: "Saber corregido", Body: "Cuerpo corregido.",
	})
	if err != nil || result != "created" || newID == "" {
		t.Fatalf("replace: result=%q new=%q err=%v", result, newID, err)
	}
	got, err := store.GetObservation(ctx, newID)
	if err != nil {
		t.Fatalf("get replacement: %v", err)
	}
	if got.AgentID != "alfredo" || got.Source != "human" || got.SessionID != "suite-a" {
		t.Errorf("replacement provenance: got agent=%q source=%q session=%q",
			got.AgentID, got.Source, got.SessionID)
	}
	original, err := store.GetObservation(ctx, originalID)
	if err != nil || original.Status != "superseded" || original.SupersededBy != newID {
		t.Errorf("original provenance: got %+v err=%v", original, err)
	}
}

func TestAdminCorrectConfidenceChange(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", Observation{
		Title: "Recuerdo con certeza", Body: "Cuerpo estable.",
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
	originalID := observationID(t, store, "Recuerdo con certeza")

	result, id, err := store.ReplaceObservation(ctx, originalID, Observation{
		Title: "Recuerdo con certeza", Body: "Cuerpo estable.",
		Confidence: "inference",
	})
	if err != nil || result != "corrected" || id != originalID {
		t.Fatalf("confidence-only change: result=%q id=%q err=%v", result, id, err)
	}
	updated, err := store.GetObservation(ctx, originalID)
	if err != nil || updated.Confidence != "inference" || updated.Status != "active" {
		t.Errorf("row after the confidence change: got %+v err=%v", updated, err)
	}
	history, err := store.ListConfidenceHistory(ctx, originalID, 10, "")
	if err != nil || len(history.Items) != 1 {
		t.Fatalf("confidence history: got %d err=%v, want 1", len(history.Items), err)
	}
	change := history.Items[0]
	if change.ObservationID != originalID || change.OldConfidence != "confirmed" ||
		change.NewConfidence != "inference" || change.SessionID != nil ||
		change.AgentID != "go-test" || change.Source != "agent" ||
		change.OriginAgentID != "go-test" || change.OriginSource != "agent" ||
		change.OriginSessionID != "suite-a" || change.ContentHash == "" {
		t.Errorf("history row: got %+v", change)
	}

	if result, id, err := store.ReplaceObservation(ctx, originalID, Observation{
		Title: "Recuerdo con certeza", Body: "Cuerpo estable.",
		Confidence: "hypothesis",
	}); err != nil || result != "corrected" || id != originalID {
		t.Fatalf("second confidence change: result=%q id=%q err=%v", result, id, err)
	}
	firstPage, err := store.ListConfidenceHistory(ctx, originalID, 1, "")
	if err != nil || len(firstPage.Items) != 1 || firstPage.Next == "" {
		t.Fatalf("history first page: got %d items next=%q err=%v",
			len(firstPage.Items), firstPage.Next, err)
	}
	secondPage, err := store.ListConfidenceHistory(ctx, originalID, 1, firstPage.Next)
	if err != nil || len(secondPage.Items) != 1 || secondPage.Next != "" {
		t.Errorf("history second page: got %d items next=%q err=%v",
			len(secondPage.Items), secondPage.Next, err)
	}

	if result, id, err := store.ReplaceObservation(ctx, originalID, Observation{
		Title: "Recuerdo con certeza", Body: "Cuerpo estable.",
		Confidence: "hypothesis",
	}); err != nil || result != "existing" || id != originalID {
		t.Errorf("same content and confidence: result=%q id=%q err=%v, want existing/%s",
			result, id, err, originalID)
	}

	result, newID, err := store.ReplaceObservation(ctx, originalID, Observation{
		Title: "Recuerdo con certeza v2", Body: "Cuerpo corregido.",
		Confidence: "proposal",
	})
	if err != nil || result != "created" || newID == "" {
		t.Fatalf("content and confidence change: result=%q new=%q err=%v", result, newID, err)
	}
	replacement, err := store.GetObservation(ctx, newID)
	if err != nil || replacement.Confidence != "proposal" || replacement.Status != "active" {
		t.Errorf("replacement confidence: got %+v err=%v", replacement, err)
	}
	original, err := store.GetObservation(ctx, originalID)
	if err != nil || original.Status != "superseded" || original.Confidence != "hypothesis" {
		t.Errorf("original after replacement: got %+v err=%v", original, err)
	}
	if history, err := store.ListConfidenceHistory(ctx, newID, 10, ""); err != nil ||
		len(history.Items) != 0 {
		t.Errorf("replacement history: got %d err=%v, want 0", len(history.Items), err)
	}
}

func TestAdminConfidenceMigrationV1(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	db := filepath.Join(os.Getenv("ACM_HOME"), ".agent-memory", "memory.db")
	if output, err := exec.Command("sqlite3", db,
		"DROP TABLE observation_confidence_history;").CombinedOutput(); err != nil {
		t.Fatalf("drop history table: %v\n%s", err, output)
	}
	if supported, err := store.hasConfidenceHistory(ctx); err != nil || supported {
		t.Fatalf("v1 capability: supported=%v err=%v, want false", supported, err)
	}
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start on v1: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", Observation{
		Title: "Recuerdo v1", Body: "Contenido v1.",
	}); err != nil {
		t.Fatalf("record on v1: %v", err)
	}
	originalID := observationID(t, store, "Recuerdo v1")

	result, newID, err := store.ReplaceObservation(ctx, originalID, Observation{
		Title: "Recuerdo v1.1", Body: "Contenido v1.1.",
	})
	if err != nil || result != "created" || newID == "" {
		t.Fatalf("content replacement on v1: result=%q new=%q err=%v", result, newID, err)
	}
	_, _, err = store.ReplaceObservation(ctx, newID, Observation{
		Title: "Recuerdo v1.1", Body: "Contenido v1.1.",
		Confidence: "inference",
	})
	var contract *Error
	if !errors.As(err, &contract) || contract.Code != codeConstraint ||
		!strings.Contains(contract.Message, "--migrate") {
		t.Fatalf("confidence-only change on v1: got %v, want E_CONSTRAINT with --migrate", err)
	}
	unchanged, err := store.GetObservation(ctx, newID)
	if err != nil || unchanged.Confidence != "confirmed" {
		t.Errorf("v1 row after the refused change: got %+v err=%v", unchanged, err)
	}

	initPath, err := filepath.Abs("../../../init.sh")
	if err != nil {
		t.Fatalf("resolve init.sh: %v", err)
	}
	command := exec.Command("bash", initPath, "--migrate")
	command.Env = os.Environ()
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("init.sh --migrate: %v\n%s", err, output)
	}
	command = exec.Command("bash", initPath, "--migrate")
	command.Env = os.Environ()
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("init.sh --migrate (idempotente): %v\n%s", err, output)
	}
	if supported, err := store.hasConfidenceHistory(ctx); err != nil || !supported {
		t.Fatalf("migrated capability: supported=%v err=%v, want true", supported, err)
	}

	result, id, err := store.ReplaceObservation(ctx, newID, Observation{
		Title: "Recuerdo v1.1", Body: "Contenido v1.1.",
		Confidence: "inference",
	})
	if err != nil || result != "corrected" || id != newID {
		t.Fatalf("confidence-only change after migration: result=%q id=%q err=%v",
			result, id, err)
	}
	history, err := store.ListConfidenceHistory(ctx, newID, 10, "")
	if err != nil || len(history.Items) != 1 {
		t.Fatalf("history after migration: got %d err=%v, want 1", len(history.Items), err)
	}
	if change := history.Items[0]; change.OldConfidence != "confirmed" ||
		change.NewConfidence != "inference" || change.SessionID != nil ||
		change.AgentID != "go-test" || change.OriginAgentID != "go-test" ||
		change.OriginSource != "agent" || change.OriginSessionID != "suite-a" {
		t.Errorf("history after migration: got %+v", change)
	}
	if output, err := runInitMigrate(t); err != nil {
		t.Fatalf("init.sh --migrate with existing history: %v\n%s", err, output)
	}
	if again, err := store.ListConfidenceHistory(ctx, newID, 10, ""); err != nil ||
		len(again.Items) != 1 {
		t.Errorf("history after no-op migration: got %d err=%v, want 1",
			len(again.Items), err)
	}
}

func TestAdminDecisionTransaction(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "decision", Observation{
		Title: "Decisión objetivo", Body: "Se adopta X.", Topic: "tx/base",
		Rationale: "motivo",
	}); err != nil {
		t.Fatalf("target decision: %v", err)
	}
	targetID := observationID(t, store, "Decisión objetivo")

	other := New("mem-test", "go-test", nil)
	store.db = sqliteStore{beforeBatch: func() {
		// Insert the competing active decision directly: the test simulates an
		// existing writer, not a new capture going through its own assertion.
		timestamp := other.now()
		content := map[string]any{
			"kind": "decision", "title": "Decisión concurrente", "body": "Se adopta Y.",
			"rationale": "motivo concurrente", "alternatives": "", "consequences": "",
			"topic_key": "tx/tema",
		}
		digest, err := ContentHash("observations", content)
		if err != nil {
			t.Errorf("competing content hash: %v", err)
			return
		}
		if err := other.touch(ctx, other.aliasPath("observations"), map[string]any{
			"id": newID(other.Now()), "session_id": "suite-a", "agent_id": "go-test",
			"source": "agent", "kind": "decision", "title": "Decisión concurrente",
			"body": "Se adopta Y.", "rationale": "motivo concurrente",
			"topic_key": "tx/tema", "confidence": "confirmed", "status": "active",
			"duplicate_count": 1, "last_seen_at": timestamp, "content_hash": digest,
			"created_at": timestamp, "updated_at": timestamp,
		}); err != nil {
			t.Errorf("competing decision: %v", err)
		}
	}}
	defer func() { store.db = sqliteStore{} }()

	_, _, err := store.ReplaceDecision(ctx, targetID, Observation{
		Title: "Decisión objetivo v2", Body: "Se adopta X2.", Topic: "tx/tema",
		Rationale: "motivo",
	})
	var contract *Error
	if !errors.As(err, &contract) || contract.Code != codeConstraint ||
		!strings.Contains(contract.Message, "decisión activa") {
		t.Fatalf("replace with a competing active decision: got %v", err)
	}
	target, err := store.GetObservation(ctx, targetID)
	if err != nil || target.Status != "active" || target.TopicKey != "tx/base" {
		t.Errorf("target after the refused batch: got %+v err=%v", target, err)
	}
	active, err := store.ListDecisions(ctx, "active", "tx/tema", 10, "")
	if err != nil || len(active.Items) != 1 {
		t.Errorf("active decisions after the refused batch: got %d err=%v, want 1",
			len(active.Items), err)
	}
}

func TestAdminReplaceDecisionConcurrent(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "decision", Observation{
		Title: "Decisión concurrente", Body: "Se adopta X.", Topic: "race/tema",
		Rationale: "motivo",
	}); err != nil {
		t.Fatalf("target decision: %v", err)
	}
	targetID := observationID(t, store, "Decisión concurrente")
	stores := []*Store{store, New("mem-test", "go-test", nil)}

	type outcome struct {
		result string
		newID  string
		err    error
	}
	results := make(chan outcome, len(stores))
	var ready, start sync.WaitGroup
	ready.Add(len(stores))
	start.Add(1)
	for index, worker := range stores {
		go func(worker *Store, number int) {
			ready.Done()
			start.Wait()
			result, newID, err := worker.ReplaceDecision(ctx, targetID, Observation{
				Title:     fmt.Sprintf("Decisión concurrente v%d", number),
				Body:      fmt.Sprintf("Se adopta X%d.", number),
				Rationale: "motivo",
			})
			results <- outcome{result: result, newID: newID, err: err}
		}(worker, index+1)
	}
	ready.Wait()
	start.Done()

	successes := 0
	for index := 0; index < len(stores); index++ {
		out := <-results
		switch {
		case out.err == nil && out.result == "created" && out.newID != "":
			successes++
		case out.err != nil:
			code := errorCode(t, out.err)
			if code != codeConflict && code != codeConstraint {
				t.Errorf("concurrent loser: got %v, want E_CONFLICT or E_CONSTRAINT", out.err)
			}
		default:
			t.Errorf("unexpected concurrent outcome: %+v", out)
		}
	}
	if successes != 1 {
		t.Fatalf("successes: got %d, want exactly 1", successes)
	}
	active, err := store.ListDecisions(ctx, "active", "race/tema", 10, "")
	if err != nil || len(active.Items) != 1 {
		t.Errorf("active decisions after the race: got %d err=%v, want 1",
			len(active.Items), err)
	}
	target, err := store.GetObservation(ctx, targetID)
	if err != nil || target.Status != "superseded" {
		t.Errorf("target after the race: got %+v err=%v", target, err)
	}
}

func TestAdminConfidenceRollback(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "suite-a", "learning", Observation{
		Title: "Recuerdo con rollback", Body: "Cuerpo estable.",
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
	originalID := observationID(t, store, "Recuerdo con rollback")

	store.db = sqliteStore{commit: func(*sql.Tx) error {
		return errors.New("commit falló")
	}}
	if _, _, err := store.ReplaceObservation(ctx, originalID, Observation{
		Title: "Recuerdo con rollback", Body: "Cuerpo estable.",
		Confidence: "inference",
	}); err == nil || errorCode(t, err) != codeCommitUnknown {
		t.Fatalf("failed commit: got %v, want E_COMMIT_UNKNOWN", err)
	}
	store.db = sqliteStore{}
	unchanged, err := store.GetObservation(ctx, originalID)
	if err != nil || unchanged.Confidence != "confirmed" {
		t.Errorf("row after the rolled-back correction: got %+v err=%v", unchanged, err)
	}
	history, err := store.ListConfidenceHistory(ctx, originalID, 10, "")
	if err != nil || len(history.Items) != 0 {
		t.Errorf("history after the rollback: got %d err=%v, want 0", len(history.Items), err)
	}
}

func TestAdminConfidenceProvenance(t *testing.T) {
	author := tempStore(t)
	ctx := context.Background()
	if _, err := author.Start(ctx, "legacy-session", "sesión anterior"); err != nil {
		t.Fatalf("start legacy session: %v", err)
	}
	timestamp := author.now()
	content := map[string]any{
		"kind": "learning", "title": "Saber heredado", "body": "Cuerpo heredado.",
		"rationale": "", "alternatives": "", "consequences": "", "topic_key": "",
	}
	digest, err := ContentHash("observations", content)
	if err != nil {
		t.Fatalf("content hash: %v", err)
	}
	originalID := newID(author.Now())
	if err := author.touch(ctx, author.aliasPath("observations"), map[string]any{
		"id": originalID, "session_id": "legacy-session", "agent_id": "alfredo",
		"source": "human", "kind": "learning", "title": "Saber heredado",
		"body": "Cuerpo heredado.", "confidence": "confirmed", "status": "active",
		"duplicate_count": 1, "last_seen_at": timestamp, "content_hash": digest,
		"created_at": timestamp, "updated_at": timestamp,
	}); err != nil {
		t.Fatalf("insert human observation: %v", err)
	}

	corrector := New("mem-test", "corrector-agent", nil)
	result, id, err := corrector.ReplaceObservation(ctx, originalID, Observation{
		Title: "Saber heredado", Body: "Cuerpo heredado.", Confidence: "inference",
	})
	if err != nil || result != "corrected" || id != originalID {
		t.Fatalf("confidence correction: result=%q id=%q err=%v", result, id, err)
	}
	observation, err := author.GetObservation(ctx, originalID)
	if err != nil || observation.AgentID != "alfredo" || observation.Source != "human" ||
		observation.SessionID != "legacy-session" || observation.Confidence != "inference" {
		t.Errorf("observation provenance changed: got %+v err=%v", observation, err)
	}
	history, err := corrector.ListConfidenceHistory(ctx, originalID, 10, "")
	if err != nil || len(history.Items) != 1 {
		t.Fatalf("history: got %d err=%v, want 1", len(history.Items), err)
	}
	change := history.Items[0]
	if change.AgentID != "corrector-agent" || change.Source != "agent" ||
		change.SessionID != nil || change.OriginAgentID != "alfredo" ||
		change.OriginSource != "human" || change.OriginSessionID != "legacy-session" {
		t.Errorf("history provenance: got %+v", change)
	}
	db := filepath.Join(os.Getenv("ACM_HOME"), ".agent-memory", "memory.db")
	out, err := exec.Command("sqlite3", db,
		"SELECT session_id IS NULL FROM observation_confidence_history;").Output()
	if err != nil || strings.TrimSpace(string(out)) != "1" {
		t.Errorf("stored corrector session: got %q err=%v, want NULL", out, err)
	}
}

func TestInitMigrateRejectsMalformedHistory(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "sentinel-session", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "sentinel-session", "learning", Observation{
		Title: "Centinela", Body: "Sigue aquí.",
	}); err != nil {
		t.Fatalf("record sentinel: %v", err)
	}
	sentinelID := observationID(t, store, "Centinela")
	db := testDBPath()
	testSQLite(t, db, `DROP TABLE observation_confidence_history;
CREATE TABLE observation_confidence_history (
  id TEXT NOT NULL PRIMARY KEY,
  observation_id TEXT
);`)

	output, err := runInitMigrate(t)
	if err == nil {
		t.Fatalf("--migrate accepted a malformed history table: %s", output)
	}
	if !strings.Contains(output, "migración") {
		t.Errorf("unexpected migration error: %s", output)
	}
	columns := strings.TrimSpace(testSQLite(t, db,
		"SELECT count(*) FROM pragma_table_info('observation_confidence_history');"))
	if columns != "2" {
		t.Errorf("malformed table changed: got %s columns, want 2", columns)
	}
	if _, err := store.GetObservation(ctx, sentinelID); err != nil {
		t.Errorf("sentinel observation lost: %v", err)
	}
	_, _, correctionErr := store.ReplaceObservation(ctx, sentinelID, Observation{
		Title: "Centinela", Body: "Sigue aquí.", Confidence: "inference",
	})
	var contract *Error
	if !errors.As(correctionErr, &contract) || contract.Code != codeConstraint ||
		!strings.Contains(contract.Message, "--migrate") {
		t.Errorf("correction on a malformed table: got %v, want E_CONSTRAINT with --migrate",
			correctionErr)
	}
}

func TestInitMigrateRejectsForeignKeyError(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "sentinel-session", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "sentinel-session", "learning", Observation{
		Title: "Centinela FK", Body: "Sigue aquí.",
	}); err != nil {
		t.Fatalf("record sentinel: %v", err)
	}
	sentinelID := observationID(t, store, "Centinela FK")
	db := testDBPath()
	testSQLite(t, db, "DROP TABLE observation_confidence_history;\n"+oldHistoryDDL)
	testSQLite(t, db, `INSERT INTO observation_confidence_history
  (id, observation_id, old_confidence, new_confidence, content_hash,
   agent_id, source, session_id, changed_at)
  VALUES ('old-orphan', 'missing-observation', 'confirmed', 'inference',
          'sha256:deadbeef', 'old-corrector', 'agent', 'missing-session',
          '2026-01-01T00:00:00Z');`)

	output, err := runInitMigrate(t)
	if err == nil {
		t.Fatalf("--migrate accepted orphan keys: %s", output)
	}
	if !strings.Contains(output, "claves foráneas") {
		t.Errorf("unexpected migration error: %s", output)
	}
	if rows := strings.TrimSpace(testSQLite(t, db,
		"SELECT count(*) FROM observation_confidence_history;")); rows != "1" {
		t.Errorf("history rows changed: got %s, want 1", rows)
	}
	if signature := historySignature(t, db); signature != oldHistorySignature {
		t.Errorf("old table changed: got %q, want %q", signature, oldHistorySignature)
	}
	if _, err := store.GetObservation(ctx, sentinelID); err != nil {
		t.Errorf("sentinel observation lost: %v", err)
	}
}

func TestInitMigrateRebuildsOldProvenance(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "legacy-session", "sesión anterior"); err != nil {
		t.Fatalf("start: %v", err)
	}
	timestamp := store.now()
	content := map[string]any{
		"kind": "learning", "title": "Saber migrado", "body": "Cuerpo migrado.",
		"rationale": "", "alternatives": "", "consequences": "", "topic_key": "",
	}
	digest, err := ContentHash("observations", content)
	if err != nil {
		t.Fatalf("content hash: %v", err)
	}
	originalID := newID(store.Now())
	if err := store.touch(ctx, store.aliasPath("observations"), map[string]any{
		"id": originalID, "session_id": "legacy-session", "agent_id": "alfredo",
		"source": "human", "kind": "learning", "title": "Saber migrado",
		"body": "Cuerpo migrado.", "confidence": "confirmed", "status": "active",
		"duplicate_count": 1, "last_seen_at": timestamp, "content_hash": digest,
		"created_at": timestamp, "updated_at": timestamp,
	}); err != nil {
		t.Fatalf("insert observation: %v", err)
	}
	db := testDBPath()
	testSQLite(t, db, "DROP TABLE observation_confidence_history;\n"+oldHistoryDDL)
	testSQLite(t, db, fmt.Sprintf(`INSERT INTO observation_confidence_history
  (id, observation_id, old_confidence, new_confidence, content_hash,
   agent_id, source, session_id, changed_at)
  VALUES ('old-row', '%s', 'confirmed', 'inference', '%s',
          'old-corrector', 'agent', 'legacy-session', '2026-01-01T00:00:00Z');`,
		originalID, digest))

	output, err := runInitMigrate(t)
	if err != nil {
		t.Fatalf("--migrate: %v\n%s", err, output)
	}
	if signature := historySignature(t, db); signature != newHistorySignature {
		t.Fatalf("new table signature: got %q, want %q", signature, newHistorySignature)
	}
	history, err := store.ListConfidenceHistory(ctx, originalID, 10, "")
	if err != nil || len(history.Items) != 1 {
		t.Fatalf("migrated history: got %d err=%v, want 1", len(history.Items), err)
	}
	change := history.Items[0]
	if change.AgentID != "old-corrector" || change.Source != "agent" ||
		change.SessionID != nil || change.OriginAgentID != "alfredo" ||
		change.OriginSource != "human" || change.OriginSessionID != "legacy-session" ||
		change.OldConfidence != "confirmed" || change.NewConfidence != "inference" {
		t.Errorf("migrated provenance: %+v", change)
	}
	if stored := strings.TrimSpace(testSQLite(t, db,
		"SELECT session_id IS NULL FROM observation_confidence_history;")); stored != "1" {
		t.Errorf("migrated corrector session: got %q, want NULL", stored)
	}
	observation, err := store.GetObservation(ctx, originalID)
	if err != nil || observation.AgentID != "alfredo" || observation.Source != "human" ||
		observation.SessionID != "legacy-session" {
		t.Errorf("observation changed by migration: %+v err=%v", observation, err)
	}
}

func TestInitMigrateCorruptKeepsFile(t *testing.T) {
	_ = tempStore(t)
	db := testDBPath()
	original, err := os.ReadFile(db)
	if err != nil {
		t.Fatalf("read db: %v", err)
	}
	corrupt := append([]byte(nil), original...)
	copy(corrupt[:9], []byte("garbage!!"))
	if err := os.WriteFile(db, corrupt, 0o644); err != nil {
		t.Fatalf("corrupt db: %v", err)
	}

	output, err := runInitMigrate(t)
	if err == nil {
		t.Fatalf("--migrate accepted a corrupt database: %s", output)
	}
	after, readErr := os.ReadFile(db)
	if readErr != nil {
		t.Fatalf("read corrupt db after migration: %v", readErr)
	}
	if !bytes.Equal(after, corrupt) {
		t.Errorf("corrupt database was modified by --migrate")
	}
}

func TestInitMigrateRejectsUnknownVersion(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "sentinel-session", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := store.RecordObservation(ctx, "sentinel-session", "learning", Observation{
		Title: "Centinela versión", Body: "Sigue aquí.",
	}); err != nil {
		t.Fatalf("record sentinel: %v", err)
	}
	sentinelID := observationID(t, store, "Centinela versión")
	db := testDBPath()
	testSQLite(t, db, "UPDATE meta SET value='2' WHERE name='schema_version';")

	output, err := runInitMigrate(t)
	if err == nil {
		t.Fatalf("--migrate accepted schema_version 2: %s", output)
	}
	if !strings.Contains(output, "schema_version") {
		t.Errorf("unexpected migration error: %s", output)
	}
	if _, err := store.GetObservation(ctx, sentinelID); err != nil {
		t.Errorf("sentinel observation lost: %v", err)
	}
	if signature := historySignature(t, db); signature != newHistorySignature {
		t.Errorf("history table changed: got %q, want %q", signature, newHistorySignature)
	}
}

func TestInitMigrateRejectsDuplicateDecisions(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "suite-a", ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	db := testDBPath()
	testSQLite(t, db, "DROP INDEX ux_observations_active_decision;")
	for index, title := range []string{"Duplicada A", "Duplicada B"} {
		testSQLite(t, db, fmt.Sprintf(`INSERT INTO observations
  (id, session_id, agent_id, source, kind, title, body, rationale, topic_key,
   confidence, status, duplicate_count, last_seen_at, content_hash,
   created_at, updated_at)
  VALUES ('dup-%d', 'suite-a', 'go-test', 'agent', 'decision', '%s', 'se adopta',
          'motivo', 'dup/tema', 'confirmed', 'active', 1,
          '2026-01-01T00:00:00Z', 'sha256:%064x', '2026-01-01T00:00:00Z',
          '2026-01-01T00:00:00Z');`, index, title, index+1))
	}

	output, err := runInitMigrate(t)
	if err == nil {
		t.Fatalf("--migrate accepted duplicate active decisions: %s", output)
	}
	if !strings.Contains(output, "más de una decisión activa") {
		t.Errorf("unexpected migration error: %s", output)
	}
	if rows := strings.TrimSpace(testSQLite(t, db,
		`SELECT count(*) FROM observations WHERE kind='decision'
		 AND topic_key='dup/tema' AND status='active';`)); rows != "2" {
		t.Errorf("duplicate decisions after the refused migration: got %s, want 2", rows)
	}
	if index := strings.TrimSpace(testSQLite(t, db,
		`SELECT count(*) FROM sqlite_master WHERE type='index'
		 AND name='ux_observations_active_decision';`)); index != "0" {
		t.Errorf("migration created the unique index despite duplicates")
	}
}
