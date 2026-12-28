#!/bin/bash
# Vet, the comparison with the repair of main, then each break.
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
O=$HOME/factory-bench/checker-p9; mkdir -p "$O"; rm -f "$O"/*; Z=testdata/zz; D=$PWD; W=$(mktemp -d)
FILES='/(repair_test|repair_salvage_test|repair_two_parts_check_test|repair_touch_check_test|part_unread_test|recovery_test|recovery_missing_log_test|recovery_window_test|open_log_check_test|frame_reread_check_test|bad_read_test|restart_fault_test|restart_head_check_test|header_full_check_test|full_log_test|log_size_check_test|reopen_plain_mark_test|reopen_pending_test|reopen_repair_test|identity_test|undo_higher_check_test|undo_keep_check_test|pointer_log_recovery_break_test|part_failed_switch_check_test|ambiguous_tail_check_test|switch_drop_check_test|tail_repair_test)\.go$'
python3 -I $Z/overlay.py "$O/twin.json" twin; python3 -I $Z/overlay.py "$O/brk.json" brk
go vet . ./internal/recovery ./internal/store ./internal/upgrade 2>&1 | head -30; [ "${PIPESTATUS[0]}" = 0 ] || exit 1; echo "vet ok"
mkdir -p internal/recoveryold; bad=
for s in twin brk; do go test -c -vet=off -overlay "$O/$s.json" -o "$W/$s" . > "$O/build.$s" 2>&1 || { echo "BUILD $s"; head -30 "$O/build.$s"; bad=1; }; done; [ -n "$bad" ] && exit 1
go test -c -race -o "$W/race" . > "$O/build.race" 2>&1 || { echo "BUILD race"; exit 1; }
cat > "$W/one.sh" <<'X'
#!/bin/bash
# one.sh break fast|slow
cd "$D"; f="$O/b-$1.$2"; a=(--ginkgo.skip-file=zz_none); [ -s "$O/slow" ] && a=(--ginkgo.skip="$(cat "$O/slow")")
[ "$2" = slow ] && { [ -s "$O/b-$1.fast.red" ] || ! grep -q '^Ran [0-9]' "$O/b-$1.fast" ; } && exit 0
[ "$2" = slow ] && { [ -s "$O/slow" ] || exit 0; a=(--ginkgo.focus="$(cat "$O/slow")"); }
BREAK="$1" timeout 300 "$W/brk" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.v --ginkgo.seed=7 --ginkgo.focus-file="$FILES" "${a[@]}" > "$f" 2>&1; e=$?
grep -h '^  *\[\(FAIL\|PANICKED!*\|TIMEDOUT\)\]' "$f" | sed 's/^ *//' | sort -u > "$f.red"; echo "$e" > "$f.exit"
tail -c 2000000 "$f" > "$f.t" && mv "$f.t" "$f"
X
export D W O FILES
ZZ_COUNT="$O/count" timeout 900 "$W/twin" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.focus-file='/(repair_test)\.go$' > "$O/twin" 2>&1 &
timeout 1500 "$W/race" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.focus-file="$FILES" > "$O/race" 2>&1 & wait
for f in twin race; do echo "$f: $(grep -h '^Ran [0-9]' "$O/$f") races $(grep -c 'DATA RACE' "$O/$f")"; grep -h '\[FAIL\]\|\[PANICKED\]' "$O/$f" | sort -u | head -15; done
echo "compared:"; sort "$O/count" | uniq -c; grep -h -A12 'TWIN' "$O/twin" | head -60
(cd "$D" && BREAK=none timeout 900 "$W/brk" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.seed=7 --ginkgo.focus-file="$FILES" --ginkgo.json-report="$O/none.json" > "$O/none" 2>&1); grep -h '^Ran [0-9]' "$O/none"
python3 -I $Z/slow.py "$O/none.json" "$O/slow"
for k in fast slow; do sed "s/$/ $k/" $Z/ids | xargs -P 6 -L 1 bash "$W/one.sh"; done
for i in $(cat $Z/ids); do r=""; for k in fast slow; do f="$O/b-$i.$k"; [ -f "$f" ] || continue; if grep -q '^Ran [0-9]' "$f"; then n=$(wc -l < "$f.red" | tr -d ' '); else n="died($(cat "$f.exit"))"; fi; r="$r $k=$n $(head -1 "$f.red" | cut -c1-130)"; done; echo "$i$r"; done
rm -r "$W"
