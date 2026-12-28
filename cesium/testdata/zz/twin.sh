#!/bin/bash
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
O=$HOME/factory-bench/checker-p9b; mkdir -p "$O"; rm -f "$O"/*; W=$(mktemp -d); mkdir -p internal/recoveryold
python3 -I testdata/zz/overlay.py "$O/twin.json" twin
go test -c -vet=off -overlay "$O/twin.json" -o "$W/twin" . || exit 1
ZZ_COUNT="$O/count" timeout 1200 "$W/twin" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.focus-file='/(repair_test)\.go$' > "$O/twin" 2>&1
grep '^Ran [0-9]' "$O/twin"; sort "$O/count" | uniq -c; grep -v SSSSS "$O/twin" | grep -A12 '^• \[FAILED\]' | grep -v '^$' | cut -c1-250 | head -60; rm -r "$W"
