#!/usr/bin/env bash
# The quarantined flaky tests (.github/flaky-tests.txt, #1569).
#
#   flaky.sh skip       the names as one anchored regex, ^(A|B)$, for the
#                       `-skip` of every job that feeds ci-ok; ^$ (matches no
#                       test) when the list is empty, since an empty -skip
#                       alternative would match every test
#   flaky.sh run        the same regex for the Flaky tests job's `-run`; the
#                       impossible name ^$ when the list is empty
#   flaky.sh packages   the package directories (./cmd/naut ...), one per line
#   flaky.sh names      the names, one per line
#   flaky.sh problems   what is wrong with the list, one line each (none: sound)
#
# A line is `TestName | package | note`. Reads sources only (no Go needed).
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
list=${FLAKY_LIST:-$repo/.github/flaky-tests.txt}
rows() { grep -vE '^[[:space:]]*(#|$)' "$list" || true; }
field() { rows | awk -F'|' -v f="$1" '{gsub(/^[ \t]+|[ \t]+$/, "", $f); print $f}'; }
names() { field 1; }
regex() { local n; n=$(names | paste -sd'|'); if [ -n "$n" ]; then echo "^($n)\$"; else echo '^$'; fi; }
case ${1:-} in
skip|run) regex ;;
names) names ;;
packages) field 2 | sort -u | sed 's#^#./#' ;;
problems)
  cd "$repo"
  names | grep -vE '^Test[A-Za-z0-9_]+$' | sed 's/^/not a test name: /' || true
  names | sort | uniq -d | sed 's/^/listed twice: /'
  while IFS='|' read -r n pkg _; do
    n=$(echo "$n" | xargs); pkg=$(echo "$pkg" | xargs)
    [ -d "$pkg" ] || { echo "no such package directory: $pkg ($n)"; continue; }
    grep -qE "^func $n\(" "$pkg"/*_test.go 2>/dev/null || echo "not a test in $pkg: $n"
    other=$(grep -rlE "^func $n\(" --include='*_test.go' . 2>/dev/null | grep -vE "^\./$pkg/[^/]*_test\.go$" || true)
    [ -z "$other" ] || echo "also a test elsewhere ($(echo $other | tr '\n' ' ')): $n"
  done < <(rows) ;;
*) echo "usage: flaky.sh skip|run|packages|names|problems" >&2; exit 2 ;;
esac
