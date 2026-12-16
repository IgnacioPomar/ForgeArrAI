# Fase "Elaboración de historias mediante conversación con IA"

## Objetivo

Escribir un boceto de historia y desarrollarlo conversando con la IA hasta tener una historia clara, contrastada con el código del cuaderno. La fase **no planifica ni implementa**: cada propuesta de la IA se guarda como una versión nueva de la historia, y la persona puede volver a una versión anterior con «Restaurar». Planificar sigue siendo la acción existente, separada de escribir y de elaborar.

## Decisiones

- **Conversación separada del documento.** Cada historia tiene una conversación de elaboración con mensajes persistentes. Un turno nunca cambia el estado de la historia; el texto cambia solo por una propuesta guardada automáticamente (ver «Guardado») o por una acción explícita de la persona (guardar, restaurar o aplicar un borrador).
- **Guardado automático de cada propuesta.** Si un turno termina con `draft_md` no nulo y la historia está abierta, el servidor lo guarda como versión nueva dentro del mismo turno (`addVersion`) y registra el borrador con `source = ai` y `applied_version`. La web marca esas versiones con ✦ en el visor. Si la historia está cerrada, la propuesta queda solo como borrador.
- **Guardado desde la escritura.** `saveStory` (`web/src/storyWrite.ts`) envía solo lo que cambió: el título si cambió y, si el texto cambió, una versión nueva. Un texto igual al actual no añade versión (`addVersion` compara recortando los espacios).
- **Restaurar una versión anterior.** El visor de versiones de la pestaña de la historia (`StoryTextTab.vue`) tiene el botón «Restaurar» en cualquier versión que no sea la actual. Crea una versión nueva con ese texto (`addVersion`); no borra ni mueve versiones. Se ofrece solo con `canRestoreVersion` (historia abierta y sin turno en curso).
- **Un turno es una ejecución de solo lectura.** Cada mensaje del usuario genera un trabajo de kind `elaborate`, con un `ElaborateSpec` modelado sobre `PlanSpec`. Reutiliza `prepareReadOnly`, `checkReadOnly`, el transcript (`runs`, `run_events`) y las métricas. No crea `plan_versions`, preguntas ni rondas.
- **Contexto al cambiar de modelo.** El servidor construye siempre el prompt stateless (prompt de sistema fijado, historia vigente, historial completo y borrador vigente) y añade el delta para reanudar. Solo se reanuda (`--resume`) si la herramienta es Claude y el modelo coincide con el del turno anterior. Cambiar de herramienta o de modelo borra `session_id`. Si la reanudación falla, el turno vuelve a stateless, como en `runPlan`.
- **Salida estructurada** (`internal/planning/prompts/elaboration_output.schema.json`, estricto para que valga también con Codex): `reply_md`, `references[]` (`kind` code|doc|other, `path`, `lines`, `note`), `verification` (`status` verified|partial|not_possible, `note`), `classification` (`confirmed[]`, `suggestions[]`, `open_questions[]`) y `draft_md` (cadena o `null`).
- **Prompt versionado y configurable por cuaderno.**
  - La plantilla `idea-elaboration` (rol `elaborator`) se siembra con el prompt base como v1 publicada y el esquema en `schema_sha256`.
  - `space.elaboration_prompt_key` se hereda con `spaceChain`; sin valor en ningún cuaderno se usa la plantilla global.
  - La conversación fija `key@version` y el sha del prompt al crearse. Los cambios posteriores del cuaderno no la tocan; la actualización a otra versión es explícita («Actualizar a vN») y queda registrada como mensaje `system`.
  - **Sustituto por historia.** El texto se guarda en `prompt_blobs` y su sha en `story_chats.override_sha256`. Mientras exista tiene prioridad sobre el prompt fijado; se puede retirar para volver a este. Cada cambio queda como mensaje `system`.
- **Familia y modelo.** La familia es la herramienta (`claude` o `codex`) y el modelo es un id de una lista permitida en `Config.ElaborateModels`, por familia. Las capacidades son `elaborate:claude/<modelo>` y `elaborate:codex[/<modelo>]`, calculadas con `ModelCapability`. El servidor rechaza un modelo no permitido o sin runner con las mismas comprobaciones que `checkModel` y `checkRunnable`. La selección es independiente de la de planificación y de `internal/policy`.
  - **Valores por defecto** (`internal/planning/service.go`, `internal/planning/elaboration.go`, `elaborateModels`):
    - Claude toma `PlanModels` como lista permitida, salvo que `ElaborateModels["claude"]` la sustituya.
    - Codex toma `ReviewModels` (por defecto `""`, el modelo por defecto del CLI), salvo que `ElaborateModels["codex"]` la sustituya.
    - Una conversación de Claude empieza con `Config.DefaultElaborateModel`. Si no se configura, se toma de la lista permitida con `defaultElaborateModel`, que prefiere `claude-sonnet-5-5` (`preferredElaborateModel`) cuando está permitido. Si el valor configurado no está en la lista, se usa el mismo cálculo.
    - Una conversación de Codex empieza con `DefaultReviewModel` si está permitido; si no, con el primer modelo de la lista.
    - El presupuesto por turno es `ElaborateMaxBudgetUSD` (3 USD) y el timeout es `ElaborateTimeout` (15 minutos).
  - **Campos de configuración:** `Config.ElaborateModels`, `Config.DefaultElaborateModel`, `Config.ElaborateMaxBudgetUSD` y `Config.ElaborateTimeout` son campos de `Config` (`internal/planning/service.go`) con los valores por defecto de arriba. Son independientes de `PlanModels`, `ReviewModels`, `MaxBudgetUSD` y `PlanTimeout`, salvo que los valores por defecto los tomen como base.
  - **Lo que el operador puede cambiar hoy:** el binario del servidor (`cmd/server/main.go`) no expone flags para estos campos. Solo tienen efecto los valores por defecto de `Config` en el código. Para que un operador los cambie sin tocar código hace falta añadir flags en `cmd/server/main.go`, lo que queda fuera de esta fase.
- **Sin planificación implícita.** Ninguna acción de elaboración crea rondas ni cambia el estado de la historia: un turno y el guardado de su propuesta dejan la historia como estaba (`DRAFT`, o el estado que tuviera).
- **Elegir la skill.** `skill_key` en `POST /chat` fija la skill elaboradora de la historia y en `PUT /chat/prompt` la cambia (última versión publicada, sin prompt propio). La conversación recuerda la skill en `story_chats.skill_key`. Una skill sin versión publicada se rechaza con `invalid_request`.
- **Paso previo.** «Elaborar con IA» abre primero la elección de skill y de modelo (`ElaborationSetup.vue`); lanzar el primer turno crea la conversación con esa elección. Después, `ElaborationLoop.vue` muestra el bucle de mensajes, propuestas y reintentos.
- **Restricciones de estado.**
  - Solo se puede elaborar con la historia abierta (`checkOpen`) y sin un run de plan o revisión activo, porque comparten el checkout.
  - `StartRound` y `StartReview` rechazan con conflicto mientras haya un turno de elaboración activo.
  - Las historias cerradas muestran la conversación en modo lectura.
- **Escribir, elaborar, volver y planificar.** La pantalla de escritura (`StoryWrite.vue`, en `/stories/new` y `/stories/:id/edit`) tiene dos botones: «Guardar» (crea la historia la primera vez, o guarda los cambios) y «Elaborar con IA» (guarda y pasa a la elaboración; solo con texto). La elaboración (`StoryElaborate.vue`, `/stories/:id/elaborate`) tiene el paso previo y el bucle, y enlaza «Volver a la historia». En la historia, «Editar» abre la escritura (deshabilitado mientras hay un turno en curso) y «Planificar» (o «Ejecutar ronda N») lanza el plan. Escribir y elaborar no planifican.

## Componentes

| Capa | Ubicación |
|---|---|
| Migración y siembra | `internal/store/migrations/00027_idea_elaboration.sql`, consultas en `internal/store/queries/elaboration.sql` y `spaces.sql` |
| Contratos | `pkg/contracts/elaboration.go`; `RunnerAction.Elaborate`, `KindElaborate` y capacidades en `pkg/contracts/planning.go` |
| Servicio | `internal/planning/elaboration.go` (`StartChat`, `PostMessage`, `RetryMessage`, `CancelMessage`, `SaveDraft`, `ApplyDraft`, `SetChatPrompt`, `GetChat`) |
| Resultados | `applyElaborate` en `internal/planning/results.go` |
| Plantillas de contexto | `internal/planning/prompts/elaboration_turn.md` (delta) y `elaboration_context.md` (stateless) |
| API | `internal/server/elaboration.go` (rutas de la conversación) y `internal/server/flows.go` (prompt del cuaderno) |
| Runner con Claude | `internal/runner/elaborate.go` (`runElaborate`, `elaborateArgs`), con las partes comunes factorizadas con `runPlan` |
| Runner con Codex | Rama de `runReview`: siempre stateless, esquema estricto y `-m` |
| Web, escritura | `web/src/views/StoryWrite.vue` (`/stories/new` y `/stories/:id/edit`); lógica pura en `web/src/storyWrite.ts` |
| Web, elaboración | `web/src/views/StoryElaborate.vue`; `web/src/components/ElaborationSetup.vue` (paso previo: skill y modelo), `ElaborationLoop.vue` (bucle de mensajes, propuestas y reintentos), `ElaborationSkillSelect.vue`; lógica pura en `web/src/elaboration.ts` y `web/src/elaborationSkill.ts` |
| Web, historia | `web/src/views/StoryDetail.vue` («Editar» y «Planificar»); `web/src/components/StoryTextTab.vue` (visor de versiones y «Restaurar»); `CallChatTurn.vue` (turno de solo lectura dentro de Llamadas); pestaña por defecto en `web/src/storyPhase.ts` |
| Pruebas web | `web/tests/`: `elaboration.test.mjs`, `elaboration_prompt.test.mjs`, `story_write.test.mjs`, `story_phase.test.mjs` |

## Estados de un mensaje

Un mensaje del asistente pasa por `pending → running → done | failed | cancelled`. Como mucho un mensaje del asistente en `pending` o `running` existe por conversación (índice único parcial). «Reintentar» solo aplica a un turno en `failed` o `cancelled` y solo si es el último turno de la conversación; en otro caso responde `conflict`. «Cancelar» cancela también el run asociado.

## Trazabilidad

- Cada mensaje del asistente enlaza a su `run`, que guarda el sha del prompt y del esquema, el input, el transcript, el coste y `model_used`.
- La conversación fija `key@version`, el sha del prompt y, si existe, el sustituto.
- Cada borrador (`story_chat_drafts`) registra su origen (`ai` o `user`) y, al aplicarse, la versión creada.

## API

Todas las rutas requieren el bearer `--api-token`. Las respuestas de la conversación devuelven la conversación completa, para que la web se refresque con una sola respuesta.

| Método y ruta | Para qué |
|---|---|
| `GET /api/v1/stories/{id}/chat` | Conversación, mensajes, borradores y prompt efectivo. |
| `POST /api/v1/stories/{id}/chat` | Crea la conversación (`tool`, `model`, `prompt_override`, `skill_key`) y fija el prompt. `skill_key` elige la skill elaboradora de la historia en lugar de la del cuaderno. |
| `POST /api/v1/stories/{id}/chat/messages` | Envía un mensaje y lanza el turno (`content_md`, `tool`, `model`); acepta `Idempotency-Key`. |
| `POST …/chat/messages/{mid}/retry` | Reintenta un turno fallido o cancelado, solo si es el último turno de la conversación (`tool`, `model`); acepta `Idempotency-Key`. |
| `POST …/chat/messages/{mid}/cancel` | Cancela el turno y su run. |
| `POST /api/v1/stories/{id}/chat/drafts` | Guarda un borrador editado (`content_md`). Solo API: la web no la usa. |
| `POST …/chat/drafts/{did}/apply` | Aplica un borrador como nueva versión (`expected_version` opcional, protege contra cambios no vistos). Solo API: la web no la usa. |
| `PUT /api/v1/stories/{id}/chat/prompt` | Cambia el prompt o la skill: exactamente uno de `update_to_version`, `override_md`, `clear_override` o `skill_key`. `skill_key` pasa a la última versión publicada de otra skill y quita el prompt propio de la historia. |
| `GET /api/v1/spaces/{id}/elaboration-prompt` | Clave configurada y prompt efectivo del cuaderno, con su origen. |
| `PUT /api/v1/spaces/{id}/elaboration-prompt` | Fija la clave del prompt de elaboración del cuaderno (`key`, `null` para heredar). |

Códigos de error relevantes: `invalid_request` (400), `not_found` (404) para historias o cuadernos inexistentes o sin conversación, y `conflict` (409) si hay un turno de elaboración activo, un run de plan o revisión activo, o la historia no está abierta. Un turno de elaboración activo también hace responder `conflict` a `POST /api/v1/stories/{id}/versions` (guardar una versión, incluida la de «Restaurar»). El reintento también da `conflict` si el turno no está en `failed` o `cancelled` o si no es el último de la conversación; la web oculta «Reintentar» cuando la conversación es de solo lectura (`chat.read_only`).

## Verificación

Pruebas automáticas (`go test ./...` con `DATABASE_URL` definida; `npm test` y `npm run build` en `web/`):

- migración y siembra del prompt base y de la plantilla;
- servicio: fijado y herencia del prompt, sustituto, conflictos con turnos y runs activos, cambio de modelo que borra la sesión, `ApplyDraft` que crea una versión, salida inválida y historia cerrada;
- handlers HTTP: reenvío idempotente, errores y prompt del cuaderno;
- runner con los fakes de Claude y Codex (`internal/runner/testdata/fake-claude-elaborate.sh`);
- web: `npm test` (`node:test`, en `web/tests/`: `elaboration.test.mjs`, `elaboration_prompt.test.mjs`, `story_write.test.mjs`, `story_phase.test.mjs` y `vocabulary.test.mjs`) y `npm run build`.

Comprobación manual en la web, en este orden (`scripts/demo-plan.sh` cubre la API):

1. **Escribir.** En `/stories/new`, «Guardar» crea la historia y no crea rondas. Cambiar el texto y guardar añade una versión; guardar sin cambios no añade ninguna.
2. **Elaborar.** «Elaborar con IA» abre el paso previo (skill y modelo) y lanza el primer turno.
3. Dos turnos con Haiku; cada propuesta aparece como versión nueva marcada con ✦ en el visor de versiones.
4. Cambio a Sonnet y comprobación de que recuerda el contexto.
5. Cambio a Codex. Cambio de skill desde el paso previo: la conversación queda con la skill nueva.
6. Recarga de la página: la conversación y las versiones siguen.
7. **Volver.** «Volver a la historia» con un turno en curso: «Editar» queda deshabilitado (su aviso lo dice); con el turno terminado vuelve a estar disponible.
8. **Restaurar.** En el visor de versiones, «Restaurar» sobre una versión anterior crea una versión nueva con su texto; las anteriores se conservan.
9. **Planificar.** Desde la historia, «Planificar» lanza el plan. Escribir y elaborar no lo lanzan.
10. En Llamadas, el turno de elaboración aparece en solo lectura, sin caja de mensaje ni «Reintentar».
11. Cambio del prompt del cuaderno: la conversación mantiene su versión.
12. Sustituto por historia.
13. Historia sin repositorio: la respuesta dice `not_possible`.

## Limitaciones y riesgos

- **Coste y latencia por turno.** Cada turno tiene presupuesto (`ElaborateMaxBudgetUSD`) y timeout (`ElaborateTimeout`, 15 minutos por defecto) propios.
- **Codex sin sandbox en el devcontainer.** No puede leer el código. El prompt y el esquema obligan a `not_possible`, y la UI lo muestra.
- **Historial largo.** En v1 se envía completo; la UI avisa a partir de un umbral. Resumir el historial queda fuera de alcance.
- **Checkout compartido con plan.** La exclusión mutua entre elaboración y plan o revisión de la misma historia evita carreras, pero un turno largo bloquea lanzar rondas.
- **Fuera de alcance.** Planificar o implementar desde la conversación, varias conversaciones por historia, streaming token a token y pasar el prompt del planificador al sistema versionado.

## Historia completa

La elaboración produce una **historia completa** y solo eso: no la divide en Tasks ni la planifica. Una historia completa contiene:

- **Contexto**: qué situación del producto o del código motiva la historia.
- **Objetivo**: el resultado que la persona quiere conseguir.
- **Decisiones**: las decisiones ya tomadas que la implementación debe respetar.
- **Alcance**: lo que la historia incluye.
- **Fuera de alcance**: lo que expresamente no incluye.
- **Criterios de aceptación**: condiciones comprobables que dan por cerrada la historia.

Dividir la historia en Tasks y Subtasks es la fase de planificación, posterior a la elaboración. La conversación de elaboración puede sugerir cambios en la historia, pero el texto que se aplica sigue siendo una historia completa.
