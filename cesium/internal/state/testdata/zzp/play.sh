#!/bin/bash
# play.sh: each fault of the Seal repair on the state suite, on the top deletes specs, and on the probe.
H=$(cd "$(dirname "$0")" && pwd); T=$(cd "$H/../../../../.." && pwd); D=~/factory-bench/checker-seal/x; mkdir -p "$D"; cp "$H/zz_state_seal_test.go" "$D/"; date -u; uptime
ids=$(python3 "$H/make.py" "$T" "$D") || exit 1; cd "$T/cesium/internal/state" || exit 1; git rev-parse HEAD
go test -c -vet=off -overlay="$D/brk.json" -o "$D/brk.test" . || exit 1
( cd "$T/cesium" && go test -c -vet=off -overlay="$D/brk.json" -o "$D/top.test" . ) || exit 1; export D T
s() { o="$D/o-$1"; b=${1/none/}
  BREAK=$b timeout 300 "$D/brk.test" -test.run='^TestState$' --ginkgo.no-color --ginkgo.skip='ZZ state seal' > "$o" 2>&1; a="state exit $? $(grep -E '^Ran [0-9]' "$o" | cut -c1-24) red $(grep -cE '^ *\[(FAIL|TIMEDOUT|PANICKED)\]' "$o")"
  cd "$T/cesium"; BREAK=$b timeout 200 "$D/top.test" -test.run='^TestCesium$' --ginkgo.no-color --ginkgo.focus-file='/(delete_seal|take_back_seal_check|delete_reserve.*)_test\.go' > "$o-top" 2>&1; a="$a; top exit $? $(grep -E '^Ran [0-9]' "$o-top" | cut -c1-24) red $(grep -cE '^ *\[(FAIL|TIMEDOUT|PANICKED)\]' "$o-top")"
  cd "$T/cesium/internal/state"; BREAK=$b PROBE_SECS=8 PROBE_OUT="$D/pb-$1" timeout 100 "$D/brk.test" -test.run='^TestState$' --ginkgo.no-color --ginkgo.focus='ZZ state seal probe' > "$o-pb" 2>&1
  echo "$1: $a; probe $(tail -1 "$D/pb-$1" | grep -o '^keys [0-9]*') $(tail -1 "$D/pb-$1" | sed 's/refused by the state:/#/g;s/bad map\[/&; /' | grep -oE '(seal of|the replay|a segment|the view)[^#]*(# [^#]*)*#[0-9]+|(the replay|a segment|the view)[a-z ]*:[0-9]+' | cut -c1-60,200-400 | head -3 | tr '\n' '|')"; }
export -f s; for i in none $ids; do echo "$i"; done | xargs -P 3 -I{} bash -c 's {}'; date -u
