#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Builds the release archive into dist/: what a tag publishes, and what
# scripts/verify.sh builds again to compare with one. Nothing in the archive
# comes from the machine, so one commit and one Go give the same file.
#
#   scripts/package.sh VERSION
set -eu
cd "$(dirname "$0")/.."

[ $# -eq 1 ] || { echo "usage: $0 VERSION" >&2; exit 1; }
version=$1
name="gabija_${version}_linux_amd64"

# Go's defaults, whatever 'go env -w' has set on this machine.
export GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0 GOFLAGS='' GOEXPERIMENT=''

[ -z "$(git status --porcelain)" ] ||
  echo "warning: the tree has changes; the binary records that, and no one can build it again" >&2

rm -rf "dist/${name}" "dist/${name}.tar.gz"
mkdir -p "dist/${name}"
go build -trimpath -ldflags "-s -w -X main.version=${version}" -o "dist/${name}/gabija" ./cmd/gabija
./scripts/third-party.sh > "dist/${name}/THIRD-PARTY.txt"
cp -r LICENSE NOTICE README.md local.example "dist/${name}/"

# Left to itself, tar records when the build ran, who ran it, their umask, and
# the order this filesystem lists a directory in; gzip records the time. Each
# is replaced by something the commit decides.
cd dist
tar --sort=name --format=gnu --mtime="@$(git log -1 --format=%ct)" \
  --owner=0 --group=0 --numeric-owner --mode=go-w,a+rX \
  -cf - "${name}" | gzip -n > "${name}.tar.gz"
echo "dist/${name}.tar.gz"
