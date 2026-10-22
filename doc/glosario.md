# Glosario

Vocabulario de ForgeArrAI. Define los términos que usan la web, la API, la documentación y el código. Cuando un término nuevo convive con el antiguo durante la migración, la columna «Nombre actual» indica dónde sigue apareciendo el nombre antiguo.

## Metodología ágil

| Término | Definición | Nombre actual |
|---|---|---|
| **Historia** (*story*) | Lo que una persona escribe y elabora: contexto, objetivo, decisiones, alcance, fuera de alcance y criterios de aceptación. Se ejecuta traduciéndola en Tasks. | Idea (`idea`, `/api/v1/ideas`, JSON y código). La base de datos ya usa `stories`, `story_*` y `story_id` |
| **Historia completa** | Historia elaborada en su totalidad, sin dividir ni planificar. Es el texto que la fase de elaboración produce. Ver [fase de elaboración](handoffs/fase_elaboracion_historia.md#historia-completa). | — |
| **Task** | Unidad de trabajo que un agente ejecuta en una sola sesión. Tiene su propio `.md` de especificación y produce, al cerrarse, un informe de Task. | Unidad (`unit`, `PlanUnit`, `TaskUnit`, rutas y JSON). La base de datos ya usa `task_branches`, `task_selections`, `task_budget_events` y `task_id` |
| **Subtask** | Paso opcional dentro de una Task. Cada Subtask se publica como un commit en la rama de su Task. Una Task sin Subtasks se ejecuta como una sola unidad. | — |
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
| **Rama de Task** | Rama `forge/<slug>/task-<id>`, creada desde el tip de la historia, que agrupa las Subtasks de una Task. |
| **Publicar** | Aplicar con squash el trabajo de una Task o Subtask en su rama de destino. |
| **Fusionar Task** | Unir la rama de una Task a la historia con `merge --no-ff`. |
| **Historial git resultante** | Historial de commits que deja la integración. Es lo que se entiende por «gráfico de commits»; no existe una vista propia. |

Los nombres en git y en disco usan el vocabulario nuevo para lo que se cree nuevo: carpeta `stories/`, referencias `refs/forge/stories/<story>/tasks/<op>` y líneas `Forge-Story` y `Forge-Task`. Las referencias y commits antiguos (`ideas/`, `refs/forge/ideas/…`, `Forge-Idea`, `Forge-Unit`) se mantienen como están.

## Variables de plantilla

Estado hoy: el motor solo sustituye las variables antiguas. Las nuevas se introducen en la unidad de plantillas; hasta entonces **no se deben usar en skills**.

| Nueva | Antigua (alias) | Estado |
|---|---|---|
| `{{task.*}}` | `{{unit.*}}` | Planificado (unidad de plantillas) |
| `{{previous_tasks}}` | `{{previous_units}}` | Planificado (unidad de plantillas) |
| `{{story_tip}}` | `{{idea_tip}}` | Planificado (unidad de plantillas) |

## Términos que no cambian

| Término | Definición |
|---|---|
| **Elaboración** | Fase en la que una historia se desarrolla conversando con la IA. No planifica ni implementa. |
| **Planificación** | Fase que divide una historia completa en Tasks y Subtasks. |
| **Revisión** | Fase que revisa un plan antes de su aprobación. |
| **Implementación** | Ejecución de las Tasks por los agentes. |
