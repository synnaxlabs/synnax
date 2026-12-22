#!/bin/bash
# Repeats the 50 Hz case with no head start: 5 processes at once, 8 times each.
export LC_ALL=C
out=$(mktemp -d); git log -1 --format='== %h %s'; uptime
go test -c -o "$out/t" ./pkg/service/framer || { echo "__build 1"; exit 1; }
cd pkg/service/framer || exit 1
one() {
  for k in 1 2 3 4 5 6 7 8; do
    GOMAXPROCS=2 "$out/t" --ginkgo.no-color --ginkgo.v --ginkgo.focus "stops for 2 s and comes back" > "$out/$1-$k.txt" 2>&1
    echo "__try $1-$k $? $(grep -a -m1 -o '\[FAILED\] .*' "$out/$1-$k.txt" | cut -c1-260)"
  done
}
for p in 1 2 3 4 5; do one $p & done; wait
uptime; grep -a -m1 '^Ran' "$out/1-1.txt"; echo "__reds $(grep -al '\[FAIL' "$out"/*.txt | wc -l) of 40"
rm -rf "${out:?}"
