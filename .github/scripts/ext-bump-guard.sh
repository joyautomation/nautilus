#!/usr/bin/env bash
# A shipping extension change needs a version bump OR a line added to
# tools/vscode-iec/CHANGELOG.md (RELEASING.md: PRs usually add notes under
# [Unreleased]; a release PR bumps). Only neither fails (ci.yml, version-sync).
# Compares HEAD with its first parent (a PR's merge commit: HEAD^1 is the
# base; the checkout needs fetch-depth: 2). BASE overrides the base ref.
# Fails closed: a git error, a missing base or an unreadable version is an
# error. Passes only when nothing shipping changed, the version went up, or
# the CHANGELOG gained a line.
set -u
dir=tools/vscode-iec
base=${BASE:-HEAD^1}
die() { echo "::error::ext-bump-guard: $*"; exit 1; }
git rev-parse --verify --quiet "$base^{commit}" >/dev/null ||
  die "no base commit ($base): the checkout must be fetch-depth: 2"
# Files that never reach the Marketplace package need no bump: the changelog,
# tests and the gesture harness, dotfiles, and every file .vscodeignore names
# outright (no glob). Globs there (src/**, webview-ui/**) do count: they
# compile into out/ and media/dist.
lit=$(grep -vE '^(#|$)|[*?]' "$dir/.vscodeignore" | sed 's/[.[\^$+(){}|]/\\&/g' | paste -sd'|') || die "cannot read $dir/.vscodeignore"
[ -n "$lit" ] || die "$dir/.vscodeignore names no file outright"
changed=$(git diff --no-renames --name-only "$base" HEAD -- "$dir") || die "git diff against $base failed"
changed=$(printf '%s\n' "$changed" | grep -vE "^$dir/(CHANGELOG\.md|\.vscode/|\.gitignore|webview-ui/\.gitignore|webview-ui/gesture-harness/|src/e2e/|$lit\$)|\.test\.(ts|mjs)\$" | grep -v '^$' || true)
[ -n "$changed" ] || { echo "extension untouched"; exit 0; }
ver() { node -p "const v=JSON.parse(require('fs').readFileSync(0)).version; if(!/^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?\$/.test(v)) throw new Error('bad version '+v); v"; }
now=$(git show "HEAD:$dir/package.json" | ver) || die "cannot read the version at HEAD"
was=$(git show "$base:$dir/package.json" | ver) || die "cannot read the version at $base"
echo "extension version $was -> $now"
if [ "$was" = "$now" ]; then
  added=$(git diff -U0 "$base" HEAD -- "$dir/CHANGELOG.md") || die "git diff of the CHANGELOG failed"
  if printf '%s\n' "$added" | grep -qE '^\+[[:space:]]*[^+[:space:]]'; then echo "CHANGELOG entry, no bump: ok"; exit 0; fi
  echo "::error::$dir changed (still version $now) with no line added to $dir/CHANGELOG.md."
  echo "::error::Add what an extension user would notice under '## [Unreleased]' (or bump the version, for an urgent fix)."
  echo "$changed" | sed 's/^/  changed: /'
  exit 1
fi
if [ "$(printf '%s\n%s\n' "$was" "$now" | sort -V | tail -1)" != "$now" ]; then
  die "the version went DOWN ($was -> $now)"
fi
