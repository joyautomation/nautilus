#!/usr/bin/env bash
# The image tags a release tag publishes (#1581), one per line, as
# ghcr.io/<repo>:<tag>:
#
#   tags.sh <git tag> [<image repo, default ghcr.io/joyautomation/naut>]
#
#   v0.24.0       -> v0.24.0, 0.24, latest   (stable)
#   v0.24.0-rc1   -> v0.24.0-rc1             (a prerelease never moves
#                                             latest or the X.Y tag)
# Anything that is not vX.Y.Z or vX.Y.Z-<prerelease> is refused.
set -euo pipefail
tag=${1:?usage: tags.sh <git tag> [image repo]}
repo=${2:-ghcr.io/joyautomation/naut}
if [[ $tag =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
  printf '%s:%s\n%s:%s.%s\n%s:latest\n' "$repo" "$tag" "$repo" "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "$repo"
elif [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+-[0-9A-Za-z.-]+$ ]]; then
  printf '%s:%s\n' "$repo" "$tag"
else
  echo "tags.sh: $tag is not a release tag (vX.Y.Z or vX.Y.Z-<prerelease>)" >&2
  exit 1
fi
