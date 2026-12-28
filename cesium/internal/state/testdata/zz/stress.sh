#!/bin/bash
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
O=$HOME/factory-bench/checker-st3; mkdir -p "$O"; rm -f "$O"/*; W=$(mktemp -d); D=$PWD/internal/state
python3 -I -c 'import json,sys;d,o=sys.argv[1:];z=d+"/testdata/zz/stress/";json.dump({"Replace":{d+"/"+n:z+n+".txt" for n in ("zz_probe.go","zz_stress_test.go")}},open(o,"w"))' "$D" "$O/o.json"
go test -c -vet=off -race -overlay "$O/o.json" -o "$W/t" ./internal/state || exit 1
cd "$D"; for i in 1 2 3 4 5 6; do timeout 240 "$W/t" -test.run='^TestState$' --ginkgo.no-color --ginkgo.focus='ZZ stress' --ginkgo.seed=$i > "$O/$i" 2>&1 & done; wait
grep -h '^Ran [0-9]' "$O"/[1-6]; grep -h -B1 -A8 '\[FAILED\]' "$O"/[1-6] | cut -c1-600 | head -60; rm -r "$W"
