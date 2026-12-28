#!/bin/bash
# Usage, from core: bash pkg/service/license/testdata/zz/less.sh
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
P=$PWD; Z=$P/pkg/service/license/testdata/zz; O=$HOME/factory-bench/checker-8501; mkdir -p "$O"; W=$(mktemp -d)
cat > "$W/o.json" <<J
{"Replace":{"$P/pkg/service/license/service.go":"$Z/brk/service.go.txt","$P/pkg/service/license/zz_broken.go":"$Z/brk/zz_broken.go.txt","$P/pkg/service/testutil/layer/layer.go":"$Z/brk/layer.go.txt"}}
J
go test -c -overlay "$W/o.json" -o "$W/license.test" ./pkg/service/license 2>&1 | tail -5 &
go test -c -race -overlay "$W/o.json" -o "$W/service.test" ./pkg/service 2>&1 | tail -5 &
wait
echo "built"
cd "$P/pkg/service/license" || exit 1
for b in none no-override no-machine always-machine open-info-empty fit-always pick-empty evaluate-empty; do
  BREAK=$b "$W/license.test" -test.run '^TestLicense$' --ginkgo.no-color > "$O/lic.$b" 2>&1 &
done; wait
for b in none no-override no-machine always-machine open-info-empty fit-always pick-empty evaluate-empty; do
  echo "$b: $(grep -h '^Ran [0-9]' "$O/lic.$b") red $(grep -c '^  \[FAIL\]' "$O/lic.$b")"; grep -h '^  \[FAIL\]' "$O/lic.$b" | sort -u | head -4 | cut -c1-170
done
grep -h 'panic\|no tests' "$O"/lic.* | head -3
cd "$P/pkg/service" || exit 1
one() { # name REAL
  ( export REAL=$2; TIMEFORMAT="$1 real %R user %U sys %S"; time "$W/service.test" -test.run '^TestService$' --ginkgo.no-color --ginkgo.seed=7 \
    --ginkgo.focus-file="$FF" --ginkgo.json-report="$O/$1.json" -test.cpuprofile="$O/$1.prof" -test.outputdir="$O" > "$O/$1.out" 2>&1 ) 2>&1
}
FF='/(refusal|text_folder_upgrade|layer)_test\.go$'
uptime
one fixed 0 & one real 1 & wait
uptime
for n in fixed real; do
  echo "== $n: $(grep -h '^Ran [0-9]' "$O/$n.out")"
  go tool pprof -top -cum -nodecount=100000 "$W/service.test" "$O/$n.prof" 2>/dev/null > "$O/$n.top"
  sed -n 1,6p "$O/$n.top"
  grep -E 'hashAddresses|pbkdf2\.Key$|argon2\.IDKey|sha512\.block|runtime\.gcBgMarkWorker$|runtime\.mcall$|racecall|racefuncenter|runtime\.systemstack$' "$O/$n.top" | head -14
done
python3 - "$O" <<'Y'
import json,sys
O=sys.argv[1]; d={}
for n in ("fixed","real"):
    r=json.load(open(f"{O}/{n}.json"))
    d[n]={(" ".join(s.get("ContainerHierarchyTexts") or [])+" "+s["LeafNodeText"]):(s["State"],s["NumAttempts"],s["RunTime"]/1e9) for x in r for s in (x["SpecReports"] or []) if s["LeafNodeType"]=="It" and s["State"]!="skipped" }
print("specs",{k:len(v) for k,v in d.items()},"same titles and states",all(d["fixed"].get(k,(0,))[0]==v[0] for k,v in d["real"].items()) and len(d["fixed"])==len(d["real"]))
print("sum of spec time",{k:round(sum(x[2] for x in v.values()),1) for k,v in d.items()})
Y
