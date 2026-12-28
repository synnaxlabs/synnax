#!/bin/bash
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
O=$HOME/factory-bench/checker-st; mkdir -p "$O"; Z=internal/state/testdata/zz; D=$PWD/internal/state
rm -f "$O"/b-*; W=$(mktemp -d)
python3 -I $Z/overlay.py "$O/old.json" brk old; python3 -I $Z/overlay.py "$O/new.json" brk
for s in old new; do go test -c -overlay "$O/$s.json" -o "$W/$s" ./internal/state > "$O/b-build.$s" 2>&1 || { echo "BUILD $s"; head -30 "$O/b-build.$s"; exit 1; }; done
cat > "$W/one.sh" <<'X'
#!/bin/bash
# one.sh side break [focus file]
f="b-$2.$1"; a=(); [ -n "$3" ] && { f="b-focus-$2.$1"; a=(--ginkgo.focus-file="$3"); }
cd "$D" && BREAK="$2" timeout 150 "$W/$1" -test.run='^TestState$' --ginkgo.no-color --ginkgo.v --ginkgo.seed=7 "${a[@]}" > "$O/$f" 2>&1; e=$?
grep -h '^  *\[\(FAIL\|PANICKED!*\|TIMEDOUT\)\]' "$O/$f" | sed 's/^ *//' | sort -u > "$O/$f.red"; echo "$e" > "$O/$f.exit"
X
export D W O
{ for i in none $(cat $Z/ids); do echo "old $i"; echo "new $i"; done
for s in old new; do echo "$s id-no-park limit_crash_check_test"; echo "$s restart-no-bury bury_check_test"; echo "$s refused-limits reserve_check_test"; echo "$s remove-keeps-clocks key_clocks_check_test"; echo "$s dead-nil-hook key_clocks_check_test"; done; } | xargs -P 6 -L 1 bash "$W/one.sh"
n() { local f="$O/b-$1"; if grep -q '^Ran [0-9]' "$f"; then wc -l < "$f.red" | tr -d ' '; else echo "died($(cat "$f.exit"))"; fi; }
echo "none: $(grep -h '^Ran' "$O/b-none.old" | grep -v Seed) | $(grep -h '^Ran' "$O/b-none.new" | grep -v Seed)"
for i in $(cat $Z/ids); do echo "$i $(n "$i.old") | $(n "$i.new")"; done
for i in id-no-park restart-no-bury refused-limits remove-keeps-clocks dead-nil-hook; do echo "focus $i $(n "focus-$i.old") | $(n "focus-$i.new") $(grep -h '^Ran [0-9]' "$O/b-focus-$i.new" | cut -c1-40)"; done
echo "new green: $(cat "$O/b-none.new.red" | head -5)"
rm -r "$W"
