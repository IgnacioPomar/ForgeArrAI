# dor

Procesos Go descritos en `doc/`:

- `cmd/server`: control plane HTTP. Expone la API del runner (`/runner/v1/*`) y una API mínima de tareas (`/api/v1/tasks`). El estado se guarda en memoria, así que se pierde al reiniciar.
- `cmd/runner`: binario con dos modos.
  - `runner worker`: pide trabajo, mantiene el lease y ejecuta agente y herramientas en un worktree por tarea.
  - `runner watch`: visor de terminal con dos paneles (agente y herramientas). Cerrarlo no detiene el worker.
- `pkg/contracts` y `pkg/client`: tipos de protocolo y cliente compartidos, sin dependencia del servidor.

## Circuito implementación → tests → corrección

```text
POST /api/v1/tasks
  → implement (Claude Code, sesión nueva) → commit + handoff
  → tests sobre el commit entregado
      ├─ tests_passed   → TESTS_GREEN (pendiente de revisión humana)
      ├─ tests_failed   → fix (claude --resume, misma sesión) → tests …
      │                   hasta max_corrections → BLOCKED_CORRECTION_LIMIT
      └─ execution_error → BLOCKED_EXECUTION_ERROR
```

Una entrega del agente solo es válida si se cumplen tres condiciones:
- hay un commit nuevo en la rama `forge/<tarea>`;
- el worktree queda limpio;
- el handoff JSON, escrito en `$FORGE_HANDOFF_PATH`, nombra ese commit.

Las correcciones van al runner que tiene la sesión.

### Demo

```sh
scripts/demo.sh                      # Claude acierta a la primera
SCENARIO=correction scripts/demo.sh  # un test de aceptación externo fuerza una corrección
bin/runner watch --workdir /tmp/forge-runner   # en otra terminal
```

`CLAUDE_BIN` elige el ejecutable de Claude Code. Por defecto se usa `claude` del `PATH` o, si no está, el binario de la extensión de VS Code.

### Arranque manual

```sh
go run ./cmd/server --listen :8080
go run ./cmd/runner worker --server http://localhost:8080 --id runner-local --claude-bin "$(command -v claude)"
go run ./cmd/runner watch
curl -X POST localhost:8080/api/v1/tasks -H 'Content-Type: application/json' -d '{
  "repo_path": "/ruta/al/repo",
  "spec": "Qué implementar",
  "test_command": ["go", "test", "-json", "-count=1", "./..."],
  "evaluator": "go-test-json",
  "max_corrections": 3
}'
curl localhost:8080/api/v1/tasks/<id>
```

Sin `spec`, la tarea solo ejecuta `test_command` sobre `base_ref`.

Evaluadores disponibles:
- `go-test-json` distingue un test fallido (`test`) de un fallo de compilación (`build`).
- `exit-code` marca como `ambiguous` cualquier código distinto de cero.

Claude Code se lanza con `--dangerously-skip-permissions`; el contenedor de desarrollo hace de sandbox. Se puede cambiar con `--claude-args`.

## Pendiente

- PostgreSQL y recuperación tras reinicio.
- Autenticación del runner y JWT del agente.
- Rutas de features y paquetes `workflow`, `plan`, `feature`, `progress` y `auth`, cuyos tests siguen en rojo.
