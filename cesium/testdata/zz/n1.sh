#!/bin/bash
# N1: the part load check, and the same random takeovers on main and on N1.
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
O=$HOME/factory-bench/checker-n1; mkdir -p "$O"; rm -f "$O"/*
python3 testdata/zz/n1.py || exit 1
go vet . || exit 1
go test -c -o "$O/new" . || exit 1
go test -c -vet=off -overlay=testdata/zz/break.json -o "$O/brk" . || exit 1
# main does not refuse a frame that no spec of the trace sends, so its specs still build
go test -c -vet=off -overlay=testdata/zz/old.json -o "$O/old" . || { echo "OLD BUILD"; exit 1; }
"$O/new" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.focus='Check: a step that loads|Check: a delete of an index and its data|Check: an empty delete with a part' > "$O/part" 2>&1 &
play() { SHARD=$3 SEEDS=60 BREAK=$4 TRACE=$O/t-$2-$3 "$O/$1" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.focus='ZZ half state' > "$O/l-$2-$3" 2>&1; }
for s in 0 1 2 3; do play old old $s & play new new $s & done; wait
play old again 0 & play brk store 0 store-no-check & play brk waitn 0 wait-none & wait
grep '^Ran [0-9]' "$O"/part "$O"/l-*; grep '\[FAIL\]' "$O"/part "$O"/l-* | sort -u | cut -c1-250
grep COUNTS "$O"/t-new-*
for s in 0 1 2 3; do echo "old against new $s: $(diff "$O/t-old-$s" "$O/t-new-$s" | grep -c '^[<>]')"; done
echo "old against old: $(diff "$O/t-old-0" "$O/t-again-0" | grep -c '^[<>]')"
for b in store waitn; do echo "break $b: $(diff "$O/t-new-0" "$O/t-$b-0" | grep -c '^[<>]')"; done
# A second writer that only persists stores older stamps behind a live one (Linked Cores).
(cd ../core && go test -c -o "$O/dist" ./pkg/distribution/framer/writer && cd pkg/distribution/framer/writer && "$O/dist" -test.run='^TestWriter$' --ginkgo.no-color --ginkgo.focus='Backlog writer' > "$O/backlog" 2>&1; grep '^Ran [0-9]\|\[FAIL\]' "$O/backlog")
