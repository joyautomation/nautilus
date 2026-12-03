#!/usr/bin/env bash
# The packages one shard of the race job (ci.yml, go-race) tests. Together the
# shards hold every package that `go test ./...` has, minus the ones the race
# job never runs (EXCLUDED, below), each in exactly one shard: a new package
# lands in "rest", so nothing is ever left out.
#
#   race-shard.sh sim     quorum/sim alone: it is CPU-bound under -race and hit
#                         the 10 min package timeout beside project + hmibuild
#   race-shard.sh heavy   the two other packages that take minutes under -race
#   race-shard.sh rest    every other package
#   race-shard.sh node    quorum/node, alone on its own runner (#1120)
#   race-shard.sh check   exit 1 if a package is in two shards or none (the
#                         changes job runs race-shard.test.sh around this)
#
# Needs the Go toolchain (go list).
set -euo pipefail
mod=github.com/joyautomation/nautilus
SIM="quorum/sim"
HEAVY="internal/project internal/hmibuild"
# Never in the race job: opcua, opcua/server and cmd/naut have their own jobs.
EXCLUDED="opcua opcua/server cmd/naut"
NODE="quorum/node"
pkgs() { go list ./...; }
in_list() { local p=${1#"$mod"/}; shift; for x in "$@"; do [ "$p" = "$x" ] && return 0; done; return 1; }
case ${1:-} in
sim) echo "$mod/$SIM" ;;
heavy) for p in $HEAVY; do echo "$mod/$p"; done ;;
node) echo "$mod/$NODE" ;;
rest) pkgs | while read -r p; do
        in_list "$p" $SIM $HEAVY $EXCLUDED $NODE || echo "$p"
      done ;;
check)
  all=$(pkgs | sort)
  seen=$( { "$0" sim; "$0" heavy; "$0" rest; "$0" node; } | sort)
  dup=$(echo "$seen" | uniq -d)
  [ -z "$dup" ] || { echo "in two shards: $dup"; exit 1; }
  missing=$(comm -23 <(echo "$all") <(echo "$seen") | while read -r p; do in_list "$p" $EXCLUDED || echo "$p"; done)
  [ -z "$missing" ] || { echo "in no shard: $missing"; exit 1; }
  extra=$(comm -13 <(echo "$all") <(echo "$seen"))
  [ -z "$extra" ] || { echo "not a package: $extra"; exit 1; }
  echo "race shards: ok" ;;
*) echo "usage: race-shard.sh sim|heavy|rest|node|check" >&2; exit 2 ;;
esac
