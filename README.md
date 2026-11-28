# Agent Continuity Memory (ACM)

Memoria de continuidad para agentes IA que trabajan en un proyecto: sesiones,
decisiones, aprendizajes, hallazgos, correcciones, preferencias operativas y
checkpoints de reanudación en una base SQLite local por proyecto.

ACM no añade un motor de memoria, un servicio ni una dependencia LLM. Es un
binario Go de una sola pieza, [go/](go/), que lee y escribe el fichero SQLite
directamente con `modernc.org/sqlite` y aplica las garantías del esquema:
deduplicación por `content_hash`, control de concurrencia por ETag de contenido y
mutaciones agrupadas en una transacción `BEGIN IMMEDIATE`. Los requisitos están
en [docs/PRD.md](docs/PRD.md) y el contrato técnico, incluido el DDL canónico, en
[docs/DESIGN.md](docs/DESIGN.md). Las decisiones de arquitectura aprobadas viven
en [docs/decisions/](docs/decisions/). La documentación web navegable del
producto —índice, arquitectura y ciclo de continuidad— está en
[docs/web/index.html](docs/web/index.html).

ACM mantuvo hasta el 2026-11-27 un adaptador Python, `tools/acm.py`, que no forma
parte del historial de este repositorio: su historial vive en
database-virtual-filesystem (CHANGELOG, «Histórico»). Desde entonces el binario Go
es la única implementación de ACM y accede a SQLite directamente. La referencia
normativa del `content_hash` que produjo los goldens se conserva en
[tools/content-hash.py](tools/content-hash.py).

## Interfaz: `start`, `aif`, `doctor` y `--version`

El binario es un módulo Go independiente en [go/](go/): AIF 0.2 como biblioteca
nativa y SQLite como único almacén. Tiene tres comandos (`start`, `aif` y
`doctor`), la bandera `--version` y los alias `version` y `help`; ninguna otra
superficie: no hay formularios, ni `submit`, ni comandos convencionales.

```text
acm start [--goal G] [--session S]   abre o restaura la sesión y devuelve el contexto
acm aif                              sirve una petición AIF 0.2 por la entrada estándar
acm doctor [--json]                  diagnostica la memoria sin modificarla
acm --version                        muestra la versión
```

### `acm start`

Abre la sesión o la restaura y responde en Markdown compacto con lo que hay en la
base para retomar el trabajo: el objetivo, el checkpoint activo de la misma
sesión, la última sesión cerrada con su checkpoint, las decisiones vigentes, el
conocimiento reciente y las preferencias activas. Cada sección selecciona
recuerdos completos —nada cortado a mitad de frase— y omite identificadores,
sellos de tiempo y otros metadatos administrativos; cuando una sección tiene más
entradas que las cinco que caben, cierra con «_hay más_». Las secciones sin
contenido no aparecen. Una segunda invocación sobre la misma sesión responde
«Sesión restaurada.» y añade, si existe, «Estado de esta sesión».

```console
$ acm start
Sesión restaurada.
Objetivo: migrar el parser de fechas

## Sesión anterior

Cierre del ciclo anterior: parser de fechas con UTC verificado en-suite
Siguientes pasos: revisar el impacto en los consumidores del parser

## Decisiones vigentes

- **(decision) Las fechas se procesan en UTC** (parser-fechas): ...
```

`acm start` sobre una sesión ya cerrada no la reabre: falla con
`{"ok":false,"error":"E_CONSTRAINT",…}` y código de salida `6`; hay que usar otro
identificador. La identidad sale de `--session` o de `OPENCODE_SESSION_ID`.

### `acm aif`

Sirve el perfil CLI de AIF 0.2: lee **una** petición de `stdin`, escribe **un**
objeto JSON en `stdout` y deja los diagnósticos en `stderr`. Sin `operation`
responde el discovery; con `operation` sirve una de las operaciones de
memoria. La sesión es un miembro opcional de `input` (`session`); si falta, se
usa `OPENCODE_SESSION_ID`.

```console
$ acm aif <<'JSON'
{"aif":"0.2","operation":"learning","input":{"title":"El parser exige UTC","body":"Las fechas sin zona se interpretan como UTC; el test lo fija.","topic":"parser-fechas"}}
JSON
{"aif":"0.2","operation":"learning","result":"executed","outcome":{"result":"created","session":"ses-123"}}
```

Las trece operaciones son `decision`, `learning`, `discovery`, `bugfix`,
`pattern`, `architecture`, `preference`, `recall`, `checkpoint`, `close`,
`inspect`, `correct` y `deactivate`. Cada tipo de recuerdo tiene su operación,
así que el condicional de `decision` —tema y motivo obligatorios— vive en la
operación, no en un hook. Las operaciones originales de escritura devuelven
`result` y `session`, además de `checkpoint` y `ended_at` cuando aplican.

`inspect` es la consulta administrativa: lee sesiones por estado e
identificador, recuerdos, decisiones, preferencias, checkpoints (con su
historial por sesión) y el historial de certeza de un recuerdo
(`resource=confidence_history` con su `id`) sin abrir una sesión ACM. Los listados
se paginan con `limit` (20 por defecto, 200 máximo), `after` y el `next` de la
respuesta. `correct` tiene dos caminos: un cambio **solo de `confidence`**
actualiza la fila en sitio y añade el cambio al historial en la misma
transacción, sin copia; un cambio de contenido inserta la copia nueva y conserva
la anterior como `superseded`, con su misma sesión, agente y fuente.
`deactivate` desactiva un recuerdo o una preferencia, o revoca una decisión, sin
borrar la fila. Re-registrar el contenido exacto de un recuerdo o una preferencia
retirados se rechaza en vez de simular una consolidación. Una sesión anterior se
puede identificar con `inspect` y regularizar con `close`, siempre que se pase su
`session` explícita.

Una sesión previa se regulariza sin abrir otra sesión y sin SQL directo: `inspect`
la localiza y `close` la cierra con su identificador. La base de prueba queda con
las mismas sesiones, ahora cerradas.

```console
$ echo '{"aif":"0.2","operation":"inspect","input":{"resource":"sessions","status":"open"}}' | acm aif
{"aif":"0.2","operation":"inspect","result":"executed","outcome":{"resource":"sessions","count":1,"items":[{"id":"legacy-a", ...

$ echo '{"aif":"0.2","operation":"close","input":{"session":"legacy-a","summary":"cierre de una sesión anterior"}}' | acm aif
{"aif":"0.2","operation":"close","result":"executed","outcome":{"result":"closed","session":"legacy-a", ...
```

`echo '{"aif":"0.2"}' | acm aif` devuelve el discovery con las trece operaciones,
sin `result`. Los códigos de salida son los del perfil CLI de AIF: `0` para
`executed` y discovery, `2` para `input_needed` e `invalid`, `3` para
`unknown_operation`, `unsupported_version` y `malformed_request`, `4` para
`denied` y `1` para `failed`. Un `close` o un `checkpoint` sobre una sesión
cerrada produce `denied`; una sesión inexistente produce `failed` con
`E_NOT_FOUND` y código de salida `1`, no `invalid` sobre `session`.

La validación también es la de AIF: si falta un dato obligatorio del formulario,
la respuesta es `input_needed` con `missing`; si un valor no está en el conjunto
cerrado, es `invalid` con el motivo; en ambos casos no se escribe nada. Un fallo
del almacén conserva su código en el resultado: `E_CONSTRAINT` y `E_DENIED` se
clasifican como `denied` (código de salida `4`), y `E_COMMIT_UNKNOWN` como
`failed` con su código. Ninguno se reintenta automáticamente: un
`E_COMMIT_UNKNOWN` significa que el resultado de la transacción es desconocido, y
repetirla podría duplicar el efecto. Los reintentos por `E_CONFLICT` de la
consolidación sí se hacen, tres intentos (dos reintentos), porque releer el ETag
es seguro.

`recall` busca en los recuerdos activos. Primero exige que aparezcan **todas** las
palabras de la consulta; si no hay resultados, descarta palabras funcionales y,
con tres o más términos, acepta que falte uno y ordena por número de
coincidencias. Cuando la relajación cambia la búsqueda, la respuesta lleva
`"relaxed":true`. Si aun así no hay nada, devuelve `"count":0` y
`"message":"sin resultados; prueba otras palabras clave"`. Su universo son las
observaciones activas, con un tope de 1 000: cuando hay más, la respuesta lo
declara con `"truncated":true` y un `message` que pide afinar la consulta; no hay
cursor ni paginación. El `limit` va de 1 a 100 (por defecto 10). La comparación
usa casefold y NFD sin marcas combinantes.

`preference` distingue el origen: `origin` admite `human` o `agent`, y `human`
solo se usa si la persona manifestó la preferencia expresamente; una preferencia
inferida por el agente se registra como `agent`. Una preferencia nueva de la
misma clave sustituye a la activa en el mismo `batch`.

### `acm doctor`

Diagnostica la base de memoria sin modificarla. Abre
`<ACM_HOME o directorio actual>/.agent-memory/memory.db` en solo lectura (`mode=ro`
y `query_only`), comprueba `PRAGMA quick_check`, la compatibilidad del esquema v1
—tablas, columnas, claves foráneas, unicidad de los hashes y `schema_version` en
`meta`—, `PRAGMA foreign_key_check`, los recuentos de entidades y las sesiones
abiertas. El historial de certeza es opcional en bases v1 anteriores. Una base ausente, ilegible o
incompatible se informa como incidencia: `doctor` no crea, repara ni migra nada.

Una sesión abierta es estado útil, no una anomalía: se lista aparte y no impide
que el informe sea sano. Los códigos de salida son `0` sin incidencias, `4` con
incidencias y `2` por uso incorrecto. Con `--json` responde un sobre
`{"ok":true,"command":"doctor","data":…}`; las incidencias son datos, no un fallo
del comando.

```console
$ acm doctor
Base: /proyecto/.agent-memory/memory.db
Acceso: ok (solo lectura)
Integridad: ok (quick_check)
Esquema: compatible (schema_version 1)
Integridad referencial: ok
Entidades: sesiones=2 observaciones=0 checkpoints=0 preferencias=0
Sesiones abiertas: 1
  - legacy-a (opencode) 2026-11-27T20:32:06Z: sesión previa A
Incidencias: ninguna
Estado: sano
```

## Instalación

Compila el ejecutable desde el commit o el tag que apruebes y enlázalo como
`acm` global; la versión imprime el commit de origen:

```bash
cd go
go build -ldflags "-X main.commit=<commit>" -o acm ./cmd/acm
ln -sf "$(pwd)/acm" ~/.local/bin/acm
acm --version   # acm 0.2.0 (<commit>)
```

Requisitos: Go 1.27 para compilar; `sqlite3` para `init.sh` (no lo necesita el
binario en ejecución). Python 3 solo hace falta para `tests/run-tests.sh`, para
las herramientas de fixture y benchmark, y para la referencia normativa
`tools/content-hash.py`.

Para crear la base en un proyecto, desde esta carpeta:

```bash
bash init.sh          # esquema, metadatos e identidad del proyecto
bash init.sh --demo   # además, datos ficticios de seed.sql
```

`init.sh` es idempotente y publica la base con un enlace atómico: un fallo a
mitad no deja esquema parcial ni un fichero a medias, y dos ejecuciones en
paralelo no se pisan. Sobre una base existente no re-aplica el DDL ni toca los
recuerdos. La base `.agent-memory/memory.db` se versiona o no según decida el
proyecto anfitrión; por defecto está excluida, y este repositorio la excluye con
el resto del directorio (decidido 2026-11-23). No tiene copia automática: la
copia es del operador.

Para habilitar el historial de cambios de certeza en una base v1 anterior, el
operador puede ejecutar explícitamente `bash init.sh --migrate` con `ACM_HOME`
apuntando al proyecto. La migración es aditiva y conserva las filas existentes;
también crea el índice único parcial que garantiza una sola decisión activa por
tema, y rechaza la base sin tocarla si ya hay temas con dos decisiones activas.
Sin migrar, el resto de operaciones sigue disponible, pero no se puede corregir
solo la certeza con historial y la unicidad de la decisión activa queda en el
protocolo y la verificación del agente.

## Escenarios y pruebas

- [scenarios/scenario-continuity.md](scenarios/scenario-continuity.md): agente A
  captura y cierra con checkpoint; agente B recupera y continúa.
- [scenarios/scenario-integrity.md](scenarios/scenario-integrity.md): aislamiento
  entre proyectos, conflicto de ETag, deduplicación exacta y contenido no válido.
- [scenarios/scenario-agents.md](scenarios/scenario-agents.md): dos agentes LLM
  reales en sesiones separadas, con su
  [evidencia](scenarios/evidence/evidence-agents.md).

```bash
bash tests/run-tests.sh
```

El binario Go implementa el `content_hash` de DESIGN §5.2 (NFC, whitespace de
Python, array JSON canónico y SHA-256); `tools/content-hash.py` es la referencia
normativa y la herramienta con la que se generan los goldens de
`go/internal/memory/testdata/`. La deduplicación exacta depende de que todos los
productores calculen igual: un golden que difiera es un bloqueo, no un ajuste.

El benchmark usa un fixture determinista de más de 10 000 observaciones.
`tests/benchmark.py` imita la capa de almacén en Python y no ejecuta el binario
Go; sus cifras de M-ACM-01 a M-ACM-04 son la línea base histórica medida con
DB-AI. `tests/benchmark-binary.py` mide lo mismo invocando el binario como
proceso real, con copia del fixture por repetición; su informe es la medición
vigente (`scenarios/evidence/evidence-benchmark-binary.md`).

```bash
python3 tools/gen-fixture.py --db /tmp/acm/memory.db
python3 tests/benchmark.py --reps 20
python3 tests/benchmark-binary.py --reps 100
```

## Métricas

Comparación de una prueba puntual con el mismo modelo y una tarea equivalente;
el adaptador AIF se midió antes de retirar la skill y los formularios. Ninguna
fila tiene evidencia en el repositorio: son cifras declaradas de una medición
puntual, no un artefacto reproducible.

| Interfaz | Invocaciones | Fallos | Coste | Tokens | Evidencia |
|---|---|---|---|---|---|
| AIF 0.2 (formularios, retirada) | 21 en 50 s | 0 de `submit` | $0.0186 | 22.9k | sin evidencia en el repositorio |
| Convencional (`remember`/`search`, retirada) | 17 | — | $0.0140 | 12.7k | sin evidencia en el repositorio |
| Sin adaptador (DB-AI directo, histórico) | 31 | 6 errores | $0.0615 | 106k | sin evidencia en el repositorio |

Es `n=1`: una sola ejecución por variante. Sirve para justificar la interfaz,
no para generalizar ni para prometer un ahorro. Con DB-AI directo el agente pagó
los errores de forma y de contrato; con AIF el formulario los evita, a cambio de
más tokens que la vía convencional.

## Límites declarados

- `recall` busca por términos: no hay embeddings, FTS ni ranking. La primera
  pasada exige todas las palabras en el `title`, el `body` o el `topic_key`; la
  relajación interna descarta palabras funcionales y, con tres o más términos,
  tolera uno ausente y ordena por coincidencias. Si aun así no hay resultados,
  lo dice con `count:0` y una guía, no con un error.
- `E_COMMIT_UNKNOWN` no se reintenta: el resultado de la transacción es
  desconocido y repetirla podría duplicar el efecto. Se informa como `failed`
  con su código. Los reintentos por `E_CONFLICT` de la consolidación sí se hacen,
  tres intentos (dos reintentos), porque releer el ETag es seguro.
- La deduplicación de checkpoints es global por `content_hash`: dos sesiones con
  el mismo objetivo, estado y pasos producen el mismo checkpoint y la segunda
  recibe el existente (`"result":"existing"`), no una fila nueva. Es una
  decisión del esquema, no un fallo.
- El fichero SQLite no es una frontera de seguridad: un proceso con acceso al
  fichero lo puede escribir sin pasar por el CLI. La separación real exige
  permisos del sistema operativo.
- El esquema no tiene migrador automático. Las bases existentes solo cambian su
  DDL mediante una migración manual y revisada.

## Qué quedó retirado

Se retiraron la skill `agent-continuity` del paquete local `SKILLS-AGP` y sus
copias, y la carpeta `skill/` de este ejemplo con su referencia de protocolos,
que contenía el defecto del upsert en batch. El 2026-11-27 se retiró también la
capa de formularios del adaptador Python (`form_id`, `submit`, los marcadores
`acm-forms/`, los comandos con flags y `remember`/`search`): el binario Go
conserva el núcleo y las garantías, y la interfaz pasa a `start`, `aif`, `doctor`
y `--version`. Ese mismo día se eliminó la dependencia de la CLI DB-AI: el
binario Go queda como única implementación y accede a SQLite directamente.
`tools/acm.py` no está en el historial de este repositorio; su historial vive en
database-virtual-filesystem (CHANGELOG, «Histórico»).

Las páginas web de arquitectura y flujo de trabajo del ejemplo anterior se
trasladaron a [`docs/web/`](docs/web/) y se adaptaron a la composición vigente
—SQLite directo, binario Go y AIF 0.2—: ya no describen el montaje, el
`config.json` ni la política de rutas de DB-AI. Su especificación vive en los
`.json` junto a cada página y el contenido se regenera con Archify.

Las instrucciones operativas vigentes viven en el bloque «Memoria (ACM)» del
[AGENTS.md](AGENTS.md) del repositorio.
