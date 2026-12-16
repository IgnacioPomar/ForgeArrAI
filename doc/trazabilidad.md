# Trazabilidad de las llamadas a agentes

Cada invocación de un LLM y cada ejecución de una herramienta de la plataforma queda en una fila consultable, enlazada con su run, con su intento (`step_attempts`) y con su ejecución. Antes había que reconstruir esa información a partir de `runs`, de `executions.attempts` y de `run_events`; ahora está en dos tablas y se lee por la API de traza.

Alcance: solo se traza lo que se ejecuta **después** del despliegue de la migración `00028_llm_calls.sql` (y de `00029_llm_calls_lifecycle.sql` para el ciclo de vida y las columnas nuevas). No hay backfill. Las historias y ejecuciones anteriores muestran solo el total de su `runs` y se marcan como «sin desglose (anterior a la trazabilidad)». Fuera de alcance: facturación real, tokenizadores exactos, desglose por turno o subagente, retención de transcripciones y comandos git internos de la integración.

## Modelo de datos

### `llm_calls`

Una fila por invocación de un LLM: elaboración, plan, revisión, ejecutor, adversario y resolutor, con la misma forma para todos.

**Ciclo de vida.** La fila nace cuando se arrienda el trabajo (`status = running`) y la misma fila se cierra al llegar el resultado o el fallo. Así la lista de llamadas puede mostrar una llamada en curso. El upsert es idempotente por (`work_item_id`, `lease_attempt`): un reintento o una recuperación no registran la misma llamada dos veces.

- Los fallos reintentables (plan, revisión y elaboración) también cierran su fila.
- Si un intento caduca, se cancela o se reencola, sus filas `running` se cierran con `CloseRunningLLMCalls`: `failed` con `lease_lost`, o `cancelled`. Una fila `running` no debe quedar abierta indefinidamente.

| Grupo | Columnas |
|---|---|
| Identidad y enlaces | `id`, `story_id`, `execution_id` (`''` si no es de una ejecución), `run_id` → `runs` (NULL mientras la llamada está `running`, porque el run se crea con el resultado), `step_attempt_id` → `step_attempts` (NULL si no hay intento), `work_item_id`, `lease_attempt` |
| Contexto | `phase` (`elaboration`, `plan`, `review`, `implementation`, `integration`), `role` (`elaborator`, `planner`, `reviewer`, `executor`, `adversary`, `resolver`, `reporter`), `step_id`, `task_id`, `operation_id`, `round` |
| Modelo y resultado | `provider`, `model`, `models_used`, `status` (`running`, `succeeded`, `failed`, `cancelled`), `error_kind` |
| Coste y tiempo | `cost_usd`, `num_turns`, `duration_ms`, `started_at`, `ended_at`, `created_at` |
| Tokens del CLI | `usage`, `model_usage` (jsonb tal cual los informa el CLI), `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_creation_tokens` (NULL si el CLI no los informó) |
| Tokens estimados | `est_input_tokens`, `est_output_tokens`, `est_method` (`chars4-v1`); NULL si no hay estimación |
| Entrada y hallazgos | `prompt_sha256` → `prompt_blobs`, `input_refs` (jsonb), `findings_count` |
| Sesión y continuidad | `agent_session_id` (sesión del agente usada), `previous_call_id` → `llm_calls` (la llamada que esta continúa), `resumed` (el resultado vino de una sesión retomada), `fallback` (se cayó a sesión nueva) |
| Prompt, skill y origen | `prompt_sent` (`full`, `delta` o `none`), `prompt_ref` (`clave@versión`), `skill_ref` (las skills aplicadas, separadas por comas: las de las instrucciones de la Task en un paso de agente; la del paso en el redactor del informe), `source_ref` (jsonb `{kind, version, sent}`: qué versión de plan o historia leyó la llamada) |
| Instrucciones de la Task | El runner escribe las skills activas del paso (también el del revisor de la puerta de integración), las notas, las preguntas y respuestas y las decisiones en `<workdir>/stories/<story>/instructions/<task>.md` (`execution.md` sin Task), fuera del worktree, y lo añade al system prompt de Claude (`--append-system-prompt`). Hoy todos los pasos de agente se ejecutan con Claude: el runner sabe anteponerlo en stdin a Codex, pero ningún paso de agente usa Codex. `input_refs.instructions_sha256` y las skills de las instrucciones en `skill_ref` se registran solo cuando el runner confirma, en la entrega o en el fallo, que ejecutó el CLI con ellas: no en una llamada en curso, ni en una que falla antes de lanzar el CLI, se cancela o pierde el lease, ni con un runner sin `agile-v1`, que no las recibe. En esos casos el adversario conserva en `skill_ref` la skill de su paso. Las notas son solo las del usuario (`story_notes.origin = user`): la que la plataforma escribe para el planificador al aceptar un rediseño no llega a los agentes, que reciben como decisión lo que decidió la persona, también los cambios de elección mientras se esperaba el plan; con `restart`, la ejecución nueva hereda lo respondido y decidido en la anterior |
| Respuestas | `responds_to_call_id` → `llm_calls`: la llamada a la que contesta esta (p. ej. la que recoge las respuestas de una ronda) |

Índices: (`story_id`, `started_at`), (`story_id`, `status`), `execution_id`, `run_id` y `step_attempt_id`.

La migración `00029` es aditiva y no hace backfill: las filas anteriores tienen los valores por defecto (`resumed = false`, `prompt_sent = 'none'`, `source_ref = {}`, etc.).

La migración `00032` renombra `unit_id` a `task_id`, admite el rol `reporter` y renombra las tablas de skills (`skills`, `skill_versions`, `skill_blobs`) y de workflows (`workflows`, `workflow_versions`). Las columnas `prompt_sha256`, `prompt_ref` y `prompt_sent` conservan su nombre: describen el prompt enviado al modelo, no la skill.

**Informe de Task (`reporter`).** Una Task con Subtasks tiene un informe propio, que redacta el rol `task-reporter@1` (`contracts.KindTaskReport`) cuando la Task ya está fusionada en la historia. La llamada es de solo lectura, sin checkout, con `claude-haiku-5-5` y un tope de 0,30 USD por llamada (`--task-reporter-model`, `--task-report-budget-usd`). En `llm_calls` va con `phase = implementation`, `role = reporter`, `step_id = task_report`, `task_id` = la Task y `skill_ref` = `task-reporter@1`; `input_refs` guarda `session_id`, `task_id` y el número de Subtasks. Su salida, `report_md`, se guarda en `implementation_reports` con la columna nueva `task_id` (el informe final de un run sigue siendo uno por run: `task_id` NULL). El informe no bloquea: la Task queda `done` al fusionarse y la ejecución sigue. Si la llamada falla, la Task queda con `report_status = report_failed`, un informe provisional que une los de sus Subtasks y la ruta `POST /api/v1/executions/{id}/tasks/{task_id}/report/retry` («Reintentar» en la web). Pueden coincidir en vuelo los informes de varias Tasks: cada una espera solo su última llamada. Un resultado que el circuito ya no espera (por ejemplo, el que llega tarde tras sustituir la ejecución) queda en `llm_calls`, pero no se guarda en `implementation_reports`. Una Task sin Subtasks no hace la llamada.

`input_refs` guarda **referencias, no copias** de lo que recibió cada llamada. Según la fase, trae: `idea_version`, `round`, `plan_version` y `previous_plan_version`; `answer_ids` y `note_rounds`; `chat_id`, `message_id` y `message_seq` (elaboración); `findings_count` (revisión); `draft_id` y `resume`; `mode`; y los hashes `prompt_sha256` y `schema_sha256`. Las claves que no aplican a una fase no aparecen. El texto del prompt y del esquema se consulta por hash en `GET /api/v1/skill-blobs/{sha}`. El texto completo de la entrada sigue en `runs.input`.

**Invocation (opcional).** Los runners pueden devolver un bloque `contracts.Invocation` en su salida: `family` (`claude` | `codex`), `session_id`, `requested_resume`, `resumed`, `fallback`, `fallback_reason`, `session_lost`, `repaired`, `prompt_sent` (`full` | `delta`) e `invocations[]`, una entrada por invocación del CLI (`label`: `main` | `fallback-stateless` | `repair`, con su sesión, si retomó, el prompt enviado y el error). Los campos legados (`ModeUsed`, `Fallback`, `Repaired`, `SessionID`) se siguen rellenando. Un runner sin `Invocation` también sirve: el servidor deduce los datos de `ModeUsed` y `Resume`.

### `command_runs`

Una fila por cada ejecución de un paso `tool` (antes vivía en `ToolOutput` dentro de `executions.attempts`). Está enlazada con su intento y tiene clave única por (`work_item_id`, `lease_attempt`).

| Grupo | Columnas |
|---|---|
| Identidad y enlaces | `id`, `story_id`, `execution_id`, `run_id`, `step_attempt_id`, `work_item_id`, `lease_attempt` |
| Contexto | `step_id`, `task_id`, `operation_id` |
| Comando | `command`, `dir`, `target_commit` |
| Resultado | `exit_code` (NULL si no llegó a ejecutarse), `outcome`, `classification`, `diagnostic` |
| Tiempo | `started_at`, `ended_at` |

## Tokens: dos fuentes, nunca mezcladas

Cada llamada tiene dos juegos de tokens, en columnas separadas:

1. **Los que informa el CLI** (`input_tokens`, `output_tokens`, caché y `usage`/`model_usage`). Son los facturados según el CLI, con relecturas de caché incluidas.
2. **Una estimación propia, `chars4-v1`**, calculada por el runner (`internal/runner/estimate`). Cada bloque de texto cuenta `ceil(runes/4)`. La entrada suma el prompt de sistema, el prompt de usuario y el contenido de los mensajes `user`/`tool_result` del stream-json; la salida suma el texto y los `tool_use` de los mensajes `assistant`. En codex, si el formato de sus líneas no se puede parsear, se estima solo el prompt y el texto final.

Los agregados (`totals`, `by_*`) usan el valor del CLI cuando existe y, si no, la estimación; `totals.estimated_calls` dice cuántas llamadas son estimadas. Un total con estimación se muestra con «≈».

**Límites de `chars4-v1`.** Mide el contenido que entra y sale de cada llamada, no los tokens facturados: no cuenta las relecturas de caché ni el razonamiento interno del modelo, y la heurística de 4 caracteres por token es aproximada (sobre todo con texto no latino o código). Sirve para comparar llamadas entre sí y para detectar desviaciones, no para calcular una factura. La diferencia entre el CLI y la estimación aparece en `deviations.token_gap`, con el signo y el alcance explicados en la guía.

## Rutas renombradas (sin alias)

Las rutas antiguas responden 404; los scripts que usen el token de lectura deben actualizarlas:

| Antes | Después |
|---|---|
| `/api/v1/ideas` | `/api/v1/stories` |
| `/api/v1/flows` | `/api/v1/workflows` |
| `/api/v1/prompts` | `/api/v1/skills` |
| `/api/v1/prompt-blobs` | `/api/v1/skill-blobs` |
| `/api/v1/tasks` | `/api/v1/executions` |
| `/api/v1/meta/prompt-variables` | `/api/v1/meta/skill-variables` |

Los nombres de los campos JSON no cambian en esta entrega.

## Endpoints de lectura

Todos son `GET`. Si hay tokens configurados, requieren el token de API (`APIToken`) o el token de solo lectura (ver abajo).

| Endpoint | Devuelve |
|---|---|
| `GET /api/v1/stories/{id}/trace` | `StoryTraceView` de la historia |
| `GET /api/v1/executions/{id}/trace` | Lo mismo para una ejecución, más `plan`: el resumen del plan y la parte de su Task (título, goal, `scope_md`, assessment). En ejecuciones directas, `plan` es la especificación de la ejecución |
| `GET /api/v1/skill-blobs/{sha}` | Nombre y contenido de una plantilla o esquema (`sha256`, `name`, `content`) |

Filtros de los dos endpoints de traza: `?task_id=`, `?phase=`, `?role=` y `?pending=true`. Cualquier otro valor de `pending` no filtra. Los filtros acotan `calls[]` y `commands[]`; las Tasks del plan de `TaskTrace` se calculan siempre con todas las llamadas y comandos de la ejecución. `?pending=true` devuelve solo las llamadas que esperan a una persona.

### Forma de `StoryTraceView`

- `totals`: `cost_usd`, `tokens` (con `cli_*`, `est_*` y los combinados `input_tokens`/`output_tokens`, más `cache_read_tokens`, `cache_creation_tokens` y `estimated_calls`), `calls`, `commands` y `duration_ms`.
- `pending_summary`: `count` (llamadas que esperan a una persona), `oldest_call_id` (la más antigua; 0 si es una operación) y `oldest_operation_id`.
- `by_phase[]`, `by_task[]`, `by_step[]`, `by_role[]` y `by_model[]`: agregados con la misma forma (`key`, coste, tokens, llamadas).
- `calls[]`: cada llamada, con `kind` (`call`, o `operation` para una operación de integración sin llamada LLM, que solo aporta sus acciones). Además de sus campos de coste y tokens:
  - `status` (incluido `running`), `session`, `previous_call_id`, `responds_to_call_id`, `resumed` y `fallback`;
  - `prompt_sent`, `prompt_ref` y `skill_ref`; `source`, con su enlace y `sent`;
  - `round_input`: respuestas y notas de la ronda, por id;
  - `result`: versión del plan o de la historia, revisión, borrador o informe;
  - `pending`: `{kind, count}`, con `kind` = `questions`, `findings`, `task_pause` o `integration`. Un turno de elaboración nunca es pendiente: un turno terminado (`done`) no espera a nadie;
  - `read_only`: la llamada está respondida o superada, así que sus respuestas y notas están fijas. Un turno de elaboración terminado también es de solo lectura;
  - `links`:
    - `transcript`: la transcripción del intento, si la llamada tiene intento y ejecución; si no, `/api/v1/runs/{run}/transcript`;
    - `prompt`: `/api/v1/skill-blobs/{sha}`, solo si la plantilla está en la biblioteca;
    - `run`: `/api/v1/runs/{run}`.
- `commands[]`: las ejecuciones de herramientas, con su `classification` y `exit_code`.
- `deviations`: por ejecución (`by_task`) y por paso (`by_step`):
  - `attempts` y `retries`;
  - `failures` por `error_kind` (o por `status` si el fallo no tiene `error_kind`, por ejemplo `cancelled`) y `feedback_chains`;
  - `adversary_findings`;
  - `failed_commands` por `classification`/`exit_code`. El código 127 significa que falta un ejecutable (por ejemplo, Python);
  - `budget_events`, de `unit_budget_events`;
  - `cost_usd` frente a `median_cost_usd` (`cost_ratio`), solo con tres ejecuciones o más;
  - `token_gap`: `cli_tokens` y `est_tokens` del grupo, y `diff = est_tokens - cli_tokens`. `cli_tokens` suma solo `input_tokens` y `output_tokens` del CLI, es decir, la entrada **no cacheada** y la salida; las lecturas y escrituras de caché (`cache_read_tokens`, `cache_creation_tokens`) no entran. Como la estimación cuenta el prompt completo, con caché `est_tokens` suele superar a `cli_tokens` y un `diff` **positivo es lo esperado**. Un `diff` negativo, en cambio (la estimación cuenta menos que el CLI en su tramo no cacheado), es lo que merece revisión. La comparación no incluye la caché: si se necesitara, habría que cambiar el código.
- `untracked[]`: las ejecuciones (`runs`) terminadas de la historia o ejecución que no tienen ninguna fila en `llm_calls` ni en `command_runs`, solo con `cost_usd`, `duration_ms` y fechas, sin desglose. Lo habitual es que sean anteriores a la migración. Pero un run **posterior** al despliegue también puede aparecer aquí sin que haya fallo, porque termina sin ninguna llamada ni comando por motivos normales:
  - **cancelado antes de ejecutar ningún paso** (una persona lo cancela, o el run se corta antes de su primera llamada);
  - **cerrado por un rediseño** (`endForRedesign`): marca el run como `cancelled` sin escribir `llm_calls`.

Estos casos son esperados. La anomalía es un run posterior al despliegue, terminado con `succeeded` o `failed`, sin filas de trazabilidad y sin una de estas causas: ahí sí hay que investigar, porque su resultado pudo no registrarse. `untracked[]` no trae el `status`; para distinguirlos, consultar `GET /api/v1/runs/{run_id}` (`RunDetail`, con `status`).

## Token de API de solo lectura

Para un analista o una herramienta de análisis hace falta un acceso que no pueda modificar nada.

- Se configura con `--api-read-token` o la variable `FORGE_API_READ_TOKEN` del servidor. El token principal sigue siendo `--api-token` / `FORGE_API_TOKEN`, y no cambia.
- El token de solo lectura se acepta **solo** en `/api/v1/` y **solo** con `GET` y `HEAD`. Cualquier otro método responde `403`, y una ruta fuera de `/api/v1/` también.
- Las peticiones aceptadas con este token se registran en el log con el principal `api-token-ro`. Las rechazadas con 403 (otro método o una ruta fuera de `/api/v1/`) no se registran con ese principal.
- Si no hay ningún token configurado, la API no pide autenticación, como antes.

```sh
curl -sH "Authorization: Bearer $FORGE_API_READ_TOKEN" \
  "$SERVER/api/v1/stories/$IDEA/trace" | jq '.totals'
```

## Cómo investigar una historia

1. **Totales.** `GET /api/v1/stories/{id}/trace` y mirar `totals`. Si hay entradas en `untracked`, revisar sus fechas y, con `GET /api/v1/runs/{run_id}`, su `status`: anteriores al despliegue, cancelados sin ejecución o cerrados por un rediseño es lo esperado; un run posterior, `succeeded` o `failed`, sin filas, es lo que hay que investigar (ver `untracked[]` arriba).
2. **Llamadas pendientes.** `pending_summary` y `?pending=true` muestran qué espera a una persona. Una llamada `running` que lleva demasiado tiempo abierta puede ser un intento que no se cerró: comprobar su run y su intento.
3. **Dónde se gasta.** `by_phase` y `by_role`. Un coste alto en `resolver` o `adversary` suele indicar conflictos o revisiones con muchos hallazgos.
4. **Desviaciones.** `deviations.by_task` y `deviations.by_step` vienen ordenados por `task_id` y `step_id`, no por gravedad: ordénalos tú por `cost_ratio`, `retries` o `failures` según la pregunta. Después, mirar el paso concreto en `by_step`.
5. **Comandos.** `commands[]` filtrado por `classification`. Un `exit_code` 127 casi siempre es un ejecutable que no está en el `PATH` del runner.
6. **Una llamada concreta.** Desde `calls[]`, seguir `links.transcript` para lo que hizo el agente y `links.prompt` para la plantilla exacta con la que se llamó. `input_refs` dice qué versión del plan, qué ronda y qué feedback recibió; `previous_call_id` enlaza con la llamada que continúa y `resumed`/`fallback` dicen si retomó la sesión o cayó a una nueva.
7. **Una ejecución.** `GET /api/v1/executions/{id}/trace` o `?task_id=`: incluye `plan`, es decir, lo que la ejecución debía implementar.
8. **Lo que no cuadra.** Un `token_gap.diff` positivo es lo normal con caché (ver arriba). Lo que merece revisión es un `diff` negativo: la estimación cuenta menos que el CLI en su tramo no cacheado. Mirar entonces si la llamada tiene `est_method` y si el CLI informó tokens (`cli_reported`). Una llamada con `cli_reported: false` no entra en `token_gap`.

## Interfaz

La traza se ve en una sola lista de llamadas, `CallList.vue` (filas en `CallRow.vue`), que se usa en dos sitios:

- **Llamadas** (pestaña de la historia). Lista cronológica de elaboración, preguntas y notas, plan, revisión e integración. Filtros por fase, rol, ejecución y pendientes. Las llamadas de ejecución aparecen como un bloque por ejecución que enlaza a Tasks, así que no se duplican. Un turno de elaboración aparece como fila de solo lectura con sus mensajes (`CallChatTurn`) y un enlace «Abrir la elaboración»: la pestaña no aloja el turno. Escribir, enviar, reintentar y cancelar se hacen en la pantalla de elaboración (`/stories/:id/elaborate`).
- **Tasks**. Cada ejecución despliega su lista (`ExecutionCallList.vue`), filtrada por `task_id` y agrupada por ronda: llamadas (implementador, tests, adversario) y comandos. La fila del paso en curso va abierta.

Una fila cerrada muestra icono de fase y rol, modelo, fecha, estado, coste, tokens (con «≈» si son estimados), duración y la marca de pendiente. Una fila abierta muestra el título («Nueva llamada a X» o «Retomamos llamada a agente X»), el prompt `clave@versión` o «no reenviado», la skill (adversario), el origen, las preguntas de la ronda, el resultado, las decisiones pendientes y la transcripción (en vivo si la llamada está en curso).

Las acciones se hacen dentro de la llamada, con subcomponentes que llaman a los mismos endpoints de `api.ts`:

- `CallQuestions`: responder con opciones o texto libre, y añadir una nota.
- `CallFindings`: triar hallazgos y abrir una nueva ronda.
- `ExecutionPausePanel`: la pausa de una ejecución.
- `CallIntegrationActions`: todas las acciones de integración (preparar, responder, override, publicar, cancelar, corrección y comentarios). El informe de integración solo muestra el informe.

Las llamadas respondidas o superadas, y los turnos de elaboración terminados, son de solo lectura. Las llamadas anteriores a la trazabilidad se muestran como «sin desglose (anterior a la trazabilidad)».

- **Plan**: no cambia su contenido. El desglose de cada versión es un enlace a Llamadas filtrada.
- Se retiran las pestañas Elaboración, Preguntas y Revisiones de la historia. `StoryTab` incluye `calls`, pero `defaultTab` (`web/src/storyPhase.ts`) nunca abre «Llamadas» por defecto: en borrador sin planes abre «Historia» y, con planes, «Plan»; el resto de estados abre sus pestañas de siempre (tasks, informes). Una elección manual de pestaña dura mientras la fase no cambie (`phaseKey`).
- **Cabecera de la historia.** Un aviso rojo «N llamada(s) esperan respuesta» (`pending_summary.count`) lleva a la llamada más antigua: si es de una ejecución, abre esa ejecución en Tasks; si no, abre la fila en Llamadas. Sustituye al antiguo «Ver preguntas».
- **Totales por fase** en la cabecera.
- La pestaña «Ejecuciones» de la historia se ha retirado: los runs siguen en las rutas globales `RunList` y `RunDetail`.
- Los tokens estimados se muestran con «≈» y su método.

La lógica pura de la lista (agrupación, pendientes, filtros, foco de integración) está en `web/src/callList.ts`, con tests `node:test` en `web/tests/call_list.test.mjs`.
