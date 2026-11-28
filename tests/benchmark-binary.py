#!/usr/bin/env python3
"""Mide M-ACM-01 a M-ACM-04 invocando el binario Go `acm` (proceso real).

Sustituye la línea base histórica de DB-AI midiendo la reanudación con
`acm start` y la captura consolidada con `acm aif`, sobre el fixture
determinista de 10 240 observaciones. Solo biblioteca estándar.

Uso:
  python3 tests/benchmark-binary.py [--binary go/acm]
      [--workdir /tmp/acm-binary-bench] [--reps 100] [--seed 20261119]

Sale 0 si todas las comprobaciones se cumplen; != 0 en caso contrario.
"""
import argparse
import datetime as dt
import hashlib
import json
import math
import os
import platform
import shutil
import subprocess
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
GEN_FIXTURE = ROOT / "tools" / "gen-fixture.py"

# Objetivos del PRD §7. Factor de conversión declarado: bytes/4, el mismo que
# tests/benchmark.py (líneas 337 y 605).
OBJECTIVE_M1_INVOCATIONS = 6
OBJECTIVE_M2_P95_MS = 150.0
OBJECTIVE_M3_TOKENS = 2000
OBJECTIVE_M3_FAIL_TOKENS = 6000
OBJECTIVE_M4_INVOCATIONS = 3
BYTES_PER_TOKEN = 4
M4_CAPTURES = 10
WARMUPS = 3

REQUIRED_SECTIONS = ("## Sesión anterior", "## Decisiones vigentes",
                     "## Preferencias activas")


def fail(message):
    print(f"benchmark-binary: {message}", file=sys.stderr)
    sys.exit(1)


def percentile(values, p):
    ordered = sorted(values)
    k = max(0, min(len(ordered) - 1, math.ceil(p / 100 * len(ordered)) - 1))
    return ordered[k]


def stats(values):
    return {
        "n": len(values),
        "min": min(values),
        "p50": percentile(values, 50),
        "p95": percentile(values, 95),
        "p99": percentile(values, 99),
        "max": max(values),
    }


def ms(value):
    return f"{value:.2f}"


def hardware():
    cpu = "UNKNOWN"
    mem_kb = None
    with open("/proc/cpuinfo", encoding="utf-8") as fh:
        for line in fh:
            if line.startswith("model name"):
                cpu = line.split(":", 1)[1].strip()
                break
    with open("/proc/meminfo", encoding="utf-8") as fh:
        for line in fh:
            if line.startswith("MemTotal"):
                mem_kb = int(line.split()[1])
                break
    return {
        "cpu": cpu,
        "cores": os.cpu_count(),
        "mem_gib": round(mem_kb / 1024 / 1024, 1) if mem_kb else None,
        "kernel": platform.platform(),
    }


def sha256(path):
    digest = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def copy_db(source, destination):
    """Copia la base y, si existen, sus ficheros -wal/-shm."""
    destination.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(source, destination)
    for suffix in ("-wal", "-shm"):
        side = Path(str(source) + suffix)
        if side.exists():
            shutil.copy2(side, Path(str(destination) + suffix))


def remove_db(destination):
    for suffix in ("", "-wal", "-shm"):
        path = Path(str(destination) + suffix)
        if path.exists():
            path.unlink()


def build_binary(binary):
    commit = subprocess.run(["git", "-C", str(ROOT), "rev-parse", "--short", "HEAD"],
                            capture_output=True, text=True)
    commit = commit.stdout.strip() if commit.returncode == 0 else "dev"
    cmd = ["go", "build", "-ldflags", f"-X main.commit={commit}",
           "-o", str(binary.resolve()), "./cmd/acm"]
    proc = subprocess.run(cmd, cwd=str(ROOT / "go"), capture_output=True, text=True)
    if proc.returncode != 0:
        fail(f"no se pudo construir el binario ({' '.join(cmd)}): {proc.stderr.strip()}")


def ensure_binary(path):
    if path.is_file() and os.access(path, os.X_OK):
        return
    print(f"benchmark-binary: binario ausente en {path}; construyendo", file=sys.stderr)
    build_binary(path)
    if not path.is_file():
        fail(f"el binario no existe tras construir: {path}")


def env_for(home):
    env = os.environ.copy()
    env["ACM_HOME"] = str(home)
    env.pop("ACM_ALIAS", None)
    env.pop("OPENCODE_SESSION_ID", None)
    return env


def run_binary(binary, args, home, stdin_data=None):
    return subprocess.run([str(binary), *args], input=stdin_data,
                          capture_output=True, text=True, env=env_for(home))


def pick_sessions(db):
    """Sesión de reanudación (abierta con checkpoint activo) y sesión de captura.

    `acm start` rechaza reanudar una sesión cerrada (E_CONSTRAINT), así que la
    sesión elegida es la última abierta con checkpoint activo, ordenada de forma
    determinista.
    """
    import sqlite3
    con = sqlite3.connect(f"file:{db}?mode=ro", uri=True)
    try:
        row = con.execute(
            "SELECT s.id FROM sessions s "
            "JOIN checkpoints c ON c.session_id = s.id AND c.status = 'active' "
            "WHERE s.status = 'open' "
            "ORDER BY s.started_at DESC, s.id DESC LIMIT 1").fetchone()
        counts = {
            table: con.execute(f"SELECT count(*) FROM {table}").fetchone()[0]
            for table in ("sessions", "observations", "checkpoints", "preferences")
        }
    finally:
        con.close()
    if row is None:
        fail("el fixture no tiene sesiones abiertas con checkpoint activo")
    return row[0], counts


def main():
    ap = argparse.ArgumentParser(description=__doc__,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--binary", default=str(ROOT / "go" / "acm"),
                    help="ruta del binario acm (por defecto go/acm)")
    ap.add_argument("--workdir", default="/tmp/acm-binary-bench",
                    help="directorio de trabajo (por defecto /tmp/acm-binary-bench)")
    ap.add_argument("--reps", type=int, default=100,
                    help="repeticiones medidas de `acm start` (por defecto 100)")
    ap.add_argument("--seed", type=int, default=20261119,
                    help="semilla del fixture (por defecto 20261119)")
    ap.add_argument("--now", default=None,
                    help="instante final del fixture; por defecto, el de generación")
    args = ap.parse_args()

    binary = Path(args.binary)
    if not binary.is_absolute():
        binary = (ROOT / binary).resolve()
    ensure_binary(binary)

    workdir = Path(args.workdir)
    home = workdir / "home"
    db = home / ".agent-memory" / "memory.db"
    home.mkdir(parents=True, exist_ok=True)

    version_proc = run_binary(binary, ["--version"], home)
    if version_proc.returncode != 0:
        fail(f"`acm --version` falló: {version_proc.stderr.strip()}")
    version_text = version_proc.stdout.strip()

    # 1. Fixture una sola vez; determinista por (seed, now).
    gen = [sys.executable, str(GEN_FIXTURE), "--db", str(db), "--seed", str(args.seed)]
    if args.now:
        gen += ["--now", args.now]
    proc = subprocess.run(gen, capture_output=True, text=True)
    if proc.returncode != 0:
        fail(f"gen-fixture.py falló: {proc.stderr.strip()}")

    fixture_hash = sha256(db)
    session_id, counts = pick_sessions(db)
    capture_session = session_id

    errors = []
    start_output = None

    # 2. M-ACM-01: guion de reanudación = una invocación del binario.
    resumption_command = ["start", "--session", session_id]
    invocations_m1 = 1  # `acm start --session ID` devuelve todo el contexto

    # 3. M-ACM-02/03 con --reps repeticiones sobre copias; 3 de calentamiento.
    run_home = workdir / "run-home"
    run_db = run_home / ".agent-memory" / "memory.db"
    wall_ms = []
    stdout_bytes = []
    try:
        for index in range(args.reps + WARMUPS):
            remove_db(run_db)
            copy_db(db, run_db)
            started = time.perf_counter()
            proc = run_binary(binary, resumption_command, run_home)
            elapsed = (time.perf_counter() - started) * 1000.0
            if proc.returncode != 0:
                errors.append(f"`acm start` salió {proc.returncode}: {proc.stderr.strip()}")
                break
            if index < WARMUPS:
                continue
            wall_ms.append(elapsed)
            stdout_bytes.append(len(proc.stdout.encode("utf-8")))
            if start_output is None:
                start_output = proc.stdout
    finally:
        remove_db(run_db)

    if not wall_ms:
        fail("no se completó ninguna repetición medida")

    missing = [section for section in REQUIRED_SECTIONS
               if start_output is None or section not in start_output]
    if missing:
        errors.append("faltan secciones en `acm start`: " + ", ".join(missing))

    # 4. M-ACM-04: 10 capturas + verificación, cada una sobre copia propia.
    capture_invocations = []
    verified = 0
    capture_home = workdir / "capture-home"
    capture_db = capture_home / ".agent-memory" / "memory.db"
    try:
        for index in range(1, M4_CAPTURES + 1):
            remove_db(capture_db)
            copy_db(db, capture_db)
            title = f"Captura de benchmark binario {index}"
            body = f"Evidencia de captura consolidada número {index}."
            capture = {"aif": "0.2", "operation": "learning", "input": {
                "session": capture_session, "topic": "benchmark/binary-capture",
                "title": title, "body": body}}
            proc = run_binary(binary, ["aif"], capture_home,
                              stdin_data=json.dumps(capture, ensure_ascii=False))
            invocations = 1
            if proc.returncode != 0:
                errors.append(f"captura {index} salió {proc.returncode}: {proc.stderr.strip()}")
                capture_invocations.append(invocations)
                continue
            verify = {"aif": "0.2", "operation": "inspect", "input": {
                "resource": "observations", "session": capture_session,
                "status": "active", "limit": 200}}
            proc = run_binary(binary, ["aif"], capture_home,
                              stdin_data=json.dumps(verify, ensure_ascii=False))
            invocations += 1
            capture_invocations.append(invocations)
            if proc.returncode != 0:
                errors.append(f"verificación {index} salió {proc.returncode}: "
                              f"{proc.stderr.strip()}")
                continue
            try:
                response = json.loads(proc.stdout)
                items = response.get("outcome", {}).get("items", [])
            except json.JSONDecodeError:
                errors.append(f"verificación {index}: respuesta JSON ilegible")
                continue
            if any(item.get("title") == title for item in items):
                verified += 1
    finally:
        remove_db(capture_db)

    # 5. El fixture original no debe cambiar.
    if sha256(db) != fixture_hash:
        errors.append("el fixture original cambió durante la medición")

    # 6. Veredictos.
    sections_ok = not missing
    m1_ok = invocations_m1 <= OBJECTIVE_M1_INVOCATIONS and sections_ok
    timing = stats(wall_ms)
    m2_ok = timing["p95"] <= OBJECTIVE_M2_P95_MS
    median_bytes = percentile(stdout_bytes, 50)
    median_tokens = median_bytes / BYTES_PER_TOKEN
    m3_ok = median_tokens <= OBJECTIVE_M3_TOKENS
    max_capture_invocations = max(capture_invocations) if capture_invocations else None
    m4_ok = (max_capture_invocations is not None
             and max_capture_invocations <= OBJECTIVE_M4_INVOCATIONS
             and verified == M4_CAPTURES)

    if errors:
        for error in errors:
            print(f"benchmark-binary: {error}", file=sys.stderr)

    stamp = dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    hw = hardware()
    verdict = lambda ok: "SUPERADO" if ok else "FALLIDO"

    print(f"# Evidencia — métricas ACM sobre el binario Go con 10 240 observaciones")
    print()
    print(f"> **Medición vigente ({stamp[:10]}).** Mide `acm start` y `acm aif`")
    print(f"> invocando el binario Go como proceso real sobre SQLite. Sustituye como")
    print(f"> medición vigente la línea base histórica de DB-AI, que se conserva en")
    print(f"> `scenarios/evidence/evidence-benchmark.md`.")
    print()
    print(f"- **Fecha de ejecución:** {stamp} (UTC).")
    print(f"- **Binario medido:** `{binary}` → `{version_text}`.")
    print(f"- **Hardware:** {hw['cpu']}, {hw['cores']} núcleos visibles, "
          f"MemTotal {hw['mem_gib']} GiB, kernel `{hw['kernel']}`.")
    print(f"- **Fixture:** `tools/gen-fixture.py --seed {args.seed}`"
          + (f" --now {args.now}" if args.now else "")
          + f"; {counts['sessions']} sesiones, {counts['observations']} observaciones "
            f"({counts['checkpoints']} checkpoints, {counts['preferences']} preferencias).")
    print(f"- **Sesión de reanudación:** `{session_id}` (última abierta con checkpoint "
          f"activo, elegida de forma determinista).")
    print(f"- **Alcance:** M-ACM-01 a M-ACM-04. M-ACM-05 no se mide aquí.")
    print(f"- **Objetivos (PRD §7):** M-ACM-01 ≤ {OBJECTIVE_M1_INVOCATIONS} invocaciones; "
          f"M-ACM-02 p95 ≤ {OBJECTIVE_M2_P95_MS:.0f} ms; "
          f"M-ACM-03 ≤ {OBJECTIVE_M3_TOKENS} tokens; "
          f"M-ACM-04 ≤ {OBJECTIVE_M4_INVOCATIONS} invocaciones por captura.")
    print()
    print("## Método")
    print()
    print("1. **Fixture determinista.** `tools/gen-fixture.py` crea una vez la base en")
    print("   `<workdir>/home/.agent-memory/memory.db` con la semilla indicada.")
    print("   Se calcula su SHA-256 antes y después de medir y se aborta si cambia.")
    print("2. **Proceso real, no SQLite directo.** Cada invocación ejecuta el binario con")
    print(f"   `ACM_HOME` apuntando a un home cuyo `.agent-memory/memory.db` es una")
    print("   copia del fixture; el script no consulta la base con sqlite3 salvo para")
    print("   elegir la sesión y contar filas.")
    print("3. **M-ACM-01.** Guion de reanudación: una invocación")
    print(f"   `acm start --session {session_id}`. Se cuentan invocaciones de proceso y")
    print("   se exige que el stdout contenga `## Sesión anterior`, "
          "`## Decisiones vigentes`")
    print("   y `## Preferencias activas`.")
    print(f"4. **M-ACM-02/03.** {WARMUPS} repeticiones de calentamiento excluidas y")
    print(f"   {args.reps} medidas; cada una sobre una copia nueva de `memory.db`")
    print("   (y sus `-wal`/`-shm` si existen), borrada al terminar. Tiempo de pared con")
    print("   `time.perf_counter()`, incluido el arranque del proceso. Percentil por")
    print("   rango más cercano, la misma definición de `tests/benchmark.py`.")
    print(f"5. **M-ACM-03.** Mediana de bytes UTF-8 de stdout / {BYTES_PER_TOKEN}; stderr")
    print("   excluido. Es una aproximación declarada, no un conteo de tokenizador.")
    print(f"6. **M-ACM-04.** {M4_CAPTURES} repeticiones, cada una sobre copia propia:")
    print("   una invocación `acm aif` de captura (`learning` con título y cuerpo")
    print("   únicos) y una invocación `acm aif` de verificación (`inspect` de las")
    print("   observaciones activas de la misma sesión, lectura equivalente a `recall`).")
    print("   Se cuentan invocaciones por captura y se exige encontrar el título")
    print(f"   capturado en las {M4_CAPTURES} repeticiones.")
    print()
    print("## Resultados")
    print()
    print("### M-ACM-01 — invocaciones por reanudación")
    print()
    print(f"- Invocaciones contadas: **{invocations_m1}**.")
    print(f"- Secciones presentes: {'sí' if sections_ok else 'no'}"
          + (f" (faltan: {', '.join(missing)})" if missing else "") + ".")
    print(f"- Bytes de stdout de la invocación verificada: "
          f"{len(start_output.encode('utf-8')) if start_output else 0}.")
    print()
    print("### M-ACM-02 — latencia p95 por invocación")
    print()
    print(f"| Estadístico | ms |")
    print(f"|---|---|")
    print(f"| n | {timing['n']} |")
    print(f"| p50 | {ms(timing['p50'])} |")
    print(f"| **p95** | **{ms(timing['p95'])}** |")
    print(f"| p99 | {ms(timing['p99'])} |")
    print(f"| mínimo | {ms(timing['min'])} |")
    print(f"| máximo | {ms(timing['max'])} |")
    print()
    print("### M-ACM-03 — contexto por reanudación")
    print()
    print(f"- Bytes de stdout: mediana **{median_bytes}**, "
          f"rango {min(stdout_bytes)}–{max(stdout_bytes)}.")
    print(f"- Tokens estimados (`bytes/{BYTES_PER_TOKEN}`): "
          f"**{median_tokens:.0f}** (rango {min(stdout_bytes) / BYTES_PER_TOKEN:.0f}–"
          f"{max(stdout_bytes) / BYTES_PER_TOKEN:.0f}).")
    print()
    print("### M-ACM-04 — captura consolidada con verificación")
    print()
    print(f"- Invocaciones por captura: `{capture_invocations}`; "
          f"máximo **{max_capture_invocations}**.")
    print(f"- Verificaciones correctas: **{verified}/{M4_CAPTURES}**.")
    print()
    print("## Tabla de objetivos, resultados y veredictos")
    print()
    print("| Métrica | Objetivo (PRD §7) | Resultado medido | Veredicto |")
    print("|---|---|---|---|")
    print(f"| M-ACM-01 Invocaciones por reanudación | ≤ {OBJECTIVE_M1_INVOCATIONS} | "
          f"{invocations_m1} invocación de proceso | **{verdict(m1_ok)}** |")
    print(f"| M-ACM-02 Latencia p95 por invocación | ≤ {OBJECTIVE_M2_P95_MS:.0f} ms | "
          f"{ms(timing['p95'])} ms (n={timing['n']}) | **{verdict(m2_ok)}** |")
    print(f"| M-ACM-03 Contexto por reanudación | ≤ {OBJECTIVE_M3_TOKENS} tokens "
          f"(`bytes/{BYTES_PER_TOKEN}`) | {median_tokens:.0f} tokens "
          f"({median_bytes} B) | **{verdict(m3_ok)}** |")
    print(f"| M-ACM-04 Coste de captura consolidada | ≤ {OBJECTIVE_M4_INVOCATIONS} "
          f"invocaciones | {max_capture_invocations} por captura, "
          f"verificación {verified}/{M4_CAPTURES} | **{verdict(m4_ok)}** |")
    print()
    print("## Límites y lo no medido")
    print()
    print(f"- `bytes/{BYTES_PER_TOKEN}` es una aproximación declarada, no un conteo del")
    print("  tokenizador de un modelo; stderr queda excluido.")
    print("- El tiempo incluye el arranque del proceso en cada invocación; no hay")
    print("  fijación de CPU ni de frecuencia, así que los valores absolutos pueden")
    print("  variar entre ejecuciones y máquinas.")
    print("- Solo se mide la reanudación con sesión conocida y el guion que ejecuta el")
    print("  binario en una invocación; no se mide la reanudación en frío ni la")
    print("  variante de guion de DB-AI, que permanece como historia.")
    print("- El contexto lo acota el producto: hasta 5 entradas por bloque (`Block` en")
    print("  `go/internal/memory/continuity.go`) y las decisiones se eligen por recencia,")
    print("  no por tema. La sesión debe estar abierta: `acm start` rechaza reanudar una")
    print("  sesión cerrada.")
    print("- El guion no reproduce el escenario mínimo del PRD §7 (una sesión previa,")
    print("  tres decisiones activas y dos preferencias), sino el fixture grande; el")
    print("  número de invocaciones es el mismo.")
    print("- La verificación de M-ACM-04 usa `inspect` por sesión, lectura equivalente")
    print("  a `recall`: devuelve la fila capturada sin depender de la página máxima de")
    print("  1000 observaciones activas que lee `recall` antes de filtrar.")
    print("- M-ACM-05 no se mide: requiere agentes reales y evaluación humana.")
    print("- El fixture se regenera en cada ejecución y, sin `--now`, sus UUIDv7 y")
    print("  marcas de tiempo cambian; las cuentas y los bytes del contexto no")
    print("  (comprobado en dos ejecuciones consecutivas).")

    if errors or not (m1_ok and m2_ok and m3_ok and m4_ok):
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
