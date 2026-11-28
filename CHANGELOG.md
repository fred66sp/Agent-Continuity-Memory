# Changelog

Todos los cambios notables de este proyecto se documentan en este fichero.

El formato está basado en [Keep a Changelog](https://keepachangelog.com/es-ES/1.1.0/),
y este proyecto se adhiere al [Versionado Semántico](https://semver.org/lang/es/).

## [No publicado]

### Preparado para 0.2.0

Sin fecha de publicación: la versión y su instalación quedan sujetas a la
autorización del PO.

#### Añadido

- `acm doctor [--json]`: diagnóstico de solo lectura de
  `<ACM_HOME o directorio actual>/.agent-memory/memory.db` con `quick_check`,
  compatibilidad del esquema v1, `foreign_key_check`, recuentos de entidades y
  sesiones abiertas. No crea, repara ni migra; una sesión abierta no es una
  incidencia. Sale con `0` sin incidencias, `4` con incidencias y `2` por uso.
- Operaciones AIF de administración `inspect`, `correct` y `deactivate`, que no
  abren sesión: consultan sesiones, recuerdos, decisiones, preferencias y
  checkpoints; los cambios de contenido conservan la fila anterior como
  `superseded` y su procedencia; y las desactivaciones pasan a `obsolete` sin
  borrar.
- Historial transaccional de cambios de certeza, consultable con `inspect` y
  habilitado en bases v1 anteriores mediante `init.sh --migrate` explícito.
- Paginación de los listados con `limit` (20 por defecto, 200 máximo), `after` y
  `next`, con orden estable por recencia e identificador.
- Regularización de sesiones anteriores: `inspect` las localiza y `close` las
  cierra con su `session` explícita, sin crear sesiones artificiales ni acceder
  directamente a SQLite.
- Pruebas de `doctor`, de la administración, de la paginación, de la procedencia
  conservada y de la regularización de sesiones previas.
- `tests/benchmark-binary.py`: mide M-ACM-01 a M-ACM-04 invocando el binario Go
  como proceso real sobre el fixture de 10 240 observaciones, con el informe en
  `scenarios/evidence/evidence-benchmark-binary.md`. Con sesión conocida se
  superan los cuatro objetivos: 1 invocación, p95 29,86 ms, 973 tokens y 2
  invocaciones por captura con verificación 10/10.

#### Cambiado

- El discovery de AIF 0.2 incluye `inspect`,
  `correct` y `deactivate`.
- La versión del módulo pasa a `0.2.0`.

#### Corregido

- Conservar un recuerdo o una preferencia con la sesión ya cerrada deja de
  rebotar con `denied`: la sesión es procedencia y no permiso de escritura. Sin
  sesión registrada se mantiene el error, como fija el PRD.
- Re-registrar el contenido exacto de un recuerdo o una preferencia retirados
  devuelve `denied`/`E_CONSTRAINT` en vez de simular una consolidación sin fila
  activa.
- La prueba de sesión cerrada se alinea con la regla de procedencia:
  `TestRecordingAfterCloseIsAllowed` fija que un recuerdo posterior al `close`
  responde `executed`/`created` y queda vinculado a la sesión cerrada.
- La documentación retira la guardia `project_key` no implementada, corrige la
  identidad de sesión, la procedencia histórica de las métricas sobre DB-AI y
  las referencias a casos de suite inexistentes.
- M-ACM-05 queda ratificada por el PO el 2026-11-28; la fecha anterior
  (2026-11-20) era incorrecta.
- Crear una segunda decisión activa del mismo tema se rechaza con
  `E_CONSTRAINT`: el esquema incorpora el índice único parcial
  `ux_observations_active_decision` y la sustitución escribe la anterior como
  `superseded` antes de insertar la nueva.
- `recall` declara el corte de 1 000 observaciones activas con `"truncated":true`
  y un mensaje que pide afinar la consulta, en vez de truncar en silencio.
- El PRD alinea el identificador de sesión con el binario: es el nombre dado por
  `--session` o `OPENCODE_SESSION_ID`, no un UUIDv7.
- `init.sh --migrate` crea el índice de decisión y rechaza una base que ya tenga
  temas con más de una decisión activa.

## [0.1.0] - 2026-11-27

Primera versión del producto como proyecto independiente.

### Añadido

- Proyecto propio `Agent-Continuity-Memory` con tablero de tareas, memoria ACM y
  documentación de producto; el código pasa a ser un módulo Go independiente
  (`github.com/fred66sp/agent-continuity-memory`).
- Acceso directo a SQLite desde Go con `modernc.org/sqlite`: el binario abre el
  fichero en modo `rw`, serializa las escrituras con `BEGIN IMMEDIATE`, aplica
  `busy_timeout` de 5 s y activa las claves foráneas en cada conexión.
- Garantías reimplementadas en el módulo: ETag de contenido calculado sobre la
  fila, escritura condicionada por `if_match`, lote transaccional que revierte
  completo y clasificación de errores `E_*` (`E_CONSTRAINT`, `E_CONFLICT`,
  `E_COMMIT_UNKNOWN`, `E_BUSY`).
- `init.sh` publica la base nueva con un enlace atómico; dos ejecuciones en
  paralelo conservan la primera y un fallo no deja esquema parcial.
- `Makefile` con `build`, `test`, `check`, `bench` e `init`.
- ADR-001: persistencia SQLite directa sin DB-AI.

### Cambiado

- La instalación ya no exige la CLI DB-AI, su configuración ni un montaje por
  proyecto: basta Go para compilar y `sqlite3` para `init.sh`.
- El benchmark mide el guion de reanudación sobre SQLite directo, con el mismo
  fixture determinista y los mismos objetivos M-ACM-01 a M-ACM-04.
- La prosa de README, PRD y DESIGN describe la arquitectura vigente; las
  carencias de DB-AI se conservan en DESIGN §14 marcadas como históricas.

### Eliminado

- Dependencia de la CLI DB-AI v0.2.0, el alias `mem`, la política de rutas y el
  `flock` sobre `config.json` que solo servía para mezclar montajes.

### Histórico

- La implementación anterior vivió en `examples/agent-continuity` del
  repositorio `database-virtual-filesystem` y se componía sobre DB-AI. Su
  historial completo sigue en Git; este proyecto parte del árbol extraído y
  desacoplado, sin copiar bases de datos ni configuración de consumidores.
