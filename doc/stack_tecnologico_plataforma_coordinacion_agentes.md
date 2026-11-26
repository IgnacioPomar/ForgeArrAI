# Plataforma de Coordinación de Agentes
## Decisión tecnológica

**Estado:** Selección tecnológica de referencia  
**Objetivo:** fijar el stack tecnológico base antes de definir el alcance del MVP.

---

# 1. Principios de decisión

- El **runner es el componente activo**.
- El backend es un **control plane pasivo y transaccional**.
- PostgreSQL mantiene el estado operacional autoritativo.
- El servidor almacena la documentación y usa Git internamente para versionar su contenido, en un repositorio propio separado de los repositorios de los proyectos.
- Los agentes, runners y herramientas consultan y alimentan al control plane.
- El backend no mantiene workflows vivos en memoria.
- Bloqueos, dependencias y esperas se modelan como estado persistido.
- Se prioriza simplicidad operacional.
- Server, runner y CLI compartirán lenguaje y contratos, pero se comunicarán mediante APIs públicas versionadas.

---

# 2. Stack seleccionado

| Capa / componente | Tecnología | Responsabilidad |
|---|---|---|
| Frontend | **Vue 3 + TypeScript + Vite + Pinia** | Dashboard, Human Inbox, roadmaps, decisiones, progreso y administración |
| Backend / Control Plane | **Go** | API, dominio, estados, políticas, dependencias, autenticación y persistencia |
| Runner | **Go** | Ejecución activa de agentes, Git, worktrees, devcontainers, gates y procesos |
| CLI | **Go** | Operación humana y automatizada |
| Base de datos | **PostgreSQL** | Estado, relaciones, ejecuciones, ejecuciones, reviews, findings, eventos y auditoría |
| Búsqueda vectorial | **pgvector**, opcional | Embeddings y recuperación semántica |
| SCM principal | **Forgejo** | Repositorios, branches, PRs, CI y webhooks |
| SCM externo opcional | **GitHub como mirror/backup** | Redundancia y visibilidad externa |
| Knowledge / documentación | **Servidor Go + Markdown + Git interno** | El servidor almacena y versiona especificaciones, ADRs, manuales, documentación e investigaciones |
| Entornos | **Docker + Devcontainers** | Aislamiento y reproducibilidad |
| API principal | **REST sobre HTTPS** | Comunicación servidor, frontend, CLI y runners |
| Actualización UI | **SSE** | Eventos de progreso, bloqueos y decisiones |
| Runner-servidor | **Pull + long polling** | El runner solicita trabajo; el servidor no necesita alcanzar al runner |
| API para agentes | **REST inicialmente** | Ejecuciones, handoffs, notas, reviews y decisiones |
| Adapter para agentes | **MCP posteriormente** | Exposición de capacidades como herramientas |
| Autenticación de agentes | **JWT efímero por Execution** | Identidad, scopes y trazabilidad |
| Acceso PostgreSQL | **pgx + sqlc** | SQL explícito con código Go tipado |
| Migraciones | **goose** | Migraciones SQL versionadas |
| Arquitectura backend | **Monolito modular** | Bounded contexts claros sin microservicios prematuros |
| Observabilidad | **Prometheus + Grafana**, cuando sea necesaria | Métricas y operación |
| Contratos | **JSON + JSON Schema / OpenAPI** | Contratos públicos versionados |

---

# 3. Backend / Control Plane

**Tecnología: Go**

Responsabilidades:

- APIs;
- autenticación y autorización;
- persistencia;
- máquinas de estados;
- dependencias;
- selección de ejecuciones `READY`;
- handoffs;
- reviews y findings;
- Human Decisions;
- policies;
- webhooks de Forgejo;
- auditoría y provenance;
- serving de datos al frontend.

El backend no ejecuta activamente agentes ni mantiene workflows vivos en memoria.

---

# 4. Runner

**Tecnología: Go**

Responsabilidades:

- pedir trabajo al servidor;
- gestionar workspaces y worktrees;
- crear/cambiar branches;
- iniciar/parar devcontainers;
- inyectar credenciales temporales;
- lanzar agentes;
- ejecutar herramientas;
- lanzar builds, tests y mutation gates;
- ejecutar reviews;
- publicar checkpoints y handoffs;
- suspender/reanudar ejecuciones;
- cambiar a otro PR cuando una Task queda bloqueada;
- mantener heartbeats;
- aplicar recovery tras fallos.

El servidor no necesita conectividad entrante hacia el runner.

---

# 5. CLI

**Tecnología: Go**

Binario autocontenido que consume únicamente APIs públicas del servidor.

Ejemplos:

```bash
coord status
coord task show TASK-123
coord task context TASK-123
coord review run TASK-123 --type adversarial
coord decision list
coord handoff show HO-123
```

---

# 6. Frontend

**Vue 3 + TypeScript + Vite + Pinia**

Responsabilidades:

- dashboard multiusuario;
- vista multiproyecto;
- roadmaps y milestones;
- progreso;
- runners y agentes;
- Human Inbox;
- Human Decisions;
- Tasks y dependencies;
- executions y handoffs;
- reviews y findings;
- PRs y CI;
- costes y contexto;
- Knowledge Core.

El frontend no contiene lógica de dominio autoritativa.

---

# 7. PostgreSQL

PostgreSQL será la **fuente de verdad del estado operacional**.

Almacenará:

- Users y Organizations;
- Projects;
- Tasks y Plans;
- Dependencies;
- Agents, Sessions, Executions y Attempts;
- Workspaces;
- Requests;
- Handoffs;
- Agent Notes;
- Human Decisions;
- Reviews y Findings;
- Gates;
- Policies;
- Events;
- Permissions;
- auditoría;
- costes;
- referencias Git.

Capacidades relevantes:

- JSONB;
- recursive CTE;
- `FOR UPDATE SKIP LOCKED`;
- advisory locks;
- full-text search;
- `LISTEN / NOTIFY`;
- constraints;
- transactional outbox.

---

# 8. pgvector

**pgvector** será opcional.

Casos de uso:

- búsqueda semántica;
- selección de contexto;
- similitud entre artefactos;
- recuperación de decisiones, handoffs o documentación relacionada.

La búsqueda estructurada y relacional seguirá siendo prioritaria.

---

# 9. Acceso a datos

## pgx

Driver PostgreSQL principal.

## sqlc

Generación de código Go tipado a partir de SQL explícito.

Principio:

> SQL será parte explícita de la arquitectura; no se ocultará detrás de un ORM pesado.

No se selecciona GORM como mecanismo principal.

---

# 10. Migraciones

**goose**

Las migraciones se almacenarán como SQL versionado:

```text
migrations/
  00001_create_projects.sql
  00002_create_tasks.sql
  00003_create_dependencies.sql
  00004_create_executions.sql
```

Se selecciona por simplicidad, integración natural con Go y buen soporte de migraciones SQL.

---

# 11. Git y Knowledge

El servidor será el propietario del almacén documental. Guardará el contenido versionable en un repositorio Git gestionado desde el propio ejecutable Go, separado de los repositorios de código de los proyectos. Git es un detalle de persistencia del servidor: frontend, CLI, agentes y runners acceden a la documentación mediante la API pública.

El repositorio documental interno contendrá:

- Specifications;
- ADRs;
- manuales;
- documentación técnica;
- documentación funcional;
- investigaciones.

PostgreSQL será autoritativo para metadata, relaciones, permisos y estado. El servidor coordinará las escrituras de contenido y metadata y conservará la referencia a la versión Git correspondiente.

Ejemplo:

```text
Task.status             → PostgreSQL
Execution.status        → PostgreSQL
Specification.metadata  → PostgreSQL
Specification.body      → almacén documental Git del servidor
Documentation.metadata  → PostgreSQL
Documentation.body      → almacén documental Git del servidor
```

El Git documental no es el repositorio del proyecto ni se utilizará como base de datos del workflow.

---

# 12. Forgejo

**Forgejo** será el SCM principal.

Responsabilidades:

- repositorios;
- branches;
- commits;
- pull requests;
- code review;
- CI;
- webhooks;
- merge status;
- permisos SCM;
- mirrors.

La plataforma de coordinación mantendrá referencias hacia estos objetos, pero no los sustituirá.

---

# 13. GitHub

Uso opcional:

```text
Forgejo
   ↓ mirror
GitHub
```

Casos:

- backup externo;
- repositorios públicos;
- visibilidad profesional;
- redundancia.

Forgejo seguirá siendo el SCM operacional principal.

---

# 14. Docker y Devcontainers

**Docker + Devcontainers**

Uso:

- aislamiento;
- reproducibilidad;
- ejecución de agentes;
- workspaces;
- herramientas específicas por proyecto;
- credenciales efímeras;
- builds;
- tests.

Cada Execution podrá registrar:

```yaml
workspace:
  repository:
  branch:
  worktree:
  base_commit:
  container:
  environment:
```

---

# 15. API

## REST + HTTPS

API principal:

```text
/api/v1/projects
/api/v1/executions
/api/v1/executions
/api/v1/handoffs
/api/v1/reviews
/api/v1/findings
/api/v1/decisions
```

Go utilizará `net/http` y `crypto/tls`.

## API específica para runners

```text
POST /runner/v1/next-action
POST /runner/v1/heartbeat
POST /runner/v1/checkpoint
POST /runner/v1/result
POST /runner/v1/failure
```

Los runners no estarán obligados a reconstruir el workflow mediante numerosos endpoints CRUD.

---

# 16. Modelo Pull

La comunicación será iniciada por el runner:

```text
Runner
   │ HTTPS
   ▼
Server
```

Ventajas:

- runners detrás de NAT;
- portátiles;
- firewalls;
- cero puertos entrantes necesarios;
- despliegue sencillo.

---

# 17. Long Polling

El runner podrá solicitar la siguiente acción mediante long polling:

```text
Runner
  ↓
POST /runner/v1/next-action
  ↓
Server waits until:
  - work available
  - timeout
```

Proporciona comportamiento cercano a push sin conectividad entrante al runner.

---

# 18. SSE

**Server-Sent Events** para actualizaciones del frontend.

Ejemplos:

- TaskStarted;
- TaskBlocked;
- HumanDecisionRequested;
- HumanDecisionResolved;
- HandoffPublished;
- ReviewCompleted;
- FindingCreated;
- GateFailed;
- PullRequestCreated;
- CICompleted.

WebSockets no son necesarios inicialmente.

---

# 19. MCP

MCP será un adapter posterior, no parte del dominio.

Ejemplos:

```text
task_get
task_context
handoff_publish
review_run
finding_resolve
decision_get
knowledge_search
note_create
```

---

# 20. Autenticación de agentes

**JWT efímero por Execution**

Ejemplo lógico:

```json
{
  "sub": "execution:EX-183",
  "agent": "backend-implementer",
  "project": "PROJECT-12",
  "workspace": "WS-31",
  "scope": [
    "task:read",
    "handoff:write",
    "note:write"
  ]
}
```

El runner inyectará:

```text
AGENT_TOKEN=<temporary-token>
```

Características:

- corta duración;
- revocable;
- scope mínimo;
- ligado a Execution;
- auditable;
- nunca almacenado en Git.

---

# 21. Arquitectura backend

Se utilizará un **monolito modular**.

Ejemplo:

```text
internal/
  identity/
  projects/
  work/
  agents/
  execution/
  coordination/
  review/
  knowledge/
  documentation/
  scm/
  workflow/
  observability/
```

No se utilizarán microservicios inicialmente.

---

# 22. Monorepo

Server, runner y CLI vivirán inicialmente en un monorepo:

```text
platform/
├── cmd/
│   ├── server/
│   ├── runner/
│   └── cli/
├── internal/
│   ├── identity/
│   ├── projects/
│   ├── work/
│   ├── agents/
│   ├── execution/
│   ├── coordination/
│   ├── review/
│   ├── knowledge/
│   ├── auth/
│   └── forgejo/
├── pkg/
│   ├── api/
│   ├── client/
│   └── contracts/
├── schemas/
├── migrations/
├── web/
└── docs/
```

---

# 23. Separación Server / Runner

Aunque ambos estén escritos en Go, sólo compartirán contratos y librerías públicas.

El runner podrá depender de:

```text
public protocol
public contracts
API client
```

No de:

```text
internal/server/*
```

Esto conserva la posibilidad futura de implementar runners en otros lenguajes.

---

# 24. Contratos públicos

Tecnologías:

- JSON;
- JSON Schema;
- OpenAPI.

Entidades especialmente relevantes:

```text
Plan
ContextManifest
Handoff
Review
Finding
Checkpoint
HumanDecision
RunnerAction
RunnerResult
```

Todos los contratos públicos deberán versionarse.

---

# 25. Eventos y jobs

No se selecciona inicialmente un broker externo.

Se utilizarán capacidades de PostgreSQL:

- transactional outbox;
- jobs table;
- leases;
- retry;
- `SKIP LOCKED`;
- `LISTEN / NOTIFY` cuando aporte valor.

---

# 26. Observabilidad

Cuando sea necesaria:

- **Prometheus**
- **Grafana**

Métricas:

- tasks;
- executions;
- duración;
- costes;
- tokens;
- retries;
- blocked time;
- runners;
- reviews;
- findings;
- CI;
- context consumption.

---

# 27. Tecnologías deliberadamente no seleccionadas inicialmente

No se introducirán sin una necesidad demostrada:

- Kafka;
- RabbitMQ;
- Redis;
- Redis Streams;
- Kubernetes;
- Neo4j;
- Elasticsearch;
- Temporal;
- microservicios;
- service mesh;
- event sourcing completo;
- CQRS distribuido.

PostgreSQL + Go + Forgejo cubren las necesidades conocidas.

---

# 28. Criterios de reconsideración

## Broker externo

Considerarlo si:

- PostgreSQL deja de ser suficiente;
- existe volumen significativo de eventos;
- múltiples consumidores independientes necesitan streams;
- aparecen integraciones distribuidas complejas.

## Redis

Sólo ante una necesidad real de cache distribuida o estructuras volátiles.

## Elasticsearch/OpenSearch

Sólo si full-text de PostgreSQL deja de ser suficiente.

## Neo4j

Sólo si las relaciones alcanzan una complejidad que PostgreSQL ya no resuelva de forma razonable.

## Kubernetes

Sólo si despliegue, escala o alta disponibilidad justifican su coste operacional.

## Microservicios

Sólo cuando existan límites operacionales o de escalabilidad que hagan insuficiente el monolito modular.

---

# 29. Arquitectura resultante

```text
                         ┌────────────────────────────┐
                         │ Vue 3 + TypeScript         │
                         │ Vite + Pinia               │
                         └─────────────┬──────────────┘
                                       │
                                  REST / SSE
                                       │
                         ┌─────────────▼──────────────┐
                         │     Control Plane          │
                         │           Go               │
                         │ Domain / API / Policies    │
                         │ State / Auth / Knowledge   │
                         └─────────────┬──────────────┘
                                       │
                                  PostgreSQL
                                       │
                         ┌─────────────┴──────────────┐
                         │                            │
                    State / Events               Metadata
                         │
                         ▼
                  ┌──────────────┐
                  │  Go Runner   │
                  └──────┬───────┘
                         │
                         ├── Devcontainers
                         ├── Agents
                         ├── Git / Worktrees
                         ├── Tests
                         ├── Mutation Gates
                         └── Reviews
                                  │
                                  ▼
                               Forgejo
                                  │
                                  └── optional mirror → GitHub

Knowledge (gestionado por el servidor):
    PostgreSQL metadata
          +
    repositorio Git interno / Markdown content
```

---

# 30. Selección final

```text
Frontend
    Vue 3
    TypeScript
    Vite
    Pinia

Backend / Control Plane
    Go

Runner
    Go

CLI
    Go

Database
    PostgreSQL
    pgvector opcional

Database access
    pgx
    sqlc

Migrations
    goose

SCM / PR / CI
    Forgejo

External mirror
    GitHub opcional

Knowledge
    Markdown
    Git interno gestionado por el servidor

Runtime / Isolation
    Docker
    Devcontainers

API
    REST / HTTPS

UI events
    SSE

Runner protocol
    HTTPS pull
    long polling

Agent integration
    REST inicialmente
    MCP posteriormente

Agent authentication
    JWT efímero por Execution

Architecture
    Modular monolith
    Monorepo
```

Esta combinación constituye la arquitectura tecnológica de referencia sobre la que se definirá posteriormente el MVP.
