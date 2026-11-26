# Auditoría de funcionalidades pendientes

Auditoría en modo lectura de los esqueletos y pendientes que arrastra el repositorio. Su objetivo es decidir, con evidencia, qué se retira por obsoleto, qué se conserva y qué se convierte en historia. Este documento se redactó **antes de borrar nada**; las secciones 5 y 6 se completan con el resultado de la verificación final del cambio.

- Alcance de esta versión: línea base, tabla de pendientes y tabla de equivalencias de reglas. No contiene cambios de código.
- Convención de referencias: `archivo:línea` sobre el commit `03c5bb0`. Las líneas pueden moverse cuando se aplique el resto del cambio.

## 1. Línea base

| Dato | Valor |
|---|---|
| Commit | `03c5bb0` (`feat(web): show flow profiles, checks and per-commit evidence`), rama `forge/audit_pending_skeleton_packages` |
| Módulo Go | `dor` |
| Base de datos de las pruebas | `DATABASE_URL` (base aislada del devcontainer). Cada test crea y borra su propio esquema `test_*`. No se usa `FORGEARRAI_DATABASE_URL`. |
| `go build ./...` | correcto |
| `go vet ./...` | correcto |
| `go test -count=1 -v ./...` | **sin ningún FAIL**: 373 tests de primer nivel en PASS y **30 en SKIP** |
| `web/` | Vue 3 + Vite. **No tiene tests**: solo `npm run typecheck` y `npm run build`. No se ejecutaron en esta unidad (no hay cambios de código); se ejecutan en la verificación final. |

### 1.1 El diagnóstico de la idea está desactualizado

La idea parte de que los tests de `auth`, `feature`, `plan` y `progress` «siguen en rojo» (la misma frase aparece en `README.md:167` y en `doc/handoffs/nextCoddingSteps.md:257`). Ya no es cierto: **no fallan, se omiten**. El commit `60841e8` (`feat(workflow): schema v3 …`) añadió a cada test un `t.Skip("pendiente: … se aborda en otra historia")` sin explicar el motivo ni enlazar ninguna historia. Por eso `go test ./...` termina en verde.

### 1.2 SKIP de la línea base

| Paquete | SKIP | Tests | Motivo del skip actual |
|---|---|---|---|
| `internal/auth` | 13 | `TestIssueAndVerifyRoundTrip`, `TestHeaderUsesEdDSA`, `TestJTIIsUniquePerToken`, `TestIssueRejectsNonAgentScopes`, `TestIssueRequiresCompleteGrant`, `TestVerifyRejectsTampering`, `TestVerifyRejectsOtherKey`, `TestVerifyRejectsOtherAlgorithms`, `TestVerifyRejectsMalformed`, `TestVerifyRejectsExpired`, `TestVerifyRejectsIssuerAndAudience`, `TestVerifyRequiresScope`, `TestVerifyRequiresActiveExecution` | esqueleto sin implementar («otra historia») |
| `internal/feature` | 7 | `TestTransition`, `TestCanApprove`, `TestIsApprovedTargetsExactVersion`, `TestTestStatusFor`, `TestCanCloseWhenEverythingIsSatisfied`, `TestCanCloseReportsBlockers`, `TestCanCloseReportsEveryBlocker` | ídem |
| `internal/plan` | 3 | `TestValidateAcceptsDAG`, `TestValidateRejects`, `TestEligiblePhases` | ídem |
| `internal/progress` | 6 | `TestComputeDocExample`, `TestComputeWithoutApprovedPlanHasNoPercent`, `TestComputeCountsOnlyResolvedSteps`, `TestComputePercentRoundsDown`, `TestComputeEmptyApprovedPlanIsZeroPercent`, `TestComputeBlockedReason` | ídem |
| `internal/identity` | 1 | `TestHelperResolveDevcontainer` (`identity_test.go:232`) | **No es un pendiente.** Es un proceso auxiliar intencionado: el test lo relanza como subproceso y sale con `t.Skip("helper")` cuando se ejecuta como test normal. |
| **Total** | **30** | | |

Observaciones sobre los verdes de esos paquetes:

- `progress`: `TestComputeOmitsEmptyBlockedReason` (`progress_test.go:178`) **pasa de forma trivial**. Serializa `Projection{}` (el valor cero) y comprueba que no aparece `blocked_reason`; no ejecuta `Compute`, que sigue devolviendo `Projection{}` (`progress.go:55`). No demuestra nada sobre la implementación.
- Las funciones de los cuatro paquetes devuelven valores vacíos o `ErrNotImplemented`: `feature.Transition` y `feature.CanApprove` devuelven `ErrNotImplemented` (`state.go:24,53`), `IsApproved` devuelve `false`, `TestStatusFor` devuelve `""`, `CanClose` devuelve `false, nil`; `plan.Validate` devuelve `ErrNotImplemented` (`plan.go:70`), `EligiblePhases` devuelve `nil`; `progress.Compute` devuelve `Projection{}`; `auth.Issue` y `auth.Verify` devuelven `ErrNotImplemented` (`agent_token.go:71,86`).

### 1.3 Origen

`git log` sitúa los tres paquetes en `80d533f` («implement runner execution mode»), con los tests escritos antes que el código, bajo el modelo **feature / PBI / fases** de `doc/mvp_servidor_flujos_y_persistencia.md`. Nadie llegó a implementarlos, y el producto evolucionó hacia otro modelo (ideas → plan con *units* → tarea con *flow* y evidencias).

## 2. Hallazgos

Estados usados: **Obsoleto** (diseño sustituido por otro componente), **Pendiente de decisión**, **Pendiente (historia)**, **Desactualizado** (documentación), **Muerto** (código sin uso).
Prioridades: **A** afecta a la corrección o a la seguridad hoy, **M** mejora relevante, **B** baja o diferida.

| # | Funcionalidad / archivos | Evidencia (archivo:línea) | Comportamiento esperado y fuente | Tests afectados | Estado | Dependencias | Prio. | Propuesta y resolución |
|---|---|---|---|---|---|---|---|---|
| H1 | Paquete `internal/feature` (`state.go`, `state_test.go`): transiciones de step, aprobación con revisión, estado de tests por commit, cierre con bloqueos | Sin implementar: `state.go:24,53`. Solo lo importa `internal/server/http.go:15` (y su test, `http_test.go:17`). Ninguna migración tiene `features`, `phases` ni `phase_steps` (13 migraciones, `internal/store/migrations/00001…00013`). | `doc/mvp_servidor_flujos_y_persistencia.md:81-88` (tablas), `:121` (cierre de feature) | 7 SKIP | **Obsoleto**: el modelo feature/PBI/fases fue sustituido por ideas, units y flows | `workflow` (importado para `StepStatus`) | B | Retirar el paquete en la unidad correspondiente, tras la tabla de equivalencias (§3). Los huecos se registran como historia. **Hecho (unidad 2): `internal/feature` retirado.** |
| H2 | Paquete `internal/plan` (`plan.go`, `plan_test.go`): validación de `plan/vN.json` (fases, pesos, dependencias, ciclos) y fases elegibles en paralelo | Sin implementar: `plan.go:70`. Solo lo importa `internal/progress` (`progress.go:6`). Los planes actuales son *units* en serie: `pkg/contracts/planning.go:141` (`PlanUnit`), `internal/planning/results.go:334` (`normalizeUnits`). Ciclos y disponibilidad de steps los resuelve `internal/workflow`: `validate.go:334` (`cycles`), `ready.go:75` (`Evaluate`). | `doc/mvp_servidor_flujos_y_persistencia.md:71,120` | 3 SKIP | **Obsoleto** | `workflow` | B | **Hecho (unidad 3): paquete `internal/plan` borrado.** Ver §3.2. |
| H3 | Paquete `internal/progress` (`progress.go`, `progress_test.go`): proyección `features.progress_json` (porcentaje ponderado, `blocked_reason`) | Sin implementar: `progress.go:55`. No existe `progress_json` en ninguna migración. El progreso real se calcula en `internal/circuit/flow.go:216` (`flowRun.progress`) y se muestra en `web/src/components/RunsTab.vue:37,44` (unidades hechas / totales) y `TaskChecks.vue`. | `doc/mvp_servidor_flujos_y_persistencia.md:94-111,159` | 6 SKIP + 1 PASS trivial | **Obsoleto** | `plan`, `workflow` | B | **Hecho (unidad 3): paquete `internal/progress` borrado.** Ver §3.3. El porcentaje ponderado queda sin equivalente (hueco G3). |
| H4 | Rutas `GET /api/v1/features/{id}/artifacts/{kind}` y `POST /api/v1/features/{id}/decisions`; `Deps.Features`, interfaz `FeatureService`, tipo `Artifact`, `contracts.DecisionRequest/Response` (`pkg/contracts/features.go`) | Rutas: `internal/server/http.go:126-127`; handlers `:358,381`; `FeatureService` `:61-65`; `Deps.Features` `:84`. `Deps.Features` **no se asigna nunca** en `cmd/server` (`main.go` asigna `Logger`, `NewRequestID`, `APIToken` y `RunnerToken` en la línea 54, `Planning`, `Spaces`, `Flows` y `Registry` en 89-93, `Queue` en 96 y `Tasks` en 108). La única implementación de `FeatureService` es el fake de `http_test.go:50-60`. Sin referencias en `cmd/runner`, `pkg/client` ni `web/src` (búsqueda de `features`/`Decision`). | `doc/mvp_servidor_flujos_y_persistencia.md:127,137` (ETag, `If-Match`, `Idempotency-Key`) | `TestArtifactHasETag` (`http_test.go:291`), `TestDecisionPreconditions` (`:313`); pasan contra un fake | **Muerto**: ambas rutas responden siempre 501 `not_implemented` (`http.go:359-361,382-384`) | H1 | M | Retirar rutas, handlers, interfaz, `Deps.Features`, `Artifact`, contrato y sus tests. Documentarlas como retiradas (README y esta auditoría). **Hecho (unidad 2): retiradas rutas, handlers, `FeatureService`, `Deps.Features`, `Artifact`, `pkg/contracts/features.go` y sus tests.** |
| H5 | `POST /runner/v1/checkpoint` | `internal/server/http.go:120-122`: handler que siempre responde 204. Sin llamadas en `cmd/runner`, `internal/runner`, `pkg/client` ni `web/`; sin test. Solo aparece en documentación: `doc/stack_tecnologico…md:356`, `doc/handoffs/handoff_circuito_runner_agente.md:70`, `doc/mvp_servidor_flujos_y_persistencia.md:143`. | «Conserva avance recuperable» (`handoff_circuito_runner_agente.md:70`). Hoy el avance recuperable lo cubren el lease con heartbeat y los eventos del runner (`/runner/v1/events`). | ninguno | **Muerto** | — | B | Retirar la ruta. Los documentos de diseño que la citan se anotan como sustituidos. **Hecho (unidad 2): ruta retirada (ahora 404).** |
| H6 | `ErrNotImplemented` sin uso en `work` y `workflow` | Declarados en `internal/work/queue.go:14` y `internal/workflow/definition.go:19`. Ninguna otra referencia en el repositorio (búsqueda en todo el árbol `.go`, incluidos tests). | — | ninguno | **Muerto** | — | B | Eliminar ambas variables. Las de `auth`, `feature` y `plan` no entran aquí: `auth` se conserva y las otras caen con su paquete. |
| H7 | `internal/auth` (`agent_token.go`, `agent_token_test.go`): JWT efímero por ejecución | Todo el paquete es esqueleto: `Issue`/`Verify` devuelven `ErrNotImplemented` (`agent_token.go:71,86`). Ningún consumidor: no lo importa `cmd/`, `internal/server` ni `internal/runner`. Hoy la autenticación son dos *bearer* estáticos (`internal/server/planning.go:420-441`; flags `--api-token` y `--runner-token` en `cmd/server/main.go:44-45`). **Conflicto de scopes**: el esqueleto define `context:read` y `artifact:write` (`agent_token.go:28-32`), mientras `doc/stack_tecnologico…md:446-460` define `task:read`, `handoff:write` y `note:write`. | `doc/mvp_servidor_flujos_y_persistencia.md:149`; `doc/stack_tecnologico…md:42,446` | 13 SKIP | **Pendiente de decisión**, sin consumidor. Decisión del usuario: tratarlo como historia. | Servidor y runner (conexión), decisión de algoritmo y scopes | M | **Se mantiene intacto y sin conectar.** Solo cambia el texto de los `t.Skip` para enlazar `doc/historias_pendientes/jwt_agente.md`; no se toca ninguna aserción. |
| H8 | `flows.Authorizer` | `internal/flows/service.go:25-40` (tipo `Authorizer`); `cmd/server/main.go:91` pasa `nil` a `flows.New`, de modo que toda acción de flujos está permitida. | Autorización por rol y proyecto: `doc/mvp_servidor_flujos_y_persistencia.md:149` | ninguno de comportamiento real (los tests de `flows` usan su propio `Authorizer`) | **Pendiente (historia)** | login de usuario | M | Historia `autorizacion_flujos_y_login.md` (Authorizer, login de usuario y SSE). |
| H9 | Sin *backoff* en la cola de trabajo | `internal/work/queue.go:124` («no backoff yet»); `Fail` devuelve el item a READY con `AvailableAt = now` (`queue.go:191`). | Reintentos con espera creciente: no especificado en detalle; `work_items(status, available_at)` ya existe como índice (`doc/mvp…md:111`). | `queue_test.go` fija el reintento inmediato | **Pendiente (historia)** | — | M | Historia `backoff_cola_trabajo.md`. |
| H10 | «Las tareas de desarrollo siguen en memoria» | `README.md:5,165` lo afirma, pero con base de datos el circuito se **persiste y se restaura**: migración `00004_tasks.sql` (tabla `tasks`), `internal/store/taskstore.go:17-28` (`TaskStore`), `internal/circuit/store.go:19-30,114` (`Store`, `Restore`), `cmd/server/main.go:98-99` (`tasks.Restore(ctx, store.NewTaskStore(pool))`). Sin `DATABASE_URL` todo vive en memoria (aviso de `main.go:62`). | `README.md:165` | `internal/store` y `internal/circuit/flow_test.go:401` cubren la restauración | **Desactualizado** (documentación) | — | M | **No requiere historia**: se corrige el README. (Condición del plan: la historia `persistencia_tareas.md` solo se escribe si la auditoría confirma que siguen en memoria; no es el caso.) |
| H11 | SSE y login de usuario | Sin `text/event-stream` ni `EventSource` en `internal/`, `cmd/`, `pkg/` ni `web/src`. La web se autentica con un token estático (`web/src/stores/session.ts`, `internal/server/planning.go:420`). La UI usa *polling*. | `doc/stack_tecnologico…md:38,404`; `doc/handoffs/fase_idea_plan_revision.md:93` («quedan para después») | ninguno | **Pendiente (historia)** | H8 | B | Historia `autorizacion_flujos_y_login.md`. |
| H12 | Fase `documentation` (workflow de manual) | Solo existe el tipo: `internal/workflow/definition.go:50,54`. Ningún flujo ni código de ejecución. | `doc/mvp_servidor_flujos_y_persistencia.md:46,165` (`manual_impact`) | ninguno | **Pendiente (historia)** | `knowledge_embeddings` (opcional) | B | Historia `fase_documentation_y_embeddings.md`. |
| H13 | `knowledge_embeddings` / pgvector | Sin tabla ni extensión en las migraciones; sin referencias en el código. | `doc/mvp…md:163`; `doc/stack_tecnologico…md:32,181`; `doc/handoffs/nextCoddingSteps.md:113` | ninguno | **Pendiente (historia)** | H12 | B | Misma historia que H12. |
| H14 | Integración con Forgejo / PR / CI, MCP y mutation testing | Sin código. Listados como «capacidades posteriores»: `doc/handoffs/nextCoddingSteps.md:113-120`, `doc/handoffs/handoff_circuito_runner_agente.md:256`. | `doc/stack_tecnologico…md:33,41,88,262,425` | ninguno | **Pendiente (historia)** | — | B | Historia `integracion_forgejo_ci.md` (Forgejo, PR, CI; MCP y mutation testing como alcance explícito o exclusión razonada). |
| H15 | Expediente documental en Git por feature | No existe: la fuente de verdad son las tablas de `forgearrai` (ideas, planes, revisiones, `tasks`). Solo queda un comentario residual en `internal/server/http.go:52` (`Artifact`, «dossier») y en `internal/workflow/ready.go:38`. | `doc/mvp…md:30-40,115` | ninguno | **Desactualizado / diferido** | H1 | B | Se anota en el aviso de `doc/mvp_servidor_flujos_y_persistencia.md` (modelo sustituido). Si se quiere recuperar el expediente en Git, se aborda con la historia de documentación (H12), no con la retirada de `feature`. |
| H16 | Documentación obsoleta | `README.md:5,165-167`; `doc/handoffs/nextCoddingSteps.md:257-258,272`; `doc/handoffs/fase_idea_plan_revision.md:62,92-93`; `doc/mvp_servidor_flujos_y_persistencia.md` (modelo feature/fases/`progress_json`). | — | ninguno | **Desactualizado** | H1-H5, H10 | M | Actualizar en la unidad de documentación. |
| H17 | La web no tiene tests de comportamiento | `web/package.json`: solo `typecheck` y `build`. | — | — | **Capacidad no comprobable** | — | B | Se declara como limitación en la verificación final (§5). No se añade infraestructura de tests en este cambio. |

## 3. Equivalencia de las reglas de `feature`, `plan` y `progress`

Se hizo **antes de borrar**. Cada regla de los tests-esqueleto se contrasta con el componente actual. Si no tiene equivalente, se marca como hueco (G*) y se recoge en el §4.

Clave de la columna «Cobertura»: **Sí** (hay componente y tests), **Parcial** (cubierta con otro alcance), **Distinto** (el modelo actual ya no la necesita), **Hueco** (sin equivalente).

### 3.1 `feature` (`state.go`, `state_test.go`)

| Regla del esqueleto | Componente actual | Evidencia | Cobertura |
|---|---|---|---|
| `Transition`: permitidas PENDING→READY, PENDING→SKIPPED, READY→RUNNING, RUNNING→DONE, RUNNING→FAILED, RUNNING→READY (lease perdido), FAILED→READY (reintento) | No hay validador central de la tabla. Las transiciones salen **por construcción**: `workflow.Evaluate` solo ofrece como `Ready` los steps pendientes con dependencias resueltas o los fallidos con intentos (`ready.go:75`); `Evaluation.Satisfied` produce PENDING→SKIPPED; `circuit.start` pone RUNNING (`flow.go`, función `start`); el resultado marca DONE o FAILED; el lease vencido devuelve el item a la cola (`work/memstore.go:56-58`, `work/queue.go:231-241`) y, sin intentos, el circuito marca el step FAILED (`circuit/circuit.go:536-546`). | `workflow/ready_test.go`, `flow_ready_test.go`, `work/queue_test.go:266,284`, `circuit/flow_test.go` | **Parcial**: ver G4 |
| `Transition`: prohibidas p. ej. PENDING→RUNNING, DONE→RUNNING, DONE→READY, FAILED→DONE | Nada impide una transición ilegal si el código del circuito la escribe; solo no se genera. `StepStatus.Resolved()` (`ready.go:17`) fija qué estados liberan dependientes. | — | **Hueco menor (G4)** |
| `CanApprove`: la revisión debe apuntar a **esa versión exacta**; hallazgos resueltos o aceptados; una revisión de un borrador anterior no habilita uno posterior | `planning.Service.Approve` (`planning/rounds.go:452`): solo la última versión del plan, en `plan_ready` o forzada, con 0 hallazgos bloqueantes. `CountBlockingFindings` (`store/queries/planning.sql:183-187`) cuenta por `plan_version`, de modo que las revisiones de otra versión no cuentan; bloquean los hallazgos `pending` y `sent_to_planner`. `TriageFinding` (`rounds.go:595`) registra `accepted`/`rejected`/`sent_to_planner`. | `planning/service_test.go:320` (`TestReviewTriageAndApproval`, líneas 350, 354, 368) | **Sí** |
| `CanApprove` → `ErrNoReview`: **sin revisión no se aprueba** | `Approve` **no exige que exista una revisión**: solo consulta hallazgos bloqueantes; sin revisión hay 0 y aprueba. | `rounds.go:452-496` | **Hueco (G1)** |
| `IsApproved`: la aprobación vale para la versión exacta; un rechazo posterior gana | `ideas.approved_plan_version` (`migrations/00001_planning.sql:67`) y `Approve(version)` solo aceptan la última versión (`rounds.go:471-473`). No existe el veredicto «rechazo» de una versión: se descarta con una ronda nueva o cancelando la idea. Para pasos humanos del circuito, `circuit.Respond` (`circuit/pause.go:61`) registra la decisión de la persona. | `planning/service_test.go:173` | **Parcial**: el rechazo explícito es el hueco G2 |
| `TestStatusFor`: unknown / green / red / stale por commit; un commit nuevo invalida el verde anterior | Evidencia por check, commit y hash de configuración: `workflow.Current` (`evidence.go:158`), `Pending` (`:165`), `TestFacts` (`:181`; green/failed sobre la cabeza), `Invalidate` (`:264`; estado `stale` al cambiar de commit), `Rehash` (cambio de configuración). El circuito lo usa en `greenCommit` (`circuit/evidence.go:123`) y `finalStatus` (`circuit/circuit.go:426`: `TESTS_GREEN` o `DELIVERED`). Es una versión más estricta: además del commit exige el hash de configuración. | `workflow/evidence_test.go:183,210`, `circuit/evidence_test.go` (p. ej. `:566`) | **Sí (superada)** |
| `CanClose`: steps obligatorios resueltos | `circuit.advance` (`flow.go:349`): mientras haya steps no opcionales sin resolver no entra en `finalStatus`; los opcionales fallidos no bloquean (`ready.go`, `Optional`). | `circuit/flow_test.go`, `units_test.go` | **Sí** |
| `CanClose`: preguntas abiertas | Un agente con `needs_human` o un step humano deja la tarea en `WAITING_HUMAN` con `Pause` (`pkg/contracts/tasks.go:80`); nada se encola hasta que `Respond` lo reanuda. A nivel de idea, el plan con preguntas no se puede aprobar (`rounds.go:474-476`). | `circuit/pause_test.go:35,136,247`, `planning/service_test.go:208` | **Sí** |
| `CanClose`: hallazgos sin resolver | Antes de aprobar el plan: `CountBlockingFindings`. En ejecución: la política de `on_findings` del flow (`ready.go`, `failureLimit`) y el bloqueo por límite de intentos (`BlockAttemptLimit`). | `planning/service_test.go:350`, `workflow/ready_test.go:121` | **Sí** |
| `CanClose`: PBI aprobado | No hay PBI. El equivalente es el plan aprobado (`ideas.approved_plan_version`); la ejecución solo arranca desde una idea `APPROVED` (`planning/implementation.go:23,306`). | `planning/service_test.go:533` | **Distinto** |
| `CanClose`: tests en verde | `blockOnPending` (`circuit/evidence.go:109`) bloquea la tarea si un check requerido no tiene evidencia vigente en la cabeza; `finalStatus` distingue verde de entregado. | `circuit/evidence_test.go` | **Sí** |
| Errores `ErrNotFound` / `ErrVersionConflict`, cabeceras `If-Match` + `Idempotency-Key` en decisiones | Cada servicio tiene su `ErrNotFound`/`ErrConflict`. La concurrencia optimista de una aprobación va en la versión del plan (`Approve(version)`). `Idempotency-Key` se usa en rondas y revisiones (`planning.go:219,231,278`) y en los resultados del runner (`queue.go:77`). `If-Match` solo lo usaba `decide` (`http.go:386`). | `server/ideas_test.go`, `work/queue_test.go` | **Parcial** (se pierde `If-Match` genérico; no hay consumidor) |

### 3.2 `plan` (`plan.go`, `plan_test.go`) — retirado en la unidad 3

| Regla del esqueleto | Componente actual | Evidencia | Cobertura |
|---|---|---|---|
| `invalid_version`: la versión debe ser > 0 | Las versiones de plan las numera el servidor (`planning/rounds.go`, `latestPlan` + `startRound`); el planner no las envía. | `planning/service_test.go` | **Distinto** |
| `empty_plan`: un plan sin fases es inválido | Un plan sin units es válido: la tarea ejecuta el stage `unit` una sola vez (`circuit/flow.go:419`, `unitDone`; `circuit/units_test.go:192` `TestNoUnitsUnchanged`). | `units_test.go:192` | **Distinto** (deliberado) |
| `missing_phase_id` / `duplicate_phase` | `normalizeUnits` (`planning/results.go:334`) descarta units sin título, deriva el id de un *slug* y lo hace único con sufijo; nunca falla la ronda, devuelve avisos. | `planning/units_test.go:16` | **Sí** |
| `unknown_phase_type` | El plan ya no tiene fases tipadas. La validación de `PhaseType` vive en las definiciones de workflow (`workflow/validate.go:60`). | `workflow/definition_test.go` | **Distinto** |
| `invalid_weight` (peso > 0) | No hay pesos. Cada unit tiene `Complexity` (`low`/`medium`/`high`, `contracts/planning.go:134-148`) y `Effort`, normalizados por `normalizeUnits` (un valor desconocido se vacía con aviso). | `planning/units_test.go:16` | **Distinto** |
| `unknown_dependency` / `self_dependency` / `cycle` | Los units no tienen dependencias: son una **serie ordenada**. Las dependencias existen entre steps de un flow y se validan en `workflow` (`IssueUnknownDependency`, `IssueSelfDependency`, `IssueCycle` en `definition.go:181-183`; detector en `validate.go:334`). | `workflow/definition_test.go:98-100` | **Sí** (en su nuevo ámbito) |
| `EligiblePhases`: ofrecer en paralelo, ordenadas por id, las fases cuyas dependencias están DONE | Units en serie: `unitDone` (`circuit/flow.go:419`) arranca el siguiente al terminar el actual; steps: `workflow.Evaluate` (`ready.go:75`). **No hay paralelismo** entre units ni steps de distintas ramas por runner. | `circuit/units_test.go:48`, `workflow/ready_test.go` | **Distinto** (la ejecución en paralelo figura como capacidad posterior en `nextCoddingSteps.md:117`) |

### 3.3 `progress` (`progress.go`, `progress_test.go`) — retirado en la unidad 3

| Regla del esqueleto | Componente actual | Evidencia | Cobertura |
|---|---|---|---|
| Porcentaje = `floor(100 × peso hecho / peso total)` | No existe porcentaje ponderado. La web muestra «n/total unidades hechas» (`RunsTab.vue:37,44`) y el estado por step (`TaskChecks.vue`, `contracts.TaskFlowView`). | — | **Hueco (G3)** |
| «Sin porcentaje» si no hay plan aprobado | Sin porcentaje no hay caso especial. El plan aprobado está en `ideas.approved_plan_version` y la UI de ejecución solo aparece con una tarea. | — | **Distinto** |
| Solo cuentan los steps resueltos (DONE y SKIPPED) | `StepStatus.Resolved()` (`workflow/ready.go:17`) usa exactamente esa definición para liberar dependientes y para cerrar el stage (`circuit/flow.go:349`). | `workflow/ready_test.go` | **Sí** |
| Plan aprobado vacío = 0 % | Sin porcentaje; una tarea sin units corre una vez (ver §3.2). | — | **Distinto** |
| `blocked_reason`: `waiting_for_answer` / `waiting_for_approval` | `TaskView.Status` con `WAITING_HUMAN` y `BLOCKED_HUMAN_STEP` (`contracts/tasks.go:80,82`), `TaskView.Pause` y su motivo; a nivel de idea, `AWAITING_ANSWERS`, `PLAN_READY` y `PAUSED` (`contracts/ideas.go:13,14,22`). Distinguir «pregunta» de «aprobación» lo hace el motivo de la pausa. | `circuit/pause_test.go` | **Sí** (otro modelo) |
| `progress_json` como proyección derivada, no editable | No hay columna. El progreso vive en `TaskView.Flow` dentro del documento `view` de la tabla `tasks` y se recalcula en el circuito (`flow.go:216`). | `circuit/flow_test.go:401` | **Distinto** |
| `TestComputeOmitsEmptyBlockedReason` (pasa trivialmente) | No prueba ninguna regla. | — | Sin regla |

## 4. Huecos y su resolución

Los huecos no se retiran para obtener verde: son reglas del diseño anterior sin equivalente actual. Cada uno se registra para que la decisión de producto quede escrita.

| Hueco | Regla | Riesgo si no se hace | Propuesta |
|---|---|---|---|
| G1 | Exigir una revisión adversarial de la **versión exacta** del plan antes de aprobar (`ErrNoReview`) | Se puede aprobar un plan sin revisar. Hoy la revisión es opcional por diseño (`StartReview` se pide a mano). | **Decisión de producto** (¿revisión obligatoria, por riesgo de la tarea?). No es una regresión: nunca estuvo implementado. Registrar como historia o como pregunta abierta de la historia de autorización de flujos. |
| G2 | Veredicto «rechazo» explícito sobre una versión aprobada, con regla «el último gana» | El rechazo hoy es indirecto (nueva ronda o cancelación). | Registrar junto a G1; sin urgencia. |
| G3 | Porcentaje de avance ponderado y razón de bloqueo agregada | La UI da unidades hechas / totales y un estado por step; no hay una cifra única por tarea. | Registrar como mejora de UI; no sustituye ningún comportamiento actual. |
| G4 | Tabla central de transiciones válidas de step, con tests de las prohibidas | Una futura escritura errónea de estados no se detectaría. Hoy las transiciones son por construcción. | Registrar como mejora de robustez (invariante en `workflow`); sin urgencia. |

Los huecos G1 y G2 se recogen como preguntas abiertas de `autorizacion_flujos_y_login.md`; G3 y G4, en `mejoras_de_progreso_y_transiciones.md` (unidad 5).

### 4.1 Previo a la historia frente a posibles regresiones

**Ya ocurría antes de este cambio** (no son regresiones del cambio):

- Los 30 SKIP, sus rutas 501 y el no-op de `checkpoint`: todo existe en `03c5bb0`.
- `README.md:5,165-167`, `nextCoddingSteps.md:257-258,272` y `fase_idea_plan_revision.md:62,92-93` contradicen el código.
- Ninguna de las reglas de G1-G4 está implementada hoy; retirar los esqueletos no quita comportamiento.

**Posibles regresiones del cambio** (qué vigilar al retirar):

| Riesgo | Cómo se comprueba |
|---|---|
| Un consumidor externo llama a `/api/v1/features/*` | Responden 501 desde siempre; sin referencias en `cmd/`, `pkg/client` ni `web/src`. Se documenta como retirada. |
| Un consumidor externo llama a `/runner/v1/checkpoint` | Ningún cliente del repositorio la usa (`cmd/runner`, `internal/runner`, `pkg/client`). Tras retirarla responderá 404 en lugar de 204. Se documenta como retirada. |
| `workflow.PhaseType`, `workflow.StepStatus` o `workflow.Kind` dejan de tener usos al borrar `plan` y `progress` | Siguen usándose dentro de `workflow` (`validate.go:60`, `ready.go`, `definition.go`). No se eliminan. Comprobado al borrar `plan` y `progress`: `go build ./...` y `go vet ./...` limpios. |
| Restos en la web | Búsqueda de `features`, `checkpoint` y `Decision` en `web/src` (hoy sin resultados), `npm run typecheck` y `npm run build`. |
| Pérdida de una regla útil | Cubierta por las tablas §3 y los huecos §4. |
| `go vet`/`go build` por importaciones huérfanas (`internal/server/http.go:15`, `http_test.go:17`) | `go build ./...` y `go vet ./...` en la verificación final. |

## 5. Resultados finales

Verificación sobre el árbol final de la rama, con `DATABASE_URL` (base aislada del devcontainer; nunca `FORGEARRAI_DATABASE_URL`).

| Comprobación | Resultado |
|---|---|
| `go build ./...` | correcto |
| `go vet ./...` | correcto |
| `go test -count=1 -v ./...` | sin ningún FAIL: **370 tests de primer nivel en PASS y 14 en SKIP** (línea base: 373 PASS y 30 SKIP) |
| `npm ci && npm run typecheck` (`web/`) | correcto |
| `npm run build` (`web/`) | correcto |
| Arranque del servidor (`cmd/server`, esquema temporal eliminado después) | arranca con persistencia; `GET /healthz` 200, `GET /` sirve la web, `GET /api/v1/executions` 401 sin token y 200 con el token de API, `POST /runner/v1/next-action` con el token de runner responde 400 a un cuerpo vacío (llega al handler) |

### 5.1 Diferencia frente a la línea base

- PASS 373 → 370: desaparecen los tests de los paquetes y rutas retirados (`feature`, `plan`, `progress`, handlers de features y checkpoint), incluido el pase trivial de `TestComputeOmitsEmptyBlockedReason`. Los 16 SKIP de `feature`, `plan` y `progress` desaparecen con ellos.
- SKIP 30 → 14. Los restantes son los esperados:
  - 13 de `internal/auth` (`agent_token_test.go`), con el motivo actualizado y enlazado a [`jwt_agente.md`](historias_pendientes/jwt_agente.md);
  - 1 auxiliar de `internal/identity` (`TestHelperResolveDevcontainer`), que no es un pendiente.
- **La suite no está completamente verde en sentido estricto**: los 13 SKIP de `auth` siguen sin ejecutar su comportamiento hasta que se aborde la historia del JWT de agente.

### 5.2 Rutas retiradas, comprobadas en el servidor

- `GET /api/v1/features/{id}/decisions` ya no responde 501: no tiene ruta y, al ser un `GET`, lo atiende el manejador de la web (`GET /`), que devuelve `index.html` con 200. Un cliente que dependiera del 501 verá ese cambio.
- `POST /runner/v1/checkpoint` responde ahora 405 (solo coincide el patrón `GET /`); antes respondía 204.

### 5.3 Capacidades no comprobadas

- `web/` no tiene tests de comportamiento: solo se comprobó que compila y pasa el typecheck; no se abrió la interfaz en un navegador.
- El arranque se limitó a rutas básicas; no se ejecutó un flujo completo idea → plan → run con un runner real ni agentes LLM.
- `auth` sigue sin conectar al servidor ni al runner (sin consumidor, por decisión del usuario).

## 6. Historias

Escritas en la unidad 5; índice en [`historias_pendientes/README.md`](historias_pendientes/README.md).

| Historia | Cubre |
|---|---|
| [`jwt_agente.md`](historias_pendientes/jwt_agente.md) | H7 |
| [`autorizacion_flujos_y_login.md`](historias_pendientes/autorizacion_flujos_y_login.md) | H8, H11, G1, G2 |
| [`backoff_cola_trabajo.md`](historias_pendientes/backoff_cola_trabajo.md) | H9 |
| [`fase_documentation_y_embeddings.md`](historias_pendientes/fase_documentation_y_embeddings.md) | H12, H13, H15 |
| [`integracion_forgejo_ci.md`](historias_pendientes/integracion_forgejo_ci.md) | H14 |
| [`mejoras_de_progreso_y_transiciones.md`](historias_pendientes/mejoras_de_progreso_y_transiciones.md) | G3, G4 |
| `persistencia_tareas.md` | **No se escribe**: H10 se resuelve corrigiendo el README |
