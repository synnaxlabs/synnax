# usage: merged_check.sh   from the root of the checkout
export LC_ALL=C; R=$(pwd)
one() { (cd $R/$2 && go tool ginkgo --no-color --timeout 10m $4 $3 > $R/$1.txt 2>&1); echo "__$1 rc=$?"; grep -aE "^Ran|specs SUCCESS|\[FAIL\]|Failed to compile|\.go:[0-9]+:[0-9]+: " $R/$1.txt | sort -u | head -12 | cut -c1-260; }
one channels arc/go "./stl/channels ./stl/time ./stl/join ./join"
one times core "./pkg/service/framer/iterator"
grep -aA12 "\[FAILED\]" $R/times.txt | head -60 | cut -c1-200
python3 -I - <<'P'
p="arc/go/stl/channels/state.go"; s=open(p).read()
a="\t\tif b.arrival != nil {\n\t\t\tb.arrival = append(b.arrival, telem.Series{})\n\t\t}\n"
assert s.count(a)==1; open(p,"w").write(s.replace(a,"\t\tb.arrival = nil\n"))
P
one break-ingest-arrival arc/go "./stl/channels"
