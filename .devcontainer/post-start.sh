#!/usr/bin/env bash
set -euo pipefail

# Docker can create parents of nested mounts as root before the user starts.
sudo chown vscode:vscode /home/vscode/.cache /home/vscode/.config

# Git uses SSH signatures here; this file lets Git verify them locally.
signing_key="$(git config --global --get user.signingkey || true)"
if [[ "$signing_key" == ssh-* ]]; then
  install -d -m 700 /home/vscode/.config/git
  printf '%s %s\n' "$(git config --global --get user.email)" "$signing_key" > /home/vscode/.config/git/allowed_signers
  chmod 600 /home/vscode/.config/git/allowed_signers
  git config --file /home/vscode/.config/git/config gpg.ssh.allowedSignersFile /home/vscode/.config/git/allowed_signers
fi
