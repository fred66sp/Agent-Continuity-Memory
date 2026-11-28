#!/usr/bin/env bash
# Inicializa la memoria de ACM para un proyecto: esquema, identidad y
# verificación. Es idempotente: ejecutarlo dos veces deja el mismo estado.
#
#   bash init.sh                 # memoria vacía: esquema + metadatos del proyecto
#   bash init.sh --demo          # añade los datos ficticios de seed.sql
#   bash init.sh --migrate       # añade historial de certeza e índice único de decisión
#   ACM_HOME=/ruta bash init.sh  # otra raíz (la memoria vive en $ACM_HOME/.agent-memory)
#   ACM_ALIAS=memtest bash init.sh
#
# Variables de entorno:
#   ACM_HOME   Raíz del proyecto cuya memoria se inicializa. Por defecto, la
#              carpeta de este script.
#   ACM_ALIAS  Etiqueta del proyecto; se conserva por compatibilidad y se
#              muestra al final. La base ya no depende de ningún montaje.
#
# Dependencias: sqlite3 y coreutils (date, od, ln, mv). El binario acm solo
# necesita sqlite3 en tiempo de inicialización.

set -uo pipefail

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P) || exit 1
acm_home=${ACM_HOME:-$script_dir}
alias_name=${ACM_ALIAS:-mem}
demo=0
migrate=0

for arg in "$@"; do
  case "$arg" in
    --demo) demo=1 ;;
    --migrate) migrate=1 ;;
    *) printf "init.sh: argumento no reconocido '%s' (usa --demo o --migrate)\n" "$arg" >&2; exit 1 ;;
  esac
done

if [ "$demo" -eq 1 ] && [ "$migrate" -eq 1 ]; then
  echo "init.sh: --demo y --migrate no se combinan" >&2
  exit 1
fi

case "$alias_name" in
  *[!A-Za-z0-9_-]* | '') echo "init.sh: ACM_ALIAS '$alias_name' no cumple [A-Za-z0-9_-]+" >&2; exit 1 ;;
esac

memory_dir="$acm_home/.agent-memory"
schema="$script_dir/schema.sql"
seed="$script_dir/seed.sql"

fail() { printf 'init.sh: %s\n' "$*" >&2; exit 1; }
note() { printf '%s\n' "$*"; }
# Espera a que un escritor concurrente suelte el lock antes de leer.
sql() { sqlite3 -cmd '.timeout 5000' "$@"; }

# DDL canónico del historial de certeza. La copia de schema.sql es la fuente;
# esta variable se usa al crear la tabla y al reconstruir la forma antigua.
confidence_history_ddl=$(cat <<'SQL'
CREATE TABLE observation_confidence_history (
  id                TEXT NOT NULL PRIMARY KEY,
  observation_id    TEXT NOT NULL REFERENCES observations(id),
  old_confidence    TEXT NOT NULL CHECK (old_confidence IN ('confirmed','inference','hypothesis','proposal','unknown')),
  new_confidence    TEXT NOT NULL CHECK (new_confidence IN ('confirmed','inference','hypothesis','proposal','unknown')),
  content_hash      TEXT NOT NULL CHECK (content_hash LIKE 'sha256:%'),
  agent_id          TEXT NOT NULL,
  source            TEXT NOT NULL CHECK (source IN ('agent','human','import')),
  session_id        TEXT REFERENCES sessions(id),
  origin_agent_id   TEXT NOT NULL,
  origin_source     TEXT NOT NULL CHECK (origin_source IN ('agent','human','import')),
  origin_session_id TEXT NOT NULL REFERENCES sessions(id),
  changed_at        TEXT NOT NULL,
  CHECK (old_confidence <> new_confidence)
);
SQL
)

# Forma de la tabla de historial: absent, old (v1 previa), new o malformed.
confidence_history_shape() {
  local target=$1 present signature
  present=$(sqlite3 -cmd '.timeout 5000' "$target" \
    "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='observation_confidence_history';") \
    || return 1
  if [ "$present" -eq 0 ]; then
    echo absent
    return 0
  fi
  signature=$(sqlite3 -cmd '.timeout 5000' "$target" \
    "SELECT group_concat(name || ':' || \"notnull\", ',') FROM
       (SELECT name, \"notnull\" FROM pragma_table_info('observation_confidence_history') ORDER BY cid);") \
    || return 1
  case "$signature" in
    "id:1,observation_id:1,old_confidence:1,new_confidence:1,content_hash:1,agent_id:1,source:1,session_id:1,changed_at:1")
      echo old ;;
    "id:1,observation_id:1,old_confidence:1,new_confidence:1,content_hash:1,agent_id:1,source:1,session_id:0,origin_agent_id:1,origin_source:1,origin_session_id:1,changed_at:1")
      echo new ;;
    *) echo malformed ;;
  esac
}

# Añade o reconstruye el historial de certeza. La validación de integridad,
# versión y claves foráneas ocurre antes, fuera de esta función. La forma
# antigua se reconstruye para separar corrector y procedencia sin perder filas.
migrate_confidence() {
  local target=$1 shape old_table
  shape=$(confidence_history_shape "$target") || return 1
  case "$shape" in
    new)
      return 0
      ;;
    malformed)
      return 1
      ;;
    absent)
      sqlite3 -bail -cmd '.timeout 5000' "$target" <<SQL
PRAGMA foreign_keys = ON;
BEGIN;
$confidence_history_ddl
CREATE INDEX IF NOT EXISTS ix_confidence_history_observation
  ON observation_confidence_history (observation_id, changed_at);
COMMIT;
SQL
      ;;
    old)
      old_table="observation_confidence_history_old_$$"
      sqlite3 -bail -cmd '.timeout 5000' "$target" <<SQL
PRAGMA foreign_keys = ON;
BEGIN;
ALTER TABLE observation_confidence_history RENAME TO $old_table;
$confidence_history_ddl
INSERT INTO observation_confidence_history
  (id, observation_id, old_confidence, new_confidence, content_hash,
   agent_id, source, session_id,
   origin_agent_id, origin_source, origin_session_id, changed_at)
SELECT h.id, h.observation_id, h.old_confidence, h.new_confidence, h.content_hash,
       h.agent_id, h.source, NULL,
       o.agent_id, o.source, o.session_id, h.changed_at
FROM $old_table h
JOIN observations o ON o.id = h.observation_id;
DROP TABLE $old_table;
CREATE INDEX IF NOT EXISTS ix_confidence_history_observation
  ON observation_confidence_history (observation_id, changed_at);
COMMIT;
SQL
      ;;
    *)
      return 1
      ;;
  esac
}

command -v sqlite3 >/dev/null 2>&1 || fail "falta sqlite3 en PATH"
[ -f "$schema" ] || fail "no existe $schema"
if [ "$demo" -eq 1 ]; then
  [ -f "$seed" ] || fail "no existe $seed"
fi

# UUIDv7 con el mismo formato que el resto del proyecto: 48 bits de milisegundos
# Unix, versión 7 y variante 10 con 62 bits aleatorios.
uuid7() {
  local ms rand stamp
  # Milisegundos Unix sin depender de GNU date: julianday en SQLite.
  ms=$(sqlite3 ':memory:' \
    "SELECT CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER);") || return 1
  case "$ms" in '' | *[!0-9]*) return 1 ;; esac
  rand=$(od -An -tx1 -N9 /dev/urandom | tr -d ' \n') || return 1
  [ "${#rand}" -eq 18 ] || return 1
  stamp=$(printf '%012x' "$ms")
  printf '%s-%s-7%s-8%s-%s\n' \
    "${stamp:0:8}" "${stamp:8:4}" "${rand:0:3}" "${rand:3:3}" "${rand:6:12}"
}

mkdir -p "$memory_dir" || fail "no se pudo crear $memory_dir"
memory_dir=$(cd -- "$memory_dir" && pwd -P) || fail "no se pudo resolver $memory_dir"
db="$memory_dir/memory.db"

# --- Esquema e identidad -----------------------------------------------------
# Base nueva: DDL, filas reales de meta y, solo con --demo, el fixture. Todo en
# una transacción con -bail sobre un fichero temporal que solo se publica con
# un enlace atómico: un fallo a mitad no deja esquema parcial ni un fichero a
# medias, y dos init.sh en paralelo no se pisan (el segundo usa la base ya
# publicada, nunca la sobrescribe).
#
# Base existente: no se re-aplica DDL ni se tocan los recuerdos. Una base parcial
# (menos de 5 tablas) se rechaza con error claro: completarla a ciegas puede
# dejar filas de meta falsas o un esquema incoherente.
if [ ! -f "$db" ]; then
  if [ "$migrate" -eq 1 ]; then
    fail "no existe la memoria en $db; ejecuta bash init.sh para crearla y después --migrate"
  fi
  now=$(date -u +%Y-%m-%dT%H:%M:%SZ) || fail "no se pudo obtener la fecha UTC"
  ids=()
  for _ in 1 2 3 4; do
    id=$(uuid7) || fail "no se pudo generar un identificador UUIDv7"
    ids+=("$id")
  done
  project_key=${ids[1]}
  project_name=$(basename -- "$acm_home")
  project_name_sql=${project_name//\'/\'\'}

  tmp_db="$memory_dir/.memory.$$.db"
  {
    printf 'PRAGMA foreign_keys = ON;\nBEGIN;\n'
    cat "$schema"
    if [ "$demo" -eq 1 ]; then
      cat "$seed"
      printf "UPDATE meta SET value='%s', updated_at='%s' WHERE name='project_key';\n" \
        "$project_key" "$now"
    else
      printf 'INSERT INTO meta (id, name, value, updated_at) VALUES\n'
      printf "  ('%s', 'schema_version', '1', '%s'),\n" "${ids[0]}" "$now"
      printf "  ('%s', 'project_key', '%s', '%s'),\n" "${ids[1]}" "$project_key" "$now"
      printf "  ('%s', 'project_name', '%s', '%s'),\n" "${ids[2]}" "$project_name_sql" "$now"
      printf "  ('%s', 'created_at', '%s', '%s');\n" "${ids[3]}" "$now" "$now"
    fi
    printf 'COMMIT;\n'
  } | sqlite3 -bail "$tmp_db" \
    || { rm -f "$tmp_db" "$tmp_db-journal" "$tmp_db-wal" "$tmp_db-shm"; \
         fail "esquema/identidad fallaron; la transacción se revirtió y no se publicó la base"; }

  if ln "$tmp_db" "$db" 2>/dev/null; then
    rm -f "$tmp_db" "$tmp_db-journal" "$tmp_db-wal" "$tmp_db-shm"
    note "esquema: aplicado en $db"
    if [ "$demo" -eq 1 ]; then
      note "seed: aplicado (--demo)"
    else
      note "recuerdos: base limpia (sin sesiones, observaciones, checkpoints ni preferencias)"
    fi
    note "identidad: project_key generado ($project_key)"
  else
    if [ ! -f "$db" ]; then
      # Sistema de ficheros sin hardlinks: mv -n nunca sobrescribe; si el
      # temporal sigue existiendo tras el mv, otro init publicó antes.
      mv -n "$tmp_db" "$db" \
        || { rm -f "$tmp_db" "$tmp_db-journal" "$tmp_db-wal" "$tmp_db-shm"; \
             fail "no se pudo publicar $db"; }
      if [ -f "$tmp_db" ]; then
        rm -f "$tmp_db" "$tmp_db-journal" "$tmp_db-wal" "$tmp_db-shm"
        note "esquema: otra inicialización publicó la base primero; se conserva la existente"
      fi
    else
      note "esquema: otra inicialización publicó la base primero; se conserva la existente"
    fi
    rm -f "$tmp_db" "$tmp_db-journal" "$tmp_db-wal" "$tmp_db-shm"
  fi
else
  tables=$(sql "$db" \
    "SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN
     ('meta','sessions','observations','checkpoints','preferences');" 2>/dev/null) \
    || fail "no se pudo leer el catálogo de $db"
  if [ "$tables" -lt 5 ]; then
    fail "base parcial en $db ($tables de 5 tablas); init.sh no repara bases parciales: elimínala o recupérala antes de reintentar"
  fi
  note "esquema: presente ($tables de 5 tablas); recuerdos intactos"
  if [ "$migrate" -eq 1 ]; then
    version=$(sql "$db" "SELECT value FROM meta WHERE name='schema_version';") \
      || fail "no se pudo leer schema_version de $db"
    [ "$version" = "1" ] \
      || fail "schema_version '$version' no compatible con --migrate; se espera 1"
    integrity=$(sql "$db" "PRAGMA integrity_check;") \
      || fail "no se pudo comprobar la integridad de $db"
    [ "$integrity" = "ok" ] \
      || fail "integridad de $db: $integrity; no se modifica"
    foreign=$(sql "$db" "PRAGMA foreign_key_check;") \
      || fail "no se pudieron comprobar las claves foráneas de $db"
    [ -z "$foreign" ] \
      || fail "claves foráneas incoherentes en $db; no se modifica"
    duplicates=$(sql "$db" \
      "SELECT count(*) FROM (SELECT topic_key FROM observations
        WHERE kind='decision' AND status='active'
        GROUP BY topic_key HAVING count(*) > 1);") \
      || fail "no se pudieron contar las decisiones activas de $db"
    [ "$duplicates" -eq 0 ] \
      || fail "hay $duplicates temas con más de una decisión activa; revoca una con acm aif deactivate o sustitúyela antes de migrar"
    migrate_confidence "$db" \
      || fail "la migración del historial de certeza falló; la base no se modificó"
    sqlite3 -bail -cmd '.timeout 5000' "$db" <<'SQL' \
      || fail "no se pudo crear el índice único de decisión activa en $db"
CREATE UNIQUE INDEX IF NOT EXISTS ux_observations_active_decision
  ON observations (topic_key)
  WHERE kind = 'decision' AND status = 'active';
SQL
    note "migración: historial de cambios de certeza e índice único de decisión activa aplicados"
  fi
fi

# --- Verificación ------------------------------------------------------------
tables=$(sql "$db" \
  "SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN
   ('meta','sessions','observations','checkpoints','preferences');") \
  || fail "no se pudo leer el catálogo de $db"
[ "$tables" -eq 5 ] || fail "la base no tiene las 5 tablas de ACM ($tables)"

project_row=$(sql "$db" "SELECT id FROM meta WHERE name='project_key';") \
  || fail "no se pudo leer project_key de meta"
[ -n "$project_row" ] || fail "meta no contiene project_key; la base no es de ACM"

integrity=$(sql "$db" "PRAGMA integrity_check;") \
  || fail "integrity_check falló en $db"
[ "$integrity" = "ok" ] || fail "integrity_check devolvió: $integrity"
note "verificación: 5 tablas, project_key presente e integrity_check ok"

history=$(sql "$db" \
  "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='observation_confidence_history';") \
  || fail "no se pudo leer el historial de certeza de $db"
if [ "$history" -eq 1 ]; then
  note "historial de certeza: presente"
elif [ "$migrate" -eq 1 ]; then
  fail "la migración del historial de certeza no creó la tabla"
fi

if [ "$migrate" -eq 1 ]; then
  shape=$(confidence_history_shape "$db") \
    || fail "no se pudo comprobar la forma del historial de certeza"
  [ "$shape" = "new" ] \
    || fail "la migración dejó el historial en forma '$shape'; se esperaba new"
  unique=$(sql "$db" \
    "SELECT count(*) FROM sqlite_master WHERE type='index'
      AND name='ux_observations_active_decision';") \
    || fail "no se pudo leer el índice único de decisión activa de $db"
  [ "$unique" -eq 1 ] \
    || fail "la migración no creó el índice único de decisión activa"
  foreign=$(sql "$db" "PRAGMA foreign_key_check;") \
    || fail "no se pudieron comprobar las claves foráneas tras la migración"
  [ -z "$foreign" ] \
    || fail "claves foráneas incoherentes tras la migración; revisa $db"
  note "verificación de migración: historial, índice único y claves foráneas ok"
fi

printf 'listo: memoria de ACM en %s (alias %s)\n' "$db" "$alias_name"
