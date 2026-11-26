# Glosario

Vocabulario de ForgeArrAI. Define los términos que usan la web, la API, la documentación y el código. Cuando un término nuevo convive con el antiguo durante la migración, la columna «Nombre actual» indica dónde sigue apareciendo el nombre antiguo.

## Metodología ágil

| Término | Definición | Nombre actual |
|---|---|---|
| **Historia** (*story*) | Lo que una persona escribe y elabora: contexto, objetivo, decisiones, alcance, fuera de alcance y criterios de aceptación. Se ejecuta traduciéndola en Tasks. | Idea (`idea`, `/api/v1/stories`, JSON y código). La base de datos ya usa `stories`, `story_*` y `story_id` |
| **Historia completa** | Historia elaborada en su totalidad, sin dividir ni planificar. Es el texto que la fase de elaboración produce. Ver [fase de elaboración](handoffs/fase_elaboracion_historia.md#historia-completa). | — |
| **Task** | Unidad de trabajo que un agente ejecuta en una sola sesión. Tiene su propio `.md` de especificación y produce, al cerrarse, un informe de Task. | Unidad (`unit`, `PlanUnit`, `TaskUnit`, rutas y JSON). La base de datos ya usa `task_branches`, `task_selections`, `task_budget_events` y `task_id` |
| **Subtask** | Paso opcional dentro de una Task. Cada Subtask se publica como un commit en la rama de su Task. Una Task sin Subtasks se ejecuta como una sola unidad. El plan guarda el árbol (`plan_versions.tasks`, un solo nivel); las hojas (la Task sin Subtasks o cada Subtask) son lo que se puntúa, se selecciona (`task_selections`, con `parent_task_id` en las Subtasks) y se ejecuta. | — |
| **Ejecución** (*execution*) | Ejecución de una historia: el conjunto de Tasks que se lanzan para construirla, con sus intentos (*attempts*). Es la entidad, no un proceso. | `tasks` (ruta `/tasks`, JSON y código). La tabla ya es `executions` |
| **Intento** (*attempt*) | Cada vez que se lanza una Task dentro de una ejecución. Un intento se mide con uno o más runs. | `executions` (columna JSON) |
| **Run** | Proceso concreto de un runner que ejecuta una acción (planificar, elaborar, implementar, publicar, etc.) y deja un transcript. Una ejecución o un intento generan varios runs. | `run` (tabla `runs`) |
| **Skill** | Instrucción versionada que guía a un agente en una fase o en una Task. Se publica con `key@version` y se referencia en la trazabilidad con `skill_ref`. | Prompt (`prompt`, `/prompts`, JSON y código). La base de datos ya usa `skills`, `skill_versions`, `skill_blobs` y `skill_*` |
| **Workflow** | Conjunto versionado de pasos y skills que sigue una ejecución. Solo las versiones publicadas se usan. | Flujo (`flow`, `/flows`, JSON y código). La base de datos ya usa `workflows`, `workflow_versions` y `workflow_id` |
| **Cuaderno** (*space*) | Agrupación de historias con su configuración compartida (por ejemplo, prompts y modelos). | Space |
| **Resumen** (*summary*) | Texto que el agente entrega al terminar una Task o una Subtask: lo construido, los contratos o decisiones nuevos y las desviaciones. Alimenta `previous_tasks`. | — |
| **Informe de Task** | Informe en Markdown que redacta un LLM barato a partir de los resúmenes de las Subtasks de una Task. Lo revisa la persona; no bloquea la fusión. | Informe de implementación (`implementation_reports`) |
| **Tip de la historia** (*story tip*) | Último commit de la rama de la historia, sobre el que se crean las ramas de las Tasks. | Tip de la idea (`idea_tip`) |

## Ramas y commits

| Término | Definición |
|---|---|
| **Rama de agente** | Rama `agent_<ts>` donde trabaja un agente antes de publicar. |
| **Rama de Task** | Rama `forge/<slug>-task-<id>` (`gitname.TaskBranchName`), creada desde el tip de la historia por la acción `create_task_branch`, que agrupa las Subtasks de una Task. No puede ser `forge/<slug>/task-<id>`: git no admite a la vez `refs/heads/forge/<slug>` y una rama bajo ella. |
| **Publicar** | Aplicar con squash el trabajo de una Task o Subtask en su rama de destino: la historia, o la rama de su Task para una Subtask (`PublishTaskSpec.IntoBranch`). |
| **Fusionar Task** | Unir la rama de una Task a la historia con `merge --no-ff` (acción `merge_task`, en dos fases como una publicación: `prepare` crea el candidato y `advance` mueve la historia con compare-and-swap, guarda el tip de la Task en una referencia oculta y borra su rama). El commit lleva la línea `Forge-Task`; el servidor comprueba el árbol del candidato y reutiliza la evidencia si es el de la rama de la Task. La limpieza de la historia borra también las ramas de Task que nunca se fusionaron. |
| **Historial git resultante** | Historial de commits que deja la integración. Es lo que se entiende por «gráfico de commits»; no existe una vista propia. |

Los nombres en git y en disco usan el vocabulario nuevo para lo que se crea nuevo: carpetas `stories/<story>` y `executions/<execution>/tasks/<n>`, referencias `refs/forge/stories/<story>/tasks/<op>` y líneas `Forge-Story`, `Forge-Task`, `Forge-Story-Branch` y `Forge-Story-Tip`. Lo que ya existe (`ideas/`, `tasks/<tarea>/units/<n>`, `refs/forge/ideas/…`, `Forge-Idea`, `Forge-Unit`) no se mueve ni se reescribe: el runner usa donde está una carpeta antigua que existe, y la limpieza reconoce los dos nombres.

## Variables de plantilla

Las skills se escriben con las variables nuevas. Las antiguas siguen valiendo como alias: las versiones publicadas son inmutables y conservan los marcadores con los que se escribieron, y el motor da a ambos nombres el mismo valor (`workflowdef.VariableAliases`). `GET …/meta/skill-variables` lista las antiguas con `alias_of`.

| Nueva | Antigua (alias) | Estado |
|---|---|---|
| `{{task.*}}` | `{{unit.*}}` | Vigente |
| `{{previous_tasks}}` | `{{previous_units}}` | Vigente |
| `{{story_tip}}` | `{{idea_tip}}` | Vigente |

## JSON persistido

Los documentos que la plataforma guarda como JSON (`executions.req`, `executions.view`, `executions.attempts`, `merge_reports.content`, el resultado de una ronda de planificación y las definiciones de workflow publicadas) se escriben siempre con los nombres nuevos y se leen con los antiguos: `idea_*` es `story_*`, `units` y `unit` son `tasks` y `task`, `unit_branch` es `task_branch`, `current_unit` es `current_task`, `executions` (los intentos) es `attempts`, y en `merge_reports.content` el `task_id` antiguo (la ejecución) es `execution_id`. Los valores: la etapa `unit` es `task`, el ciclo de vida `idea_branch_v1` es `story_branch_v1` y los pasos `publish_unit` y `finalize_idea` son `publish_task` y `finalize_story`. El código está en `pkg/contracts/compat.go` (`DecodeCompat`) y `internal/workflowdef/legacy.go`. Lo que ya está escrito no se reescribe. Sigue con su nombre antiguo el enumerado `publish_unit` de `merge_reports.operation` (tiene un CHECK en la base de datos).

**Protocolo runner↔servidor.** Los runners que anuncian la capacidad `agile-v1` reciben los nombres nuevos (`story_id`, `task_id`, `execution_id`, `publish_task`, `cleanup_story`, …). Los demás reciben el formato antiguo (`idea_id`, `unit_id`, `task_id` para la ejecución, `publish_unit`, `cleanup_idea`), que traduce el servidor (`contracts.LegacyRunnerAction`) y que se mantiene una versión. El runner nuevo y el servidor leen los dos formatos (`pkg/contracts/runner_compat.go`). Es compatibilidad del protocolo interno, no un alias de la API HTTP.

## Términos que no cambian

| Término | Definición |
|---|---|
| **Elaboración** | Fase en la que una historia se desarrolla conversando con la IA. No planifica ni implementa. |
| **Planificación** | Fase que divide una historia completa en Tasks y Subtasks. |
| **Revisión** | Fase que revisa un plan antes de su aprobación. |
| **Implementación** | Ejecución de las Tasks por los agentes. |
