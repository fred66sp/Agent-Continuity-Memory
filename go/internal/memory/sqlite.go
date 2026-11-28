package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	modernc "modernc.org/sqlite"
)

// sqliteStore is the only door to the data: the ACM tables in one SQLite file,
// addressed with the same command-shaped calls the core already makes. Each
// call opens the file, so there is no shared mutable connection state.
type sqliteStore struct {
	// path is the database file; empty resolves <ACM_HOME or cwd>/.agent-memory/memory.db.
	path string
	// commit is a test seam for the unknown-commit path; nil commits normally.
	commit func(*sql.Tx) error
	// beforeBatch is a test seam to interleave another writer before the batch
	// transaction starts; nil does nothing.
	beforeBatch func()
}

// call runs one memory operation. A failed operation becomes an *Error with the
// contract code the core switches on.
func (s sqliteStore) call(ctx context.Context, args ...string) (json.RawMessage, error) {
	if len(args) == 0 {
		return nil, errorf(codeInternal, "llamada sin operación")
	}
	db, err := s.open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	switch args[0] {
	case "find":
		return s.find(ctx, db, args[1:])
	case "touch":
		return s.touch(ctx, db, args[1:])
	case "write":
		return s.write(ctx, db, args[1:])
	case "batch":
		return s.batch(ctx, db, args[1:])
	}
	return nil, errorf(codeUsage, "operación desconocida %q", args[0])
}

// open validates and opens the database. mode=rw never creates a missing file,
// so a project that never ran init.sh fails with E_NOT_FOUND, not an empty base.
func (s sqliteStore) open() (*sql.DB, error) {
	path := s.path
	if path == "" {
		home := os.Getenv("ACM_HOME")
		if home == "" {
			cwd, err := os.Getwd()
			if err != nil {
				return nil, errorf(codeInternal, "no se pudo resolver el directorio actual: %v", err)
			}
			home = cwd
		}
		path = filepath.Join(home, ".agent-memory", "memory.db")
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errorf(codeNotFound,
				"no existe la memoria %s; inicialízala con `bash init.sh`", path)
		}
		return nil, errorf(codeInternal, "no se pudo leer %s: %v", path, err)
	}
	query := url.Values{}
	query.Set("mode", "rw")
	// IMMEDIATE serializes the read-compare-write of an ETag check.
	query.Set("_txlock", "immediate")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "foreign_keys(1)")
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, errorf(codeInternal, "no se pudo abrir %s: %v", path, err)
	}
	return db, nil
}

// column is one catalog column: its name and its 1-based primary-key ordinal
// (zero when it is not part of the key).
type column struct {
	name string
	pk   int
}

// value is one typed cell, kept in the vocabulary of the former JSON contract.
type value struct {
	kind string
	data string
}

// json renders the cell for Row.Fields: the core only unmarshals text and
// treats every other kind as opaque data.
func (v value) json() json.RawMessage {
	switch v.kind {
	case "null":
		return json.RawMessage("null")
	case "text":
		raw, _ := json.Marshal(v.data) // a string always marshals
		return raw
	}
	return json.RawMessage(v.data)
}

type queryer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s sqliteStore) find(ctx context.Context, db *sql.DB, args []string) (json.RawMessage, error) {
	var path, order string
	// findCap leaves one row over the recall cap, so a full page can be told
	// apart from a truncated one; the default stays the cap itself.
	const findCap = 1001
	limit := 1000
	var wheres []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--limit":
			i++
			if i >= len(args) {
				return nil, errorf(codeUsage, "--limit sin valor")
			}
			number, err := strconv.Atoi(args[i])
			if err != nil || number < 1 {
				return nil, errorf(codeUsage, "--limit no válido %q", args[i])
			}
			limit = min(number, findCap)
		case "--where":
			i++
			if i >= len(args) {
				return nil, errorf(codeUsage, "--where sin valor")
			}
			wheres = append(wheres, args[i])
		case "--order":
			i++
			if i >= len(args) {
				return nil, errorf(codeUsage, "--order sin valor")
			}
			order = args[i]
		default:
			if path != "" {
				return nil, errorf(codeUsage, "argumento inesperado %q", args[i])
			}
			path = args[i]
		}
	}
	table, key, err := parsePath(path)
	if err != nil {
		return nil, err
	}
	if key != "" {
		return nil, errorf(codeUsage, "find necesita una tabla, no una fila")
	}
	columns, err := tableColumns(ctx, db, table)
	if err != nil {
		return nil, err
	}
	conditions, params, err := whereClause(wheres, columns)
	if err != nil {
		return nil, err
	}
	orderSQL, err := orderClause(order, columns)
	if err != nil {
		return nil, err
	}
	query := "SELECT " + columnList(columns) + " FROM " + quoteIdent(table)
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY " + orderSQL + " LIMIT ?"
	params = append(params, limit)
	sqlRows, err := db.QueryContext(ctx, query, params...)
	if err != nil {
		return nil, classify(err, "leer "+table)
	}
	defer sqlRows.Close()

	rows := []Row{}
	for sqlRows.Next() {
		values, err := scanValues(sqlRows.Scan, len(columns))
		if err != nil {
			return nil, errorf(codeInternal, "leer fila de %s: %v", table, err)
		}
		rows = append(rows, buildRow(path, table, columns, values))
	}
	if err := sqlRows.Err(); err != nil {
		return nil, classify(err, "leer "+table)
	}
	return json.Marshal(struct {
		Rows []Row `json:"rows"`
	}{rows})
}

func (s sqliteStore) touch(ctx context.Context, db *sql.DB, args []string) (json.RawMessage, error) {
	path, _, data, err := mutationArgs(args)
	if err != nil {
		return nil, err
	}
	table, key, err := parsePath(path)
	if err != nil {
		return nil, err
	}
	if key != "" {
		return nil, errorf(codeUsage, "touch necesita una tabla, no una fila")
	}
	fields, err := decodeObject(data)
	if err != nil {
		return nil, err
	}
	columns, err := tableColumns(ctx, db, table)
	if err != nil {
		return nil, err
	}
	if err := insert(ctx, db, table, columns, fields); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}

func (s sqliteStore) write(ctx context.Context, db *sql.DB, args []string) (json.RawMessage, error) {
	path, ifMatch, data, err := mutationArgs(args)
	if err != nil {
		return nil, err
	}
	table, key, err := parsePath(path)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, errorf(codeUsage, "write necesita una fila")
	}
	fields, err := decodeObject(data)
	if err != nil {
		return nil, err
	}
	columns, err := tableColumns(ctx, db, table)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, classify(err, "iniciar escritura")
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := update(ctx, tx, table, key, columns, fields, ifMatch); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, commitUnknown(err)
	}
	committed = true
	return json.RawMessage(`{}`), nil
}

// batchItem is one element of a --data array.
type batchItem struct {
	Op      string          `json:"op"`
	Path    string          `json:"path"`
	Data    json.RawMessage `json:"data"`
	IfMatch string          `json:"if_match"`
	// Where and Message are used by assert_absent: the batch fails with
	// E_CONSTRAINT when a row matches Where.
	Where   []string `json:"where"`
	Message string   `json:"message"`
}

// batch applies every operation in one IMMEDIATE transaction: either all of
// them commit or none does.
func (s sqliteStore) batch(ctx context.Context, db *sql.DB, args []string) (json.RawMessage, error) {
	data, err := dataArg(args)
	if err != nil {
		return nil, err
	}
	var items []batchItem
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, errorf(codeUsage, "el lote no es un array JSON: %v", err)
	}
	// The seam runs before the transaction starts, so a test can insert a
	// competing row and prove the batch assertions see it.
	if s.beforeBatch != nil {
		s.beforeBatch()
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, classify(err, "iniciar lote")
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	// Foreign keys are checked at COMMIT, so a batch can write a row whose
	// superseded_by names a row it inserts later; UNIQUE stays per statement.
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return nil, classify(err, "diferir claves foráneas")
	}
	for _, item := range items {
		table, key, err := parsePath(item.Path)
		if err != nil {
			return nil, err
		}
		columns, err := tableColumns(ctx, tx, table)
		if err != nil {
			return nil, err
		}
		if item.Op == "assert_absent" {
			if key != "" {
				return nil, errorf(codeUsage, "assert_absent necesita una tabla, no una fila")
			}
			if err := assertAbsent(ctx, tx, table, columns, item); err != nil {
				return nil, err
			}
			continue
		}
		fields, err := decodeObject(item.Data)
		if err != nil {
			return nil, err
		}
		switch item.Op {
		case "touch":
			if key != "" {
				return nil, errorf(codeUsage, "touch necesita una tabla, no una fila")
			}
			err = insert(ctx, tx, table, columns, fields)
		case "write":
			if key == "" {
				return nil, errorf(codeUsage, "write necesita una fila")
			}
			err = update(ctx, tx, table, key, columns, fields, item.IfMatch)
		default:
			err = errorf(codeUsage, "operación de lote desconocida %q", item.Op)
		}
		if err != nil {
			return nil, err
		}
	}
	if s.commit != nil {
		if err := s.commit(tx); err != nil {
			return nil, commitUnknown(err)
		}
		committed = true
		return json.RawMessage(`{}`), nil
	}
	// A COMMIT refused by a deferred foreign key is fully rolled back, so the
	// outcome is a known constraint, not an unknown commit.
	if err := tx.Commit(); err != nil {
		var contract *Error
		if errors.As(classify(err, "confirmar lote"), &contract) &&
			contract.Code == codeConstraint {
			return nil, contract
		}
		return nil, commitUnknown(err)
	}
	committed = true
	return json.RawMessage(`{}`), nil
}

func commitUnknown(err error) error {
	return errorf(codeCommitUnknown,
		"el resultado de la transacción es desconocido: %v; relee la base antes de reintentar", err)
}

// assertAbsent fails the batch when any row matches the item filters. It runs
// on the batch transaction, so the check and the following writes are atomic.
func assertAbsent(ctx context.Context, q queryer, table string, columns []column,
	item batchItem) error {
	conditions, params, err := whereClause(item.Where, columns)
	if err != nil {
		return err
	}
	if len(conditions) == 0 {
		return errorf(codeUsage, "assert_absent sin --where")
	}
	query := "SELECT 1 FROM " + quoteIdent(table) + " WHERE " +
		strings.Join(conditions, " AND ") + " LIMIT 1"
	var present int
	err = q.QueryRowContext(ctx, query, params...).Scan(&present)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return classify(err, "comprobar "+table)
	}
	message := item.Message
	if message == "" {
		message = "la condición de ausencia del lote no se cumple"
	}
	return errorf(codeConstraint, "%s", message)
}

// mutationArgs reads PATH and --data, plus --if-match when the caller passes it.
func mutationArgs(args []string) (path, ifMatch string, data []byte, err error) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--data":
			i++
			if i >= len(args) {
				return "", "", nil, errorf(codeUsage, "--data sin valor")
			}
			data = []byte(args[i])
		case "--if-match":
			i++
			if i >= len(args) {
				return "", "", nil, errorf(codeUsage, "--if-match sin valor")
			}
			ifMatch = args[i]
		default:
			if path != "" {
				return "", "", nil, errorf(codeUsage, "argumento inesperado %q", args[i])
			}
			path = args[i]
		}
	}
	if path == "" || data == nil {
		return "", "", nil, errorf(codeUsage, "faltan la ruta o --data")
	}
	return path, ifMatch, data, nil
}

func dataArg(args []string) ([]byte, error) {
	for i := 0; i < len(args); i++ {
		if args[i] != "--data" {
			return nil, errorf(codeUsage, "argumento inesperado %q", args[i])
		}
		i++
		if i >= len(args) {
			return nil, errorf(codeUsage, "--data sin valor")
		}
		return []byte(args[i]), nil
	}
	return nil, errorf(codeUsage, "falta --data")
}

// decodeObject reads a --data object into column values.
func decodeObject(data []byte) (map[string]any, error) {
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, errorf(codeUsage, "--data no es un objeto JSON: %v", err)
	}
	return fields, nil
}

// insert is touch: an INSERT with only the supplied columns, so omitted columns
// keep their schema defaults. A UNIQUE violation is E_CONSTRAINT, which the
// core turns into consolidation.
func insert(ctx context.Context, q queryer, table string, columns []column, fields map[string]any) error {
	names := sortedNames(fields)
	for _, name := range names {
		if !hasColumn(columns, name) {
			return errorf(codeUsage, "columna desconocida %q", name)
		}
	}
	query := "INSERT INTO " + quoteIdent(table)
	var params []any
	if len(names) == 0 {
		query += " DEFAULT VALUES"
	} else {
		quoted := make([]string, len(names))
		marks := make([]string, len(names))
		for i, name := range names {
			quoted[i] = quoteIdent(name)
			marks[i] = "?"
			params = append(params, fields[name])
		}
		query += " (" + strings.Join(quoted, ", ") + ") VALUES (" +
			strings.Join(marks, ", ") + ")"
	}
	_, err := q.ExecContext(ctx, query, params...)
	return classify(err, "insertar en "+table)
}

// update is write: a partial UPDATE guarded by the caller's ETag. The current
// ETag is read in the same IMMEDIATE transaction, so a concurrent writer makes
// the precondition fail with E_CONFLICT instead of losing the update.
func update(ctx context.Context, q queryer, table, key string, columns []column,
	fields map[string]any, ifMatch string) error {
	if ifMatch == "" {
		return errorf(codeUsage, "write exige --if-match")
	}
	names := sortedNames(fields)
	if len(names) == 0 {
		return errorf(codeUsage, "write sin campos")
	}
	for _, name := range names {
		column, ok := findColumn(columns, name)
		if !ok {
			return errorf(codeUsage, "columna desconocida %q", name)
		}
		if column.pk > 0 {
			return errorf(codeUsage, "la columna %q es la clave y no se reescribe", name)
		}
	}
	pk, ok := primaryKey(columns)
	if !ok {
		return errorf(codeInternal, "la tabla %q no tiene clave primaria", table)
	}
	values, err := readRow(ctx, q, table, columns, pk, key)
	if errors.Is(err, sql.ErrNoRows) {
		return errorf(codeNotFound, "no existe la fila %s/%s", table, key)
	}
	if err != nil {
		return err
	}
	if current := etag(table, columns, values); current != ifMatch {
		return errorf(codeConflict, "el ETag de %s/%s ya no coincide", table, key)
	}
	sets := make([]string, len(names))
	params := make([]any, 0, len(names)+1)
	for i, name := range names {
		sets[i] = quoteIdent(name) + " = ?"
		params = append(params, fields[name])
	}
	params = append(params, key)
	query := "UPDATE " + quoteIdent(table) + " SET " + strings.Join(sets, ", ") +
		" WHERE " + quoteIdent(pk.name) + " = ?"
	result, err := q.ExecContext(ctx, query, params...)
	if err != nil {
		return classify(err, "actualizar "+table)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return errorf(codeInternal, "filas afectadas en %s: %v", table, err)
	}
	if affected != 1 {
		return errorf(codeConflict, "la escritura afectó %d filas de %s, se esperaba 1", affected, table)
	}
	return nil
}

// readRow loads one row by primary key, in catalog order.
func readRow(ctx context.Context, q queryer, table string, columns []column,
	pk column, key string) ([]value, error) {
	query := "SELECT " + columnList(columns) + " FROM " + quoteIdent(table) +
		" WHERE " + quoteIdent(pk.name) + " = ?"
	values, err := scanValues(q.QueryRowContext(ctx, query, key).Scan, len(columns))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return nil, classify(err, "leer "+table)
	}
	return values, nil
}

// buildRow assembles one find row with its content ETag.
func buildRow(tablePath, table string, columns []column, values []value) Row {
	fields := make(map[string]RowValueField, len(columns))
	path := tablePath
	for i, column := range columns {
		fields[column.name] = RowValueField{Kind: values[i].kind, Data: values[i].json()}
		if column.pk > 0 {
			path += "/" + values[i].data
		}
	}
	return Row{Path: path, ETag: etag(table, columns, values), Fields: fields}
}

// etag is the SHA-256 of the table and every typed cell in catalog order. It
// represents content, so any committed change invalidates a previously read
// ETag. Length prefixes keep the stream unambiguous.
func etag(table string, columns []column, values []value) string {
	hash := sha256.New()
	write := func(text string) {
		fmt.Fprintf(hash, "%d:", len(text))
		hash.Write([]byte(text))
	}
	write(table)
	fmt.Fprintf(hash, "%d:", len(columns))
	for i, column := range columns {
		write(column.name)
		write(values[i].kind)
		write(values[i].data)
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil))
}

// tableColumns reads the table catalog in declared order. A missing table has
// no columns and is reported as E_NOT_FOUND.
func tableColumns(ctx context.Context, q queryer, table string) ([]column, error) {
	rows, err := q.QueryContext(ctx, "PRAGMA table_info("+quoteIdent(table)+")")
	if err != nil {
		return nil, classify(err, "leer columnas de "+table)
	}
	defer rows.Close()
	var columns []column
	for rows.Next() {
		var cid, notNull, pk int
		var name, declaredType string
		var fallback sql.NullString
		if err := rows.Scan(&cid, &name, &declaredType, &notNull, &fallback, &pk); err != nil {
			return nil, errorf(codeInternal, "catálogo de %s: %v", table, err)
		}
		columns = append(columns, column{name: name, pk: pk})
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err, "leer columnas de "+table)
	}
	if len(columns) == 0 {
		return nil, errorf(codeNotFound, "la tabla %q no existe", table)
	}
	return columns, nil
}

// scanValues converts one row into typed cells.
func scanValues(scan func(dest ...any) error, count int) ([]value, error) {
	raw := make([]any, count)
	targets := make([]any, count)
	for i := range raw {
		targets[i] = &raw[i]
	}
	if err := scan(targets...); err != nil {
		return nil, err
	}
	values := make([]value, count)
	for i, cell := range raw {
		converted, err := valueOf(cell)
		if err != nil {
			return nil, err
		}
		values[i] = converted
	}
	return values, nil
}

func valueOf(raw any) (value, error) {
	switch cell := raw.(type) {
	case nil:
		return value{kind: "null"}, nil
	case int64:
		return value{kind: "integer", data: strconv.FormatInt(cell, 10)}, nil
	case float64:
		return value{kind: "real", data: strconv.FormatFloat(cell, 'g', -1, 64)}, nil
	case string:
		return value{kind: "text", data: cell}, nil
	}
	return value{}, fmt.Errorf("tipo de celda no soportado: %T", raw)
}

func parsePath(path string) (table, key string, err error) {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) < 2 || len(parts) > 3 || parts[0] == "" || parts[1] == "" {
		return "", "", errorf(codeUsage, "ruta de memoria no válida %q", path)
	}
	if len(parts) == 3 {
		if parts[2] == "" {
			return "", "", errorf(codeUsage, "ruta de memoria no válida %q", path)
		}
		return parts[1], parts[2], nil
	}
	return parts[1], "", nil
}

// comparisonOps is ordered longest first so "!=" and "<=" win over "=" and "<".
var comparisonOps = []string{"!=", "<=", ">=", "=", "<", ">"}

func whereClause(exprs []string, columns []column) ([]string, []any, error) {
	conditions := make([]string, 0, len(exprs))
	params := make([]any, 0, len(exprs))
	for _, expr := range exprs {
		name, op, raw, err := parseWhere(expr)
		if err != nil {
			return nil, nil, err
		}
		if !hasColumn(columns, name) {
			return nil, nil, errorf(codeUsage, "columna desconocida %q", name)
		}
		conditions = append(conditions, quoteIdent(name)+" "+op+" ?")
		params = append(params, raw)
	}
	return conditions, params, nil
}

func parseWhere(expr string) (name, op, raw string, err error) {
	expr = strings.TrimSpace(expr)
	at := -1
	for i := 0; i < len(expr) && at < 0; i++ {
		for _, candidate := range comparisonOps {
			if strings.HasPrefix(expr[i:], candidate) {
				at, op = i, candidate
				break
			}
		}
	}
	if at < 0 {
		return "", "", "", errorf(codeUsage, "--where %q no tiene operador de comparación", expr)
	}
	name = strings.TrimSpace(expr[:at])
	if name == "" {
		return "", "", "", errorf(codeUsage, "--where tiene una columna vacía")
	}
	return name, op, strings.TrimSpace(expr[at+len(op):]), nil
}

// orderClause renders the order and completes it with the remaining primary-key
// columns, so equal leading values keep a stable order.
func orderClause(order string, columns []column) (string, error) {
	seen := make(map[string]bool, len(columns))
	parts := make([]string, 0, len(columns))
	if order != "" {
		for _, term := range strings.Split(order, ",") {
			name, direction, hasDirection := strings.Cut(strings.TrimSpace(term), ":")
			if !hasColumn(columns, name) {
				return "", errorf(codeUsage, "columna de orden desconocida %q", name)
			}
			if seen[name] {
				return "", errorf(codeUsage, "la columna %q se ordena dos veces", name)
			}
			seen[name] = true
			clause := quoteIdent(name)
			if hasDirection {
				switch direction {
				case "asc":
				case "desc":
					clause += " DESC"
				default:
					return "", errorf(codeUsage, "dirección de orden desconocida %q", direction)
				}
			}
			parts = append(parts, clause+" NULLS LAST")
		}
	}
	for _, column := range columns {
		if column.pk == 0 || seen[column.name] {
			continue
		}
		parts = append(parts, quoteIdent(column.name))
	}
	if len(parts) == 0 {
		return "", errorf(codeInternal, "la tabla no tiene orden")
	}
	return strings.Join(parts, ", "), nil
}

// classify keeps engine failures in the contract vocabulary the CLI maps to
// exit codes: constraints and lock contention are not internal defects.
func classify(err error, operation string) error {
	if err == nil {
		return nil
	}
	var engine *modernc.Error
	if errors.As(err, &engine) {
		switch engine.Code() & 0xff {
		case 5, 6: // SQLITE_BUSY, SQLITE_LOCKED
			return errorf(codeBusy, "%s: la base está bloqueada; reintenta: %v", operation, err)
		case 19: // SQLITE_CONSTRAINT
			return errorf(codeConstraint, "%s: la fila infringe una restricción de la base", operation)
		}
	}
	return errorf(codeInternal, "%s: %v", operation, err)
}

func sortedNames(fields map[string]any) []string {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func findColumn(columns []column, name string) (column, bool) {
	for _, candidate := range columns {
		if candidate.name == name {
			return candidate, true
		}
	}
	return column{}, false
}

func hasColumn(columns []column, name string) bool {
	_, ok := findColumn(columns, name)
	return ok
}

func primaryKey(columns []column) (column, bool) {
	for _, candidate := range columns {
		if candidate.pk == 1 {
			return candidate, true
		}
	}
	return column{}, false
}

func columnList(columns []column) string {
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = quoteIdent(column.name)
	}
	return strings.Join(names, ", ")
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
