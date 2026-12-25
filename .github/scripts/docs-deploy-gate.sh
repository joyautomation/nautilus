#!/usr/bin/env bash
# Does this push to main need a docs deploy (docs.yml)? The workflow triggers
# on any non-test Go change, and most Go code is in neither the site nor the
# playground. Prints GitHub step outputs:
#
#   go=true|false     deploy or not
#   why=<one line>    the reason, for the log
#
# It looks at everything since the last commit whose deploy job succeeded, not
# at this push alone: a newer waiting run replaces an older one (docs.yml's
# concurrency), and a deploy can fail, so an earlier change may not be out.
#
# Fails open: any doubt is go=true.
#
# `docs-deploy-gate.sh decide` judges a list of changed paths on stdin.
#
# Environment: GITHUB_EVENT_NAME, GITHUB_REPOSITORY, GITHUB_SHA, GH (the gh
# binary; the test stubs it).
set -uo pipefail
gh=${GH:-gh}

# What deploys whatever the Go packages say: the site's and the playground's
# own sources, and what build.sh writes the demo example from (a native
# `naut new`, whose templates no package the deploy builds embeds).
site='website/ docs/ hmi/ hmi-3d/ tools/vscode-iec/ playground/ examples/lift-station/ examples/plcnext-bench/ examples/epic-bench/ go.mod go.sum cmd/naut/templates/ cmd/naut/new.go cmd/naut/agents.go'

yes() { echo "go=true"; echo "why=$1"; exit 0; }
skip() { echo "go=false"; echo "why=$1"; exit 0; }

# The directories of this module's packages the deploy builds (build.sh and
# playground/share/Dockerfile).
built_dirs() {
  local fmt='{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}' wasm share
  wasm=$(GOOS=js GOARCH=wasm go list -deps -f "$fmt" ./cmd/naut-wasm ./cmd/naut-wasm-hmi) || return 1
  share=$(GOOS=linux GOARCH=amd64 go list -deps -f "$fmt" ./playground/share) || return 1
  printf '%s\n%s\n' "$wasm" "$share" | sed -n "s|^$(pwd -P)/||p" | sort -u
}

# Any file at or under a built package's directory counts, not only Go: the
# packages embed profiles, ST sources and web assets. Tests and testdata don't.
decide() {
  local f p d dirs
  local -a rest=()
  while IFS= read -r f; do
    case $f in
      '' | *_test.go | testdata/* | */testdata/*) continue ;;
    esac
    for p in $site; do
      case $p in
        */) [[ $f == "$p"* ]] && yes "$f changed" ;;
        *) [ "$f" = "$p" ] && yes "$f changed" ;;
      esac
    done
    [[ $f == */* ]] && rest+=("$f") # no package is the repo root
  done
  [ ${#rest[@]} -gt 0 ] || skip "nothing the site or the playground is made from"
  dirs=$(built_dirs) && [ -n "$dirs" ] || yes "could not list the playground's packages"
  for f in "${rest[@]}"; do
    for d in $dirs; do
      [[ $f == "$d"/* ]] && yes "$f is in a package the deploy builds"
    done
  done
  skip "no change in a package the deploy builds"
}

# The newest main commit whose deploy job succeeded; nothing when none is found.
last_deployed() {
  local runs id sha got
  runs=$("$gh" api "repos/$GITHUB_REPOSITORY/actions/workflows/docs.yml/runs?branch=main&status=completed&per_page=50" \
    --jq '.workflow_runs[] | [.id, .head_sha] | @tsv') || return 1
  while IFS=$'\t' read -r id sha; do
    [ -n "$id" ] || continue
    got=$("$gh" api "repos/$GITHUB_REPOSITORY/actions/runs/$id/jobs?per_page=30" \
      --jq '.jobs[] | select(.name == "deploy") | .conclusion') || return 1
    [ "$got" = success ] && { echo "$sha"; return 0; }
  done <<<"$runs"
  return 1
}

if [ "${1:-}" = decide ]; then
  decide
  exit
fi

[ "${GITHUB_EVENT_NAME:-}" = push ] || yes "${GITHUB_EVENT_NAME:-unknown event}: always deploys"
[ -n "${GITHUB_REPOSITORY:-}" ] && [ -n "${GITHUB_SHA:-}" ] || yes "missing input"
base=$(last_deployed) || yes "no earlier successful deploy found"
git merge-base --is-ancestor "$base" "$GITHUB_SHA" 2>/dev/null || yes "the last deploy (${base::8}) is not an ancestor of this commit"
changed=$(git diff --name-only --no-renames "$base" "$GITHUB_SHA") || yes "could not diff from ${base::8}"
echo "base=$base"
decide <<<"$changed"
