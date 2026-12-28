#!/bin/bash
# brk.sh [id...]: plays each break on the old and on the new specs, 8 at a time.
set -u
M=$PWD; R=$(cd .. && pwd); Z=$M/internal/checkpoint/testdata/zz; O=$(mktemp -d); export O M
python3 - "$R" "$Z" "$O" <<'P'
import sys,json,os
R,Z,O=sys.argv[1:]; ov={}
for l in open(Z+"/brk/map"):
    p,n=l.split(); q=O+"/"+n[:-4]+".go"; open(q,"w").write(open(Z+"/brk/"+n).read()); ov[R+"/"+p]=q
json.dump({"Replace":ov},open(O+"/new.json","w"))
for n in os.listdir(Z+"/base"):
    q=O+"/base__"+n[:-4]; open(q,"w").write(open(Z+"/base/"+n).read()); ov[R+"/cesium/internal/checkpoint/"+n[:-4]]=q
json.dump({"Replace":ov},open(O+"/old.json","w"))
P
for s in old new; do go test -c -overlay=$O/$s.json -o $O/$s.test ./internal/checkpoint || exit 1; done
play() { cd $M/internal/checkpoint; BREAK=$2 $O/$1.test -test.run='^TestCheckpoint$' --ginkgo.no-color --ginkgo.timeout=200s > $O/$1.$2 2>&1; }
export -f play
ids="$*"; [ -n "$ids" ] || ids="none $(tr '\n' ' ' < $Z/ids)"
for i in $ids; do echo old $i; echo new $i; done | nice -n 10 xargs -P 8 -n 2 bash -c 'play $0 $1'
for i in $ids; do
  for s in old new; do
    grep -aE '^  \[(FAIL|PANICKED|TIMEDOUT)\]' $O/$s.$i | sed -E 's/^  \[[A-Z]+\] //; s/ \[It\] / > /; s/, run key [0-9]+//; s/ run key [0-9]+//' | sed -E 's/ [^ ]*_test\.go:[0-9]+$//' | sort | uniq -c > $O/$s.$i.red
    printf '%s %s: %s red of %s | ' $i $s "$(awk '{n+=$1} END {print n+0}' $O/$s.$i.red)" "$(grep -aoE '^Ran [0-9]+' $O/$s.$i | tr -d 'Ran ')"
  done; echo
done
echo "=== titles"
for i in $ids; do echo "## $i"; for s in old new; do sed "s/^/$s /" $O/$s.$i.red | cut -c1-170 | sort -k2 -rn | head -7; done; done
