#!/usr/bin/env bash
# The commit that set a package.json's current version (#1578): the oldest
# commit in the unbroken run, ending at the checked-out HEAD, whose
# package.json carries HEAD's version. publish.yml builds and publishes from
# that commit's tree, never from whichever push happened to run last: GitHub
# keeps one pending run per concurrency group, so a bump's run can be
# replaced by a later push's, and that run would otherwise publish its own
# (later, different) tree under the bump's version.
#
#   bump-commit.sh <path/to/package.json>     (needs full history)
#
# Prints the sha. Fails when the file is missing, has no version, or the
# history is shallow. A version that was bumped away and back counts from the
# later bump (the run is unbroken only back to the last other version).
set -euo pipefail
file=${1:?usage: bump-commit.sh <package.json>}
[ "$(git rev-parse --is-shallow-repository)" = false ] || { echo "bump-commit: shallow clone (checkout with fetch-depth: 0)" >&2; exit 1; }
version_at() { git show "$1:$file" 2>/dev/null | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{try{process.stdout.write(String(JSON.parse(s).version||""))}catch(e){}})'; }
want=$(version_at HEAD)
[ -n "$want" ] || { echo "bump-commit: $file has no version at HEAD" >&2; exit 1; }
found=
# commits that touched the file, newest first
while read -r c; do
  [ "$(version_at "$c")" = "$want" ] || break
  found=$c
done < <(git log --first-parent --format=%H -- "$file")
[ -n "$found" ] || { echo "bump-commit: no commit with $file at $want" >&2; exit 1; }
echo "$found"
