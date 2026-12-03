#!/usr/bin/env bash
# Can this push to main skip the full suite? Only when the tree it produced is
# byte-for-byte the tree a full PR run already proved green (#1569 / CI-speed
# work): a squash merge of a PR that was up to date with main has the same tree
# as the merge commit the PR's CI ran on. When main moved in between, the trees
# differ and the full suite runs. Prints GitHub step outputs:
#
#   skip=true|false     true only when every check below passes
#   why=<one line>      the reason, for the log and the job summary
#
# Fails closed: any error, missing field or unexpected answer is skip=false.
#
# The checks, in order:
#   1. a go build cache for today's UTC date exists (the first main push of
#      each day runs full: the go job saves that cache, and a day never goes
#      unverified)
#   2. the push commit is the squash/merge commit of a merged PR
#   3. that PR's head carries a success status `ci-tree` whose description is
#      "tree <sha>" for exactly this commit's tree (ci-ok records it when a
#      FULL run of the PR was green; a light run never records one)
#
# Environment: GITHUB_REPOSITORY, GITHUB_SHA, TREE (this commit's tree sha),
# TODAY (UTC date, YYYY-MM-DD), GH (the gh binary; the table test stubs it).
set -uo pipefail
gh=${GH:-gh}
repo=${GITHUB_REPOSITORY:-}
sha=${GITHUB_SHA:-}
tree=${TREE:-}
today=${TODAY:-}
no() { echo "skip=false"; echo "why=$1"; exit 0; }
[ -n "$repo" ] && [ -n "$sha" ] && [ -n "$tree" ] && [ -n "$today" ] || no "missing input"

n=$("$gh" api "repos/$repo/actions/caches?key=go-test-&per_page=100" \
  --jq "[.actions_caches[].key | select(endswith(\"-$today\"))] | length" 2>/dev/null) || no "could not list caches"
[ "${n:-0}" -ge 1 ] 2>/dev/null || no "no go cache for $today yet: this is the day's first full run"

pr=$("$gh" api "repos/$repo/commits/$sha/pulls" \
  --jq "[.[] | select(.merge_commit_sha == \"$sha\" and .merged_at != null)][0] | [.number, .head.sha] | @tsv" 2>/dev/null) || no "could not look up the PR"
num=${pr%%$'\t'*}
head=${pr#*$'\t'}
case $num in ''|null|*[!0-9]*) no "not the merge commit of a PR" ;; esac
case $head in ''|null|*[!0-9a-f]*) no "PR head sha unreadable" ;; esac

ok=$("$gh" api "repos/$repo/commits/$head/statuses?per_page=100" \
  --jq "[.[] | select(.context == \"ci-tree\" and .state == \"success\" and .description == \"tree $tree\")] | length" 2>/dev/null) || no "could not read the PR's statuses"
[ "${ok:-0}" -ge 1 ] 2>/dev/null || no "PR #$num's full run did not prove tree ${tree::8} (base moved, or no full green run)"

echo "skip=true"
echo "why=tree ${tree::8} was already green in PR #$num (head ${head::8})"
