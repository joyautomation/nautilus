#!/usr/bin/env bash
# Table test for changelog-join.mjs; CI's changes job runs it. Each case runs
# the join in a scratch tree; the expected CHANGELOG is written out by hand and
# compared byte for byte.
set -u
script=$(cd "$(dirname "$0")" && pwd)/changelog-join.mjs
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
fail=0
die() { echo "FAIL $*"; fail=1; }
ext=tools/vscode-iec
# fresh <name>: a new tree with one released section in both packages
fresh() {
  mkdir -p "$tmp/$1/$ext/changes" "$tmp/$1/hmi/changes"; cd "$tmp/$1" || exit 1
  printf '# Changelog\n\nPreamble.\n\n## [0.1.1] - 2026-01-01\n\n### Fixed\n\n- old\n\n## [0.1.0] - 2025-12-01\n\n- older\n' >$ext/CHANGELOG.md
  printf '# Changelog\n\n## 0.1.0 — 2026-01-01 (patch)\n\n- old\n' >hmi/CHANGELOG.md
  echo format >$ext/changes/README.md; echo format >hmi/changes/README.md
}
# same <name> <file>: the file is exactly stdin
same() { diff <(cat) "$2" >"$tmp/diff" || die "$1: $2 differs: $(cat "$tmp/diff")"; }

fresh extension
# file name order within a kind (b written first), a two-kind fragment, a
# continuation line, a missing final newline, CRLF and stray blank lines
printf '### Fixed\n\n- from b\n' >$ext/changes/b.md
printf '\n### Added\n\n- **new** thing\n  over two lines\n\n\n### Fixed\n- from a' >$ext/changes/a.md
printf '### Changed\r\n\r\n- from c\r\n' >$ext/changes/c.md
node "$script" $ext '## [0.1.2] - 2026-02-03' >"$tmp/out" 2>&1 || die "extension: $(cat "$tmp/out")"
same extension $ext/CHANGELOG.md <<'WANT'
# Changelog

Preamble.

## [0.1.2] - 2026-02-03

### Changed

- from c

### Added

- **new** thing
  over two lines

### Fixed

- from a
- from b

## [0.1.1] - 2026-01-01

### Fixed

- old

## [0.1.0] - 2025-12-01

- older
WANT
[ "$(ls $ext/changes)" = README.md ] || die "extension: fragments left: $(ls $ext/changes)"

fresh hmi
printf '### Added\n\n- added\n' >hmi/changes/a.md
printf '### Fixed\n\n- fixed\n' >hmi/changes/b.md
node "$script" hmi '## 0.2.0 — 2026-02-03 (minor: additive)' >"$tmp/out" 2>&1 || die "hmi: $(cat "$tmp/out")"
same hmi hmi/CHANGELOG.md <<'WANT'
# Changelog

## 0.2.0 — 2026-02-03 (minor: additive)

### Fixed

- fixed

### Added

- added

## 0.1.0 — 2026-01-01 (patch)

- old
WANT

# refused <name> <want text> <heading> [fragment content] [fragment name]:
# exit 1, and neither the CHANGELOG nor the fragments touched
refused() {
  fresh "$1"
  printf '### Fixed\n\n- good\n' >$ext/changes/good.md
  [ -z "${4:-}" ] || printf '%b' "$4" >"$ext/changes/${5:-bad.md}"
  cp -r $ext "$tmp/$1.before"
  out=$(node "$script" $ext "$3" 2>&1); code=$?
  [ $code = 1 ] && printf '%s' "$out" | grep -qF -- "$2" || die "$1: want exit 1 with '$2', got $code: $out"
  diff -r "$tmp/$1.before" $ext >/dev/null || die "$1: the refused join wrote"
}
h='## [0.1.2] - 2026-02-03'
refused heading-shape 'is not like' '## 0.1.2 - 2026-02-03'
refused unknown-kind  'is not one of' "$h" '### Improved\n\n- x\n'
refused other-level   'is not one of' "$h" '### Fixed\n\n- x\n\n## Added\n\n- y\n'
refused stray-text    'text before the first' "$h" '- x\n'
refused empty         'empty' "$h" '\n\n'
refused no-entry      'has no entry' "$h" '### Fixed\n\n'
refused not-md        'not a .md file' "$h" '- x\n' note.txt
fresh unreleased
printf '### Fixed\n\n- good\n' >$ext/changes/good.md
printf '# Changelog\n\n## [Unreleased]\n\n- x\n' >$ext/CHANGELOG.md
out=$(node "$script" $ext "$h" 2>&1) && die "unreleased: joined"
printf '%s' "$out" | grep -qF 'still has an Unreleased' || die "unreleased: $out"
# the version already has a section, the newest or an older one
refused dup-newest 'already has a 0.1.1 section' '## [0.1.1] - 2026-02-03'
refused dup-older  'already has a 0.1.0 section' '## [0.1.0] - 2026-02-03'
fresh dup-hmi
printf '### Fixed\n\n- good\n' >hmi/changes/good.md
cp hmi/CHANGELOG.md "$tmp/dup-hmi.log"
out=$(node "$script" hmi '## 0.1.0 — 2026-02-03' 2>&1) && die "dup-hmi: joined"
printf '%s' "$out" | grep -qF 'already has a 0.1.0 section' || die "dup-hmi: $out"
cmp -s "$tmp/dup-hmi.log" hmi/CHANGELOG.md && [ -f hmi/changes/good.md ] || die "dup-hmi: the refused join wrote"
# 0.1.1 is a prefix of 0.1.10, which is a new version
fresh not-dup
printf '## [0.1.10] - 2026-01-02\n' >>$ext/CHANGELOG.md
printf '### Fixed\n\n- good\n' >$ext/changes/good.md
node "$script" $ext '## [0.1.2] - 2026-02-03' >"$tmp/out" 2>&1 || die "not-dup: $(cat "$tmp/out")"
sed -i 's/0\.1\.10/0.1.20/' $ext/CHANGELOG.md
printf '### Fixed\n\n- good\n' >$ext/changes/good.md
node "$script" $ext '## [0.1.3] - 2026-02-03' >"$tmp/out" 2>&1 || die "not-dup: $(cat "$tmp/out")"
printf '## [0.1.40] - 2026-01-02\n' >>$ext/CHANGELOG.md
printf '### Fixed\n\n- good\n' >$ext/changes/good.md
node "$script" $ext '## [0.1.4] - 2026-02-03' >"$tmp/out" 2>&1 || die "longer version taken for 0.1.4: $(cat "$tmp/out")"

fresh nothing
out=$(node "$script" $ext "$h" 2>&1) && die "nothing: joined"
printf '%s' "$out" | grep -qF 'nothing to release' || die "nothing: $out"

fresh check
node "$script" --check >"$tmp/out" 2>&1 || die "check of no fragments: $(cat "$tmp/out")"
echo '- x' >hmi/changes/bad.md
node "$script" --check >"$tmp/out" 2>&1 && die "check passed a bad hmi fragment"
rm hmi/changes/bad.md
printf '# Changelog\n\n## Unreleased\n\n- x\n' >hmi/CHANGELOG.md
out=$(node "$script" --check 2>&1) && die "check passed an Unreleased section"
printf '%s' "$out" | grep -qF 'hmi/CHANGELOG.md still has an Unreleased' || die "check: $out"
exit $fail
