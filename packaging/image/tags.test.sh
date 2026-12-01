#!/usr/bin/env bash
# Table test for tags.sh: run from anywhere. A prerelease must never move
# latest or the X.Y tag.
set -u
here=$(dirname "$0")
R=ghcr.io/joyautomation/naut
fail=0
check() { # check <want, \n-separated> <tag>
  local got
  got=$("$here/tags.sh" "$2" 2>&1)
  [ "$got" = "$1" ] || { printf 'FAIL %s\n  want: %s\n  got:  %s\n' "$2" "${1//$'\n'/ | }" "${got//$'\n'/ | }"; fail=1; }
}
check "$R:v0.24.0"$'\n'"$R:0.24"$'\n'"$R:latest" v0.24.0
check "$R:v1.10.3"$'\n'"$R:1.10"$'\n'"$R:latest" v1.10.3
check "$R:v0.24.0-rc1" v0.24.0-rc1
check "$R:v0.24.0-beta.2" v0.24.0-beta.2
for bad in v0.24 0.24.0 vscode-v0.20.0 v0.24.0+x main ''; do
  "$here/tags.sh" "$bad" >/dev/null 2>&1 && { echo "FAIL $bad: accepted"; fail=1; }
done
# a prerelease's output never mentions latest or a short tag
"$here/tags.sh" v0.24.0-rc1 | grep -qE ':latest$|:0\.24$' && { echo "FAIL rc moved latest or X.Y"; fail=1; }
[ "$fail" = 0 ] && echo "tags.test.sh: ok"
exit "$fail"
