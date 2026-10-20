#!/usr/bin/env bash
set -euo pipefail

# Docker crea como root los bind mounts del host que no existen, los padres de
# mounts anidados y los volúmenes cuyo mountpoint no está en la imagen. La
# imagen no puede corregirlo, así que se arregla aquí (solo si el dueño falla).
for dir in \
  /home/vscode/.cache /home/vscode/.cache/go-build /home/vscode/.cache/go-mod /home/vscode/.cache/gopls \
  /home/vscode/.config \
  /home/vscode/.forgearr \
  /home/vscode/.vscode-server \
  /home/vscode/.claude/projects \
  /home/vscode/.codex \
  /home/vscode/.ssh \
  /workspaces/ForgeArrAI/web /workspaces/ForgeArrAI/web/node_modules; do
  if [[ -d "$dir" && "$(stat -c %U "$dir")" != vscode ]]; then
    sudo chown -R vscode:vscode "$dir"
  fi
done

# The general public key is already present in the mounted .gitconfig.
email="$(git config --file /home/vscode/.gitconfig --get user.email)"
default_key="$(git config --file /home/vscode/.gitconfig --get user.signingkey)"
forgejo_key="$(git config --file /home/vscode/.gitconfig-forgejo --get user.signingkey)"

if [[ "$default_key" != ssh-* || "$forgejo_key" != ssh-* ]]; then
  echo 'Expected SSH public keys for Git signature verification' >&2
  exit 1
fi

{
  printf '%s %s\n' "$email" "$default_key"
  printf '%s %s\n' "$email" "$forgejo_key"
} | sudo tee /home/vscode/.ssh/allowed_signers >/dev/null
sudo chmod 644 /home/vscode/.ssh/allowed_signers
