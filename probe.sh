export LC_ALL=C
cd cesium && go test -c -o /tmp/probe-$$.test . && /tmp/probe-$$.test --ginkgo.no-color --ginkgo.v --ginkgo.focus "after one that stored nothing closed"; rm -f /tmp/probe-$$.test
