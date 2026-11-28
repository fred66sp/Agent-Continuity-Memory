package memory

import (
	"context"
	"errors"
	"strings"
)

// Administrative reads and lifecycle changes. They never open a session: a
// query is a read, and a correction inherits the provenance of the row it
// replaces instead of inventing one. The store operations and the table set
// stay the same; nothing here exposes arbitrary SQL or a generic CRUD.

const (
	adminDefaultLimit = 20
	adminMaxLimit     = 200
)

// AdminPage is one page of an administrative listing. Next is the continuation
// cursor to pass as after for the following page; it is empty on the last page.
type AdminPage[T any] struct {
	Items []T
	Next  string
}

// adminCursorSeparator joins the sort timestamp and the id in a continuation
// cursor. Timestamps are ISO-8601 text and session ids follow
// [A-Za-z0-9._-], so neither value can contain it.
const adminCursorSeparator = "|"

// adminPage turns the limit+1 rows read from the store into one page and its
// continuation cursor. The extra row is what proves that another page exists.
func adminPage[T any](found []Row, pageSize int, sortColumn string,
	view func(map[string]string) T) AdminPage[T] {
	next := ""
	if len(found) > pageSize {
		found = found[:pageSize]
		last := found[len(found)-1].Values()
		next = last[sortColumn] + adminCursorSeparator + last["id"]
	}
	items := make([]T, 0, len(found))
	for _, row := range found {
		items = append(items, view(row.Values()))
	}
	return AdminPage[T]{Items: items, Next: next}
}

// adminPageRows reads one keyset page ordered by sortColumn DESC, id DESC. The
// storage filter is AND-only, so the lexicographic predicate is split into two
// queries: the rows that share the cursor timestamp with a smaller id, then
// every row with an older timestamp. Concatenating both keeps the order.
func (s *Store) adminPageRows(ctx context.Context, table string, wheres []string,
	sortColumn string, limit int, after string) ([]Row, error) {
	pageSize := adminLimit(limit)
	order := sortColumn + ":desc,id:desc"
	if after == "" {
		return s.rows(ctx, table, wheres, order, pageSize+1)
	}
	sortValue, id, err := splitAdminCursor(after)
	if err != nil {
		return nil, err
	}
	sameTime, err := s.rows(ctx, table, appended(wheres,
		sortColumn+"="+sortValue, "id<"+id), order, pageSize+1)
	if err != nil {
		return nil, err
	}
	if len(sameTime) > pageSize {
		return sameTime, nil
	}
	older, err := s.rows(ctx, table, appended(wheres,
		sortColumn+"<"+sortValue), order, pageSize+1)
	if err != nil {
		return nil, err
	}
	merged := append(sameTime, older...)
	if len(merged) > pageSize+1 {
		merged = merged[:pageSize+1]
	}
	return merged, nil
}

// appended returns a new filter list: shared filters plus the given ones.
func appended(wheres []string, extra ...string) []string {
	merged := make([]string, 0, len(wheres)+len(extra))
	merged = append(merged, wheres...)
	return append(merged, extra...)
}

func splitAdminCursor(after string) (sortValue, id string, err error) {
	sortValue, id, found := strings.Cut(after, adminCursorSeparator)
	if !found || sortValue == "" || id == "" {
		return "", "", errorf(codeUsage,
			"el cursor de continuación no es válido; usa el next de la respuesta")
	}
	return sortValue, id, nil
}

// SessionInfo is one session as administrative inspection returns it.
type SessionInfo struct {
	ID        string `json:"id"`
	AgentID   string `json:"agent_id"`
	Source    string `json:"source"`
	Goal      string `json:"goal"`
	Status    string `json:"status"`
	StartedAt string `json:"started_at"`
	EndedAt   string `json:"ended_at"`
	Summary   string `json:"summary"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// ObservationInfo is one observation (a memory or a decision) as inspection
// returns it. The supersession chain stays visible through SupersededBy.
type ObservationInfo struct {
	ID           string `json:"id"`
	SessionID    string `json:"session_id"`
	AgentID      string `json:"agent_id"`
	Source       string `json:"source"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Body         string `json:"body"`
	Rationale    string `json:"rationale"`
	Alternatives string `json:"alternatives"`
	Consequences string `json:"consequences"`
	TopicKey     string `json:"topic_key"`
	Confidence   string `json:"confidence"`
	Status       string `json:"status"`
	SupersededBy string `json:"superseded_by"`
	ReviewAfter  string `json:"review_after"`
	OriginRef    string `json:"origin_ref"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// PreferenceInfo is one preference as administrative inspection returns it.
type PreferenceInfo struct {
	ID           string `json:"id"`
	SessionID    string `json:"session_id"`
	AgentID      string `json:"agent_id"`
	Source       string `json:"source"`
	PrefKey      string `json:"pref_key"`
	Value        string `json:"value"`
	Rationale    string `json:"rationale"`
	Status       string `json:"status"`
	SupersededBy string `json:"superseded_by"`
	ReviewAfter  string `json:"review_after"`
	OriginRef    string `json:"origin_ref"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// CheckpointInfo is one checkpoint as inspection returns it.
type CheckpointInfo struct {
	ID            string `json:"id"`
	SessionID     string `json:"session_id"`
	AgentID       string `json:"agent_id"`
	Source        string `json:"source"`
	Goal          string `json:"goal"`
	State         string `json:"state"`
	NextSteps     string `json:"next_steps"`
	Files         string `json:"files"`
	OpenQuestions string `json:"open_questions"`
	Status        string `json:"status"`
	SupersededBy  string `json:"superseded_by"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// ConfidenceChange is one in-place confidence correction. It keeps the
// observation's origin separate from the corrector: the corrector's session is
// nullable because correct opens none and must not invent one.
type ConfidenceChange struct {
	ID              string  `json:"id"`
	ObservationID   string  `json:"observation_id"`
	OldConfidence   string  `json:"old_confidence"`
	NewConfidence   string  `json:"new_confidence"`
	ContentHash     string  `json:"content_hash"`
	AgentID         string  `json:"agent_id"`
	Source          string  `json:"source"`
	SessionID       *string `json:"session_id"`
	OriginAgentID   string  `json:"origin_agent_id"`
	OriginSource    string  `json:"origin_source"`
	OriginSessionID string  `json:"origin_session_id"`
	ChangedAt       string  `json:"changed_at"`
}

func adminLimit(limit int) int {
	if limit <= 0 {
		return adminDefaultLimit
	}
	return min(limit, adminMaxLimit)
}

// rowByID reads one row by primary key or fails with E_NOT_FOUND.
func (s *Store) rowByID(ctx context.Context, table, id string) (Row, error) {
	found, err := s.rows(ctx, table, []string{"id=" + id}, "", 1)
	if err != nil {
		return Row{}, err
	}
	if len(found) == 0 {
		return Row{}, errorf(codeNotFound, "no existe la fila %s/%s", table, id)
	}
	return found[0], nil
}

// ListSessions returns one page of sessions ordered by start time and id,
// descending, filtered by status when given. after is the cursor from the
// previous page (next in the response).
func (s *Store) ListSessions(ctx context.Context, status string, limit int,
	after string) (AdminPage[SessionInfo], error) {
	wheres := []string{}
	if status != "" {
		wheres = append(wheres, "status="+status)
	}
	found, err := s.adminPageRows(ctx, "sessions", wheres, "started_at", limit, after)
	if err != nil {
		return AdminPage[SessionInfo]{}, err
	}
	return adminPage(found, adminLimit(limit), "started_at", sessionInfoOf), nil
}

func sessionInfoOf(values map[string]string) SessionInfo {
	return SessionInfo{
		ID: values["id"], AgentID: values["agent_id"], Source: values["source"],
		Goal: values["goal"], Status: values["status"],
		StartedAt: values["started_at"], EndedAt: values["ended_at"],
		Summary: values["summary"], CreatedAt: values["created_at"],
		UpdatedAt: values["updated_at"],
	}
}

// GetSession returns one session by identifier.
func (s *Store) GetSession(ctx context.Context, id string) (SessionInfo, error) {
	row, err := s.rowByID(ctx, "sessions", id)
	if err != nil {
		return SessionInfo{}, err
	}
	return sessionInfoOf(row.Values()), nil
}

// ListObservations returns one page of observations ordered by creation time
// and id, descending, with optional status and session filters. after is the
// cursor from the previous page (next in the response).
func (s *Store) ListObservations(ctx context.Context, status, session string,
	limit int, after string) (AdminPage[ObservationInfo], error) {
	wheres := []string{}
	if status != "" {
		wheres = append(wheres, "status="+status)
	}
	if session != "" {
		wheres = append(wheres, "session_id="+session)
	}
	return s.observationList(ctx, wheres, limit, after)
}

// ListDecisions returns one page of decisions ordered by creation time and id,
// descending, with optional status and topic filters.
func (s *Store) ListDecisions(ctx context.Context, status, topic string,
	limit int, after string) (AdminPage[ObservationInfo], error) {
	wheres := []string{"kind=decision"}
	if status != "" {
		wheres = append(wheres, "status="+status)
	}
	if topic != "" {
		wheres = append(wheres, "topic_key="+topic)
	}
	return s.observationList(ctx, wheres, limit, after)
}

func (s *Store) observationList(ctx context.Context, wheres []string,
	limit int, after string) (AdminPage[ObservationInfo], error) {
	found, err := s.adminPageRows(ctx, "observations", wheres, "created_at", limit, after)
	if err != nil {
		return AdminPage[ObservationInfo]{}, err
	}
	return adminPage(found, adminLimit(limit), "created_at", observationInfoOf), nil
}

func observationInfoOf(values map[string]string) ObservationInfo {
	return ObservationInfo{
		ID: values["id"], SessionID: values["session_id"], AgentID: values["agent_id"],
		Source: values["source"], Kind: values["kind"], Title: values["title"],
		Body: values["body"], Rationale: values["rationale"],
		Alternatives: values["alternatives"], Consequences: values["consequences"],
		TopicKey: values["topic_key"], Confidence: values["confidence"],
		Status: values["status"], SupersededBy: values["superseded_by"],
		ReviewAfter: values["review_after"], OriginRef: values["origin_ref"],
		CreatedAt: values["created_at"], UpdatedAt: values["updated_at"],
	}
}

// GetObservation returns one observation or decision by identifier.
func (s *Store) GetObservation(ctx context.Context, id string) (ObservationInfo, error) {
	row, err := s.rowByID(ctx, "observations", id)
	if err != nil {
		return ObservationInfo{}, err
	}
	return observationInfoOf(row.Values()), nil
}

// GetDecision returns one decision by identifier. A non-decision id is
// E_NOT_FOUND, so the decision resource never leaks another observation kind.
func (s *Store) GetDecision(ctx context.Context, id string) (ObservationInfo, error) {
	row, err := s.rowByID(ctx, "observations", id)
	if err != nil {
		return ObservationInfo{}, err
	}
	values := row.Values()
	if values["kind"] != "decision" {
		return ObservationInfo{}, errorf(codeNotFound, "no existe una decisión %s", id)
	}
	return observationInfoOf(values), nil
}

// ListPreferences returns one page of preferences ordered by creation time and
// id, descending, filtered by status when given.
func (s *Store) ListPreferences(ctx context.Context, status string, limit int,
	after string) (AdminPage[PreferenceInfo], error) {
	wheres := []string{}
	if status != "" {
		wheres = append(wheres, "status="+status)
	}
	found, err := s.adminPageRows(ctx, "preferences", wheres, "created_at", limit, after)
	if err != nil {
		return AdminPage[PreferenceInfo]{}, err
	}
	return adminPage(found, adminLimit(limit), "created_at", preferenceInfoOf), nil
}

func preferenceInfoOf(values map[string]string) PreferenceInfo {
	return PreferenceInfo{
		ID: values["id"], SessionID: values["session_id"], AgentID: values["agent_id"],
		Source: values["source"], PrefKey: values["pref_key"], Value: values["value"],
		Rationale: values["rationale"], Status: values["status"],
		SupersededBy: values["superseded_by"], ReviewAfter: values["review_after"],
		OriginRef: values["origin_ref"], CreatedAt: values["created_at"],
		UpdatedAt: values["updated_at"],
	}
}

// GetPreference returns one preference by identifier.
func (s *Store) GetPreference(ctx context.Context, id string) (PreferenceInfo, error) {
	row, err := s.rowByID(ctx, "preferences", id)
	if err != nil {
		return PreferenceInfo{}, err
	}
	return preferenceInfoOf(row.Values()), nil
}

// ListCheckpoints returns one page of checkpoints ordered by creation time and
// id, descending. With a session it is that session's replacement history,
// superseded rows included.
func (s *Store) ListCheckpoints(ctx context.Context, session, status string,
	limit int, after string) (AdminPage[CheckpointInfo], error) {
	wheres := []string{}
	if session != "" {
		wheres = append(wheres, "session_id="+session)
	}
	if status != "" {
		wheres = append(wheres, "status="+status)
	}
	found, err := s.adminPageRows(ctx, "checkpoints", wheres, "created_at", limit, after)
	if err != nil {
		return AdminPage[CheckpointInfo]{}, err
	}
	return adminPage(found, adminLimit(limit), "created_at", checkpointInfoOf), nil
}

func checkpointInfoOf(values map[string]string) CheckpointInfo {
	return CheckpointInfo{
		ID: values["id"], SessionID: values["session_id"], AgentID: values["agent_id"],
		Source: values["source"], Goal: values["goal"], State: values["state"],
		NextSteps: values["next_steps"], Files: values["files"],
		OpenQuestions: values["open_questions"], Status: values["status"],
		SupersededBy: values["superseded_by"], CreatedAt: values["created_at"],
		UpdatedAt: values["updated_at"],
	}
}

// GetCheckpoint returns one checkpoint by identifier.
func (s *Store) GetCheckpoint(ctx context.Context, id string) (CheckpointInfo, error) {
	row, err := s.rowByID(ctx, "checkpoints", id)
	if err != nil {
		return CheckpointInfo{}, err
	}
	return checkpointInfoOf(row.Values()), nil
}

// ListConfidenceHistory returns one page of confidence changes for an
// observation, newest first. The additive history table must exist.
func (s *Store) ListConfidenceHistory(ctx context.Context, observationID string,
	limit int, after string) (AdminPage[ConfidenceChange], error) {
	supported, err := s.hasConfidenceHistory(ctx)
	if err != nil {
		return AdminPage[ConfidenceChange]{}, err
	}
	if !supported {
		return AdminPage[ConfidenceChange]{}, errorf(codeNotFound,
			"la base no tiene historial de certeza; habilítalo con `bash init.sh --migrate`")
	}
	found, err := s.adminPageRows(ctx, "observation_confidence_history",
		[]string{"observation_id=" + observationID}, "changed_at", limit, after)
	if err != nil {
		return AdminPage[ConfidenceChange]{}, err
	}
	return adminPage(found, adminLimit(limit), "changed_at", confidenceChangeOf), nil
}

func confidenceChangeOf(values map[string]string) ConfidenceChange {
	var sessionID *string
	if text := values["session_id"]; text != "" {
		sessionID = &text
	}
	return ConfidenceChange{
		ID: values["id"], ObservationID: values["observation_id"],
		OldConfidence: values["old_confidence"], NewConfidence: values["new_confidence"],
		ContentHash: values["content_hash"], AgentID: values["agent_id"],
		Source: values["source"], SessionID: sessionID,
		OriginAgentID: values["origin_agent_id"], OriginSource: values["origin_source"],
		OriginSessionID: values["origin_session_id"], ChangedAt: values["changed_at"],
	}
}

// hasConfidenceHistory reports whether the additive table exists with the new
// shape. Reading sqlite_master accepts a missing table as a capability gap and
// rejects an old or homonymous malformed table, so callers point to --migrate.
func (s *Store) hasConfidenceHistory(ctx context.Context) (bool, error) {
	found, err := s.rows(ctx, "sqlite_master",
		[]string{"type=table", "name=observation_confidence_history"}, "name", 1)
	if err != nil {
		return false, err
	}
	if len(found) == 0 {
		return false, nil
	}
	definition := found[0].Values()["sql"]
	return strings.Contains(definition, "origin_agent_id") &&
		strings.Contains(definition, "origin_source") &&
		strings.Contains(definition, "origin_session_id"), nil
}

// correctConfidence updates confidence in place and appends the previous value
// to the history in the same transaction. The observation id and the canonical
// content hash stay untouched, so existing references and hash parity hold.
func (s *Store) correctConfidence(ctx context.Context, previous Row,
	values map[string]string, newConfidence string) (string, string, error) {
	targetID := values["id"]
	timestamp := s.now()
	historyID := newID(s.Now())
	operations := []any{
		map[string]any{
			"op": "write", "path": s.aliasPath("observations") + "/" + targetID,
			"if_match": previous.ETag,
			"data": map[string]any{
				"confidence": newConfidence,
				"updated_at": timestamp,
			},
		},
		map[string]any{
			"op": "touch", "path": s.aliasPath("observation_confidence_history"),
			"data": map[string]any{
				"id": historyID, "observation_id": targetID,
				"old_confidence": values["confidence"], "new_confidence": newConfidence,
				"content_hash": values["content_hash"],
				// Corrector: known agent, no session because correct opens none.
				"agent_id": s.AgentID, "source": "agent", "session_id": nil,
				// Memory origin, kept separate from the corrector.
				"origin_agent_id": values["agent_id"], "origin_source": values["source"],
				"origin_session_id": values["session_id"],
				"changed_at":        timestamp,
			},
		},
	}
	if err := s.batch(ctx, operations); err != nil {
		return "", "", err
	}
	return "corrected", targetID, nil
}

// ReplaceObservation corrects a memory: the corrected copy is inserted and the
// previous row is marked superseded in one batch, so the old content stays
// readable. A confidence-only change updates the row and appends its history.
// The result is created with the new id, corrected in place, or existing when
// nothing changed.
func (s *Store) ReplaceObservation(ctx context.Context, id string, change Observation) (string, string, error) {
	previous, err := s.rowByID(ctx, "observations", id)
	if err != nil {
		return "", "", err
	}
	if kind := previous.Values()["kind"]; kind == "decision" {
		return "", "", errorf(codeConstraint,
			"la fila %s es una decisión; sustitúyela con resource=decision", id)
	}
	return s.replaceObservation(ctx, previous, change)
}

// ReplaceDecision supersedes a decision with a corrected copy. Topic and
// rationale are inherited when omitted; the previous decision keeps its own
// content and its link to the replacement. A confidence-only change updates
// the row and appends its history instead of superseding it.
func (s *Store) ReplaceDecision(ctx context.Context, id string, change Observation) (string, string, error) {
	previous, err := s.rowByID(ctx, "observations", id)
	if err != nil {
		return "", "", err
	}
	if kind := previous.Values()["kind"]; kind != "decision" {
		return "", "", errorf(codeConstraint,
			"la fila %s es un recuerdo, no una decisión; corrígela con resource=observation", id)
	}
	return s.replaceObservation(ctx, previous, change)
}

func (s *Store) replaceObservation(ctx context.Context, previous Row, change Observation) (string, string, error) {
	values := previous.Values()
	targetID := values["id"]
	switch status := values["status"]; status {
	case "active", "needs_review":
	default:
		return "", "", errorf(codeConstraint,
			"la fila %s está %s; solo se sustituye una fila activa o en revisión",
			targetID, status)
	}
	title, err := requireText(change.Title, "--title")
	if err != nil {
		return "", "", err
	}
	body, err := requireText(change.Body, "--body")
	if err != nil {
		return "", "", err
	}
	kind := values["kind"]
	rationale := inherit(change.Rationale, values["rationale"])
	alternatives := inherit(change.Alternatives, values["alternatives"])
	consequences := inherit(change.Consequences, values["consequences"])
	topic := inherit(change.Topic, values["topic_key"])
	if kind == "decision" && (topic == "" || rationale == "") {
		return "", "", errorf(codeConstraint, "una decisión exige topic y rationale no vacíos")
	}
	content := map[string]any{
		"kind": kind, "title": title, "body": body,
		"rationale": rationale, "alternatives": alternatives,
		"consequences": consequences, "topic_key": topic,
	}
	digest, err := ContentHash("observations", content)
	if err != nil {
		return "", "", err
	}
	existing, err := s.rows(ctx, "observations", []string{"content_hash=" + digest}, "", 1)
	if err != nil {
		return "", "", err
	}
	if len(existing) > 0 {
		existingID := valuesID(existing[0])
		if existingID == targetID {
			requested := strings.TrimSpace(change.Confidence)
			if requested == "" || requested == values["confidence"] {
				return "existing", targetID, nil
			}
			supported, err := s.hasConfidenceHistory(ctx)
			if err != nil {
				return "", "", err
			}
			if !supported {
				return "", "", errorf(codeConstraint,
					"la base no tiene historial de certeza; habilítalo con "+
						"`bash init.sh --migrate` antes de corregir solo confidence")
			}
			return s.correctConfidence(ctx, previous, values, requested)
		}
		return "", "", errorf(codeConstraint,
			"ya existe una fila con ese contenido (%s); no se creó otra", existingID)
	}
	confidence := strings.TrimSpace(change.Confidence)
	if confidence == "" {
		confidence = values["confidence"]
	}
	if confidence == "" {
		confidence = "confirmed"
	}
	// The copy keeps the origin of the knowledge: inheriting only the session
	// while claiming the current agent or source would falsify the session and
	// its author. The supersession chain still records that a correction happened.
	agentID := values["agent_id"]
	if agentID == "" {
		agentID = s.AgentID
	}
	source := values["source"]
	if source == "" {
		source = "agent"
	}
	timestamp := s.now()
	replacementID := newID(s.Now())
	record := map[string]any{
		"id": replacementID, "session_id": values["session_id"],
		"agent_id": agentID, "source": source, "kind": kind,
		"title": title, "body": body,
		"rationale": nullable(rationale), "alternatives": nullable(alternatives),
		"consequences": nullable(consequences), "topic_key": nullable(topic),
		"confidence": confidence, "status": "active", "duplicate_count": 1,
		"last_seen_at": timestamp, "content_hash": digest,
		"review_after": nullable(values["review_after"]),
		"origin_ref":   nullable(values["origin_ref"]),
		"created_at":   timestamp, "updated_at": timestamp,
	}
	operations := []any{}
	if kind == "decision" {
		// The absence check and the writes share the batch transaction, so a
		// decision inserted by another writer before this transaction is seen
		// and the batch rolls back. The target itself is excluded.
		operations = append(operations, map[string]any{
			"op":   "assert_absent",
			"path": s.aliasPath("observations"),
			"where": []string{
				"kind=decision", "topic_key=" + topic,
				"status=active", "id!=" + targetID,
			},
			"message": "ya hay otra decisión activa para el tema '" + topic +
				"'; sustitúyela primero",
		})
	}
	// The previous row is superseded before the replacement is inserted: the
	// partial unique index on active decisions forbids two at any point.
	operations = append(operations,
		map[string]any{
			"op": "write", "path": s.aliasPath("observations") + "/" + targetID,
			"if_match": previous.ETag,
			"data": map[string]any{
				"status": "superseded", "superseded_by": replacementID,
				"updated_at": timestamp,
			},
		},
		map[string]any{"op": "touch", "path": s.aliasPath("observations"), "data": record},
	)
	if err := s.batch(ctx, operations); err != nil {
		var contract *Error
		if errors.As(err, &contract) && contract.Code == codeConstraint {
			// A concurrent writer may have inserted the same content first.
			found, readErr := s.rows(ctx, "observations",
				[]string{"content_hash=" + digest}, "", 1)
			if readErr != nil {
				return "", "", readErr
			}
			if len(found) > 0 {
				return "", "", errorf(codeConstraint,
					"ya existe una fila con ese contenido (%s); no se creó otra",
					valuesID(found[0]))
			}
		}
		return "", "", err
	}
	return "created", replacementID, nil
}

// inherit keeps the previous text when the change leaves the field empty.
func inherit(change, previous string) string {
	if text := strings.TrimSpace(change); text != "" {
		return text
	}
	return strings.TrimSpace(previous)
}

// DeactivateObservation marks a memory obsolete without deleting it.
func (s *Store) DeactivateObservation(ctx context.Context, id string) (string, error) {
	return s.deactivateObservation(ctx, id, false)
}

// DeactivateDecision revokes a decision without deleting it.
func (s *Store) DeactivateDecision(ctx context.Context, id string) (string, error) {
	return s.deactivateObservation(ctx, id, true)
}

// DeactivatePreference marks a preference obsolete without deleting it.
func (s *Store) DeactivatePreference(ctx context.Context, id string) (string, error) {
	row, err := s.rowByID(ctx, "preferences", id)
	if err != nil {
		return "", err
	}
	return s.deactivateRow(ctx, "preferences", row)
}

func (s *Store) deactivateObservation(ctx context.Context, id string, decision bool) (string, error) {
	row, err := s.rowByID(ctx, "observations", id)
	if err != nil {
		return "", err
	}
	if isDecision := row.Values()["kind"] == "decision"; isDecision != decision {
		if decision {
			return "", errorf(codeConstraint, "la fila %s no es una decisión", id)
		}
		return "", errorf(codeConstraint,
			"la fila %s es una decisión; revócala con resource=decision", id)
	}
	return s.deactivateRow(ctx, "observations", row)
}

func (s *Store) deactivateRow(ctx context.Context, table string, row Row) (string, error) {
	id := row.Values()["id"]
	switch status := row.Values()["status"]; status {
	case "active", "needs_review":
	case "obsolete":
		return "existing", nil
	default:
		return "", errorf(codeConstraint,
			"la fila %s está %s; no se puede desactivar", id, status)
	}
	timestamp := s.now()
	if err := s.write(ctx, s.aliasPath(table)+"/"+id, row.ETag, map[string]any{
		"status": "obsolete", "updated_at": timestamp,
	}); err != nil {
		return "", err
	}
	return "deactivated", nil
}
