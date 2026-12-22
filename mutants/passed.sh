#!/bin/bash
# Executes the join specs, then again with the check of the passed stamp taken out.
F=arc/cpp/stl/join/automatic.cpp
T="bazel test --test_output=errors --nocache_test_results //arc/cpp/stl/join:automatic_test //arc/cpp/stl/join:module_test //driver/arc:calculator_test"
$T 2>&1 | tail -15; echo "PLAIN ${PIPESTATUS[0]}"
cp $F /dev/shm/automatic.keep
python3 - <<'PY'
p="arc/cpp/stl/join/automatic.cpp"; s=open(p).read(); a="in.stamps[in.first] <= a.passed || "
assert s.count(a)==1; open(p,"w").write(s.replace(a,""))
PY
$T 2>&1 | grep -E "FAILED|PASSED|Expected|Which|tests? ran|error:" | tail -30; echo "MUTANT ${PIPESTATUS[0]}"
cp /dev/shm/automatic.keep $F
