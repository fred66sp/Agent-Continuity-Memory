# Evidencia — métricas ACM sobre el binario Go con 10 240 observaciones

> **Medición vigente (2026-11-28).** Mide `acm start` y `acm aif`
> invocando el binario Go como proceso real sobre SQLite. Sustituye como
> medición vigente la línea base histórica de DB-AI, que se conserva en
> `scenarios/evidence/evidence-benchmark.md`.

- **Fecha de ejecución:** 2026-11-28T08:01:50Z (UTC).
- **Binario medido:** `/home/alfredo/PROJECTS/Agent-Continuity-Memory/go/acm` → `acm 0.2.0 (319c043)`.
- **Hardware:** AMD Ryzen 7 5825U with Radeon Graphics, 16 núcleos visibles, MemTotal 7.2 GiB, kernel `Linux-6.18.33.2-microsoft-standard-WSL2-x86_64-with-glibc2.43`.
- **Fixture:** `tools/gen-fixture.py --seed 20261119`; 1024 sesiones, 10240 observaciones (1024 checkpoints, 12 preferencias).
- **Sesión de reanudación:** `01a21f56-bddd-77eb-b5fa-d8164070402b` (última abierta con checkpoint activo, elegida de forma determinista).
- **Alcance:** M-ACM-01 a M-ACM-04. M-ACM-05 no se mide aquí.
- **Objetivos (PRD §7):** M-ACM-01 ≤ 6 invocaciones; M-ACM-02 p95 ≤ 150 ms; M-ACM-03 ≤ 2000 tokens; M-ACM-04 ≤ 3 invocaciones por captura.

## Método

1. **Fixture determinista.** `tools/gen-fixture.py` crea una vez la base en
   `<workdir>/home/.agent-memory/memory.db` con la semilla indicada.
   Se calcula su SHA-256 antes y después de medir y se aborta si cambia.
2. **Proceso real, no SQLite directo.** Cada invocación ejecuta el binario con
   `ACM_HOME` apuntando a un home cuyo `.agent-memory/memory.db` es una
   copia del fixture; el script no consulta la base con sqlite3 salvo para
   elegir la sesión y contar filas.
3. **M-ACM-01.** Guion de reanudación: una invocación
   `acm start --session 01a21f56-bddd-77eb-b5fa-d8164070402b`. Se cuentan invocaciones de proceso y
   se exige que el stdout contenga `## Sesión anterior`, `## Decisiones vigentes`
   y `## Preferencias activas`.
4. **M-ACM-02/03.** 3 repeticiones de calentamiento excluidas y
   100 medidas; cada una sobre una copia nueva de `memory.db`
   (y sus `-wal`/`-shm` si existen), borrada al terminar. Tiempo de pared con
   `time.perf_counter()`, incluido el arranque del proceso. Percentil por
   rango más cercano, la misma definición de `tests/benchmark.py`.
5. **M-ACM-03.** Mediana de bytes UTF-8 de stdout / 4; stderr
   excluido. Es una aproximación declarada, no un conteo de tokenizador.
6. **M-ACM-04.** 10 repeticiones, cada una sobre copia propia:
   una invocación `acm aif` de captura (`learning` con título y cuerpo
   únicos) y una invocación `acm aif` de verificación (`inspect` de las
   observaciones activas de la misma sesión, lectura equivalente a `recall`).
   Se cuentan invocaciones por captura y se exige encontrar el título
   capturado en las 10 repeticiones.

## Resultados

### M-ACM-01 — invocaciones por reanudación

- Invocaciones contadas: **1**.
- Secciones presentes: sí.
- Bytes de stdout de la invocación verificada: 3891.

### M-ACM-02 — latencia p95 por invocación

| Estadístico | ms |
|---|---|
| n | 100 |
| p50 | 26.92 |
| **p95** | **29.86** |
| p99 | 30.63 |
| mínimo | 25.21 |
| máximo | 37.44 |

### M-ACM-03 — contexto por reanudación

- Bytes de stdout: mediana **3891**, rango 3891–3891.
- Tokens estimados (`bytes/4`): **973** (rango 973–973).

### M-ACM-04 — captura consolidada con verificación

- Invocaciones por captura: `[2, 2, 2, 2, 2, 2, 2, 2, 2, 2]`; máximo **2**.
- Verificaciones correctas: **10/10**.

## Tabla de objetivos, resultados y veredictos

| Métrica | Objetivo (PRD §7) | Resultado medido | Veredicto |
|---|---|---|---|
| M-ACM-01 Invocaciones por reanudación | ≤ 6 | 1 invocación de proceso | **SUPERADO** |
| M-ACM-02 Latencia p95 por invocación | ≤ 150 ms | 29.86 ms (n=100) | **SUPERADO** |
| M-ACM-03 Contexto por reanudación | ≤ 2000 tokens (`bytes/4`) | 973 tokens (3891 B) | **SUPERADO** |
| M-ACM-04 Coste de captura consolidada | ≤ 3 invocaciones | 2 por captura, verificación 10/10 | **SUPERADO** |

## Límites y lo no medido

- `bytes/4` es una aproximación declarada, no un conteo del
  tokenizador de un modelo; stderr queda excluido.
- El tiempo incluye el arranque del proceso en cada invocación; no hay
  fijación de CPU ni de frecuencia, así que los valores absolutos pueden
  variar entre ejecuciones y máquinas.
- Solo se mide la reanudación con sesión conocida y el guion que ejecuta el
  binario en una invocación; no se mide la reanudación en frío ni la
  variante de guion de DB-AI, que permanece como historia.
- El contexto lo acota el producto: hasta 5 entradas por bloque (`Block` en
  `go/internal/memory/continuity.go`) y las decisiones se eligen por recencia,
  no por tema. La sesión debe estar abierta: `acm start` rechaza reanudar una
  sesión cerrada.
- El guion no reproduce el escenario mínimo del PRD §7 (una sesión previa,
  tres decisiones activas y dos preferencias), sino el fixture grande; el
  número de invocaciones es el mismo.
- La verificación de M-ACM-04 usa `inspect` por sesión, lectura equivalente
  a `recall`: devuelve la fila capturada sin depender de la página máxima de
  1000 observaciones activas que lee `recall` antes de filtrar.
- M-ACM-05 no se mide: requiere agentes reales y evaluación humana.
- El fixture se regenera en cada ejecución y, sin `--now`, sus UUIDv7 y
  marcas de tiempo cambian; las cuentas y los bytes del contexto no
  (comprobado en dos ejecuciones consecutivas).
