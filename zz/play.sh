#!/bin/bash
# play.sh: the suites on the head, the same random streams on head and base, faults, then the race play.
cd "$(git rev-parse --show-toplevel)" || exit 1; git rev-parse HEAD; uptime
O=$PWD/zz/out; mkdir -p $O; F=client/cpp/framer; P=//client/cpp/framer
bz() { local v=$1; shift; /home/emilb/factory/names/bin/bazelisk --output_base=/home/emilb/factory/checker/bazel "$v" --jobs=14 --noshow_progress --ui_event_filters=-info "$@" 2>&1; }
T="codec_test streamer_stream_test iterator_stream_test zz_diff_test"
build() { bz build $(for t in $T; do echo $P:$t; done) > $O/build-$1 || { grep -m6 -E 'error|ERROR' $O/build-$1 | cut -c1-300; return 1; }; }
suites() { for t in codec_test streamer_stream_test iterator_stream_test; do timeout 100 bazel-bin/$F/$t > $O/$1-$t 2>&1; echo "  $t: exit $? $(grep -E '^\[  PASSED|^\[==========\] .* ran' $O/$1-$t | tr '\n' ' ') red: $(grep -E '^\[  FAILED  \] [A-Z].*\(' $O/$1-$t | cut -c14-90 | tr '\n' ';')"; done; }
plays() { ZZ_OUT=$O/plays-$1 timeout 200 bazel-bin/$F/zz_diff_test --gtest_filter=ZZ.Plays > $O/log-$1 2>&1; echo "  plays: exit $? lines $(wc -l < $O/plays-$1)"; }
t0=$(date +%s); echo "HEAD"; build head || exit 1; echo "built $(( $(date +%s) - t0 )) s"; suites head; plays head
echo "frames read $(grep -c ' | ok missed' $O/plays-head), DECODE $(grep -c 'decode' $O/plays-head), with versions $(grep -c 'the Core is at' $O/plays-head), THROWS $(grep -c THROWS $O/plays-head), missed marker reads $(grep -c 'missed [1-9]' $O/plays-head)"
echo "RACE without sanitizer"; timeout 100 bazel-bin/$F/zz_diff_test --gtest_filter=ZZ.SetChannelsWhileReading 2>&1 | grep -E 'race play|PASSED|FAILED'
for f in codec.cpp framer.h iterator.cpp streamer.cpp; do cp $F/$f $O/head-$f; cp zz/base/$f $F/$f; done
echo "BASE"; T=zz_diff_test build base && plays base; echo "lines that differ from the base: $(diff $O/plays-head $O/plays-base | grep -c '^[<>]')"; diff $O/plays-head $O/plays-base | head -12 | cut -c1-330
back() { for f in codec.cpp framer.h iterator.cpp streamer.cpp; do cp $O/head-$f $F/$f; done; }
back
while IFS='|' read -r name file old new; do
  python3 -I - "$F/$file" "$old" "$new" <<'PY' || { echo "FAULT $name NOT PLANTED"; back; continue; }
import sys
p, a, b = sys.argv[1:]; a = a.replace("\\n", "\n"); b = b.replace("\\n", "\n"); t = open(p).read()
assert t.count(a) == 1, (t.count(a), a); open(p, "w").write(t.replace(a, b))
PY
  echo "FAULT $name"; build $name && { suites $name | grep -v 'red: $'; plays $name; echo "  plays differ: $(diff $O/plays-head $O/plays-$name | grep -c '^[<>]')"; }; back
done < zz/faults.txt
echo "TSAN"; bz build --config=tsan $P:zz_diff_test > $O/build-tsan || grep -m5 -E 'error|ERROR' $O/build-tsan; setarch -R timeout 200 bazel-bin/$F/zz_diff_test --gtest_filter=ZZ.SetChannelsWhileReading > $O/tsan 2>&1; echo "exit $?"; grep -E 'race play|PASSED|FAILED|WARNING: Thread' $O/tsan; grep -A14 -m1 'WARNING: Thread' $O/tsan | cut -c1-200
uptime
