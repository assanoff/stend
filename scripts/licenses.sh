#!/bin/sh
# Copies the licenses and notices of Go and of the modules in a binary into a
# directory, by module: they ask to go with the binary. A module without one is
# an error. Run it in the root of the repository, whose go.mod built the binary.
#
# Usage: scripts/licenses.sh BINARY DIR
set -eu

bin=$1
out=$2

mkdir -p "$out/go"
cp "$(go env GOROOT)/LICENSE" "$out/go/"
for mod in $(go version -m "$bin" | awk '$1 == "dep" {print $2}'); do
    dir=$(go list -m -f '{{.Dir}}' "$mod")
    files=$(cd "$dir" && find . -type f ! -path '*/testdata/*' ! -name '*.go' \
        \( -iname 'licen[cs]e*' -o -iname 'notice*' -o -iname 'copying*' -o -iname 'patents*' \))
    [ -n "$files" ] || { echo "no license in $mod" >&2; exit 1; }
    for f in $files; do
        mkdir -p "$out/$mod/$(dirname "$f")"
        cp "$dir/$f" "$out/$mod/$f"
    done
done
