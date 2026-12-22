# usage: left_check.sh   from the root of the checkout. Repeats the red specs on this
# head, then on main's cesium.
export LC_ALL=C; R=$(pwd)
F="the writer that a waiting writer waited for"
T() { (cd cesium && go test -c -o $R/$1.bin . > $R/$1.build 2>&1) || { echo "__$1 BUILD"; head -8 $R/$1.build | cut -c1-220; return; }
  g=0; r=0; : > $R/$1.txt
  for i in $(seq 40); do (cd cesium && $R/$1.bin --ginkgo.no-color --ginkgo.focus "$F" --ginkgo.timeout 2m >> $R/$1.txt 2>&1) && g=$((g+1)) || r=$((r+1)); done
  echo "__$1 green=$g red=$r"; grep -aE '\[FAIL\]' $R/$1.txt | sort | uniq -c | cut -c1-240
  grep -aE '^      [a-z].*(claim of another|not durable|discontinuous)' $R/$1.txt | sed -E 's/[0-9]+/N/g' | sort | uniq -c | cut -c1-300; grep -aA12 '\[FAILED\] Expected$' $R/$1.txt | head -40 | cut -c1-200; }
T head
cp cesium/writer_left_check_test.go $R/left.go.txt
git checkout -q 395b994ee0 -- cesium x/go && git diff --cached --name-only --diff-filter=A 395b994ee0 -- cesium | xargs -r git rm -qf --cached >/dev/null; git clean -fdq cesium; cp $R/left.go.txt cesium/writer_left_check_test.go
T main
echo "__left-end"
