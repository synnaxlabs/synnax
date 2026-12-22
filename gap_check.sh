# usage: gap_check.sh PR DIR PACKAGES [DIR2 PACKAGES2]   from the root of the checkout
export LC_ALL=C; pr=$1 R=$(pwd); P=gap_check.py
T() { (cd $R/$2 && go tool ginkgo --no-color --timeout 6m $3 > $R/gap.out 2>&1); c=$?; echo "__$pr-$1 $c $(grep -aE '^Ran|Failed to compile|timed out' $R/gap.out | tr '\n' ' ' | cut -c1-150) $(grep -aE '\[FAIL\]|\[PANICKED|\.go:[0-9]+:[0-9]+: ' $R/gap.out | head -1 | cut -c1-170)"; }
T none $2 "$3"; [ -n "$4" ] && T none2 $4 "$5"
for m in $(python3 -I $P $pr); do
  python3 -I $P $pr $m || { echo "__$pr-$m NOT_APPLIED"; continue; }
  [ $m = warn-each ] && T $m-arc $4 "$5"
  T $m $2 "$3"; git checkout -q -- core arc
done
echo "__$pr-end"
