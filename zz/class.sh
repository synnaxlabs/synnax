#!/bin/bash
# class.sh: the spec of the shared class, unbroken, then with each fault.
cd "$(git rev-parse --show-toplevel)" || exit 1; git rev-parse HEAD; O=$PWD/zz/out; mkdir -p $O
bz() { /home/emilb/factory/names/bin/bazelisk --output_base=/home/emilb/factory/checker/bazel "$@"; }
bz build --jobs=14 --noshow_progress --ui_event_filters=-info //driver/common:common_test > $O/build 2>&1 || { grep -m8 -E 'error|ERROR' $O/build | cut -c1-300; exit 1; }
for b in none class-takes-all class-true-after-error class-path-lost class-swapped class-first-twice class-no-channel-name class-asks-always class-same-name-lost none; do
  BREAK=$b timeout 60 bazel-bin/driver/common/common_test --gtest_filter='ChannelClaimsTest.*' > $O/$b 2>&1
  echo "$b: exit $? $(grep -E '^\[==========\] .* ran' $O/$b) red: $(grep -E '^\[  FAILED  \] [A-Z].*\(' $O/$b | cut -c14-90 | tr '\n' ';')"
done
bz shutdown
