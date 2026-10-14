# Backoff en la cola de trabajo

Cubre H9 de [`../auditoria_pendientes.md`](../auditoria_pendientes.md).

## Problema

Cuando un item falla con reintento permitido, `Queue.Fail` lo devuelve a `READY` con `AvailableAt = now` (`internal/work/queue.go`; comentario «no backoff yet» en `Claim`). Un fallo transitorio (runner caído, agente saturado) se reintenta al instante y puede agotar `MaxAttempts` en segundos. `queue_test.go` fija hoy ese reintento inmediato.

## Alcance

- Calcular `AvailableAt` en `Fail` con espera creciente según `AttemptCount` (exponencial con tope y, si se decide, *jitter*).
- Parámetros configurables (base, factor, tope) con valores por defecto sensatos; reloj inyectable para tests.
- Aplicar a fallos reintentables; los no reintentables y el agotamiento de intentos no cambian.
- Decidir si la expiración de lease también aplica espera.
- Mostrar en la web cuándo volverá a estar disponible el item, si el dato ya está en la vista.

## Dependencias

Ninguna; `work_items(status, available_at)` ya está indexado.

## Criterios de aceptación

- Tras el N-ésimo fallo reintentable `AvailableAt` es `now + backoff(N)` y `Claim` no entrega el item antes.
- El backoff nunca supera el tope configurado.
- Se actualizan los tests existentes que asumen reintento inmediato y se añaden tests con reloj falso para la secuencia y el tope.
- Con la cola en base de datos se conserva el comportamiento (mismos tests contra Postgres).
- `Fail` no retrasa más allá del último intento permitido.

## Preguntas abiertas

- ¿Valores por defecto de base, factor y tope?
- ¿Con *jitter*?
- ¿Debe diferir según la capacidad del item o el tipo de fallo?
- ¿La expiración de lease cuenta como fallo a efectos de backoff?
