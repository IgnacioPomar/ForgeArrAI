#!/usr/bin/env bash
# Tests the .env parser and the quoting helpers of scripts/deploy/lib.sh.
# Usage: scripts/deploy/tests/env_parse_test.sh
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
LIB="$HERE/../lib.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

fail=0
check() { # check <name> <condition-exit-status> [detail]
  if [[ "$2" -eq 0 ]]; then
    echo "ok   - $1"
  else
    echo "FAIL - $1: ${3:-}"
    fail=1
  fi
}

# parse <name>... [-- VAR=value...]: loads $TMP/env in a clean shell, with the
# given variables exported, and prints name=<value> or name (unset) per name.
parse() {
  local names=()
  while [[ $# -gt 0 && "$1" != -- ]]; do
    names+=("$1")
    shift
  done
  [[ $# -eq 0 ]] || shift
  (cd "$TMP" && env -i PATH="$PATH" "$@" bash -c '
    set -euo pipefail
    source "$1"
    load_env_file "$2"
    shift 2
    for name in "$@"; do
      if [[ -n "${!name+set}" ]]; then echo "$name=<${!name}>"; else echo "$name (unset)"; fi
    done' bash "$LIB" "$TMP/env" "${names[@]}")
}

# expect <name-of-the-check> <expected-output> <parse arguments>...
expect() {
  local name="$1" want="$2" got
  shift 2
  got="$(parse "$@" 2>&1)"
  [[ $? -eq 0 && "$got" == "$want" ]]
  check "$name" $? "got '$got', want '$want'"
}

cat > "$TMP/env" <<'ENV'
# DEPLOY_COMMENTED=no
DEPLOY_PLAIN=vm.example.test
DEPLOY_DOUBLE="two words"
DEPLOY_SINGLE='single'
DEPLOY_INNER="a "b" c"
DEPLOY_UNPAIRED="open
DEPLOY_MIXED="mixed'
DEPLOY_NESTED="'once'"
DEPLOY_EQUALS=a=b=c
DEPLOY_SPACED=   padded   
DEPLOY_EMPTY=
DEPLOY_TWICE=first
DEPLOY_TWICE=second
export DEPLOY_EXPORT=no
 DEPLOY_INDENTED=no
DEPLOY_BLANK =no
deploy_lower=no
OTHER=no
PATH=/nonexistent
ENV
printf 'DEPLOY_CRLF="windows"\r\nDEPLOY_LAST=no-newline' >> "$TMP/env"

expect "plain value" 'DEPLOY_PLAIN=<vm.example.test>' DEPLOY_PLAIN
expect "removes outer quotes" $'DEPLOY_DOUBLE=<two words>\nDEPLOY_SINGLE=<single>' DEPLOY_DOUBLE DEPLOY_SINGLE
expect "removes only the outer pair" $'DEPLOY_INNER=<a "b" c>\nDEPLOY_NESTED=<\'once\'>' DEPLOY_INNER DEPLOY_NESTED
expect "keeps unpaired quotes" $'DEPLOY_UNPAIRED=<"open>\nDEPLOY_MIXED=<"mixed\'>' DEPLOY_UNPAIRED DEPLOY_MIXED
expect "keeps = in the value and trims blanks" $'DEPLOY_EQUALS=<a=b=c>\nDEPLOY_SPACED=<padded>' DEPLOY_EQUALS DEPLOY_SPACED
expect "empty value" 'DEPLOY_EMPTY=<>' DEPLOY_EMPTY
expect "the last line of a name wins" 'DEPLOY_TWICE=<second>' DEPLOY_TWICE
expect "CRLF and a last line without newline" $'DEPLOY_CRLF=<windows>\nDEPLOY_LAST=<no-newline>' DEPLOY_CRLF DEPLOY_LAST
expect "ignores lines that do not match" \
  $'DEPLOY_COMMENTED (unset)\nDEPLOY_EXPORT (unset)\nDEPLOY_INDENTED (unset)\nDEPLOY_BLANK (unset)\ndeploy_lower (unset)\nOTHER (unset)' \
  DEPLOY_COMMENTED DEPLOY_EXPORT DEPLOY_INDENTED DEPLOY_BLANK deploy_lower OTHER
expect "does not set other variables" "PATH=<$PATH>" PATH
expect "exported variables win, over every line" \
  $'DEPLOY_PLAIN=<from-caller>\nDEPLOY_TWICE=<caller-too>' \
  DEPLOY_PLAIN DEPLOY_TWICE -- DEPLOY_PLAIN=from-caller DEPLOY_TWICE=caller-too
expect "an exported empty variable wins too" 'DEPLOY_PLAIN=<>' DEPLOY_PLAIN -- DEPLOY_PLAIN=

# Nothing in the file runs or is expanded.
cat > "$TMP/env" <<ENV
DEPLOY_SUBST=\$(touch $TMP/pwned1)
DEPLOY_TICKS="\`touch $TMP/pwned2\`"
DEPLOY_VARIABLE=\$HOME
DEPLOY_SEMI=x; touch $TMP/pwned3
DEPLOY_A[\$(touch $TMP/pwned4)]=x
\$(touch $TMP/pwned5)
touch $TMP/pwned6
ENV
expect "values are literal text" \
  "DEPLOY_SUBST=<\$(touch $TMP/pwned1)>
DEPLOY_TICKS=<\`touch $TMP/pwned2\`>
DEPLOY_VARIABLE=<\$HOME>
DEPLOY_SEMI=<x; touch $TMP/pwned3>" DEPLOY_SUBST DEPLOY_TICKS DEPLOY_VARIABLE DEPLOY_SEMI
ran="$(find "$TMP" -name 'pwned*')"
[[ -z "$ran" ]]
check "no line of the file is executed" $? "created $ran"

rm "$TMP/env"
expect "a missing file is not an error" 'DEPLOY_PLAIN (unset)' DEPLOY_PLAIN

# shellcheck source=scripts/deploy/lib.sh
source "$LIB"

# The remote shell must get back the same words, without running anything.
words=(plain "two words" "\$(touch $TMP/quoted1)" "a;touch $TMP/quoted2" "'single' \"double\"" '*' '' 'a&b|c>d' '~' $'line\nbreak')
line="$(remote_q "${words[@]}")"
back="$(cd "$TMP" && bash -c "printf '<%s>' $line")"
want="$(printf '<%s>' "${words[@]}")"
[[ "$back" == "$want" && -z "$(find "$TMP" -name 'quoted*')" ]]
check "remote_q keeps every word intact" $? "line '$line' gives '$back'"

got="$(rsync_rsh ssh -i "/a b/it's")"
[[ "$got" == "'ssh' '-i' '/a b/it''s'" ]]
check "rsync_rsh quotes for rsync -e" $? "got '$got'"

common="-o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=accept-new"
# opts <ssh-expected> <scp-expected> <name>
opts() {
  build_ssh_opts
  [[ "${SSH_OPTS[*]}" == "$1" && "${SCP_OPTS[*]}" == "$2" ]]
  check "$3" $? "ssh '${SSH_OPTS[*]}', scp '${SCP_OPTS[*]}'"
}
unset DEPLOY_PORT DEPLOY_SSH_KEY DEPLOY_SSH_PUBKEY
opts "-p 22 $common -A" "-P 22 $common" "ssh options without a key"
DEPLOY_PORT=2222 DEPLOY_SSH_KEY=/k/id
opts "-p 2222 $common -i /k/id -A" "-P 2222 $common -i /k/id" "ssh options with DEPLOY_SSH_KEY"
DEPLOY_SSH_KEY="" DEPLOY_SSH_PUBKEY=/k/id.pub
opts "-p 2222 $common -i /k/id.pub -o IdentitiesOnly=yes -A" \
  "-P 2222 $common -i /k/id.pub -o IdentitiesOnly=yes" "ssh options with DEPLOY_SSH_PUBKEY"

# Every variable of deploy.sh is in each example file, which sets no value.
for example in "$HERE/../test.env.example" "$HERE/../prod.env.example"; do
missing=""
for name in $(grep -oE 'DEPLOY_[A-Z0-9_]+' "$HERE/../deploy.sh" | sort -u); do
  grep -qE "^#?$name=" "$example" || missing+=" $name"
done
[[ -z "$missing" ]]
check "${example##*/} has every variable of deploy.sh" $? "missing$missing"
real="$(grep -E '^DEPLOY_[A-Z0-9_]+=.' "$example")"
[[ -z "$real" ]]
check "${example##*/} sets no value" $? "got '$real'"
done

exit "$fail"
