#!/usr/bin/env bash
# flaky-tests.txt is sound, and flaky.sh behaves on the edge cases (no Go
# needed). Run from the repo root; CI's changes job runs it.
set -u
here=$(dirname "$0")
fail=0
bad=$("$here/flaky.sh" problems)
[ -z "$bad" ] || { echo "FAIL the list has problems:"; echo "$bad"; fail=1; }
re=$("$here/flaky.sh" skip)
n=$("$here/flaky.sh" names | wc -l)
case $re in '^('*')$') ;; *) echo "FAIL not anchored: $re"; fail=1 ;; esac
[ "$n" -eq 0 ] || [ "$(printf '%s' "$re" | tr -cd '|' | wc -c)" -eq $((n - 1)) ] || { echo "FAIL regex does not hold $n names"; fail=1; }
[ "$("$here/flaky.sh" run)" = "$re" ] || { echo "FAIL run and skip differ"; fail=1; }

tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
# Empty list: a regex that matches no test, never the empty alternative.
printf '# only comments\n\n' >"$tmp/empty"
[ "$(FLAKY_LIST="$tmp/empty" "$here/flaky.sh" skip)" = '^$' ] || { echo "FAIL empty list must give ^\$"; fail=1; }
[ -z "$(FLAKY_LIST="$tmp/empty" "$here/flaky.sh" packages)" ] || { echo "FAIL empty list has packages"; fail=1; }
# The checker: not a test, wrong package, a name another package has, duplicate.
other=$(grep -rlE '^func TestPairSectionLoads\(' --include='*_test.go' . | head -1)
[ -n "$other" ] || { echo "FAIL fixture: TestPairSectionLoads is gone; pick another cross-package name"; fail=1; }
printf 'TestThereIsNoSuchTest | cmd/naut | x\nTestPairSectionLoads | cmd/naut | x\nTestPairSectionLoads | cmd/naut | x\nTestPairSectionLoads | nosuchdir | x\n' >"$tmp/list"
got=$(FLAKY_LIST="$tmp/list" "$here/flaky.sh" problems)
for want in 'not a test in cmd/naut: TestThereIsNoSuchTest' 'listed twice: TestPairSectionLoads' 'no such package directory: nosuchdir'; do
  grep -qF "$want" <<<"$got" || { echo "FAIL the checker missed: $want (got: $got)"; fail=1; }
done
[ "$(FLAKY_LIST="$tmp/list" "$here/flaky.sh" packages | head -1)" = ./cmd/naut ] || { echo "FAIL packages"; fail=1; }
[ $fail = 0 ] && echo "flaky: all cases pass"
exit $fail
