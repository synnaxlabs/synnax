#!/bin/bash
# go.sh: the four suites, unbroken, then with each fault of the Core part.
R=$(git rev-parse --show-toplevel); cd $R/core || exit 1; git rev-parse HEAD; O=~/factory-bench/checker-8562; mkdir -p $O; export O
P="icd/read kafka mqtt http"
for p in $P; do go test -c -vet=off -o $O/${p//\//_}.test ./pkg/service/$p || exit 1; done
one() { cd $R/core/pkg/service/$2 || exit 1; f=$O/$1-${2//\//_}.txt; BREAK=$1 timeout 300 $O/${2//\//_}.test --ginkgo.no-color > $f 2>&1; c=$?
  echo "$1 $2: exit $c | $(grep -m1 -E '^Ran [0-9]' $f) | $(grep -E '^(FAIL!|SUCCESS!)' $f | head -1 | cut -c1-70)"; grep -E '^\s+\[(FAIL|PANICKED|TIMEDOUT)\]' $f | sort -u | cut -c1-230 | head -4; }
export -f one; export R
for b in none claim-none claim-swapped claim-other-lost claim-no-channel-name claim-number claim-path-lost raw-as-field read-name-lost field-name-lost tag-name-lost claim-no-twice unknown-field-name unknown-message-name icd-never icd-key icd-always icd-on-named none; do for p in $P; do echo "$b $p"; done; done | xargs -P 4 -L 1 bash -c 'one "$0" "$1"' | tee $O/summary
