#!/usr/bin/env bash
# Table test for tags.sh: run from anywhere. A prerelease never moves latest
# or the X.Y tag, and neither moves backwards when a patch is cut from an
# older release branch.
set -u
here=$(dirname "$0")
R=ghcr.io/joyautomation/naut
fail=0
# check <want, \n-separated> <tag> <existing release tags, space-separated>
check() {
  local got
  got=$(RELEASE_TAGS=$(tr ' ' '\n' <<<"$3") "$here/tags.sh" "$2" 2>&1)
  [ "$got" = "$1" ] || { printf 'FAIL %s (existing: %s)\n  want: %s\n  got:  %s\n' "$2" "$3" "${1//$'\n'/ | }" "${got//$'\n'/ | }"; fail=1; }
}
all="v0.22.0 v0.23.0 v0.23.1 v0.24.0 v0.24.0-rc1 v0.9.0"
# the newest release: all three
check "$R:v0.24.1"$'\n'"$R:0.24"$'\n'"$R:latest" v0.24.1 "$all"
check "$R:v0.24.0"$'\n'"$R:0.24"$'\n'"$R:latest" v0.24.0 "v0.23.1 v0.24.0-rc1"
check "$R:v1.0.0"$'\n'"$R:1.0"$'\n'"$R:latest" v1.0.0 "$all"
# versions order numerically, not as text (v0.10.0 is newer than v0.9.0)
check "$R:v0.10.0"$'\n'"$R:0.10"$'\n'"$R:latest" v0.10.0 "v0.1.0 v0.9.0 v0.9.1"
# a patch of an older minor, cut after a newer one: its own tag and X.Y, never latest
check "$R:v0.23.2"$'\n'"$R:0.23" v0.23.2 "$all"
# a patch older than a newer patch of the same minor: neither X.Y nor latest
check "$R:v0.23.1" v0.23.1 "v0.23.0 v0.23.1 v0.23.2 v0.24.0"
# a prerelease: only its own tag, whatever else exists
check "$R:v0.25.0-rc1" v0.25.0-rc1 "$all"
check "$R:v0.24.0-beta.2" v0.24.0-beta.2 ""
check "$R:v0.24.0-rc1" v0.24.0-rc1 "v0.23.0"
# a first release with no tags listed yet
check "$R:v0.24.0"$'\n'"$R:0.24"$'\n'"$R:latest" v0.24.0 ""
for bad in v0.24 0.24.0 vscode-v0.20.0 v0.24.0+x main ''; do
  RELEASE_TAGS= "$here/tags.sh" "$bad" >/dev/null 2>&1 && { echo "FAIL $bad: accepted"; fail=1; }
done
[ "$fail" = 0 ] && echo "tags.test.sh: ok"
exit "$fail"
