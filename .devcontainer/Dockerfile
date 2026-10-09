# Base con usuario vscode (uid 1000), sudo, git, jq y curl. Go y Node entran como
# features (devcontainer.json), que dejan sus ficheros con permisos para vscode.
FROM mcr.microsoft.com/devcontainers/base:bookworm

ARG SQLC_VERSION=1.31.1
ARG GOOSE_VERSION=3.28.0

# Binarios precompilados de sqlc y goose: `go install` como root dejaba GBs de
# caché y módulos en la imagen y compilaba libpg_query con cgo.
RUN apt-get update \
    && apt-get install -y --no-install-recommends postgresql-client unzip \
    && curl -fsSL "https://github.com/sqlc-dev/sqlc/releases/download/v${SQLC_VERSION}/sqlc_${SQLC_VERSION}_linux_amd64.tar.gz" \
    | tar -xz -C /usr/local/bin sqlc \
    && curl -fsSL -o /usr/local/bin/goose \
    "https://github.com/pressly/goose/releases/download/v${GOOSE_VERSION}/goose_linux_x86_64" \
    && chmod 0755 /usr/local/bin/goose \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/* /tmp/*

# Puntos de montaje de los volúmenes de caché: un volumen nuevo hereda el dueño
# del directorio de la imagen. Son directorios vacíos, así que no hace falta -R.
RUN install -d -o vscode -g vscode \
    /home/vscode/.cache \
    /home/vscode/.cache/go-build \
    /home/vscode/.cache/go-mod \
    /home/vscode/.cache/gopls \
    /home/vscode/.config \
    /home/vscode/.vscode-server

USER vscode
WORKDIR /workspaces/ForgeArrAI
