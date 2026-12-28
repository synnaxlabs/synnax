#!/bin/bash
# control.sh: the race play must go red under the thread sanitizer when read looks at the list that set_channels writes.
cd "$(git rev-parse --show-toplevel)" || exit 1; git rev-parse HEAD; F=client/cpp/framer
python3 -I - $F/streamer.cpp <<'PY'
import sys
p=sys.argv[1]; t=open(p).read(); a="    if (res.missed() && this->cfg.on_missed) this->cfg.on_missed();\n"
assert t.count(a)==1; open(p,"w").write(t.replace(a,a+"    if (this->cfg.channels.size() > 1000) return {x::telem::Frame(), x::errors::NIL};\n"))
PY
/home/emilb/factory/names/bin/bazelisk --output_base=/home/emilb/factory/checker/bazel build --config=tsan --jobs=14 --noshow_progress --ui_event_filters=-info //$F:zz_diff_test > zz/build 2>&1 || { tail -5 zz/build; exit 1; }
setarch -R timeout 200 bazel-bin/$F/zz_diff_test --gtest_filter=ZZ.SetChannelsWhileReading > zz/tsan 2>&1; echo "exit $?"
grep -E 'race play|PASSED|FAILED' zz/tsan; grep -c 'WARNING: ThreadSanitizer' zz/tsan; grep -A12 -m1 'WARNING: ThreadSanitizer' zz/tsan | cut -c1-200
/home/emilb/factory/names/bin/bazelisk --output_base=/home/emilb/factory/checker/bazel shutdown
