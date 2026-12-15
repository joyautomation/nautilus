#!/usr/bin/env bash
# Run the whole cmd/naut package locally the way CI does: as parallel jobs,
# not one serial process (serial it is ~20 min; each CI job is under 10).
#
#   .github/scripts/naut-local.sh [SHARDS]   (default 4 rig shards; env NAUT_LOCAL_SHARDS)
#
# Jobs, all at once: the main part (everything but the rig list and the
# cross-build test), SHARDS shards of the rig list (naut-rig.sh), and the
# cross-build test. Every test runs in exactly one job, so coverage equals
# `go test ./cmd/naut`; the script checks that (each test in `-list` ran in
# exactly one job, no job ran zero tests) and fails otherwise. The shard list
# and the quarantine come from naut-rig.sh and flaky.sh, the same as CI. The
# jobs run under nice (the pair tests are timing-sensitive and mira1 is
# shared); if a test fails only here, lower SHARDS. Output of each job goes to $OUT (default
# $TMPDIR/naut-local); exit status is non-zero if any job failed.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
cd "$here/../.."
shards=${1:-${NAUT_LOCAL_SHARDS:-4}}
OUT=${OUT:-${TMPDIR:-/tmp}/naut-local}
mkdir -p "$OUT"
rm -f "$OUT"/*.log "$OUT"/*.rc
bin="$OUT/naut.test"
go test -c -o "$bin" ./cmd/naut || exit 1
rig=$(.github/scripts/naut-rig.sh regex) || exit 1
[ -n "$rig" ] || { echo "naut-local: naut-rig.sh gave no regex" >&2; exit 1; }
flaky=$(.github/scripts/flaky.sh skip)
cross='^TestReleaseTargetsBuildWithoutCgo$'
# The test binary reads fixtures relative to the package directory.
run() { # name, args...
  local n=$1; shift
  ( cd cmd/naut && nice -n 10 "$bin" -test.v -test.count=1 -test.timeout 20m "$@" >"$OUT/$n.log" 2>&1; echo $? >"$OUT/$n.rc" ) &
}
run main -test.skip "$cross|$rig|$flaky"
run crossbuild -test.run "$cross"
for i in $(seq 1 "$shards"); do
  run "rig$i" -test.run "$(.github/scripts/naut-rig.sh regex "$i" "$shards")" -test.skip "$flaky"
done
wait
rc=0
for f in "$OUT"/*.rc; do
  n=$(basename "$f" .rc)
  if [ "$(cat "$f")" = 0 ]; then echo "ok   $n"; else echo "FAIL $n ($OUT/$n.log)"; rc=1; fi
done
# Failing tests, by name.
grep -h -E '^--- FAIL: ' "$OUT"/*.log | sort -u | sed 's/^/  /'
# Coverage: every listed test ran in exactly one job (quarantined ones in none).
"$bin" -test.list '^Test' | sort >"$OUT/listed.txt"
for f in "$OUT"/*.log; do
  n=$(basename "$f" .log)
  grep -h -E '^=== RUN   Test[A-Za-z0-9_]+$' "$f" | awk '{print $3}' | sort -u >"$OUT/$n.ran"
  [ -s "$OUT/$n.ran" ] || { echo "naut-local: job $n ran no tests"; rc=1; }
done
cat "$OUT"/*.ran | sort >"$OUT/ran-all.txt"
dup=$(uniq -d "$OUT/ran-all.txt")
[ -z "$dup" ] || { echo "naut-local: ran in more than one job:"; echo "$dup" | sed 's/^/  /'; rc=1; }
.github/scripts/flaky.sh names 2>/dev/null | sed 's/ *|.*//' | sort -u >"$OUT/quarantined.txt" || true
missing=$(comm -23 "$OUT/listed.txt" <(sort -u "$OUT/ran-all.txt" "$OUT/quarantined.txt"))
[ -z "$missing" ] || { echo "naut-local: listed but ran in no job:"; echo "$missing" | sed 's/^/  /'; rc=1; }
[ $rc = 0 ] && echo "naut-local: $(wc -l <"$OUT/listed.txt") listed tests, all ran once"
exit $rc
