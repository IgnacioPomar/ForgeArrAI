# dor

Procesos Go descritos en `doc/`:

- `cmd/server`: control plane HTTP. Expone la API del runner (`/runner/v1/*`), la fase de planificación (`/api/v1/ideas`, `/api/v1/runs`) y una API mínima de tareas (`/api/v1/tasks`). Con `DATABASE_URL` usa PostgreSQL: todas las tablas, también el historial de migraciones de goose, viven en el esquema `forgearrai` (`--db-schema` o `FORGEARRAI_DB_SCHEMA`), que se crea y migra al arrancar. Sirve la web de `web/dist`; sin ella la cola vive en memoria y la planificación está desactivada. Las tareas de desarrollo se persisten en la tabla `tasks` y se restauran al arrancar; sin `DATABASE_URL` viven en memoria.
- `cmd/runner`: binario con dos modos.
  - `runner worker`: pide trabajo, mantiene el lease y ejecuta agente y herramientas en un worktree por tarea.
  - `runner watch`: visor de terminal con dos paneles (agente y herramientas). Cerrarlo no detiene el worker.
- `pkg/contracts` y `pkg/client`: tipos de protocolo y cliente compartidos, sin dependencia del servidor.

## Idea → plan (modo plan) → revisión adversaria

```text
idea en Markdown (web) ──► ronda del planificador: Claude Code en modo plan, checkout de solo lectura
                              │  plan .md + preguntas + subagentes (extraídos del transcript)
              respuestas ◄────┤  needs_answers
      (nueva ronda: resume    │
       o stateless)           └► plan_ready ──► revisión adversaria opcional (Codex)
                                                  └► hallazgos: aceptar / rechazar / devolver al planificador
                                 aprobar una versión concreta del plan
```

Todo queda en PostgreSQL: versiones de la idea y del plan, preguntas y respuestas por ronda, transcript completo, coste, tokens, modelos usados y hash + contenido del prompt y del esquema de cada ejecución. Plan y decisiones: [doc/handoffs/fase_idea_plan_revision.md](doc/handoffs/fase_idea_plan_revision.md); comportamiento real de los CLI: [doc/handoffs/spike_plan_mode.md](doc/handoffs/spike_plan_mode.md).

```sh
scripts/demo-plan.sh          # servidor + web + runner; abre http://localhost:$SERVER_API_PORT
scripts/spike-plan-mode.sh    # los CLI sin servidor
```

Flags útiles: servidor `--db-schema`, `--plan-models`, `--review-models`, `--max-rounds`, `--plan-budget-usd`, `--plan-timeout`, `--heartbeat-grace`, `--api-token`, `--runner-token`; runner `--claude-bin`/`--codex-bin` (autodetectados si se omiten), `--claude-models`, `--codex-models`, `--codex-args` (por defecto `--sandbox read-only`), `--plan-claude-args`, `--token`, `--progress=events|heartbeat|quiet` (lo que cuenta la consola mientras trabaja: eventos resumidos y latido, solo latido o solo inicio y fin), `--progress-interval` (silencio tras el que se escribe `still running`, 30 s), `--tool-output-limit` (bytes de salida de los tests que se suben al transcript por paso, 2 MiB). Desarrollo de la web: `cd web && npm run dev` (proxy de `/api` a `:$SERVER_API_PORT`). Puertos y arranque: [doc/uso_puertos_y_arranque.md](doc/uso_puertos_y_arranque.md).

Los tests de `internal/store`, `internal/planning` y los e2e de planificación de `internal/runner` necesitan `DATABASE_URL` (cada test crea y borra un esquema `test_*`); sin ella se omiten. Para usar el PostgreSQL compartido de la LAN: `DATABASE_URL="$FORGEARRAI_DATABASE_URL" scripts/demo-plan.sh` (no lances los tests contra él).

## Cuadernos (espacios de trabajo)

Todo el trabajo cuelga de un cuaderno (`space` en el código). Los cuadernos forman un árbol sin límite de profundidad: Personal › Empresa X › Plataforma › api…

- **Tipo** (`personal`, `company`, `product`, `service`, `library`…): es estructural y cerrado. `space.SuggestedParents` define qué padres encajan con cada tipo. Un anidamiento distinto se acepta y la respuesta lo avisa en `warnings`.
- **Etiquetas**: son libres, transversales e independientes del tipo. No se heredan.
- **Repositorios con rol** (`source`, `docs`, `specs`, `infra`, `design`, `other`): cada rol tiene como mucho un repositorio principal, y el primero que se añade lo es. No se heredan; la UI ofrece "copiar repositorios del padre". Las URL con credenciales se rechazan.
- **Ejecución**: un plan se implementa sobre el repositorio `source` principal del propio cuaderno, en su `default_branch`. El runner no lo clona: trabaja sobre el repositorio en el que se ejecuta, cuyo `origin` debe ser esa URL (si no lo es, o si el runner no está dentro de un repositorio, la ejecución falla de inmediato con `repo_mismatch`, sin reintento). Antes hace `git fetch --prune origin` y crea la rama de la tarea, `forge/<slug>`, en un worktree de su repositorio principal, ubicado en `<workdir>/tasks/<tarea>/worktree`. Al entregar, la tarea pasa por `INTEGRATING` y el runner integra el resultado **solo en local** (nunca hace push): si hay un único commit, lo rebasa sobre la rama base local y la avanza en fast-forward (sin tocar nunca un árbol con cambios), y elimina la rama y el worktree; si hay varios commits, o si algo lo impide (conflicto, árbol sucio, base que no es una rama), deja la rama `forge/<slug>` con el motivo. Después la idea se entrega y se archiva. Los repositorios `docs` y `specs` llegan al agente como contexto. Si no hay `source` ni `repo_path`, el runner trabaja sobre el repositorio donde se ejecuta. El `repo_path` de una idea, si lo tiene, sustituye al repositorio del cuaderno.
- **Rama de la tarea**: `forge/<slug>`, donde el slug sale del `proposed_branch` que propone el planificador en su ronda (aprobada) o, si no hay, del título de la idea. Se normaliza a ASCII en minúsculas (se quitan acentos, emojis y otros caracteres no ASCII) con las palabras unidas por `_`; si supera 40 caracteres se recorta por la última palabra completa y se añade `_yyyymmdd` (fecha de ejecución). Si ya existe una tarea con esa rama (por ejemplo, al reejecutar tras `IMPLEMENTATION_FAILED`) se añade `_2`, `_3`… Si ni la propuesta ni el título dan un slug, la rama es `forge/<tarea>` (`forge/T-…`). No confundir con la rama de la idea (`branch`), que es la rama base de la que se parte. El planificador también propone un título, que la UI permite adoptar.
- **Unidades de desarrollo**: el planificador divide el plan en `units` ordenadas, sin máximo, cada una con su complejidad (`low|medium|high`) y su motivo, su modelo (uno de los permitidos) y su esfuerzo (`low|medium|high|xhigh|max`), y propone como `split_suggestions` las partes sin relación con el resto (la pestaña del plan permite crearlas como ideas en borrador; nunca se crean solas). Al ejecutar, la tarea recorre las unidades en serie en la misma rama y el mismo worktree: cada una se implementa en una sesión nueva con su modelo y esfuerzo (el modelo de la ejecución es el valor por defecto), se prueba y se corrige hasta `max_corrections` veces **por unidad**; la siguiente parte del commit verde de la anterior y va al runner dueño del worktree, por eso el primer paso exige un runner que tenga **todos** los modelos de la tarea. El runner deja exactamente un commit por unidad (aplasta los commits de la unidad con `git reset --soft` sobre su base; un merge invalida la entrega). Con varias unidades la integración deja la rama con sus N commits para integrarla a mano; con una sola, fast-forward como siempre. El esfuerzo se pasa a Claude Code con `--effort <nivel>` si `claude --help` lo lista y, si no, con `--settings '{"effortLevel":"<nivel>"}'`. Un plan sin unidades se ejecuta como antes, en una sola intervención.
- **Ciclos**: mover un cuaderno bajo sí mismo o bajo un descendiente se rechaza. Los movimientos se serializan en una transacción. Las consultas recursivas llevan `CYCLE`, así que un ciclo en los datos no las cuelga: se registra como error de integridad.

API: `GET/POST /api/v1/spaces` (filtros `parent_id`, `type`, `status`, `tag`, `tree`, `include_descendants`), `GET/PATCH/DELETE /api/v1/spaces/{id}`, `POST …/move`, `…/archive` (`{"cascade":true}`), `…/unarchive`, `GET/POST …/repositories`, `PATCH/DELETE …/repositories/{repoId}`, `PUT/DELETE …/tags/{tagId}`, `GET/POST /api/v1/tags`, `PATCH/DELETE /api/v1/tags/{id}` y `GET /api/v1/meta/space-types`. `GET /api/v1/ideas?space_id=…&include_descendants=true` filtra las ideas por cuaderno. La migración crea el cuaderno raíz "Personal" y mueve las ideas que ya existían a Personal › Inbox.

## Implementación de un plan aprobado: estado, archivado, informes y ejecuciones

- **Estados**: `POST /api/v1/ideas/{id}/execute` pasa la idea de `APPROVED` (o de `IMPLEMENTATION_FAILED`, para reintentar) a `IMPLEMENTING`. Cuando la tarea entrega (sin tests o con tests en verde) pasa a `DELIVERED` y se archiva (`archived_at`). Mientras su tarea espera a una persona (`WAITING_HUMAN`) la idea queda en `PAUSED`, con el motivo, y vuelve a `IMPLEMENTING` al responder. Si se bloquea, se cancela o el runner deja de enviar latidos más de `--heartbeat-grace` tras caducar su lease, pasa a `IMPLEMENTATION_FAILED` y no se archiva. Cancelar el run de una idea en pausa detiene la tarea. Las transiciones están centralizadas en `planning.transitionImplementation`.
- **Archivado**: `GET /api/v1/ideas` excluye las archivadas salvo con `include_archived=true`; `status=A,B` filtra por estado. `POST /api/v1/ideas/{id}/archive` y `…/unarchive` no cambian el estado. En la web, «Mostrar archivadas» se guarda en `?archived=1`.
- **Ejecuciones**: cada implementación es un run `kind=implementation` que sigue a su tarea (`task_id`). La transcripción del agente se publica por `/runner/v1/events` (con credenciales enmascaradas). `GET /api/v1/runs?type=…&idea_id=…`, `GET /api/v1/runs/{id}` (con `implementation`: rama, commit, error e informe) y `GET /api/v1/runs/{id}/transcript?cursor=…`.
- **Informes**: uno por run, también si falla. El implementador escribe `report_md` en su handoff; si no lo hace, la plataforma lo genera a partir del handoff y de la transcripción. `GET /api/v1/ideas/{id}/reports` (el más reciente primero) y `GET /api/v1/reports/{id}`.

## Circuito implementación → tests → corrección

```text
POST /api/v1/tasks
  → implement (Claude Code, sesión nueva) → commit + handoff
  → tests sobre el commit entregado
      ├─ tests_passed   → [integrate] → TESTS_GREEN (pendiente de revisión humana)
      ├─ tests_failed   → fix (claude --resume, misma sesión) → tests …
      │                   hasta max_corrections → WAITING_HUMAN (límite)
      └─ execution_error → BLOCKED_EXECUTION_ERROR
  (sin test_command: implement → [integrate] → DELIVERED)

[integrate] solo con "integrate": true (tareas creadas desde una idea con repositorio), en un runner
con la capacidad integrate-checked (sin él, la tarea espera). Sin IA y sin push; integration_state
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

La tarea se pausa, sin encolar nada (el runner sigue con otras tareas), cuando el agente escribe un handoff `"outcome": "needs_human"` con `questions` o `redesign_request`, cuando el flujo llega a un paso `human` o cuando se agota un tope de correcciones o intentos. `pause` describe el motivo (`questions`, `redesign`, `limit`, `gate`) y `pause_history` guarda las anteriores con su respuesta.

```sh
curl -X POST localhost:$SERVER_API_PORT/api/v1/tasks/<id>/respond -H 'Content-Type: application/json' \
  -d '{"answers": ["Postgres", "8080"]}'      # preguntas: una respuesta por pregunta
# {"decision": "reject", "note": "…"}  rediseño: seguir con el plan
# {"decision": "continue"}             rediseño: nuevo plan y seguir desde la unidad afectada
# {"decision": "restart"}              rediseño: nuevo plan y tarea nueva desde la rama base
# {"decision": "approve"}              paso human: continuar
# {"decision": "retry"}                tope: nuevo presupuesto y se envía la corrección pendiente
# {"decision": "stop"}                 cualquiera: la tarea termina bloqueada
```

Las respuestas y el rechazo de un rediseño reanudan la misma sesión del agente en el runner que la tiene, en el commit donde se detuvo. `409` si la tarea no está esperando.

Aceptar un rediseño (`continue` o `restart`) cierra el run de implementación (`cancelled`, `error_kind: redesign`), devuelve la idea a `PLANNING` con una ronda nueva cuya nota es la propuesta (aunque supere `max_rounds`) y deja la tarea en `AWAITING_PLAN`, sin encolar nada. Con `continue` el planner recibe las unidades ya hechas para conservarlas. Mientras se planifica, `continue`/`restart` cambian la elección (`redesign_mode`) y `stop` la detiene; cancelar la idea también. Al aprobar el plan nuevo:

- `continue`: la misma tarea conserva las unidades completadas y sus commits, y sustituye las restantes (las del plan cuyo id no es de una unidad hecha) desde la unidad afectada, en sesión nueva, sobre el último commit verde. El runner devuelve el worktree a ese commit (`reset_to`; lo abandonado queda en `refs/forge/abandoned/<tarea>/`). `replans` anota cada cambio, con avisos si el plan modifica o quita unidades hechas. Se abre un run nuevo. Requiere unidades: sin ellas, solo `restart`.
- `restart`: se crea una tarea nueva sobre la rama base y la anterior queda `SUPERSEDED` (`superseded_by`).

### Demo

```sh
scripts/demo.sh                      # Claude acierta a la primera
SCENARIO=correction scripts/demo.sh  # un test de aceptación externo fuerza una corrección
bin/runner watch --workdir /tmp/forge-runner   # en otra terminal
```

`CLAUDE_BIN` elige el ejecutable de Claude Code. Por defecto se usa `claude` del `PATH` o, si no está, el binario de la extensión de VS Code.

### Arranque manual

```sh
go run ./cmd/server --listen ":$SERVER_API_PORT"
go run ./cmd/runner worker --server "$CLIENT_API_URL" --id runner-local
go run ./cmd/runner watch
curl -X POST localhost:$SERVER_API_PORT/api/v1/tasks -H 'Content-Type: application/json' -d '{
  "repo_path": "/ruta/al/repo",
  "spec": "Qué implementar",
  "test_command": ["go", "test", "-json", "-count=1", "./..."],
  "evaluator": "go-test-json",
  "max_corrections": 3
}'
curl localhost:$SERVER_API_PORT/api/v1/tasks/<id>
```

Sin `spec`, la tarea solo ejecuta `test_command` sobre `base_ref`.

Evaluadores disponibles:
- `go-test-json` distingue un test fallido (`test`) de un fallo de compilación (`build`).
- `exit-code` marca como `ambiguous` cualquier código distinto de cero.

Claude Code se lanza con `--dangerously-skip-permissions`; el contenedor de desarrollo hace de sandbox. Se puede cambiar con `--claude-args`.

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
- **Resolución**: el cuaderno cuyo repositorio `source` principal tiene la misma clave (si varios la comparten, el más antiguo) o, si no, el cuaderno al que se vinculó la instancia. Si no hay ninguno, el runner queda **sin asignar**: sigue conectado y visible pero no coge trabajo (`--require-project=false` mantiene el comportamiento anterior; los scripts de demo lo usan). Un servidor sin registro (sin base de datos) no bloquea al runner.
- **Absorción** (manual): en la web, «Runners» → «Absorber», o `runner attach <cuaderno> [--instance …]`, o `POST /api/v1/spaces/{id}/absorb-runner {runner_id | instance_id}`. El cuaderno no puede tener repositorio `source` (409) y el repositorio no puede ser ya el `source` de otro cuaderno (409). El remote pasa a ser el `source` principal del cuaderno y la instancia queda vinculada; sin remote, solo se vincula la instancia. A partir de ahí cualquier runner de ese repositorio se asigna solo.
- **Listados**: `GET /api/v1/spaces/{id}/runners` (árbol devcontainer → copia → instancia → runner, pestaña «Runners» del cuaderno), `GET /api/v1/runners?unassigned=true` (vista «Runners sin asignar»; sin el parámetro, la ruta sigue devolviendo los runners vistos por la cola) y `GET /api/v1/runner-processes` (todos los runners en línea).
- **CLI**: `runner whoami`, `runner instances` (estado del lock de cada instancia), `runner attach`, `runner devcontainer-id`. `--id` es ahora opcional: por defecto el runner se identifica ante la cola con su `instance_id`, que sobrevive a los reinicios (las correcciones van al runner que tiene la sesión).
- Si llega un registro con un `instance_id` vivo en otra copia de trabajo (un `.forgearr/` copiado), el servidor responde 409 `instance_conflict` y el runner descarta esa instancia y crea otra.

## Pendiente

- Autenticación del runner y JWT del agente.
- Autenticación de agente (`internal/auth`, sin conectar): los skips de sus tests enlazan [doc/historias_pendientes/jwt_agente.md](doc/historias_pendientes/jwt_agente.md).
- El resto de pendientes, con su historia, en [doc/historias_pendientes/](doc/historias_pendientes/README.md).
- Retiradas (sustituidas por ideas, units y flows): rutas `/api/v1/features/*` y `/runner/v1/checkpoint`, y los paquetes `feature`, `plan` y `progress`. Ver [doc/auditoria_pendientes.md](doc/auditoria_pendientes.md).
