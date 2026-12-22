# usage: fitting_check.sh   from the root of the checkout
export LC_ALL=C; R=$(pwd)
one() { (cd cesium && go tool ginkgo --no-color --keep-going --timeout 5m --focus "a command at a time that fits" . > $R/$1.txt 2>&1; echo "__$1 rc=$?"; grep -a "^__\|^Ran\|\[FAILED\]\|cannot\|undefined" $R/$1.txt | cut -c1-260); }
one head
git fetch -q origin main; git rm -rq --cached cesium; mv cesium cesium_head; git checkout -q 395b994ee0 -- cesium; cp cesium_head/fitting_time_check_test.go cesium/; one main
