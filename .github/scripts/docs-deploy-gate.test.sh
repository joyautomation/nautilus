#!/usr/bin/env bash
# Tests docs-deploy-gate.sh. Needs go (it lists the real packages) and git.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
gate="$here/docs-deploy-gate.sh"
fail=0
check() { # name want(true|false) output
  if [ "$(sed -n 's/^go=//p' <<<"$3")" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: want go=$2, got: $3"; fail=1; fi
}
decide() { # name want path...
  local name=$1 want=$2
  shift 2
  check "$name" "$want" "$(cd "$repo" && printf '%s\n' "$@" | "$gate" decide)"
}

# Main's merges of 2026-12-25, as git diff lists them.
decide '8090a8a1 (pull preset record)' false cmd/naut/logixpull.go cmd/naut/logixpull_test.go logix/deploy/codevalues.go
decide 'e6c27f61 (serve, no tags)' false eip/codegen/codegen.go eip/logix/browse.go eip/logix/types.go eip/logixserver/server.go \
  logix/facade/empty_test.go logix/facade/facade.go logix/facade/rebrowse.go
decide 'f06858bc, its Go alone (lang/ld)' true cmd/naut/logix.go cmd/naut/logixpull.go lang/ld/outline.go logix/deploy/deploy.go logix/writer/rungtexts.go
decide 'e5754dc7 (website docs)' true cmd/naut/pairlongscan_test.go docs/design/redundancy.md website/src/content/docs/guides/redundancy.md

decide 'the share service' true playground/share/main.go
decide 'naut new, run by the build' true cmd/naut/new.go
decide 'a template naut new writes' true cmd/naut/templates/demo_program.fbd.tmpl
decide 'an embedded device profile' true devprofile/profiles/x.yaml
decide 'testdata in a built package' false lang/ld/testdata/x.ld
decide 'a test in a built package' false lang/ld/outline_test.go
decide 'go.mod' true go.mod
decide 'a file the site does not take' false .github/workflows/ci.yml README.md

# Every push path in docs.yml but the Go ones deploys on its own.
paths=$(sed -n '/^  push:/,/^  pull_request:/p' "$repo/.github/workflows/docs.yml" | grep -o "'[^']*'" | tr -d "'")
set -f # the paths hold globs
for p in $paths; do
  case $p in *.go) continue ;; esac
  decide "push path $p" true "${p/'**'/x}"
done
set +f
grep -qxF "!**_test.go" <<<"$paths" || { echo "FAIL docs.yml does not leave test files out of the push paths"; fail=1; }

# Everything a built package embeds is counted, and starts the workflow.
fmt='{{$d := .Dir}}{{if .Module}}{{if .Module.Main}}{{range .EmbedFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{end}}{{end}}'
embeds=$(cd "$repo" && { GOOS=js GOARCH=wasm go list -deps -f "$fmt" ./cmd/naut-wasm ./cmd/naut-wasm-hmi
  GOOS=linux GOARCH=amd64 go list -deps -f "$fmt" ./playground/share; } | sed -n "s|^$(pwd -P)/||p" | sort -u)
[ -n "$embeds" ] || { echo "FAIL found no embedded files to check"; fail=1; }
missed=0
while IFS= read -r f; do
  [ "$(cd "$repo" && "$gate" decide <<<"$f" | sed -n 's/^go=//p')" = true ] || { echo "FAIL embedded $f does not deploy"; missed=1; }
  hit=
  set -f
  for p in $paths; do
    # shellcheck disable=SC2053 # the push path is a glob
    case $p in '!'*) ;; *) [[ $f == $p ]] && hit=1 ;; esac
  done
  set +f
  [ -n "$hit" ] || { echo "FAIL no docs.yml push path takes embedded $f"; missed=1; }
done <<<"$embeds"
[ $missed = 0 ] && echo "ok   every embedded file deploys" || fail=1

# The base: the last commit whose deploy job succeeded.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cat > "$tmp/gh" <<'STUB'
#!/usr/bin/env bash
case $2 in
  */workflows/*) cat "$STUB_RUNS" ;;
  */runs/1/jobs*) echo skipped ;;
  */runs/2/jobs*) echo success ;;
esac
STUB
chmod +x "$tmp/gh"
g() { git -C "$tmp/r" -c user.name=t -c user.email=t@example.com "$@"; }
git init -q "$tmp/r"
mkdir -p "$tmp/r/website"
g commit -q --allow-empty -m deployed && deployed=$(g rev-parse HEAD)
echo a > "$tmp/r/website/a.md" && g add -A && g commit -qm docs && docs=$(g rev-parse HEAD)
echo b > "$tmp/r/README.md" && g add -A && g commit -qm readme && head=$(g rev-parse HEAD)
run() { # event, runs as "id sha" lines
  printf '%b' "$2" > "$tmp/runs"
  (cd "$tmp/r" && GH="$tmp/gh" STUB_RUNS="$tmp/runs" GITHUB_EVENT_NAME=$1 GITHUB_REPOSITORY=o/r GITHUB_SHA=$head "$gate")
}
check 'a change skipped or replaced since the last deploy' true "$(run push "1\t$docs\n2\t$deployed\n")"
check 'nothing for the site since the last deploy' false "$(run push "2\t$docs\n")"
check 'no deploy found' true "$(run push "1\t$docs\n")"
check 'an unknown base' true "$(run push "2\t0000000000000000000000000000000000000000\n")"
check 'a dispatch' true "$(run workflow_dispatch "2\t$docs\n")"
exit $fail
