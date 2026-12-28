#!/bin/bash
# last.sh: vet, the new specs with their breaks, race rounds of the streams of switches.
set -u
M=$PWD; R=$(cd .. && pwd); Z=$M/internal/checkpoint/testdata/zz; O=$(mktemp -d); L=$HOME/factory-bench/checker-ck/last; rm -f $L.*; 
python3 - "$R" "$Z" "$O" <<'P'
import sys,json
R,Z,O=sys.argv[1:]; ov={}
for l in open(Z+"/brk/map"):
    p,n=l.split(); q=O+"/"+n[:-4]+".go"; open(q,"w").write(open(Z+"/brk/"+n).read()); ov[R+"/"+p]=q
json.dump({"Replace":ov},open(O+"/new.json","w"))
P
go vet ./internal/checkpoint && echo "vet ok" | tee $L.vet
(go test -c -overlay=$O/new.json -o $O/n.test ./internal/checkpoint) & (go test -race -c -o $O/r.test ./internal/checkpoint) & wait
cd internal/checkpoint
for b in none unread-drop closed; do BREAK=$b $O/n.test -test.run='^TestCheckpoint$' --ginkgo.no-color > $L.$b 2>&1 & done
for s in 1 2 3; do $O/r.test -test.run='^TestCheckpoint$' --ginkgo.no-color --ginkgo.seed=$((s*7919)) > $L.race$s 2>&1 & done
wait
for f in none unread-drop closed race1 race2 race3; do echo "$f: $(grep -aE '^Ran [0-9]' $L.$f) red $(grep -acE '^  \[(FAIL|PANICKED|TIMEDOUT)\]' $L.$f) races $(grep -ac 'DATA RACE' $L.$f)"; grep -aE '^  \[(FAIL|PANICKED|TIMEDOUT)\]' $L.$f | cut -c1-200 | head -4; done
