# Ramas por idea y por unidad, integración explícita y copia local limpia

Estado: implementado (17 unidades). Sustituye la integración automática (rebase + fast-forward al entregar) por un ciclo en el que **nada llega al destino sin que una persona lo decida**. El README resume el modelo y la API ([sección](../../README.md#ramas-por-idea-integración-explícita-y-copia-local-limpia)); este documento recoge el diseño, dónde vive cada pieza y cómo se verifica.

## Modelo

1. **Rama de la idea** `forge/<slug>`: se crea al ejecutar el plan desde el SHA exacto del destino.
2. **Una rama por unidad** `agent_yyyymmddThhmmss`, con su worktree, desde el último tip publicado de la idea. Al aprobarse se publica en la idea como **un commit** (squash) titulado con la unidad; después rama y worktree desaparecen y el tip privado queda en `refs/forge/ideas/<idea>/units/<op>` hasta archivar.
3. **Integración** en dos pasos: preparar (rama candidata `forge/integrations/<op>`, merge `--no-ff` comprobado, con los conflictos resueltos si los hubo) e integrar (publica exactamente esa candidata). Al integrarse la idea se archiva sola.
4. **Copia local limpia**: al archivar desaparecen worktrees, ramas y referencias que ya no hacen falta. Una idea archivada sin integrar conserva solo su rama.
5. **Pruebas por punto de control** (`gates`, schema 4): qué tipos de prueba se pasan al publicar una unidad, al finalizar la idea y al integrar; se omiten si el árbol ya fue comprobado y se pueden apagar por urgencia solo en `publish_unit`.

## Dónde vive cada pieza

| Pieza | Código |
|---|---|
| Ciclo de vida por tarea (`legacy_integrate` / `idea_branch_v1`), contratos | `pkg/contracts/tasks.go`, `idea_branches.go`, `runner.go`, `ideas.go` |
| Tablas `idea_branches`, `unit_branches`, `integration_operations`, `merge_reports`, limpieza y urgencia | migración `00014_idea_branches.sql`, consultas sqlc en `internal/store` |
| Nombres de rama y referencias ocultas (`IdeaBranchName`, `AgentBranchName`, `IntegrationRef`, `HiddenPrefix`) | `internal/gitname` |
| Schema 4 de flujos (`publish_unit`, `finalize_idea`, sin `integrate`), `gates`, ámbito `publish`, reutilización por árbol | `internal/workflow` (`gates.go`, `evidence.go`, `validate.go`), `internal/flows`, seed `00015` |
| Creación atómica de ramas, worktree por unidad, `guardRefs` | `internal/runner/workspace.go`, `unit_worktree.go` |
| Publicar unidad por squash | `internal/runner/publish_unit.go`, `internal/circuit/publish.go` |
| Final de idea | `internal/circuit/finalize.go` |
| Preparar, publicar y cancelar la integración; reconciliación | `internal/runner/integration.go`, `internal/circuit/ideaintegration.go`, `internal/planning/integration.go` |
| Resolutor de conflictos | `internal/runner/resolve.go`, `internal/circuit/resolve.go` |
| Informes de mergeado | `internal/circuit/mergereport.go`, `internal/planning/merge_report.go` |
| Limpieza | `internal/runner/cleanup.go`, `internal/planning/cleanup.go` |
| `continue` / `restart` con generaciones | `internal/circuit/redesign.go`, `internal/planning/redesign.go` |
| API HTTP | `internal/server/planning.go` |
| Web | `IntegrationPanel.vue`, `MergeReports.vue`, `flows/` (editor de gates), conmutador de urgencia, estado de limpieza, distintivo heredado |

### Ignorar e integrar, comentarios y transcripción

- **Ignorar e integrar** (`Circuit.OverrideIntegration`, `planning.Service.OverrideIntegration`, migración `00020`): `failed → ready` con `Override{By,At,Reason,Checks,Failure}` en `TaskIdeaIntegration`, solo si existe la candidata (`checkpoint candidate_created`), sea cual sea la causa del fallo y la persona vio el `candidate_sha` y la `revision`. Primero la plataforma lo registra en una transacción (operación, idea a `INTEGRATING`, comentario `override_reason`, informe de nuevo provisional) y después lo aplica el circuito; si el circuito lo rechaza, `undoOverride` deja la operación `failed` y la idea lista para integrar. La publicación posterior es la de siempre. Los checks no se tocan en el libro: siguen `failed`, así que no se reutilizan ni se muestran en verde.
- **Comentarios** (`integration_comments`, migración `00019`): solo se añaden; `recordMergeReport` copia los existentes al informe de una integración antes de cerrarlo.
- **Transcripción**: el runner abre un sink en `integration_prepare/publish/cancel` (`internal/runner/integration_transcript.go`); `ExecutionView.Operation` identifica las ejecuciones de la operación y `Service.IntegrationTranscript` lee las líneas por `work_item_id` (`ListRunEventsOfItems`), porque los eventos viven en el run de la tarea o en el que poseía el paso.
- **Unidad de corrección** (`internal/circuit/correction.go`, `internal/planning/correction.go`, `internal/runner/sync_target.go`, migración `00021`): `Circuit.AppendCorrectionUnit` solo encola la acción `sync_target` (ejecución con `phase=sync_target`, no es un paso del flujo) y guarda en `TaskView.Sync` la unidad pendiente; no toca la tarea. Al llegar el resultado: `RecordIdeaSynced` (compare-and-swap del tip), tip y árbol del circuito al merge, y `reopenWithCorrection` añade la unidad a `req.Units` y `view.Units`, invalida la evidencia `final` e `integration`, vuelve a la etapa `unit` y limpia `FinalUnit` y `Finalization`. `planning.followCorrection` (desde `syncTask`) pasa la idea a `IMPLEMENTING`, la rama `ready → active` y crea el run nuevo. Conflicto, idea movida, rama abierta o fallo del item terminan el `Sync` sin tocar la tarea. Hueco conocido, como en `publish_unit`: si el servidor cae entre el resultado del runner y su aplicación, no hay reconciliación; el `Sync` queda en `running` hasta que se pide otra corrección, que lo sustituye porque su item ya terminó (el lease de la rama caduca en una hora).
- **Rama de Task y `merge_task`** (`internal/runner/task_branch.go`, `internal/runner/merge_task.go`, capacidad `task-branches`): la acción `create_task_branch` crea `forge/<slug>-task-<id>` (`gitname.TaskBranchName`; no puede ser `forge/<slug>/task-<id>`, git no admite a la vez ese par de refs) en el tip publicado de la historia, la marca con la ejecución y la Task (`branch.<n>.forge-parent-task`) para encontrarla tras una caída, y si es lo primero de la ejecución crea también la rama de la historia y la informa. Una Subtask arranca de esa rama (`WorkspaceTask.ParentBranch`) y se publica con squash en ella (`PublishTaskSpec.IntoBranch`, línea `Forge-Parent-Task`); los `gates.publish` corren sobre ese candidato como siempre. `merge_task` tiene las dos fases de una publicación: `prepare` calcula el merge con `git merge-tree` y lo confirma con `commit-tree` (padres: tip de la historia y tip de la Task, autor y fechas del tip de la Task, líneas `Forge-Story`, `Forge-Task`, `Forge-Operation`, `Forge-Source-*`), sin mover nada, y devuelve `candidate_tree` y `source_tree` para que el servidor reutilice la evidencia si son iguales; `advance` mueve la historia con compare-and-swap, guarda el tip de la Task bajo `refs/forge/stories/<story>/tasks/<op>` y borra la rama y los worktrees. Una Task sin cambios no hace merge; un conflicto, una historia movida o bloqueada son resultados que no tocan nada. `MergeTaskOutput.Checkpoint` lleva el último punto alcanzado (`candidate_created` tras `prepare`, `completed` cuando la historia ya está en el merge y la rama de la Task ha desaparecido) para que el servidor lo guarde y reanude desde él. **Circuito** (`internal/circuit/parent_task.go`): antes del primer paso de una Subtask cuya Task aún no tiene rama, `start` encola `create_task_branch` (`TaskID` = id de la Task, con sufijo `-r<n>` tras un rediseño que descartó una rama anterior) y `ExecutionView.ParentTasks` guarda rama, base, tip y estado (`pending → creating → open → merging → merged`); el servidor la registra en `task_branches` con `kind='task'` (`RecordParentBranch`; las ramas `agent_` de las Subtasks llevan `parent_task_id`). Cada Subtask arranca en el tip de la rama de su Task (`WorkspaceTask.ParentBranch`) y se publica con la misma máquina de estados que una Task simple pero con `IntoBranch`: el tip de la historia no se mueve, solo el de la Task (`RecordTaskPublication` con `IntoBranch` actualiza el tip de la fila de la Task). Tras publicar la última Subtask, `startMerge` encola `merge_task` bajo el mismo paso `publish`: `prepare`, el gate `publish_task` sobre el árbol fusionado (la evidencia se reutiliza si el árbol es el de la rama), `advance` con compare-and-swap y lease de la historia; la Task queda `merged`, la historia avanza al merge y el siguiente paso arranca ahí. Un conflicto o un check fallido pausan en el paso `publish`; el reintento no vuelve a publicar la Subtask (la publicación ya está `done`), solo repite el merge con la misma operación `MT-…`. Si `advance` devuelve `ref_advanced` (la historia ya se movió pero falló la limpieza) se registra el avance y se repite `advance` hasta dos veces para terminar la limpieza. Un rediseño con `continue` solo conserva las hojas cerradas (`ExecutionView.ClosedLeaves`: hechas y, si son Subtasks, de una Task ya fusionada); las Subtasks de una Task sin fusionar viven solo en su rama, que se descarta (`resetParents`, fila `discarded`). Quien lee el progreso recibe `parents` y `parent_task_id` en cada hoja, y la web los anida (`executionRows`). **Pendiente de otras unidades**: el informe de la Task (`task_report`) y la reconciliación tras una caída del servidor entre el resultado del runner y su aplicación (el mismo hueco conocido de `publish_unit`). `circuit.enqueue` ya exige la capacidad `task-branches` a toda acción con alguno de esos campos (`withTaskBranches`). La limpieza solo borra una rama de Task si lleva la marca `forge-parent-task` de una ejecución de la historia. `cleanup_story` borra también las ramas de Task que nunca se fusionaron.
- **Review solo con conflictos**: sin código nuevo; es un `gates.integration.check_types` sin `review`. `integrationDemand` añade el review (`WithReviews`) a toda candidata resuelta por el resolutor.

## Invariantes que conviene no romper

- Git y SQL no son atómicos: cada operación guarda checkpoints, avanza las referencias con compare-and-swap y se reconcilia tras una caída (`ReconcileIntegrations`, reconciliación de la limpieza). Una publicación repetida o una caída después de `ref_advanced` no publican dos veces.
- Una unidad pasa a `done` solo después de publicar y persistir; la publicación se serializa con un lease por `idea_branch_id`.
- Se reutiliza evidencia solo con hash de árbol **y** de configuración (`config_hash`) idénticos; el entorno forma parte del hash.
- La urgencia nunca presenta un check como verde (`skipped`, `urgent_skip`) y no afecta a las pruebas de la unidad, de `finalize_idea` ni de la integración.
- La limpieza valida la pertenencia contra las tablas y nunca toca el destino ni lo ajeno; un destino abierto con cambios locales bloquea la publicación.
- Un flujo v4 no puede volver a la integración automática (`integrate_removed`).
- Ignorar e integrar nunca cambia el estado de un check a superado; el informe de una operación solo se reabre por esa vía.

## Verificación

- **Unitarios con git real** (`isolateGit`, `newRunnerRepo`, `mustGit`): grafos, padres y árboles; colisión de nombres `_2`; destinos `main`, `master` y `production`; `no_changes`; conflictos de texto, borrado/modificación, renombrado y binarios; destino movido, abierto limpio o sucio; publicación repetida; caída tras `ref_advanced`; cancelación; `guardRefs`; limpieza y sus salvaguardas.
- **Extremo a extremo** (`internal/runner/units_e2e_test.go`, `idea_e2e_test.go`; circuito real, runner real y repositorios git reales, con `testdata/fake-claude.sh`, `fake-resolver.sh` y el despachador `fake-claude-idea.sh`):

  | Test | Qué recorre |
  |---|---|
  | `TestUnitsOfAnIdeaEndToEnd` | Dos unidades: ramas `agent_…`, squashes titulados, tips privados, sin repetir pruebas (`tree_identical`), sin tocar el destino. |
  | `TestIdeaFromUnitsToACleanLocalCopyEndToEnd` | Unidades → final → candidata de dos padres con evidencia reutilizada → integración → limpieza: sin ramas salvo `main`, sin worktrees, sin referencias `refs/forge`, historial intacto. |
  | `TestIntegrationOnATargetThatMovedRunsTheTestsAgain` | Destino movido: el árbol del merge es nuevo y la integración ejecuta las pruebas. |
  | `TestPublishingACandidateWhoseTargetMovedLeavesItAlone` | Candidata `stale`, el destino no se toca, nueva operación y limpieza de ambas candidatas. |
  | `TestPublishingIntoADirtyTargetIsHeld` | Destino con cambios locales: publicación retenida, cambios intactos, se integra al limpiarlos. |
  | `TestCancellingTheIntegrationKeepsTheIdea` | Cancelar borra candidata y worktree y conserva la rama de la idea. |
  | `TestAnIdeaNotIntegratedKeepsOnlyItsBranch` | Archivada sin integrar: solo queda `forge/<idea>`; repetir no hace nada. |
  | `TestUrgentSkipOnlyAffectsThePublicationOfTheUnits` | Urgencia: `skipped`/`urgent_skip` en los squashes, la tarea no queda en verde, el ciclo de la unidad sí prueba. |
  | `TestIntegrationWithAConflictIsResolvedEndToEnd` | Conflicto real: el resolutor edita sin hacer commit, el runner hace el merge, el gate lo revisa y el destino avanza a esa candidata. |
  | `TestLegacyUnitsEndToEnd` | Variante heredada con el ciclo anterior. |

- **Comandos**: `go build ./... && go vet ./... && go test ./...`, y en `web/`: `npm run typecheck && npm run build`. Los tests de `internal/store`, `internal/planning` y los de planificación de `internal/runner` necesitan `DATABASE_URL`.
- **Manual**: evaluación del modelo del resolutor sobre conflictos reales (los tests usan un agente simulado).

## Fuera de alcance

Push, PR y despliegue; estrategias de integración distintas de `merge --no-ff`; unidades en paralelo; reset de flujos; `git gc` explícito; omitir por urgencia las pruebas de `finalize_idea` o de la integración.
