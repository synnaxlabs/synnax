#!/bin/bash
# Join suites on the new code, then with the join of 4d6b87e13e6.
G="go tool ginkgo --no-color"
cd arc/go || exit 9
echo "== NEW: join and stl/join, 3 rounds"
$G --repeat=2 ./join ./stl/join; echo "exit new $?"
cp ../../mutants/automatic_old.go.txt join/automatic.go
echo "== OLD automatic.go of 4d6b87e13e6"
$G ./join; echo "exit old $?"
