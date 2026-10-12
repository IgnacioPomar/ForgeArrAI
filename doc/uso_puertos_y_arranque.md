# Puertos y arranque

## Variables

Se definen en `.devcontainer/.env` (plantilla: `.devcontainer/.env.example`). Compose las pasa al contenedor y publica los puertos en el host.

| Variable | Defecto | Quién la consume |
|---|---|---|
| `SERVER_API_PORT` | `28100` | `cmd/server` (`--listen`), proxy `/api` de Vite, `scripts/demo*.sh`, publicación en compose |
| `SERVER_WEB_PORT` | `28000` | dev server de Vite (`web/vite.config.ts`), publicación en compose |
| `CLIENT_API_URL` | `http://localhost:28100` | `cmd/runner worker` (`--server`) |

Los flags (`--listen`, `--server`) siguen mandando sobre las variables. Los nombres usan `_`, no `.`, porque un punto no es válido en una variable de entorno.

## Cambiar los puertos

1. Edita `.devcontainer/.env` (`SERVER_API_PORT`, `SERVER_WEB_PORT`, y `CLIENT_API_URL` si cambia la API).
2. Actualiza `forwardPorts` y `portsAttributes` en `.devcontainer/devcontainer.json` (no admiten variables).
3. Reconstruye el devcontainer (*Rebuild Container*).

Para elegir puertos libres, en el **host** (no dentro del contenedor):

```sh
docker ps --format '{{.Names}}\t{{.Ports}}'   # puertos publicados por compose de todos los proyectos
ss -ltnp                                       # todo lo que escucha
```

`forwardPorts` de VS Code no aparece en `docker ps`; los puertos de este proyecto sí, porque compose los publica (`0.0.0.0:28100->28100`).

## Arrancar

Dentro del devcontainer:

```sh
# Servidor (API + web ya construida en web/dist)
go run ./cmd/server                        # escucha en :$SERVER_API_PORT
curl localhost:$SERVER_API_PORT/healthz

# Runner / cliente
go run ./cmd/runner worker   # usa $CLIENT_API_URL; sin proyecto asignado no coge trabajo (--require-project=false)

# Web en desarrollo (hot reload) en :$SERVER_WEB_PORT, proxy de /api a la API
cd web && npm install && npm run dev

# Web construida, servida por el propio servidor en :$SERVER_API_PORT
cd web && npm run build
```

Demo completa (servidor + web + runner): `scripts/demo-plan.sh` → `http://localhost:$SERVER_API_PORT`.

Las variables se cargan al crear el contenedor; en un terminal ya abierto tras editar `.env` hay que reconstruir el contenedor.

## Problemas frecuentes

- **`Port ... is already in use` en Vite**: `strictPort` está activo; libera el puerto o cambia `SERVER_WEB_PORT`.
- **El contenedor no arranca por "port is already allocated"**: otro proyecto publica ese puerto en el host; búscalo con `docker ps` y elige otro.
- **La web no llega a la API**: comprueba que `SERVER_API_PORT` coincide en el terminal donde corre `npm run dev` y el servidor.
