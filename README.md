# dor

Procesos Go descritos en `doc/`:

- `cmd/server`: control plane HTTP. Expone la API del runner (`/runner/v1/*`), la fase de planificación (`/api/v1/stories`, `/api/v1/runs`) y una API mínima de ejecuciones (`/api/v1/executions`). Con `DATABASE_URL` usa PostgreSQL: todas las tablas, también el historial de migraciones de goose, viven en el esquema `forgearrai` (`--db-schema` o `FORGEARRAI_DB_SCHEMA`), que se crea y migra al arrancar. Sirve la web de `web/dist`; sin ella la cola vive en memoria y la planificación está desactivada. Las ejecuciones de desarrollo se persisten en la tabla `executions` y se restauran al arrancar; sin `DATABASE_URL` viven en memoria.
- `cmd/runner`: binario con dos modos.
  - `runner worker`: pide trabajo, mantiene el lease y ejecuta agente y herramientas en un worktree por ejecución.
  - `runner watch`: visor de terminal con dos paneles (agente y herramientas). Cerrarlo no detiene el worker.
- `pkg/contracts` y `pkg/client`: tipos de protocolo y cliente compartidos, sin dependencia del servidor.

> **Rutas renombradas, sin alias.** `/api/v1/ideas`, `/flows`, `/prompts`, `/prompt-blobs`, `/tasks` y `/meta/prompt-variables` pasan a `/stories`, `/workflows`, `/skills`, `/skill-blobs`, `/executions` y `/meta/skill-variables`. Las antiguas responden 404: hay que actualizar los scripts que usen el token de lectura (ver `doc/trazabilidad.md`).

## Historia → plan (modo plan) → revisión adversaria

```text
historia en Markdown (web) ──► ronda del planificador: Claude Code en modo plan, checkout de solo lectura
                              │  plan .md + preguntas + subagentes (extraídos del transcript)
              respuestas ◄────┤  needs_answers
      (nueva ronda: resume    │
       o stateless)           └► plan_ready ──► revisión adversaria opcional (Codex)
                                                  └► hallazgos: aceptar / rechazar / devolver al planificador
                                 aprobar una versión concreta del plan
```

Todo queda en PostgreSQL: versiones de la historia y del plan, preguntas y respuestas por ronda, transcript completo, coste, tokens, modelos usados y hash + contenido del prompt y del esquema de cada ejecución. Plan y decisiones: [doc/handoffs/fase_idea_plan_revision.md](doc/handoffs/fase_idea_plan_revision.md); comportamiento real de los CLI: [doc/handoffs/spike_plan_mode.md](doc/handoffs/spike_plan_mode.md).

```sh
scripts/demo-plan.sh          # servidor + web + runner; abre http://localhost:$SERVER_API_PORT
scripts/spike-plan-mode.sh    # los CLI sin servidor
```

Flags útiles: servidor `--db-schema`, `--plan-models`, `--review-models`, `--max-rounds`, `--plan-budget-usd`, `--plan-timeout`, `--heartbeat-grace`, `--api-token`, `--api-read-token` (env `FORGE_API_READ_TOKEN`), `--runner-token`; runner `--claude-bin`/`--codex-bin` (autodetectados si se omiten), `--claude-models`, `--codex-models`, `--codex-args` (por defecto `--sandbox read-only`), `--plan-claude-args`, `--token`, `--progress=events|heartbeat|quiet` (lo que cuenta la consola mientras trabaja: eventos resumidos y latido, solo latido o solo inicio y fin), `--progress-interval` (silencio tras el que se escribe `still running`, 30 s), `--tool-output-limit` (bytes de salida de los tests que se suben al transcript por paso, 2 MiB). Desarrollo de la web: `cd web && npm run dev` (proxy de `/api` a `:$SERVER_API_PORT`). Puertos y arranque: [doc/uso_puertos_y_arranque.md](doc/uso_puertos_y_arranque.md).

Los tests de `internal/store`, `internal/planning` y los e2e de planificación de `internal/runner` necesitan `DATABASE_URL` (cada test crea y borra un esquema `test_*`); sin ella se omiten. Para usar el PostgreSQL compartido de la LAN: `DATABASE_URL="$FORGEARRAI_DATABASE_URL" scripts/demo-plan.sh` (no lances los tests contra él).

## Cuadernos (espacios de trabajo)

Todo el trabajo cuelga de un cuaderno (`space` en el código). Los cuadernos forman un árbol sin límite de profundidad: Personal › Empresa X › Plataforma › api…

- **Tipo** (`personal`, `company`, `product`, `service`, `library`…): es estructural y cerrado. `space.SuggestedParents` define qué padres encajan con cada tipo. Un anidamiento distinto se acepta y la respuesta lo avisa en `warnings`.
- **Etiquetas**: son libres, transversales e independientes del tipo. No se heredan.
- **Repositorios con rol** (`source`, `docs`, `specs`, `infra`, `design`, `other`): cada rol tiene como mucho un repositorio principal, y el primero que se añade lo es. No se heredan; la UI ofrece "copiar repositorios del padre". Las URL con credenciales se rechazan.
- **Ejecución**: un plan se implementa sobre el repositorio `source` principal del propio cuaderno, a partir de su `default_branch` (la rama destino: `main`, `master`, `production`…). El runner no lo clona: trabaja sobre el repositorio en el que se ejecuta, cuyo `origin` debe ser esa URL (si no lo es, o si el runner no está dentro de un repositorio, la ejecución falla de inmediato con `repo_mismatch`, sin reintento). Antes hace `git fetch --prune origin`. Las ejecuciones nuevas con código usan el ciclo `idea_branch_v1` (ver [Ramas por historia e integración explícita](#ramas-por-idea-integración-explícita-y-copia-local-limpia)): una rama por historia, una por Task y una integración que decide una persona; **nada llega al destino mientras se desarrolla**. Las ejecuciones restauradas sin ese campo conservan el ciclo `legacy_integrate` (integración automática con rebase y fast-forward, descrita en [Circuito](#circuito-implementación--tests--corrección)). Los repositorios `docs` y `specs` llegan al agente como contexto. Si no hay `source` ni `repo_path`, el runner trabaja sobre el repositorio donde se ejecuta. El `repo_path` de una historia, si lo tiene, sustituye al repositorio del cuaderno.
- **Rama de la historia** (en el ciclo heredado, de la ejecución): `forge/<slug>`, donde el slug sale del `proposed_branch` que propone el planificador en su ronda (aprobada) o, si no hay, del título de la historia. Se normaliza a ASCII en minúsculas (se quitan acentos, emojis y otros caracteres no ASCII) con las palabras unidas por `_`; si supera 40 caracteres se recorta por la última palabra completa y se añade `_yyyymmdd` (fecha de ejecución). Si ya existe una ejecución con esa rama (por ejemplo, al reejecutar tras `IMPLEMENTATION_FAILED`) se añade `_2`, `_3`… Si ni la propuesta ni el título dan un slug, la rama es `forge/<tarea>` (`forge/T-…`). No confundir con la rama de la historia (`branch`), que es la rama base de la que se parte. El planificador también propone un título, que la UI permite adoptar.
- **Tasks**: el planificador divide el plan en `tasks` ordenadas, sin máximo, y cada Task puede dividirse a su vez en `subtasks` (un solo nivel; un JSON antiguo con `units` se lee como Tasks sin Subtasks). Se puntúan las hojas (la Task sin Subtasks o cada Subtask): la política de selección asigna a cada una su complejidad (`low|medium|high`) y su motivo, su modelo (uno de los permitidos) y su esfuerzo (`low|medium|high|xhigh|max`). El planificador propone como `split_suggestions` las partes sin relación con el resto (la pestaña del plan permite crearlas como historias en borrador; nunca se crean solas). Al ejecutar, la ejecución recorre las Tasks en serie. Cada una se implementa en una sesión nueva con su modelo y esfuerzo (el modelo de la ejecución es el valor por defecto), se prueba y se corrige hasta `max_corrections` veces **por Task**; la siguiente parte del tip publicado de la historia y va al runner dueño del repositorio, por eso el primer paso exige un runner que tenga **todos** los modelos de la ejecución. En el ciclo `idea_branch_v1` cada Task trabaja en su rama `agent_yyyymmddThhmmss` y se publica en `forge/<slug>` como **un commit** titulado con la Task (ver más abajo); en el heredado, las Tasks comparten la rama y el worktree de la ejecución y el runner aplasta sus commits con `git reset --soft`, de modo que la rama termina con N commits para integrarla a mano (con una sola Task, fast-forward como siempre). El esfuerzo se pasa a Claude Code con `--effort <nivel>` si `claude --help` lo lista y, si no, con `--settings '{"effortLevel":"<nivel>"}'`. Un plan sin Tasks se ejecuta como antes, en una sola intervención.
- **Ciclos**: mover un cuaderno bajo sí mismo o bajo un descendiente se rechaza. Los movimientos se serializan en una transacción. Las consultas recursivas llevan `CYCLE`, así que un ciclo en los datos no las cuelga: se registra como error de integridad.

API: `GET/POST /api/v1/spaces` (filtros `parent_id`, `type`, `status`, `tag`, `tree`, `include_descendants`), `GET/PATCH/DELETE /api/v1/spaces/{id}`, `POST …/move`, `…/archive` (`{"cascade":true}`), `…/unarchive`, `GET/POST …/repositories`, `PATCH/DELETE …/repositories/{repoId}`, `PUT/DELETE …/tags/{tagId}`, `GET/POST /api/v1/tags`, `PATCH/DELETE /api/v1/tags/{id}` y `GET /api/v1/meta/space-types`. `GET /api/v1/stories?space_id=…&include_descendants=true` filtra las historias por cuaderno. La migración crea el cuaderno raíz "Personal" y mueve las historias que ya existían a Personal › Inbox.

## Implementación de un plan aprobado: estado, archivado, informes y ejecuciones

- **Estados**: `POST /api/v1/stories/{id}/execute` pasa la historia de `APPROVED` (o de `IMPLEMENTATION_FAILED`, para reintentar) a `IMPLEMENTING`. En el ciclo heredado, cuando la ejecución entrega (sin tests o con tests en verde) pasa a `DELIVERED` y se archiva (`archived_at`). Con una rama por historia la historia pasa a `READY_TO_INTEGRATE` (terminada y comprobada en `forge/<slug>`, sin tocar el destino), a `INTEGRATING` mientras corre una operación de integración y a `INTEGRATED` cuando el destino contiene el merge; solo entonces, o al archivarla a mano, se archiva. Mientras su ejecución espera a una persona (`WAITING_HUMAN`) la historia queda en `PAUSED`, con el motivo, y vuelve a `IMPLEMENTING` al responder. Si se bloquea, se cancela o el runner deja de enviar latidos más de `--heartbeat-grace` tras caducar su lease, pasa a `IMPLEMENTATION_FAILED` y no se archiva. Cancelar el run de una historia en pausa detiene la ejecución. Las transiciones están centralizadas en `planning.transitionImplementation`.
- **Selección fijada**: todo el camino previo a la ejecución usa la versión **activa** de la política de selección: la vista de las Tasks (`GET …/units/selection`), la corrección de puntuaciones, la decisión de excepciones, la aprobación y la ejecución. Si el plan se evaluó con otra versión, la selección se recalcula a partir de las puntuaciones guardadas (con sus ediciones) y se anota la versión evaluada en `assessed_policy_version`; así, lo que se revisa y aprueba es lo que se ejecuta. Al ejecutar, cada Task de la ejecución fija esa selección (`units[].selection`). Una excepción aprobada por una persona se conserva mientras la versión nueva la permita. Si alguna Task queda sin selección ejecutable, la ejecución se rechaza. Una persona la desbloquea desde la revisión del plan: puntuándola, decidiendo su excepción o retirando una excepción que ya no se permite (`withdraw_exception`). Esto vale también para el plan aprobado de una historia `APPROVED` o `IMPLEMENTATION_FAILED`, pero solo en las Tasks bloqueadas y solo con la acción que desbloquea cada estado. Una excepción pendiente solo se decide; una excepción no permitida o rechazada solo se retira, sin tocar puntuaciones ni riesgo; una Task sin puntuar se puntúa. Si el planificador nunca la evaluó (legacy), una persona fija su riesgo libremente, también en varias ediciones; si la evaluó, el riesgo aprobado solo puede subir. Una corrección que dejaría la Task `invalid` por sus propias puntuaciones y riesgo (puntuaciones sin un riesgo R0..R3) se rechaza sin guardar nada. Si solo la deja `invalid` su solicitud de excepción, porque la versión activa ya no la permite, la corrección se guarda y después se retira la excepción. La aprobación se mantiene. La auditoría registra la versión y el estado guardados antes del cambio. Publicar una versión nueva no cambia las ejecuciones ya creadas. Las Tasks de ejecuciones anteriores a la política se muestran como `legacy`.
- **Ejecuciones creadas con `POST /api/v1/executions`**: no pasan por la política y se tratan como Tasks legacy. No pueden traer `selection`, que solo fija el servidor. Los modelos que nombren (de la ejecución, de las Tasks, del resolutor de conflictos o fijados por su workflow) deben estar entre `--plan-models`, nunca `claude-fable-5-1`, y el esfuerzo se limita a `low`, `medium` o `high`.
- **Archivado**: `GET /api/v1/stories` excluye las archivadas salvo con `include_archived=true`; `status=A,B` filtra por estado. `POST /api/v1/stories/{id}/archive` y `…/unarchive` no cambian el estado. En la web, «Mostrar archivadas» se guarda en `?archived=1`.
- **Ejecuciones**: cada implementación es un run `kind=implementation` que sigue a su ejecución (`task_id`). La transcripción del agente se publica por `/runner/v1/events` (con credenciales enmascaradas). `GET /api/v1/runs?type=…&idea_id=…`, `GET /api/v1/runs/{id}` (con `implementation`: rama, commit, error e informe) y `GET /api/v1/runs/{id}/transcript?cursor=…`.
- **Informes**: uno por run, también si falla. El implementador escribe `report_md` en su handoff; si no lo hace, la plataforma lo genera a partir del handoff y de la transcripción. `GET /api/v1/stories/{id}/reports` (el más reciente primero) y `GET /api/v1/reports/{id}`.

## Ramas por historia, integración explícita y copia local limpia

Las ejecuciones nuevas con código usan el ciclo `idea_branch_v1` (`CreateTaskRequest.lifecycle`; las ejecuciones restauradas sin el campo son `legacy_integrate` y la UI las marca como «Integración heredada»). Todo es **local**: nunca hay push, PR ni despliegue.

```text
main (destino) ──────────────────────────────────────────────────────► merge --no-ff
   │ SHA exacto                                                        ▲   (publicar)
   └─ forge/<story> ◄─ squash U1 ◄─ squash U2 ◄─ …  (finalize_idea)     │
          ▲ publica cada Task como UN commit                         │
          └─ agent_yyyymmddThhmmss (rama y worktree de la Task; desaparecen al publicar)
                                                    forge/integrations/<op>  (candidata, comprobada)
```

- **Rama de la historia** `forge/<slug>`: se crea al ejecutar el plan desde el SHA exacto del destino (el `default_branch` del cuaderno o la `branch` de la historia). Se persiste en `story_branches` (generación, destino, SHA base, tip y estado `active|ready|integrated|superseded|abandoned|cleaned`). Si el nombre ya existe en el repositorio, el runner crea la rama de forma atómica con `_2`, `_3`… Cambiar el título de la historia no la renombra.
- **Rama de Task** `agent_yyyymmddThhmmss` (UTC): nace del tip **publicado** de la historia, con worktree propio en `<workdir>/executions/<ejecución>/tasks/<n>/worktree` (un runner anterior lo dejó en `tasks/<tarea>/units/<n>`, y se sigue usando ahí). Implementador, adversario y corrector comparten rama. Tras cada intervención, `guardRefs` comprueba que no se movieron la rama de la historia, el destino ni los remotos; si pasó, la entrega es inválida y la referencia se restaura con compare-and-swap.
- **Publicar la Task (squash)**: `git merge --squash` de la rama de la Task en un worktree aislado sobre el tip esperado de la historia. El commit tiene un solo padre, el título de la Task y los trailers `Forge-Story`, `Forge-Task`, `Forge-Operation`, `Forge-Source-Branch` y `Forge-Source-Tip`. La historia avanza por compare-and-swap, serializado por un lease por rama de historia. Sin cambios se registra `no_changes` (no hay commit vacío). Después desaparecen la rama `agent_…` y su worktree; el tip privado queda en `refs/forge/stories/<story>/tasks/<op>` hasta archivar. Si falla, se pausa o se cancela, se conserva todo.
- **Final de la historia**: `finalize_idea` aplica su punto de control sobre el tip de la historia, en un worktree aparte. Una reparación se publica también por squash. Con la evidencia vigente la historia pasa a `READY_TO_INTEGRATE`; no se archiva.
- **Integración historia → destino** (`merge --no-ff`, siempre un merge de dos padres: el destino primero, la historia después, aunque fuera posible un fast-forward). Es una operación (`integration_operations`) en dos pasos que decide una persona:
  1. **Preparar**: crea la rama candidata `forge/integrations/<op>` en un worktree dedicado y la comprueba con el punto de control `integration`. Si la historia ya está en el destino, o el árbol resultante es el del destino, termina en `no_changes`. Ante un **conflicto** lanza al resolutor; un error operativo se registra como diagnóstico sin invocar al LLM.
  2. **Integrar**: publica **exactamente** esa candidata. Recibe `candidate_sha`, `expected_revision` y la cabecera `Idempotency-Key`, y avanza el destino por compare-and-swap. Si el destino o la historia se movieron, la candidata queda `stale` y hay que prepararla de nuevo; si el destino está abierto en un árbol con cambios locales, la publicación se retiene (la candidata sigue lista) y esos cambios no se tocan.
  3. **Cancelar**: borra la candidata y su worktree y conserva la rama de la historia.
  4. **Ignorar e integrar** (`POST /api/v1/stories/{id}/integrations/{op}/override`, cuerpo `candidate_sha`, `expected_revision`, `reason` y opcionalmente `author`): una operación `failed` con candidata (por un check del punto de control, p. ej. un review con hallazgos, o por cualquier otra causa) se puede integrar igualmente. El motivo es obligatorio. La operación vuelve a `ready` y, salvo `?publish=false`, se publica por el camino normal (compare-and-swap, lease, `Idempotency-Key`). **Los checks siguen fallidos**: el informe de mergeado queda abierto de nuevo, conserva lo que falló, y añade quién decidió, cuándo, por qué y qué había informado la operación. Nunca se muestra en verde. No es la urgencia: esa solo omite las pruebas de publicación de Tasks. Solo no se puede ignorar un fallo anterior a la candidata (sin merge que integrar), p. ej. un error de git.
  5. **Task de corrección** (`POST …/integrations/{op}/correction`, cuerpo `title`, `spec` y opcionalmente `model` y `effort`): para una operación `failed` o `stale` de una historia lista para integrar (una `ready` se cancela antes). Primero se **mezcla el destino en la rama de la historia** con una acción mecánica sin IA (`sync_target`: `git merge-tree` + `commit-tree`, autor y fechas del tip de la historia, compare-and-swap, bajo el lease de la rama), de modo que la Task parte del estado en el que falló la integración y las pruebas se reproducen. La ejecución no se toca hasta que el merge existe; si se detiene en conflictos, la historia ha cambiado o la acción falla, queda el informe `sync_target` y la historia sigue lista para integrar. Si el merge existe, se añade la Task `fix-N` (máximo 3 por ejecución) a la misma ejecución y rama, la evidencia de la etapa final y de la integración se invalida y se repite el ciclo normal (pruebas, review, `publish_unit`, `finalize_idea`); la historia vuelve a `IMPLEMENTING` con un run nuevo y, al terminar, se prepara una integración nueva. La fallida queda como historial. En la web, el diálogo trae título y especificación precargados con el fallo y su salida.
  6. **Pruebas fallidas**: si fallaron pruebas (`unit`, `system`, `mutation`) en el candidato, el panel muestra una alerta roja, propone la Task de corrección y esconde «Ignorar e integrar» tras una confirmación reforzada; el servidor exige `acknowledge_failing_tests` en el override.
  7. **Comentarios** (`GET|POST …/integrations/{op}/comments`): texto libre de una persona sobre la operación, en cualquier estado (las credenciales se enmascaran). El informe final copia los de antes de cerrarse; después se siguen listando en la API.
  8. **Transcripción** (`GET …/integrations/{op}/transcript?cursor=`): las líneas del runner (preparar, publicar, cancelar: merge, SHAs, conflictos, resultado, diagnóstico) y las de las ejecuciones de la operación (pruebas del punto de control, review, resolutor), también tras fallar. El panel de integración las muestra y las `executions` de la ejecución llevan el campo `operation`.

  Al terminar en `INTEGRATED` (o `no_changes`) la historia se archiva sola y se encola la limpieza. Un intento fallido no cambia `READY_TO_INTEGRATE`. Los puntos de control de la operación (`candidate_created → checked → ref_advanced → completed`) permiten reconciliarla tras una caída sin publicar dos veces.
- **Resolutor de conflictos**: rol `conflict-resolver` con el prompt `conflict-resolver@2` (Sonnet por defecto, fijados en cada ejecución desde el registro de roles; `@1` sigue publicada y la conservan las ejecuciones que la fijaron). Trabaja en el worktree de la candidata, a mitad del merge: edita archivos e índice, **sin commit ni mover referencias**. Reparte el trabajo de pruebas: compila y ejecuta solo las pruebas de los paquetes que toca; la suite completa la ejecuta el gate sobre la candidata. El runner verifica que no quedan entradas sin resolver, los padres del commit y el diff completo (un cambio fuera de los archivos en conflicto, p. ej. renumerar una migración o adaptar una firma, se acepta si la resolución se sostiene: se registra, se avisa si el agente no lo justificó y la revisión adversaria lo recibe) y hace el commit él mismo. Después pasan las pruebas del punto de control y una revisión adversaria, que nunca se omite sobre una resolución. Hay presupuesto de intentos y de tiempo; los binarios, la ambigüedad y el límite agotado pausan para una persona (`POST …/respond`). Si la resolución compila y pasa sus pruebas pero el adversario le pone hallazgos, la candidata **se conserva** y la pausa (`review_findings`) deja aceptarla (`approve`: se ejecuta el resto del punto de control, el review sigue fallido en la evidencia y la decisión queda en el informe), pedirla otra vez con presupuesto nuevo o cancelar.

### Pruebas por punto de control (`gates`, schema 4)

Un workflow v4 declara qué tipos de prueba se pasan al publicar una Task, al finalizar la historia y al integrar. El schema 4 **rechaza** el paso `integrate` (`integrate_removed`) y añade los pasos de cierre `publish_unit` (etapa `unit`) y `finalize_idea` (etapa `final`); un `DuplicateFlowVersion` que aún contenga `integrate` no puede publicarse.

**Schema 5** (vocabulario ágil): igual que el schema 4, pero la etapa que se repite se llama `task` (antes `unit`), los pasos de cierre `publish_task` y `finalize_story` (antes `publish_unit` y `finalize_idea`), las puertas del mismo nombre en `gates` y la sesión y el modelo `"task"` (antes `"unit"`). Los schemas 1 a 4 se siguen leyendo: las versiones publicadas no se tocan y se interpretan con los nombres nuevos al cargarlas; el schema 5 no acepta los antiguos. Los checks conservan el tipo y el ámbito `unit`.

```json
"gates": {
  "publish_unit":  {"check_types": ["unit"], "skip_if_tree_tested": true, "allow_urgent_skip": true},
  "finalize_idea": {"check_types": ["unit", "system", "mutation", "review"], "skip_if_tree_tested": true},
  "integration":   {"check_types": ["unit", "system", "mutation", "review"], "skip_if_tree_tested": true}
}
```

| Punto de control | Por defecto (si el workflow omite `gates`) |
|---|---|
| `publish_unit` | Solo los checks `unit`; nada de mutación, sistema ni integración. |
| `finalize_idea` | Los checks `final` obligatorios según el perfil. |
| `integration` | Todos los checks obligatorios según el perfil. |

- `check_types` filtra por `type` los checks declarados en `checks`; un tipo sin productor en el workflow es un error de validación.
- **`skip_if_tree_tested`**: si el árbol del candidato (`git rev-parse <c>^{tree}`) es el de un commit con evidencia vigente del check y el `config_hash` coincide, la evidencia se reutiliza con el motivo `tree_identical` y la herramienta no se vuelve a ejecutar. En el squash de una Task es el caso normal (mismo contenido que el tip probado). En la integración solo ocurre si el destino no se movió desde la base de la historia; si se movió, el árbol del merge es otro y las pruebas se ejecutan.
- Los checks `review` no se repiten en el squash; en la integración se repiten si hubo resolución de conflictos o el árbol cambió.
- **Integrar sin review cuando no hay conflictos**: declara `"integration": {"check_types": ["unit", "system"], "skip_if_tree_tested": true}` (sin `review`). Una candidata sin conflictos solo pasa las pruebas; si intervino el resolutor, el review se añade siempre, sea cual sea la lista. Se configura desde el editor de gates del workflow, no en cada integración.
- **Urgencia** (`urgent_skip_publish_checks`, al ejecutar la historia con `POST /api/v1/stories/{id}/execute` o después con `PATCH /api/v1/executions/{id}`): omite solo las pruebas de `publish_unit`, y solo si el workflow lo permite (`allow_urgent_skip`). Queda registrado con quién y cuándo, la evidencia es `skipped` con el motivo `urgent_skip` (nunca verde: sin evidencia verde sobre el squash la ejecución termina `DELIVERED`, no `TESTS_GREEN`) y el informe lo muestra como «pruebas omitidas por urgencia». No afecta a las pruebas del ciclo de la Task, a `finalize_idea` ni a la integración.

### Informes de mergeado

Cada operación (publicar una Task, reparar, integrar y limpiar) deja un informe, también si falla, se cancela, queda obsoleta o no cambia nada. Es provisional mientras dura y final e inmutable al terminar. Su contenido sale solo del estado de la plataforma: si se modificó el destino, que la operación es local (sin push ni despliegue), los SHAs (también los tips privados) y, por cada check, si se ejecutó, se reutilizó por `tree_identical` o se omitió por urgencia, con el árbol y la configuración. La narrativa del agente aparece marcada como tal. Formatos JSON y Markdown, enlazados al informe de implementación.

### Limpieza de la copia local

Archivar una historia (a mano, al integrarse o al entregarse una ejecución heredada) deja su limpieza `pending` en la misma transacción y encola `cleanup_idea` en el runner del repositorio, cuando ninguna de sus ejecuciones tiene pasos en curso. Es idempotente y su estado (`pending|done|failed`) se ve en la UI y en `IdeaView.cleanup`; archivar de nuevo repite una fallida.

- **Elimina**: los worktrees de la historia (Tasks, candidatas, comprobaciones, el de una ejecución heredada y el checkout de planificación), las ramas `agent_…` y `forge/integrations/<op>`, las referencias `refs/forge/stories/<story>/…` (y las antiguas `refs/forge/ideas/<story>/…`) y `refs/forge/abandoned/<ejecución>/…`, y la rama `forge/<slug>` si ya está contenida en el destino.
- **Historia archivada sin integrar**: conserva **solo** su rama `forge/<slug>` (y las generaciones `superseded` no integradas).
- **Salvaguardas**: nunca toca el destino ni lo que no pertenezca a la historia (la pertenencia se valida contra las tablas); si un worktree está sucio, sus archivos se registran en el informe antes de forzar el borrado; desarchivar no recrea nada. El historial queda en `git log` y en los informes.

### API

Con el bearer `--api-token`:

| Método y ruta | Para qué |
|---|---|
| `POST /api/v1/stories/{id}/execute` | Ejecuta el plan; admite `urgent_skip_publish_checks`. |
| `PATCH /api/v1/executions/{id}` | Activa o desactiva la urgencia (`urgent_skip_publish_checks`, `reason`). |
| `POST /api/v1/stories/{id}/integration/prepare` | Prepara la candidata (acepta `Idempotency-Key`). |
| `GET /api/v1/stories/{id}/integrations/{integration_id}` | Estado de la operación. |
| `POST …/integrations/{integration_id}/publish` | Integra la candidata (`candidate_sha`, `expected_revision`, `Idempotency-Key`). |
| `POST …/integrations/{integration_id}/cancel` | Cancela y borra la candidata. |
| `POST …/integrations/{integration_id}/respond` | Respuesta de una persona al resolutor. |
| `GET /api/v1/stories/{id}/merge-reports` | Informes de la historia. |
| `GET /api/v1/merge-reports/{id}` | Un informe; `?format=md` lo descarga en Markdown. |

En la web, el panel de integración (preparar, integrar, cancelar, responder al resolutor), los informes de mergeado, el conmutador de urgencia, el editor de `gates` en los workflows v4 y el estado de la limpieza están en el detalle de la historia y de la ejecución.

Los tests de extremo a extremo con repositorios git reales (`internal/runner/idea_e2e_test.go`) recorren una historia desde sus Tasks hasta la copia local limpia, con fallos inyectados: destino movido, destino con cambios locales, candidata obsoleta, cancelación, conflicto con el resolutor y urgencia. Diseño y decisiones: [doc/handoffs/ramas_idea_integracion_explicita.md](doc/handoffs/ramas_idea_integracion_explicita.md).


## Trazabilidad de las llamadas

Cada llamada a un LLM y cada comando de herramienta queda en `llm_calls` y `command_runs`, con coste, tokens (los del CLI y una estimación `chars4-v1`, por separado), su rol, su intento y sus referencias. Se consulta por `GET /api/v1/stories/{id}/trace` y `GET /api/v1/executions/{id}/trace`, con un token de solo lectura (`--api-read-token`). Solo cubre lo ejecutado tras el despliegue. Detalle, endpoints y límites de la estimación: [doc/trazabilidad.md](doc/trazabilidad.md).

## Elaboración de historias con IA

Una conversación de elaboración por historia. Cada mensaje lanza un turno de solo lectura (kind `elaborate`) que no planifica ni cambia el estado de la historia. Cada propuesta de la IA (`draft_md`) se **guarda sola como versión nueva** de la historia, si está abierta; no hace falta aplicarla. Con el bearer `--api-token`:

| Método y ruta | Para qué |
|---|---|
| `GET /api/v1/stories/{id}/chat` | Conversación, mensajes, borradores y prompt efectivo. |
| `POST /api/v1/stories/{id}/chat` | Crea la conversación (`tool`, `model`, `prompt_override`, `skill_key`). `skill_key` elige la skill elaboradora de esta historia en lugar de la del cuaderno. |
| `POST …/chat/messages` | Envía un mensaje y lanza el turno (`content_md`, `tool`, `model`; acepta `Idempotency-Key`). |
| `POST …/chat/messages/{mid}/retry` | Reintenta un turno fallido o cancelado, solo si es el último de la conversación (acepta `Idempotency-Key`). |
| `POST …/chat/messages/{mid}/cancel` | Cancela el turno y su run. |
| `POST …/chat/drafts` | Guarda un borrador editado (`content_md`). La web no usa esta ruta. |
| `POST …/chat/drafts/{did}/apply` | Aplica un borrador como nueva versión (`expected_version` opcional). La web no usa esta ruta. |
| `PUT …/chat/prompt` | Cambia el prompt: exactamente uno de `update_to_version`, `override_md`, `clear_override` o `skill_key`. `skill_key` pasa a otra skill elaboradora (su última versión publicada) y quita el prompt propio de la historia. |
| `GET /api/v1/spaces/{id}/elaboration-prompt` | Prompt de elaboración del cuaderno y su origen. |
| `PUT /api/v1/spaces/{id}/elaboration-prompt` | Fija la clave del prompt del cuaderno (`key`, `null` para heredar). |

Un turno de elaboración en curso hace responder `conflict` a `POST /versions` y a lanzar rondas o revisiones. Un run de plan o revisión activo impide lanzar un turno (`conflict`). Diseño, decisiones y verificación manual: [doc/handoffs/fase_elaboracion_historia.md](doc/handoffs/fase_elaboracion_historia.md).

## Puntuación de Tasks y selección de modelos

El modelo, el esfuerzo y el presupuesto de cada Task los decide una **política de selección** global, versionada (borrador → publicada, inmutable) y configurable en la vista «Política de selección». El planificador solo puntúa cada Task (cuatro factores de 0 a 2 puntos, con motivo), evalúa su riesgo R0–R3 y, si hace falta, pide una excepción. El servidor calcula la banda, el modelo y el esfuerzo; una excepción queda pendiente hasta que una persona la aprueba o la rechaza. Una persona también puede corregir las puntuaciones antes de ejecutar (motivo obligatorio, auditado).

Al crear la ejecución se fija en cada Task la selección efectiva (versión de la política, puntuaciones, banda, modelo, esfuerzo, presupuesto, excepción y salvaguardas). Publicar una política nueva no cambia las ejecuciones existentes. El presupuesto por Task se impone en la CLI (`--max-budget-usd`, tiempo máximo) y en el circuito (umbrales al 50, 80 y 100 %; al 100 % la ejecución pausa con commit WIP y solo se reanuda con una ampliación explícita). Las ejecuciones anteriores a la política se muestran como `legacy` y no se cortan por presupuesto.

Lo que realmente imponen el runner y el circuito, y lo que no (por ejemplo, los modelos de los subagentes solo se detectan después), está en [doc/puntuacion_tareas_y_seleccion_modelos.md](doc/puntuacion_tareas_y_seleccion_modelos.md). Ese documento describe también la validación de la política, las tablas, la compatibilidad y la API.

## Circuito implementación → tests → corrección

El diagrama describe el ciclo **heredado** (`legacy_integrate`), con integración automática. En el ciclo `idea_branch_v1` el paso `[integrate]` no existe: la ejecución termina con `finalize_idea` y la integración es una operación aparte.

```text
POST /api/v1/executions
  → implement (Claude Code, sesión nueva) → commit + handoff
  → tests sobre el commit entregado
      ├─ tests_passed   → [integrate] → TESTS_GREEN (pendiente de revisión humana)
      ├─ tests_failed   → fix (claude --resume, misma sesión) → tests …
      │                   hasta max_corrections → WAITING_HUMAN (límite)
      └─ execution_error → BLOCKED_EXECUTION_ERROR
  (sin test_command: implement → [integrate] → DELIVERED)

[integrate] solo con "integrate": true (ejecuciones creadas desde una historia con repositorio), en un runner
con la capacidad integrate-checked (sin él, la ejecución espera). Sin IA y sin push; integration_state
sigue las fases preparing → checking → advancing → done:
  INTEGRATING → prepare (runner dueño): rebasa el único commit sobre la punta de la base local, sin moverla
      ├─ candidato = entrega (la base no se movió) → se conserva la evidencia → advance
      ├─ candidato rebasado → se repiten sobre él las comprobaciones de herramienta (alcance integration);
      │     la revisión se conserva si su patch-id es el del commit revisado, si no se repite → advance
      │     └─ falla una → WAITING_HUMAN (límite) y la base no se mueve; retry vuelve a preparar
      ├─ >1 commit o conflicto/árbol sucio → queda la rama forge/<slug> (modo rama, con motivo)
      └─ fallo real → BLOCKED_FAILURE
  advance: compare-and-swap de la base desde la punta preparada; se borran rama y worktree
      └─ la base se movió → se prepara de nuevo (hasta 3 veces; luego WAITING_HUMAN)
```

Una entrega del agente solo es válida si se cumplen tres condiciones:
- hay un commit nuevo en la rama `forge/<slug>`;
- el worktree queda limpio;
- el handoff JSON, escrito en `$FORGE_HANDOFF_PATH`, nombra ese commit.

Las correcciones van al runner que tiene la sesión.

### Pausas: `WAITING_HUMAN`

La ejecución se pausa, sin encolar nada (el runner sigue con otras ejecuciones), cuando el agente escribe un handoff `"outcome": "needs_human"` con `questions` o `redesign_request`, cuando el workflow llega a un paso `human` o cuando se agota un tope de correcciones o intentos. `pause` describe el motivo (`questions`, `redesign`, `limit`, `gate`) y `pause_history` guarda las anteriores con su respuesta.

```sh
curl -X POST localhost:$SERVER_API_PORT/api/v1/executions/<id>/respond -H 'Content-Type: application/json' \
  -d '{"answers": ["Postgres", "8080"]}'      # preguntas: una respuesta por pregunta
# {"decision": "reject", "note": "…"}  rediseño: seguir con el plan
# {"decision": "continue"}             rediseño: nuevo plan y seguir desde la Task afectada
# {"decision": "restart"}              rediseño: nuevo plan y ejecución nueva desde la rama base
# {"decision": "approve"}              paso human: continuar
# {"decision": "retry"}                tope: nuevo presupuesto y se envía la corrección pendiente
# {"decision": "stop"}                 cualquiera: la ejecución termina bloqueada
```

Las respuestas y el rechazo de un rediseño reanudan la misma sesión del agente en el runner que la tiene, en el commit donde se detuvo. `409` si la ejecución no está esperando.

Aceptar un rediseño (`continue` o `restart`) cierra el run de implementación (`cancelled`, `error_kind: redesign`), devuelve la historia a `PLANNING` con una ronda nueva cuya nota es la propuesta (aunque supere `max_rounds`) y deja la ejecución en `AWAITING_PLAN`, sin encolar nada. Con `continue` el planner recibe las Tasks ya hechas para conservarlas. Mientras se planifica, `continue`/`restart` cambian la elección (`redesign_mode`) y `stop` la detiene; cancelar la historia también. Al aprobar el plan nuevo:

- `continue`: la misma ejecución conserva las Tasks completadas y sus commits, y sustituye las restantes (las del plan cuyo id no es de una Task hecha) desde la Task afectada, en sesión nueva, sobre el último commit verde. El runner devuelve el worktree a ese commit (`reset_to`; lo abandonado queda en `refs/forge/abandoned/<tarea>/`). `replans` anota cada cambio, con avisos si el plan modifica o quita Tasks hechas. Se abre un run nuevo. Requiere Tasks: sin ellas, solo `restart`.
- `restart`: se crea una ejecución nueva sobre la rama base y la anterior queda `SUPERSEDED` (`superseded_by`).

Con una rama por historia: `continue` conserva los squashes ya publicados en `forge/<slug>` (con aviso si la configuración de sus checks cambió) y descarta las ramas de Task sin publicar; `restart` abre una **nueva generación** de la rama de historia (la anterior pasa a `superseded` y solo se conserva si no está integrada, al archivar).

### Demo

```sh
scripts/demo.sh                      # Claude acierta a la primera
SCENARIO=correction scripts/demo.sh  # un test de aceptación externo fuerza una corrección
bin/runner watch --workdir /tmp/forge-runner   # en otra terminal
```

`CLAUDE_BIN` elige el ejecutable de Claude Code. Por defecto se usa `claude` del `PATH` o, si no está, el binario de la extensión de VS Code.

### Retirada del historial operativo anterior

Con la migración de `step_attempts` ya aplicada (el comando no migra: arranca el servidor una vez antes), el historial de las ejecuciones anteriores (transcripts sin intento, pasos y pausas de las ejecuciones) se retira a mano, con el servidor parado y una copia de seguridad de la base de datos:

```sh
go run ./cmd/server legacy-history-cleanup --dry-run   # solo recuentos
go run ./cmd/server legacy-history-cleanup             # borra
```

Es idempotente. Antes y después comprueba que cada historia carga (historia, versiones, planes, preguntas, respuestas, informes, informes de merge y progreso); si algo falla antes, no cambia nada. Termina las ejecuciones activas antiguas (ejecuciones anteriores a la migración sin intentos, o no terminadas aunque ya tengan alguno; runs `implementation` sin ejecución o con ejecución inexistente; work items a `FAILED`, ejecuciones a `BLOCKED_FAILURE`, historias `IMPLEMENTING`/`PAUSED` a `IMPLEMENTATION_FAILED`, integraciones en curso a `failed` con la historia otra vez en `READY_TO_INTEGRATE`) y no encola nada. Borra los `run_events` de runs `implementation` sin intento y vacía `executions`, `pause_history` y el progreso del workflow de las ejecuciones anteriores terminadas (las de historias aún integrables, y las que ya tienen intentos, conservan su estado; de estas últimas, el paso que corría queda como fallido); cierra los intentos que quedaban abiertos de lo que termina; conserva las Tasks y no borra ninguna fila de `runs`, planes, preguntas, respuestas, informes ni selecciones.

### Arranque manual

```sh
go run ./cmd/server --listen ":$SERVER_API_PORT"
go run ./cmd/runner worker --server "$CLIENT_API_URL" --id runner-local
go run ./cmd/runner watch
curl -X POST localhost:$SERVER_API_PORT/api/v1/executions -H 'Content-Type: application/json' -d '{
  "repo_path": "/ruta/al/repo",
  "spec": "Qué implementar",
  "test_command": ["go", "test", "-json", "-count=1", "./..."],
  "evaluator": "go-test-json",
  "max_corrections": 3
}'
curl localhost:$SERVER_API_PORT/api/v1/executions/<id>
```

Sin `spec`, la ejecución solo ejecuta `test_command` sobre `base_ref`.

Evaluadores disponibles:
- `go-test-json` distingue un test fallido (`test`) de un fallo de compilación (`build`).
- `exit-code` marca como `ambiguous` cualquier código distinto de cero.

Claude Code se lanza con `--dangerously-skip-permissions`; el contenedor de desarrollo hace de sandbox. Se puede cambiar con `--claude-args`.

Para desplegar el servidor (con el runner que ofrece) en una VM de test o de producción (`scripts/deploy/deploy.sh --env test|prod`), volver atrás e instalar o recuperar runners, ver la guía [doc/despliegue.md](doc/despliegue.md).

## Identidad del runner y asignación a un proyecto

Al arrancar, `runner worker` averigua quién es y lo registra en el servidor, que resuelve el cuaderno (el «proyecto») para el que trabaja.

| Nivel | ID | Dónde vive |
|---|---|---|
| Devcontainer | UUIDv7 | `FORGEARRAI_DEVCONTAINER_ID`, `/etc/forgearrai/devcontainer.uuid` o `$HOME/.forgearrai/devcontainer.uuid`. Lo crea el primer agente, de forma atómica (`link()`); se prefiere `/etc` porque `$HOME` puede compartirse por bind mount. `runner devcontainer-id` ejecutado como root (instalador, login) crea el de `/etc`. |
| Copia de trabajo | sha256(devcontainer + raíz git) | Se calcula. |
| Instancia | UUIDv7 | `<raíz git>/.forgearr/instances/<id>.json` (con `role`), excluido en `.git/info/exclude`. Un `flock` sobre `<id>.lock` garantiza un runner vivo por instancia. `--instance`/`FORGEARRAI_INSTANCE_ID` fija una; si no, se reutiliza la libre más antigua o se crea otra. `--role` guarda la función. |
| Runner | UUIDv7 | Nuevo en cada arranque, solo en memoria (y en el lock mientras vive). |
| Repositorio | `host/owner/repo` | Remote `origin` (o el primero) normalizado: sin esquema, usuario, puerto ni `.git`, en minúsculas. Las URL se envían y registran siempre sin credenciales (`pkg/gitremote`). |

- **Registro**: `POST /runner/v1/runners/register`; latido `POST /runner/v1/runners/{id}/heartbeat` cada `heartbeat_interval_s` (`--runner-heartbeat-interval` en el servidor, 30 s); `POST …/deregister` en SIGTERM/SIGINT. Un runner pasa a offline al perder 3 latidos (se calcula al listar).
- **Versión y descarga del runner**: `GET /runner/v1/version` devuelve `{version, major, runners:[{os,arch,sha256,size,path}]}` (`major` es `null` en un servidor `dev`; `runners` va vacía si no hay binario) y `GET /runner/v1/runner-binary/linux/amd64` descarga el binario con `X-Checksum-Sha256` (404 `runner_binary_not_found` si no lo hay o para otra plataforma). Ambos exigen el token de runner. El servidor busca `runner-linux-amd64` junto a su ejecutable, o en `--runner-dir` (`FORGEARRAI_RUNNER_DIR`).
- **Trabajo según la versión**: un servidor con versión solo da trabajo (`next-action`) a runners de su misma versión mayor y, si se actualizan solos, de su versión exacta (409 `runner_version_incompatible` o `runner_update_required`); un servidor `dev` no restringe. Ver [doc/despliegue.md](doc/despliegue.md#versiones-de-runner-y-servidor).
- **Autoactualización**: un runner con versión instalado como `<home>/releases/<versión>/runner` + `<home>/current` se actualiza a la versión del servidor entre acciones y se relanza con la misma instancia; `--self-update=false` (`FORGEARRAI_RUNNER_SELF_UPDATE`) lo desactiva. Ver [Autoactualización del runner](doc/despliegue.md#autoactualización-del-runner).
- **Resolución**: el cuaderno cuyo repositorio `source` principal tiene la misma clave (si varios la comparten, el más antiguo) o, si no, el cuaderno al que se vinculó la instancia. Si no hay ninguno, el runner queda **sin asignar**: sigue conectado y visible pero no coge trabajo (`--require-project=false` mantiene el comportamiento anterior; los scripts de demo lo usan). Un servidor sin registro (sin base de datos) no bloquea al runner.
- **Absorción** (manual): en la web, «Runners» → «Absorber», o `runner attach <cuaderno> [--instance …]`, o `POST /api/v1/spaces/{id}/absorb-runner {runner_id | instance_id}`. El cuaderno no puede tener repositorio `source` (409) y el repositorio no puede ser ya el `source` de otro cuaderno (409). El remote pasa a ser el `source` principal del cuaderno y la instancia queda vinculada; sin remote, solo se vincula la instancia. A partir de ahí cualquier runner de ese repositorio se asigna solo.
- **Listados**: `GET /api/v1/spaces/{id}/runners` (árbol devcontainer → copia → instancia → runner, pestaña «Runners» del cuaderno), `GET /api/v1/runners?unassigned=true` (vista «Runners sin asignar»; sin el parámetro, la ruta sigue devolviendo los runners vistos por la cola) y `GET /api/v1/runner-processes` (todos los runners en línea).
- **CLI**: `runner whoami`, `runner instances` (estado del lock de cada instancia), `runner attach`, `runner devcontainer-id`. `--id` es ahora opcional: por defecto el runner se identifica ante la cola con su `instance_id`, que sobrevive a los reinicios (las correcciones van al runner que tiene la sesión).
- Si llega un registro con un `instance_id` vivo en otra copia de trabajo (un `.forgearr/` copiado), el servidor responde 409 `instance_conflict` y el runner descarta esa instancia y crea otra.

## Pendiente

- Autenticación del runner y JWT del agente.
- Autenticación de agente (`internal/auth`, sin conectar): los skips de sus tests enlazan [doc/historias_pendientes/jwt_agente.md](doc/historias_pendientes/jwt_agente.md).
- El resto de pendientes, con su historia, en [doc/historias_pendientes/](doc/historias_pendientes/README.md).
- Retiradas (sustituidas por historias, units y flows): rutas `/api/v1/features/*` y `/runner/v1/checkpoint`, y los paquetes `feature`, `plan` y `progress`. Ver [doc/auditoria_pendientes.md](doc/auditoria_pendientes.md).
