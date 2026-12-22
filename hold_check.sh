# The new spec 5 times on the head, then once with each break of the wait for storage.
export LC_ALL=C; R=$(pwd); P=./pkg/service/sift/ingest; N="Should hold a live sample until storage holds the one before it"
T() { (cd core && go tool ginkgo --no-color --repeat $3 --focus "$2" --timeout 8m $P > $R/o.out 2>&1); echo "__$1 $? $(grep -aE '^Ran' o.out | tail -1 | cut -c1-60) $(grep -aE '\[FAIL\]|Failed to compile|\.go:[0-9]+:[0-9]+: ' o.out | head -1 | cut -c1-220)"; }
T head "$N" 4
[ -n "$(grep -a FAIL o.out)" ] && tail -60 o.out | cut -c1-200
for m in stored-clock hold-none unsent through; do python3 -I gap_check.py 12974 $m; T $m "$N" 0; git checkout -q -- core; done
python3 -I gap_check.py 12974 twice; T twice-all "" 0; git checkout -q -- core
