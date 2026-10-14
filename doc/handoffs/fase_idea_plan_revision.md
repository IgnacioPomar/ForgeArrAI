# Fase "Idea → Plan (modo plan) → revisión adversaria" — huecos y alineación

## Context
Quieres que cada flujo empiece por una **idea en Markdown** creada en la web del servidor, guardada en PostgreSQL y enviada a un runner que ejecute **modo plan** (Opus 5.5, modelo elegible en la web, prompt `planMode.md` en v1). Salida: plan `.md` + preguntas `.json` (con opciones) + `.json` de subagentes usados. Bucle idea→plan→preguntas→respuestas hasta plan redactado; después, revisión adversaria opcional con Codex. Objetivo real: **tener el modo plan fuera de VS Code, persistido y analizable a posteriori** (desviaciones).

## Cómo se alinea con lo que hay
**Con la secuencia (`doc/handoffs/nextCoddingSteps.md`)**: es un recorte de la entrega 5 (diseño/planificación) que **adelanta** partes de la 2 (PostgreSQL) y la 4 (UI web). La secuencia decía "diseño y planificación humanos hasta la entrega 5". Es una reordenación legítima, pero hay que anotarla en el doc. Se omite por ahora el expediente Git (todo en PostgreSQL).

**Con el workflow `design` (`internal/workflow/testdata/design.v1.json`, MVP §3)**: read → analyze → answer → review → resolve → approve. Tu flujo lo colapsa: `plan` (una sola ejecución Opus que ya lee código con subagentes baratos) ⟲ `answer` (humano) → `review` (opcional, manual, otro proveedor) → `resolve` (= nueva ronda de plan con hallazgos) → `approve`. Propuesta: workflow nuevo `design-plan.v1` con rondas explícitas (misma idea que `Round`/`MaxCorrections` del circuito; resuelve la decisión abierta "workflow del bucle" del handoff §12 sin romper el DAG). Nota: `workflow.Parse/Validate` siguen devolviendo `ErrNotImplemented`.

**Código reutilizable**
- Cola con leases/idempotencia: `internal/work` (`Store` solo tiene `memstore`; falta implementación pgx).
- Worker y adaptador Claude: `internal/runner/agent.go` (`runClaude`, `claudeStream`, `--session-id/--resume`, log jsonl, hub/panel). Hay que parametrizar modelo y `--permission-mode plan` (hoy `ClaudeArgs` es global al runner).
- Patrón de rondas y vistas: `internal/circuit/circuit.go`, `pkg/contracts/tasks.go`. El circuito es de desarrollo (en memoria, valida commit + worktree limpio + handoff); **no sirve tal cual** para planificar: crear un paquete hermano `internal/planning`.
- Stack ya decidido: Vue 3 + TS + Vite + Pinia, pgx + sqlc, goose, REST + SSE posterior.

**Huecos del contrato**: `RunnerAction/AgentSpec` no llevan modelo, modo de permisos, referencia/hash de prompt ni esquema de salida; `ensureWorktree` crea rama escribible (planificar necesita checkout de solo lectura a un commit fijo); la validación de entrega (commit nuevo) no aplica: aquí se valida contra esquema.

## Lo que se te ha olvidado (por prioridad)
1. **Mecánica del bucle en modo no interactivo.** En headless no hay diálogo: las preguntas salen como salida estructurada y la "respuesta" es una **nueva ejecución**. Decidir: reanudar sesión (`--resume`) o ejecución sin estado con todo el contexto versionado. Recomendado: sin estado + contexto explícito (idea vN, plan vN, respuestas) — más reproducible para analizar desviaciones; la sesión como optimización.
2. **Criterio de fin del bucle.** El agente devuelve `status: needs_answers | plan_ready`; el usuario puede forzar "dar por bueno"; límite de rondas visible. Preguntas sin responder → decisión registrada ("asumir por defecto").
3. **Esquema de preguntas**: id estable entre rondas, texto, opciones (+ libre, multi-selección), recomendada, por qué importa, bloqueante o no, estado (abierta/respondida/obsoleta). Las respuestas enlazan a pregunta y ronda.
4. **Versionado inmutable**: idea (editable → versiones), plan por ronda, preguntas, respuestas. Diff entre versiones del plan en la UI.
5. **Contexto de código**: la idea debe indicar proyecto/repo y **commit base**; el plan queda ligado a él (caducidad si el repo avanza). Planificar sin código es lo habitual en la idea nueva.
6. **Solo lectura garantizada**: modo plan no es una garantía; combinar `--permission-mode plan`, herramientas denegadas y comprobar que el worktree sigue limpio al acabar.
7. **Captura para análisis posterior (tu objetivo central)**: guardar transcript completo (stream-json), tool calls, tokens, coste, duración, modelo, hash+contenido del prompt usado y del esquema. Sin esto "analizar desviaciones" no es posible. Definir qué es "desviación": plan vs. resultado implementado, ronda a ronda, o mismo input con otro modelo (A/B). Cerrar el círculo: el plan aprobado debe poder convertirse en `Spec` de una tarea del circuito de desarrollo existente.
8. **JSON de subagentes**: extraerlo **del transcript** (tool_use `Task`: subagente, modelo, ficheros leídos) en vez de pedírselo al modelo; es más fiable. Solo se almacena ahora.
9. **Obtener el plan en headless**: el plan llega por el `ExitPlanMode`/resultado final; verificar con un spike cómo se captura de forma fiable. Misma comprobación para salida estructurada (`--json-schema` o equivalente) y para Codex (`codex exec` con esquema de salida). Validar versiones reales de ambos CLI antes de fijar contratos.
10. **Selección de modelo**: lista permitida en el servidor (config), guardada en la ejecución, runner anuncia qué adaptadores/modelos soporta; límites de turnos, timeout y coste por ejecución.
11. **Revisión adversaria**: entradas fijadas por versión (idea, plan, respuestas; **no** el razonamiento del planificador); salida = hallazgos JSON (severidad, sección del plan, sugerencia); triage del usuario (aceptar/rechazar/enviar al planificador → nueva ronda con hallazgos). Un revisor de otra versión del plan no habilita la aprobación de otra (regla del MVP). Credenciales de Codex en el runner/devcontainer.
12. **Robustez**: ejecuciones largas de Opus → heartbeat, botón cancelar, salida inválida (reparar/reintentar una vez), fallo técnico ≠ plan con preguntas.
13. **Seguridad**: login de la web, autenticación del runner, Markdown generado por IA renderizado con saneado (XSS), no guardar secretos en ideas/logs.
14. **UX de observación**: ver el transcript de la ejecución (polling primero, SSE después); línea de tiempo de rondas; coste/tokens por ronda.
15. **Prompts**: `planMode.md` en repo en v1, pero registrar siempre hash+contenido en cada ejecución para que migrar a BBDD no rompa el histórico.
16. **Línea base**: el doc dice que la suite no estaba verde; ejecutar `go test ./...` antes de empezar y no afirmar estado sin verificarlo.

## Orden de construcción propuesto
A. **Spike** (de-riesgar): Claude headless Opus + plan mode + salida estructurada + captura de plan/subagentes; `codex exec` revisando un plan. Sin servidor.
B. **Persistencia**: goose + sqlc; tablas `ideas`, `idea_versions`, `runs`, `run_events`, `plan_versions`, `questions`, `answers`, `reviews`, `findings`; `work.Store` sobre pgx (`FOR UPDATE SKIP LOCKED`).
C. **Servicio `internal/planning`** + API REST (ideas, ejecutar ronda, preguntas/respuestas, revisar, aprobar).
D. **Runner**: kind `plan` y `review`, parametrizar modelo/permisos/prompt/esquema, checkout solo lectura, validación por esquema, extracción de subagentes.
E. **Web Vue mínima**: editor de idea + selector de modelo, vista de ronda (plan md + formulario de preguntas), versiones/diff, transcript, botón "Revisión adversaria (Codex)", hallazgos.
F. Vistas de desviación (después, sobre los datos ya guardados).

## Verificación
- Spike reproducible con script en `scripts/`.
- Tests de tabla: esquema de preguntas, transición de rondas, límite de rondas, resultado obsoleto rechazado, idempotencia.
- E2E con `fake-claude.sh` (patrón de `internal/runner/e2e_test.go`) y Postgres en devcontainer; reinicio del servidor conserva rondas.
- Manual: idea en la web → plan con preguntas → responder → plan_ready → revisión Codex → hallazgos visibles, transcript consultable tras reiniciar.

## Decisiones tomadas (usuario)
1. **Modo de ronda seleccionable en la interfaz** (por ejecución/idea): `resume` (sesión, **por defecto**) o `stateless` (contexto versionado completo). Guardar `session_id` del proveedor; si la reanudación falla, caer a stateless reconstruyendo contexto y registrarlo. Impacto: `AgentSpec` lleva `mode`; el contexto versionado se guarda siempre aunque se reanude.
2. Fin del bucle: el agente declara `plan_ready`, el usuario puede forzarlo, límite de rondas visible.
3. Idea: define **rama** y registra **commit base**; ambos opcionales (idea sin repo permitida).
4. Desviaciones: de momento **guardar todo** (transcript, coste, tokens, modelo, hash+contenido del prompt, subagentes); la definición de desviación queda para otra fase.
5. Triage de revisión adversaria: aceptar / rechazar / devolver al planificador como nueva ronda.
6. Solo PostgreSQL (sin expediente Git) en esta versión rápida.
7. Se reordena la secuencia: actualizar `nextCoddingSteps.md` (Postgres + web mínima + planificación antes de la entrega 3).
8. Conectar el plan aprobado con el circuito de desarrollo: **fuera de esta fase** (esquema preparado para enlazarlo después).

## Estado de implementación (2026-10-08)

Implementados los pasos A–E. Verificado con `go test ./...` (verdes circuit, planning, runner, server, store, watch y work; la línea base tenía skips en `auth` (esqueleto del JWT de agente, enlazado a su historia) y en `feature`, `plan` y `progress`, paquetes retirados después; ver [auditoría](../auditoria_pendientes.md)), con Postgres del devcontainer, y a mano con los CLI reales (Haiku + Codex): idea → ronda con pregunta → respuesta → ronda reanudada → revisión → triage → ronda con hallazgo → aprobación, y estado intacto tras reiniciar el servidor (coste total 0,04 $).

| Paso | Dónde |
|---|---|
| A. Spike | `scripts/spike-plan-mode.sh`, resultados en [spike_plan_mode.md](spike_plan_mode.md) |
| B. Persistencia | `internal/store` (goose embebido, todo en el esquema `forgearrai` fijado por la conexión, sqlc en `store/db`, `WorkStore` con `FOR UPDATE SKIP LOCKED`); tablas `ideas`, `idea_versions`, `runs`, `run_events`, `plan_versions`, `questions`, `answers`, `reviews`, `findings`, `prompt_blobs`, `runners`, `work_items`, `work_results` |
| C. Servicio y API | `internal/planning`, rutas en `internal/server/planning.go` |
| D. Runner | kinds `plan` y `review` (`internal/runner/plan.go`), checkout de solo lectura por idea, transcript → métricas y subagentes (`transcript.go`), subida del transcript (`events.go`, `POST /runner/v1/events`), cancelación por heartbeat, capacidades anunciadas |
| E. Web | `web/` (Vue 3 + TS + Vite + Pinia), servida por el servidor desde `web/dist`; `scripts/demo-plan.sh` arranca todo |

**Contratos.** `RunnerAction` lleva `idea_id`, `plan` (`PlanSpec`: modelo, modo, sesión, prompt de ronda y prompt stateless, prompt de sistema y esquema con su hash, modo de permisos, herramientas denegadas, presupuesto, timeout) o `review` (`ReviewSpec`). `Workspace.read_only`. `NextActionRequest.capabilities` (`agent`, `tool`, `plan:claude`, `review:codex`), `HeartbeatResponse.cancel`. Ver `pkg/contracts/planning.go` e `ideas.go`.

**API** (`/api/v1`): `GET config`, `GET runners`, `POST|GET ideas`, `GET|PATCH ideas/{id}`, `POST ideas/{id}/versions`, `POST ideas/{id}/rounds` (`Idempotency-Key`), `POST ideas/{id}/answers` (`start_next_round`), `POST ideas/{id}/force-ready`, `POST ideas/{id}/approve`, `POST ideas/{id}/reviews`, `POST findings/{id}/triage`, `GET runs/{id}`, `GET runs/{id}/events?after=`, `POST runs/{id}/cancel`.

**Decisiones tomadas al implementar**
- Una ronda = una ejecución; número de ronda = versión del plan. Una ronda fallida se reintenta con el mismo número. Solo una ejecución activa por idea.
- El servidor genera siempre ambos prompts (delta para `resume`, contexto completo para `stateless`) y guarda el contexto versionado en `runs.input`. El runner cae a stateless si la reanudación no carga sesión.
- La sesión se identifica por directorio en Claude Code: el checkout de solo lectura es estable por idea (`<workdir>/ideas/<id>/checkout`, worktree `--detach`; sin repo, `scratch/` vacío).
- El commit base se fija en la primera ronda completada (la rama resuelta por el runner); `branch_head` se actualiza en cada ronda y la UI avisa si avanzó.
- Preguntas inmutables por ronda (clave estable). Estado derivado: `open`, `answered`, `assumed` (al lanzar ronda sin responder se registra la opción recomendada), `obsolete`.
- Aprobación: solo la última versión, `plan_ready` o forzada, sin ejecución activa y sin hallazgos de esa versión pendientes o devueltos al planificador. Las revisiones de otras versiones no cuentan.
- `Reconcile` (al arrancar y cada 15 s) aplica resultados guardados cuya transición se perdió y cierra ejecuciones cuyo lease venció sin intentos.
- Seguridad: tokens bearer opcionales (`--api-token`, `--runner-token`; la UI pide el token si hace falta); Markdown saneado con DOMPurify.
- Los ajustes por defecto del runner para desarrollo (`--dangerously-skip-permissions`) **no** se aplican a las rondas de plan (`--plan-claude-args`).

**Pendiente / limitaciones**
- Codex en el devcontainer no puede ejecutar comandos con `--sandbox read-only` (ver spike); decidir si se desactiva el sandbox en el runner.
- El runner anuncia adaptadores, no modelos; la lista de modelos es configuración del servidor (`--plan-models`, `--review-models`).
- No hay límite de turnos (esta versión del CLI no tiene `--max-turns`): límites por presupuesto (`--plan-budget-usd`) y timeout.
- El circuito de desarrollo se persiste en la tabla `tasks` con PostgreSQL y se restaura al arrancar; sin base de datos sigue en memoria.
- SSE, vistas de desviación (F), login con usuarios y JWT por ejecución quedan para después. El enlace plan aprobado → `Spec` del circuito, fuera de esta fase (el plan aprobado queda identificado por `ideas.approved_plan_version`).
- No se filtra contenido sensible en ideas ni transcripts: no pegar secretos.
