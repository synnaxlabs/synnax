#!/bin/bash
# The number of crash images per run key, ten plays of each side.
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
O=$HOME/factory-bench/checker-st4; mkdir -p "$O"; rm -f "$O"/*; Z=internal/state/testdata/zz; D=$PWD/internal/state; W=$(mktemp -d)
python3 -I $Z/overlay.py "$O/old.json" old img-old; python3 -I $Z/overlay.py "$O/new.json" img-new
for s in old new; do go test -c -vet=off -overlay "$O/$s.json" -o "$W/$s" ./internal/state || exit 1; done
cd "$D"; for r in $(seq 10); do for s in old new; do ZZ_IMG="$O/$s.$r" "$W/$s" -test.run='^TestState$' --ginkgo.no-color --ginkgo.seed=$r --ginkgo.focus-file='/(bury|limit_crash)_check_test\.go$' > "$O/out.$s.$r" 2>&1 || echo "RED $s $r"; done; done
for s in old new; do cat "$O/$s".[0-9]* | awk -v s=$s '{k=$1" "$2; n[k]++; t[k]+=$3; if(!(k in lo)||$3<lo[k])lo[k]=$3; if($3>hi[k])hi[k]=$3} END {for(k in n) print k, s, "plays", n[k], "mean", t[k]/n[k], "from", lo[k], "to", hi[k]}'; done | sort
echo '{"Replace":{"'$D'/tombstone.go":"'$D'/testdata/zz/ends/tombstone.go.txt"}}' > "$O/ends.json"
cd "$D/../.."; go test -c -vet=off -race -overlay "$O/ends.json" -o "$W/ends" ./internal/state || exit 1; cd "$D"
for i in none early-no-claim shared-no-claim; do n=0; for r in $(seq 30); do BREAK=$i "$W/ends" -test.run='^TestState$' --ginkgo.no-color --ginkgo.seed=$r --ginkgo.focus='Should claim each key up to its own end' > "$O/ends.$i" 2>&1 || n=$((n+1)); done; echo "ends $i red $n of 30: $(grep -h '^Ran [0-9]' "$O/ends.$i") $(grep -h '\[FAIL\]' "$O/ends.$i" | sort -u)"; done
rm -r "$W"
