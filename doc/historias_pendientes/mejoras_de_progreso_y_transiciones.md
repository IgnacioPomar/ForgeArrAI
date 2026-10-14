# Progreso agregado y transiciones de step

Cubre G3 y G4 de [`../auditoria_pendientes.md`](../auditoria_pendientes.md): reglas del diseño retirado (`progress`, `feature`) sin equivalente actual. No son regresiones: nunca estuvieron implementadas.

## Problema

- **G3**: la UI muestra unidades hechas / totales (`web/src/components/RunsTab.vue`) y un estado por step, pero no una cifra única de avance ni una razón de bloqueo agregada por tarea.
- **G4**: no hay una tabla central de transiciones válidas de step con tests de las prohibidas; las transiciones son correctas por construcción (`internal/workflow`, `internal/circuit`).

## Alcance

- G3: calcular en `internal/circuit/flow.go` un porcentaje (ponderado o no) y una razón de bloqueo derivada del estado y la pausa, y mostrarlos en la web.
- G4: declarar en `internal/workflow` la tabla de transiciones permitidas y validarla donde se escribe el estado, con tests de las prohibidas.

## Dependencias

Ninguna; mejoras independientes entre sí.

## Criterios de aceptación

- El avance es derivado (no editable) y se recalcula al restaurar desde la tabla `tasks`.
- Una tarea bloqueada expone una razón de bloqueo legible y distinta para «espera respuesta» y «espera aprobación».
- Una transición no permitida de step devuelve error y no cambia estado; hay un test por transición prohibida.
- `go test ./...`, `npm run typecheck` y `npm run build` pasan.

## Preguntas abiertas

- ¿Los pesos por unidad o fase existen o todos valen lo mismo?
- ¿El porcentaje se persiste en la vista o se calcula al leer?
- ¿Qué transiciones, si alguna, deben poder forzarse manualmente?
