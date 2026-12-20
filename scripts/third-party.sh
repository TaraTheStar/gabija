#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Prints the licence of everything the binary is made of: the Go modules it
# links and Go itself. They are read off the build and not kept as a list, so
# none is missed when one is added.
set -eu
cd "$(dirname "$0")/.."

# What a box runs, whatever machine this is: some modules are linked on one
# system only.
export GOOS=linux GOARCH=amd64

# entry NAME DIRECTORY: every licence file of one component. One with none is
# an error, so that it is looked at before anything is handed out.
entry() {
  found=
  for f in "$2"/*; do
    case $(basename "$f" | tr '[:upper:]' '[:lower:]') in
      license* | licence* | copying* | notice* | patents*) ;;
      *) continue ;;
    esac
    [ -f "$f" ] || continue
    printf '\n%s\n%s (%s)\n%s\n\n' "$line" "$1" "$(basename "$f")" "$line"
    cat "$f"
    found=1
  done
  [ -n "$found" ] || { echo "$1 has no licence file" >&2; exit 1; }
}
line=$(printf '%080d' 0 | tr 0 =)

echo "What gabija is built from, and the licence of each part."

# Go's own licence comes from the Go that builds, and from nowhere else:
# fetching it would put a text in the list that came with nothing the binary
# is made of. A distribution may keep it away from Go's root, in the
# package's own notes.
goroot=$(go env GOROOT)
goversion=$(go env GOVERSION)
packaged=/usr/share/doc/golang-$(echo "$goversion" | sed 's/^go\([0-9]*\.[0-9]*\).*/\1/')-go/copyright
if [ -f "$goroot/LICENSE" ]; then
  entry "Go $goversion" "$goroot"
elif [ -f "$packaged" ]; then
  printf '\n%s\n%s (%s)\n%s\n\n' "$line" "Go $goversion" "$packaged" "$line"
  cat "$packaged"
else
  echo "Go's licence is in neither $goroot/LICENSE nor $packaged." >&2
  echo "Build with a Go that carries its licence, such as the one from go.dev." >&2
  exit 1
fi
modules=$(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/gabija | LC_ALL=C sort -u)
echo "$modules" | while read -r path version dir; do entry "$path $version" "$dir"; done
