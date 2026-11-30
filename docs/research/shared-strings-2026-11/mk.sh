#!/bin/bash
# usage: mk.sh workdir out-binary  (adds the MemStats hook, builds as rugaroo build does)
set -e
d=$1
cp "$(dirname "$0")/meas.go.txt" "$d/zz_meas.go"
grep -q 'defer rbMeas()' "$d/main.go" || sed -i '' 's/^func main() {$/func main() {\n\tdefer rbMeas()/' "$d/main.go"
(cd "$d" && GOWORK=off GOFLAGS= go build -trimpath -ldflags=-w -gcflags=-dwarf=false -o "$2" .)
