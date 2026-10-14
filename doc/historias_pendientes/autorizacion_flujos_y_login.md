# Autorización de flujos, login de usuario y SSE

Cubre H8 y H11, y las reglas G1 y G2 de [`../auditoria_pendientes.md`](../auditoria_pendientes.md).

## Problema

- `flows.New` recibe `nil` como `Authorizer` (`cmd/server/main.go`), por lo que toda acción de flujos está permitida a cualquiera que tenga el token de API.
- No hay login de usuario: la web guarda un token estático (`web/src/stores/session.ts`) y no hay identidad por persona, rol ni proyecto.
- La UI se actualiza por *polling*; no hay SSE (`doc/stack_tecnologico…md`, `doc/handoffs/fase_idea_plan_revision.md` lo dejan «para después»).
- Dos reglas del diseño feature retirado no tienen equivalente: **G1** exigir revisión adversarial de la versión exacta del plan antes de aprobar y **G2** veredicto de rechazo explícito sobre una versión aprobada (el último gana).

## Alcance

1. Modelo de usuario, rol y pertenencia a proyecto; login y sesión (mecanismo por decidir).
2. Implementación real de `flows.Authorizer` por rol y proyecto, conectada en `cmd/server`.
3. Identidad del usuario en las acciones de aprobación y pausa, registrada en los eventos.
4. Canal SSE para estado de tareas e ideas, y la web consumiéndolo en lugar de *polling* (con *polling* como alternativa si SSE falla).
5. Decidir G1 y G2: si se adoptan, implementarlas en el servicio de planificación.

## Dependencias

- Decisiones de producto: proveedor de identidad, roles.
- Relación con `jwt_agente.md`: las credenciales de agente y de usuario deben ser distintas.
- Migración de base de datos para usuarios/sesiones.

## Criterios de aceptación

- Con `Authorizer` real, una acción no permitida a un rol devuelve 403 y no cambia estado; hay tests por rol.
- Sin sesión válida la API de usuario responde 401; el token estático deja de bastar (o se conserva solo como modo desarrollo explícito).
- La web permite iniciar y cerrar sesión y muestra el usuario.
- Un cliente SSE recibe los cambios de una tarea sin *polling*, y se reconecta con `Last-Event-ID` o equivalente.
- Si se adopta G1, aprobar un plan sin revisión de esa versión falla con un error tipado; si se adopta G2, un rechazo explícito prevalece sobre una aprobación anterior. Si se descartan, queda anotado en la auditoría.
- Se prueban en la web los flujos de login con alguna forma de test (hoy la web no tiene tests de comportamiento).

## Preguntas abiertas

- ¿Cómo se autentican los usuarios (contraseña local, OIDC, Forgejo)?
- ¿Qué roles y qué acciones restringe cada uno?
- ¿La revisión adversarial debe ser obligatoria siempre o según el riesgo de la tarea (G1)?
- ¿Se necesita el veredicto de rechazo explícito (G2) o basta una nueva ronda o la cancelación?
- ¿SSE o WebSocket, y detrás de qué proxy?
