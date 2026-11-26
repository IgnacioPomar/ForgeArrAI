# Plataforma de Coordinación de Agentes
## Especificación funcional y arquitectónica completa

**Estado:** Especificación de referencia  
**Objetivo:** definir el producto completo antes de decidir qué subconjunto formará parte del MVP.

---

# 1. Visión

La plataforma es un sistema de **coordinación, control, trazabilidad, ejecución y conocimiento para agentes de desarrollo asistidos por IA**.

Su función no es sustituir Git, Forgejo, GitHub, CI/CD, los IDE, los compiladores ni los proveedores de modelos. Su función es mantener el estado estructurado del trabajo, coordinar agentes y humanos, gestionar dependencias, controlar el workflow de ejecución, conservar conocimiento y garantizar trazabilidad.

El sistema debe permitir que múltiples agentes y usuarios:

- trabajen simultáneamente;
- operen sobre uno o varios proyectos relacionados;
- trabajen en varios PR simultáneos;
- utilicen modelos distintos según dificultad, coste, riesgo o rol;
- colaboren sin compartir necesariamente una conversación;
- soliciten capacidades o trabajo a otros agentes;
- queden bloqueados por dependencias o decisiones humanas sin paralizar el resto del trabajo;
- publiquen handoffs estructurados;
- sean revisados por agentes adversariales, arquitectos y otros revisores especializados;
- ejecuten quality gates y mutation gates;
- mantengan documentación viva;
- reutilicen contexto cuando sea rentable;
- descarten sesiones saturadas y reconstruyan contexto mínimo cuando sea necesario;
- permitan supervisión desde una interfaz web multiusuario y multiworkspace.

Principio general:

> **La IA razona cuando hace falta; el software determinista mantiene estado, aplica contratos, ejecuta workflows, valida invariantes y coordina el sistema.**

---

# 2. Objetivos principales

La plataforma debe proporcionar:

1. coordinación estructurada de múltiples agentes;
2. planificación persistente del trabajo;
3. gestión explícita de dependencias;
4. identidad y trazabilidad de agentes, sesiones, ejecuciones e intentos;
5. asignación de agentes/modelos según dificultad, riesgo, rol y coste;
6. control del ciclo de vida de ejecuciones;
7. handoffs estructurados y persistentes;
8. comunicación entre agentes mediante artefactos;
9. notas ligeras entre agentes;
10. revisiones adversariales, arquitectónicas, de seguridad, requisitos y testing;
11. detección de desviación respecto a la petición original;
12. gestión explícita del contexto;
13. reutilización o descarte de sesiones según contexto y coste;
14. quality gates y mutation gates automáticos;
15. integración con Git, Forgejo, PRs y CI;
16. creación y mantenimiento automático de documentación;
17. Knowledge Core compartido;
18. panel web multiusuario;
19. ejecución local mediante runner;
20. posible integración con VS Code;
21. soporte de varios entornos de desarrollo simultáneos;
22. decisiones humanas estructuradas;
23. suspensión y reanudación de trabajos;
24. multiplexación de ejecuciones mientras existen bloqueos humanos;
25. observabilidad, auditoría, métricas y costes;
26. API, CLI y MCP;
27. seguridad, ACL e identidad criptográfica;
28. exportabilidad y ausencia de lock-in.

---

# 3. No objetivos

El sistema no pretende reemplazar:

- Git;
- Forgejo;
- GitHub;
- GitLab;
- sistemas CI/CD;
- compiladores;
- gestores de paquetes;
- frameworks de testing;
- herramientas de mutation testing;
- IDEs;
- proveedores LLM;
- shells;
- contenedores;
- sistemas de observabilidad existentes.

La plataforma los **coordina, referencia y automatiza**, pero no reinventa su funcionalidad.

---

# 4. Principios arquitectónicos

## 4.1. Agentes intercambiables

La identidad lógica de un agente no debe depender de un modelo concreto.

Ejemplo:

```text
Agent: Backend Architect
Role: architecture-reviewer

Execution:
  Provider: OpenAI
  Model: GPT-X
```

Otra ejecución del mismo agente puede utilizar otro proveedor o modelo.

---

## 4.2. Estado fuera del LLM

El estado del workflow no puede residir únicamente en la conversación de un agente.

Debe persistirse externamente.

El agente consume una proyección explícita y versionada del estado.

---

## 4.3. Comunicación mediante artefactos

La comunicación importante debe expresarse mediante objetos estructurados:

```text
Task
Request
Dependency
Handoff
Decision
Review
Finding
Result
AgentNote
Checkpoint
```

La conversación libre puede existir, pero no debe ser el mecanismo principal de coordinación.

---

## 4.4. Trazabilidad por diseño

Debe poder recorrerse:

```text
Requirement
↕
Specification
↕
Decision
↕
Plan
↕
Task
↕
Execution
↕
Handoff
↕
Commit / PR
↕
CI
↕
Review
↕
Documentation
```

---

## 4.5. Determinismo cuando sea posible

Debe evitarse usar IA para decisiones mecánicas.

Ejemplos de lógica determinista:

- comprobar dependencias;
- lanzar gates configurados;
- consultar CI;
- validar schemas;
- pasar estados;
- bloquear/desbloquear;
- seleccionar siguiente ejecución compatible;
- comprobar thresholds;
- registrar resultados;
- determinar si falta una aprobación.

---

## 4.6. Separación entre hechos, opiniones y decisiones

El sistema debe diferenciar:

```text
Fact
Observation
Decision
```

Ejemplo:

```text
Fact:
  CI falló en commit abc123

Observation:
  Reviewer considera que existe acoplamiento excesivo

Decision:
  Se acepta mantener la arquitectura actual hasta v2
```

---

## 4.7. El agente es desechable; el trabajo no

Una sesión, un proceso o incluso un contenedor pueden morir.

El sistema debe conservar suficiente estado para continuar el trabajo con otro agente o nueva sesión.

---

# 5. Planos del sistema

La arquitectura conceptual se divide en tres planos.

## 5.1. Control Plane

Responsable de:

- Projects;
- Roadmaps;
- Milestones;
- Tasks;
- Dependencies;
- Policies;
- Agent selection;
- Scheduling;
- Human Decisions;
- Executions;
- Permissions;
- Workflow state.

## 5.2. Work Plane

Responsable de:

- devcontainers;
- workspaces;
- agentes ejecutándose;
- repositorios;
- branches;
- worktrees;
- PRs;
- builds;
- tests;
- Forgejo;
- CI;
- mutation testing.

## 5.3. Knowledge Plane

Responsable de:

- requirements;
- specifications;
- handoffs;
- decisions;
- ADRs;
- reviews;
- findings;
- notes;
- investigations;
- documentación;
- manuales.

---

# 6. Bounded Contexts

## 6.1. Work Management

Incluye:

- Project;
- Roadmap;
- Milestone;
- Requirement;
- Specification;
- Plan;
- Task;
- Step;
- Substep;
- Dependency;
- Priority;
- Risk;
- Status.

---

## 6.2. Agent Management

Incluye:

- Agent Identity;
- Role;
- Capability;
- Provider;
- Model;
- Profile;
- Permissions;
- Session;
- Execution;
- Attempt.

---

## 6.3. Execution

Responsable de:

- inicio de ejecuciones;
- construcción de contexto;
- herramientas;
- runtime;
- resultados;
- errores;
- suspensión;
- continuación;
- consumo;
- coste.

---

## 6.4. Coordination

Incluye:

- Requests;
- Dependencies;
- Handoffs;
- Agent Notes;
- subscriptions;
- inboxes;
- bloqueos;
- resolución de dependencias;
- señales entre agentes.

---

## 6.5. Review & Assurance

Incluye:

- adversarial reviews;
- architecture reviews;
- security reviews;
- requirement alignment reviews;
- test reviews;
- findings;
- remediation;
- quality gates;
- mutation gates.

---

## 6.6. Knowledge

Incluye:

- Markdown;
- Notes;
- ADRs;
- Specifications;
- Handoffs;
- Investigations;
- Documentation;
- Manual;
- References.

---

## 6.7. Documentation

Incluye:

- detection of documentation impact;
- documentation tasks;
- documentation generation;
- review;
- publication.

---

## 6.8. Source Control Integration

Incluye:

- Git;
- Forgejo;
- GitHub;
- GitLab;
- Repository;
- Branch;
- Commit;
- Pull Request;
- Merge Request;
- Webhooks.

---

## 6.9. CI / Quality Integration

Incluye:

- CI runs;
- test results;
- coverage;
- static analysis;
- mutation testing;
- build artifacts.

---

## 6.10. Identity & Authorization

Incluye:

- User;
- Agent;
- Service Account;
- Token;
- Role;
- Permission;
- ACL;
- Scope.

---

## 6.11. Model Gateway

Incluye:

- model abstraction;
- provider adapters;
- selection;
- cost;
- token usage;
- capabilities;
- versioning.

---

## 6.12. Observability & Audit

Incluye:

- logs;
- event history;
- audit trail;
- metrics;
- cost;
- duration;
- traces;
- failures.

---

# 7. Multiusuario

La plataforma debe soportar varios usuarios simultáneos.

Entidades mínimas:

```text
Organization
User
Project
Workspace
Agent
Execution
```

Debe poder haber:

- varios usuarios en una organización;
- varios usuarios supervisando distintos proyectos;
- varios usuarios actuando sobre el mismo proyecto;
- distintos permisos;
- distintas Human Inboxes;
- trazabilidad de quién tomó cada decisión.

---

# 8. Context

Un Context delimita un espacio lógico de conocimiento o trabajo.

Ejemplos:

```text
project: Ulula
project: SiteEngine
personal: architecture
research: agent-systems
```

Propiedades:

```yaml
id:
type:
name:
parent_context:
owner:
visibility:
metadata:
created_at:
updated_at:
```

Los contextos pueden ser jerárquicos.

---

# 9. Project

```yaml
id:
context_id:
organization_id:
name:
description:
status:
repositories:
default_policies:
knowledge_context:
created_at:
updated_at:
```

Estados:

```text
planned
active
paused
completed
archived
```

---

# 10. Roadmap y Milestone

Un proyecto puede contener:

```text
Project
 ├── Roadmap
 └── Milestones
```

Los milestones agrupan trabajo orientado a objetivos y permiten calcular progreso.

---

# 11. Requirement

Representa la necesidad original.

Debe conservarse porque sirve como referencia para detectar deriva.

```yaml
id:
project_id:
title:
description:
source:
author:
priority:
acceptance_criteria:
constraints:
status:
created_at:
version:
```

Las modificaciones significativas generan nuevas versiones.

---

# 12. Specification

Traduce requisitos a una definición funcional/técnica precisa.

```yaml
id:
project_id:
requirements:
title:
content:
risk_level:
assumptions:
constraints:
acceptance_criteria:
author:
status:
version:
```

Estados:

```text
draft
review
approved
superseded
archived
```

---

# 13. Risk

El riesgo y la dificultad son conceptos distintos.

Dimensiones:

```yaml
functional:
architectural:
security:
data:
operational:
compatibility:
documentation:
overall:
```

Escala:

```text
trivial
low
medium
high
critical
```

El nivel de riesgo determina gates y revisiones obligatorias.

---

# 14. Plan

Una Specification puede transformarse en un Plan estructurado.

Debe poder generarlo un agente y validarlo software convencional.

Ejemplo:

```json
{
  "phases": [
    {
      "id": "P1",
      "name": "Domain changes",
      "difficulty": "medium",
      "steps": [
        {
          "id": "P1-S1",
          "task": "Introduce interface X",
          "difficulty": "low",
          "risk": "medium"
        }
      ]
    }
  ]
}
```

Una vez aceptado, el plan debe poder ser gestionado sin IA.

---

# 15. Task

Task principal de trabajo.

```yaml
id:
project_id:
parent_task:
plan_id:
specification_id:
title:
description:
type:
priority:
difficulty:
risk:
status:
assignee:
required_capabilities:
required_gates:
dependencies:
acceptance_criteria:
context_requirements:
created_at:
started_at:
completed_at:
```

Tipos:

```text
analysis
design
implementation
refactor
test
review
documentation
investigation
operations
migration
security
```

---

# 16. Ciclo de vida de Task

```text
PROPOSED
  ↓
PLANNED
  ↓
READY
  ↓
ASSIGNED
  ↓
IN_PROGRESS
  ↓
IMPLEMENTED
  ↓
VERIFYING
  ↓
DONE
```

Estados adicionales:

```text
BLOCKED
HUMAN_BLOCKED
DEPENDENCY_BLOCKED
FAILED
CANCELLED
SUPERSEDED
READY_TO_RESUME
```

`IMPLEMENTED` significa que existe un handoff, no que el trabajo esté aceptado.

`DONE` requiere:

- acceptance criteria;
- dependencies resueltas;
- gates superados;
- findings obligatorios resueltos;
- documentación actualizada cuando corresponda.

---

# 17. Steps y Substeps

Una Task puede dividirse en:

```text
Task
 ├── Step
 │    ├── Substep
 │    └── Substep
 └── Step
```

Cada nivel puede registrar:

- dificultad;
- riesgo;
- dependencias;
- estado;
- responsable;
- resultados.

---

# 18. Dependency

Tipos:

```text
requires
blocks
produces
consumes
supersedes
relates_to
```

Ejemplo:

```text
TASK-B requires TASK-A
```

Puede declarar un output esperado:

```yaml
expected_output:
  type: API_CONTRACT
  identifier: CustomerSearchV2
```

---

# 19. Request

Representa una petición de capacidad o información.

```yaml
id:
requester:
project:
target_component:
requested_capability:
reason:
urgency:
related_task:
status:
```

Workflow:

```text
Request
  ↓
Task
  ↓
Execution
  ↓
Handoff
  ↓
Request fulfilled
```

Estados:

```text
open
accepted
rejected
in_progress
fulfilled
cancelled
```

---

# 20. Workstream / Change Set

Un mismo proyecto puede tener varias líneas de trabajo simultáneas.

```text
Project
 └── Workstream
      ├── Task
      ├── Execution
      ├── Branch
      └── Pull Request
```

Un Workstream representa una línea coherente de cambio.

Puede haber varios Workstreams simultáneos dentro de un mismo proyecto.

---

# 21. Component

```yaml
id:
project:
name:
paths:
repositories:
owners:
contracts:
```

Permite:

- ownership;
- análisis de conflictos;
- contexto selectivo;
- asignación de agentes;
- revisión arquitectónica.

---

# 22. Contract

Representa contratos entre componentes.

Ejemplos:

- REST API;
- event schema;
- interface;
- DB contract;
- file format.

Los handoffs deben declarar cambios contractuales.

Los cambios de contrato pueden generar:

- nuevas dependencies;
- mayor risk;
- ejecuciones consumidoras;
- architecture review;
- documentation impact.

---

# 23. Agent

Agent representa identidad lógica.

```yaml
id:
name:
roles:
capabilities:
permissions:
default_profile:
```

No está ligado permanentemente a un modelo.

---

# 24. Agent Role

Ejemplos:

```text
planner
implementer
architect
adversarial-reviewer
security-reviewer
requirements-reviewer
documentation-writer
test-reviewer
researcher
```

Un Agent puede tener varios roles.

---

# 25. Capability

Ejemplos:

```text
java
cpp
postgresql
architecture-ddd
security-review
frontend-vue
aws
documentation
```

Puede tener nivel:

```text
basic
competent
advanced
expert
```

---

# 26. Model Profile

```yaml
provider:
model:
version:
context_limit:
capabilities:
cost:
latency_class:
reasoning_class:
supports_tools:
supports_structured_output:
```

Debe distinguirse:

```text
model family
model identifier
model version
provider
deployment
```

---

# 27. Session

Representa contexto conversacional reutilizable.

```text
Agent
 ├── Session A
 │    ├── Execution 1
 │    ├── Execution 2
 │    └── Execution 3
 └── Session B
      └── Execution 4
```

Campos:

```yaml
created_at:
last_used_at:
tasks:
estimated_context:
context_domains:
context_summary:
provider_session_id:
status:
```

Estados:

```text
active
idle
saturated
closed
invalid
```

---

# 28. Execution

Una Execution representa una ejecución lógica concreta.

```yaml
id:
agent_id:
task_id:
provider:
model:
model_version:
started_at:
ended_at:
status:
session_reference:
input_context:
tools:
token_usage:
cost:
outputs:
workspace:
```

Estados:

```text
created
running
waiting
suspended
human_blocked
dependency_blocked
completed
failed
terminated
```

---

# 29. Attempt

Una Execution puede tener varios Attempt.

```text
Task
 └── Execution
      ├── Attempt 1
      ├── Attempt 2
      └── Attempt 3
```

Esto permite distinguir:

- fallo de proveedor;
- timeout;
- error de infraestructura;
- retry técnico;

de una nueva ejecución funcional.

---

# 30. Identidad criptográfica del agente

Los agentes deben autenticarse mediante credenciales criptográficas.

El token debe asociarse preferentemente a la **Execution**, no sólo al Agent.

Ejemplo:

```text
AGENT_TOKEN=<short-lived credential>
```

Puede inyectarse al crear el devcontainer.

Claims lógicos:

```yaml
agent:
execution:
user:
project:
workspace:
permissions:
expiry:
```

Características:

- efímero;
- revocable;
- scopes mínimos;
- rotación;
- auditado;
- no persistido en repositorios.

---

# 31. Context Management

Cada Task puede declarar contexto requerido.

```yaml
required_context:
  - specification: SPEC-123
  - component: billing
  - decisions:
      - ADR-74
  - handoffs:
      - HO-193
```

---

# 32. Context Manifest

Cada Execution debe saber exactamente qué recibió.

```yaml
execution: EX-981
context:
  requirements:
    - REQ-11:v3
  specifications:
    - SPEC-17:v2
  decisions:
    - ADR-72
  files:
    - src/billing/*
  handoffs:
    - HO-287
```

---

# 33. Context Builder

Input:

```text
Task
Role
Agent
ContextPolicy
```

Output:

```text
ContextManifest
+
materialized context
```

Debe evitar enviar todo el repositorio o toda la conversación.

---

# 34. Context selection

Las fuentes pueden clasificarse:

```text
required
recommended
retrievable
excluded
```

---

# 35. Progressive disclosure

Preferencia:

```text
minimum context
  ↓
agent detects need
  ↓
query knowledge
  ↓
additional context
```

en vez de precargar demasiado.

---

# 36. Reutilización de sesiones

Al asignar una ejecución:

```text
¿Existe sesión con contexto relevante?
        │
   ┌────┴────┐
   │         │
  sí        no
   │         │
¿contexto    nueva sesión
aceptable?
   │
 ┌─┴─┐
 │   │
sí   no
 │   │
reuse new session
```

Factores:

- contexto consumido;
- relevancia;
- antigüedad;
- número de ejecuciones previas;
- contaminación;
- modelo;
- coste de reconstrucción.

---

# 37. Context Budgeting

Cada Execution puede registrar:

```yaml
context_budget:
  max_tokens:
  warning_threshold:
  hard_threshold:
```

Al superar umbrales puede:

- generar checkpoint;
- resumir;
- cerrar sesión;
- abrir nueva sesión;
- reconstruir contexto mínimo.

---

# 38. Session Digest

Al cerrar una sesión puede generarse un resumen estructurado:

```text
SessionDigest
```

Debe contener:

- conocimiento adquirido;
- decisiones;
- estado;
- pendientes;
- referencias.

No debe sustituir a las fuentes originales.

---

# 39. Handoff

El Handoff representa:

> Esto es lo que la ejecución afirma haber producido.

No es un resumen informal.

```yaml
id:
task_id:
execution_id:
agent_id:
timestamp:
summary:
work_completed:
changes:
contracts_changed:
artifacts_created:
artifacts_modified:
repository_refs:
commits:
pull_requests:
decisions:
assumptions:
risks:
tests:
validation:
documentation_impact:
remaining_work:
known_issues:
consumers:
status:
```

---

# 40. Handoff Contract

Tipos posibles:

```text
ImplementationHandoff
ArchitectureHandoff
ResearchHandoff
DocumentationHandoff
MigrationHandoff
```

Debe existir:

- representación estructurada;
- representación Markdown.

---

# 41. Agent Notes

Las notas son comunicación ligera entre agentes.

No sustituyen a los handoffs.

```yaml
id:
author:
recipients:
task:
project:
scope:
message:
severity:
created_at:
expires_at:
status:
```

Tipos:

```text
FYI
warning
question
answer
coordination
```

Una AgentNote puede convertirse en:

- Decision;
- Request;
- Finding;
- Documentation item.

---

# 42. Human Decision

La intervención humana debe modelarse como entidad propia.

```yaml
id:
project:
task:
question:
context:
options:
recommended_option:
consequences:
requested_by:
blocking_tasks:
created_at:
deadline:
resolution:
resolved_by:
resolved_at:
status:
```

Estados:

```text
open
answered
cancelled
expired
```

---

# 43. HUMAN_BLOCKED

Cuando una Task necesita decisión humana:

```text
Execution
  ↓
HumanDecisionRequired
  ↓
checkpoint
  ↓
Task = HUMAN_BLOCKED
  ↓
Execution suspended
```

La decisión puede tomarse desde la interfaz web.

---

# 44. Multiplexación cuando existe HUMAN_BLOCKED

Un bloqueo humano sólo debe bloquear esa línea de trabajo.

Workflow:

```text
Execution A
  ↓
HUMAN_BLOCKED
  ↓
checkpoint + persist state
  ↓
buscar Task READY compatible
  ↓
cambiar branch/worktree/workspace
  ↓
Execution B
```

La Task A conserva:

```text
Task A
 ├── HUMAN_BLOCKED
 ├── branch
 ├── worktree/workspace
 ├── checkpoint
 ├── session/context reference
 └── pending HumanDecision
```

Cuando el usuario resuelve:

```text
HumanDecisionResolved
  ↓
Task A → READY_TO_RESUME
  ↓
scheduler la selecciona
  ↓
restaura contexto/workspace
  ↓
continúa
```

Principio:

> **Un bloqueo humano debe bloquear el trabajo que necesita la decisión, no bloquear al agente.**

---

# 45. Pool de trabajo de un agente

Ejemplo:

```text
ACTIVE
  TASK-81 / PR-43

SUSPENDED — HUMAN_BLOCKED
  TASK-72 / PR-39

SUSPENDED — DEPENDENCY
  TASK-77 / PR-41

READY
  TASK-84
  TASK-86
```

---

# 46. Checkpoint

Durante ejecuciones largas los agentes pueden producir Checkpoints.

```yaml
id:
task:
execution:
timestamp:
progress:
current_state:
discoveries:
pending_work:
known_issues:
branch:
commits:
context_summary:
```

Permite reanudar tras:

- cierre de sesión;
- crash;
- cambio de agente;
- cambio de modelo;
- saturación de contexto.

---

# 47. Recovery

El runner debe detectar:

```text
agent process died
container died
machine restarted
provider timeout
```

Y reconstruir mediante:

```text
Task
+ latest Checkpoint
+ branch
+ commits
+ Agent Notes
+ ContextManifest
+ Handoffs
```

---

# 48. Review

Tipos:

```text
adversarial
architecture
security
requirements
code
testing
performance
documentation
data
```

```yaml
id:
review_type:
target:
reviewer_agent:
execution:
requested_by:
started_at:
completed_at:
status:
summary:
findings:
provenance:
```

---

# 49. Adversarial Review

Debe buscar activamente:

- defectos;
- edge cases;
- contradicciones;
- vulnerabilidades;
- fallos de tests;
- assumptions incorrectos;
- desviaciones.

Debe recibir contexto acotado:

- requirement;
- specification;
- acceptance criteria;
- relevant decisions;
- handoff;
- código necesario;
- tests.

---

# 50. Architecture Review

Debe analizar:

- bounded contexts;
- dependencias;
- acoplamiento;
- responsabilidades;
- invariantes;
- impacto futuro;
- deuda;
- decisiones previas;
- compatibilidad.

---

# 51. Requirement Alignment Review

Debe comprobar:

> ¿El resultado final sigue resolviendo la petición original?

Comparará:

```text
Requirement
Specification
Plan
Handoff
Implementation
```

Debe detectar:

- omissions;
- scope creep;
- interpretation drift;
- acceptance criteria incompletos;
- implementación técnicamente válida pero funcionalmente equivocada.

---

# 52. Provenance de reviews

Cada Review debe registrar:

```yaml
agent:
execution:
provider:
model:
model_version:
timestamp:
input_manifest:
tool_versions:
prompt_profile_version:
policy_version:
```

---

# 53. Finding

```yaml
id:
review_id:
type:
severity:
title:
description:
evidence:
location:
recommendation:
status:
owner:
resolution:
```

Severidades:

```text
info
minor
major
critical
blocker
```

Estados:

```text
open
accepted
in_progress
resolved
dismissed
deferred
```

Una dismissal requiere motivo.

---

# 54. Remediation loop

```text
IMPLEMENTED
  ↓
REVIEW
  ↓
FINDINGS
  ↓
REMEDIATION
  ↓
HANDOFF
  ↓
RE-REVIEW
```

Las versiones anteriores no se eliminan.

---

# 55. Quality Gate

Ejemplos:

```text
unit-tests
integration-tests
mutation-tests
lint
static-analysis
security-scan
architecture-review
adversarial-review
requirements-review
documentation-review
human-approval
```

---

# 56. Gate Policy

Ejemplo:

```yaml
LOW:
  required:
    - unit-tests

MEDIUM:
  required:
    - unit-tests
    - adversarial-review

HIGH:
  required:
    - unit-tests
    - integration-tests
    - adversarial-review
    - architecture-review

CRITICAL:
  required:
    - unit-tests
    - integration-tests
    - mutation-tests
    - adversarial-review
    - architecture-review
    - security-review
    - human-approval
```

---

# 57. Gate Execution

Al entrar en `IMPLEMENTED`:

```text
workflow engine
  ↓
resolve policy
  ↓
run deterministic checks
  ↓
run AI reviewers
  ↓
persist results
  ↓
evaluate gates
```

El implementador no debe recordar manualmente qué gates lanzar.

---

# 58. Mutation Testing

Se almacena:

```text
mutations
killed
survived
timeout
score
threshold
```

La política decide si bloquear.

---

# 59. Invariantes verificables

Las especificaciones pueden declarar invariantes.

```yaml
invariants:
  - no_external_dependency_from_domain
  - all_new_endpoints_require_authorization
  - backward_compatibility: CustomerAPI-v2
```

Algunas se verifican con herramientas deterministas; otras con IA.

---

# 60. Escalation Policy

Ejemplo:

```text
review fails once
  → same agent fixes

review fails twice
  → new implementation agent

architecture blocker
  → architect agent

ambiguous specification
  → human decision
```

---

# 61. Budget por Task

```yaml
budget:
  max_cost:
  max_context:
  max_retries:
  preferred_models:
```

Puede existir escalado:

```text
economic model
  ↓ failure
mid model
  ↓ failure
reasoning model
```

---

# 62. Tool abstraction

Herramientas de alto nivel:

```text
getTask()
getTaskContext()
requestCapability()
publishHandoff()
runAdversarialReview()
runArchitectureReview()
resolveFinding()
recordDecision()
queryKnowledge()
createAgentNote()
createCheckpoint()
```

Objetivo: ahorrar tokens y evitar preguntas operativas repetitivas.

---

# 63. CLI

Ejemplos:

```bash
coord task show TASK-123
coord task context TASK-123
coord task start TASK-123
coord handoff publish TASK-123 handoff.json
coord review run TASK-123 --type adversarial
coord review run TASK-123 --type architecture
coord finding list TASK-123
coord request create ...
coord decision record ...
coord note create ...
coord checkpoint create ...
```

Formatos:

```text
human-readable
JSON
```

---

# 64. API

Debe existir una API estable, independiente de UI y CLI.

Preferencia:

```text
REST para operaciones
Event stream / webhooks para eventos
```

Los contratos deben versionarse.

---

# 65. MCP

MCP debe actuar como adapter.

Ejemplos:

```text
task_get
task_context
task_complete
handoff_publish
review_run
finding_resolve
knowledge_search
request_create
decision_get
note_create
```

MCP no forma parte del dominio.

---

# 66. Runner local

Debe existir un proceso local independiente de VS Code.

Responsabilidades:

- gestionar workspaces;
- levantar devcontainers;
- inyectar tokens;
- iniciar agentes;
- reanudar sesiones;
- ejecutar siguiente Task;
- cambiar branch/worktree;
- capturar resultados;
- ejecutar herramientas;
- enviar eventos al servidor;
- reaccionar a Human Decisions;
- aplicar recovery.

---

# 67. Extensión VS Code

Puede existir como interfaz opcional sobre el runner.

No debe contener la lógica central.

Funciones posibles:

- mostrar Task actual;
- estado del agente;
- findings;
- Human Decisions;
- lanzar/reanudar;
- abrir PR;
- ver handoff;
- navegar Knowledge.

---

# 68. Automatización de PRs

El runner puede:

```text
Task READY
  ↓
crear o seleccionar branch/worktree
  ↓
iniciar Agent
  ↓
trabajo
  ↓
gates
  ↓
reviews
  ↓
crear PR
  ↓
esperar / siguiente Task
```

Puede mantener varios PR simultáneos.

---

# 69. Forgejo

Forgejo debe soportarse como integración SCM de primera clase.

Funciones:

- repositories;
- branches;
- commits;
- PRs;
- reviewers;
- CI status;
- webhooks;
- issue/PR links;
- actions;
- merge state.

La plataforma no reemplaza Forgejo.

Puede utilizarse GitHub como mirror o backup.

---

# 70. Git integration

Entidades:

```text
Repository
BranchReference
CommitReference
PullRequestReference
```

La plataforma almacena referencias, no blobs Git.

---

# 71. Worktrees y Workspaces

Para múltiples PR simultáneos se recomienda evitar depender de un único checkout.

Ejemplo:

```text
/project
  /worktrees
    /TASK-72 → feature/a
    /TASK-81 → feature/b
    /TASK-84 → feature/c
```

Cada Execution se asocia a un Workspace.

```yaml
workspace:
  repository:
  branch:
  worktree:
  base_commit:
  environment:
  container:
```

---

# 72. Commit provenance

Un commit puede asociarse a:

```text
Task
Execution
Agent
Handoff
```

No es necesario introducir metadata extensa en el mensaje de commit.

---

# 73. CI Integration

```yaml
provider:
pipeline:
run_id:
commit:
started_at:
completed_at:
status:
checks:
artifacts:
```

Los resultados pueden actuar como gates.

---

# 74. Conflictos concurrentes

El sistema debe detectar:

```text
dos ejecuciones modifican el mismo contrato
dos agentes modifican el mismo componente
un Requirement cambia durante una Execution
dos PRs afectan a la misma API
```

---

# 75. Leases / Intents

En lugar de locks estrictos:

```yaml
intent:
  agent:
  execution:
  scope:
  resources:
  expires_at:
```

Ejemplo:

```text
modify src/billing/**
modify Contract CustomerAPI
```

Sirve para advertir conflictos sin bloquear innecesariamente.

---

# 76. Detección de conflictos semánticos

No limitarse a conflictos Git.

Ejemplo:

```text
PR A cambia Customer API
PR B consume Customer API
```

Aunque no haya conflicto textual, existe dependencia semántica.

La detección puede usar:

```text
Task Dependencies
+ Contracts
+ Intended Changes
+ Handoffs
```

---

# 77. Workflow Engine

Debe ser determinista.

Responsabilidades:

- reaccionar a transiciones;
- aplicar reglas;
- lanzar acciones;
- generar eventos;
- bloquear/desbloquear;
- esperar procesos;
- gestionar timeout;
- reintentar;
- decidir siguiente estado.

No necesita ser un BPM complejo en primera instancia.

---

# 78. Event Model

Ejemplos:

```text
TaskCreated
TaskAssigned
TaskStarted
TaskBlocked
HumanDecisionRequested
HumanDecisionResolved
ExecutionSuspended
ExecutionResumed
TaskImplemented
HandoffPublished
DependencySatisfied
ReviewRequested
ReviewCompleted
FindingCreated
FindingResolved
GatePassed
GateFailed
PullRequestCreated
PullRequestMerged
TaskCompleted
DocumentationImpactDeclared
DocumentationUpdated
```

---

# 79. Command / Event Separation

```text
Command:
  RunAdversarialReview

Event:
  AdversarialReviewCompleted
```

Un command expresa intención.

Un event expresa un hecho.

---

# 80. Sincronía

Operaciones síncronas:

- consultas;
- validaciones;
- creación de entidades;
- cambios simples de estado;
- políticas rápidas.

Operaciones asíncronas:

- agentes;
- compilación;
- tests;
- mutation testing;
- reviews;
- documentación;
- indexación;
- CI.

---

# 81. Agent Inbox

Un Agent puede recibir:

```text
assigned tasks
requests
resolved dependencies
findings
handoffs
notes
notifications
```

No debe confundirse con conversación.

---

# 82. Human Inbox

El usuario debe ver sólo aquello que requiere atención.

Ejemplo:

```text
Necesita tu atención (3)

DEC-17  Elegir compatibilidad API
PR-82   Architecture review bloqueada
TASK-91 Agente pide ampliar scope
```

El objetivo es supervisar excepciones, no conversaciones.

---

# 83. Web UI multiworkspace

Debe permitir ver simultáneamente varios entornos.

Ejemplo:

```text
Usuario
 ├── Proyecto A / Workspace 1 / Agent X / working
 ├── Proyecto A / Workspace 2 / Agent Y / human blocked
 ├── Proyecto B / Workspace 3 / Agent Z / review
 └── Proyecto C / Workspace 4 / CI failed
```

Debe mostrar:

- progreso;
- estado;
- PR;
- branch;
- agente;
- modelo;
- coste;
- contexto;
- bloqueos;
- Human Decisions;
- último Handoff;
- findings;
- CI;
- gates.

---

# 84. Vistas web

## Project

- roadmap;
- milestones;
- tasks;
- progress;
- risks;
- blocked work.

## Task

- requirement;
- specification;
- dependencies;
- agent;
- execution;
- handoff;
- commits;
- PR;
- gates;
- findings.

## Agent

- sessions;
- executions;
- costs;
- context;
- models.

## Review

- findings;
- severity;
- status;
- remediation.

## Knowledge

- notes;
- decisions;
- specifications;
- documentation;
- investigations.

---

# 85. Timeline

Cada entidad importante debe mostrar una línea temporal.

```text
09:14 Task started
09:16 Execution EX-19 started
09:47 Commit abc123
09:53 Handoff HO-42
09:54 Adversarial review requested
10:02 Findings created
10:11 Remediation started
```

---

# 86. Knowledge Core

Tipos:

```text
note
specification
decision
handoff
review
investigation
documentation
manual
reference
```

Modelo:

```yaml
id:
context:
type:
title:
content_reference:
metadata:
tags:
author:
provenance:
created_at:
updated_at:
version:
relationships:
```

---

# 87. Markdown

Formato preferente para:

- specifications;
- ADRs;
- manuals;
- investigations;
- technical documentation;
- user documentation;
- notes.

Ventajas:

- legible;
- portable;
- versionable;
- Git-friendly;
- cómodo para agentes.

---

# 88. Base de datos

La DB es fuente de verdad para:

```text
workflow state
relationships
identity
permissions
tasks
executions
dependencies
sessions
reviews
findings
gates
events
metrics
costs
```

---

# 89. Almacenamiento documental del servidor

El servidor almacena la documentación y gestiona su versionado mediante un repositorio Git interno, separado de los repositorios de código de los proyectos. Git es un mecanismo de persistencia del ejecutable Go. Los clientes acceden al contenido y sus versiones mediante la API del servidor.

## DB

Autoritativa para:

```text
states
relationships
identity
executions
permissions
events
metrics
```

## Repositorio Git documental interno / Markdown

Autoritativo para:

```text
specifications
decisions
manuals
technical documentation
product documentation
long-form investigations
```

---

# 90. Regla de autoridad

Ejemplo:

```text
Task.status            → DB
Task.description       → DB
Specification.body     → almacén documental Git del servidor
Specification.metadata → DB
Documentation.body     → almacén documental Git del servidor
Documentation.state    → DB
```

La DB guarda referencias a commit/blob/version del repositorio documental interno. El servidor coordina las escrituras de contenido y metadata. Este repositorio no es el repositorio del proyecto ni la base de datos del workflow.

---

# 91. Decisions / ADR

```yaml
id:
title:
context:
decision:
alternatives:
consequences:
status:
author:
related_tasks:
```

Estados:

```text
proposed
accepted
superseded
rejected
```

---

# 92. Vigencia y caducidad

Artefactos como notas, assumptions o decisiones pueden perder validez.

```yaml
valid_from:
valid_until:
superseded_by:
```

Esto evita alimentar agentes con conocimiento obsoleto.

---

# 93. Documentation Impact

Todo Handoff debe declarar:

```text
none
potential
required
```

Ejemplo:

```yaml
documentation_impact:
  level: required
  areas:
    - user-manual
    - REST API
```

---

# 94. Documentation Pipeline

```text
Handoff
  ↓
Documentation Impact
  ↓
Documentation Task
  ↓
Documentation Agent
  ↓
Documentation Review
  ↓
Publish
```

---

# 95. Manual incremental

La documentación debe actualizarse a partir de:

- documento actual;
- Requirement;
- Specification;
- Decisions;
- Handoff;
- Findings relevantes.

No debe regenerarse todo el manual analizando todo el código.

---

# 96. Documentation Definition of Done

Si existe impacto documental:

```text
Task cannot reach DONE
until documentation requirements are satisfied
```

---

# 97. Documentation provenance

Cada actualización debe registrar:

```text
source handoff
agent
model
execution
timestamp
commit
```

---

# 98. Search

Debe soportar:

- structured filters;
- full text;
- semantic search;
- relationship traversal.

Ejemplo:

> obtener decisiones vigentes relacionadas con Billing que afecten a esta Task.

---

# 99. Permissions

Ámbitos:

```text
Context
Project
Repository
Artifact
Operation
Tool
```

Sujetos:

```text
Human
Agent
Service
```

Ejemplos:

```text
task.read
task.create
task.assign
handoff.publish
review.run
review.override
repository.read
repository.write
documentation.write
agent.spawn
tool.execute
```

---

# 100. Tool Permissions

Ejemplo:

```text
Reviewer:
  repository.read
  review.publish

Implementer:
  repository.read
  repository.write
  handoff.publish
```

---

# 101. Secrets

Nunca deben entrar en contexto normal.

El agente recibe capacidades, no credenciales directas siempre que sea posible.

---

# 102. Isolation

Los agentes pueden ejecutarse en:

- devcontainer;
- container;
- VM;
- sandbox;
- workspace aislado.

La Execution debe registrar el entorno.

---

# 103. Model Independence

Adapters para:

```text
OpenAI
Anthropic
Google
local models
CLI agents
human agents
```

El dominio no debe depender de peculiaridades de proveedor.

---

# 104. External Agent Adapter

Interfaz conceptual:

```text
start()
send()
resume()
terminate()
getUsage()
getResult()
```

Cada provider declara capacidades.

---

# 105. Capability Discovery

Ejemplo:

```text
supportsResume
supportsStructuredOutput
supportsToolCalling
supportsTokenUsage
supportsSessionReuse
```

---

# 106. Agent Instructions

Los perfiles/instrucciones de agentes deben versionarse.

```text
AgentProfile:v7
```

Esto forma parte de la provenance.

---

# 107. Policies

Políticas configurables:

```text
ReviewPolicy
GatePolicy
AgentSelectionPolicy
ContextPolicy
DocumentationPolicy
RetentionPolicy
RetryPolicy
EscalationPolicy
ConflictPolicy
SecurityPolicy
```

Todas deben versionarse.

---

# 108. Agent Selection Policy

Puede considerar:

```text
difficulty
risk
role
capabilities
cost
latency
context reuse
provider availability
data classification
```

---

# 109. Scheduler

Puede seleccionar trabajos según:

```text
priority
dependencies
difficulty
risk
capabilities
available agents
context reuse
cost
workspace availability
human blocks
```

Debe permanecer desacoplado del dominio central.

---

# 110. Retry

Debe existir política explícita.

Nunca deben existir retries ilimitados invisibles.

Cada intento queda registrado.

---

# 111. Error Types

Distinguir:

```text
agent failure
provider failure
tool failure
workflow failure
business rejection
gate failure
infrastructure failure
```

---

# 112. Cancellation

Registrar:

```text
actor
reason
timestamp
partial outputs
checkpoint
```

---

# 113. Idempotencia

Operaciones críticas:

```text
publishHandoff(idempotency_key)
runGate(task, gate, target_version)
saveReview(review_id)
resolveDecision(...)
```

---

# 114. Versionado

Deben versionarse:

- Requirement;
- Specification;
- Plan;
- Policies;
- Agent Profiles;
- Prompt Templates;
- Documentation;
- Decisions cuando corresponda.

Una Review siempre apunta a versiones concretas.

---

# 115. Inmutabilidad histórica

Artefactos históricos:

```text
Execution
Handoff
Review
Finding history
```

No deben sobrescribirse.

Correcciones producen nueva versión o artefacto.

---

# 116. Relaciones entre artefactos

Tipos:

```text
implements
reviews
depends_on
supersedes
generated_from
documents
resolves
produced_by
consumed_by
```

El conjunto forma un grafo lógico.

---

# 117. Auditoría

Debe responder:

- quién;
- qué;
- cuándo;
- sobre qué;
- con qué modelo;
- con qué versión;
- qué contexto;
- qué herramientas;
- qué resultado;
- qué política.

---

# 118. Reproducibilidad

No se puede garantizar reproducción exacta de un LLM.

Sí debe conservarse:

- model;
- version;
- provider;
- prompt/profile;
- ContextManifest;
- commit;
- parameters;
- tools;
- outputs;
- policies.

---

# 119. Observabilidad

Métricas de delivery:

```text
task lead time
execution time
blocked time
review cycles
```

Métricas de calidad:

```text
findings/task
findings by severity
escaped defects
mutation score
review rejection rate
```

Métricas de agente:

```text
success rate
cost
tokens
execution time
rework
```

Métricas de modelo:

```text
cost per accepted task
findings discovered
findings rejected
rework generated
```

---

# 120. Cost Awareness

Cada Execution:

```text
input tokens
output tokens
cached tokens
cost
duration
```

Métricas:

```text
cost/task
cost/project
cost/model
cost/review
cost/resolved-finding
```

---

# 121. Context Economics

Medir:

```text
tokens reused by session
tokens spent rebuilding context
average context per task
context saturation
```

Permite evaluar si realmente compensa reutilizar una sesión.

---

# 122. Comparative Model Evaluation

La provenance permite comparar modelos.

Ejemplo:

```text
Architecture reviews

Model A:
  cost X
  accepted findings Y

Model B:
  cost X2
  accepted findings Y2
```

Puede alimentar AgentSelectionPolicy.

---

# 123. Human participation

Las personas son actores de primera clase.

Pueden:

- realizar Tasks;
- aprobar;
- resolver Findings;
- tomar Decisions;
- ejecutar Gates;
- crear Notes;
- publicar artefactos.

---

# 124. Manual overrides

Registrar:

```text
Gate override
Finding dismissed
Task force-completed
Review skipped
Policy override
```

Siempre con:

```text
actor
timestamp
reason
```

---

# 125. Privacy y clasificación

Artefactos:

```text
public
project
confidential
secret
```

La clasificación condiciona:

- agents;
- providers;
- logging;
- export;
- storage.

---

# 126. Local-only policies

Ejemplo:

```yaml
data_classification: secret
allowed_model_providers:
  - local
```

---

# 127. Knowledge retention

Debe existir política para:

- conversaciones;
- summaries;
- executions;
- prompts;
- outputs;
- logs;
- artifacts;
- costs.

No todo debe conservarse indefinidamente.

Los artefactos de trazabilidad sí requieren fuerte retención.

---

# 128. Exportabilidad

Debe poder exportarse un Project a:

```text
Markdown
JSON
Git repository
```

El producto debe evitar lock-in.

---

# 129. Progress Calculation

El progreso puede derivarse de:

- steps completed;
- tasks completed;
- blocked tasks;
- gates passed;
- milestones.

Debe distinguir:

```text
implemented
verified
done
```

---

# 130. Principio operativo final

Con múltiples entornos y agentes trabajando simultáneamente, el objetivo del sistema no es mostrar varias conversaciones.

El objetivo es que el usuario no necesite observar las conversaciones salvo cuando quiera inspeccionarlas.

El workflow esperado es:

```text
Task
  ↓
Agent
  ↓
Implementation
  ↓
Handoff
  ↓
Gates
  ↓
Reviews
  ↓
PR
  ↓
Next Task
```

Las excepciones se convierten en objetos estructurados:

```text
HumanDecision
Finding
Dependency
Failure
```

El usuario interactúa prioritariamente con esas excepciones.

---

# 131. Resumen conceptual

La plataforma puede entenderse como una capa de:

> **control + memoria + trazabilidad + contratos + ejecución**

situada por encima de agentes, modelos, repositorios y herramientas intercambiables.

No es simplemente un orquestador multiagente.

Su valor principal reside en:

- convertir trabajo IA en estado estructurado;
- desacoplar agentes de modelos;
- persistir el conocimiento;
- minimizar contexto;
- automatizar el trabajo mecánico;
- detectar deriva;
- mantener documentación;
- permitir paralelismo;
- reducir esperas humanas;
- coordinar varios entornos y usuarios;
- proporcionar auditoría completa.

---

# 132. Decisión de alcance posterior

Esta especificación describe el producto completo.

La definición del MVP debe realizarse posteriormente mediante una selección explícita de capacidades.

El MVP no debe redefinir el modelo conceptual; debe ser un subconjunto coherente de esta arquitectura.
