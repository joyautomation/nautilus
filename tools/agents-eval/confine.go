package main

import (
	"os"
	"path/filepath"
)

// confinedRoot is the environment variable that tells the confined rm and
// mv which directory they may touch: the trial's project.
const confinedRoot = "AGENTS_EVAL_ROOT"

// confinedScript is rm and mv for the agent, confined to its project. The
// agent needs to delete and move files (without them, its probes and the
// scaffold's program.st stay behind and fail naut check), but the agent
// runs on a developer's machine with no sandbox, so a plain `Bash(rm:*)`
// rule would let it delete anything the user can.
//
// The harness writes this script as rm and mv into the directory first on
// the agent's PATH and allows `Bash(rm:*)` and `Bash(mv:*)`; the permission
// rules match the command name, so `/bin/rm`, `\rm` or `command rm` stay
// refused and the agent can only reach these. Every operand is resolved
// with `realpath -m` (every symlink, the last component included) and so is
// its parent directory; both must be inside the root, and neither the root
// itself nor anything above it may be named. Only a short list of flags
// passes, so nothing like `-t <dir>` can carry a path past the check.
// Anything refused exits 1 with the reason and touches nothing.
const confinedScript = `#!/bin/sh
set -u
op=$(basename "$0")
die() { echo "$op: refused: $*" >&2; exit 1; }
case $op in
rm) flags=' -r -R -f -rf -fr -Rf -fR -v -d --recursive --force --verbose --dir ' ;;
mv) flags=' -f -n -v -T --force --no-clobber --verbose --no-target-directory ' ;;
*) die "unknown command" ;;
esac
real=
for d in /bin /usr/bin; do
	if [ -x "$d/$op" ]; then real=$d/$op; break; fi
done
[ -n "$real" ] || die "no system $op"
root=${` + confinedRoot + `:-}
[ -n "$root" ] || die "no project root set"
root=$(realpath -e -- "$root" 2>/dev/null) || die "the project root does not resolve"
inside() {
	case $1 in
	"$root"/*) return 0 ;;
	esac
	return 1
}
n=0
end=0
for a in "$@"; do
	if [ $end = 0 ] && [ "$a" = -- ]; then end=1; continue; fi
	if [ $end = 0 ]; then
		case $a in
		-?*)
			case $flags in
			*" $a "*) continue ;;
			esac
			die "flag $a is not allowed (allowed:$flags)"
			;;
		esac
	fi
	[ -n "$a" ] || die "an empty path"
	full=$(realpath -m -- "$a" 2>/dev/null) || die "$a does not resolve"
	parent=$(realpath -m -- "$(dirname -- "$a")" 2>/dev/null) || die "$a does not resolve"
	if ! inside "$full" || { [ "$parent" != "$root" ] && ! inside "$parent"; }; then
		die "$a is outside the project"
	fi
	n=$((n + 1))
done
[ $n -gt 0 ] || die "no path given"
exec "$real" "$@"
`

// installConfined writes the confined rm and mv into bin.
func installConfined(bin string) error {
	for _, name := range []string{"rm", "mv"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(confinedScript), 0o755); err != nil {
			return err
		}
	}
	return nil
}
