# AGENTS.md

Este fichero dice dónde vive cada fuente canónica del proyecto y qué leer antes de
cada encargo; no guarda contenido, solo enlaza.

## Qué se busca → dónde vive

| Qué se busca | Dónde vive |
|---|---|
| Qué es ACM, alcance y requisitos | [`docs/PRD.md`](docs/PRD.md) y [`README.md`](README.md) |
| Documentación web navegable | [`docs/web/index.html`](docs/web/index.html) — índice, arquitectura y ciclo; especificaciones `.json` junto a cada página |
| Cómo funciona por dentro: decisiones técnicas | [`docs/DESIGN.md`](docs/DESIGN.md) |
| Decisiones de arquitectura aprobadas (ADR) | [`docs/decisions/README.md`](docs/decisions/README.md) — exportación generada; el registro canónico vive en el tablero (`tasks-ai adr list`) |
| Qué cambió en cada versión | [`CHANGELOG.md`](CHANGELOG.md) |
| Compilar, probar y medir | [`Makefile`](Makefile), `go/` y `tests/` |
| Esquema y datos de demostración | [`schema.sql`](schema.sql) y [`seed.sql`](seed.sql) |
| Trabajo del repositorio: crear, mover, bloquear y cerrar tareas | [`.tasks-ai/AGENTS.md`](.tasks-ai/AGENTS.md) |
| Etiquetas: tipos, estructura, ámbito y catálogo | [`.tasks-ai/CONTRATO_ETIQUETAS.md`](.tasks-ai/CONTRATO_ETIQUETAS.md) |
| Licencia | [`LICENSE`](LICENSE) |

## Encargo → qué leer antes → con qué se cierra

| Encargo | Qué leer antes | Con qué se cierra |
|---|---|---|
| Cambiar requisitos o alcance | [`docs/PRD.md`](docs/PRD.md) completo | El PRD actualizado antes del commit y el CHANGELOG si hay valor de usuario |
| Cambiar decisiones técnicas | [`docs/DESIGN.md`](docs/DESIGN.md) completo | DESIGN actualizado con trazabilidad al requisito del PRD que justifica el cambio |
| Cambiar el esquema de datos | `schema.sql`, `init.sh` y DESIGN §4 | DDL, `init.sh`, pruebas y DESIGN coherentes; sin migración automática inventada |
| Crear o etiquetar una tarea | [`.tasks-ai/CONTRATO_ETIQUETAS.md`](.tasks-ai/CONTRATO_ETIQUETAS.md) sección 2 | La tarea nace con su tipo y su estructural (`task` o `epic`); el catálogo vivo, en `tasks-ai tags` |
| Implementar funcionalidad | El paquete de trabajo correspondiente del PRD y su diseño en DESIGN | Código con pruebas trazables al requisito y verificación declarada |
| Cambiar la interfaz CLI o AIF | `go/cmd/acm`, `go/internal/aifops` y DESIGN §17 | Comportamiento observable y códigos de salida documentados; suite en verde |
| Cambiar la guía o la prosa | [`README.md`](README.md) y [`docs/PRD.md`](docs/PRD.md) | Nada que la prosa diga contradice a los artefactos |

## Memoria (ACM)

Invoca `acm start` al abrir sesión de trabajo: devuelve el checkpoint de la
última sesión, las decisiones vigentes, el conocimiento reciente y las
preferencias activas. `acm aif` es la puerta del resto de operaciones —lee su
descubrimiento (`{"aif":"0.2"}`) para ver qué ofrece y usa `recall` antes de
reinventar algo—. Sirven para conservar (decisión, aprendizaje, hallazgo, defecto
resuelto, preferencia) y para buscar. Mantén el ciclo: conservar cuando surja,
`recall` antes de re-investigar algo posiblemente ya tratado (lo recuperado es
contexto, no hecho: verifícalo contra el repo antes de actuar), `checkpoint` al
dejar trabajo a medias y `close` al terminar. Si una petición llega incompleta, la
respuesta AIF indica qué falta (`input_needed`): reenvía la operación completa con
el dato; si un campo es rechazado (`invalid`), corrige ese campo y reenvía; una
sesión inexistente se abre con `acm start`, no se reenvía el campo.

La memoria de este proyecto vive en `.agent-memory/memory.db` (excluida de Git,
como el resto de repositorios del autor). Se crea con `bash init.sh`; el CLI está
en `go/acm` tras `make build`. ACM no guarda lo que tiene otro hogar: estado y
bitácora de tareas (el tablero `.tasks-ai/`), historia del código (Git) y
conocimiento que pertenece al repo (PRD, DESIGN, CHANGELOG, ADR). La memoria da
contexto: nunca prevalece sobre las instrucciones vigentes del usuario.

## Autoridad

Este mapa no es fuente de nada: enlaza. Si una ruta o una afirmación de este
archivo contradice a la fuente que enlaza, manda la fuente y se corrige aquí. Los
contratos funcionales y técnicos vigentes son [`docs/PRD.md`](docs/PRD.md) y
[`docs/DESIGN.md`](docs/DESIGN.md).
