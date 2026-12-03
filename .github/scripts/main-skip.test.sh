#!/usr/bin/env bash
# Table test for main-skip.sh; run from the repo root. CI's changes job runs it.
# gh is a stub: each `api` path is answered from $STUB_DIR files named by case.
set -u
here=$(dirname "$0")
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
fail=0
cat >"$tmp/gh" <<'EOS'
#!/usr/bin/env bash
# $1=api $2=path ... --jq expr (ignored: answers are canned already filtered)
case $2 in
  */actions/caches*)  [ -f "$STUB_DIR/caches-fail" ] && exit 1; cat "$STUB_DIR/caches" ;;
  */commits/*/pulls*) [ -f "$STUB_DIR/pulls-fail" ] && exit 1; cat "$STUB_DIR/pulls" ;;
  */statuses*)        [ -f "$STUB_DIR/status-fail" ] && exit 1; cat "$STUB_DIR/statuses" ;;
  *) exit 1 ;;
esac
EOS
chmod +x "$tmp/gh"
# run <name> <caches n> <pulls "num<TAB>head" or raw> <statuses n> [fail-file]
run() {
  local n=$1; mkdir -p "$tmp/$n"
  printf '%s\n' "$2" >"$tmp/$n/caches"; printf '%s\n' "$3" >"$tmp/$n/pulls"; printf '%s\n' "$4" >"$tmp/$n/statuses"
  [ -z "${5:-}" ] || touch "$tmp/$n/$5"
  STUB_DIR="$tmp/$n" GH="$tmp/gh" GITHUB_REPOSITORY=o/r GITHUB_SHA=aaaaaaaa TREE=bbbbbbbb11111111 TODAY=2026-12-03 \
    "$here/main-skip.sh" >"$tmp/$n/out" 2>&1
}
want() { # want <name> <skip value> [why substring]
  grep -qx "skip=$2" "$tmp/$1/out" || { echo "FAIL $1: want skip=$2, got: $(cat "$tmp/$1/out")"; fail=1; }
  [ -z "${3:-}" ] || grep -q -- "$3" "$tmp/$1/out" || { echo "FAIL $1: why lacks '$3': $(cat "$tmp/$1/out")"; fail=1; }
}
PR=$'12\tcccccccc1234'
run proven   1 "$PR" 1;                 want proven true "already green in PR #12"
run no-cache 0 "$PR" 1;                 want no-cache false "first full run"
run not-pr   1 "null	null" 1;         want not-pr false "not the merge commit"
run empty-pr 1 "" 1;                    want empty-pr false "not the merge commit"
run no-proof 1 "$PR" 0;                 want no-proof false "did not prove"
run garbage-head 1 $'12\tnull' 1;       want garbage-head false "head sha unreadable"
run caches-api-down 1 "$PR" 1 caches-fail; want caches-api-down false "could not list caches"
run pulls-api-down  1 "$PR" 1 pulls-fail;  want pulls-api-down false "could not look up"
run status-api-down 1 "$PR" 1 status-fail; want status-api-down false "could not read"
run cache-nan x "$PR" 1;                want cache-nan false
# Missing input never skips.
mkdir -p "$tmp/noin"; STUB_DIR="$tmp/noin" GH="$tmp/gh" "$here/main-skip.sh" >"$tmp/noin/out" 2>&1; want noin false "missing input"
# ci-scope.sh --verified is all-light and agrees with the shape of the real output.
v=$("$here/ci-scope.sh" --verified)
for k in full=false extension=false e2e-all=false image=false lessons=false hmibuild=false; do
  grep -qx "$k" <<<"$v" || { echo "FAIL ci-scope --verified lacks $k"; fail=1; }
done
real=$(printf 'cmd/naut/x.go\n' | "$here/ci-scope.sh" | cut -d= -f1 | sort | tr '\n' ' ')
ver=$(printf '%s\n' "$v" | cut -d= -f1 | sort | tr '\n' ' ')
[ "$real" = "$ver" ] || { echo "FAIL --verified keys ($ver) differ from the real output's ($real)"; fail=1; }
[ $fail = 0 ] && echo "main-skip: all cases pass"
exit $fail
