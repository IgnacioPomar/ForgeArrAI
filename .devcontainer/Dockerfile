FROM golang:1.26-bookworm

# Node se usa para el frontend Vue/Vite; Go para server, runner y CLI.
COPY --from=node:22-bookworm /usr/local/bin/node /usr/local/bin/node
COPY --from=node:22-bookworm /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s /usr/local/lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s /usr/local/lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
    bash ca-certificates curl git less make postgresql-client sudo unzip vim \
    && rm -rf /var/lib/apt/lists/*

# Herramientas del stack de persistencia: SQL explícito, sqlc y goose.
RUN go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest \
    && go install github.com/pressly/goose/v3/cmd/goose@latest

RUN useradd --create-home --shell /bin/bash vscode \
    && echo 'vscode ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/vscode \
    && chmod 0440 /etc/sudoers.d/vscode \
    && install -d -o vscode -g vscode /home/vscode/.cache /home/vscode/.config

# Puntos de montaje de los volúmenes de caché: un volumen nuevo hereda el dueño
# del directorio de la imagen, así que deben pertenecer a vscode (no a root).
RUN install -d -o vscode -g vscode \
    /go/pkg/mod \
    /home/vscode/.cache/go-build \
    /home/vscode/.cache/gopls \
    /home/vscode/.vscode-server

RUN npm install -g @google/gemini-cli

# CLIs de agentes usados por el runner: Claude Code (modo plan, planificador)
# y Codex (revisión adversaria). Credenciales: volúmenes ~/.claude y ~/.codex.
RUN npm install -g @anthropic-ai/claude-code @openai/codex

# Herramientas de desarrollo, debugging y linting para Go
RUN go install golang.org/x/tools/gopls@latest \
    && go install github.com/go-delve/delve/cmd/dlv@latest \
    && curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/master/install.sh | sh -s -- -b $(go env GOPATH)/bin v1.64.5

# Lo descargado por `go install` (como root) debe ser escribible por vscode.
RUN chown -R vscode:vscode /go/pkg

USER vscode
WORKDIR /workspaces/ForgeArrAI
