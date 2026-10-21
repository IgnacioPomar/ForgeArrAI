# Trazabilidad de las llamadas a agentes

Cada invocación de un LLM y cada ejecución de una herramienta de la plataforma queda en una fila consultable, enlazada con su run, con su intento (`step_attempts`) y con su tarea. Antes había que reconstruir esa información a partir de `runs`, de `tasks.executions` y de `run_events`; ahora está en dos tablas y se lee por la API de traza.

Alcance: solo se traza lo que se ejecuta **después** del despliegue de la migración `00028_llm_calls.sql`. No hay backfill. Las historias y tareas anteriores muestran solo el total de su `runs` y se marcan como «sin desglose (anterior a la trazabilidad)». Fuera de alcance: facturación real, tokenizadores exactos, desglose por turno o subagente, retención de transcripciones y comandos git internos de la integración.

## Modelo de datos

### `llm_calls`

Una fila por invocación de un LLM: elaboración, plan, revisión, ejecutor, adversario y resolutor, con la misma forma para todos. La escribe el servidor al aceptar un resultado o un fallo, con upsert idempotente por (`work_item_id`, `lease_attempt`): un reintento o una recuperación no registran la misma llamada dos veces.

| Grupo | Columnas |
|---|---|
| Identidad y enlaces | `id`, `idea_id`, `task_id` (`''` si no es de una tarea), `run_id` → `runs`, `step_attempt_id` → `step_attempts` (NULL si no hay intento), `work_item_id`, `lease_attempt` |
| Contexto | `phase` (`elaboration`, `plan`, `review`, `implementation`, `integration`), `role` (`elaborator`, `planner`, `reviewer`, `executor`, `adversary`, `resolver`), `step_id`, `unit_id`, `operation_id`, `round` |
| Modelo y resultado | `provider`, `model`, `models_used`, `status` (`succeeded`, `failed`, `cancelled`), `error_kind` |
| Coste y tiempo | `cost_usd`, `num_turns`, `duration_ms`, `started_at`, `ended_at`, `created_at` |
| Tokens del CLI | `usage`, `model_usage` (jsonb tal cual los informa el CLI), `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_creation_tokens` (NULL si el CLI no los informó) |
| Tokens estimados | `est_input_tokens`, `est_output_tokens`, `est_method` (`chars4-v1`); NULL si no hay estimación |
| Entrada y hallazgos | `prompt_sha256` → `prompt_blobs`, `input_refs` (jsonb), `findings_count` |

Índices: (`idea_id`, `started_at`), `task_id`, `run_id` y `step_attempt_id`.

`input_refs` guarda **referencias, no copias** de lo que recibió cada llamada. Según la fase, trae: `idea_version`, `round`, `plan_version` y `previous_plan_version`; `answer_ids` y `note_rounds`; `chat_id`, `message_id` y `message_seq` (elaboración); `findings_count` (revisión); `draft_id` y `resume`; `mode`; y los hashes `prompt_sha256` y `schema_sha256`. Las claves que no aplican a una fase no aparecen. El texto del prompt y del esquema se consulta por hash en `GET /api/v1/prompt-blobs/{sha}`. El texto completo de la entrada sigue en `runs.input`.

### `command_runs`

Una fila por cada ejecución de un paso `tool` (antes vivía en `ToolOutput` dentro de `tasks.executions`). Está enlazada con su intento y tiene clave única por (`work_item_id`, `lease_attempt`).

| Grupo | Columnas |
|---|---|
| Identidad y enlaces | `id`, `idea_id`, `task_id`, `run_id`, `step_attempt_id`, `work_item_id`, `lease_attempt` |
| Contexto | `step_id`, `unit_id`, `operation_id` |
| Comando | `command`, `dir`, `target_commit` |
| Resultado | `exit_code` (NULL si no llegó a ejecutarse), `outcome`, `classification`, `diagnostic` |
| Tiempo | `started_at`, `ended_at` |

## Tokens: dos fuentes, nunca mezcladas

Cada llamada tiene dos juegos de tokens, en columnas separadas:

1. **Los que informa el CLI** (`input_tokens`, `output_tokens`, caché y `usage`/`model_usage`). Son los facturados según el CLI, con relecturas de caché incluidas.
2. **Una estimación propia, `chars4-v1`**, calculada por el runner (`internal/runner/estimate`). Cada bloque de texto cuenta `ceil(runes/4)`. La entrada suma el prompt de sistema, el prompt de usuario y el contenido de los mensajes `user`/`tool_result` del stream-json; la salida suma el texto y los `tool_use` de los mensajes `assistant`. En codex, si el formato de sus líneas no se puede parsear, se estima solo el prompt y el texto final.

Los agregados (`totals`, `by_*`) usan el valor del CLI cuando existe y, si no, la estimación; `totals.estimated_calls` dice cuántas llamadas son estimadas. Un total con estimación se muestra con «≈».

**Límites de `chars4-v1`.** Mide el contenido que entra y sale de cada llamada, no los tokens facturados: no cuenta las relecturas de caché ni el razonamiento interno del modelo, y la heurística de 4 caracteres por token es aproximada (sobre todo con texto no latino o código). Sirve para comparar llamadas entre sí y para detectar desviaciones, no para calcular una factura. La diferencia entre el CLI y la estimación aparece en `deviations.token_gap`, con el signo y el alcance explicados en la guía.

## Endpoints de lectura

Todos son `GET`. Si hay tokens configurados, requieren el token de API (`APIToken`) o el token de solo lectura (ver abajo).

| Endpoint | Devuelve |
|---|---|
| `GET /api/v1/ideas/{id}/trace` | `IdeaTraceView` de la historia |
| `GET /api/v1/tasks/{id}/trace` | Lo mismo para una tarea, más `plan`: el resumen del plan y la parte de su unidad (título, goal, `scope_md`, assessment). En tareas directas, `plan` es la especificación de la tarea |
| `GET /api/v1/prompt-blobs/{sha}` | Nombre y contenido de una plantilla o esquema (`sha256`, `name`, `content`) |

Filtros de los dos endpoints de traza: `?task_id=`, `?phase=` y `?role=`. Los filtros acotan `calls[]` y `commands[]`; las unidades del plan de `TaskTrace` se calculan siempre con todas las llamadas y comandos de la tarea.

### Forma de `IdeaTraceView`

- `totals`: `cost_usd`, `tokens` (con `cli_*`, `est_*` y los combinados `input_tokens`/`output_tokens`, más `cache_read_tokens`, `cache_creation_tokens` y `estimated_calls`), `calls`, `commands` y `duration_ms`.
- `by_phase[]`, `by_task[]`, `by_step[]`, `by_role[]` y `by_model[]`: agregados con la misma forma (`key`, coste, tokens, llamadas).
- `calls[]`: cada llamada con `links`:
  - `transcript`: la transcripción del intento, si la llamada tiene intento y tarea; si no, `/api/v1/runs/{run}/transcript`;
  - `prompt`: `/api/v1/prompt-blobs/{sha}`, solo si la plantilla está en la biblioteca;
  - `run`: `/api/v1/runs/{run}`.
- `commands[]`: las ejecuciones de herramientas, con su `classification` y `exit_code`.
- `deviations`: por tarea (`by_task`) y por paso (`by_step`):
  - `attempts` y `retries`;
  - `failures` por `error_kind` (o por `status` si el fallo no tiene `error_kind`, por ejemplo `cancelled`) y `feedback_chains`;
  - `adversary_findings`;
  - `failed_commands` por `classification`/`exit_code`. El código 127 significa que falta un ejecutable (por ejemplo, Python);
  - `budget_events`, de `unit_budget_events`;
  - `cost_usd` frente a `median_cost_usd` (`cost_ratio`), solo con tres tareas o más;
  - `token_gap`: `cli_tokens` y `est_tokens` del grupo, y `diff = est_tokens - cli_tokens`. `cli_tokens` suma solo `input_tokens` y `output_tokens` del CLI, es decir, la entrada **no cacheada** y la salida; las lecturas y escrituras de caché (`cache_read_tokens`, `cache_creation_tokens`) no entran. Como la estimación cuenta el prompt completo, con caché `est_tokens` suele superar a `cli_tokens` y un `diff` **positivo es lo esperado**. Un `diff` negativo, en cambio (la estimación cuenta menos que el CLI en su tramo no cacheado), es lo que merece revisión. La comparación no incluye la caché: si se necesitara, habría que cambiar el código.
- `untracked[]`: las ejecuciones (`runs`) terminadas de la historia o tarea que no tienen ninguna fila en `llm_calls` ni en `command_runs`, solo con `cost_usd`, `duration_ms` y fechas, sin desglose. Lo habitual es que sean anteriores a la migración. Pero un run **posterior** al despliegue también puede aparecer aquí sin que haya fallo, porque termina sin ninguna llamada ni comando por motivos normales:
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
  "$SERVER/api/v1/ideas/$IDEA/trace" | jq '.totals'
```

## Cómo investigar una historia

1. **Totales.** `GET /api/v1/ideas/{id}/trace` y mirar `totals`. Si hay entradas en `untracked`, revisar sus fechas y, con `GET /api/v1/runs/{run_id}`, su `status`: anteriores al despliegue, cancelados sin ejecución o cerrados por un rediseño es lo esperado; un run posterior, `succeeded` o `failed`, sin filas, es lo que hay que investigar (ver `untracked[]` arriba).
2. **Dónde se gasta.** `by_phase` y `by_role`. Un coste alto en `resolver` o `adversary` suele indicar conflictos o revisiones con muchos hallazgos.
3. **Desviaciones.** `deviations.by_task` y `deviations.by_step` vienen ordenados por `task_id` y `step_id`, no por gravedad: ordénalos tú por `cost_ratio`, `retries` o `failures` según la pregunta. Después, mirar el paso concreto en `by_step`.
4. **Comandos.** `commands[]` filtrado por `classification`. Un `exit_code` 127 casi siempre es un ejecutable que no está en el `PATH` del runner.
5. **Una llamada concreta.** Desde `calls[]`, seguir `links.transcript` para lo que hizo el agente y `links.prompt` para la plantilla exacta con la que se llamó. `input_refs` dice qué versión del plan, qué ronda y qué feedback recibió.
6. **Una tarea.** `GET /api/v1/tasks/{id}/trace` o `?task_id=`: incluye `plan`, es decir, lo que la tarea debía implementar.
7. **Lo que no cuadra.** Un `token_gap.diff` positivo es lo normal con caché (ver arriba). Lo que merece revisión es un `diff` negativo: la estimación cuenta menos que el CLI en su tramo no cacheado. Mirar entonces si la llamada tiene `est_method` y si el CLI informó tokens (`cli_reported`). Una llamada con `cli_reported: false` no entra en `token_gap`.

## Interfaz

- **Plan**: cada versión (v1, v2…) tiene un icono que despliega sus llamadas, con sus preguntas, respuestas y notas.
- **Elaboración**: cada turno despliega su llamada.
- **Tareas**: cada intento despliega sus llamadas y comandos; la cabecera de cada tarea muestra coste y tokens.
- **Cabecera de la historia**: totales por fase.
- La pestaña «Ejecuciones» de la historia se ha retirado: los runs siguen en las rutas globales `RunList` y `RunDetail`.
- Los tokens estimados se muestran con «≈» y su método.
