#!/usr/bin/env bash
# Pruebas ejecutables de ACM sobre una base temporal.
# No tocan .agent-memory/ real ni ninguna configuración de usuario.
# Dependencias: bash, sqlite3, python3 (hashes y JSON), coreutils y Go (binario).

set -uo pipefail

tests_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P) || exit 1
example_dir=$(cd -- "$tests_dir/.." && pwd -P) || exit 1
init="$example_dir/init.sh"

tmp=$(mktemp -d) || { echo "no se pudo crear el directorio temporal" >&2; exit 1; }
trap 'rm -rf "$tmp"' EXIT

export ACM_HOME="$tmp/proyecto"
export ACM_ALIAS="mem-test"

db="$ACM_HOME/.agent-memory/memory.db"

passed=0
failed=0

ok() { printf 'ok     %s\n' "$1"; passed=$((passed + 1)); }
ko() { printf 'FALLO  %s\n       %s\n' "$1" "$2"; failed=$((failed + 1)); }

# Imprime el valor del primer error.code o cadena vacía.
error_code() { printf '%s' "$1" | sed -n 's/.*"code":"\([^"]*\)".*/\1/p'; }
# Cuenta filas por tabla en una sola línea "meta/sessions/observations/checkpoints/preferences".
counts() {
  sqlite3 "$db" "SELECT (SELECT count(*) FROM meta)||'/'||
                        (SELECT count(*) FROM sessions)||'/'||
                        (SELECT count(*) FROM observations)||'/'||
                        (SELECT count(*) FROM checkpoints)||'/'||
                        (SELECT count(*) FROM preferences);"
}

# --- Caso 1: init sobre base nueva (memoria limpia, sin --demo) -------------
out=$(bash "$init" 2>&1); rc=$?
if [ "$rc" -eq 0 ] && [ -f "$db" ]; then
  ok "init crea la base y sale 0"
else
  ko "init crea la base y sale 0" "rc=$rc salida: $out"
fi

inicial=$(counts)
meta_rows=$(sqlite3 "$db" "SELECT count(*) FROM meta;")
pname=$(sqlite3 "$db" "SELECT value FROM meta WHERE name='project_name';")
pkey=$(sqlite3 "$db" "SELECT value FROM meta WHERE name='project_key';")
created=$(sqlite3 "$db" "SELECT value FROM meta WHERE name='created_at';")
if [ "$inicial" = "4/0/0/0/0" ] && [ "$meta_rows" = "4" ] \
  && [ "$pname" = "proyecto" ] \
  && printf '%s' "$pkey" | grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$' \
  && printf '%s' "$created" | grep -Eq '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$'; then
  ok "init por defecto: 0 filas de contenido y 4 meta reales ($inicial, $pkey)"
else
  ko "init por defecto: memoria limpia y meta reales" "filas=$inicial meta=$meta_rows nombre=$pname clave=$pkey creada=$created"
fi

out=$(bash "$init" 2>&1); rc=$?
repetido=$(counts)
pkey2=$(sqlite3 "$db" "SELECT value FROM meta WHERE name='project_key';")
if [ "$rc" -eq 0 ] && [ "$repetido" = "$inicial" ] && [ "$pkey2" = "$pkey" ]; then
  ok "dos init limpios seguidos dejan el mismo estado ($repetido)"
else
  ko "dos init limpios seguidos dejan el mismo estado" "rc=$rc antes=$inicial despues=$repetido clave_antes=$pkey clave_despues=$pkey2 salida: $out"
fi

# --- Caso 1b: --demo incorpora el fixture ----------------------------------
rm -rf "$ACM_HOME/.agent-memory"
out=$(bash "$init" --demo 2>&1); rc=$?
con_demo=$(counts)
if [ "$rc" -eq 0 ] && [ "$con_demo" = "4/2/6/1/3" ]; then
  ok "--demo aplica el fixture completo ($con_demo)"
else
  ko "--demo aplica el fixture completo" "rc=$rc filas=$con_demo salida: $out"
fi

# --- Caso 2: el seed deja active, superseded y needs_review ----------------
statuses=$(sqlite3 "$db" "SELECT group_concat(status||':'||n, ',') FROM
  (SELECT status, count(*) AS n FROM observations GROUP BY status ORDER BY status);")
case "$statuses" in
  *active:*superseded:*needs_review:* | *active:*needs_review:*superseded:* | \
  *superseded:*active:*needs_review:* | *superseded:*needs_review:*active:* | \
  *needs_review:*active:*superseded:* | *needs_review:*superseded:*active:*)
    ok "seed: observations tiene active, superseded y needs_review ($statuses)" ;;
  *) ko "seed: observations tiene active, superseded y needs_review" "$statuses" ;;
esac

decisiones=$(sqlite3 "$db" "SELECT count(*) FROM observations WHERE kind='decision' AND status='active' AND topic_key='storage/db-per-project';")
superseded_by=$(sqlite3 "$db" "SELECT superseded_by FROM observations WHERE topic_key='storage/db-per-session';")
active_target=$(sqlite3 "$db" "SELECT status FROM observations WHERE id='$superseded_by';")
if [ "$decisiones" = "1" ] && [ "$active_target" = "active" ]; then
  ok "seed: una decisión activa por tema y superseded_by apunta a la activa"
else
  ko "seed: decisión activa y cadena de sustitución" "activas=$decisiones destino=$active_target"
fi

prefs=$(sqlite3 "$db" "SELECT count(*) FROM preferences WHERE status='active';")
if [ "$prefs" = "3" ]; then
  ok "seed: tres preferencias activas"
else
  ko "seed: tres preferencias activas" "encontradas=$prefs"
fi

# --- Caso 3: el helper canónico de content_hash (DESIGN §5.2) --------------
calc=$(sqlite3 "$db" "SELECT kind||char(9)||coalesce(title,'')||char(9)||coalesce(body,'')||char(9)||coalesce(rationale,'')||char(9)||coalesce(alternatives,'')||char(9)||coalesce(consequences,'')||char(9)||coalesce(topic_key,'')||char(9)||content_hash FROM observations LIMIT 1;" | python3 -c "
import json, sqlite3, subprocess, sys
linea = sys.stdin.readline().rstrip('\n').split('\t')
datos = dict(zip(['kind','title','body','rationale','alternatives','consequences','topic_key'], linea[:-1]))
r = subprocess.run([sys.executable, sys.argv[1], 'observations'], input=json.dumps(datos, ensure_ascii=False), capture_output=True, text=True)
print('OK' if r.stdout.strip() == linea[-1] else 'DIFF')
" "$example_dir/tools/content-hash.py")
if [ "$calc" = "OK" ]; then
  ok "tools/content-hash.py reproduce el content_hash del seed (DESIGN §5.2)"
else
  ko "tools/content-hash.py reproduce el content_hash del seed" "$calc"
fi

# --- Caso 4: deduplicación exacta como garantía del esquema ----------------
out=$(sqlite3 "$db" "INSERT INTO observations
  (id, session_id, agent_id, source, kind, title, body, confidence, status,
   duplicate_count, last_seen_at, content_hash, created_at, updated_at)
  SELECT '01a1f600-2222-7081-9000-000000000009', session_id, agent_id, source,
         kind, title, body, confidence, status, duplicate_count, last_seen_at,
         content_hash, created_at, updated_at
  FROM observations WHERE status='active' LIMIT 1;" 2>&1); rc=$?
if [ "$rc" -ne 0 ] && printf '%s' "$out" | grep -Fq 'UNIQUE constraint failed: observations.content_hash'; then
  ok "UNIQUE(content_hash) impide una segunda fila con el mismo contenido"
else
  ko "UNIQUE(content_hash) impide una segunda fila con el mismo contenido" "rc=$rc salida: $out"
fi

# --- Casos 5+: binario Go ACM (start, aif y --version) ---------------------
# El binario Go es la única implementación de ACM. La suite lo construye con
# `go build` y lo prueba contra la misma base temporal.
command -v go >/dev/null 2>&1 || { echo "falta go en PATH (binario ACM)" >&2; exit 1; }
go_dir="$example_dir/go"
acm_bin="$tmp/acm"
if (cd "$go_dir" && go build -o "$acm_bin" ./cmd/acm) >/dev/null 2>&1; then
  ok "go build construye el binario acm"
else
  ko "go build construye el binario acm" "falló; ejecuta go build ./... en $go_dir"
  printf '\n%d ok, %d fallos\n' "$passed" "$failed"
  exit 1
fi

export OPENCODE_SESSION_ID="suite-go"

# Caso 5: --version.
out=$("$acm_bin" --version 2>&1); rc=$?
if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -Eq '^acm [0-9]+\.[0-9]+\.[0-9]+( \([0-9A-Za-z.-]+\))?$'; then
  ok "acm --version sale 0 con la versión ($out)"
else
  ko "acm --version sale 0 con la versión" "rc=$rc salida: $out"
fi

# Caso 6: start abre la sesión con su objetivo.
out=$("$acm_bin" start --goal "suite go" 2>&1); rc=$?
rows=$(sqlite3 "$db" "SELECT count(*) FROM sessions WHERE id='suite-go' AND goal='suite go' AND status='open';")
if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -Fq 'Sesión iniciada.' \
  && printf '%s' "$out" | grep -Fq 'Objetivo: suite go' && [ "$rows" = "1" ]; then
  ok "acm start abre la sesión y muestra el objetivo"
else
  ko "acm start abre la sesión y muestra el objetivo" "rc=$rc filas=$rows salida: $out"
fi

# Caso 7: start restaura la sesión abierta.
out=$("$acm_bin" start 2>&1); rc=$?
rows=$(sqlite3 "$db" "SELECT count(*) FROM sessions WHERE id='suite-go';")
if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -Fq 'Sesión restaurada.' && [ "$rows" = "1" ]; then
  ok "acm start restaura la sesión sin duplicarla"
else
  ko "acm start restaura la sesión sin duplicarla" "rc=$rc filas=$rows salida: $out"
fi

# Caso 8: discovery AIF sin operation.
out=$(printf '%s' '{"aif":"0.2"}' | "$acm_bin" aif 2>&1); rc=$?
ops=$(printf '%s' "$out" | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["operations"]))' 2>/dev/null)
core=$(printf '%s' "$out" | python3 -c 'import json,sys; ids={o["id"] for o in json.load(sys.stdin)["operations"]}; print("yes" if {"decision","learning","discovery","bugfix","pattern","architecture","preference","recall","checkpoint","close"} <= ids else "no")' 2>/dev/null)
if [ "$rc" -eq 0 ] && [ "$ops" -ge 10 ] 2>/dev/null && [ "$core" = "yes" ] && ! printf '%s' "$out" | grep -Fq '"result"'; then
  ok "acm aif discovery enumera las operaciones base y sale 0 ($ops)"
else
  ko "acm aif discovery enumera las operaciones base y sale 0" "rc=$rc ops=$ops core=$core salida: $out"
fi

# Caso 9: input_needed cuando falta un dato obligatorio del formulario.
out=$(printf '%s' '{"aif":"0.2","operation":"learning","input":{"title":"Solo el título"}}' | "$acm_bin" aif 2>&1); rc=$?
if [ "$rc" -eq 2 ] && printf '%s' "$out" | grep -Fq '"result":"input_needed"' \
  && printf '%s' "$out" | grep -Fq '"missing":["body"]'; then
  ok "acm aif input_needed sale 2 con el campo que falta"
else
  ko "acm aif input_needed sale 2 con el campo que falta" "rc=$rc salida: $out"
fi

# Caso 10: invalid cuando un valor no está en el conjunto cerrado.
out=$(printf '%s' '{"aif":"0.2","operation":"learning","input":{"title":"T","body":"B","confidence":"quizá"}}' | "$acm_bin" aif 2>&1); rc=$?
if [ "$rc" -eq 2 ] && printf '%s' "$out" | grep -Fq '"result":"invalid"' \
  && printf '%s' "$out" | grep -Fq '"confidence"'; then
  ok "acm aif invalid sale 2 con el campo culpable"
else
  ko "acm aif invalid sale 2 con el campo culpable" "rc=$rc salida: $out"
fi

# Caso 11: executed y consolidación por content_hash.
learning='{"aif":"0.2","operation":"learning","input":{"title":"Suite Go ejecutada","body":"La batería bash habla con el binario Go.","topic":"suite/go"}}'
out=$(printf '%s' "$learning" | "$acm_bin" aif 2>&1); rc=$?
out2=$(printf '%s' "$learning" | "$acm_bin" aif 2>&1); rc2=$?
obs=$(sqlite3 "$db" "SELECT count(*) FROM observations WHERE title='Suite Go ejecutada';")
if [ "$rc" -eq 0 ] && [ "$rc2" -eq 0 ] \
  && printf '%s' "$out" | grep -Fq '"result":"executed"' \
  && printf '%s' "$out" | grep -Fq '"result":"created"' \
  && printf '%s' "$out2" | grep -Fq '"result":"consolidated"' \
  && [ "$obs" = "1" ]; then
  ok "acm aif executed crea y consolida sin duplicar la fila"
else
  ko "acm aif executed crea y consolida sin duplicar la fila" "rc1=$rc rc2=$rc2 filas=$obs salida1: $out salida2: $out2"
fi

# Caso 12: close cierra con checkpoint; después un recuerdo se conserva
# vinculado a la sesión cerrada (la sesión es procedencia, no permiso).
out=$(printf '%s' '{"aif":"0.2","operation":"close","input":{"summary":"Suite Go cerrada"}}' | "$acm_bin" aif 2>&1); rc=$?
status=$(sqlite3 "$db" "SELECT status FROM sessions WHERE id='suite-go';")
out2=$(printf '%s' '{"aif":"0.2","operation":"learning","input":{"title":"T","body":"B"}}' | "$acm_bin" aif 2>&1); rc2=$?
link=$(sqlite3 "$db" "SELECT session_id FROM observations WHERE title='T';")
if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -Fq '"result":"executed"' \
  && [ "$status" = "closed" ] \
  && [ "$rc2" -eq 0 ] && printf '%s' "$out2" | grep -Fq '"result":"executed"' \
  && printf '%s' "$out2" | grep -Fq '"result":"created"' \
  && [ "$link" = "suite-go" ]; then
  ok "acm aif conserva tras close vinculado a la sesión cerrada"
else
  ko "acm aif conserva tras close vinculado a la sesión cerrada" "rc1=$rc estado=$status rc2=$rc2 vínculo=$link salida1: $out salida2: $out2"
fi

# Caso 13: paridad multi-escritor del wiring de rationale (review tk-84, F1).
OPENCODE_SESSION_ID=suite-parity "$acm_bin" start >/dev/null 2>&1
printf '%s' '{"aif":"0.2","operation":"bugfix","input":{"title":"Paridad de rationale","body":"El digest debe incluir el motivo.","rationale":"Causa raíz E_TAG."}}' \
  | OPENCODE_SESSION_ID=suite-parity "$acm_bin" aif >/dev/null 2>&1
parity=$(sqlite3 "$db" "SELECT content_hash FROM observations WHERE title='Paridad de rationale';")
pyhash=$(printf '%s' '{"kind":"bugfix","title":"Paridad de rationale","body":"El digest debe incluir el motivo.","rationale":"Causa raíz E_TAG.","alternatives":"","consequences":"","topic_key":""}' \
  | python3 "$example_dir/tools/content-hash.py" observations)
if [ -n "$parity" ] && [ "$parity" = "$pyhash" ]; then
  ok "acm aif bugfix alimenta content_hash igual que content-hash.py (paridad)"
else
  ko "acm aif bugfix alimenta content_hash igual que content-hash.py (paridad)" "go=$parity python=$pyhash"
fi

# --- Caso 14: checkpoint y supersesión en una sola transacción -------------
OPENCODE_SESSION_ID=suite-cp "$acm_bin" start >/dev/null 2>&1
for step in "estado uno|paso uno" "estado dos|paso dos"; do
  state=${step%%|*}
  next=${step##*|}
  printf '%s' "{\"aif\":\"0.2\",\"operation\":\"checkpoint\",\"input\":{\"state\":\"$state\",\"next_steps\":\"$next\"}}" \
    | OPENCODE_SESSION_ID=suite-cp "$acm_bin" aif >/dev/null 2>&1
done
activos=$(sqlite3 "$db" "SELECT count(*) FROM checkpoints WHERE session_id='suite-cp' AND status='active';")
superseded=$(sqlite3 "$db" "SELECT count(*) FROM checkpoints WHERE session_id='suite-cp' AND status='superseded';")
vigente=$(sqlite3 "$db" "SELECT state FROM checkpoints WHERE session_id='suite-cp' AND status='active';")
if [ "$activos" = "1" ] && [ "$superseded" = "1" ] && [ "$vigente" = "estado dos" ]; then
  ok "checkpoint inserta y supersede al anterior en una transacción"
else
  ko "checkpoint inserta y supersede al anterior en una transacción" "activos=$activos superseded=$superseded vigente=$vigente"
fi

# --- Caso 15: el checkpoint vigente se elige entre muchos activos ----------
OPENCODE_SESSION_ID=suite-window "$acm_bin" start >/dev/null 2>&1
for i in $(seq 1 12); do
  ts=$(printf '2026-11-19T00:%02d:00Z' "$i")
  hash="sha256:$(printf 'ventana %d' "$i" | sha256sum | cut -d' ' -f1)"
  sqlite3 "$db" "INSERT INTO checkpoints
    (id, session_id, agent_id, source, goal, state, next_steps, status,
     content_hash, created_at, updated_at)
    VALUES ('01a3c000-0000-7000-8000-$(printf '%012d' "$i")', 'suite-window',
            'suite', 'agent', 'objetivo', 'estado $i', 'paso $i', 'active',
            '$hash', '$ts', '$ts');"
done
out=$("$acm_bin" start --session suite-window 2>&1)
if printf '%s' "$out" | grep -Fq 'Estado: estado 12'; then
  ok "acm start elige el checkpoint vigente entre 12 activos"
else
  ko "acm start elige el checkpoint vigente entre 12 activos" "salida: $out"
fi

# --- Casos 16-18: concurrencia sobre SQLite --------------------------------
# (a) dos init.sh del mismo proyecto, (b) init.sh junto a escritores acm,
# (c) proyectos independientes. Criterio: ninguna base corrupta, ninguna
# escritura perdida y ningún fichero compartido.

conc_home="$tmp/concurrente"
conc_db="$conc_home/.agent-memory/memory.db"
fallos_init=0
for i in $(seq 1 10); do
  rm -rf "$conc_home/.agent-memory"
  ACM_HOME="$conc_home" ACM_ALIAS=conc bash "$init" >/dev/null 2>&1 &
  p1=$!
  ACM_HOME="$conc_home" ACM_ALIAS=conc bash "$init" >/dev/null 2>&1 &
  p2=$!
  wait "$p1" || fallos_init=$((fallos_init + 1))
  wait "$p2" || fallos_init=$((fallos_init + 1))
  [ "$(sqlite3 "$conc_db" 'PRAGMA integrity_check;' 2>/dev/null)" = "ok" ] \
    || fallos_init=$((fallos_init + 1))
done
conc_meta=$(sqlite3 "$conc_db" "SELECT count(*) FROM meta;")
conc_key=$(sqlite3 "$conc_db" "SELECT value FROM meta WHERE name='project_key';")
if [ "$fallos_init" -eq 0 ] && [ "$conc_meta" = "4" ] && [ -n "$conc_key" ]; then
  ok "concurrencia (a): 10 iteraciones de dos init en paralelo sin corrupción"
else
  ko "concurrencia (a): dos init en paralelo" "fallos=$fallos_init meta=$conc_meta clave=$conc_key"
fi

# (b) init.sh concurrente con escritores del binario sobre una base ya creada.
b_home="$tmp/proyecto-b"
b_db="$b_home/.agent-memory/memory.db"
ACM_HOME="$b_home" ACM_ALIAS=init-b bash "$init" >/dev/null 2>&1
ACM_HOME="$b_home" ACM_ALIAS=init-b "$acm_bin" start --session p-b >/dev/null 2>&1
fallos_b=0
for i in $(seq 1 5); do
  ACM_HOME="$b_home" ACM_ALIAS=init-b bash "$init" >/dev/null 2>&1 &
  pb=$!
  printf '%s' "{\"aif\":\"0.2\",\"operation\":\"learning\",\"input\":{\"session\":\"p-b\",\"title\":\"concurrente $i\",\"body\":\"cuerpo $i\"}}" \
    | ACM_HOME="$b_home" ACM_ALIAS=init-b "$acm_bin" aif >/dev/null 2>&1 &
  pw=$!
  wait "$pb" || fallos_b=$((fallos_b + 1))
  wait "$pw" || fallos_b=$((fallos_b + 1))
done
b_rows=$(sqlite3 "$b_db" "SELECT count(*) FROM observations WHERE title LIKE 'concurrente %';")
if [ "$fallos_b" -eq 0 ] && [ "$b_rows" = "5" ]; then
  ok "concurrencia (b): init.sh y 5 escritores acm no se pisan"
else
  ko "concurrencia (b): init.sh y 5 escritores acm no se pisan" "fallos=$fallos_b filas=$b_rows"
fi

# (c) proyectos independientes en paralelo.
ACM_HOME="$tmp/proyecto-c1" ACM_ALIAS=conc-c1 bash "$init" >/dev/null 2>&1 &
pc1=$!
ACM_HOME="$tmp/proyecto-c2" ACM_ALIAS=conc-c2 bash "$init" >/dev/null 2>&1 &
pc2=$!
wait "$pc1"; rc1=$?
wait "$pc2"; rc2=$?
key1=$(sqlite3 "$tmp/proyecto-c1/.agent-memory/memory.db" "SELECT value FROM meta WHERE name='project_key';" 2>/dev/null)
key2=$(sqlite3 "$tmp/proyecto-c2/.agent-memory/memory.db" "SELECT value FROM meta WHERE name='project_key';" 2>/dev/null)
if [ "$rc1" -eq 0 ] && [ "$rc2" -eq 0 ] && [ -n "$key1" ] && [ -n "$key2" ] && [ "$key1" != "$key2" ]; then
  ok "concurrencia (c): dos proyectos independientes, aislados y con clave propia"
else
  ko "concurrencia (c): dos proyectos independientes" "rc1=$rc1 rc2=$rc2 key1=$key1 key2=$key2"
fi

# --- Caso 19: ACM no escribe los metadatos administrativos -----------------
meta_before=$(sqlite3 "$db" "SELECT count(*)||':'||coalesce(group_concat(id||name||value,'|'),'') FROM meta;")
printf '%s' '{"aif":"0.2","operation":"learning","input":{"session":"suite-parity","title":"Meta intacta","body":"Las capturas no tocan meta."}}' \
  | "$acm_bin" aif >/dev/null 2>&1
meta_after=$(sqlite3 "$db" "SELECT count(*)||':'||coalesce(group_concat(id||name||value,'|'),'') FROM meta;")
if [ "$meta_before" = "$meta_after" ]; then
  ok "acm no modifica las filas de meta"
else
  ko "acm no modifica las filas de meta" "antes=$meta_before despues=$meta_after"
fi

# --- Caso 20: el fixture de benchmark respeta el esquema -------------------
mkdir -p "$tmp/fixture"
fixture_db="$tmp/fixture/memory.db"
if python3 "$example_dir/tools/gen-fixture.py" --db "$fixture_db" \
     --observations 10000 --sessions 100 >/dev/null 2>"$tmp/fixture.err"; then
  fixture_dups=$(sqlite3 "$fixture_db" \
    "SELECT count(*) FROM (SELECT topic_key FROM observations
       WHERE kind='decision' AND status='active'
       GROUP BY topic_key HAVING count(*) > 1);")
  fixture_dangling=$(sqlite3 "$fixture_db" \
    "SELECT count(*) FROM observations
       WHERE status='superseded' AND superseded_by IS NULL;")
  if [ "$fixture_dups" -eq 0 ] && [ "$fixture_dangling" -eq 0 ]; then
    ok "gen-fixture respeta una decisión activa por tema y la cadena de sustitución"
  else
    ko "gen-fixture respeta el esquema" "duplicados=$fixture_dups huérfanas=$fixture_dangling"
  fi
else
  ko "gen-fixture genera una base válida" "$(tail -1 "$tmp/fixture.err")"
fi

# --- Resultado -------------------------------------------------------------
printf '\n%d ok, %d fallos\n' "$passed" "$failed"
[ "$failed" -eq 0 ]
