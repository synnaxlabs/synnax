#!/bin/bash
# play.sh: each fault on the old spec files and on the new one, then the new ones under race.
D=~/factory-bench/checker-str; mkdir -p "$D"; cd "$(dirname "$0")/../.." || exit 1; date -u; git rev-parse HEAD; uptime
ids=$(python3 testdata/zzstr/make.py "$D") || exit 1; echo "$ids"
for s in old new; do go test -c -vet=off -overlay="$D/$s.json" -o "$D/$s.test" . || exit 1; done
go test -c -race -vet=off -o "$D/race.test" . || exit 1
F='/(session_append_check|stretch_check|stretch_segment_check|stretch_step_check|writer_stretch)_test\.go'
one() { o="$D/o-$1-$2"; BREAK=${2/none/} timeout 100 "$D/$1.test" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.focus-file="$3" --ginkgo.skip='Stretch crash check' > "$o" 2>&1; echo "$2 $1: exit $? $(grep -E '^Ran [0-9]' "$o" | cut -c1-40) red $(grep -cE '^ *\[(FAIL|TIMEDOUT)\]' "$o") panic $(grep -cE '^ *\[PANICKED\]' "$o")"; }
export -f one; export D
for i in none $ids; do for s in old new; do echo "$s $i"; done; done | xargs -P 3 -n 2 bash -c 'one $0 $1 "'"$F"'"'
r() { "$D/race.test" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.seed="$2" --ginkgo.focus-file='/writer_stretch_test\.go' --ginkgo.skip="$3" --ginkgo.focus="$4" > "$D/race-$1" 2>&1; echo "race $1: exit $? $(grep -E '^Ran [0-9]' "$D/race-$1" | cut -c1-60) races $(grep -c 'DATA RACE' "$D/race-$1")"; }
r specs 1 'Stretch crash check' '' & r crash 2 zznone 'Stretch crash check' & wait
for i in 1 2 3 4 5 6; do r "clocks$i" "$i" zznone 'sessions on other clocks'; done; date -u
