# Spike: modo plan headless y revisión con Codex

**Fecha:** 2026-10-08 · **Versiones:** Claude Code 2.1.294, codex-cli 0.162.0-alpha.2 (binarios de las extensiones de VS Code; la imagen del devcontainer aún no los tenía instalados en `PATH`).
**Reproducible con:** `scripts/spike-plan-mode.sh` (`SKIP_CODEX=1` para solo Claude). Paso A de la [fase idea → plan → revisión](fase_idea_plan_revision.md).

## Claude Code en modo plan

| Pregunta | Resultado |
|---|---|
| ¿Funciona `--permission-mode plan` con `-p`? | Sí. `system/init` informa `permissionMode: "plan"`. Bash de solo lectura (`git ls-files`) se permite; el worktree quedó limpio en todas las ejecuciones. |
| ¿Cómo llega el plan? | **No** por `ExitPlanMode`: con `--json-schema` el modelo llama a la herramienta `StructuredOutput` y el evento `result` trae `structured_output` (objeto ya validado) y `result` (el mismo JSON como texto). |
| ¿Respeta un esquema con `enum`, `pattern` y objetos anidados? | Sí (`internal/planning/prompts/plan_output.schema.json`). |
| ¿Varios `result` por ejecución? | **Sí.** Si un subagente corre en segundo plano, el turno principal termina (primer `result`), llega `task_notification` y hay un segundo turno con otro `result`. Hay que tomar **el último**. `total_cost_usd` es acumulado dentro del proceso. |
| ¿`--resume <id>` con `--json-schema`? | Sí: misma `session_id`, el modelo usa las respuestas, nuevo `structured_output`. |
| ¿Modelo usado = modelo pedido? | No necesariamente. Con el alias `haiku`, `modelUsage` mostró `claude-sonnet-5-5` como modelo principal; con el id completo `claude-haiku-5-5` se usó Haiku. Se registra lo que dicen el transcript (`message.model`) y `modelUsage`, nunca solo lo pedido. |
| ¿Prompt por stdin? | Sí (`claude -p` sin argumento lee stdin). El runner lo usa: un contexto stateless puede superar los 128 KiB de un argumento. Sin stdin redirigido, el CLI espera 3 s y avisa. |
| ¿`--disallowedTools Edit,Write,NotebookEdit`? | Sí: desaparecen del pool de herramientas de `system/init`. |

### Subagentes en el transcript

- Lanzamiento: `assistant` con `tool_use` **`Agent`** (no `Task`): `input.subagent_type`, `description`, `prompt`, `run_in_background`.
- Resultado inmediato: evento `user` con `tool_use_result` objeto (`isAsync`, `status: async_launched`, `agentId`, **`resolvedModel`**). Ojo: en otros eventos `tool_use_result` es una cadena.
- Actividad del subagente: eventos con `parent_tool_use_id` = id del `tool_use` (`message.model`, sus `tool_use`: `Read.file_path`, `Bash.command`…).
- Ciclo de vida: `system/task_started` (`is_backgrounded`), `task_progress` (`usage.total_tokens`), `task_notification` (`status`, `summary`).
- `result.subagent_stats.by_type` resume el recuento.

Conclusión: el JSON de subagentes se extrae del transcript (`internal/runner/transcript.go`) y no se pide al modelo. Fixture real saneada: `internal/runner/testdata/claude-plan-round2.jsonl`.

## Codex

- `codex exec --json --output-schema F -o OUT --ephemeral --skip-git-repo-check PROMPT < input` funciona: eventos `thread.started` (`thread_id`), `item.*` (`agent_message`, `command_execution`), `turn.completed` (`usage` en tokens, sin coste). El último mensaje, conforme al esquema, se escribe en `OUT`.
- El esquema debe ser estricto (`additionalProperties: false` y todas las propiedades en `required`).
- El modelo usado no aparece en los eventos; sale de `~/.codex/config.toml` salvo `-m`. Se registra el pedido.
- **Sandbox en el devcontainer:** `--sandbox read-only` usa bubblewrap y falla al crear namespaces («No permissions to create new namespace»). Codex entonces revisa solo el texto recibido y lo dice en el resumen; no puede contrastar el código. Desactivar el sandbox (`--dangerously-bypass-approvals-and-sandbox`, el contenedor haría de sandbox) queda a decisión del usuario mediante `--codex-args` del runner; no está activado por defecto. En ambos casos el runner comprueba después que el checkout sigue limpio.

## Decisiones derivadas

1. El runner toma el último `result` y su `structured_output`; si falta o no valida, un turno de reparación (`--resume`) y, si sigue mal, fallo `invalid_output`.
2. Reanudar falla sin cargar sesión (no hay mensajes del asistente) → nueva sesión con el contexto completo y se registra `fallback`.
3. Solo lectura = modo plan + herramientas de escritura denegadas + verificación de checkout limpio y `HEAD` en el commit base.
4. Coste = suma del `total_cost_usd` del último `result` de cada invocación (principal, reparación, fallback); uso por invocación en `runs.usage`.
