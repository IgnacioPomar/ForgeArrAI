# dor

Estructura inicial de los dos procesos Go descritos en `doc/`:

- `cmd/server`: control plane HTTP; expone `/healthz` y reserva `/runner/v1/*`.
- `cmd/runner`: proceso activo que consulta `next-action` mediante el cliente público.
- `pkg/contracts` y `pkg/client`: tipos de protocolo y cliente compartidos sin dependencia del servidor.

Arranque local:

```sh
go run ./cmd/server -listen :8080
go run ./cmd/runner -server http://localhost:8080 -id runner-local
```

La API del runner responde `501` hasta incorporar PostgreSQL, autenticación, leases y scheduler. El runner termina con error ante esa respuesta o ante una acción que todavía no sepa ejecutar; no confirma trabajo ficticio. `/healthz` solo indica que el proceso HTTP está activo.
