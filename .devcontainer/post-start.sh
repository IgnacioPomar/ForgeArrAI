#!/usr/bin/env bash
set -euo pipefail

# Docker can create parents of nested mounts as root before the user starts.
sudo chown vscode:vscode /home/vscode/.cache /home/vscode/.config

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
