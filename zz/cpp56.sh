#!/bin/bash
# Compiles each C++ target that uses the records of SY-8556, plays the specs that need no Core, then clang-tidy.
C="//client/cpp/ethercat/... //client/cpp/logix/... //client/cpp/modbus/... //client/cpp/ni/... //client/cpp/opcua/... //client/cpp/labjack/..."
D="//driver/ni/... //driver/ethercat/... //driver/opcua/... //driver/modbus/... //driver/logix/... //driver/labjack/..."
J="--jobs=6 --local_resources=memory=20000 --noshow_progress --color=no"
date
bazel build $J --keep_going -- $C $D 2>&1 | grep -aE 'error:|^ERROR|INFO: Build|no such' | cut -c1-260 | head -70; b=${PIPESTATUS[0]}
echo "== COMPILE $b"; date
[ "$b" = 0 ] || exit 1
E="--test_env=SYNNAX_TEST_PORT=1 --test_output=errors"
bazel test $J $E --keep_going -- //client/cpp/ethercat/slave:slave_test //client/cpp/logix/controller:controller_test //client/cpp/logix/controller:actions_test //client/cpp/modbus/server:server_test //client/cpp/modbus/server:actions_test //client/cpp/ni/device:json_test //client/cpp/opcua/server:server_test //client/cpp/opcua/server:actions_test //driver/ethercat:store_test //driver/ethercat:slaves_test 2>&1 | grep -aE 'PASSED|FAILED|Failure|Expected|Which|no such|^ERROR' | cut -c1-240 | head -50; t=${PIPESTATUS[0]}
echo "== RECORD SPECS $t"
bazel test $J $E --test_output=all --test_filter='*WriteTask*:*DigitalWrite*' -- //driver/ni:ni_test 2>&1 | grep -aE '^\[  (PASSED|FAILED)|tests ran|Failure|Expected|Which|FAILED in|^ERROR' | cut -c1-240 | head -50; n=${PIPESTATUS[0]}
echo "== NI WRITE SPECS (those that open a client fail here: no Core) $n"
bazel test $J $E --test_output=all --test_filter='*WriteTask*' -- //driver/ethercat:ethercat_test 2>&1 | grep -aE '^\[  (PASSED|FAILED)|tests ran|Failure|Expected|Which|FAILED in|^ERROR' | cut -c1-240 | head -40; e=${PIPESTATUS[0]}
echo "== ETHERCAT WRITE SPECS $e"; date
bazel build $J --keep_going --config=clang-tidy -- //driver/ni/... //driver/ethercat/... //driver/opcua/... 2>&1 | grep -aE 'warning:|error:|INFO: Build|FAILED' | cut -c1-260 | sort -u | head -40; y=${PIPESTATUS[0]}
echo "== exit build $b record $t ni $n ethercat $e tidy $y"; date
