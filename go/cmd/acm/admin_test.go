package main

import (
	"fmt"
	"strings"
	"testing"
)

func adminOutcome(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	outcome, ok := response["outcome"].(map[string]any)
	if !ok {
		t.Fatalf("outcome: got %v", response)
	}
	return outcome
}

func adminItems(t *testing.T, response map[string]any) []any {
	t.Helper()
	items, ok := adminOutcome(t, response)["items"].([]any)
	if !ok {
		t.Fatalf("items: got %v", response)
	}
	return items
}

func adminItem(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	items := adminItems(t, response)
	if len(items) != 1 {
		t.Fatalf("items: got %d, want 1", len(items))
	}
	item, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("item: got %v", items[0])
	}
	return item
}

func adminIDs(t *testing.T, response map[string]any) map[string]bool {
	t.Helper()
	ids := map[string]bool{}
	for _, entry := range adminItems(t, response) {
		ids[entry.(map[string]any)["id"].(string)] = true
	}
	return ids
}

func adminNext(t *testing.T, response map[string]any) string {
	t.Helper()
	next, _ := adminOutcome(t, response)["next"].(string)
	return next
}

// TestInspectAndRegularizePriorSessions proves that a previous session can be
// found and closed with ACM alone: the reads never open a session, close takes
// the explicit identifier, and no auxiliary session appears in the base.
func TestInspectAndRegularizePriorSessions(t *testing.T) {
	base := newBase(t)
	base.env = withoutEnv(base.env, "OPENCODE_SESSION_ID")
	for _, id := range []string{"legacy-a", "legacy-b"} {
		if _, stderr, code := base.run(t, "", "start", "--session", id,
			"--goal", "sesión previa "+id); code != 0 {
			t.Fatalf("start %s: code=%d stderr=%s", id, code, stderr)
		}
	}

	open, code := base.aif(t,
		`{"aif":"0.2","operation":"inspect","input":{"resource":"sessions","status":"open"}}`)
	if code != 0 || open["result"] != "executed" {
		t.Fatalf("inspect open: code=%d response=%v", code, open)
	}
	if ids := adminIDs(t, open); len(ids) != 2 || !ids["legacy-a"] || !ids["legacy-b"] {
		t.Fatalf("open sessions: %v", ids)
	}

	closed, code := base.aif(t, `{"aif":"0.2","operation":"close","input":{`+
		`"session":"legacy-a","summary":"cierre de una sesión anterior"}}`)
	if code != 0 || closed["result"] != "executed" {
		t.Fatalf("close legacy-a: code=%d response=%v", code, closed)
	}
	got, code := base.aif(t,
		`{"aif":"0.2","operation":"inspect","input":{"resource":"session","id":"legacy-a"}}`)
	if code != 0 {
		t.Fatalf("inspect legacy-a: code=%d response=%v", code, got)
	}
	session := adminItem(t, got)
	if session["status"] != "closed" || session["summary"] != "cierre de una sesión anterior" {
		t.Errorf("legacy-a: got status=%v summary=%v", session["status"], session["summary"])
	}

	remaining, code := base.aif(t,
		`{"aif":"0.2","operation":"inspect","input":{"resource":"sessions","status":"open"}}`)
	if code != 0 || len(adminItems(t, remaining)) != 1 {
		t.Fatalf("open after close: code=%d response=%v", code, remaining)
	}
	if _, code := base.aif(t, `{"aif":"0.2","operation":"close","input":{`+
		`"session":"legacy-b","summary":"cierre de la última sesión anterior"}}`); code != 0 {
		t.Fatalf("close legacy-b: code=%d", code)
	}

	all, code := base.aif(t,
		`{"aif":"0.2","operation":"inspect","input":{"resource":"sessions","limit":10}}`)
	if code != 0 {
		t.Fatalf("inspect all: code=%d response=%v", code, all)
	}
	items := adminItems(t, all)
	if len(items) != 2 {
		t.Fatalf("sessions: got %d, want the 2 prior ones and no artificial session", len(items))
	}
	for _, entry := range items {
		if status := entry.(map[string]any)["status"]; status != "closed" {
			t.Errorf("session %v: got status %v, want closed", entry.(map[string]any)["id"], status)
		}
	}
}

func TestAdministrativeLifecycleOverAIF(t *testing.T) {
	base := newBase(t)
	base.env = withoutEnv(base.env, "OPENCODE_SESSION_ID")
	if _, stderr, code := base.run(t, "", "start", "--session", "admin-a",
		"--goal", "administrar"); code != 0 {
		t.Fatalf("start: code=%d stderr=%s", code, stderr)
	}

	if response, code := base.aif(t, `{"aif":"0.2","operation":"learning","input":{`+
		`"session":"admin-a","title":"Recuerdo original","body":"Cuerpo original.",`+
		`"topic":"parser/fechas"}}`); code != 0 || response["result"] != "executed" {
		t.Fatalf("record memory: code=%d response=%v", code, response)
	}
	list, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"observations","status":"active","session":"admin-a"}}`)
	if code != 0 {
		t.Fatalf("inspect memories: code=%d response=%v", code, list)
	}
	observationID := adminItem(t, list)["id"].(string)
	if response, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"decision","id":"`+observationID+`"}}`); code != 1 ||
		response["result"] != "failed" || response["code"] != "E_NOT_FOUND" {
		t.Errorf("decision resource leaked a memory: code=%d response=%v", code, response)
	}

	replaced, code := base.aif(t, `{"aif":"0.2","operation":"correct","input":{`+
		`"resource":"observation","id":"`+observationID+`",`+
		`"title":"Recuerdo corregido","body":"Cuerpo corregido."}}`)
	if code != 0 {
		t.Fatalf("replace memory: code=%d response=%v", code, replaced)
	}
	replacement := adminOutcome(t, replaced)
	newID, _ := replacement["new_id"].(string)
	if replacement["result"] != "created" || newID == "" {
		t.Fatalf("replace outcome: %v", replacement)
	}
	old, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"observation","id":"`+observationID+`"}}`)
	if code != 0 {
		t.Fatalf("inspect old memory: code=%d response=%v", code, old)
	}
	oldItem := adminItem(t, old)
	if oldItem["status"] != "superseded" || oldItem["body"] != "Cuerpo original." ||
		oldItem["superseded_by"] != newID {
		t.Errorf("old memory: %v", oldItem)
	}
	current, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"observation","id":"`+newID+`"}}`)
	if code != 0 {
		t.Fatalf("inspect new memory: code=%d response=%v", code, current)
	}
	if item := adminItem(t, current); item["status"] != "active" ||
		item["title"] != "Recuerdo corregido" || item["confidence"] != "confirmed" {
		t.Errorf("new memory: %v", item)
	}
	confidenceChange, code := base.aif(t, `{"aif":"0.2","operation":"correct","input":{`+
		`"resource":"observation","id":"`+newID+`",`+
		`"title":"Recuerdo corregido","body":"Cuerpo corregido.",`+
		`"confidence":"inference"}}`)
	if code != 0 {
		t.Fatalf("confidence-only change: code=%d response=%v", code, confidenceChange)
	}
	if answer := adminOutcome(t, confidenceChange); answer["result"] != "corrected" ||
		answer["id"] != newID {
		t.Errorf("confidence-only outcome: %v", answer)
	}
	confidence, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"observation","id":"`+newID+`"}}`)
	if code != 0 {
		t.Fatalf("inspect corrected confidence: code=%d response=%v", code, confidence)
	}
	if item := adminItem(t, confidence); item["confidence"] != "inference" {
		t.Errorf("corrected confidence: %v", item)
	}
	history, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"confidence_history","id":"`+newID+`"}}`)
	if code != 0 {
		t.Fatalf("inspect confidence history: code=%d response=%v", code, history)
	}
	if change := adminItem(t, history); change["observation_id"] != newID ||
		change["old_confidence"] != "confirmed" ||
		change["new_confidence"] != "inference" ||
		change["session_id"] != nil ||
		change["origin_session_id"] != "admin-a" {
		t.Errorf("confidence history: %v", change)
	}
	deactivated, code := base.aif(t, `{"aif":"0.2","operation":"deactivate","input":{`+
		`"resource":"observation","id":"`+newID+`"}}`)
	if code != 0 || adminOutcome(t, deactivated)["result"] != "deactivated" {
		t.Fatalf("deactivate memory: code=%d response=%v", code, deactivated)
	}
	if response, code := base.aif(t, `{"aif":"0.2","operation":"learning","input":{`+
		`"session":"admin-a","title":"Recuerdo original","body":"Cuerpo original.",`+
		`"topic":"parser/fechas"}}`); code != 4 || response["result"] != "denied" {
		t.Errorf("re-record superseded memory: code=%d response=%v", code, response)
	}

	if response, code := base.aif(t, `{"aif":"0.2","operation":"preference","input":{`+
		`"session":"admin-a","pref_key":"tools/editor","value":"vim",`+
		`"origin":"human"}}`); code != 0 || response["result"] != "executed" {
		t.Fatalf("preference: code=%d response=%v", code, response)
	}
	preferences, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"preferences","status":"active"}}`)
	if code != 0 {
		t.Fatalf("inspect preferences: code=%d response=%v", code, preferences)
	}
	preferenceID := adminItem(t, preferences)["id"].(string)
	retiredPreference, code := base.aif(t, `{"aif":"0.2","operation":"deactivate","input":{`+
		`"resource":"preference","id":"`+preferenceID+`"}}`)
	if code != 0 || adminOutcome(t, retiredPreference)["result"] != "deactivated" {
		t.Fatalf("deactivate preference: code=%d response=%v", code, retiredPreference)
	}
	preference, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"preference","id":"`+preferenceID+`"}}`)
	if code != 0 {
		t.Fatalf("inspect preference: code=%d response=%v", code, preference)
	}
	if item := adminItem(t, preference); item["status"] != "obsolete" || item["value"] != "vim" {
		t.Errorf("retired preference: %v", item)
	}
	if response, code := base.aif(t, `{"aif":"0.2","operation":"preference","input":{`+
		`"session":"admin-a","pref_key":"tools/editor","value":"vim",`+
		`"origin":"human"}}`); code != 4 || response["result"] != "denied" {
		t.Errorf("re-set retired preference: code=%d response=%v", code, response)
	}

	if response, code := base.aif(t, `{"aif":"0.2","operation":"decision","input":{`+
		`"session":"admin-a","topic":"parser/zona","title":"Zona UTC",`+
		`"decision":"Las fechas se guardan en UTC.","rationale":"Evita ambigüedad."}}`); code != 0 ||
		response["result"] != "executed" {
		t.Fatalf("decision: code=%d response=%v", code, response)
	}
	decisions, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"decisions","status":"active","topic":"parser/zona"}}`)
	if code != 0 {
		t.Fatalf("inspect decisions: code=%d response=%v", code, decisions)
	}
	decisionID := adminItem(t, decisions)["id"].(string)
	replacedDecision, code := base.aif(t, `{"aif":"0.2","operation":"correct","input":{`+
		`"resource":"decision","id":"`+decisionID+`",`+
		`"title":"Zona UTC v2","body":"Las fechas se guardan en UTC o con zona explícita.",`+
		`"rationale":"La zona local es válida si se declara."}}`)
	if code != 0 {
		t.Fatalf("replace decision: code=%d response=%v", code, replacedDecision)
	}
	newDecisionID, _ := adminOutcome(t, replacedDecision)["new_id"].(string)
	if newDecisionID == "" {
		t.Fatalf("replace decision outcome: %v", replacedDecision)
	}
	oldDecision, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"decision","id":"`+decisionID+`"}}`)
	if code != 0 {
		t.Fatalf("inspect old decision: code=%d response=%v", code, oldDecision)
	}
	oldDecisionItem := adminItem(t, oldDecision)
	if oldDecisionItem["status"] != "superseded" || oldDecisionItem["superseded_by"] != newDecisionID ||
		oldDecisionItem["rationale"] != "Evita ambigüedad." {
		t.Errorf("old decision: %v", oldDecisionItem)
	}
	currentDecision, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"decision","id":"`+newDecisionID+`"}}`)
	if code != 0 {
		t.Fatalf("inspect new decision: code=%d response=%v", code, currentDecision)
	}
	if item := adminItem(t, currentDecision); item["status"] != "active" ||
		item["topic_key"] != "parser/zona" {
		t.Errorf("new decision: %v", item)
	}
	revoked, code := base.aif(t, `{"aif":"0.2","operation":"deactivate","input":{`+
		`"resource":"decision","id":"`+newDecisionID+`"}}`)
	if code != 0 || adminOutcome(t, revoked)["result"] != "deactivated" {
		t.Fatalf("revoke decision: code=%d response=%v", code, revoked)
	}

	for _, checkpoint := range []string{"estado uno", "estado dos"} {
		response, code := base.aif(t, `{"aif":"0.2","operation":"checkpoint","input":{`+
			`"session":"admin-a","state":"`+checkpoint+`","next_steps":"seguir"}}`)
		if code != 0 || response["result"] != "executed" {
			t.Fatalf("checkpoint %s: code=%d response=%v", checkpoint, code, response)
		}
	}
	checkpointHistory, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"checkpoints","session":"admin-a"}}`)
	if code != 0 {
		t.Fatalf("inspect checkpoints: code=%d response=%v", code, checkpointHistory)
	}
	items := adminItems(t, checkpointHistory)
	if len(items) != 2 {
		t.Fatalf("checkpoint history: got %d, want 2", len(items))
	}
	active, superseded := 0, 0
	var activeID string
	for _, entry := range items {
		item := entry.(map[string]any)
		switch item["status"] {
		case "active":
			active++
			activeID = item["id"].(string)
		case "superseded":
			superseded++
		}
	}
	if active != 1 || superseded != 1 || activeID == "" {
		t.Errorf("checkpoint states: active=%d superseded=%d", active, superseded)
	}
	checkpoint, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"checkpoint","id":"`+activeID+`"}}`)
	if code != 0 {
		t.Fatalf("inspect checkpoint: code=%d response=%v", code, checkpoint)
	}
	if item := adminItem(t, checkpoint); item["state"] != "estado dos" {
		t.Errorf("active checkpoint: %v", item)
	}
}

func TestInspectPaginationOverAIF(t *testing.T) {
	base := newBase(t)
	base.env = withoutEnv(base.env, "OPENCODE_SESSION_ID")
	if _, stderr, code := base.run(t, "", "start", "--session", "page-a",
		"--goal", "paginación"); code != 0 {
		t.Fatalf("start: code=%d stderr=%s", code, stderr)
	}
	for index := 1; index <= 3; index++ {
		if response, code := base.aif(t, fmt.Sprintf(
			`{"aif":"0.2","operation":"learning","input":{`+
				`"session":"page-a","title":"memoria %d","body":"cuerpo %d"}}`,
			index, index)); code != 0 || response["result"] != "executed" {
			t.Fatalf("record %d: code=%d response=%v", index, code, response)
		}
	}

	first, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"observations","status":"active","session":"page-a","limit":2}}`)
	if code != 0 {
		t.Fatalf("first page: code=%d response=%v", code, first)
	}
	firstItems := adminItems(t, first)
	if len(firstItems) != 2 {
		t.Fatalf("first page: got %d items, want 2", len(firstItems))
	}
	next := adminNext(t, first)
	if next == "" {
		t.Fatalf("first page: missing next: %v", first)
	}
	lastID := firstItems[len(firstItems)-1].(map[string]any)["id"].(string)
	if next == lastID || !strings.Contains(next, "|") {
		t.Errorf("next: got %q, want a timestamp|id cursor distinct from %q", next, lastID)
	}
	second, code := base.aif(t, `{"aif":"0.2","operation":"inspect","input":{`+
		`"resource":"observations","status":"active","session":"page-a","limit":2,`+
		`"after":"`+next+`"}}`)
	if code != 0 {
		t.Fatalf("second page: code=%d response=%v", code, second)
	}
	items := adminItems(t, second)
	if len(items) != 1 {
		t.Fatalf("second page: got %d items, want 1", len(items))
	}
	if adminNext(t, second) != "" {
		t.Errorf("second page: unexpected next %q", adminNext(t, second))
	}
	id := items[0].(map[string]any)["id"].(string)
	if adminIDs(t, first)[id] {
		t.Errorf("second page repeated id %s", id)
	}
}
