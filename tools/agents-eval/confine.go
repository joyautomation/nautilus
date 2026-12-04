package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// confinedRootMark is replaced, in the script installConfined writes, by
// the trial's project, shell-quoted. The root is baked in, never read from
// the environment: `X=/ rm …` or an export would otherwise move it.
const confinedRootMark = "@ROOT@"

// confinedScript is rm and mv for the agent, confined to its project. The
// agent needs to delete and move files (without them, its probes and the
// scaffold's program.st stay behind and fail naut check), but the agent
// runs on a developer's machine with no sandbox, so a plain `Bash(rm:*)`
// rule would let it delete anything the user can.
//
// The harness writes this script as rm and mv, one pair per trial with the
// project baked in, into a directory first on the agent's PATH and outside
// anything its file tools reach, and allows `Bash(rm:*)` and `Bash(mv:*)`; the permission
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
root=` + confinedRootMark + `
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

// installConfined writes rm and mv confined to project into bin. bin must
// lie outside the project (and the project outside bin), symlinks
// resolved: the agent may write anywhere in its project, and an rm it
// could overwrite would confine nothing.
func installConfined(bin, project string) error {
	realBin, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return err
	}
	realProject, err := filepath.EvalSymlinks(project)
	if err != nil {
		return err
	}
	if within(realBin, realProject) || within(realProject, realBin) {
		return fmt.Errorf("the confined rm's directory %s and the project %s must not contain each other", realBin, realProject)
	}
	script := strings.Replace(confinedScript, confinedRootMark, shellQuote(realProject), 1)
	for _, name := range []string{"rm", "mv"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// shellQuote quotes s for a POSIX shell: single quotes, with each single
// quote inside closed, escaped and reopened.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
