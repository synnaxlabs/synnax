# usage: left_check.sh   from the root of the checkout
export LC_ALL=C; R=$(pwd); cd cesium
go tool ginkgo --no-color --keep-going --repeat 9 --timeout 8m --focus "the writer that a waiting writer waited for" . > $R/left.txt 2>&1; echo "__left $?"
grep -aE 'specs|^Ran|\[FAIL\]' $R/left.txt | sed -E 's/^\[[0-9]+\] //' | sort | uniq -c | cut -c1-220; grep -aA24 '\[FAILED\] ' $R/left.txt | head -70 | cut -c1-200
