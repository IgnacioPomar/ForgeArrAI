# JWT efímero de agente

Cubre el hallazgo H7 de [`../auditoria_pendientes.md`](../auditoria_pendientes.md).

## Problema

`internal/auth` contiene un esqueleto (`Issuer.Issue`, `Verifier.Verify`) que devuelve `ErrNotImplemented`; sus 13 tests están en `t.Skip` con enlace a esta historia. Ningún componente lo usa: hoy el servidor se autentica con dos *bearer* estáticos (`--api-token` y `--runner-token`, `cmd/server/main.go`; comprobación en `internal/server/planning.go`). Un agente que se ejecuta en un runner no tiene credencial propia, acotada a su ejecución.

Además hay un **conflicto de scopes** sin resolver:

| Fuente | Scopes |
|---|---|
| Esqueleto (`internal/auth/agent_token.go`, `AgentScopes`) | `context:read`, `artifact:write` |
| `doc/stack_tecnologico_plataforma_coordinacion_agentes.md` (§20) | `task:read`, `handoff:write`, `note:write` |

El esqueleto firma con Ed25519 (`ed25519.PrivateKey`); el documento de stack solo dice «JWT efímero por Execution».

## Alcance

1. Decidir algoritmo (¿Ed25519 como en el esqueleto?) y gestión de claves (generación, rotación, dónde vive la privada).
2. Decidir el conjunto de scopes y reconciliar esqueleto, tests y documento de stack.
3. Implementar `Issue` y `Verify` según los tests existentes (algoritmo, firma, `iss`, `aud`, expiración, scope requerido, ejecución activa, en ese orden) y `Claims.ExecutionID`.
4. Endpoint del servidor que emite el token a un runner con lease activo (`agent-token`).
5. Conectar `Verifier` en las rutas que el agente puede llamar, con `Active` apoyado en la cola de trabajo (ejecución y lease vigentes).
6. Que el runner reciba el token y lo pase al agente (entorno o cabecera).

## Fuera de alcance

Login de usuario y autorización de acciones humanas (ver `autorizacion_flujos_y_login.md`).

## Dependencias

- Decisión de producto sobre scopes y algoritmo.
- `internal/work` (lease y ejecución activa) y `internal/runner`.
- Reemplazar o convivir con el *bearer* de runner actual (decisión de migración).

## Criterios de aceptación

- Los 13 tests de `internal/auth/agent_token_test.go` pasan sin `t.Skip` y sin relajar aserciones salvo que cambie la decisión de scopes (en ese caso se actualizan test, código y documento de stack a la vez).
- Un token solo se emite para un grant completo y con scopes permitidos a agentes; un agente nunca recibe scopes de aprobación ni de cambio de estado.
- Un token caducado, con otra audiencia/emisor, firmado con otra clave, sin el scope o de una ejecución ya terminada es rechazado.
- Un runner sin lease activo no obtiene token.
- Existe test de integración servidor–runner del flujo emitir → usar → rechazo tras terminar la ejecución.
- La decisión de scopes queda escrita en un único lugar de la documentación.

## Preguntas abiertas

- ¿Qué scopes definitivos? ¿Se mantiene el prefijo `context:`/`artifact:` o `task:`/`handoff:`/`note:`?
- ¿Ed25519 o HS256/RS256? ¿Quién custodia la clave y cómo se rota?
- ¿TTL por defecto y renovación durante ejecuciones largas?
- ¿Los claims `workspace` del documento de stack deben entrar en `Claims`?
- ¿El *bearer* estático del runner se retira o se conserva para el canal runner↔servidor?
