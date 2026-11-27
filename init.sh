#!/usr/bin/env bash
# Inicializa la memoria de ACM para un proyecto: esquema, identidad y
# verificación. Es idempotente: ejecutarlo dos veces deja el mismo estado.
#
#   bash init.sh                 # memoria vacía: esquema + metadatos del proyecto
#   bash init.sh --demo          # añade los datos ficticios de seed.sql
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

for arg in "$@"; do
  case "$arg" in
    --demo) demo=1 ;;
    *) printf "init.sh: argumento no reconocido '%s' (usa --demo)\n" "$arg" >&2; exit 1 ;;
  esac
done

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

printf 'listo: memoria de ACM en %s (alias %s)\n' "$db" "$alias_name"
