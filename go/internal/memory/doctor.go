package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
)

// DoctorReport is the outcome of a read-only diagnosis of one ACM database.
// Healthy is true only when Incidents is empty: an open session is reported,
// never counted as an anomaly.
type DoctorReport struct {
	Path         string           `json:"path"`
	Accessible   bool             `json:"accessible"`
	Access       string           `json:"access"` // ok, missing, unreadable, not_a_file
	Integrity    string           `json:"integrity"`
	Schema       DoctorSchema     `json:"schema"`
	ForeignKeys  string           `json:"foreign_keys"`
	Statistics   DoctorStatistics `json:"statistics"`
	OpenSessions []DoctorSession  `json:"open_sessions"`
	Incidents    []DoctorIncident `json:"incidents"`
	Healthy      bool             `json:"healthy"`
}

// DoctorSchema is the compatibility verdict of the stored schema.
type DoctorSchema struct {
	Version    string `json:"version"`
	Compatible bool   `json:"compatible"`
}

// DoctorStatistics are the row counts of the stored entities. Available is
// false when the schema is incomplete or a count could not be read.
type DoctorStatistics struct {
	Available    bool `json:"available"`
	Sessions     int  `json:"sessions"`
	Observations int  `json:"observations"`
	Checkpoints  int  `json:"checkpoints"`
	Preferences  int  `json:"preferences"`
}

// DoctorSession is one open session; it is useful state, not an incident.
type DoctorSession struct {
	ID        string `json:"id"`
	AgentID   string `json:"agent_id"`
	Goal      string `json:"goal"`
	StartedAt string `json:"started_at"`
}

// DoctorIncident is one detected anomaly. The code is stable and the details
// are bounded.
type DoctorIncident struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Details []string `json:"details,omitempty"`
}

// Incident codes are part of the doctor contract.
const (
	incidentDatabaseMissing          = "database_missing"
	incidentDatabaseUnreadable       = "database_unreadable"
	incidentDatabaseNotFile          = "database_not_a_file"
	incidentIntegrityFailed          = "integrity_failed"
	incidentSchemaUnavailable        = "schema_unavailable"
	incidentSchemaMissingTable       = "schema_missing_table"
	incidentSchemaMissingColumn      = "schema_missing_column"
	incidentSchemaMissingForeignKey  = "schema_missing_foreign_key"
	incidentSchemaMissingUnique      = "schema_missing_unique"
	incidentSchemaVersionMissing     = "schema_version_missing"
	incidentSchemaVersionUnsupported = "schema_version_unsupported"
	incidentForeignKeyViolation      = "foreign_key_violation"
	incidentForeignKeyUnavailable    = "foreign_key_unavailable"
	incidentStatisticsUnavailable    = "statistics_unavailable"
	incidentOpenSessionsUnavailable  = "open_sessions_unavailable"
)

const doctorSchemaVersion = "1"

// doctorTables is the v1 schema the binary expects, in declaration order.
var doctorTables = []struct {
	name    string
	columns []string
}{
	{"meta", []string{"id", "name", "value", "updated_at"}},
	{"sessions", []string{
		"id", "agent_id", "source", "goal", "status", "started_at", "ended_at",
		"summary", "created_at", "updated_at",
	}},
	{"observations", []string{
		"id", "session_id", "agent_id", "source", "kind", "title", "body",
		"rationale", "alternatives", "consequences", "topic_key", "confidence",
		"status", "review_after", "superseded_by", "duplicate_count",
		"last_seen_at", "content_hash", "origin_ref", "created_at", "updated_at",
	}},
	{"checkpoints", []string{
		"id", "session_id", "agent_id", "source", "goal", "state", "next_steps",
		"files", "open_questions", "status", "superseded_by", "content_hash",
		"created_at", "updated_at",
	}},
	{"preferences", []string{
		"id", "session_id", "agent_id", "source", "pref_key", "value",
		"rationale", "status", "review_after", "superseded_by", "content_hash",
		"origin_ref", "created_at", "updated_at",
	}},
}

// doctorForeignKey is one essential relationship of the v1 schema. The
// superseded_by references are self-references that keep the substitution
// chain traceable.
type doctorForeignKey struct {
	table        string
	column       string
	parentTable  string
	parentColumn string
}

var doctorExpectedForeignKeys = []doctorForeignKey{
	{"observations", "session_id", "sessions", "id"},
	{"observations", "superseded_by", "observations", "id"},
	{"checkpoints", "session_id", "sessions", "id"},
	{"checkpoints", "superseded_by", "checkpoints", "id"},
	{"preferences", "session_id", "sessions", "id"},
	{"preferences", "superseded_by", "preferences", "id"},
}

// doctorUniqueColumns are the exact single-column UNIQUE guarantees the
// producer relies on to consolidate instead of duplicating a capture.
var doctorUniqueColumns = []struct {
	table  string
	column string
}{
	{"observations", "content_hash"},
	{"checkpoints", "content_hash"},
	{"preferences", "content_hash"},
}

// Doctor diagnoses <ACM_HOME or cwd>/.agent-memory/memory.db without writing
// to it: SQLite opens in mode=ro and query_only, and a missing file is
// reported, never created. A missing, unreadable or incompatible database is
// described in the result; the function never repairs anything.
func Doctor(ctx context.Context, getenv func(string) string) DoctorReport {
	if getenv == nil {
		getenv = os.Getenv
	}
	path, err := doctorDatabasePath(getenv)
	report := DoctorReport{
		Path:         path,
		Access:       "missing",
		Integrity:    "skipped",
		ForeignKeys:  "skipped",
		OpenSessions: []DoctorSession{},
		Incidents:    []DoctorIncident{},
	}
	if err != nil {
		report.Access = "unreadable"
		report.Incidents = append(report.Incidents, DoctorIncident{
			Code: incidentDatabaseUnreadable, Message: err.Error(),
		})
		return report
	}

	info, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		report.Incidents = append(report.Incidents, DoctorIncident{
			Code: incidentDatabaseMissing,
			Message: "no existe la base " + path +
				"; inicialízala con `bash init.sh`",
		})
		return report
	case err != nil:
		report.Access = "unreadable"
		report.Incidents = append(report.Incidents, DoctorIncident{
			Code: incidentDatabaseUnreadable, Message: err.Error(),
		})
		return report
	case info.IsDir():
		report.Access = "not_a_file"
		report.Incidents = append(report.Incidents, DoctorIncident{
			Code:    incidentDatabaseNotFile,
			Message: path + " es un directorio, no una base SQLite",
		})
		return report
	}

	db, err := openReadOnly(ctx, path)
	if err != nil {
		report.Access = "unreadable"
		report.Incidents = append(report.Incidents, DoctorIncident{
			Code: incidentDatabaseUnreadable, Message: err.Error(),
		})
		return report
	}
	defer func() { _ = db.Close() }()
	report.Access = "ok"
	report.Accessible = true

	report.Integrity, report.Incidents = doctorIntegrity(ctx, db, report.Incidents)
	report.Schema, report.Incidents = doctorSchemaCheck(ctx, db, report.Incidents)
	report.ForeignKeys, report.Incidents = doctorForeignKeys(ctx, db, report.Incidents)
	report.Statistics, report.Incidents = doctorStatistics(ctx, db, report.Incidents)
	report.OpenSessions, report.Incidents = doctorOpenSessions(ctx, db, report.Incidents)
	report.Healthy = len(report.Incidents) == 0
	return report
}

func doctorDatabasePath(getenv func(string) string) (string, error) {
	home := getenv("ACM_HOME")
	if home == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("no se pudo resolver el directorio actual: %w", err)
		}
		home = cwd
	}
	return filepath.Join(home, ".agent-memory", "memory.db"), nil
}

// openReadOnly opens an existing database without creation or writes.
func openReadOnly(ctx context.Context, path string) (*sql.DB, error) {
	query := url.Values{}
	query.Set("mode", "ro")
	query.Add("_pragma", "query_only(1)")
	query.Add("_pragma", "busy_timeout(2000)")
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func doctorIntegrity(ctx context.Context, db *sql.DB, incidents []DoctorIncident) (string, []DoctorIncident) {
	rows, err := db.QueryContext(ctx, "PRAGMA quick_check")
	if err != nil {
		return "failed", append(incidents, DoctorIncident{
			Code: incidentIntegrityFailed, Message: err.Error(),
		})
	}
	defer rows.Close()
	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "failed", append(incidents, DoctorIncident{
				Code: incidentIntegrityFailed, Message: err.Error(),
			})
		}
		problems = append(problems, line)
	}
	if err := rows.Err(); err != nil {
		return "failed", append(incidents, DoctorIncident{
			Code: incidentIntegrityFailed, Message: err.Error(),
		})
	}
	if len(problems) == 1 && problems[0] == "ok" {
		return "ok", incidents
	}
	return "failed", append(incidents, DoctorIncident{
		Code:    incidentIntegrityFailed,
		Message: fmt.Sprintf("quick_check devolvió %d incidencias", len(problems)),
		Details: limitDetails(problems),
	})
}

// doctorSchemaCheck verifies the expected tables, columns, essential
// constraints and the schema_version row. Extra tables, columns or equivalent
// indexes are compatible additions.
func doctorSchemaCheck(ctx context.Context, db *sql.DB,
	incidents []DoctorIncident) (DoctorSchema, []DoctorIncident) {
	schema := DoctorSchema{}
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		return schema, append(incidents, DoctorIncident{
			Code: incidentSchemaUnavailable, Message: err.Error(),
		})
	}
	present := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return schema, append(incidents, DoctorIncident{
				Code: incidentSchemaUnavailable, Message: err.Error(),
			})
		}
		present[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return schema, append(incidents, DoctorIncident{
			Code: incidentSchemaUnavailable, Message: err.Error(),
		})
	}
	_ = rows.Close()

	before := len(incidents)
	columnsByTable := map[string][]column{}
	for _, table := range doctorTables {
		if !present[table.name] {
			incidents = append(incidents, DoctorIncident{
				Code:    incidentSchemaMissingTable,
				Message: fmt.Sprintf("falta la tabla %q", table.name),
			})
			continue
		}
		columns, err := tableColumns(ctx, db, table.name)
		if err != nil {
			incidents = append(incidents, DoctorIncident{
				Code: incidentSchemaUnavailable,
				Message: fmt.Sprintf("no se pudo leer la tabla %q: %v",
					table.name, err),
			})
			continue
		}
		var missing []string
		for _, name := range table.columns {
			if !hasColumn(columns, name) {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			incidents = append(incidents, DoctorIncident{
				Code:    incidentSchemaMissingColumn,
				Message: fmt.Sprintf("la tabla %q no tiene las columnas esperadas", table.name),
				Details: missing,
			})
		}
		columnsByTable[table.name] = columns
	}

	if present["meta"] {
		columns, err := tableColumns(ctx, db, "meta")
		if err == nil && hasColumn(columns, "name") && hasColumn(columns, "value") {
			err := db.QueryRowContext(ctx,
				`SELECT value FROM "meta" WHERE name = 'schema_version'`).Scan(&schema.Version)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				incidents = append(incidents, DoctorIncident{
					Code:    incidentSchemaVersionMissing,
					Message: `meta no contiene la fila schema_version`,
				})
			case err != nil:
				incidents = append(incidents, DoctorIncident{
					Code:    incidentSchemaUnavailable,
					Message: fmt.Sprintf("no se pudo leer schema_version: %v", err),
				})
			case schema.Version != doctorSchemaVersion:
				incidents = append(incidents, DoctorIncident{
					Code: incidentSchemaVersionUnsupported,
					Message: fmt.Sprintf("schema_version %q no es compatible; se espera %q",
						schema.Version, doctorSchemaVersion),
					Details: []string{schema.Version},
				})
			}
		}
	}

	incidents = doctorConstraintCheck(ctx, db, present, columnsByTable, incidents)
	schema.Compatible = len(incidents) == before
	return schema, incidents
}

// doctorConstraintCheck verifies the essential relationships and the exact
// UNIQUE(content_hash) guarantee. It accepts any equivalent index or implicit
// parent key, so a valid v1 database is never rejected.
func doctorConstraintCheck(ctx context.Context, db *sql.DB, present map[string]bool,
	columnsByTable map[string][]column, incidents []DoctorIncident) []DoctorIncident {
	for _, foreignKey := range doctorExpectedForeignKeys {
		columns, ok := columnsByTable[foreignKey.table]
		if !ok || !hasColumn(columns, foreignKey.column) || !present[foreignKey.parentTable] {
			continue
		}
		found, err := hasForeignKey(ctx, db, foreignKey)
		if err != nil {
			incidents = append(incidents, DoctorIncident{
				Code: incidentSchemaUnavailable,
				Message: fmt.Sprintf("no se pudo leer las claves foráneas de %q: %v",
					foreignKey.table, err),
			})
			continue
		}
		if !found {
			incidents = append(incidents, DoctorIncident{
				Code: incidentSchemaMissingForeignKey,
				Message: fmt.Sprintf("la tabla %q no declara la clave foránea %s -> %s(%s)",
					foreignKey.table, foreignKey.column,
					foreignKey.parentTable, foreignKey.parentColumn),
			})
		}
	}
	for _, unique := range doctorUniqueColumns {
		columns, ok := columnsByTable[unique.table]
		if !ok || !hasColumn(columns, unique.column) {
			continue
		}
		found, err := hasUniqueColumn(ctx, db, unique.table, unique.column)
		if err != nil {
			incidents = append(incidents, DoctorIncident{
				Code: incidentSchemaUnavailable,
				Message: fmt.Sprintf("no se pudo leer los índices de %q: %v",
					unique.table, err),
			})
			continue
		}
		if !found {
			incidents = append(incidents, DoctorIncident{
				Code: incidentSchemaMissingUnique,
				Message: fmt.Sprintf("la tabla %q no tiene una restricción UNIQUE sobre %q",
					unique.table, unique.column),
			})
		}
	}
	return incidents
}

// hasForeignKey accepts an explicit parent column or the implicit primary key
// SQLite allows, so both spellings of the same constraint count as present.
func hasForeignKey(ctx context.Context, db *sql.DB, want doctorForeignKey) (bool, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_list("+quoteIdent(want.table)+")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, seq int
		var parentTable, from string
		var to sql.NullString
		var onUpdate, onDelete, match string
		if err := rows.Scan(&id, &seq, &parentTable, &from, &to, &onUpdate, &onDelete,
			&match); err != nil {
			return false, err
		}
		if from != want.column || parentTable != want.parentTable {
			continue
		}
		if !to.Valid || to.String == "" || to.String == want.parentColumn {
			return true, nil
		}
	}
	return false, rows.Err()
}

// hasUniqueColumn accepts a table UNIQUE constraint or a unique index whose
// only column is the wanted one; a partial or composite unique index does not
// guarantee the invariant.
func hasUniqueColumn(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA index_list("+quoteIdent(table)+")")
	if err != nil {
		return false, err
	}
	var indexes []string
	for rows.Next() {
		var seq int
		var name, origin string
		var unique, partial int
		if err := rows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			_ = rows.Close()
			return false, err
		}
		if unique == 1 && partial == 0 {
			indexes = append(indexes, name)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return false, err
	}
	_ = rows.Close()

	for _, name := range indexes {
		info, err := db.QueryContext(ctx, "PRAGMA index_info("+quoteIdent(name)+")")
		if err != nil {
			return false, err
		}
		var columns []string
		for info.Next() {
			var seqno, cid int
			var columnName sql.NullString
			if err := info.Scan(&seqno, &cid, &columnName); err != nil {
				_ = info.Close()
				return false, err
			}
			columns = append(columns, columnName.String)
		}
		if err := info.Err(); err != nil {
			_ = info.Close()
			return false, err
		}
		_ = info.Close()
		if len(columns) == 1 && columns[0] == column {
			return true, nil
		}
	}
	return false, nil
}

func doctorForeignKeys(ctx context.Context, db *sql.DB,
	incidents []DoctorIncident) (string, []DoctorIncident) {
	var name string
	var rowID sql.NullInt64
	var parent string
	var foreignKeyID int
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return "unavailable", append(incidents, DoctorIncident{
			Code: incidentForeignKeyUnavailable, Message: err.Error(),
		})
	}
	defer rows.Close()
	var details []string
	count := 0
	for rows.Next() {
		if err := rows.Scan(&name, &rowID, &parent, &foreignKeyID); err != nil {
			return "unavailable", append(incidents, DoctorIncident{
				Code: incidentForeignKeyUnavailable, Message: err.Error(),
			})
		}
		count++
		if len(details) < 10 {
			row := "null"
			if rowID.Valid {
				row = fmt.Sprint(rowID.Int64)
			}
			details = append(details,
				fmt.Sprintf("%s rowid=%s -> %s (fk %d)", name, row, parent, foreignKeyID))
		}
	}
	if err := rows.Err(); err != nil {
		return "unavailable", append(incidents, DoctorIncident{
			Code: incidentForeignKeyUnavailable, Message: err.Error(),
		})
	}
	if count == 0 {
		return "ok", incidents
	}
	sort.Strings(details)
	return "violated", append(incidents, DoctorIncident{
		Code:    incidentForeignKeyViolation,
		Message: fmt.Sprintf("%d violaciones de integridad referencial", count),
		Details: details,
	})
}

// doctorStatistics counts the content tables that exist. Available is false
// when any expected table is missing or a count fails; the schema incidents
// explain which. Counts of present tables remain useful in a partial schema.
func doctorStatistics(ctx context.Context, db *sql.DB,
	incidents []DoctorIncident) (DoctorStatistics, []DoctorIncident) {
	stats := DoctorStatistics{}
	present := map[string]bool{}
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		return stats, append(incidents, DoctorIncident{
			Code: incidentStatisticsUnavailable, Message: err.Error(),
		})
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return stats, append(incidents, DoctorIncident{
				Code: incidentStatisticsUnavailable, Message: err.Error(),
			})
		}
		present[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return stats, append(incidents, DoctorIncident{
			Code: incidentStatisticsUnavailable, Message: err.Error(),
		})
	}
	_ = rows.Close()

	available := true
	for _, table := range doctorTables {
		if !present[table.name] {
			available = false
		}
	}
	counts := []struct {
		table string
		value *int
	}{
		{"sessions", &stats.Sessions},
		{"observations", &stats.Observations},
		{"checkpoints", &stats.Checkpoints},
		{"preferences", &stats.Preferences},
	}
	for _, count := range counts {
		if !present[count.table] {
			continue
		}
		if err := db.QueryRowContext(ctx,
			"SELECT count(*) FROM "+quoteIdent(count.table)).Scan(count.value); err != nil {
			available = false
			incidents = append(incidents, DoctorIncident{
				Code:    incidentStatisticsUnavailable,
				Message: fmt.Sprintf("no se pudo contar %s: %v", count.table, err),
			})
		}
	}
	stats.Available = available
	return stats, incidents
}

func doctorOpenSessions(ctx context.Context, db *sql.DB,
	incidents []DoctorIncident) ([]DoctorSession, []DoctorIncident) {
	columns, err := tableColumns(ctx, db, "sessions")
	if err != nil {
		return nil, incidents
	}
	for _, name := range []string{"id", "agent_id", "goal", "started_at", "status"} {
		if !hasColumn(columns, name) {
			return nil, incidents
		}
	}
	rows, err := db.QueryContext(ctx,
		`SELECT id, agent_id, goal, started_at FROM "sessions" WHERE status = 'open' ORDER BY id`)
	if err != nil {
		return nil, append(incidents, DoctorIncident{
			Code: incidentOpenSessionsUnavailable, Message: err.Error(),
		})
	}
	defer rows.Close()
	sessions := []DoctorSession{}
	for rows.Next() {
		var session DoctorSession
		if err := rows.Scan(&session.ID, &session.AgentID, &session.Goal,
			&session.StartedAt); err != nil {
			return nil, append(incidents, DoctorIncident{
				Code: incidentOpenSessionsUnavailable, Message: err.Error(),
			})
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, append(incidents, DoctorIncident{
			Code: incidentOpenSessionsUnavailable, Message: err.Error(),
		})
	}
	return sessions, incidents
}

// limitDetails bounds the diagnostic output; the message keeps the total.
func limitDetails(lines []string) []string {
	const limit = 10
	if len(lines) <= limit {
		return lines
	}
	kept := append([]string{}, lines[:limit]...)
	return append(kept, fmt.Sprintf("... y %d más", len(lines)-limit))
}
