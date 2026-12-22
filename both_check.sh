# usage: both_check.sh   from the root of the checkout. The Go and the C++ join answer
# the same shared cases.
export LC_ALL=C; R=$(pwd)
(cd arc/go && go tool ginkgo --no-color --keep-going --repeat 2 --timeout 8m ./join ./stl/join > $R/go.txt 2>&1); echo "__go $?"
grep -aE 'specs|^Ran|\[FAIL\]' $R/go.txt | sort | uniq -c | cut -c1-200; grep -aA14 '\[FAILED\] ' $R/go.txt | head -50 | cut -c1-200
BZ=$(command -v bazel || command -v bazelisk || ls ~/bin/bazel* ~/.local/bin/bazel* 2>/dev/null | head -1); echo "__bazel ${BZ:-none}"
