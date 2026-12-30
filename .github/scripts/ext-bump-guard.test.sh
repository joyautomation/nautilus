#!/usr/bin/env bash
# Table test for ext-bump-guard.sh; run from the repo root. CI's changes job
# runs it. Each case builds a two-commit repo (base, then the PR's commit).
set -u
script=$(cd "$(dirname "$0")" && pwd)/ext-bump-guard.sh
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
fail=0
# case <name> <base version> <head version> <file changed> <want exit> <want text> [add|log|del|ws|readme|left|joined|mv: a fragment line added, a CHANGELOG line only, a fragment removed, blank, only the directory's README; an unjoined fragment, or one the PR joins; or src/a.ts renamed to a test]
# file "-" = no file changed; a version "-" = package.json unreadable there
case_() {
  local n=$1 d="$tmp/$1"; mkdir -p "$d/tools/vscode-iec/src"; cd "$d" || exit 1
  git init -q . && git config user.email t@t && git config user.name t
  if [ "$2" = "-" ]; then echo "{" >tools/vscode-iec/package.json; else echo "{\"version\":\"$2\"}" >tools/vscode-iec/package.json; fi
  printf "src/**\nimages/x.png\nesbuild.web.mjs\n" >tools/vscode-iec/.vscodeignore; mkdir -p tools/vscode-iec/images tools/vscode-iec/webview-ui/gesture-harness; echo a >tools/vscode-iec/images/x.png; echo a >tools/vscode-iec/webview-ui/gesture-harness/h.mjs; echo a >tools/vscode-iec/webview-ui/y.test.mjs; mkdir -p tools/vscode-iec/webview-ui/src; echo a >tools/vscode-iec/webview-ui/src/a.ts; echo a >tools/vscode-iec/src/a.ts; echo a >tools/vscode-iec/CHANGELOG.md; mkdir -p tools/vscode-iec/changes; echo r >tools/vscode-iec/changes/README.md; case ${7:-} in del|joined) echo '- old' >tools/vscode-iec/changes/old.md;; esac; echo a >tools/vscode-iec/x.test.ts
  git add -A && git commit -q -m base
  if [ "$3" = "-" ]; then echo '{' >tools/vscode-iec/package.json
  else echo "{\"version\":\"$3\"}" >tools/vscode-iec/package.json; fi
  [ "$4" = "-" ] || echo b >"tools/vscode-iec/$4"
  case ${7:-} in add) echo "- new" >tools/vscode-iec/changes/new.md;; log) echo "- new" >>tools/vscode-iec/CHANGELOG.md;; del|joined) rm tools/vscode-iec/changes/old.md;; ws) echo "   " >tools/vscode-iec/changes/new.md;; readme) echo "- new" >>tools/vscode-iec/changes/README.md;; left) echo "- new" >tools/vscode-iec/changes/new.md;; mv) git mv tools/vscode-iec/src/a.ts tools/vscode-iec/y.test.ts;; esac
  echo b >other.txt
  git add -A && git commit -q -m pr
  [ "$n" != no-base ] || git update-ref -d HEAD^ 2>/dev/null
  out=$("$script" 2>&1); code=$?
  [ "$n" != no-base ] || { out=$(git clone -q --depth 1 "file://$d" "$d.shallow" 2>&1; cd "$d.shallow" && "$script" 2>&1); code=$?; }
  cd "$tmp" || exit 1
  [ "$code" = "$5" ] && printf '%s' "$out" | grep -qF -- "$6" ||
    { echo "FAIL $n: want exit $5 with '$6', got exit $code: $out"; fail=1; }
}
case_ no-bump     0.1.0 0.1.0 src/a.ts       1 "no changelog fragment"
case_ bumped      0.1.0 0.1.1 src/a.ts       0 "0.1.0 -> 0.1.1"
case_ untouched   0.1.0 0.1.0 -              0 "extension untouched"
case_ changelog   0.1.0 0.1.0 CHANGELOG.md   0 "extension untouched"
case_ fragment-only 0.1.0 0.1.0 changes/x.md 0 "extension untouched"
case_ test-only   0.1.0 0.1.0 x.test.ts      0 "extension untouched"
case_ went-down   0.2.0 0.1.0 src/a.ts       1 "went DOWN"
case_ unreadable  0.1.0 -     src/a.ts       1 "cannot read the version at HEAD"
case_ ignored-img  0.1.0 0.1.0 images/x.png     0 "extension untouched"
case_ harness     0.1.0 0.1.0 webview-ui/gesture-harness/h.mjs 0 "extension untouched"
case_ test-mjs    0.1.0 0.1.0 webview-ui/y.test.mjs 0 "extension untouched"
case_ webview-src 0.1.0 0.1.0 webview-ui/src/a.ts 1 "no changelog fragment"
case_ notes-no-bump 0.1.0 0.1.0 src/a.ts 0 "fragment, no bump" add
case_ changelog-line 0.1.0 0.1.0 src/a.ts 1 "no changelog fragment" log
case_ notes-deleted 0.1.0 0.1.0 src/a.ts 1 "no changelog fragment" del
case_ notes-blank   0.1.0 0.1.0 src/a.ts 1 "no changelog fragment" ws
case_ notes-readme  0.1.0 0.1.0 src/a.ts 1 "no changelog fragment" readme
case_ bump-unjoined 0.1.0 0.1.1 src/a.ts 1 "RELEASING.md): tools/vscode-iec/changes/new.md" left
case_ bump-joined   0.1.0 0.1.1 src/a.ts 0 "0.1.0 -> 0.1.1" joined
case_ rename-away   0.1.0 0.1.0 - 1 "changed: tools/vscode-iec/src/a.ts" mv
case_ no-base     0.1.0 0.1.0 src/a.ts       1 "no base commit"
case_ base-unreadable - 0.1.0 src/a.ts 1 "cannot read the version at HEAD^1"
exit $fail
