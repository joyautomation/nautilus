#!/usr/bin/env bash
# Smoke test for the runtime image (#1581): boots <image> for <platform> with
# the minimal template's project mounted at /project, reads the tag API and
# asserts a tag's value. Under QEMU for the foreign arch, so a wrong binary
# for the arch (or a broken entrypoint) fails here, not in a customer's hands.
#
#   smoke.sh <image> <platform, e.g. linux/arm64> <project dir>
#
# The project dir is a `naut new --template minimal` project; it is mounted
# writable and the container runs as the caller's uid, as the docs say to.
set -euo pipefail
image=${1:?usage: smoke.sh <image> <platform> <project dir>}
platform=${2:?}
proj=${3:?}
want_arch=${platform#linux/}
got_arch=$(docker image inspect --format '{{.Architecture}}' "$image")
[ "$got_arch" = "$want_arch" ] || { echo "smoke: $image is $got_arch, want $want_arch" >&2; exit 1; }
name=naut-smoke-$$
cleanup() { docker logs "$name" 2>&1 | tail -20 || true; docker rm -f "$name" >/dev/null 2>&1 || true; }
trap cleanup EXIT
port=$((20000 + RANDOM % 10000))
docker run -d --name "$name" --platform "$platform" --user "$(id -u):$(id -g)" \
  -p "127.0.0.1:$port:8080" -v "$proj:/project" "$image" >/dev/null
# QEMU is slow to start: give the controller up to 120 s.
out='{}'
for _ in $(seq 1 120); do
  if out=$(curl -fsS "http://127.0.0.1:$port/api/state" 2>/dev/null) && [ "$(jq -r '.scans' <<<"$out")" -gt 0 ]; then break; fi
  [ "$(docker inspect -f '{{.State.Running}}' "$name")" = true ] || { echo "smoke: the container exited" >&2; exit 1; }
  sleep 1
done
[ "$(jq -r '.scans // 0' <<<"$out")" -gt 0 ] || { echo "smoke: the tag API never showed a scan ($out)" >&2; exit 1; }
# the minimal template's Setpoint starts at 50 and the program copies it to Actuator
got=$(jq -r '.tags.Actuator' <<<"$out")
[ "$got" = 50 ] || { echo "smoke: Actuator = $got, want 50 ($out)" >&2; exit 1; }
echo "smoke: $image ($platform) served the tag API; Actuator = $got"
trap - EXIT; docker rm -f "$name" >/dev/null
