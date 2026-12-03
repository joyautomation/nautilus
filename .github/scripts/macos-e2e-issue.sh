#!/usr/bin/env bash
# macos-e2e-nightly.yml's rolling issue: one open issue, "macOS: nightly
# VS Code CLI-discovery e2e". The macOS leg is informational in ci.yml (hosted
# macOS capacity cancels it), so this nightly is what notices a real macOS
# regression.
#
#   success    -> close the open issue (if any)
#   failure    -> open it, or comment on it if it is open: a real failure
#   cancelled / skipped / anything else -> nothing: a capacity cancel ("job was
#                 not acquired by Runner of type hosted") is not a regression,
#                 and tomorrow's run tries again
#
# Environment: RESULT (the e2e job's needs.<job>.result), RUN_URL, GITHUB_SHA,
# GITHUB_REPOSITORY, GH (the gh binary; the table test stubs it).
set -euo pipefail
gh=${GH:-gh}
repo=${GITHUB_REPOSITORY:?}
run=${RUN_URL:?}
sha=${GITHUB_SHA:-unknown}
result=${RESULT:-skipped}
title="macOS: nightly VS Code CLI-discovery e2e"

case $result in
success|failure) ;;
*) echo "e2e result '$result': no capacity-cancel noise, nothing to report"; exit 0 ;;
esac

num=$("$gh" issue list --repo "$repo" --state open --search "\"$title\" in:title" \
  --json number,title --jq "[.[]|select(.title==\"$title\")][0].number // empty")

if [ "$result" = success ]; then
  if [ -n "$num" ]; then
    "$gh" issue close "$num" --repo "$repo" --comment "Green again: $run"
    echo "closed #$num"
  else
    echo "green; no open issue"
  fi
  exit 0
fi

body=$(mktemp)
trap 'rm -f "$body"' EXIT
{
  echo "Main at **${sha::8}**: the macOS CLI-discovery e2e failed (the tests ran and failed; a capacity cancel would not open this): $run"
  echo
  echo "The same leg in ci.yml is informational, so PRs are not blocked. Reproduce on a Mac: \`cd tools/vscode-iec && npm ci && npm run compile && npm run test:e2e\`."
} >"$body"
if [ -n "$num" ]; then
  "$gh" issue comment "$num" --repo "$repo" --body-file "$body"
  echo "commented on #$num"
else
  "$gh" issue create --repo "$repo" --title "$title" --body-file "$body"
fi
