#!/usr/bin/env bash
# Table test for macos-e2e-issue.sh; run from the repo root. CI's changes job
# runs it. gh is a stub: `issue list` answers with $STUB_OPEN, every other call
# is recorded.
set -u
here=$(dirname "$0")
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
fail=0
cat >"$tmp/gh" <<'EOS'
#!/usr/bin/env bash
if [ "$1 $2" = "issue list" ]; then echo "${STUB_OPEN:-}"; exit 0; fi
echo "$*" >>"$STUB_DIR/calls"
EOS
chmod +x "$tmp/gh"
run() { # run <name> <open issue or ""> <result>
  mkdir -p "$tmp/$1"
  STUB_DIR="$tmp/$1" STUB_OPEN="$2" GH="$tmp/gh" GITHUB_REPOSITORY=o/r RUN_URL=https://example/run/1 \
    GITHUB_SHA=0123456789abcdef RESULT="$3" "$here/macos-e2e-issue.sh" >"$tmp/$1/out" 2>&1 || { echo "FAIL $1: exited non-zero"; fail=1; }
}
has() { grep -q -- "$2" "$tmp/$1/calls" 2>/dev/null || { echo "FAIL $1: calls lack '$2': $(cat "$tmp/$1/calls" 2>/dev/null)"; fail=1; }; }
none() { [ ! -s "$tmp/$1/calls" ] || { echo "FAIL $1: unexpected calls: $(cat "$tmp/$1/calls")"; fail=1; }; }
run red-none "" failure;       has red-none "issue create"
run red-open 7 failure;        has red-open "issue comment 7"
run green-open 7 success;      has green-open "issue close 7"
run green-none "" success;     none green-none
run cancelled-open 7 cancelled; none cancelled-open   # capacity cancel: never opens, never closes
run cancelled-none "" cancelled; none cancelled-none
run skipped "" skipped;        none skipped
[ $fail = 0 ] && echo "macos-e2e-issue: all cases pass"
exit $fail
