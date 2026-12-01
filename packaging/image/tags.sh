#!/usr/bin/env bash
# The image tags a release tag publishes (#1581), one per line, as
# ghcr.io/<repo>:<tag>:
#
#   tags.sh <git tag> [<image repo, default ghcr.io/joyautomation/naut>]
#
#   v0.24.0       -> v0.24.0, 0.24, latest   (a stable tag)
#   v0.24.0-rc1   -> v0.24.0-rc1             (a prerelease never moves latest
#                                             or the X.Y tag)
# Anything that is not vX.Y.Z or vX.Y.Z-<prerelease> is refused.
#
# Patches are cut from release branches, so a stable tag is not always the
# newest: `latest` moves only when this tag is the highest stable vX.Y.Z of
# the repo's release tags, and X.Y only when it is the highest patch of its
# own X.Y. v0.23.2 cut after v0.24.0 therefore pushes v0.23.2 and 0.23, and
# leaves latest on 0.24.x. The release tags come from RELEASE_TAGS (one per
# line; the test's fixture) or, by default, `git tag -l 'v[0-9]*'`: the
# caller must have fetched them all (fetch-depth: 0).
set -euo pipefail
tag=${1:?usage: tags.sh <git tag> [image repo]}
repo=${2:-ghcr.io/joyautomation/naut}
if [[ $tag =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
  minor=${BASH_REMATCH[1]}.${BASH_REMATCH[2]}
  all=${RELEASE_TAGS-$(git tag -l 'v[0-9]*')}
  # stable tags only, this one included whether or not it is listed
  stable=$(printf '%s\n%s\n' "$all" "$tag" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -uV)
  printf '%s:%s\n' "$repo" "$tag"
  [ "$(printf '%s\n' "$stable" | grep -E "^v${minor//./\\.}\\." | tail -1)" = "$tag" ] && printf '%s:%s\n' "$repo" "$minor"
  [ "$(printf '%s\n' "$stable" | tail -1)" = "$tag" ] && printf '%s:latest\n' "$repo"
  exit 0
elif [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+-[0-9A-Za-z.-]+$ ]]; then
  printf '%s:%s\n' "$repo" "$tag"
else
  echo "tags.sh: $tag is not a release tag (vX.Y.Z or vX.Y.Z-<prerelease>)" >&2
  exit 1
fi
