# Agent Continuity Memory (ACM) — PRD

**Versión:** 0.2.0 · **Estado:** vigente · **Fecha:** 2026-11-19 · **Última revisión:** 2026-11-28 · **Diseño técnico:** [DESIGN.md](DESIGN.md)
**Base:** SQLite local con acceso directo desde Go (`modernc.org/sqlite`). Histórico: hasta el 2026-11-27 se componía sobre la CLI DB-AI v0.2.0 (ADR-001).

## 1. Metadatos

| Campo | Valor |
|---|---|
| Nombre | Agent Continuity Memory (ACM) |
| Tipo | producto autónomo: CLI Go con AIF 0.2 integrado y SQLite local |
| Versión | 0.2.0 |
| Estado | vigente: veredictos en §7 y §17; sin brechas abiertas entre requisito y código (§14 y §18) |
| Propietario | PO del proyecto |
| Fecha | 2026-11-19 |
| Base funcional | SQLite 3 con `modernc.org/sqlite`; esquema v1 |
| Diseño técnico | [DESIGN.md](DESIGN.md) |
| Fuentes | §1.1 |

### 1.1 Fuentes inventariadas

| Fuente | Tipo | Procedencia | Fecha visible | Alcance | Limitación |
|---|---|---|---|---|---|
| PRD y DESIGN de db-ai (histórico) | documento | repositorio de db-ai | 2026-11-19 | contrato funcional y técnico de la composición anterior | ya no rige; procedencia de las garantías reimplementadas |
| `README.md` del repositorio | documento | repositorio | UNKNOWN | estado del producto y comandos mínimos | delega las formas exactas a DESIGN |
| ADR-001 del tablero | decisión | registro ADR | 2026-11-27 | SQLite directo sin DB-AI, aprobado por el PO | decisión de arquitectura vigente |
| `llms.txt` y `AGENTS.md` | documento | repositorio | UNKNOWN | mapa de fuentes y convenciones del repositorio | no contiene contratos de producto |
| documentación de Engram | documento web | https://github.com/Gentleman-Programming/engram | UNKNOWN | inspiración conceptual: sesiones, observaciones, `topic_key`, deduplicación, revisión y conflictos | no hay código local ni se clona; no se atribuye comportamiento a la versión usada |
| encargo de la tarea tk-18 | decisión | tablero tasks-ai | 2026-11-19 | objetivo, decisiones aprobadas y criterio de aceptación | no es un documento versionado; las decisiones aprobadas se registran en §16 |
| contratos de esta entrega | documento | este repositorio | 2026-11-19 | PRD y DESIGN de ACM | propuesta sujeta a revisión del PO |

## 2. Resumen y propósito

ACM es una memoria persistente de continuidad para agentes IA que trabajan en un proyecto. Registra sesiones, hallazgos, decisiones con justificación, checkpoints de reanudación y preferencias operativas en una base SQLite local por proyecto. Una sesión posterior consulta esa memoria con el CLI `acm`, que aplica filtros y búsqueda por términos, sin embeddings y sin servidor MCP.

El propósito de esta entrega es demostrar que SQLite y un binario Go con AIF bastan para construir continuidad verificable. El éxito se mide por la reanudación de trabajo con contexto acotado, por la trazabilidad de las decisiones y por la ausencia de un motor de memoria nuevo. ACM no clona Engram: adopta su vocabulario conceptual (sesiones, observaciones, decisiones, preferencias, revisión y obsolescencia) sobre las garantías que el esquema y el módulo Go ofrecen.

## 3. Universal Idea Model

> Un sistema de memoria persistente para agentes IA que trabajan en un proyecto, que registra conocimiento consolidado y checkpoints de reanudación en una base local por proyecto, para que la sesión siguiente retome el trabajo sin reconstruir el contexto desde cero. Los agentes obtienen continuidad verificable cuando consultan la memoria antes de actuar y capturan solo conocimiento reutilizable.

## 4. Problema y evidencia

### 4.1 Entorno y contexto

Los agentes trabajan por sesiones y pierden contexto al terminar, al compactar o al cambiar de modelo. El repositorio ya es agent-first: `AGENTS.md` define fuentes canónicas y el tablero registra el trabajo. Sin embargo, el conocimiento operativo de una sesión —qué se decidió, por qué, qué quedó pendiente y qué preferencias rigen— no tiene un lugar persistente y consultable por el agente. La memoria vive en la ventana de contexto, en documentos dispersos o en el historial de Git.

### 4.2 Personas afectadas

El agente IA que opera en el repositorio es la persona primaria: necesita reanudar sin repetir descubrimientos ni contradecir decisiones previas. El PO y el operador humano son personas secundarias: revisan decisiones, fijan preferencias y auditan por qué se hizo algo. Un agente de validación (ACM-05) comprueba invocaciones, latencia y contexto consumido.

La evidencia disponible es documental y operativa: `AGENTS.md`, la implementación Go, el tablero del proyecto y la documentación de Engram. No hay entrevistas ni analítica de uso; por tanto, el problema se sostiene como inferencia del modelo de trabajo, no como hecho medido.

### 4.3 Dinámica actual

Cada sesión nueva vuelve a explicar el proyecto. Los hallazgos se repiten, las decisiones se contradicen sin saber por qué se tomaron y los siguientes pasos se pierden tras una compactación. Cuando se guarda algo, suele ser una conversación completa o un resumen largo, que consume contexto y mezcla ruido con conocimiento. No existe una consulta acotada por proyecto que responda “qué sabemos, qué decidimos y por dónde seguimos”.

### 4.4 Síntomas observables

- Reexplicación de contexto al inicio de cada sesión.
- Decisiones repetidas o contradictorias sin referencia a la decisión anterior.
- Pérdida de próximos pasos tras compactar o cambiar de agente.
- Preferencias operativas repetidas en cada prompt en lugar de consultadas.
- Memoria almacenada como conversación cruda, difícil de filtrar y costosa en tokens.

### 4.5 Causas conocidas e hipótesis

Causas conocidas: la ventana de contexto es efímera; SQLite guarda datos pero no define una memoria; no hay un esquema de conocimiento del proyecto consensuado.

Hipótesis: un esquema pequeño y determinista, con recuperación acotada y consolidación deliberada, reduce el trabajo de reanudación sin añadir un motor nuevo. La validación de ACM-05 debe confirmar o refutar esta hipótesis. No se afirma que ACM resuelva toda pérdida de contexto ni que sustituya la documentación viva del repositorio.

### 4.6 Estado ideal

Una sesión nueva recupera el checkpoint activo, las decisiones vigentes y las preferencias aplicables en pocas invocaciones y poco contexto. Cada cambio de decisión deja una cadena trazable. Los duplicados exactos no crean filas nuevas. El conocimiento obsoleto se marca, no se borra en silencio. El repositorio no gana un motor de memoria, un servidor MCP ni una dependencia de proveedor LLM; el CLI `acm` es una pieza fina sobre SQLite.

## 5. Usuarios objetivo y personas

| Persona | Contexto | Necesidad | Evidencia | Qué la diferencia |
|---|---|---|---|---|
| Agente IA en un repositorio agent-first | sesiones con compactación y cambio de modelo | reanudar sin reconstruir; registrar decisiones y hallazgos | `AGENTS.md`, implementación Go, tablero del proyecto | escribe memoria y depende de comandos deterministas |
| PO y operador humano | revisión de alcance, decisiones y políticas | auditar por qué se decidió; fijar preferencias | tablero y convenciones del repositorio | puede crear preferencias sin sesión; no es identidad autenticada |
| Agente de validación | ACM-05 | medir invocaciones, latencia y contexto | criterio de aceptación de tk-18 | trabaja con fixtures reproducibles y compara resultados |

## 6. Objetivos y resultados esperados

### 6.1 Objetivos

- O-ACM-01: demostrar la composición SQLite + CLI Go con AIF sin un motor de memoria nuevo.
- O-ACM-02: reducir el contexto necesario para reanudar una sesión.
- O-ACM-03: conservar decisiones con justificación y cadena de sustitución.
- O-ACM-04: impedir duplicados exactos y hacer visible la obsolescencia.
- O-ACM-05: mantener la memoria local, privada y sin dependencia de proveedores LLM.

### 6.2 Resultados esperados

- Una sesión nueva obtiene checkpoint, decisiones activas y preferencias con una recuperación acotada.
- Un cambio de decisión conserva la decisión anterior y el motivo del cambio.
- Una segunda captura idéntica no crea una segunda fila.
- El repositorio no depende de un servicio externo ni de un motor nuevo.
- La memoria no contiene conversaciones completas ni prompts crudos por defecto.

## 7. Métricas de éxito

Las líneas base de M-ACM-01 a M-ACM-04 proceden de una medición histórica sobre DB-AI ([evidence-benchmark.md](../scenarios/evidence/evidence-benchmark.md)) y de su re-medición sobre el binario Go ([evidence-benchmark-binary.md](../scenarios/evidence/evidence-benchmark-binary.md)), ambas sobre un fixture determinista de 10 240 observaciones; la medición sobre el binario es la vigente. M-ACM-05 procede de [evidence-agents.md](../scenarios/evidence/evidence-agents.md), con dos agentes reales, y la base pequeña de [evidence-continuity.md](../scenarios/evidence/evidence-continuity.md). Los objetivos no cambian con la medición.

| Métrica | Definición | Método | Fuente | Línea base | Objetivo | Plazo | Umbral de fracaso |
|---|---|---|---|---|---|---|---|
| M-ACM-01 Invocaciones por reanudación | número de invocaciones de recuperación desde el inicio de una reanudación hasta disponer de checkpoint activo, decisiones activas relevantes y preferencias aplicables | guion reproducible con una sesión previa, tres decisiones activas y dos preferencias; el arnés cuenta invocaciones | evidence-benchmark.md §8 (histórica, DB-AI) | 5 en frío; 4 con `session_id` conocido (guion acotado) | ≤ 6 | ACM-05 | > 12 |
| M-ACM-02 Latencia de recuperación p95 | percentil 95 del tiempo de pared por invocación de lectura en la reanudación, con fixture de 10 000 observaciones en disco local | 100 repeticiones; reloj del arnés; hardware declarado en el informe | evidence-benchmark.md §8 (histórica, DB-AI) | p95 8,08 ms por invocación del guion acotado; 7,51 ms en las operaciones nuevas (n=800) | p95 ≤ 150 ms | ACM-05 | p95 > 500 ms |
| M-ACM-03 Contexto consumido por reanudación | bytes de stdout acumulados por las invocaciones de M-ACM-01, convertidos a tokens con un factor de conversión declarado en el informe | el arnés suma stdout; excluye stderr; declara la aproximación | evidence-benchmark.md §2 y §8 (histórica, DB-AI) | 1 444 tokens con `session_id` conocido (SUPERADO); 9 058 en frío y 19 660 con el guion completo anterior (FALLIDO) | ≤ 2 000 tokens | ACM-05 | > 6 000 tokens |
| M-ACM-04 Coste de captura consolidada | invocaciones de almacén por observación o decisión consolidada, sin contar la recuperación de un duplicado exacto, incluida la verificación posterior | el arnés cuenta invocaciones del escenario de captura | evidence-benchmark.md §4 (histórica, DB-AI) | 2 invocaciones por captura, con verificación posterior (10/10) | ≤ 3 | ACM-05 | > 6 |
| M-ACM-05 Reanudación correcta | proporción de cinco preguntas de reanudación respondidas correctamente usando solo la memoria, sin conversación ni Git | evaluador delegado con guion; contrasta respuestas con el estado del repositorio; ratifica el PO | evidence-agents.md | 5 de 5 por un evaluador delegado; ratificada por el PO el 2026-11-28 | 5 de 5 | ACM-05 | < 4 de 5 |

**M-ACM-03 depende del guion y se declara sin suavizarlo:** el guion acotado por `topic_key` y `pref_key` con `session_id` conocido cumple (1 444 tokens ≤ 2 000); el mismo guion en frío, sin sesión conocida, falla (9 058 tokens) porque la ventana de sesiones devuelve filas completas y no hay proyección (C-ACM-03). El objetivo permanece en 2 000 tokens. **M-ACM-05** se midió con dos agentes reales: un evaluador delegado la puntuó 5 de 5 y el PO ratificó la evaluación el 2026-11-28.

**Re-medición sobre el binario Go (2026-11-28, [evidence-benchmark-binary.md](../scenarios/evidence/evidence-benchmark-binary.md)):** con sesión abierta y conocido su identificador, `acm start` entrega checkpoint, decisiones y preferencias en una sola invocación. Resultados: M-ACM-01 1 invocación, M-ACM-02 p95 29,86 ms (n=100), M-ACM-03 973 tokens (3 891 bytes, factor bytes/4) y M-ACM-04 2 invocaciones por captura con verificación 10/10. Los cuatro objetivos se superan. El contexto está acotado por el producto (hasta 5 entradas por bloque, por recencia y no por tema) y la reanudación en frío sin identificador no forma parte de esta medición.

## 8. Alcance de esta versión

### 8.1 In scope

- Una base SQLite por proyecto en `.agent-memory/memory.db`; por defecto excluida por `.gitignore`, con opción del anfitrión de versionar solo la base.
- Esquema de memoria con `meta`, `sessions`, `observations` (incluidas las decisiones), `checkpoints` y `preferences`.
- Convenciones del adaptador `acm` y del bloque de memoria de `AGENTS.md` (ACM-04): cuándo capturar, cómo consolidar, cómo recuperar y cómo reconciliar conflictos.
- Ejemplo funcional y evidencias de validación (ACM-03 y ACM-05).
- Garantías deterministas del módulo Go: `BEGIN IMMEDIATE`, `busy_timeout` de 5 s, ETag de contenido, lote transaccional y errores clasificados.
- Procedencia declarada por fila: agente, sesión, fuente y marcas temporales.
- Administración por la propia interfaz de ACM: `inspect` consulta sesiones y
  conocimiento; `correct` corrige recuerdos y decisiones; `deactivate` los retira
  junto con preferencias. `close` regulariza sesiones anteriores sin abrir sesiones
  artificiales ni acceder directamente a SQLite.
- Diagnóstico de solo lectura con `acm doctor`: accesibilidad, integridad,
  compatibilidad de esquema, integridad referencial, recuentos y sesiones abiertas,
  sin reparación ni migración automática.

### 8.2 Out of scope

| Exclusión | Motivo |
|---|---|
| Clonar Engram: MCP, HTTP, nube, TUI o interfaz de conflictos | ACM usa SQLite y un CLI; no añade servidores ni protocolos |
| Guardar conversaciones, prompts o salidas de herramientas completas | la memoria guarda conocimiento consolidado y reutilizable, no un registro bruto |
| Embeddings, base vectorial, FTS o ranking semántico | ACM no los ofrece ni añade dependencias; `recall` es por términos |
| Daemon, planificador o interfaz gráfica | la CLI `acm` no añade dominio; la lógica de comportamiento vive en las convenciones del proyecto |
| Crear o migrar el esquema en ejecución | el DDL se aplica una sola vez con `init.sh`; no hay migrador automático |
| Memoria global o entre proyectos | el aislamiento es por proyecto; la memoria global queda fuera de esta versión |
| Autenticación, multiusuario o frontera de seguridad | el fichero SQLite no es una frontera de seguridad frente al acceso directo |
| Resolución automática de conflictos por LLM | ACM no depende de proveedores LLM; la reconciliación es una convención del proyecto |
| Sincronización remota o copia de seguridad automática | la base es local; la copia es responsabilidad del operador |
| Captura automática de cada evento | la captura es deliberada y consolidada; no es un registro de actividad |
| SQL arbitrario o CRUD genérico sobre la base | la administración usa un conjunto cerrado de recursos y filtros; el fichero no es una API |
| Reparación o migración automática de la base | `doctor` solo diagnostica; la reparación y la migración son intervenciones manuales autorizadas |
| Migraciones automáticas de esquema | `schema_version` habilita migraciones manuales y revisadas |

## 9. Épicas, capacidades y user stories

### Épica E-ACM-01: Aislamiento y bootstrap

- Como operador, quiero que cada proyecto tenga su propia base, para que la memoria de un proyecto no se mezcle con la de otro.
  - Trazabilidad: O-ACM-01, O-ACM-05; personas operador y agente; requisitos FR-ACM-01 y NFR-ACM-05.
  - Prioridad: alta, porque sin aislamiento no hay memoria de proyecto.
  - Criterios: §10 FR-ACM-01.

### Épica E-ACM-02: Sesiones y checkpoints

- Como agente, quiero registrar la sesión y un checkpoint de estado, para reanudar sin releer la conversación.
  - Trazabilidad: O-ACM-02; persona agente; FR-ACM-02 y FR-ACM-05.
  - Prioridad: alta, porque la reanudación es el resultado principal.
  - Criterios: §10 FR-ACM-02 y FR-ACM-05.

### Épica E-ACM-03: Observaciones y decisiones

- Como agente, quiero capturar hallazgos y decisiones con justificación, para no repetir descubrimientos ni contradecir decisiones anteriores.
  - Trazabilidad: O-ACM-03; personas agente y PO; FR-ACM-03 y FR-ACM-04.
  - Prioridad: alta, porque el conocimiento reutilizable es el núcleo de la memoria.
  - Criterios: §10 FR-ACM-03 y FR-ACM-04.

### Épica E-ACM-04: Recuperación selectiva

- Como agente, quiero recuperar por clave, filtro y texto con límites explícitos, para gastar poco contexto y responder rápido.
  - Trazabilidad: O-ACM-02; persona agente; FR-ACM-07 y NFR-ACM-04.
  - Prioridad: alta, porque la recuperación compite con la ventana de contexto.
  - Criterios: §10 FR-ACM-07 y §7.

### Épica E-ACM-05: Ciclo de vida y consolidación

- Como agente, quiero marcar conocimiento como obsoleto, sustituido o pendiente de revisión, para que la memoria no envejezca en silencio.
  - Trazabilidad: O-ACM-04; personas agente y PO; FR-ACM-08.
  - Prioridad: media-alta, porque la memoria sin ciclo de vida se degrada.
  - Criterios: §10 FR-ACM-08.

### Épica E-ACM-06: Concurrencia, procedencia y preferencias

- Como agente, quiero escribir con precondiciones y dejar procedencia, para no pisar a otro agente y poder auditar el origen.
  - Trazabilidad: O-ACM-05; personas agente y PO; FR-ACM-06, FR-ACM-09 y FR-ACM-10.
  - Prioridad: media-alta, porque varios agentes pueden compartir la base.
  - Criterios: §10 FR-ACM-06, FR-ACM-09 y FR-ACM-10.

### Épica E-ACM-07: Administración y diagnóstico

- Como operador, quiero identificar y regularizar sesiones anteriores y diagnosticar la base con ACM, para mantener la memoria sin abrir sesiones artificiales ni tocar SQLite directamente.
  - Trazabilidad: O-ACM-04 y O-ACM-05; personas operador y agente; FR-ACM-11 y FR-ACM-12.
  - Prioridad: alta, porque una base heredada debe poder ordenarse y verificarse con el propio producto.
  - Criterios: §10 FR-ACM-11 y FR-ACM-12.

## 10. Requisitos funcionales observables

### FR-ACM-01 — Identificación y aislamiento por proyecto

**Requisito:** cada proyecto dispone de una única base de memoria local, identificable y aislada; ninguna fila de un proyecto es visible desde la base de otro.

**Criterios de aceptación:**

- Dado un proyecto con memoria inicializada, cuando el agente ejecuta `acm start`, entonces la sesión se abre y la base tiene las cinco tablas de memoria.
- Dados dos proyectos A y B, cuando cada uno captura conocimiento, entonces cada base contiene solo sus filas y los valores `project_key` de `meta` difieren.
- Dado un anfitrión con la política por defecto, cuando se ejecuta `git check-ignore .agent-memory/`, entonces sale con código 0. Dado un anfitrión que decide versionar la memoria, cuando se versiona, entonces solo `memory.db` queda versionado y `*.db-wal`/`*.db-shm` siguen ignorados.

**Trazabilidad:** E-ACM-01, O-ACM-01; personas operador y agente; DESIGN §3 y D-ACM-01.

### FR-ACM-02 — Registro de sesiones

**Requisito:** cada agente registra una sesión antes de escribir conocimiento y la cierra al terminar, con estado y resumen consultables.

**Criterios de aceptación:**

- Dado una memoria inicializada, cuando un agente inicia trabajo, entonces existe una fila de sesión cuyo identificador es el nombre dado por `--session` o `OPENCODE_SESSION_ID` (patrón `[A-Za-z0-9._-]{1,128}`), con agente, objetivo, inicio y estado abierto. UUIDv7 identifica observaciones, preferencias, checkpoints e historial de certeza, no la sesión.
- Dado una sesión abierta, cuando se escribe una observación o un checkpoint, entonces la fila referencia esa sesión y la clave foránea lo exige.
- Dado una sesión terminada, cuando se cierra, entonces el estado pasa a cerrado con fin y resumen; una sesión posterior puede recuperarla.
- Dado una escritura de observación o checkpoint sin sesión registrada, cuando se intenta, entonces no se crea la fila huérfana y el error observable es `E_NOT_FOUND`, que pide abrir la sesión con `acm start` antes de repetir.

**Trazabilidad:** E-ACM-02, O-ACM-02; persona agente; DESIGN §4.3 y §8.1, D-ACM-06 y D-ACM-12.

### FR-ACM-03 — Observaciones y descubrimientos

**Requisito:** ACM registra conocimiento consolidado y reutilizable (descubrimientos, patrones, correcciones, arquitectura y aprendizajes) con título, cuerpo, grado de certeza y procedencia; no registra conversaciones completas.

**Criterios de aceptación:**

- Dado un hallazgo no trivial, cuando se consolida, entonces existe una fila con tipo, título, cuerpo, certeza y procedencia, y no se almacena la conversación que lo produjo.
- Dado un término distintivo del hallazgo, cuando se busca con `recall` y un límite acotado, entonces la fila aparece en la primera página.
- Dado el mismo hallazgo capturado dos veces, cuando se intenta la segunda captura, entonces no se crea una segunda fila y se aplica FR-ACM-08.

**Trazabilidad:** E-ACM-03, O-ACM-03; personas agente y PO; DESIGN §4.4 y §8.2, D-ACM-05, D-ACM-06 y D-ACM-07.

### FR-ACM-04 — Decisiones y justificaciones

**Requisito:** toda decisión se registra con su justificación y, cuando sustituye a otra, conserva la anterior y la cadena de sustitución; solo una decisión está activa por tema.

**Criterios de aceptación:**

- Dado una decisión activa sobre un tema, cuando se registra una nueva decisión que la sustituye, entonces la anterior queda sustituida con referencia a la nueva y la nueva queda activa en una sola transacción.
- Dado una decisión activa sobre un tema tras una consolidación verificada, cuando se consulta por tema y estado activo, entonces devuelve exactamente una fila.
- Dado un tema con una decisión activa, cuando se crea otra decisión del mismo tema sin sustituir la anterior, entonces el almacén rechaza la segunda activa con `E_CONSTRAINT`; la garantía es del índice `ux_observations_active_decision`, también en la primera captura concurrente.
- Dada una base sin el índice y con dos decisiones activas del mismo tema, cuando se ejecuta `init.sh --migrate`, entonces rechaza la base en vez de crear el índice.
- Dado una decisión sin justificación, cuando se intenta insertar, entonces devuelve error de restricción y no se crea.
- Dado una decisión sustituida, cuando se inspecciona, entonces su justificación y su referencia de sustitución siguen siendo recuperables.

**Trazabilidad:** E-ACM-03, O-ACM-03; personas agente y PO; DESIGN §4.4 y §8.3, D-ACM-05, D-ACM-08 y D-ACM-10.

### FR-ACM-05 — Checkpoints de reanudación

**Requisito:** cada sesión puede dejar un checkpoint con objetivo, estado alcanzado, próximos pasos, ficheros relevantes y preguntas abiertas; solo un checkpoint está activo por sesión.

**Criterios de aceptación:**

- Dado una sesión interrumpida con checkpoint, cuando otra sesión reanuda, entonces recupera objetivo, estado, próximos pasos y ficheros sin leer la conversación.
- Dado un nuevo checkpoint en la misma sesión, cuando se consolida, entonces el anterior queda sustituido y solo uno queda activo.
- Dado un checkpoint sin próximos pasos, cuando se intenta insertar, entonces la petición se rechaza sin escribir nada: el campo `next_steps` es obligatorio en el formulario; en el cierre, su omisión toma el valor por defecto «ninguno», y la fila nunca guarda una cadena vacía.

**Trazabilidad:** E-ACM-02, O-ACM-02; persona agente; DESIGN §4.5 y §8.4, D-ACM-06 y D-ACM-10.

### FR-ACM-06 — Preferencias operativas

**Requisito:** ACM conserva preferencias operativas del proyecto por clave, con valor, motivo y procedencia; solo una preferencia está activa por clave.

**Criterios de aceptación:**

- Dado una preferencia activa sobre aprobación de commits, cuando el agente planea un commit, entonces la recupera por clave antes de actuar y la aplica o declara el conflicto.
- Dado una preferencia sustituida tras una consolidación verificada, cuando se consulta por clave y estado activo, entonces no aparece.
- Dado una preferencia creada por una persona sin sesión, cuando se inserta, entonces se admite con procedencia humana y sesión nula.

**Trazabilidad:** E-ACM-06, O-ACM-05; personas PO y agente; DESIGN §4.6 y §8.5, D-ACM-06 y D-ACM-08.

### FR-ACM-07 — Recuperación selectiva

**Requisito:** la recuperación usa identidad, filtros y búsqueda literal con límites y divulgación progresiva; no vuelca la tabla completa ni consume contexto no acotado.

**Criterios de aceptación:**

- Dado una pregunta respondible por memoria, cuando se recupera, entonces se respetan los objetivos de invocaciones y bytes de M-ACM-01 y M-ACM-03.
- Dado una tabla grande, cuando se busca, entonces se usan límites y, en los listados, cursores; no se exporta la tabla completa.
- Dado más de 1000 observaciones activas, cuando se ejecuta `recall`, entonces la respuesta incluye `"truncated":true` y el mensaje «hay más de 1000 observaciones activas; el resultado puede estar incompleto, afina la consulta», sin cursor ni paginación.
- Dado un resultado de búsqueda, cuando se necesita detalle, entonces se lee la fila o el campo concreto después de localizarla.

**Trazabilidad:** E-ACM-04, O-ACM-02; persona agente; DESIGN §10 y D-ACM-15.

### FR-ACM-08 — Consolidación, deduplicación y obsolescencia

**Requisito:** ACM impide duplicados exactos de forma determinista, distingue conocimiento vigente, sustituido, obsoleto y pendiente de revisión, y no borra conocimiento en silencio.

**Criterios de aceptación:**

- Dado dos capturas idénticas de una observación, cuando se intenta la segunda, entonces devuelve error de restricción y la memoria conserva una sola fila, actualizando los metadatos de repetición.
- Dado dos capturas idénticas de un checkpoint o de una preferencia, cuando se intenta la segunda, entonces no se crea una segunda fila y la repetición es un no-op.
- Dado conocimiento invalidado sin reemplazo, cuando se marca obsoleto, entonces no se devuelve como activo.
- Dado conocimiento reemplazado, cuando se marca sustituido, entonces la referencia de sustitución es obligatoria.
- Dado conocimiento cuya revisión está vencida, cuando se recupera, entonces se informa su estado de revisión y no se borra.

**Trazabilidad:** E-ACM-05, O-ACM-04; personas agente y PO; DESIGN §5 y §9, D-ACM-07, D-ACM-08 y D-ACM-10.

### FR-ACM-09 — Concurrencia entre agentes

**Requisito:** varios agentes pueden leer a la vez; las escrituras usan precondiciones, los cambios multi-fila son transaccionales y un resultado incierto se reconcilia leyendo antes de reintentar.

**Criterios de aceptación:**

- Dados dos agentes con el mismo ETag de una fila, cuando ambos escriben, entonces uno tiene éxito y el otro recibe conflicto; no hay actualización perdida.
- Dado un resultado de commit incierto, cuando ocurre, entonces el agente lee la fila antes de decidir si reintenta.
- Dado un lote con una operación que falla, cuando termina, entonces se revierte todo el lote.
- Dado un lote que intenta operar sobre una fila creada en el mismo lote, cuando se ejecuta, entonces devuelve conflicto y revierte; el trabajo se divide en dos invocaciones.

**Trazabilidad:** E-ACM-06, O-ACM-05; persona agente; DESIGN §11, D-ACM-09 y D-ACM-10.

### FR-ACM-10 — Procedencia y trazabilidad

**Requisito:** toda fila declara agente, sesión cuando aplica, fuente y marcas temporales; las referencias entre filas permiten reconstruir la sustitución y el origen.

**Criterios de aceptación:**

- Dado una fila activa, cuando se inspecciona, entonces contiene agente, fuente, creación y actualización; en observaciones y checkpoints la sesión existe y la clave foránea lo exige.
- Dado una decisión sustituida, cuando se inspecciona, entonces la referencia de sustitución apunta a la fila vigente.
- Dado una observación con sesión inexistente, cuando se intenta insertar, entonces la inserción se rechaza con `E_NOT_FOUND` sin crear la fila huérfana.
- Dado una preferencia humana sin sesión, cuando se inserta, entonces la procedencia humana y la sesión nula son explícitas.

**Trazabilidad:** E-ACM-06, O-ACM-03 y O-ACM-05; personas agente y PO; DESIGN §4.1 y §5, D-ACM-06 y D-ACM-12.

### FR-ACM-11 — Administración e identificación de sesiones

**Requisito:** ACM permite identificar y regularizar sesiones anteriores, consultar conocimiento y corregir o retirar filas usando exclusivamente su propia interfaz, sin abrir sesiones artificiales ni acceder directamente a SQLite.

**Criterios de aceptación:**

- Dada una base con sesiones abiertas y sin `OPENCODE_SESSION_ID`, cuando se ejecuta `inspect` con `resource=sessions` y `status=open`, entonces devuelve esas sesiones y no crea ninguna sesión nueva.
- Dado el identificador de una sesión anterior, cuando se ejecuta `close` con su `session` explícita, entonces la sesión pasa a cerrada con su resumen y el número total de sesiones no cambia.
- Dado un recuerdo o una decisión activos, cuando `correct` cambia el contenido, entonces la copia conserva sesión, agente y fuente, y la anterior queda `superseded` con su enlace en la misma transacción.
- Dado un cambio solo de certeza, `correct` actualiza la certeza y conserva el valor anterior y la procedencia en el historial dentro de la misma transacción. `inspect` permite consultar ese historial.
- Dada una base v1 anterior sin historial de certeza, las operaciones anteriores siguen disponibles; para habilitar esa corrección, el operador ejecuta explícitamente `init.sh --migrate`.
- Dado un recuerdo, una preferencia o una decisión, cuando se retira con `deactivate`, entonces queda `obsolete` y la fila no se borra.
- Dados listados con más filas que el límite, cuando se recorren con `limit`, `after` y `next`, entonces no se repiten ni se omiten filas y se respeta el máximo de 200.
- Dado un contenido exacto ya retirado, cuando se intenta registrar de nuevo, entonces se rechaza en vez de simular una consolidación sin fila activa.

**Trazabilidad:** E-ACM-07, O-ACM-04 y O-ACM-05; personas operador y agente; DESIGN §17.2 y §17.3.

### FR-ACM-12 — Diagnóstico de la base

**Requisito:** ACM diagnostica su base sin modificarla, informando accesibilidad, integridad, compatibilidad de esquema, integridad referencial, recuentos y sesiones abiertas; una sesión abierta es estado útil, no una anomalía.

**Criterios de aceptación:**

- Dada una base sana, cuando se ejecuta `acm doctor`, entonces sale con `0` e informa `quick_check` correcto, esquema compatible y ninguna incidencia.
- Dada una base ausente, cuando se ejecuta `acm doctor`, entonces informa `database_missing`, sale con `4` y no crea el fichero.
- Dada una base corrupta o con el esquema incompleto, cuando se ejecuta `acm doctor`, entonces lo declara como incidencia, sale con `4` y no modifica el fichero.
- Dada una base sin claves foráneas esenciales o sin unicidad del hash de contenido, `doctor` declara el esquema incompatible.
- Dada una sesión abierta, cuando se ejecuta `acm doctor`, entonces aparece enumerada y el informe sigue siendo sano.
- Dado `--json`, cuando se ejecuta `acm doctor --json`, entonces responde un sobre `{"ok":true,"command":"doctor","data":…}` con las incidencias como datos.
- Dado un uso incorrecto, cuando se ejecuta `acm doctor` con argumentos no admitidos, entonces sale con `2`.

**Trazabilidad:** E-ACM-07, O-ACM-05; personas operador y agente; DESIGN §17.2, §17.3 y §17.4.

## 11. Requisitos no funcionales

| ID | Requisito | Motivo | Verificación |
|---|---|---|---|
| NFR-ACM-01 | Composición y minimalismo: sin motor de memoria, daemon, MCP, embeddings ni dependencia de proveedor LLM; SQLite y CLI Go con AIF | demuestra la composición y evita deuda | revisión de dependencias y del diff |
| NFR-ACM-02 | Determinismo: orden y campos estables, identificadores UUIDv7 en las filas de conocimiento y el nombre dado en la sesión, ETag y JSON versionado | un agente necesita resultados reproducibles y precondiciones fiables | repetición de consultas sobre fixture; pruebas de conflicto de ETag |
| NFR-ACM-03 | Privacidad y minimización: sin conversaciones, prompts, salidas de herramientas ni secretos; directorio de memoria fuera de Git por defecto, con opción del anfitrión de versionar solo la base | la memoria no debe convertirse en un registro bruto | inspección de fixture; `git check-ignore`; revisión de campos |
| NFR-ACM-04 | Rendimiento y contexto: se respetan M-ACM-01 a M-ACM-04; límites acotados y cuerpos de texto contenidos | el contexto del agente es escaso y la búsqueda es lineal | arnés de ACM-05 con 10 000 filas; p95 y bytes observados |
| NFR-ACM-05 | Persistencia directa: SQLite con `modernc.org/sqlite`, sin DDL en ejecución ni triggers, PK textual no nula y transacciones inmediatas | el contrato no depende de un servicio externo | pruebas de esquema, concurrencia y lote; suite en verde |
| NFR-ACM-06 | Local-first: sin red; la base vive en el proyecto y funciona sin conexión | privacidad y portabilidad | ejecución con red deshabilitada; revisión de dependencias |
| NFR-ACM-07 | Mantenibilidad: `schema_version`, migraciones aditivas y separación entre garantías del motor y convenciones del proyecto | la memoria sobrevive a las sesiones y debe evolucionar | comprobación de versión de esquema; runbook de migración; revisión |

## 12. Supuestos, restricciones y dependencias

| Elemento | Tipo | Enunciado | Grado | Impacto si es falso | Validación o mitigación |
|---|---|---|---|---|---|
| `modernc.org/sqlite` | dependencia | el controlador SQLite en Go puro abre el fichero, aplica `BEGIN IMMEDIATE` y respeta `busy_timeout` | hecho / decisión aprobada | ACM no puede operar | versión fijada en `go.mod`; suite de pruebas |
| PK textual no nula | supuesto | una PK `TEXT NOT NULL` es única y no admite NULL | hecho observado | claves ambiguas o nulas | el esquema usa `TEXT NOT NULL PRIMARY KEY`; la suite lo comprueba |
| Bootstrap del esquema | dependencia | el operador ejecuta `init.sh`, que aplica el DDL una vez con `sqlite3` | dependencia | no hay base utilizable | runbook y `schema_version`; `init.sh` idempotente |
| `.agent-memory/` fuera de Git por defecto | política del anfitrión | excluido por defecto, o solo la base versionada, según decida el anfitrión | decisión | los marcadores de formularios o los estados SQLite pasan al repositorio | reglas finas en `.gitignore`; `git check-ignore` |
| Convenciones del proyecto | hipótesis | los agentes consolidan, sustituyen y revisan según las convenciones de `AGENTS.md` | hipótesis | la memoria se degrada aunque el esquema sea válido | validación ACM-05; revisión de las convenciones |
| Comando de versión | hecho observado | `acm --version` responde con la versión del módulo y el commit de compilación | hecho | no se puede confirmar la versión desplegada | `-ldflags` en la compilación; release sujeta a autorización del PO |
| Engram como inspiración | decisión | Engram aporta vocabulario conceptual, no código que clonar | decisión | se desviaría el alcance hacia MCP o nube | revisión de fuentes; ACM no implementa MCP |
| Memoria por proyecto | restricción aprobada | una base por proyecto, sin memoria global | decisión aprobada | se rompe el aislamiento | ruta `.agent-memory/memory.db`; `project_key` en `meta` |
| UUIDv7 | restricción aprobada | cada fila de conocimiento usa UUIDv7 textual como PK; la sesión usa el nombre dado por `--session`/`OPENCODE_SESSION_ID` (decidido por el PO, 2026-11-28) | decisión aprobada | se pierde orden temporal y estabilidad de rutas | validación de esquema y generación por el productor |
| Esquema v1 como contrato | restricción aprobada | ACM se apoya en el DDL de `schema.sql` | decisión aprobada | cambios incompatibles bloquean ACM | `schema_version` y migraciones manuales revisadas |

## 13. Riesgos y mitigaciones

| Riesgo | Efecto sobre el resultado | Probabilidad o impacto | Mitigación | Responsable |
|---|---|---|---|---|
| Búsqueda lineal sin FTS ni ranking | recuperación lenta y recall dependiente de términos exactos | impacto medio-alto al crecer | límites, filtros por columnas, cuerpos acotados | ingeniería |
| Duplicados semánticos no detectados por hash | memoria redundante y decisiones confusas | impacto medio | `topic_key`, estado `needs_review`, revisión humana | adaptador |
| Convenciones ignoradas por el agente | captura ruidosa, supersesión incompleta, preferencias no consultadas | impacto alto | checklist de las convenciones, verificación posterior, validación ACM-05 | adaptador y QA |
| El fichero no es frontera de seguridad | un proceso con acceso al fichero puede saltarse el CLI | impacto de seguridad | permisos de sistema operativo; limitación declarada | operador |
| Evolución del esquema | filas incompatibles o consultas rotas | impacto alto | `schema_version`, migraciones aditivas, copia previa | ingeniería |
| Supersesión mal ejecutada | dos decisiones activas o pérdida de la anterior | impacto medio | índice único parcial por `topic_key` en decisiones, la anterior a `superseded` antes de insertar, verificación posterior en checkpoints y preferencias | adaptador |
| Contexto inflado por filas completas | reanudación cara en tokens | impacto medio-alto | límites, divulgación progresiva, tope de cuerpo; propuesta C-ACM-03 | adaptador |
| Commit incierto reconciliado mal | duplicado o pérdida de escritura | impacto alto | leer por identificador antes de reintentar; nunca reintentar a ciegas | adaptador |
| Reloj y orden UUIDv7 | recencia incorrecta por desfase | impacto bajo-medio | UTC, UUIDv7 monótono, ventanas acotadas; no depender solo del identificador | ingeniería |
| Base copiada entre proyectos | contaminación de memoria | impacto alto | `project_key` en `meta` identifica la base; no hay comparación automática y una base copiada no se detecta (limitación conocida, 2026-11-28) | operador |

## 14. Preguntas abiertas y decisiones pendientes

| Pregunta o decisión | Por qué importa | Responsable | Condición de respuesta |
|---|---|---|---|
| ¿Qué objetivos exactos se fijan para M-ACM-01 a M-ACM-05? | sin objetivos acordados, la validación no es vinculante | PO | **Decidido (PO, 2026-11-19): se mantiene el objetivo de M-ACM-03 (2 000 tokens)** y se ajusta la convención de recuperación al conjunto mínimo medido y a la interfaz AIF; los objetivos de M-ACM-02 y M-ACM-05 quedan como están en §7 |
| ¿Quién revisa la cola `needs_review` y con qué cadencia? | la memoria se degrada si nadie revisa | PO y adaptador | **Decidido (PO, 2026-11-20): el agente de trabajo propone la revisión y el PO la ratifica**, con cadencia al inicio de cada sesión que toque la memoria del proyecto; el convenio ACM-04 (informar y proponer, nunca escribir durante la lectura) queda intacto |
| ¿Qué tope de cuerpo y qué retención se aplican a filas obsoletas? | afecta contexto y crecimiento | ingeniería y PO | **Decidido (PO, 2026-11-19): sin purga automática.** Las filas obsoletas permanecen con su `status`; la purga física es mantenimiento manual autorizado. Los topes de cuerpo son convención del proyecto |
| ¿Las preferencias son solo del proyecto o también por agente? | cambia el modelo de datos y la recuperación | PO | **Decidido (PO, 2026-11-19): solo por proyecto.** La identidad del agente queda como procedencia, no como clave de recuperación |
| ¿El flujo de revisión marca `needs_review` al vencer `review_after` o solo lo informa? | evita escrituras durante la lectura, pero puede dejar memoria vieja activa | adaptador y PO | **Decidido (PO, 2026-11-20): solo informa.** La lectura nunca escribe (ACM-04); el vencimiento se detecta en el flujo de revisión (§8.7 del DESIGN), que es quien marca `needs_review` y decide el estado |
| ¿Se necesita copia de seguridad o restauración en el alcance? | el directorio no está en Git | PO | **Decidido (PO, 2026-11-19): fuera de alcance.** Un `cp` del `.sqlite` es suficiente; no se añade nada al MVP |
| ¿El bootstrap es un `schema.sql` con runbook o un paso del ejemplo ACM-03? | afecta reproducibilidad e instalación | PO | **Decidido (PO, 2026-11-19, revisa la decisión previa):** `init.sh` crea memoria limpia por defecto (esquema y metadatos del proyecto) y `--demo` añade el fixture de `seed.sql`; sobre una base existente no re-aplica el DDL ni toca los recuerdos |
| ¿Qué guion de recuperación se mide para M-ACM-03? | determina el contexto de reanudación y la comparabilidad de la métrica | PO | **Decidido (PO, 2026-11-19): guion acotado** por `topic_key` de la tarea y `pref_key` aplicable (protocolos.md §1.4 y §3.6). Resultado: con `session_id` conocido, 1 444 tokens y SUPERADO; en frío, 9 058 tokens y FALLIDO por C-ACM-03; el objetivo de 2 000 tokens queda intacto |
| ¿El `id` de sesión es UUIDv7 (FR-ACM-02) o el nombre dado? | el requisito exigía UUIDv7 y el binario usa el nombre de `--session`/`OPENCODE_SESSION_ID`; requisito y código deben coincidir | PO e ingeniería | **Decidido (PO, 2026-11-28): el `id` de sesión es el nombre dado** por `--session` o `OPENCODE_SESSION_ID`, con el patrón `[A-Za-z0-9._-]{1,128}`; UUIDv7 identifica observaciones, preferencias, checkpoints e historial de certeza. Se ajusta FR-ACM-02, no el código |
| ¿«Una decisión activa por tema» (FR-ACM-04) es una restricción del almacén o una convención? | la convención no garantizaba lo que el requisito promete | PO e ingeniería | **Decidido (PO, 2026-11-28): garantía del almacén** con el índice único parcial `ux_observations_active_decision` sobre `observations(topic_key)` donde `kind='decision'` y `status='active'`. La sustitución escribe la anterior como `superseded` antes de insertar; una decisión sobre un tema ocupado devuelve `E_CONSTRAINT`; `init.sh --migrate` crea el índice y rechaza una base con temas duplicados. Checkpoints y preferencias conservan el protocolo insert-first y su verificación posterior |
| ¿Cómo se informa del corte de `recall` en 1000 resultados (FR-ACM-03 y FR-ACM-07)? | el corte era silencioso y sin cursor: una página podía ocultar resultados sin señalarlo | PO e ingeniería | **Decidido (PO, 2026-11-28): se mantiene el tope de 1000 sin cursor y la respuesta declara el corte** con `"truncated":true` y `"message":"hay más de 1000 observaciones activas; el resultado puede estar incompleto, afina la consulta"` |

## 15. Plan de validación y revisión

| Área | Qué debe validar | Evidencia o acción | Responsable |
|---|---|---|---|
| Producto | problema, personas, alcance y exclusiones | revisión del PRD y decisión del PO | PO |
| Diseño | esquema, índices, garantías y trazabilidad | revisión del DESIGN contra el código y la suite | ingeniería |
| Ingeniería | viabilidad de SQLite directo, bootstrap y límites | ACM-03 con esquema aplicado y operaciones reales | ingeniería |
| QA | criterios de aceptación y métricas | ACM-05 con fixtures, dos proyectos y dos agentes | QA |
| Usuarios | valor de la reanudación | prueba de reanudación con un agente real y revisión humana | PO y agente |

## 16. Registro de decisiones y changelog

| Fecha | Versión | Decisión o cambio | Estado | Responsable | Motivo |
|---|---|---|---|---|---|
| 2026-11-19 | 0.1.0 | Base sobre db-ai v0.2.0 | histórica | PO | primera release acordada; sustituida el 2026-11-27 |
| 2026-11-19 | 0.1.0 | Una base SQLite por proyecto en `.agent-memory/` | aprobada | PO | aislamiento y permisos |
| 2026-11-19 | 0.1.0 | UUIDv7 como PK de cada fila | aprobada | PO | orden temporal y rutas estables |
| 2026-11-19 | 0.1.0 | El adaptador se compone sobre db-ai | histórica | PO | evitar un motor nuevo; sustituida el 2026-11-27 |
| 2026-11-19 | 0.1.0 | No almacenar conversaciones completas por defecto | aprobada | PO | privacidad y contexto |
| 2026-11-19 | 0.1.0 | Sin embeddings, MCP, CLI nueva ni dependencia LLM | aprobada | PO | KISS, YAGNI y composición |
| 2026-11-19 | 0.1.0 | Las decisiones se modelan como observaciones con tipo decisión | propuesta | agente | una sola superficie de búsqueda y un solo ciclo de vida |
| 2026-11-19 | 0.1.0 | Tablas `meta`, `sessions`, `observations`, `checkpoints`, `preferences` | propuesta | agente | modelo pequeño y consultable |
| 2026-11-19 | 0.1.0 | Deduplicación exacta con `content_hash` y restricción única | propuesta | agente | determinismo sin triggers |
| 2026-11-19 | 0.1.0 | Estados `active`, `superseded`, `obsolete`, `needs_review` y `review_after` | propuesta | agente | ciclo de vida explícito |
| 2026-11-19 | 0.1.0 | Escritura solo por las operaciones de memoria; sin `rm`, `mv` ni `cp` | propuesta | agente | evitar borrado y renombrado accidentales |
| 2026-11-19 | 0.1.0 | Supersesión atómica en un lote, sin índices únicos parciales | propuesta | agente | el lote no encadena filas creadas en el mismo lote |
| 2026-11-19 | 0.1.0 | Recuperación acotada con UUIDv7, filtros y divulgación progresiva | propuesta | agente | el contexto del agente es escaso |
| 2026-11-19 | 0.1.0 | `init.sh` crea memoria limpia por defecto; `--demo` añade el fixture (revisa la decisión previa) | aprobada | PO | un proyecto nuevo no debe contener datos ficticios (tk-34) |
| 2026-11-19 | 0.1.0 | Guion de reanudación acotado por `topic_key` y `pref_key`; objetivo de M-ACM-03 intacto | aprobada | PO | el guion completo no cabe en 2 000 tokens (tk-23) |
| 2026-11-27 | 0.1.0 | Persistencia SQLite directa sin DB-AI (ADR-001) | aprobada | PO | emancipación del producto; procedencia tk-86 |
| 2026-11-28 | 0.2.0 | El `id` de sesión es el nombre dado por `--session`/`OPENCODE_SESSION_ID` | aprobada | PO | requisito y código coinciden; UUIDv7 queda para observaciones, preferencias, checkpoints e historial de certeza |
| 2026-11-28 | 0.2.0 | Índice único parcial `ux_observations_active_decision`; la decisión anterior pasa a `superseded` antes de insertar | aprobada | PO | una sola decisión activa por tema como garantía del almacén |
| 2026-11-28 | 0.2.0 | `recall` declara el corte de 1000 con `truncated` y mensaje, sin cursor | aprobada | PO | el corte deja de ser silencioso |

Condiciones que obligan a revisar este PRD: cambio del esquema o de las garantías de almacén, validación de métricas, decisión sobre las preguntas de §14, o cambio del alcance del CLI.

## 17. Mapa de evidencia y límites

| Afirmación crítica | Grado | Fuente | Localización | Límite |
|---|---|---|---|---|
| El módulo Go expone `find`, `touch`, `write` y `batch`, con ETag de contenido y transacción inmediata | hecho | código y suite | `go/internal/memory/sqlite.go`; DESIGN §6 y §11 | la primera captura concurrente de un tema la cierra el índice único parcial; la de checkpoints y preferencias no se provocó; §5.4 |
| `acm --version` informa versión y commit | hecho | código y ejecución observada | `go/cmd/acm/main.go`; README | sin `ldflags`, `commit` es `dev` |
| `recall` busca por términos con casefold, sin FTS ni ranking | hecho | código y tests | `go/internal/memory/recall.go`; DESIGN §10 | no se mide recall semántico |
| `find` soporta filtros, orden y límite; no hay proyección de columnas | hecho | código | `go/internal/memory/sqlite.go`; DESIGN §7 y §10 | el control de contexto depende del límite y del tamaño del texto |
| Una PK textual sin `NOT NULL` admite claves nulas | hecho | SQLite observado sobre base temporal | DESIGN §4.1 y §15 | observado en el entorno de trabajo |
| Engram usa sesiones, observaciones, `topic_key`, revisión y conflictos | hecho | documentación de Engram | GitHub `docs/ARCHITECTURE.md` | inspiración conceptual; no se clona ni se atribuye la misma implementación |
| El problema de continuidad existe para agentes en este repositorio | inferencia | `AGENTS.md`, tablero y modelo de trabajo | §4 | sin entrevistas ni analítica; no se mide su magnitud |
| La memoria acotada reduce el contexto de reanudación | hecho medido (binario Go; DB-AI como historia) | benchmark con 10 240 observaciones y prueba con dos agentes | [evidence-benchmark-binary.md](../scenarios/evidence/evidence-benchmark-binary.md); [evidence-benchmark.md](../scenarios/evidence/evidence-benchmark.md) §8; [evidence-agents.md](../scenarios/evidence/evidence-agents.md) | con `session_id` conocido cumple en una invocación y 973 tokens sobre el binario Go; en frío el guion histórico falla por falta de sesión; M-ACM-05 puntuada 5/5 por un evaluador delegado y ratificada por el PO el 2026-11-28 |
| El CLI `acm` y el bootstrap existen y se ejecutaron | hecho | repositorio | `init.sh`, `go/` y `scenarios/evidence/` | la implementación Python existió y se retiró el 2026-11-27; el binario Go es la única implementación |
| Una base por proyecto y UUIDv7 | decisión aprobada | PO, encargo tk-18 | §16 | el registro canónico está en el tablero |
| SQLite directo es la persistencia vigente | decisión aprobada | PO, 2026-11-27 (ADR-001) | §16 | procedencia: decisión tk-86 del tablero de db-ai |
| La administración identifica y regulariza sesiones previas sin sesión artificial ni SQLite | hecho | código y pruebas | `go/internal/aifops/admin.go`, `go/internal/memory/admin.go`; DESIGN §17 | ejemplos sobre bases de prueba; no se probó sobre una base de producción |
| `acm doctor` diagnostica sin escribir | hecho | código, pruebas y ejecución observada sobre una base de prueba | `go/internal/memory/doctor.go`, `go/cmd/acm/main.go`; DESIGN §17 | no se probó la reparación porque no existe |
| No se guardan conversaciones completas por defecto | decisión aprobada | PO, encargo tk-18 | §8.2 y §16 | el CLI debe demostrar que cumple |

### Límites de la verificación

- ACM está implementado en el árbol: `init.sh` y el esquema existen y se ejecutaron, y el binario Go es la única implementación desde el 2026-11-27 (la implementación Python existió, se ejecutó y se retiró). Lo verificado es la convención y el flujo guiado, no el cumplimiento espontáneo de un agente sin el adaptador.
- M-ACM-01 a M-ACM-04 se midieron con DB-AI sobre un fixture determinista de 10 240 observaciones y se re-midieron sobre el binario Go el 2026-11-28: M-ACM-01 1 invocación, M-ACM-02 p95 29,86 ms, M-ACM-03 973 tokens y M-ACM-04 2 invocaciones por captura con verificación 10/10; los cuatro objetivos se superan ([evidence-benchmark-binary.md](../scenarios/evidence/evidence-benchmark-binary.md)). M-ACM-05 se midió con dos agentes reales: el 5/5 lo puntuó un evaluador delegado y el PO lo ratificó el 2026-11-28. Veredictos en §7 y §17.
- No se hicieron entrevistas ni observación de usuarios; las personas se sostienen en artefactos del repositorio.
- `acm --version` informa la versión del módulo y el commit de compilación; sin `ldflags`, `commit` es `dev`.
- El rendimiento y el consumo de contexto se midieron con 10 000 observaciones y hardware declarado; no son una prueba de producción ni de otros volúmenes, y el conteo de tokens usa la aproximación declarada bytes/4.
- La documentación de Engram se consultó como inspiración; no se verificó su implementación interna ni se copió código.

## 18. Estado de preparación y puerta de calidad

```text
Estado de preparación: VIGENTE sin brechas abiertas entre requisito y código
Documento entregado: PRD completo; líneas base históricas y veredictos de M-ACM-01 a M-ACM-05 en §7 y §17; administración y diagnóstico en FR-ACM-11 y FR-ACM-12
Versión preparada: 0.2.0 con administración AIF y `acm doctor`; la publicación e instalación requieren autorización del PO
Fuentes inventariadas: §1.1
Afirmaciones críticas y trazabilidad: §17
Contradicciones y UNKNOWN: sin UNKNOWN vivos en las métricas ni brechas abiertas entre requisito y código; la magnitud del problema de continuidad no se midió con entrevistas
Decisiones pendientes: ninguna de las tres brechas antes abiertas en §14 queda pendiente; el identificador de sesión, la decisión activa por tema y el corte de `recall` se decidieron el 2026-11-28. Resueltas: ratificación de M-ACM-05 por el PO (2026-11-28), persistencia SQLite directa sin DB-AI (2026-11-27, ADR-001) y re-medición de M-ACM-01 a M-ACM-04 sobre el binario Go (2026-11-28)
Validaciones necesarias: producto, diseño, ingeniería, QA y usuarios (§15); M-ACM-05 ratificada por el PO el 2026-11-28
Veredicto de la puerta de calidad: VIGENTE sin brechas abiertas entre requisito y código; el 5/5 de M-ACM-05 lo puntuó un evaluador delegado y el PO lo ratificó el 2026-11-28; la emancipación se aprobó el 2026-11-27 (PO)
```
