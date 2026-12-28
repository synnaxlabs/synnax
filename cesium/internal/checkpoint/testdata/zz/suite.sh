#!/bin/bash
# suite.sh: vet, then the checkpoint suite twice, then once with race.
set -u
O=$(mktemp -d); P=$PWD/internal/checkpoint
go vet ./internal/checkpoint > $O/vet 2>&1 && echo "vet ok" || { head -40 $O/vet; exit 1; }
go test -c -o $O/s.test ./internal/checkpoint || exit 1
show() { echo "$1: $(grep -aE '^Ran [0-9]' $O/$1) red $(grep -acE '^  \[(FAIL|PANICKED|TIMEDOUT)\]' $O/$1) races $(grep -ac 'DATA RACE' $O/$1)"; grep -aE '^  \[(FAIL|PANICKED|TIMEDOUT)\]' $O/$1 | cut -c1-300 | sort | uniq -c | head -20; grep -aA14 '^  \[FAILED\]' $O/$1 | cut -c1-240 | head -60; }
cd $P
for i in 1 2; do $O/s.test -test.run='^TestCheckpoint$' --ginkgo.no-color > $O/plain$i 2>&1; show plain$i; done
(cd $P/../.. && go test -race -c -o $O/r.test ./internal/checkpoint) || exit 1
$O/r.test -test.run='^TestCheckpoint$' --ginkgo.no-color > $O/race 2>&1; show race
exit 0
