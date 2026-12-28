#!/bin/bash
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
O=$HOME/factory-bench/checker-st; mkdir -p "$O"
go vet ./internal/state 2>&1 | head -30; [ "${PIPESTATUS[0]}" = 0 ] || exit 1
echo "vet ok"
go tool ginkgo --no-color ./internal/state > "$O/first.plain" 2>&1 &
go tool ginkgo --no-color --race ./internal/state > "$O/first.race" 2>&1 & wait
for f in plain race; do echo "$f: $(grep -h '^Ran [0-9]' "$O/first.$f") races $(grep -c 'DATA RACE' "$O/first.$f")"; grep -h '\[FAIL\]\|\[PANICKED\]' "$O/first.$f" | sort -u | head -12; done
grep -h -A14 '^  \[FAILED\]' "$O/first.plain" | head -80
bash internal/state/testdata/zz/breaks.sh
