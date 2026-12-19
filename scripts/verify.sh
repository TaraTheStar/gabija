#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Builds a published release again from its source and checks that the result
# is the same file, byte for byte. The commit and the Go it was built with are
# read out of the published binary.
#
#   scripts/verify.sh gabija_v1.2.3_linux_amd64.tar.gz
#
# Needs git, Go 1.21 or later (which fetches the Go the release was built
# with), and network access for that and for the modules.
set -eu

[ $# -eq 1 ] || { echo "usage: $0 ARCHIVE" >&2; exit 1; }
archive=$(realpath "$1")
repo=$(cd "$(dirname "$0")/.." && pwd)
base=$(basename "$archive" .tar.gz)
version=${base#gabija_}
version=${version%_linux_amd64}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

mkdir "$work/published"
tar -xzf "$archive" -C "$work/published"
bin="$work/published/$base/gabija"
toolchain=$(go version "$bin" | awk '{print $2}')
revision=$(go version -m "$bin" | awk '$2 ~ /^vcs\.revision=/ { sub(/^vcs\.revision=/, "", $2); print $2 }')
[ -n "$revision" ] || { echo "$bin records no commit to build from" >&2; exit 1; }
echo "gabija $version: commit $revision, $toolchain"

git clone --quiet --no-checkout "$repo" "$work/src"
git -C "$work/src" checkout --quiet "$revision"
(cd "$work/src" && GOTOOLCHAIN=$toolchain ./scripts/package.sh "$version") >/dev/null

rebuilt="$work/src/dist/$base.tar.gz"
if cmp -s "$archive" "$rebuilt"; then
  echo "same: $(sha256sum "$archive" | cut -d' ' -f1)"
  exit 0
fi

echo "DIFFERENT: the rebuilt archive is not the published one." >&2
mkdir "$work/rebuilt"
tar -xzf "$rebuilt" -C "$work/rebuilt"
diff -rq "$work/published" "$work/rebuilt" >&2 || true
# Go fetches the release's Go only when the installed one is another version,
# and a distribution's Go keeps its licence in a file of its own, which
# THIRD-PARTY.txt then quotes.
echo "If only THIRD-PARTY.txt differs, see its Go licence section: a" >&2
echo "distribution's Go of the same version quotes a different file." >&2
exit 1
