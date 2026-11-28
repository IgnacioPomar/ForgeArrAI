# Helpers shared by the local scripts of scripts/testvm/. Source it, do not run it.
# shellcheck shell=bash

# log prints a message to stderr, so stdout stays free for results.
log() {
  echo "==> $*" >&2
}

# die prints an error to stderr and exits with status 1.
die() {
  echo "${0##*/}: $*" >&2
  exit 1
}

# root prints the absolute path of the repository root.
root() {
  (cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)
}

# load_env_file <file>: sets the TESTVM_* variables of the file. The file is
# parsed, never sourced, so nothing in it runs or is expanded. Only lines that
# match ^TESTVM_[A-Z0-9_]+= count; quotes around a whole value are removed. A
# variable that is already set (exported by the caller) is kept. A missing file
# is not an error.
load_env_file() {
  local file="$1" line name value
  local -A from_file=()
  [[ -e "$file" ]] || return 0
  [[ -f "$file" && -r "$file" ]] || die "cannot read $file"
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line%$'\r'}"
    [[ "$line" =~ ^(TESTVM_[A-Z0-9_]+)=(.*)$ ]] || continue
    name="${BASH_REMATCH[1]}"
    value="${BASH_REMATCH[2]}"
    value="${value#"${value%%[![:space:]]*}"}"
    value="${value%"${value##*[![:space:]]}"}"
    if [[ "$value" =~ ^\"(.*)\"$ || "$value" =~ ^\'(.*)\'$ ]]; then
      value="${BASH_REMATCH[1]}"
    fi
    # Set, and not by an earlier line: it comes from the caller, which wins.
    [[ -z "${!name+set}" || -n "${from_file[$name]:-}" ]] || continue
    # The regular expression above makes name a plain variable name.
    printf -v "$name" '%s' "$value"
    from_file[$name]=1
  done < "$file"
}

# build_ssh_opts sets the arrays SSH_OPTS (for ssh) and SCP_OPTS (for scp) from
# TESTVM_PORT, TESTVM_SSH_KEY and TESTVM_SSH_PUBKEY. No private key is read
# here: with TESTVM_SSH_PUBKEY it stays in the ssh agent.
# shellcheck disable=SC2034 # the arrays are used by the caller
build_ssh_opts() {
  local port="${TESTVM_PORT:-22}"
  local opts=(
    -o BatchMode=yes
    -o ConnectTimeout=10
    -o StrictHostKeyChecking=accept-new
  )
  if [[ -n "${TESTVM_SSH_KEY:-}" ]]; then
    opts+=(-i "$TESTVM_SSH_KEY")
  elif [[ -n "${TESTVM_SSH_PUBKEY:-}" ]]; then
    # The public key selects which identity of the agent is offered.
    opts+=(-i "$TESTVM_SSH_PUBKEY" -o IdentitiesOnly=yes)
  fi
  SSH_OPTS=(-p "$port" "${opts[@]}" -A)
  SCP_OPTS=(-P "$port" "${opts[@]}")
}

# remote_q <word>...: prints the words quoted for the shell of the VM, as one
# command line. ssh joins its arguments and the remote shell parses them again,
# so every command sent with ssh goes through here.
remote_q() {
  local word quoted out=""
  for word in "$@"; do
    printf -v quoted '%q' "$word"
    out+="${out:+ }$quoted"
  done
  printf '%s\n' "$out"
}

# rsync_rsh <word>...: prints the words as the value of rsync -e. rsync splits
# it by itself: it knows quotes, doubled to stand for themselves, but not the
# backslashes of printf %q.
rsync_rsh() {
  local word q="'" out=""
  for word in "$@"; do
    out+="${out:+ }$q${word//$q/$q$q}$q"
  done
  printf '%s\n' "$out"
}
