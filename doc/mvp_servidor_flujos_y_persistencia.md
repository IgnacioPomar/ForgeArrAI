# MVP del servidor: workflows por fase, persistencia, API e interfaz

**Estado:** propuesta revisada  
**Referencias:** [especificación general](especificacion_plataforma_coordinacion_agentes.md) y [stack tecnológico](stack_tecnologico_plataforma_coordinacion_agentes.md)

> **Nota (2026-10-14):** el modelo de feature, fases, `progress_json` y workflows de este documento quedó **sustituido** por el de historias, units y flows (ver [fase de historia → plan](handoffs/fase_idea_plan_revision.md) y `internal/workflow`). Los paquetes `feature`, `plan` y `progress` y las rutas `/api/v1/features/*` se retiraron; no hay tablas `features`, `phases` ni `phase_steps`. Lo que sigue es la propuesta original, conservada como referencia. Ver [auditoría de pendientes](auditoria_pendientes.md).

## 1. Principio

El servidor conserva el expediente y el estado, interpreta workflows y decide de forma determinista qué paso está listo. **No ejecuta IA, embeddings ni pruebas.** El runner ejecuta agentes y herramientas. Sin runners, la UI permite consultar peticiones, especificaciones, revisiones, preguntas, pruebas y progreso; también permite comentar, responder y aprobar. El trabajo listo espera en la cola.

Un PBI es un ticket propio de la plataforma. Puede enlazar un issue o PR de Forgejo, pero Forgejo no es su fuente de verdad.

## 2. Expediente de la feature en Git

Cada feature crea un directorio en el **Git documental interno del servidor**, separado del repositorio de código:

```text
projects/{project_id}/features/{feature_id}/
  feature.json
  request/v1.json
  design/
    findings.v1.json
    analysis.v1.json
    questions.v1.json
    review.v1.json
    pbi.v1.json
    pbi.v2.json
  plan/plan.v1.json
  phases/{phase_id}/
    specification.v1.json
    review.v1.json
    implementation.v1.json
    tests.v1.json
  manual/
    impact.v1.json
    proposal.v1.md
```

Los nombres son orientativos: la API identifica artefactos por tipo, fase y versión. JSON conserva permanentemente la petición, PBI, plan, preguntas y respuestas, hallazgos con fuentes, revisiones y resoluciones, especificaciones, handoffs y resultados de pruebas. Puede haber Markdown para lectura humana. Cada versión usada por un agente es inmutable; una corrección crea una versión nueva.

`feature.json` es un índice exportable del expediente: título, versiones vigentes, fases, referencias y estado lógico. **PostgreSQL es autoritativo para el estado operativo**: lo que está en cola, progreso, locks y permisos. La fila `features` guarda `git_path` y `git_commit` de la instantánea publicada. El detalle se lee desde ese commit mediante la API del servidor, no desde la cabeza mutable de Git.

Tras cerrar la feature, siguen consultables la petición original, PBI aprobado, decisiones, fuentes, plan, especificaciones, revisiones, handoffs, commits, pruebas e impacto en manual. No necesitan una tabla por tipo documental. La base de datos mantiene una proyección ligera para listados, filtros, auditoría y ejecución.

## 3. Workflows por fase y proyecto

El comportamiento se define **en la base de datos**, mediante workflows versionados por tipo de fase: `design`, `planning`, `specification`, `development` y, posteriormente, `documentation`. Cada proyecto elige la versión aplicable a cada tipo; puede usar la estándar o una propia. Al entrar en una fase, la instancia fija la versión de workflow. Cambiar la configuración del proyecto no cambia instancias abiertas sin migración explícita.

La columna `definition_json` contiene pasos, dependencias, condiciones deterministas y puertas humanas. No contiene el texto de los prompts. Un paso de agente referencia un **agent type** versionado: función lógica, prompt, esquema de entradas/salidas y perfil de ejecución. El prompt se almacena y versiona en el Git documental de configuración; la base de datos guarda su path, commit y hash. Cada ejecución registra la versión exacta usada. Un mismo agent type puede funcionar con modelos distintos.

Ejemplo de `design`:

```json
{
  "schema_version": 1,
  "phase_type": "design",
  "steps": [
    {"id": "read", "kind": "agent", "agent_type": "project-reader", "outputs": ["findings"]},
    {"id": "analyze", "kind": "agent", "agent_type": "feature-analyst", "after": ["read"], "outputs": ["analysis", "questions", "pbi_draft"]},
    {"id": "answer", "kind": "human", "after": ["analyze"], "when": "blocking_questions_open"},
    {"id": "review", "kind": "agent", "agent_type": "requirements-adversary", "after": ["analyze", "answer"], "inputs": ["request", "findings", "pbi_draft"], "outputs": ["review"]},
    {"id": "resolve", "kind": "agent", "agent_type": "feature-analyst", "after": ["review"], "outputs": ["pbi_revision", "finding_resolutions"]},
    {"id": "approve", "kind": "human", "after": ["resolve"]}
  ]
}
```

El revisor recibe petición original, hallazgos y borrador **por separado y fijados por versión**. Si no hay preguntas bloqueantes, `answer` queda satisfecho automáticamente. Una revisión de un borrador antiguo no habilita la aprobación de otro. Los findings deben resolverse o aceptarse expresamente por el usuario.

`development` puede contener implementador → pruebas unitarias → corrección → verificación. Las pruebas son `kind: "tool"`: las ejecuta el runner sin IA. El bucle de corrección tiene límite visible. `specification` puede requerir varios revisores según proyecto y riesgo. El servidor valida los workflows con JSON Schema, tipos de paso conocidos y predicados permitidos (por ejemplo `questions_answered`, `dependencies_done`, `required_tests_green`). No ejecuta código arbitrario contenido en JSON.

El planner produce `plan/vN.json` con fases, steps, pesos y dependencias. El servidor valida referencias y ausencia de ciclos, materializa el plan y ofrece en paralelo las fases sin dependencias pendientes. Un cambio de plan crea nueva versión; no reescribe la anterior.

## 4. Tablas necesarias

La base de datos contiene lo necesario para buscar, coordinar, autorizar y mostrar progreso **sin recorrer Git en cada listado**.

| Tabla | Campos principales | Finalidad |
|---|---|---|
| `projects` | `id`, `name`, `repository_url`, `default_branch`, `status` | Proyecto y código asociado. |
| `users`, `project_members` | `user_id`, `subject`, `project_id`, `role` | Identidad y permisos humanos. |
| `features` | `id`, `project_id`, `title`, `status`, `git_path`, `git_commit`, `current_phase_type`, `progress_json`, `has_open_questions`, `latest_test_status`, `started_at`, `updated_at`, `completed_at`, `version` | Proyección consultable del ticket. |
| `workflow_definitions` | `id`, `project_id NULL`, `phase_type`, `version`, `definition_json`, `status` | Workflow estándar o específico; inmutable tras activación. |
| `project_workflows` | `project_id`, `phase_type`, `workflow_definition_id` | Selección vigente por proyecto. |
| `agent_types` | `id`, `key`, `name` | Identidad lógica de lector, analista, adversario, etc. |
| `agent_type_versions` | `id`, `agent_type_id`, `version`, `prompt_git_path`, `prompt_git_commit`, `prompt_sha256`, `input_schema_json`, `output_schema_json`, `profile_json` | Prompt y contrato versionados. |
| `phases` | `id`, `feature_id`, `phase_type`, `title`, `status`, `weight`, `progress_json`, `workflow_definition_id`, `started_at`, `completed_at` | Fases materializadas. |
| `phase_dependencies` | `phase_id`, `requires_phase_id` | Dependencias de ejecución. |
| `phase_steps` | `id`, `phase_id`, `step_key`, `kind`, `status`, `weight`, `agent_type_version_id NULL`, `attempt_count`, `started_at`, `completed_at` | Pasos y progreso. |
| `work_items` | `id`, `phase_step_id`, `status`, `runner_id NULL`, `lease_expires_at`, `available_at`, `input_git_commit`, `idempotency_key` | Cola persistente y lease. |
| `executions` | `id`, `work_item_id`, `runner_id`, `agent_type_version_id NULL`, `status`, `started_at`, `ended_at`, `result_git_commit`, `error_kind`, `target_code_commit NULL` | Intentos, tiempos y vínculo a resultados. |
| `runners` | `id`, `name`, `credential_hash`, `capabilities_json`, `last_seen_at`, `status` | Disponibilidad e identidad. |
| `events` | `id`, `feature_id`, `actor_type`, `actor_id`, `event_type`, `payload_json`, `created_at` | Timeline y auditoría. |

`progress_json` es **una proyección derivada, no otra lista editable de trabajo**:

```json
{
  "plan_version": 2,
  "total_weight": 20,
  "done_weight": 9,
  "percent": 45,
  "phases_total": 4,
  "phases_done": 1,
  "steps_total": 12,
  "steps_done": 5,
  "steps_remaining": 7,
  "blocked_reason": "waiting_for_answer"
}
```

Los steps restantes se consultan en `phase_steps`; no se duplican como lista mutable en el JSON de progreso. `has_open_questions` permite filtrar la bandeja sin leer expedientes, mientras que pregunta, respuesta y contexto completos permanecen en Git/JSON. Step, fase, proyección y evento cambian juntos en una transacción. Índices esenciales: `features(project_id, status)`, `features(project_id, has_open_questions)`, `work_items(status, available_at)` y `events(feature_id, created_at)`. La reclamación usa `FOR UPDATE SKIP LOCKED`; un lease vencido no autoriza publicar resultados.

## 5. Workflow de escritura y recuperación

1. El usuario envía una historia. El servidor crea el expediente Git, publica `request/v1.json`, guarda path/commit y materializa `design` con el workflow elegido.
2. El runner pide trabajo. El servidor asigna un step listo, fija versiones de entradas, agent type, prompt y contrato, y concede un lease.
3. El runner ejecuta el agente o herramienta y publica JSON según el esquema de salida. El servidor verifica lease, entradas, idempotencia y estructura, guarda una versión documental y avanza el estado.
4. Las preguntas bloqueantes quedan en JSON y activan `has_open_questions`. El usuario responde por API; el servidor versiona la respuesta y habilita el siguiente step.
5. El adversario revisa entradas separadas. Tras resolver sus findings, el usuario aprueba una versión exacta del PBI.
6. El planner propone fases y dependencias; el servidor valida el grafo. Las fases aptas se ofrecen a runners. La implementación produce handoff y referencia a commit; las pruebas guardan resultado por commit. Una modificación posterior invalida el verde anterior.
7. La feature se cierra cuando sus steps obligatorios, revisiones, preguntas y gates están satisfechos. El expediente completo y los eventos quedan disponibles tras el cierre.

Git y PostgreSQL no comparten transacción. El servidor serializa escrituras por feature, escribe un commit completo y solo entonces publica el nuevo `git_commit` en PostgreSQL. Una operación idempotente repetida no crea otra versión. Un job determinista reconcilia commits huérfanos o proyecciones atrasadas. La API siempre lee el commit publicado por PostgreSQL.

## 6. API REST

Base `/api/v1` para usuarios y `/runner/v1` para runners. JSON, paginación por cursor, errores con `code` y `request_id`. Mutaciones con `Idempotency-Key` y versión esperada (`If-Match`); documentos con `ETag`, versión y commit.

| Método y ruta | Función |
|---|---|
| `GET/POST /api/v1/projects` | Listar o crear proyectos. |
| `GET/PUT /api/v1/projects/{id}/workflows` | Ver o seleccionar workflow por tipo de fase. |
| `GET /api/v1/agent-types` · `GET /api/v1/agent-types/{id}/versions` | Tipos y versiones de prompt/contrato. |
| `GET/POST /api/v1/projects/{id}/features` | Listar o crear features. |
| `GET /api/v1/features/{id}` | Resumen, progreso, bloqueos, tiempo y último test. |
| `GET /api/v1/features/{id}/artifacts` · `GET /api/v1/features/{id}/artifacts/{kind}` | Leer expediente y versiones desde Git publicado. |
| `GET /api/v1/features/{id}/phases` · `GET /api/v1/phases/{id}` | Fases, steps, dependencias y elegibilidad. |
| `GET /api/v1/features/{id}/questions` · `POST /api/v1/features/{id}/questions/{qid}/answers` | Preguntas y respuestas. |
| `POST /api/v1/features/{id}/comments` · `POST /api/v1/features/{id}/decisions` | Comentar o aprobar/rechazar una versión exacta. |
| `GET /api/v1/features/{id}/executions` · `GET /api/v1/features/{id}/timeline` | Intentos, tiempos, pruebas y eventos. |
| `GET /api/v1/inbox` · `GET /api/v1/runners` | Pendientes humanos y runners. |
| `POST /runner/v1/next-action` | Long polling y lease; `204` sin trabajo. |
| `POST /runner/v1/heartbeat` · `POST /runner/v1/checkpoint` | Renovar lease y guardar avance. |
| `GET /runner/v1/work-items/{id}/context` | Entradas, prompt y contrato exactos. |
| `POST /runner/v1/result` · `POST /runner/v1/failure` | Publicar resultado validado o fallo tipado. |
| `POST /runner/v1/executions/{id}/agent-token` | JWT efímero del agente. |
| `GET /api/v1/agent/executions/{id}/context` · `POST /api/v1/agent/executions/{id}/artifacts` | Acceso directo opcional del agente, sujeto a scopes. |

Los usuarios se autentican con JWT/OIDC y rol de proyecto; el runner usa credencial de servicio propia. El agente usa **JWT efímero por ejecución** con `sub=execution:{id}`, `agent_id`, `project_id`, `runner_id`, `scope`, `aud`, `iss`, `iat`, `exp` y `jti`. El servidor comprueba firma, scopes, expiración y ejecución/lease activos. El agente puede leer su contexto y publicar artefactos autorizados; no puede aprobar ni cambiar estados arbitrarios. No se guardan tokens en Git ni logs. Los despliegues compartidos requieren HTTPS.

## 7. UI mínima

- **Lista de features:** estado, porcentaje por steps, fases y steps restantes, preguntas abiertas, test verde/fallido, tiempo activo, última actividad y bloqueo. Filtros: lista para desarrollo, en marcha, espera usuario, espera runner y terminada.
- **Detalle:** petición, hallazgos y fuentes, análisis, versiones del PBI, revisión adversaria, findings, comentarios y aprobaciones.
- **Fases:** dependencias, especificación, steps, elegibilidad, runner, duración, handoff, commit y resultado de pruebas por commit.
- **Bandeja humana:** preguntas, respuestas y aprobaciones pendientes, utilizable sin runner.
- **Runners:** conexión, trabajo actual y leases vencidos.

Porcentaje = `100 × peso de steps DONE / peso de todos los steps del plan vigente`. Si no hay plan aprobado, se muestra «sin porcentaje». `DONE` exige gates y revisiones del step. La UI distingue implementado, tests verdes para el commit actual y aceptado. Muestra tiempo de espera separado del tiempo de ejecución. REST basta para el primer corte; SSE puede añadir actualización en vivo.

## 8. Clasificación vectorial y manual

Los hallazgos guardan referencias comprobables a código, componentes, PBIs, decisiones y manual. La clasificación semántica es una ayuda para recuperar candidatos; **no modifica requisitos automáticamente**. Se empieza con búsqueda textual y se evalúa `pgvector` con ejemplos reales. Si aporta valor, una tabla opcional `knowledge_embeddings` guarda `project_id`, `source_git_path`, `source_git_commit`, `chunk_id`, `text_hash`, `model_id` y `embedding vector(N)`. El runner trocea y genera embeddings; el servidor solo almacena y consulta vectores con filtros de permisos. El lector verifica las fuentes originales. Un cambio de versión invalida su índice anterior.

`feature.json` puede declarar `manual_impact: none | possible | required`. Si existe impacto, el workflow `documentation` encarga a un runner localizar secciones y proponer una nueva versión del manual. La propuesta y sus fuentes se guardan en el expediente; la UI muestra el diff y un usuario aprueba la publicación. El manual anterior sigue accesible.

## 9. Corte del MVP

Primero: expediente Git por feature; tablas y proyecciones mínimas; workflows `design` y `development` configurables por proyecto; agent types y prompts versionados; cola con leases; preguntas, revisiones y aprobación; UI de seguimiento; JWT por ejecución. La prueba de aceptación es una feature que llega a PBI aprobado, se divide en fases, registra una implementación, falla y corrige tests, y puede consultarse íntegramente sin runner conectado.

La tabla vectorial y la propuesta de edición del manual se incorporan después de validar ese recorrido; las referencias de fuentes y `manual_impact` quedan previstas desde el inicio.
