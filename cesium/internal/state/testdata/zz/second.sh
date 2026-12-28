#!/bin/bash
# The merged head: race three times, the two switch breaks and run-odd in focus, and the crash images per run key.
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
O=$HOME/factory-bench/checker-st2; mkdir -p "$O"; rm -f "$O"/*; Z=internal/state/testdata/zz; D=$PWD/internal/state; W=$(mktemp -d)
go vet ./internal/state 2>&1 | head -30; [ "${PIPESTATUS[0]}" = 0 ] || exit 1; echo "vet ok $(git rev-parse --short=11 HEAD)"
python3 -I $Z/overlay.py "$O/old.json" brk old; python3 -I $Z/overlay.py "$O/new.json" brk; python3 -I $Z/overlay.py "$O/iold.json" old img-old; python3 -I $Z/overlay.py "$O/inew.json" img-new
for s in old new iold inew; do go test -c -overlay "$O/$s.json" -o "$W/$s" ./internal/state > "$O/build.$s" 2>&1 || { echo "BUILD $s"; head -30 "$O/build.$s"; exit 1; }; done
go test -c -race -o "$W/race" ./internal/state || exit 1
cd "$D"
for r in 1 2 3; do timeout 600 "$W/race" -test.run='^TestState$' --ginkgo.no-color --ginkgo.seed=$((r*101)) > "$O/race.$r" 2>&1 & done; wait
for r in 1 2 3; do echo "race $r: $(grep -h '^Ran [0-9]' "$O/race.$r") races $(grep -c 'DATA RACE' "$O/race.$r") $(grep -h '\[FAIL\]' "$O/race.$r" | sort -u | head -5)"; done
F='open segment'
for i in switch-first-only switch-last-only; do for s in old new; do n=0; for r in $(seq 20); do BREAK=$i "$W/$s" -test.run='^TestState$' --ginkgo.no-color --ginkgo.seed=$r --ginkgo.focus="$F" > "$O/f" 2>&1 || n=$((n+1)); grep -h '\[FAIL\]' "$O/f" >> "$O/red.$i.$s"; done; echo "$i $s red $n of 20 ($(grep -h '^Ran [0-9]' "$O/f"))"; sort "$O/red.$i.$s" | uniq -c; done; done
for s in old new; do BREAK=run-odd timeout 60 "$W/$s" -test.run='^TestState$' --ginkgo.no-color --ginkgo.focus-file='/(dead_test|run_publish_check_test)\.go$' > "$O/odd.$s" 2>&1; echo "run-odd $s: $(grep -h '^Ran [0-9]' "$O/odd.$s")"; grep -h '\[\(FAIL\|TIMEDOUT\|INTERRUPTED\)\]' "$O/odd.$s" | sort -u | head -5; done
for s in old new; do ZZ_IMG="$O/img.$s" "$W/i$s" -test.run='^TestState$' --ginkgo.no-color --ginkgo.focus-file='/(bury|limit_crash)_check_test\.go$' > "$O/i.$s" 2>&1; echo "images $s: $(grep -h '^Ran [0-9]' "$O/i.$s") keys $(wc -l < "$O/img.$s") images $(awk '{n+=$3} END {print n}' "$O/img.$s")"; sort -o "$O/img.$s" "$O/img.$s"; done
echo "difference old|new of images per run key:"; diff "$O/img.old" "$O/img.new" | head -20; echo "end"
rm -r "$W"
