# Agent Continuity Memory (ACM) — Technical Design

**Versión:** 0.2.0 · **Estado:** vigente · **Fecha:** 2026-11-19 · **Última revisión:** 2026-11-27 · **Requisitos:** [PRD.md](PRD.md) v0.2.0
**Persistencia:** SQLite directo desde Go (`modernc.org/sqlite`), sin servicio externo.
**Histórico:** hasta el 2026-11-27 ACM se componía sobre la CLI DB-AI v0.2.0; esa capa se retiró y las garantías que aportaba están reimplementadas en `go/internal/memory` (ADR-001).

## 1. Principios y composición

ACM no añade un motor de memoria, un servidor MCP ni una dependencia de proveedor
LLM. Compone tres piezas que ya existen:

1. SQLite como almacén local, con un esquema propio del proyecto.
2. Un binario Go que accede al fichero directamente con `modernc.org/sqlite` y
   aplica las garantías del contrato: transacciones `BEGIN IMMEDIATE`, ETag de
   contenido, lote atómico y errores clasificados.
3. Una skill de comportamiento que decide qué capturar, cómo consolidar y cómo
   recuperar.

```text
Agente IA
   |
   |  start, aif (AIF 0.2)
   v
CLI Go acm (go/cmd/acm)
   |
   |  operations AIF -> memoria -> almacén (find, touch, write, batch)
   v
SQLite .agent-memory/memory.db  (una base por proyecto)
```

La separación entre garantías y convenciones es explícita:

| Capa | Aporta | No aporta |
|---|---|---|
| SQLite (esquema de ACM) | PK única, FK, `CHECK`, `UNIQUE`, orden de clave | semántica de consolidación |
| módulo Go `go/internal/memory` | acceso directo, `BEGIN IMMEDIATE`, `busy_timeout` de 5 s, claves foráneas, ETag de contenido, lote transaccional, errores `E_*` | DDL, triggers, búsqueda semántica, migraciones automáticas |
| skill agent-continuity | cuándo capturar, elección de tipo y certeza, canonicalización del hash, `topic_key`, revisión, presupuesto de contexto | garantías del motor; no puede impedir que un proceso externo escriba el fichero |

**Regla de composición:** el binario no modifica el esquema en ejecución ni crea
tablas: el DDL lo aplica `init.sh` una sola vez. Cualquier capacidad nueva del
almacén se documenta como decisión de diseño (§13) y se prueba, nunca como un
cambio silencioso del contrato.

Estos dos documentos viven en `docs/`; el módulo Go, en `go/`. Este DESIGN fija
el contrato de la memoria y no replica la estructura interna de la skill.

## 2. Arquitectura de composición

| Componente | Responsabilidad | Fuera de alcance |
|---|---|---|
| Base SQLite del proyecto | persistencia local y aislada | sincronización remota, servidor |
| módulo Go `go/internal/memory` | acceso por tabla, precondiciones, transacciones, errores de datos | DDL, migraciones, triggers, búsqueda semántica |
| CLI `go/cmd/acm` | `start`, `aif`, `--version`; validación AIF y códigos de salida | reglas de dominio duplicadas |
| skill agent-continuity | protocolo de captura, consolidación y recuperación | motor de ejecución o daemon |
| operador | inicializa el esquema y decide el versionado de `.agent-memory/` | identidad autenticada |
| repositorio anfitrión | decide el versionado de `.agent-memory/`; por defecto la excluye de Git | copia de seguridad automática |

No hay proceso en segundo plano, hook de sesión ni planificador. La captura
ocurre cuando el agente invoca el CLI y decide consolidar. No hay log de
auditoría separado: la trazabilidad de conocimiento vive en las columnas de
procedencia de cada fila.

## 3. Aislamiento, ruta y bootstrap

### 3.1 Ruta y aislamiento

- Una base por proyecto: `.agent-memory/memory.db`, relativa a la raíz del proyecto que usa la memoria.
- Por defecto, el directorio `.agent-memory/` queda excluido por `.gitignore` del proyecto anfitrión. El anfitrión puede decidir versionar la memoria: solo la base `memory.db`, con los estados `*.db-wal`/`*.db-shm` excluidos.
- El binario abre el fichero en modo `rw`: si no existe, falla con `E_NOT_FOUND` y remite a `init.sh`; no crea una base vacía por accidente. Los observadores que necesiten solo lectura pueden abrir una copia del fichero.
- No hay montaje ni alias: el aislamiento efectivo es el directorio del proyecto y los permisos del sistema operativo.

### 3.2 Identidad del proyecto

`meta` es una tabla clave/valor con PK UUIDv7. Cada fila tiene un `id` UUIDv7 y un `name` único; el valor se consulta con `find` por `name` o por `id`. Las filas iniciales son:

| `name` | `value` | Uso |
|---|---|---|
| `schema_version` | `1` | versión del esquema para migraciones |
| `project_key` | UUIDv7 generado al inicializar | identidad estable del proyecto |
| `project_name` | etiqueta legible del proyecto | identificación humana; sin comprobación automática |
| `created_at` | marca temporal de inicialización | procedencia de la base |

`project_key` identifica la base y sobrevive a un cambio de nombre del directorio o del repositorio; no existe comparación automática contra un valor esperado, así que el binario no detecta una base copiada de otro proyecto (limitación conocida, 2026-11-28). `project_name` es la etiqueta humana.

`meta` no tiene operación de escritura en el CLI: la inicialización y una migración futura se ejecutan fuera, con `sqlite3` y revisión del operador.

### 3.3 Bootstrap

`init.sh` implementa este bootstrap; no es una nueva CLI de ACM. Por defecto crea una memoria limpia y `--demo` añade el fixture de `seed.sql`.

1. Crear `.agent-memory/`; el `.gitignore` del anfitrión decide si se versiona solo la base.
2. Construir la base nueva en un fichero temporal: DDL de §4.8, `PRAGMA foreign_keys = ON` y filas de `meta` de §3.2 en una sola transacción con `-bail`.
3. Con `--demo`, aplicar `seed.sql` en la misma transacción y solo sobre una base nueva.
4. Publicar el temporal con un enlace atómico (`ln`), con `mv` como alternativa si el sistema de ficheros no admite enlaces duros. Un fallo a mitad revierte y no publica una base parcial; dos ejecuciones en paralelo conservan la primera.
5. Verificar las cinco tablas, `project_key` y `PRAGMA integrity_check` antes de terminar.

Sobre una base existente, `init.sh` no re-aplica el DDL ni toca los recuerdos. Una base parcial (menos de cinco tablas) se rechaza con error en vez de completarse a ciegas. El bootstrap es una dependencia explícita del operador. No se fija `journal_mode` en esta versión: se deja el valor por defecto de SQLite y la contención se resuelve con las transacciones `BEGIN IMMEDIATE` y el `busy_timeout` de 5 s. Activar WAL es una decisión futura sujeta a prueba.

## 4. Modelo de datos

### 4.1 Convenciones de representación

- **Identidad:** UUIDv7 de RFC 9562, textual, minúsculas y con guiones. Lo genera el productor (agente u operador); la base no lo inventa. La representación textual de 36 caracteres es ordenable lexicográficamente por tiempo y es un segmento seguro de ruta.
- **PK textual no nula:** toda PK se declara `TEXT NOT NULL PRIMARY KEY`. Un `TEXT PRIMARY KEY` sin `NOT NULL` admite NULL en SQLite; la comprobación empírica de §15 confirma que con `NOT NULL` la clave es única y no nula.
- **Marcas temporales:** texto ISO-8601 en UTC, formato `YYYY-MM-DDTHH:MM:SSZ`. La misma forma se usa en `review_after`. UUIDv7 da el orden; las marcas temporales dan la semántica y permiten filtros de rango.
- **Enumeraciones:** valores en inglés, estables y sin acentos. `source` usa `agent`, `human`, `import`; `kind` usa `discovery`, `decision`, `pattern`, `bugfix`, `architecture`, `learning`; el ciclo de vida usa `active`, `superseded`, `obsolete`, `needs_review`; las sesiones usan `open`, `closed`, `abandoned`.
- **Certeza:** `confirmed`, `inference`, `hypothesis`, `proposal`, `unknown`. Equivalen a hecho, inferencia, hipótesis, propuesta y desconocido del PRD §10.
- **Campos JSON:** `alternatives`, `consequences`, `files` y `open_questions` son texto con JSON compacto y UTF-8. `files` es un array de rutas relativas al repositorio, nunca rutas de una máquina concreta.
- **Sin `STRICT`, `WITHOUT ROWID`, columnas generadas ni triggers:** no se usan triggers; la integridad se obtiene con PK, FK, `CHECK` y `UNIQUE`, y el hash se calcula en el productor.
- **`content_hash`:** SHA-256 textual con prefijo `sha256:`. La base impone el formato y la unicidad; el productor calcula el valor con el algoritmo de §5.2.

### 4.2 `meta`

Tabla clave/valor de infraestructura, no de conocimiento. `id` es UUIDv7 y `name` es único. Se consulta por `find` sobre `name` o por `id`. Se modifica solo en bootstrap o migración revisada.

### 4.3 `sessions`

Registra la sesión de trabajo de ACM. El `id` es el nombre dado por `--session` o `OPENCODE_SESSION_ID`, con el patrón `[A-Za-z0-9._-]{1,128}`; `agent_id`, `source`, `goal`, `status`, `started_at`, `ended_at`, `summary` y marcas temporales. UUIDv7 identifica observaciones, preferencias, checkpoints e historial de certeza, no la sesión. La sesión de ACM es una fila de memoria, no una sesión de sistema del CLI. Cada agente escribe en su propia sesión y no modifica la de otro; la recuperación puede leer checkpoints de sesiones anteriores del proyecto, aunque pertenezcan a otro agente, porque la continuidad es del proyecto y la procedencia queda registrada.

La sesión se abre antes de escribir conocimiento y se cierra al terminar. Un cierre escribe `status`, `ended_at` y `summary` con ETag. El vínculo de un recuerdo con su sesión es procedencia, no permiso: un recuerdo o una preferencia posterior al cierre se vincula a la sesión cerrada, y una sesión inexistente sigue siendo un error. El CLI limita esos campos al cierre y al `checkpoint`; la inmutabilidad del resto es convención de la skill (§6.3).

### 4.4 `observations`

Es la única superficie de conocimiento general. Incluye descubrimientos, patrones, correcciones, arquitectura y aprendizajes, y también las decisiones (`kind = 'decision'`). Se eligió una tabla única frente a una tabla `decisions` separada (D-ACM-05) para tener una sola búsqueda literal, una sola deduplicación y un solo ciclo de vida. Las decisiones conservan su forma mediante columnas específicas y `CHECK`:

- `body` contiene el enunciado de la decisión cuando `kind = 'decision'`; en los demás tipos contiene el conocimiento.
- `rationale` es obligatorio y no vacío para `kind = 'decision'`; `alternatives` y `consequences` son opcionales.
- `topic_key` es obligatorio para `kind = 'decision'` y sigue la convención `familia/descripcion` en minúsculas y kebab-case, con dos niveles como máximo.
- `confidence` expresa el grado de certeza; `status` expresa el ciclo de vida. No se mezclan.
- Un cambio **solo de `confidence`** actualiza en sitio la fila y añade una fila de historial; no crea copia ni cambia el `content_hash`. Un cambio de contenido sí inserta una copia y marca la anterior `superseded`, como en §17.
- `duplicate_count` y `last_seen_at` registran repeticiones exactas detectadas; `content_hash` es la clave de deduplicación.
- `origin_ref` es una referencia opcional a la evidencia (documento, ruta relativa, identificador de tarea). No sustituye a la procedencia estructurada.
- `session_id` es procedencia, no permiso de escritura: una observación se conserva mientras la sesión exista, esté abierta o cerrada; sin sesión registrada no se crea fila (PRD, escenarios).

`observation_confidence_history` conserva cada cambio de certeza. `agent_id`, `source` y `session_id` describen al **corrector**: como `correct` no abre sesión, `session_id` es nullable y no se inventa. `origin_agent_id`, `origin_source` y `origin_session_id` conservan la procedencia del **recuerdo corregido**. La tabla es aditiva y opcional: una base v1 sin ella sigue operando, `inspect` responde que falta el historial y la corrección solo de `confidence` exige `bash init.sh --migrate`; las demás operaciones no cambian.

### 4.5 `checkpoints`

Captura el estado de reanudación de una sesión: `goal`, `state`, `next_steps`, `files`, `open_questions`. `session_id` es obligatorio. Un checkpoint se sustituye por otro de la misma sesión y conserva el anterior. No tiene `review_after`: su vigencia la determina la existencia de un checkpoint posterior, no el paso del tiempo.

### 4.6 `preferences`

Preferencias operativas del proyecto por clave: `pref_key`, `value`, `rationale`, procedencia y ciclo de vida. `session_id` puede ser nulo para una preferencia creada por una persona sin sesión y se vincula a una sesión cerrada igual que una observación: el vínculo es procedencia. La clave sigue la convención de `topic_key`; por ejemplo `commit/approval`, `tools/no-playwright`, `docs/language`. Las preferencias son del proyecto, no globales ni por agente en esta versión (decidido por el PO en PRD §14, 2026-11-19).

### 4.7 Índices

| Índice | Columnas | Para qué |
|---|---|---|
| PK de cada tabla | `id` | identidad y ruta de fila |
| `UNIQUE(content_hash)` | `content_hash` | deduplicación exacta determinista |
| `UNIQUE(name)` en `meta` | `name` | una fila por clave de metadatos |
| `ix_sessions_agent_status` | `agent_id`, `status`, `started_at` | sesiones abiertas de un agente |
| `ix_sessions_status_started` | `status`, `started_at` | sesiones abiertas o cerradas |
| `ix_observations_session` | `session_id`, `created_at` | historial de una sesión |
| `ix_observations_kind_status` | `kind`, `status`, `created_at` | decisiones y descubrimientos activos |
| `ix_observations_topic` | `topic_key`, `status` | decisión activa por tema |
| `ux_observations_active_decision` | `topic_key`, solo `kind = 'decision' AND status = 'active'` | una sola decisión activa por tema; segunda inserción `E_CONSTRAINT` |
| `ix_confidence_history_observation` | `observation_id`, `changed_at` | historial de certeza de un recuerdo |
| `ix_checkpoints_session` | `session_id`, `created_at` | checkpoints de una sesión |
| `ix_checkpoints_status` | `status`, `created_at` | checkpoint activo |
| `ix_preferences_key` | `pref_key`, `status` | preferencia activa por clave |
| `ix_preferences_status` | `status`, `created_at` | preferencias vigentes |

El filtrado es por columnas con `find` y los índices anteriores lo aceleran; la búsqueda de `recall` recorre las observaciones activas en Go y no usa FTS: su coste crece con las filas (§10 y §14).

### 4.8 DDL completo

El `PRAGMA` inicial es de conexión: el binario activa las claves foráneas en cada conexión (`sqlite.go`) e `init.sh` lo ejecuta en la conexión que crea el esquema.

```sql
PRAGMA foreign_keys = ON;

CREATE TABLE meta (
  id          TEXT NOT NULL PRIMARY KEY,
  name        TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
  value       TEXT NOT NULL CHECK (length(trim(value)) > 0),
  updated_at  TEXT NOT NULL
);

CREATE TABLE sessions (
  id          TEXT NOT NULL PRIMARY KEY,
  agent_id    TEXT NOT NULL,
  source      TEXT NOT NULL CHECK (source IN ('agent','human','import')),
  goal        TEXT NOT NULL CHECK (length(trim(goal)) > 0),
  status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','closed','abandoned')),
  started_at  TEXT NOT NULL,
  ended_at    TEXT,
  summary     TEXT,
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL
);

CREATE INDEX ix_sessions_agent_status ON sessions (agent_id, status, started_at);
CREATE INDEX ix_sessions_status_started ON sessions (status, started_at);

CREATE TABLE observations (
  id              TEXT NOT NULL PRIMARY KEY,
  session_id      TEXT NOT NULL REFERENCES sessions(id),
  agent_id        TEXT NOT NULL,
  source          TEXT NOT NULL CHECK (source IN ('agent','human','import')),
  kind            TEXT NOT NULL CHECK (kind IN ('discovery','decision','pattern','bugfix','architecture','learning')),
  title           TEXT NOT NULL CHECK (length(trim(title)) > 0),
  body            TEXT NOT NULL CHECK (length(trim(body)) > 0),
  rationale       TEXT,
  alternatives    TEXT,
  consequences    TEXT,
  topic_key       TEXT,
  confidence      TEXT NOT NULL CHECK (confidence IN ('confirmed','inference','hypothesis','proposal','unknown')),
  status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','superseded','obsolete','needs_review')),
  review_after    TEXT,
  superseded_by   TEXT REFERENCES observations(id),
  duplicate_count INTEGER NOT NULL DEFAULT 1 CHECK (duplicate_count >= 1),
  last_seen_at    TEXT NOT NULL,
  content_hash    TEXT NOT NULL CHECK (content_hash LIKE 'sha256:%'),
  origin_ref      TEXT,
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  CHECK (kind <> 'decision' OR (topic_key IS NOT NULL AND rationale IS NOT NULL AND length(trim(rationale)) > 0)),
  CHECK (status <> 'superseded' OR superseded_by IS NOT NULL),
  CHECK (status <> 'active' OR superseded_by IS NULL),
  UNIQUE (content_hash)
);

CREATE INDEX ix_observations_session ON observations (session_id, created_at);
CREATE INDEX ix_observations_kind_status ON observations (kind, status, created_at);
CREATE INDEX ix_observations_topic ON observations (topic_key, status);
-- Una sola decisión activa por tema: el lote marca la anterior superseded antes de insertar.
CREATE UNIQUE INDEX ux_observations_active_decision
  ON observations (topic_key)
  WHERE kind = 'decision' AND status = 'active';

-- Historial de cambios de certeza. Tabla aditiva compatible con v1: el doctor
-- acepta tablas extra y `init.sh --migrate` la añade o la actualiza en una base
-- existente. `agent_id`, `source` y `session_id` describen al corrector; su
-- sesión es nullable porque `correct` no abre ninguna. `origin_*` conserva la
-- procedencia del recuerdo.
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

CREATE INDEX ix_confidence_history_observation
  ON observation_confidence_history (observation_id, changed_at);

CREATE TABLE checkpoints (
  id              TEXT NOT NULL PRIMARY KEY,
  session_id      TEXT NOT NULL REFERENCES sessions(id),
  agent_id        TEXT NOT NULL,
  source          TEXT NOT NULL CHECK (source IN ('agent','human','import')),
  goal            TEXT NOT NULL CHECK (length(trim(goal)) > 0),
  state           TEXT NOT NULL CHECK (length(trim(state)) > 0),
  next_steps      TEXT NOT NULL CHECK (length(trim(next_steps)) > 0),
  files           TEXT,
  open_questions  TEXT,
  status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','superseded','obsolete','needs_review')),
  superseded_by   TEXT REFERENCES checkpoints(id),
  content_hash    TEXT NOT NULL CHECK (content_hash LIKE 'sha256:%'),
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  CHECK (status <> 'superseded' OR superseded_by IS NOT NULL),
  CHECK (status <> 'active' OR superseded_by IS NULL),
  UNIQUE (content_hash)
);

CREATE INDEX ix_checkpoints_session ON checkpoints (session_id, created_at);
CREATE INDEX ix_checkpoints_status ON checkpoints (status, created_at);

CREATE TABLE preferences (
  id              TEXT NOT NULL PRIMARY KEY,
  session_id      TEXT REFERENCES sessions(id),
  agent_id        TEXT NOT NULL,
  source          TEXT NOT NULL CHECK (source IN ('agent','human','import')),
  pref_key        TEXT NOT NULL CHECK (length(trim(pref_key)) > 0),
  value           TEXT NOT NULL CHECK (length(trim(value)) > 0),
  rationale       TEXT,
  status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','superseded','obsolete','needs_review')),
  review_after    TEXT,
  superseded_by   TEXT REFERENCES preferences(id),
  content_hash    TEXT NOT NULL CHECK (content_hash LIKE 'sha256:%'),
  origin_ref      TEXT,
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  CHECK (status <> 'superseded' OR superseded_by IS NOT NULL),
  CHECK (status <> 'active' OR superseded_by IS NULL),
  UNIQUE (content_hash)
);

CREATE INDEX ix_preferences_key ON preferences (pref_key, status);
CREATE INDEX ix_preferences_status ON preferences (status, created_at);
```

## 5. Integridad, deduplicación y restricciones

### 5.1 Restricciones y su efecto

| Restricción | Efecto observable | Origen |
|---|---|---|
| `TEXT NOT NULL PRIMARY KEY` | identidad única; sin NULL en la clave | SQLite |
| FK `session_id → sessions(id)` | no se crea conocimiento huérfano; sesión inexistente devuelve `E_NOT_FOUND` | SQLite + módulo Go |
| FK `superseded_by` hacia el `id` de la misma tabla | la sustitución apunta a una fila existente | SQLite |
| `UNIQUE(content_hash)` | dos capturas exactamente iguales no crean dos filas; la segunda devuelve `E_CONSTRAINT` | SQLite + módulo Go |
| `UNIQUE(name)` en `meta` | una sola fila por clave de metadatos | SQLite |
| `CHECK` de enumeraciones | `source`, `kind`, `status`, `confidence` y estado de sesión quedan en valores conocidos | SQLite |
| `CHECK` de decisión | `kind = 'decision'` exige `topic_key` y `rationale` no vacío | SQLite |
| `UNIQUE` parcial `ux_observations_active_decision` | una segunda decisión activa del mismo tema devuelve `E_CONSTRAINT`; la anterior debe pasar a `superseded` antes de insertar | SQLite + módulo Go |
| `CHECK` de sustitución | `status = 'superseded'` exige `superseded_by`; `status = 'active'` lo prohíbe | SQLite |
| `CHECK` de no vacío | título, cuerpo, objetivo, estado, próximos pasos, clave y valor no pueden ser cadenas vacías | SQLite |
| FK sin cascadas | no hay `DELETE` en el CLI ni cascadas en el esquema; la historia no se borra | SQLite |

No hay `ON DELETE CASCADE` ni `SET NULL`: una fila sustituida o un checkpoint no debe desaparecer por borrar otra fila. El CLI no expone borrado, así que la integridad referencial se mantiene por diseño y por el orden de las operaciones.

### 5.2 Algoritmo de `content_hash`

El hash es una convención de la skill, pero su unicidad es una garantía del esquema. Todos los productores deben calcularlo igual:

1. Normalizar cada campo de texto: Unicode NFC, recortar espacios al inicio y al final, colapsar whitespace interno a un espacio.
2. Serializar un array JSON canónico con los campos semánticos, en orden fijo y sin espacios. Los campos ausentes se representan como cadena vacía. Los campos JSON se guardan ya compactos.
3. Calcular SHA-256 sobre los bytes UTF-8 del array.
4. Escribir `sha256:` seguido del hexadecimal en minúsculas.

Campos por tabla:

| Tabla | Campos del array |
|---|---|
| `observations` | `kind`, `title`, `body`, `rationale`, `alternatives`, `consequences`, `topic_key` |
| `checkpoints` | `goal`, `state`, `next_steps`, `files`, `open_questions` |
| `preferences` | `pref_key`, `value`, `rationale` |

`meta` y `sessions` no usan hash ni se deduplican por contenido: `meta` identifica sus filas por un UUID que calcula quien escribe, y `sessions` por el nombre dado por `--session` o `OPENCODE_SESSION_ID` (§8.1). Un cambio de contenido en una fila existente debe actualizar `content_hash` en la misma operación de `write`; si no, la garantía de unicidad deja de representar el contenido.

### 5.3 Deduplicación exacta y duplicados semánticos

- **Exacta (determinista):** el `UNIQUE(content_hash)` impide la segunda fila. La skill interpreta `E_CONSTRAINT` como duplicado conocido, busca la fila por `content_hash` y, en `observations`, actualiza `duplicate_count` y `last_seen_at` con ETag. En `checkpoints` y `preferences`, el duplicado es un no-op. No se reintenta la inserción. Consecuencia: el mismo contenido exacto no se inserta dos veces, ni siquiera después de una sustitución; una revalidación idéntica se documenta sobre la fila existente o se captura como variante con contexto nuevo.
- **Semántica (convención):** no hay embeddings ni ranking. La skill usa `find` por `topic_key`, `kind` y `status`, y `recall` por términos, para detectar variantes. Si no puede decidir, marca `needs_review` y no crea una segunda decisión activa. No se inventa una relación estructural nueva: la nota de revisión va en `body` o en `rationale`.

### 5.4 Protocolo de sustitución

Para sustituir una decisión, un checkpoint o una preferencia:

1. Leer la fila anterior y guardar su ETag.
2. Preparar un `batch` con dos operaciones: `write` de la anterior con `status = 'superseded'`, `superseded_by` igual al id de la fila nueva y `updated_at`; y `touch` de la fila nueva.
3. Ordenar el lote según la garantía de su tabla. En decisiones, el `write` de la anterior va primero y el `touch` después: el índice único parcial `ux_observations_active_decision` rechaza en todo momento dos decisiones activas del mismo tema. En checkpoints y preferencias, el `touch` va primero y el `write` después: no hay índice parcial y la inserción de la nueva no compite con la anterior.
4. Ejecutar el lote; si falla, revierte completo.
5. Verificar con una lectura: exactamente una fila activa para el tema, la sesión o la clave.

El `if_match` de la fila anterior es el punto de serialización. Dos agentes que intenten sustituir la misma fila compiten por el mismo ETag: el primero confirma y cambia el ETag; el segundo recibe `E_CONFLICT` y revierte su inserción. Así no quedan dos sustituciones confirmadas.

**Una decisión activa por tema es garantía del almacén.** El índice `ux_observations_active_decision` sobre `observations(topic_key)` con `WHERE kind = 'decision' AND status = 'active'` impide una segunda decisión activa del mismo tema. El lote de sustitución escribe la anterior como `superseded` antes de insertar la nueva, de modo que el índice nunca ve dos activas en la misma transacción. Crear una decisión sobre un tema ocupado sin sustituir devuelve `E_CONSTRAINT`, y la primera captura concurrente de un tema queda cerrada por el mismo índice: la segunda inserción choca con la primera confirmada. `init.sh --migrate` crea el índice y rechaza la base si ya hay temas con más de una decisión activa; una base sin migrar sigue operando con el protocolo y la verificación posteriores, pero sin la garantía del esquema.

**Límite restante:** los checkpoints y las preferencias no tienen índice parcial. Su lote conserva el orden insert-first (`touch` y después `write` de la anterior), y dos primeras capturas concurrentes de la misma sesión o clave todavía pueden dejar dos filas activas. La skill verifica después de cada captura y, si encuentra dos activas, las marca `needs_review` y registra una decisión de reconciliación.

### 5.5 Triggers y reglas no ejecutables

No se usan triggers: la integridad se obtiene con PK, FK, `CHECK` y `UNIQUE`. En consecuencia, no hay generación automática de hash, promoción automática de estados ni caducidad automática. Todo eso es convención de la skill, verificable después de escribir, no una garantía del motor.

## 6. Superficie de escritura y límites del almacén

### 6.1 Operaciones expuestas

El módulo `go/internal/memory` solo expone cuatro operaciones de almacén, y ninguna de ellas crea, borra o renombra tablas:

| Operación | Uso | Límite |
|---|---|---|
| `find` | leer filas con filtros, orden y límite | no devuelve más de 1 001 filas por llamada (el centinela que usa `recall` para detectar el corte) |
| `touch` | insertar una fila | sin precondición; una clave única duplicada es `E_CONSTRAINT` |
| `write` | actualizar una fila | exige `if_match`; el ETag se comprueba en la misma transacción |
| `batch` | varias mutaciones atómicas | una transacción `BEGIN IMMEDIATE`; o todas o ninguna |

La tabla `meta` no tiene operación de escritura pública: se modifica solo en bootstrap o migración revisada. No hay `cp`, `mv`, `rm` ni DDL en ejecución.

### 6.2 Consecuencias

- **No hay borrado ni renombrado.** La obsolescencia es un cambio de estado; la identidad UUID permanece estable. Si el operador necesita podar físicamente, lo hace fuera del CLI, con copia previa y revisión; la skill no lo hace.
- **El fichero no es una frontera de seguridad.** Un proceso con acceso al fichero puede escribir sin pasar por el CLI. La separación real exige permisos de sistema operativo.
- **La escritura es por tabla, no por columna ni por tiempo.** `write` puede cambiar cualquier campo de la fila. La inmutabilidad de `agent_id`, `session_id`, `created_at` y demás campos de procedencia es una convención de la skill, no una garantía del módulo; `content_hash` solo cambia cuando cambia el contenido, en la misma operación.

### 6.3 Sesiones: lectura después de abrir

El almacén no distingue “escribir solo al abrir y al cerrar”. El CLI aplica la disciplina:

- `touch` al abrir, con `goal`, `agent_id`, `source`, `started_at`.
- lecturas durante el trabajo.
- `write` al cerrar, limitado a `status`, `ended_at` y `summary`.

## 7. Mapeo de operaciones de memoria al almacén

| Operación de memoria | Operación de almacén | Garantía usada | Convención de la skill |
|---|---|---|---|
| Descubrir tablas y columnas | `find` sobre la tabla | catálogo implícito del esquema | parar cuando la tabla está identificada |
| Leer una fila o un campo | `find` por `id` | identidad y ETag | leer solo lo necesario |
| Filtrar por columnas | `find` con `--where` y límite | operadores documentados, orden por PK | elegir filtros selectivos y página corta |
| Buscar texto | `recall` de la operación AIF | casefold y términos; sin ranking | usar términos distintivos |
| Insertar una fila | `touch` | INSERT sin precondición | calcular `id` y `content_hash` antes |
| Actualizar estado o metadatos | `write` con `if_match` | UPDATE con ETag | no cambiar PK ni procedencia; actualizar hash si cambia contenido |
| Varias filas en una transacción | `batch` | una transacción, rollback total | ordenar el lote según la garantía de su tabla (§5.4): decisiones, sustituir antes; checkpoints y preferencias, insertar antes; no encadenar |
| Eliminar | no existe | — | usar estado `obsolete` |
| Renombrar | no existe | — | los UUID son estables |
| Copiar | no existe | — | una repetición se deduplica o se captura como nueva |
| Auditoría | columnas de procedencia | agente, sesión, fuente y marcas | no duplicar un log |

## 8. Flujos operativos

### 8.1 Abrir y cerrar sesión

1. Usar como `id` de sesión el nombre dado por `--session` o `OPENCODE_SESSION_ID`; UUIDv7 identifica observaciones, preferencias, checkpoints e historial de certeza, no la sesión.
2. `touch` en `sessions` con `agent_id`, `source`, `goal`, `started_at`, `status = 'open'` y marcas temporales.
3. Verificar con `find` por `id` y conservar el ETag si se cerrará después.
4. Al terminar, `write` sobre la sesión con `status = 'closed'`, `ended_at` y `summary`, usando el ETag vigente.
5. El estado `abandoned` existe en el esquema y `inspect` lo filtra, pero ninguna operación lo produce: abandonar una sesión no está implementado.

### 8.2 Capturar una observación

1. Decidir si el hallazgo es durable y reutilizable; si no, no capturar.
2. Elegir `kind` y `confidence`; calcular `content_hash` (§5.2).
3. `touch` en `observations` con `id`, `session_id`, procedencia, título, cuerpo y metadatos.
4. Si devuelve `E_CONSTRAINT` por `content_hash`, buscar la fila existente con `find --where 'content_hash=...'` y actualizar `duplicate_count` y `last_seen_at` con ETag. No reintentar la inserción.
5. Verificar con `find` por `id` que la fila y el ETag son los esperados.

### 8.3 Capturar una decisión y sustituir la anterior

1. Buscar la decisión activa del tema: `find` por `kind = 'decision'`, `topic_key` y `status = 'active'`.
2. Si existe, leerla y guardar su ETag.
3. Calcular el hash de la nueva decisión; incluir `topic_key` y `rationale` no vacío. Si el hash coincide con una fila existente, no crear otra: es la misma decisión o falta contexto que la distinga; resolverlo antes de preparar el lote.
4. Preparar el `batch` de §5.4: `write` de la anterior a `superseded` con `superseded_by` y después `touch` de la nueva decisión.
5. Ejecutar y verificar: una sola activa para el tema, la anterior conservada con su rationale y su enlace.
6. Si no existía una activa, insertar la nueva: el índice `ux_observations_active_decision` rechaza con `E_CONSTRAINT` una segunda activa del mismo tema, incluida una primera captura concurrente, así que no queda carrera que reconciliar en decisiones.

### 8.4 Capturar un checkpoint

1. Generar UUIDv7 y calcular el hash con `goal`, `state`, `next_steps`, `files` y `open_questions`. Si el hash coincide con un checkpoint existente, no crear otro: documentar la revalidación o ajustar el estado para que refleje el cambio.
2. Buscar el checkpoint activo de la sesión.
3. Si existe, `batch` con `touch` del nuevo y `write` del anterior a `superseded`.
4. Verificar que solo uno queda activo.
5. Los `files` son rutas relativas al repositorio; no se guardan rutas absolutas de la máquina.

### 8.5 Crear o sustituir una preferencia

1. Normalizar `pref_key` (familia/descripción, minúsculas, kebab-case).
2. Buscar la preferencia activa de la clave.
3. Si el valor cambia, `batch` con `touch` de la nueva y `write` de la anterior a `superseded`.
4. Si el valor es idéntico, no crear otra fila: el hash la deduplica.
5. Verificar por clave y estado activo.

### 8.6 Reanudar

1. Acotar la búsqueda del checkpoint antes de pedirla. Con `session_id` conocido (handoff o reanudación de una sesión concreta), `find` de checkpoints por `session_id` y `status = 'active'`, con límite corto; el checkpoint vigente es el primero con `--order "created_at:desc"` (nulos al final). Sin sesión conocida, `find` de sesiones con `--order "started_at:desc"` y límite corto; se toma la primera sesión con checkpoint activo. No hay ventanas temporales ni ordenación local: el orden lo aplica el almacén (`find --order`).
2. `find` del checkpoint activo de esa sesión.
3. `find` de decisiones activas solo del `topic_key` de la tarea en curso, con límite 5. Sin `topic_key` conocido, página mínima (límite 3) y declarar el recorte de `truncated`.
4. `find` de preferencias por `pref_key` aplicable, límite 2 por clave y como máximo tres claves; sin claves conocidas, página mínima (límite 3).
5. Leer solo el detalle que la pregunta exige; no exportar tablas. El historial de la sesión no forma parte del guion: se pide si no hay checkpoint o si la pregunta lo requiere.
6. Respetar los presupuestos de §10.

Exigir la continuidad del mismo agente solo cuando la persona o el encargo lo pidan: añadir `agent_id` a los filtros de sesión y checkpoint y, si no hay checkpoint de ese agente, declararlo en vez de adoptar el de otro en silencio.

### 8.7 Revisar y marcar obsolescencia

1. Detectar filas `needs_review`, `review_after` vencido o conocimiento contradicho.
2. Releer la fila y su ETag.
3. Decidir: sigue vigente (volver a `active` con nueva `review_after`), fue sustituida (`superseded` + enlace) o ya no es válida (`obsolete`).
4. `write` del estado con `if_match`; si cambia contenido, actualizar `content_hash`.
5. Verificar con `find` por `id` y no borrar la fila.

## 9. Consolidación y obsolescencia

### 9.1 Qué se captura

| Se captura | No se captura |
|---|---|
| conocimiento verificado y reutilizable | conversaciones, prompts o salidas de herramientas completas |
| decisiones con justificación y alternativas | cada paso rutinario o cada invocación |
| checkpoints con estado y próximos pasos | historial de actividad sin valor de reanudación |
| preferencias operativas con motivo | secretos, credenciales o datos personales |
| descubrimientos con grado de certeza | especulación presentada como hecho |

La captura es deliberada y ocurre al abrir, al cerrar, al cambiar una decisión, al alcanzar un hito o al detectar una preferencia. No es un registro automático de eventos.

### 9.2 Estados y transiciones

| Estado | Significado | Transiciones permitidas |
|---|---|---|
| `active` | vigente y reutilizable | a `superseded` si hay reemplazo; a `obsolete` si deja de ser válido; a `needs_review` si es dudoso o vencido |
| `superseded` | reemplazado por otra fila | terminal; conserva `superseded_by` |
| `obsolete` | ya no válido, sin reemplazo | terminal; se conserva por auditoría |
| `needs_review` | dudoso, conflictivo o pendiente de revisión | a `active` si se confirma; a `superseded` u `obsolete` si se resuelve |

Una fila `superseded` exige `superseded_by`; una `active` lo prohíbe. Una fila obsoleta o sustituida no se reactiva en su sitio. Si el conocimiento vuelve a ser válido con contexto o justificación nuevos, se captura una fila nueva con UUID nuevo y un hash distinto, y se enlaza la historia. Si el contenido es exactamente idéntico, el `UNIQUE(content_hash)` impide duplicarlo: la revalidación se documenta sobre la fila existente o se deja constancia de que no hay una nueva decisión activa. Esto preserva la trazabilidad y evita reescribir el pasado.

`review_after` es una convención, no una caducidad automática. Propuesta inicial, inspirada en la revisión por tipo de Engram pero no copiada: preferencias a tres meses; `discovery`, `pattern` y `decision` a seis meses; `architecture` y `bugfix` a doce meses; `learning` sin plazo por defecto. La skill informa la fecha y puede marcar `needs_review`; no borra ni cambia el estado por el mero paso del tiempo. Los valores concretos son una pregunta abierta del PRD §14.

### 9.3 Determinista frente a convención

| Aspecto | Determinista | Convención de la skill |
|---|---|---|
| Duplicado exacto | `UNIQUE(content_hash)`; segunda inserción `E_CONSTRAINT` | cómo recuperar y actualizar metadatos |
| Duplicado semántico | no hay detección automática | comparar por `topic_key`, `kind` y texto; marcar `needs_review` |
| Sustitución | lote atómico, ETag de la fila anterior, `CHECK` del enlace | elegir el momento y verificar una sola activa |
| Una activa por tema (decisiones) | índice único parcial `ux_observations_active_decision`; segunda inserción `E_CONSTRAINT` | sustituir la activa antes de crear otra |
| Una activa por sesión o clave (checkpoints y preferencias) | protocolo de §5.4 y verificación posterior | primera captura concurrente se reconcilia |
| Obsolescencia | `CHECK` y FK; no hay borrado en el CLI | decidir `obsolete` o `needs_review` |
| Revisión temporal | `review_after` es un dato | cadencia, umbral y acción |
| Hash | formato y unicidad | canonicalización y campos |
| Procedencia | FK y columnas obligatorias | no reescribir campos de procedencia |

## 10. Recuperación selectiva

### 10.1 Patrones de consulta

| Pregunta | Consulta | Límite |
|---|---|---|
| ¿Qué sesiones están abiertas? | `find` en `sessions` por `agent_id` y `status` | 20 |
| ¿Cuál es la última? | `find` de sesiones con `--order "started_at:desc"` y límite corto | no aplica |
| ¿Dónde quedamos? | `find` en `checkpoints` por `session_id` y `status = 'active'`; sin sesión conocida, la sesión más reciente de la ventana por `started_at` | 5 |
| ¿Qué decidimos sobre T? | `find` en `observations` por `kind = 'decision'`, `topic_key` y `status` | 10 |
| ¿Qué sabemos de un término? | `recall` de la operación AIF con términos distintivos | 20 |
| ¿Qué preferencias rigen? | `find` en `preferences` por `status`, o por `pref_key` | 20 |
| ¿Qué pasó en esta sesión? | `find` en `observations` por `session_id` | 50 |
| ¿Qué hay en la base? | `find` con límite corto por tabla | no aplica |

`find` acepta `--where`, `--order` con desempate por PK y `--limit`; la recencia se pide ordenando por `started_at` descendente, no con ventanas temporales ni ordenación local. El checkpoint se busca por `session_id`; solo sin sesión conocida se piden primero las sesiones ordenadas. `recall` devuelve los recuerdos activos con `title`, `body` y `topic_key`; el detalle se lee de la fila que interesa. Su universo es el de las observaciones activas, con un tope de 1 000: cuando hay más, la respuesta lo declara con `"truncated":true` y un `message` que pide afinar la consulta; no hay cursor ni paginación.

El guion por defecto está acotado (protocolos de la skill, §1.4 y §3.6): decisiones solo del `topic_key` de la tarea en curso y preferencias solo por las `pref_key` aplicables. Con `session_id` conocido son cuatro `find`; en frío, la ventana de sesiones añade el quinto. La medición está en [evidence-benchmark.md](../scenarios/evidence/evidence-benchmark.md) §8.

### 10.2 Divulgación progresiva

1. Localizar con `find` o `recall` y un límite corto.
2. Elegir una fila por su identificador.
3. Leer la fila necesaria con `find` por `id`; no pedir la tabla completa.
4. Si la respuesta no está en la primera página, ajustar el filtro o el límite; no volcar la tabla.
5. El análisis fuera del contexto del agente se hace con `sqlite3` sobre una copia, no desde el CLI.

### 10.3 Presupuesto y tamaño de texto

Objetivos de M-ACM-01 a M-ACM-04 del PRD §7. Convenciones de tamaño para que una página de resultados no desborde el contexto:

| Campo | Tope propuesto | Si se supera |
|---|---|---|
| `title` | 160 caracteres | usar un título más corto y mover detalle a `body` |
| `body` | 2 000 caracteres | resumir; el detalle externo va en `origin_ref` |
| `rationale` | 1 000 caracteres | resumir el motivo principal |
| `alternatives` y `consequences` | 1 000 caracteres cada uno | listar solo las relevantes |
| `goal` | 500 caracteres | expresar el objetivo en una frase |
| `state` | 2 000 caracteres | resumir el estado |
| `next_steps` | 1 000 caracteres | listar pasos accionables |
| `summary` | 1 000 caracteres | resumir el cierre de la sesión |
| `open_questions` | 1 000 caracteres | listar solo las preguntas abiertas |
| `value` de preferencia | 500 caracteres | expresar la regla de forma directa |

Los topes son convenciones de la skill; el esquema no los impone. No hay proyección de columnas, así que el control de contexto depende del límite de filas y del tamaño del texto.

## 11. Concurrencia y recuperación

| Situación | Garantía | Acción de la skill |
|---|---|---|
| ETag desactualizado | el módulo compara `if_match` dentro de la transacción y devuelve `E_CONFLICT` | releer la fila; decidir con el estado nuevo; no reutilizar el ETag |
| Varias filas en una transacción | `batch` revierte todo si una operación falla | usar un lote; no encadenar sobre filas creadas en el mismo lote |
| Resultado de commit incierto | `E_COMMIT_UNKNOWN` no dice si el commit se aplicó | leer por `id` o buscar por `content_hash`; si el cambio está, verificar; si no, reintentar con el ETag vigente |
| Contención | `E_BUSY` | reducir alcance; un reintento tras observar; no subir el plazo a ciegas. `E_TIMEOUT` figura en el mapeo de salida pero no se emite |
| Dos agentes en la misma fila | el ETag serializa la escritura | el segundo recibe conflicto; no hay actualización perdida |
| Dos primeras capturas del mismo tema en checkpoints y preferencias | esas tablas no tienen índice único parcial; en decisiones el índice `ux_observations_active_decision` cierra la carrera (§5.4) | verificar después; si hay dos activas, marcar `needs_review` y reconciliar |
| Sesión del sistema frente a sesión de ACM | son cosas distintas | usar la tabla `sessions`; la identidad de la sesión sale de `--session` o `OPENCODE_SESSION_ID` |

`E_COMMIT_UNKNOWN` se reconcilia siempre leyendo. Con un `touch`, el `id` UUIDv7 lo conoce el productor: se lee la fila; si existe, el commit se aplicó. Si no existe, se reintenta con el mismo `id` tras confirmar la ausencia, o se informa la incertidumbre si la lectura no es concluyente. No se reintenta a ciegas.

No hay un log de auditoría separado: la procedencia de las filas es la trazabilidad duradera de ACM. La memoria no promete atomicidad entre el contenido y ningún registro externo porque no lo hay.

No se fija WAL. La contención se resuelve con transacciones de escritura y tiempos límite; si el escenario multiproceso lo exige, se evalúa WAL en una decisión posterior con prueba de bloqueo y empaquetado.

## 12. Trazabilidad requisito ↔ diseño ↔ decisión

| Requisito | Secciones del DESIGN | Decisiones |
|---|---|---|
| FR-ACM-01 | §3, §6, §8.1 | D-ACM-01, D-ACM-11 |
| FR-ACM-02 | §4.3, §8.1 | D-ACM-06, D-ACM-12 |
| FR-ACM-03 | §4.4, §5.2, §8.2 | D-ACM-05, D-ACM-06, D-ACM-07 |
| FR-ACM-04 | §4.4, §5.4, §8.3 | D-ACM-05, D-ACM-08, D-ACM-10 |
| FR-ACM-05 | §4.5, §5.4, §8.4 | D-ACM-06, D-ACM-10 |
| FR-ACM-06 | §4.6, §5.4, §8.5 | D-ACM-06, D-ACM-08 |
| FR-ACM-07 | §10 | D-ACM-15 |
| FR-ACM-08 | §5, §9 | D-ACM-07, D-ACM-08, D-ACM-10 |
| FR-ACM-09 | §11 | D-ACM-09, D-ACM-10 |
| FR-ACM-10 | §4.1, §5.1, §6.2 | D-ACM-06, D-ACM-12 |
| NFR-ACM-01 | §1, §2, §14 | D-ACM-03, D-ACM-04, D-ACM-14 |
| NFR-ACM-02 | §4.1, §5, §11 | D-ACM-02, D-ACM-07 |
| NFR-ACM-03 | §3, §9.1 | D-ACM-01, D-ACM-13 |
| NFR-ACM-04 | §10, §15 | D-ACM-15 |
| NFR-ACM-05 | §4, §6, §14 | D-ACM-04, D-ACM-09, D-ACM-11 |
| NFR-ACM-06 | §1, §2 | D-ACM-04, D-ACM-14, D-ACM-17 |
| NFR-ACM-07 | §3.3, §13 | D-ACM-06, D-ACM-16 |

## 13. Decisiones de diseño

| ID | Estado | Decisión | Alternativas descartadas | Consecuencia | Requisitos |
|---|---|---|---|---|---|
| D-ACM-01 | aprobada | una base SQLite por proyecto en `.agent-memory/memory.db` | base global o una base por sesión | aislamiento; sin memoria entre proyectos | FR-ACM-01, NFR-ACM-03 |
| D-ACM-02 | aprobada | PK UUIDv7 textual y no nula en cada fila | UUIDv4 aleatorio; entero autoincremental | orden temporal y rutas estables; el productor genera el UUID | NFR-ACM-02 |
| D-ACM-03 | sustituida (ADR-001) | el producto se compone sobre SQLite con un binario Go; no hay motor externo | servidor MCP, CLI de memoria, daemon | acceso directo con las mismas garantías | NFR-ACM-01 |
| D-ACM-04 | sustituida (ADR-001) | base SQLite abierta directamente con `modernc.org/sqlite` | CLI DB-AI, servicio intermedio | compatibilidad fijada por esquema y pruebas | NFR-ACM-01, NFR-ACM-05, NFR-ACM-06 |
| D-ACM-05 | propuesta | las decisiones son `observations` con `kind = 'decision'` | tabla `decisions` separada | una búsqueda y un ciclo de vida; columnas de decisión compartidas | FR-ACM-03, FR-ACM-04 |
| D-ACM-06 | propuesta | tablas `meta`, `sessions`, `observations`, `checkpoints`, `preferences` | una tabla única para todo; tablas por tipo | modelo pequeño y consultable; recuperación por tabla | FR-ACM-02, FR-ACM-03, FR-ACM-04, FR-ACM-05, FR-ACM-06, FR-ACM-08, FR-ACM-10, NFR-ACM-07 |
| D-ACM-07 | propuesta | `content_hash` calculado por el productor y `UNIQUE` en el esquema | triggers de hash; deduplicación semántica | dedup exacta determinista; variantes manuales | FR-ACM-03, FR-ACM-08, NFR-ACM-02 |
| D-ACM-08 | propuesta | estados `active`, `superseded`, `obsolete`, `needs_review` y `review_after` | borrado lógico por fecha; bandera `deleted` | ciclo de vida explícito; la historia no se borra | FR-ACM-04, FR-ACM-06, FR-ACM-08 |
| D-ACM-09 | propuesta | sin triggers; hash, promoción y revisión son convenciones verificadas | triggers de escritura; capa de aplicación | el esquema no necesita triggers; las invariantes se verifican después | FR-ACM-09, NFR-ACM-05 |
| D-ACM-10 | aprobada (PO, 2026-11-28) | sustitución atómica en un lote; índice único parcial para decisiones y la anterior a `superseded` antes de insertar | índice parcial sobre “activo” para todas las tablas; dos transacciones | el lote funciona con el almacén; la primera captura concurrente queda cerrada en decisiones y se reconcilia en checkpoints y preferencias | FR-ACM-04, FR-ACM-05, FR-ACM-08, FR-ACM-09 |
| D-ACM-11 | propuesta | operaciones de almacén `find`/`touch`/`write`/`batch`; sin `cp`, `mv`, `rm` ni DDL | escritura directa sin capa; operaciones de fichero | evita borrado y renombrado accidentales; el fichero no es seguridad | FR-ACM-01, NFR-ACM-05 |
| D-ACM-12 | propuesta | sesiones escribibles al abrir y cerrar; lectura durante el trabajo | prohibir `write` en sesiones; escritura por columna | el cierre es posible; la disciplina temporal es convención | FR-ACM-02, FR-ACM-10 |
| D-ACM-13 | aprobada | no se almacenan conversaciones completas; solo conocimiento consolidado | registro bruto de sesión; prompts completos | privacidad y contexto; se pierde detalle no consolidado | NFR-ACM-03 |
| D-ACM-14 | aprobada | sin embeddings, MCP, CLI nueva ni dependencia LLM | búsqueda vectorial; servidor de memoria | composición mínima; recall limitado a filtros y texto | NFR-ACM-01, NFR-ACM-06 |
| D-ACM-15 | propuesta | recuperación con UUIDv7, filtros, límites y divulgación progresiva | export completo; ranking semántico | contexto acotado; recencia por UUID mayor | FR-ACM-07, NFR-ACM-04 |
| D-ACM-16 | propuesta | DDL y `schema_version` fuera del CLI; migraciones manuales revisadas | DDL en ejecución; migrador automático | bootstrap explícito; evolución controlada | NFR-ACM-07 |
| D-ACM-17 | propuesta | local-first, sin red; copia de seguridad del operador | sincronización nube; backup automático | privacidad y portabilidad; la copia no es automática | NFR-ACM-06 |

Notas de las decisiones con más matiz:

- **D-ACM-05.** Una tabla `decisions` separada daría columnas más limpidas, pero multiplicaría la búsqueda (una pasada por tabla), la deduplicación y el ciclo de vida. Engram usa observaciones con tipos; ACM adopta esa forma sin copiar su implementación. Las decisiones conservan `rationale`, `alternatives` y `consequences` y un `CHECK` que exige tema y motivo.
- **D-ACM-09 y D-ACM-10.** Los triggers siguen descartados: la integridad se obtiene con restricciones del esquema. Los índices únicos parciales, en cambio, se adoptaron para decisiones el 2026-11-28: uno sobre “activo” evaluaba la inserción de la fila nueva antes de que el lote sustituyera la anterior y rompía la transacción; el lote de decisiones ahora escribe la anterior como `superseded` antes de insertar, de modo que el índice nunca ve dos activas. El mismo índice cierra la carrera de primera captura de un tema. Checkpoints y preferencias conservan el orden insert-first y la verificación posterior porque no tienen índice parcial.
- **D-ACM-12.** La política por prefijo no distingue “después de abrir”. Se permite escribir en sesiones para poder cerrarlas; la skill limita los campos y el momento. La alternativa de prohibir `write` dejaría sesiones abiertas para siempre.

## 14. Histórico: carencias de DB-AI que motivaron la emancipación

**Marcado como histórico (2026-11-27).** Las carencias C-ACM-01 a C-ACM-08 se
detectaron cuando ACM se componía sobre la CLI DB-AI v0.2.0. Con el acceso
directo a SQLite ya no hay contrato externo que cubrir: la versión la imprime
`acm --version`, el DDL lo aplica `init.sh`, y la búsqueda, el orden, el límite y
las restricciones son responsabilidad del módulo Go y de su esquema. El
contenido se conserva como historia de la decisión; no describe el producto
vigente ni se implementa aquí.

### C-ACM-01 — Sin comando ni flag de versión

**Evidencia observada:** `db-ai version` devuelve `E_USAGE` con `unknown command "version"` y código de salida 2; `db-ai --version` devuelve `E_USAGE` con `unknown flag "--version"` y código de salida 2. El contrato CLI de DESIGN de db-ai §3 no define ninguno de los dos.

**Impacto en ACM:** no se puede confirmar en tiempo de ejecución que el binario instalado es v0.2.0. La versión se fija por contrato y despliegue, y `schema_version` cubre el esquema, no la CLI.

**Propuesta:** añadir `version` o `--version` a db-ai, o incluir la versión en `mounts`/`meta` de una operación existente. Es una propuesta de evolución, no una ampliación de ACM.

**Estado (2026-11-19):** aprobada por el PO e implementada en el árbol como `db-ai version`, que emite `{version, commit, state}` con el sobre JSON estándar; el contrato está en DESIGN de db-ai §3. **Actualización (2026-11-20):** cometida y publicada con la v0.3.0 (commit `9f1bcfd`); el binario de la release responde `version` con el sobre estándar, y `commit` queda `unknown` en builds sin `ldflags`.

### C-ACM-02 — Sin búsqueda difusa, FTS ni ranking

**Evidencia:** DESIGN de db-ai §7 define `grep` como subcadena literal sensible a mayúsculas, sin FTS automático; la skill local `db-ai` (`references/comandos.md`, filtros) confirma que no hay expresiones regulares ni ranking. No hay embeddings ni base vectorial en el MVP.

**Impacto en ACM:** el recall depende de términos exactos y del orden de las filas; los duplicados semánticos no se detectan solos. La recuperación usa filtros, `topic_key` y revisión manual.

**Propuesta:** un modo de búsqueda FTS5 o trigramas de solo lectura, o una operación de búsqueda con ranking, fuera del alcance de ACM.

**Estado (2026-11-20):** aplazada por el PO. La recuperación actual con filtros, `topic_key` y revisión manual es adecuada; se retomará cuando el recall observado en uso real justifique FTS o ranking. Sin fecha prevista.

### C-ACM-03 — Sin proyección, orden descendente ni recuento en la CLI

**Evidencia:** `db-ai find --help` y `db-ai export --help` exponen `--where`, `--limit`, `--cursor` y `--format`, pero no campos, orden ni recuento; DESIGN de db-ai §3 no los incluye, aunque el tipo `Query` de §6 tiene `Projection` y `Order`. `find` ordena por PK ascendente; no hay `--order` descendente.

**Impacto en ACM:** `find` devuelve filas completas, lo que consume contexto; la recencia se calcula con el UUIDv7 mayor de una ventana acotada; no hay conteos baratos. El DESIGN compensa con límites y topes de texto.

**Propuesta:** `--fields`, `--order`/`--sort` y `--count` (o un `stat` con recuento), manteniendo el orden determinista y los límites. Fuera de ACM.

**Estado (2026-11-20):** aceptada por el PO para una evolución futura de db-ai. Motivo: es la propuesta de mayor rentabilidad —ahorro de contexto en `find` y recencia más barata— con riesgo bajo, pues respeta el orden determinista y los límites existentes. Implementación pendiente como trabajo nuevo después de cerrar la épica tk-20. **Actualización (2026-11-20):** implementada y publicada en db-ai 0.4.0 como `find --order "col:asc|desc"` (desempate por PK, `NULLS LAST`, cursor ligado), `find`/`cat --fields` (proyección en render con el ETag intacto y la PK siempre emitida) y `--count` en `find` y `grep`.

### C-ACM-04 — Sin upsert ni inserción condicional

**Evidencia:** `touch` es INSERT y una clave única duplicada devuelve `E_CONSTRAINT` (DESIGN de db-ai §8; observado en §15). No hay `touch --if-absent` ni `upsert`.

**Impacto en ACM:** una repetición exacta requiere invocaciones adicionales: `touch` falla, la skill busca por hash y actualiza metadatos con `write`, y verifica. Es determinista, pero cuesta más que una inserción condicional.

**Propuesta:** una semántica de inserción condicional o de upsert por clave única, con resultado explícito de “creado” o “existente”. Fuera de ACM.

**Estado (2026-11-20):** aceptada por el PO para una evolución futura de db-ai. Motivo: el ACM compensa hoy la idempotencia con `touch` + búsqueda por hash + `write` + verificación, determinista pero costoso; el resultado explícito de “creado” o “existente” simplifica el flujo sin ambigüedad. Implementación pendiente como trabajo nuevo después de cerrar la épica tk-20. **Actualización (2026-11-20):** implementada y publicada en db-ai 0.4.0 como `upsert TABLA --data '{...}' [--if-match ETAG] [--dry-run]`, con resultado `{"result":"created"|"updated","applied":bool,"path","etag"}`; actualizar sin `--if-match` es `E_USAGE` y un ETag obsoleto es `E_CONFLICT`.

### C-ACM-05 — Sin vistas ni búsqueda entre tablas

**Evidencia:** DESIGN de db-ai §5 excluye vistas del MVP (decisión D-20); `find` y `grep` reciben una ruta de tabla, no una raíz con varias tablas (skill local `db-ai`, `references/comandos.md`).

**Impacto en ACM:** recuperar conocimiento exige consultar `observations`, `checkpoints` y `preferences` por separado; no hay una superficie única de solo lectura. Por eso las decisiones viven con las observaciones.

**Propuesta:** vistas de solo lectura o una operación de búsqueda a nivel de alias; exigiría revisar la exclusión D-20 y un ADR propio. Fuera de ACM.

**Estado (2026-11-20):** aplazada por el PO. Motivo: entra en conflicto con una decisión de diseño aprobada (D-20) y exige un ADR propio; el coste de consulta por tabla no ha demostrado ser un problema en la práctica actual del ACM. Sin fecha prevista.

### C-ACM-06 — Vocabulario de `ops` de la política no enumerado por completo

**Evidencia:** DESIGN de db-ai §9 muestra operaciones de lectura y el ejemplo `["write"]`, pero no enumera el conjunto completo de operaciones mutantes. La implementación acepta nombres de comando (`touch`, `write`, `cp`, `mv`, `rm`) y comprueba cada elemento de un lote con su propia operación; la skill local `db-ai` describe la política por `ops` y `prefix` sin listar el vocabulario completo.

**Impacto en ACM:** un operador puede escribir una política incompleta o creer que `batch` necesita una operación propia. La política de §6 se apoya en el comportamiento observado, no en una lista contractual.

**Propuesta:** documentar en DESIGN de db-ai §9 el vocabulario completo de `ops`, incluida la comprobación por elemento del lote. Es una corrección documental, no una capacidad nueva.

**Estado (2026-11-20):** aceptada por el PO. Motivo: es documentación pura, el coste es mínimo y hoy un operador puede escribir una política incompleta por no tener el vocabulario contractual. Implementación pendiente como corrección en DESIGN de db-ai después de cerrar la épica tk-20. **Actualización (2026-11-20):** corrección documental aplicada en DESIGN de db-ai §9 con la versión 0.4.0.

### C-ACM-07 — Sin DDL ni creación de esquema

**Evidencia:** PRD de db-ai §2 y §8 excluyen crear tablas mediante la CLI; la skill local `db-ai` lo repite. db-ai monta una base existente y no altera el esquema.

**Impacto en ACM:** el bootstrap es una dependencia del operador: `.agent-memory/` y el DDL se crean fuera de db-ai. No hay una operación de ACM que inicialice la base sola.

**Propuesta:** ninguna sobre db-ai; el bootstrap de ACM se documenta en §3.3 y está implementado en `init.sh`. Si se quisiera una inicialización integrada, sería una herramienta de despliegue, no una ampliación del núcleo.

**Estado (2026-11-20):** rechazada por el PO. Motivo: es diseño deliberado del MVP —db-ai monta una base existente y no altera el esquema—, no una carencia; el bootstrap externo de ACM (`init.sh`) cubre la necesidad.

### C-ACM-08 — `describe` no expone las expresiones `CHECK`

**Evidencia:** DESIGN de db-ai §5 anuncia detección de restricciones, pero la salida observada de `describe` incluye columnas, PK, índices, claves foráneas, referencias entrantes, triggers, capacidades y limitaciones, y no incluye las expresiones `CHECK`. El contrato también declara que db-ai no analiza expresiones de restricciones mediante heurísticas inseguras.

**Impacto en ACM:** el agente descubre las reglas de decisión, sustitución y no-vacío por `E_CONSTRAINT` o por la skill, no por `describe`. La documentación del esquema debe ser explícita para que el error no sea la primera fuente.

**Propuesta:** exponer en `describe` un resumen seguro y acotado de las restricciones `CHECK`, o publicar el DDL como referencia junto al montaje. Fuera de ACM.

**Estado (2026-11-20):** aplazada por el PO. Motivo: parsear o resumir `CHECK` con seguridad es delicado por contrato, y la alternativa barata (publicar el DDL como referencia) merece decidirse junto con la evolución del contrato de `describe`. La skill documenta mientras tanto el esquema, y el `E_CONSTRAINT` sigue siendo la señal de ejecución. Sin fecha prevista.

## 15. Verificación

Las comprobaciones siguientes se ejecutaron sobre una base SQLite temporal fuera del repositorio, sin tocar la memoria real del proyecto ni el repositorio.

### 15.1 Esquema

| Comprobación | Resultado observado |
|---|---|
| Aplicar el DDL de §4.8 | `sqlite3` termina con código 0 |
| Listar tablas | aparecen `checkpoints`, `meta`, `observations`, `preferences`, `sessions` y, si la base incluye la tabla aditiva, `observation_confidence_history` |
| `PRAGMA foreign_key_check` | no devuelve filas; código 0 |
| `UNIQUE(content_hash)` con una segunda inserción | falla con `UNIQUE constraint failed`; código 19 de SQLite |
| FK con `session_id` inexistente | falla con `FOREIGN KEY constraint failed`; código 19 de SQLite |
| `superseded` sin `superseded_by` | falla con `CHECK constraint failed`; código 19 de SQLite |

### 15.2 Integración con el almacén directo

| Comprobación | Resultado observado |
|---|---|
| Abrir una base inexistente | `E_NOT_FOUND`; no crea una base vacía |
| `find` de decisiones activas | devuelve filas con UUIDv7 y orden por PK |
| `recall` por término | devuelve coincidencias con `relaxed` cuando procede |
| `touch` de una observación | crea la fila; el ETag se calcula al leerla |
| `write` de estado con `if_match` | actualiza o devuelve `E_CONFLICT` si el ETag cambió |
| `batch` de sustitución | inserta la nueva, marca la anterior y deja una sola activa |
| `write` sin `if_match` | `E_USAGE`; no hay escritura ciega |
| `touch` en `meta` | ninguna operación pública; metadatos de solo lectura |
| Observación con `content_hash` repetido | `E_CONSTRAINT`; no crea segunda fila |
| Observación con sesión inexistente | `E_NOT_FOUND`; no crea fila huérfana |
| Decisión sin `rationale` | `E_CONSTRAINT`; no crea la fila |
| Cierre con otra escritura fallida en el lote | rollback total; la sesión sigue abierta |

La comprobación confirma la regla de §4.1: con `id TEXT NOT NULL PRIMARY KEY`, la clave es única y no nula, y el `CHECK` de decisión exige tema y motivo.

### 15.3 Límites de esta verificación

- ACM está implementado en el árbol (`init.sh`, `go/` y escenarios) y se ejecutó. Las pruebas de esta sección miden el esquema y el almacén directo, no el cumplimiento espontáneo de cada convención de la skill.
- `acm --version` imprime la versión del módulo y el commit; sin `ldflags`, `commit` es `dev`.
- El rendimiento y el contexto se midieron sobre un fixture determinista de 10 240 observaciones y hardware declarado en [evidence-benchmark.md](../scenarios/evidence/evidence-benchmark.md): M-ACM-01, M-ACM-02 y M-ACM-04 se superan; M-ACM-03 se supera con `session_id` conocido y falla en frío por el guion sin sesión. Son mediciones históricas sobre DB-AI; la re-medición sobre el binario Go ([evidence-benchmark-binary.md](../scenarios/evidence/evidence-benchmark-binary.md)) supera los cuatro objetivos con sesión conocida: 1 invocación, p95 29,86 ms, 973 tokens y 2 invocaciones por captura. M-ACM-05 se probó con dos agentes reales ([evidence-agents.md](../scenarios/evidence/evidence-agents.md)): 5 de 5 por evaluador delegado, ratificada por el PO el 2026-11-28. No es una prueba de producción.
- No se probó `E_COMMIT_UNKNOWN` de forma provocada; el protocolo de §11 sigue el contrato y la suite cubre el camino con un commit simulado.
- La primera captura simultánea de dos decisiones activas del mismo tema no se provocó con dos procesos; la garantía es del índice `ux_observations_active_decision` y la suite comprueba el rechazo de la segunda inserción. La carrera equivalente en checkpoints y preferencias sigue siendo razonamiento sobre ETag y transacción (§5.4).

## 16. Riesgos y límites del diseño

| Riesgo o límite | Efecto | Mitigación |
|---|---|---|
| `recall` sin ranking | recall y latencia dependen del volumen | filtros selectivos, límites, topes de texto |
| `find` devuelve la fila completa | contexto inflado | límites cortos y cuerpos acotados |
| Primera captura concurrente de un tema | dos decisiones activas | cerrada por `ux_observations_active_decision`; §5.4 |
| Primera captura concurrente de una sesión o clave | dos checkpoints o preferencias activas | verificación posterior y reconciliación; §5.4 |
| Reutilización exacta tras una sustitución | el `UNIQUE(content_hash)` impide una fila nueva idéntica | documentar la revalidación sobre la fila existente o capturar una variante con contexto nuevo; §5.3 y §9.2 |
| Convenciones no ejecutables | memoria inconsistente si el agente las ignora | checklist de la skill y verificación posterior; ACM-04/05 |
| El fichero no es seguridad | acceso directo lo salta | permisos del sistema operativo; límite declarado |
| Evolución del esquema | filas incompatibles | `schema_version`, migración aditiva revisada y copia previa |
| Reloj y UUIDv7 | recencia incorrecta por desfase | UTC, UUIDv7 monótono y ventanas acotadas |
| Bootstrap y copia | base perdida si no se copia | runbook del operador; fuera de Git por defecto, o versionada según decida el anfitrión |
| Dependencia del controlador SQLite | un cambio de `modernc.org/sqlite` altera el comportamiento | versión fijada en `go.mod`; suite de pruebas antes de subir |
| Versión desplegada | el binario instalado puede ser anterior | `acm --version` con el commit; release con autorización del PO |

## 17. Implementación ejecutable en Go (reemplaza al adaptador Python)

**Estado:** aprobada por el PO el 2026-11-27 · **Ámbito:** `go/`.

El adaptador Python `tools/acm.py` queda **reemplazado por** un binario Go
independiente desde el 2026-11-27 y se retiró del árbol ese mismo día. `tools/content-hash.py`
sigue siendo la implementación normativa de §5.2 y la fuente de los goldens de `content_hash`.
Esta sección describe la implementación vigente; no reescribe el modelo de datos,
las convenciones ni los flujos de §1–§16.

### 17.1 Composición

| Pieza | Responsabilidad | No aporta |
|---|---|---|
| `go/cmd/acm` | cableado de la CLI, parseo de `start`, lectura de `stdin` y mapeo de resultado a código de salida | reglas de memoria |
| `go/internal/aifops` | las trece operaciones AIF 0.2 y la clasificación de errores del núcleo | persistencia |
| `go/internal/memory` | sesiones, observaciones, checkpoints, preferencias, continuidad, recall, `content_hash`, UUIDv7 y acceso SQLite directo | presentación |
| biblioteca AIF 0.2 | envelope, discovery, validación de campos y `Response` determinista | semántica de memoria |
| `modernc.org/sqlite` | controlador SQLite en Go puro; conexión `rw`, `BEGIN IMMEDIATE` y `busy_timeout` | esquema y reglas de ACM |

La apertura valida que el fichero exista, fija `_txlock=immediate`, `busy_timeout(5000)`
y `foreign_keys(1)`, y usa `mode=rw` para no crear bases vacías. Las dependencias
de terceros del módulo son la biblioteca AIF, `modernc.org/sqlite` y
`golang.org/x/text` (NFC y casefold).

### 17.2 Superficie pública

- `acm start [--goal G] [--session S]`: Markdown de continuidad con las mismas
  secciones y el mismo formato que el adaptador Python.
- `acm aif`: una petición AIF 0.2 por `stdin`, un objeto JSON por `stdout`.
  Discovery más trece operaciones: `decision`, `learning`, `discovery`, `bugfix`,
  `pattern`, `architecture`, `preference`, `recall`, `checkpoint`, `close`,
  `inspect`, `correct` y `deactivate`. La sesión es un miembro opcional de
  `input`; si falta, se usa `OPENCODE_SESSION_ID`.
- `inspect` es de solo lectura y no abre sesión: lista sesiones por estado y las
  consulta por identificador, lista y consulta recuerdos, decisiones,
  preferencias y checkpoints, inspecciona el historial de checkpoints de una
  sesión y consulta `confidence_history` por `id` de observación. Sus recursos y
  filtros son un conjunto cerrado; no hay consulta SQL ni CRUD genérico. Los
  listados se paginan con `limit` (20 por defecto, 200 máximo), el cursor `after`
  y la señal `next`; el orden por recencia y `id` se conserva.
- `correct` distingue dos casos. Un cambio **solo de `confidence`** actualiza la
  fila en sitio y añade el cambio a `observation_confidence_history` en el mismo
  lote, sin copia y sin alterar el `content_hash`; exige que la tabla exista. Un
  cambio de contenido inserta la copia corregida y marca la anterior como
  `superseded` con su enlace en el mismo lote; la copia conserva la sesión, el
  agente y la fuente de la fila corregida, de modo que la administración no crea
  sesiones artificiales ni falsea la procedencia. `deactivate` cambia el estado a
  `obsolete` sin borrar la fila. Re-registrar el contenido exacto de un recuerdo
  o una preferencia retirados devuelve `denied` en vez de una consolidación sin
  fila activa.
- `acm doctor [--json]`: diagnóstico de solo lectura de la base del proyecto.
  Abre `memory.db` con `mode=ro` y `query_only`, ejecuta `PRAGMA quick_check`,
  comprueba tablas, columnas, `schema_version` del esquema v1, las relaciones
  foráneas esperadas y las columnas `UNIQUE(content_hash)`; después cuenta
  entidades y lista las sesiones abiertas. `observation_confidence_history` es
  aditiva: su ausencia no invalida la base, y una base v1 sigue operando. No crea,
  repara ni migra: una base ausente, ilegible o incompatible se informa como
  incidencia. Una sesión abierta no es una incidencia. Sale con `0` sin
  incidencias, `4` con incidencias y `2` por uso incorrecto; `--json` devuelve
  `{"ok":true,"command":"doctor","data":…}` y las incidencias son datos.
- `acm --version`.

No existen `submit`, `remember`, `search`, formularios ni marcadores: la capa de
formularios de AIF la sirve la biblioteca y la validación se expresa en los
campos de cada `Operation` (obligatoriedad, tipo, conjunto cerrado y reglas del
dominio). El perfil CLI es el de AIF 0.2: `0` executed/discovery, `2`
input_needed/invalid, `3` unknown_operation/unsupported_version/malformed_request,
`4` denied y `1` failed. `start` conserva además los códigos del adaptador
anterior para sus errores (`E_USAGE` 2, `E_NOT_FOUND` 3, `E_CONSTRAINT` 6,
`E_INTERNAL` 9, `E_COMMIT_UNKNOWN` 10, etc.).

### 17.3 Garantía → guarda

| Garantía de §5 y §11 | Guarda en el binario | Prueba |
|---|---|---|
| Hash canónico idéntico al de las bases existentes | `memory.ContentHash`: NFC, whitespace de Python (`\x1c-\x1f` incluidos), array compacto, sin escapado HTML ni de U+2028/2029, SHA-256 | `TestContentHashGoldens` (13 fixtures generados con `content-hash.py`) |
| Deduplicación exacta | `RecordObservation` busca por `content_hash` antes de insertar; un `E_CONSTRAINT` por carrera se resuelve consolidando | `TestObservationDedupAndConsolidation` |
| Consolidación con ETag | `consolidate` relee y reintenta como máximo 3 veces solo con `E_CONFLICT` | `TestObservationDedupAndConsolidation` |
| Sin pérdida por carrera de preferencia | `SetPreference` arbitra por `UNIQUE(content_hash)` y devuelve `existing` | `TestPreferenceSupersession` |
| Sustitución de preferencia | `touch` + `write` con `if_match` en un solo `batch` | `TestPreferenceSupersession` |
| Checkpoint que sustituye al activo | `checkpointBatch` + `batch` atómico; un duplicado exacto es `existing` | `TestCheckpointSupersessionAndClose` |
| Cierre con checkpoint final | `CloseSession`: checkpoint y cierre de sesión en el mismo `batch` | `TestCheckpointSupersessionAndClose` |
| Estados de sesión | `OpenSession` exige `open`; una sesión cerrada sigue vinculando recuerdos como procedencia, pero `close` y `checkpoint` responden `denied` y `start` responde `E_CONSTRAINT` | `TestCheckpointSupersessionAndClose`, `TestRecordingAfterCloseIsAllowed` |
| Rollback de lote | el `batch` abre una transacción `BEGIN IMMEDIATE`; un fallo no deja la primera escritura | `TestBatchRollback` |
| `E_COMMIT_UNKNOWN` sin reintento | el error de `batch` se propaga como `failed` con su código; no hay bucle de reintento alrededor | `TestCommitUnknownIsNotRetried` |
| Búsqueda con casefold | `foldText`: casefold de `x/text`, NFD y sin marcas combinantes; relajación por términos significativos | `TestRecallFoldingAndRelaxation` |
| UUIDv7 ordenable | `newID`: 48 bits de milisegundos, versión 7, variante 10 y 62 bits aleatorios | `TestUUIDv7Shape` |
| Continuidad idéntica | `Start`, `Continuity` y `checkpointMarkdown` producen el Markdown compacto documentado en el README | `TestStartOpensAndRestores`, `TestStartMarkdown` |
| Consulta administrativa sin sesión | `inspect` lee con `find` y nunca resuelve `OPENCODE_SESSION_ID`; sus recursos y filtros son un conjunto cerrado | `TestAdminInspectSessions`, `TestInspectAndRegularizePriorSessions` |
| Listados recorribles | `inspect` lee una página con `limit+1`, ordena por recencia e `id` y devuelve `next`; `after` repite la página siguiente con el mismo orden | `TestAdminPaginationOver200`, `TestInspectPaginationOverAIF` |
| Corrección de contenido | `ReplaceObservation` y `ReplaceDecision` hacen `write` de la anterior a `superseded` y `touch` de la copia en un solo `batch`; la copia conserva sesión, agente y fuente | `TestAdminReplaceObservation`, `TestAdminReplaceDecision`, `TestAdminCorrectionPreservesProvenance` |
| Una decisión activa por tema | índice único parcial `ux_observations_active_decision`; crear sobre un tema ocupado devuelve `E_CONSTRAINT`; el lote de sustitución escribe la anterior antes de insertar; una inserción directa por SQL también se rechaza | `TestDecisionOneActivePerTopic`, `TestSchemaRejectsDuplicateActiveDecision` |
| Corte de `recall` declarado | lee 1 001 filas; con más de 1 000 activas devuelve `truncated:true` y el `message` que pide afinar la consulta | `TestRecallTruncated` |
| Corrección solo de certeza | `correctConfidence` escribe `confidence` y hace `touch` de `observation_confidence_history` en un solo `batch`; el `id` y el `content_hash` no cambian | `TestAdminCorrectConfidenceChange`, `TestAdminConfidenceRollback` |
| Procedencia del corrector y del original | el historial guarda al corrector (`agent_id`, `source`, `session_id` nulo) y el origen del recuerdo (`origin_agent_id`, `origin_source`, `origin_session_id`) | `TestAdminConfidenceProvenance` |
| Historial ausente en v1 | una base sin `observation_confidence_history` opera; `inspect confidence_history` lo declara y un cambio solo de certeza devuelve `E_CONSTRAINT` con `--migrate` | `TestAdminConfidenceMigrationV1` |
| Migración manual y explícita | `init.sh --migrate` valida versión 1, integridad y claves foráneas antes de crear o reconstruir la tabla y de crear el índice de decisión; rechaza una base con temas duplicados y es idempotente; no toca una base corrupta o de versión desconocida | `TestInitMigrateRebuildsOldProvenance`, `TestInitMigrateRejectsMalformedHistory`, `TestInitMigrateRejectsForeignKeyError`, `TestInitMigrateCorruptKeepsFile`, `TestInitMigrateRejectsUnknownVersion`, `TestInitMigrateRejectsDuplicateDecisions` |
| Desactivación sin borrado | `deactivateRow` cambia `status` a `obsolete` con ETag; no hay `DELETE` y una fila `superseded` se rechaza | `TestAdminDeactivate` |
| Re-registro de contenido retirado | `consolidate` y `SetPreference` responden `E_CONSTRAINT` si el hash coincide con una fila `obsolete` o `superseded`, en vez de consolidar sin fila activa | `TestAdminRetiredContentIsNotReactivated` |
| Decisiones sin fugas de tipo | `GetDecision` verifica `kind = 'decision'`; un recuerdo consultado como decisión es `E_NOT_FOUND` | `TestAdminDecisionKind` |
| Regularización de sesiones previas | `inspect` localiza las sesiones abiertas y `close` las cierra con su `session` explícita, sin sesión artificial ni SQLite | `TestInspectAndRegularizePriorSessions` |
| Diagnóstico sin escritura | `Doctor` abre con `mode=ro` y `query_only`; `quick_check` y `foreign_key_check`; una base ausente no se crea y una corrupta no se modifica | `TestDoctorHealthyReport`, `TestDoctorMissingDatabaseDoesNotCreate`, `TestDoctorCorruptDatabaseIsReportedAndPreserved` |
| Diagnóstico de FK y unicidad | `Doctor` verifica las relaciones foráneas esperadas y `UNIQUE(content_hash)` de observaciones, checkpoints y preferencias; el historial de certeza no es obligatorio | `TestDoctorDetectsMissingForeignKeys`, `TestDoctorDetectsMissingContentHashUnique` |
| Incidencias como datos | `acm doctor` mantiene `ok:true`, separa las sesiones abiertas del informe y reserva el código de salida para el veredicto (`0` sano, `4` con incidencias, `2` uso) | `TestDoctorHealthy`, `TestDoctorUsage`, `TestDoctorIncompatibleSchema` |

### 17.4 Límites declarados

- `recall` mantiene el corte de 1 000 observaciones activas, declara el corte con
  `"truncated":true` y un `message` que pide afinar la consulta, y no pagina; no se
  añaden embeddings ni ranking.
- La administración no expone SQL ni CRUD genérico: `inspect` acepta un conjunto
  cerrado de recursos y filtros, y sus listados se recorren con `limit` (20 por
  defecto, 200 máximo), `after` y `next`. No hay borrado: una fila desactivada o
  sustituida conserva su contenido y su enlace.
- `doctor` diagnostica, no repara ni migra: una base incompatible o corrupta
  queda como está y el informe lo declara. La reparación es una intervención
  manual autorizada.
- `init.sh --migrate` es la única vía de migración del historial de certeza y del
  índice de decisión y se ejecuta a mano: exige versión 1, integridad y claves
  foráneas correctas antes de crear o reconstruir la tabla y de crear el índice,
  y rechaza una base con temas que ya tienen más de una decisión activa. No se
  ejecuta sola y no toca las demás tablas. Una base v1 sin migrar sigue operando,
  salvo la corrección que cambia solo `confidence` y la garantía de una sola
  decisión activa por tema, que sin el índice queda en el protocolo de §5.4.
- El perfil AIF es un contrato publicado: este módulo solo aporta las
  `Operation`s y el perfil CLI; no duplica ni reinterpreta la especificación
  canónica de AIF.
- La sustitución del ejecutable instalado globalmente y la aprobación del cierre
  de la tarea no forman parte de esta implementación: las decide el PO.
- La verificación provocada de `E_COMMIT_UNKNOWN` que §15.3 declaraba pendiente
  queda cubierta por el binario con un commit simulado que devuelve ese código
  (`commit` es una costura de prueba; no hay reintento alrededor).
