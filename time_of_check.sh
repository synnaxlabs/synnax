# usage: time_of_check.sh specs|breaks   from the root of the checkout
export LC_ALL=C; R=$(pwd)
CORE="./pkg/service/calculation/compiler ./pkg/service/framer/calculation ./pkg/service/framer/calculation/calculator"
ARC="./stl/channels ./stl/time ./stl/wasm ."
T() { (cd $R/$2 && go tool ginkgo --no-color --keep-going --timeout 8m $4 $3 > $R/time.out 2>&1); c=$?; echo "__$1 $c $(grep -aE '^Ran|Failed to compile|timed out' $R/time.out | tr '\n' ' ' | cut -c1-220)"; grep -aE '\[FAIL\]|\[PANICKED|\.go:[0-9]+:[0-9]+: ' $R/time.out | sort -u | head -${5:-2} | cut -c1-260; }
if [ "$1" = specs ]; then
  T head core "$CORE" "" 30
  grep -aB2 -A14 -E '^  (Expected|Unexpected error|\[FAILED\])' $R/time.out | head -150 | cut -c1-240
  T head-arc arc/go "$ARC" "" 10
  T types-5 core "./pkg/service/framer/calculation" "--repeat 4 --focus with.no.index.after.its.type" 5
  exit
fi
T control-arc arc/go "$ARC" "" 6
grep -aA14 "\[FAILED\] " $R/time.out | cut -c1-200 | head -50
for m in $(python3 -I time_of_check.py); do
  python3 -I time_of_check.py $m || { echo "__$m NOT_APPLIED"; continue; }
  case $m in *arrival*|arrived-*|stamp-*|convert-*|reserve-*) T $m-arc arc/go "$ARC";; esac
  T $m core "$CORE"; git checkout -q -- core arc
done
echo "__end"
