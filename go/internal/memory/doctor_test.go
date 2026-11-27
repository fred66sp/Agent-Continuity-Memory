package memory

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// doctorHome returns an env getter that resolves ACM_HOME to home.
func doctorHome(home string) func(string) string {
	return func(name string) string {
		if name == "ACM_HOME" {
			return home
		}
		return ""
	}
}

func incidentCodes(report DoctorReport) map[string]bool {
	codes := make(map[string]bool, len(report.Incidents))
	for _, incident := range report.Incidents {
		codes[incident.Code] = true
	}
	return codes
}

func TestDoctorHealthyReport(t *testing.T) {
	store := tempStore(t)
	ctx := context.Background()
	if _, err := store.Start(ctx, "doctor-open", "diagnosticar la base"); err != nil {
		t.Fatalf("start: %v", err)
	}
	observation := Observation{Title: "Una idea", Body: "Un cuerpo"}
	if _, err := store.RecordObservation(ctx, "doctor-open", "learning", observation); err != nil {
		t.Fatalf("observation: %v", err)
	}
	if _, _, err := store.WriteCheckpoint(ctx, "doctor-open", "estado", "siguiente", "", ""); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if _, err := store.SetPreference(ctx, "doctor-open", "estilo", "breve", "", "human"); err != nil {
		t.Fatalf("preference: %v", err)
	}

	report := Doctor(ctx, os.Getenv)
	if !report.Healthy || len(report.Incidents) != 0 {
		t.Fatalf("healthy report: healthy=%v incidents=%v", report.Healthy, report.Incidents)
	}
	if !report.Accessible || report.Access != "ok" {
		t.Errorf("access: accessible=%v access=%q", report.Accessible, report.Access)
	}
	if report.Integrity != "ok" {
		t.Errorf("integrity: got %q, want ok", report.Integrity)
	}
	if !report.Schema.Compatible || report.Schema.Version != "1" {
		t.Errorf("schema: compatible=%v version=%q", report.Schema.Compatible, report.Schema.Version)
	}
	if report.ForeignKeys != "ok" {
		t.Errorf("foreign keys: got %q, want ok", report.ForeignKeys)
	}
	want := DoctorStatistics{Available: true, Sessions: 1, Observations: 1, Checkpoints: 1, Preferences: 1}
	if report.Statistics != want {
		t.Errorf("statistics: got %+v, want %+v", report.Statistics, want)
	}
	if len(report.OpenSessions) != 1 || report.OpenSessions[0].ID != "doctor-open" {
		t.Errorf("open sessions: %+v", report.OpenSessions)
	}
}

func TestDoctorMissingDatabaseDoesNotCreate(t *testing.T) {
	home := filepath.Join(t.TempDir(), "proyecto")
	report := Doctor(context.Background(), doctorHome(home))
	if report.Accessible || report.Healthy {
		t.Errorf("missing database: accessible=%v healthy=%v", report.Accessible, report.Healthy)
	}
	if !incidentCodes(report)[incidentDatabaseMissing] {
		t.Errorf("missing database incident: %+v", report.Incidents)
	}
	path := filepath.Join(home, ".agent-memory", "memory.db")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("doctor created or touched %s: %v", path, err)
	}
}

func TestDoctorCorruptDatabaseIsReportedAndPreserved(t *testing.T) {
	home := filepath.Join(t.TempDir(), "proyecto")
	memoryDir := filepath.Join(home, ".agent-memory")
	if err := os.MkdirAll(memoryDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(memoryDir, "memory.db")
	original := []byte("this is not a SQLite database")
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	report := Doctor(context.Background(), doctorHome(home))
	if report.Healthy || len(report.Incidents) == 0 {
		t.Fatalf("corrupt database: healthy=%v incidents=%+v", report.Healthy, report.Incidents)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(after) != string(original) {
		t.Errorf("doctor modified the database: got %q", after)
	}
	entries, err := os.ReadDir(memoryDir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "memory.db" {
		t.Errorf("doctor left files behind: %v", entries)
	}
}

func TestDoctorForeignKeyViolation(t *testing.T) {
	tempStore(t)
	ctx := context.Background()
	dbPath := filepath.Join(os.Getenv("ACM_HOME"), ".agent-memory", "memory.db")
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatalf("disable fk: %v", err)
	}
	_, err = db.Exec(`INSERT INTO preferences
		(id, session_id, agent_id, source, pref_key, value, content_hash, created_at, updated_at)
		VALUES ('orphan', 'no-such-session', 'test', 'agent', 'k', 'v',
		        'sha256:orphan', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatalf("insert orphan: %v", err)
	}
	_ = db.Close()

	report := Doctor(ctx, os.Getenv)
	if report.Healthy {
		t.Errorf("foreign key violation must be an incident: %+v", report)
	}
	if report.ForeignKeys != "violated" {
		t.Errorf("foreign keys: got %q, want violated", report.ForeignKeys)
	}
	if !incidentCodes(report)[incidentForeignKeyViolation] {
		t.Errorf("foreign key incident: %+v", report.Incidents)
	}
	if !report.Statistics.Available || report.Statistics.Preferences != 1 {
		t.Errorf("statistics: %+v", report.Statistics)
	}
}

// rebuildObservations replaces the observations table in a temp database so a
// test can drop constraints while keeping every expected column and the
// schema_version intact.
func rebuildObservations(t *testing.T, dbPath, ddl string, extra ...string) {
	t.Helper()
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	for _, statement := range append([]string{"PRAGMA foreign_keys = OFF",
		"DROP TABLE observations", ddl}, extra...) {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			t.Fatalf("exec %.40q: %v", statement, err)
		}
	}
}

func assertSchemaShapeIntact(t *testing.T, report DoctorReport) {
	t.Helper()
	if report.Schema.Version != doctorSchemaVersion {
		t.Errorf("schema version: got %q, want %q", report.Schema.Version, doctorSchemaVersion)
	}
	for _, incident := range report.Incidents {
		switch incident.Code {
		case incidentSchemaMissingTable, incidentSchemaMissingColumn,
			incidentSchemaVersionMissing, incidentSchemaVersionUnsupported:
			t.Errorf("unexpected schema shape incident: %+v", incident)
		}
	}
}

const observationsWithoutConstraints = `CREATE TABLE observations (
	id TEXT NOT NULL PRIMARY KEY,
	session_id TEXT NOT NULL,
	agent_id TEXT NOT NULL,
	source TEXT NOT NULL,
	kind TEXT NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL,
	rationale TEXT,
	alternatives TEXT,
	consequences TEXT,
	topic_key TEXT,
	confidence TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active',
	review_after TEXT,
	superseded_by TEXT,
	duplicate_count INTEGER NOT NULL DEFAULT 1,
	last_seen_at TEXT NOT NULL,
	content_hash TEXT NOT NULL,
	origin_ref TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
)`

const observationsWithForeignKeys = `CREATE TABLE observations (
	id TEXT NOT NULL PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id),
	agent_id TEXT NOT NULL,
	source TEXT NOT NULL,
	kind TEXT NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL,
	rationale TEXT,
	alternatives TEXT,
	consequences TEXT,
	topic_key TEXT,
	confidence TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active',
	review_after TEXT,
	superseded_by TEXT REFERENCES observations(id),
	duplicate_count INTEGER NOT NULL DEFAULT 1,
	last_seen_at TEXT NOT NULL,
	content_hash TEXT NOT NULL,
	origin_ref TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
)`

func TestDoctorDetectsMissingForeignKeys(t *testing.T) {
	tempStore(t)
	dbPath := filepath.Join(os.Getenv("ACM_HOME"), ".agent-memory", "memory.db")
	rebuildObservations(t, dbPath, observationsWithoutConstraints,
		"CREATE UNIQUE INDEX ix_observations_content_hash ON observations(content_hash)")

	report := Doctor(context.Background(), os.Getenv)
	if report.Schema.Compatible || report.Healthy {
		t.Errorf("missing foreign keys: schema=%+v healthy=%v", report.Schema, report.Healthy)
	}
	assertSchemaShapeIntact(t, report)
	codes := incidentCodes(report)
	if !codes[incidentSchemaMissingForeignKey] {
		t.Errorf("missing foreign key incident: %+v", report.Incidents)
	}
	if codes[incidentSchemaMissingUnique] {
		t.Errorf("unique index exists but was reported missing: %+v", report.Incidents)
	}
}

func TestDoctorDetectsMissingContentHashUnique(t *testing.T) {
	tempStore(t)
	dbPath := filepath.Join(os.Getenv("ACM_HOME"), ".agent-memory", "memory.db")
	rebuildObservations(t, dbPath, observationsWithForeignKeys)

	report := Doctor(context.Background(), os.Getenv)
	if report.Schema.Compatible || report.Healthy {
		t.Errorf("missing unique: schema=%+v healthy=%v", report.Schema, report.Healthy)
	}
	assertSchemaShapeIntact(t, report)
	codes := incidentCodes(report)
	if !codes[incidentSchemaMissingUnique] {
		t.Errorf("missing unique incident: %+v", report.Incidents)
	}
	if codes[incidentSchemaMissingForeignKey] {
		t.Errorf("foreign keys exist but were reported missing: %+v", report.Incidents)
	}
}

func TestDoctorIncompatibleSchema(t *testing.T) {
	home := filepath.Join(t.TempDir(), "proyecto")
	memoryDir := filepath.Join(home, ".agent-memory")
	if err := os.MkdirAll(memoryDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(memoryDir, "memory.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE meta (
		id TEXT NOT NULL PRIMARY KEY, name TEXT NOT NULL,
		value TEXT NOT NULL, updated_at TEXT NOT NULL)`)
	if err != nil {
		t.Fatalf("create meta: %v", err)
	}
	_ = db.Close()

	report := Doctor(context.Background(), doctorHome(home))
	if report.Healthy || report.Schema.Compatible {
		t.Errorf("incompatible schema: healthy=%v schema=%+v", report.Healthy, report.Schema)
	}
	if report.Statistics.Available {
		t.Errorf("statistics must be unavailable: %+v", report.Statistics)
	}
	codes := incidentCodes(report)
	if !codes[incidentSchemaMissingTable] {
		t.Fatalf("missing table incident: %+v", report.Incidents)
	}
	for _, table := range []string{"sessions", "observations", "checkpoints", "preferences"} {
		found := false
		for _, incident := range report.Incidents {
			if incident.Code == incidentSchemaMissingTable && strings.Contains(incident.Message, table) {
				found = true
			}
		}
		if !found {
			t.Errorf("incidents do not name missing table %q: %+v", table, report.Incidents)
		}
	}
}
