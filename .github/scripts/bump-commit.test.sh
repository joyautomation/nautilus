#!/usr/bin/env bash
# Table test for bump-commit.sh, on a throwaway repo. CI's changes job runs it.
set -u
script=$(cd "$(dirname "$0")" && pwd)/bump-commit.sh
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
fail=0
cd "$tmp" && git init -q -b main . && git config user.email t@t && git config user.name t
mkdir -p pkg src
pkg() { printf '{\n  "name": "x",\n  "version": "%s",\n  "dependencies": {"d": "%s"}\n}\n' "$1" "${2:-1}" >pkg/package.json; }
commit() { git add -A && git commit -qm "$1" && git rev-parse HEAD; }
expect() { # expect <label> <want sha>
  local got; got=$("$script" pkg/package.json 2>&1)
  [ "$got" = "$2" ] || { printf 'FAIL %s\n  want %s\n  got  %s\n' "$1" "$2" "$got"; fail=1; }
}
pkg 0.11.0; a0=$(commit "first")
expect "the only commit" "$a0"
echo 1 >src/f; commit "unrelated" >/dev/null
expect "a later unrelated commit leaves the bump where it was" "$a0"
pkg 0.12.0; A=$(commit "bump to 0.12.0")
expect "the bump commit" "$A"
# The #1578 shape: B, an unrelated change, lands after A; B's run must publish A's tree.
echo 2 >src/f; B=$(commit "B: unrelated change after the bump")
expect "B's run publishes A's tree, not B's" "$A"
pkg 0.12.0 2; commit "same version, another field" >/dev/null
expect "a package.json edit that keeps the version is not a bump" "$A"
pkg 0.11.0 2; commit "revert to 0.11.0" >/dev/null
pkg 0.12.0 2; A2=$(commit "bump to 0.12.0 again")
expect "bumped away and back counts from the later bump" "$A2"
# a failure: shallow clone, missing file
git clone -q --depth 1 "file://$tmp" "$tmp/shallow" 2>/dev/null
( cd "$tmp/shallow" && "$script" pkg/package.json >/dev/null 2>&1 ) && { echo "FAIL a shallow clone was accepted"; fail=1; }
"$script" pkg/missing.json >/dev/null 2>&1 && { echo "FAIL a missing file was accepted"; fail=1; }
[ $fail = 0 ] && echo "bump-commit: all cases pass"
exit $fail
