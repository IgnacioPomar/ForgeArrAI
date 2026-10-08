#!/usr/bin/env bash
# Creates a small Go repository for the runner demo: a test that needs a
# function the agent must implement. Usage: scripts/demo-repo.sh [DIR] [SCENARIO]
# SCENARIO=correction adds a platform acceptance test kept outside the
# repository (DIR-platform), so the first delivery fails on the platform and
# the correction loop is exercised.
set -euo pipefail

dir="${1:-/tmp/forge-demo}"
scenario="${2:-simple}"
rm -rf "$dir"
mkdir -p "$dir"
cd "$dir"

cat > go.mod <<'GO'
module demo

go 1.26
GO

cat > textutil.go <<'GO'
// Package demo holds small text helpers.
package demo

// Reverse returns s with its characters in reverse order.
func Reverse(s string) string {
	panic("not implemented")
}
GO

cat > textutil_test.go <<'GO'
package demo

import "testing"

func TestReverse(t *testing.T) {
	cases := map[string]string{
		"":      "",
		"abc":   "cba",
		"año":   "oña",
		"héllo": "olléh",
		"👍ok":   "ko👍",
	}
	for in, want := range cases {
		if got := Reverse(in); got != want {
			t.Errorf("Reverse(%q) = %q, want %q", in, got, want)
		}
	}
}
GO

if [[ "$scenario" == "correction" ]]; then
  # The acceptance test lives outside the repository: the platform's test
  # script copies it in for the run and removes it afterwards.
  platform="$dir-platform"
  rm -rf "$platform"
  mkdir -p "$platform"
  cat > "$platform/platform_test.go" <<'GO'
package demo

import "testing"

// Platform acceptance test: palindromes are detected on Unicode text.
func TestIsPalindrome(t *testing.T) {
	for in, want := range map[string]bool{"": true, "anna": true, "añña": true, "abc": false} {
		if got := IsPalindrome(in); got != want {
			t.Errorf("IsPalindrome(%q) = %v, want %v", in, got, want)
		}
	}
}
GO
  cat > "$platform/run-tests.sh" <<'SH'
#!/usr/bin/env bash
cp "$(dirname "$0")/platform_test.go" ./zz_platform_test.go
go test -json -count=1 ./...
rc=$?
rm -f ./zz_platform_test.go
exit $rc
SH
  chmod +x "$platform/run-tests.sh"
fi

git init -q -b main
git add .
git -c commit.gpgsign=false commit -q -m "demo: Reverse pending implementation"
echo "$dir"
