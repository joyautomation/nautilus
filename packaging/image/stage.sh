#!/usr/bin/env bash
# Lays the release archives out as the image's build context (#1581):
#
#   stage.sh <dir with nautilus_*_linux_{amd64,arm64}.tar.gz> <context dir>
#
# The release job downloads the GitHub Release's own archives; CI's render
# check passes a GoReleaser snapshot's dist/. Same archives, same layout, so
# the image is built from what the release ships and nothing else. Fails when
# an archive is missing or holds no `naut`.
set -euo pipefail
src=${1:?usage: stage.sh <archive dir> <context dir>}
ctx=${2:?usage: stage.sh <archive dir> <context dir>}
for arch in amd64 arm64; do
  shopt -s nullglob
  tars=("$src"/nautilus_*_linux_"$arch".tar.gz)
  shopt -u nullglob
  [ "${#tars[@]}" -eq 1 ] || { echo "stage.sh: want exactly one linux_$arch archive in $src, found ${#tars[@]}" >&2; exit 1; }
  mkdir -p "$ctx/linux/$arch"
  tar -xzf "${tars[0]}" -C "$ctx/linux/$arch" naut
  [ -x "$ctx/linux/$arch/naut" ] || { echo "stage.sh: ${tars[0]} holds no executable naut" >&2; exit 1; }
done
cp "$(dirname "$0")/Dockerfile" "$ctx/Dockerfile"
