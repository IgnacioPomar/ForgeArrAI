#!/usr/bin/env bash
# Tests the .env parser and the quoting helpers of scripts/testvm/lib.sh.
# Usage: scripts/testvm/tests/env_parse_test.sh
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
# TESTVM_COMMENTED=no
TESTVM_PLAIN=vm.example.test
TESTVM_DOUBLE="two words"
TESTVM_SINGLE='single'
TESTVM_INNER="a "b" c"
TESTVM_UNPAIRED="open
TESTVM_MIXED="mixed'
TESTVM_NESTED="'once'"
TESTVM_EQUALS=a=b=c
TESTVM_SPACED=   padded   
TESTVM_EMPTY=
TESTVM_TWICE=first
TESTVM_TWICE=second
export TESTVM_EXPORT=no
 TESTVM_INDENTED=no
TESTVM_BLANK =no
testvm_lower=no
OTHER=no
PATH=/nonexistent
ENV
printf 'TESTVM_CRLF="windows"\r\nTESTVM_LAST=no-newline' >> "$TMP/env"

expect "plain value" 'TESTVM_PLAIN=<vm.example.test>' TESTVM_PLAIN
expect "removes outer quotes" $'TESTVM_DOUBLE=<two words>\nTESTVM_SINGLE=<single>' TESTVM_DOUBLE TESTVM_SINGLE
expect "removes only the outer pair" $'TESTVM_INNER=<a "b" c>\nTESTVM_NESTED=<\'once\'>' TESTVM_INNER TESTVM_NESTED
expect "keeps unpaired quotes" $'TESTVM_UNPAIRED=<"open>\nTESTVM_MIXED=<"mixed\'>' TESTVM_UNPAIRED TESTVM_MIXED
expect "keeps = in the value and trims blanks" $'TESTVM_EQUALS=<a=b=c>\nTESTVM_SPACED=<padded>' TESTVM_EQUALS TESTVM_SPACED
expect "empty value" 'TESTVM_EMPTY=<>' TESTVM_EMPTY
expect "the last line of a name wins" 'TESTVM_TWICE=<second>' TESTVM_TWICE
expect "CRLF and a last line without newline" $'TESTVM_CRLF=<windows>\nTESTVM_LAST=<no-newline>' TESTVM_CRLF TESTVM_LAST
expect "ignores lines that do not match" \
  $'TESTVM_COMMENTED (unset)\nTESTVM_EXPORT (unset)\nTESTVM_INDENTED (unset)\nTESTVM_BLANK (unset)\ntestvm_lower (unset)\nOTHER (unset)' \
  TESTVM_COMMENTED TESTVM_EXPORT TESTVM_INDENTED TESTVM_BLANK testvm_lower OTHER
expect "does not set other variables" "PATH=<$PATH>" PATH
expect "exported variables win, over every line" \
  $'TESTVM_PLAIN=<from-caller>\nTESTVM_TWICE=<caller-too>' \
  TESTVM_PLAIN TESTVM_TWICE -- TESTVM_PLAIN=from-caller TESTVM_TWICE=caller-too
expect "an exported empty variable wins too" 'TESTVM_PLAIN=<>' TESTVM_PLAIN -- TESTVM_PLAIN=

# Nothing in the file runs or is expanded.
cat > "$TMP/env" <<ENV
TESTVM_SUBST=\$(touch $TMP/pwned1)
TESTVM_TICKS="\`touch $TMP/pwned2\`"
TESTVM_VARIABLE=\$HOME
TESTVM_SEMI=x; touch $TMP/pwned3
TESTVM_A[\$(touch $TMP/pwned4)]=x
\$(touch $TMP/pwned5)
touch $TMP/pwned6
ENV
expect "values are literal text" \
  "TESTVM_SUBST=<\$(touch $TMP/pwned1)>
TESTVM_TICKS=<\`touch $TMP/pwned2\`>
TESTVM_VARIABLE=<\$HOME>
TESTVM_SEMI=<x; touch $TMP/pwned3>" TESTVM_SUBST TESTVM_TICKS TESTVM_VARIABLE TESTVM_SEMI
ran="$(find "$TMP" -name 'pwned*')"
[[ -z "$ran" ]]
check "no line of the file is executed" $? "created $ran"

rm "$TMP/env"
expect "a missing file is not an error" 'TESTVM_PLAIN (unset)' TESTVM_PLAIN

# shellcheck source=scripts/testvm/lib.sh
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
unset TESTVM_PORT TESTVM_SSH_KEY TESTVM_SSH_PUBKEY
opts "-p 22 $common -A" "-P 22 $common" "ssh options without a key"
TESTVM_PORT=2222 TESTVM_SSH_KEY=/k/id
opts "-p 2222 $common -i /k/id -A" "-P 2222 $common -i /k/id" "ssh options with TESTVM_SSH_KEY"
TESTVM_SSH_KEY="" TESTVM_SSH_PUBKEY=/k/id.pub
opts "-p 2222 $common -i /k/id.pub -o IdentitiesOnly=yes -A" \
  "-P 2222 $common -i /k/id.pub -o IdentitiesOnly=yes" "ssh options with TESTVM_SSH_PUBKEY"

# Every variable of deploy.sh is in .env.example, which sets no value.
example="$HERE/../.env.example"
missing=""
for name in $(grep -oE 'TESTVM_[A-Z0-9_]+' "$HERE/../deploy.sh" | sort -u); do
  grep -qE "^#?$name=" "$example" || missing+=" $name"
done
[[ -z "$missing" ]]
check ".env.example has every variable of deploy.sh" $? "missing$missing"
real="$(grep -E '^TESTVM_[A-Z0-9_]+=.' "$example")"
[[ -z "$real" ]]
check ".env.example sets no value" $? "got '$real'"

exit "$fail"
