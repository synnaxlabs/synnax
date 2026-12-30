// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "gtest/gtest.h"

#include "client/cpp/task/task.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/holders.h"
#include "driver/errors/errors.h"

namespace driver::common {
namespace {
/// @returns a task with name.
synnax::task::Task task(const std::string &name) {
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = name;
    return t;
}
}

/// @brief it should refuse a second read task on a device and name the first, and
/// accept the second once the first is gone.
TEST(ReadClaims, RefusesSecondReadTaskOnDevice) {
    ReadClaims claims("serial");
    auto first = ASSERT_NIL_P(claims.claim("boiler", task("oven")));
    const auto [refused, err] = claims.claim("boiler", task("press"));
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "A serial device runs one read task at a time, and the task 'oven' reads from "
        "this device. Add these entries to that task."
    );
    const auto other = ASSERT_NIL_P(claims.claim("mixer", task("press")));
    first.reset();
    const auto second = ASSERT_NIL_P(claims.claim("boiler", task("press")));
}

/// @brief it should let a read task claim its device again, and hold the device until
/// each of its claims is gone.
TEST(ReadClaims, ClaimsDeviceAgainForSameTask) {
    ReadClaims claims("serial");
    const auto oven = task("oven");
    auto first = ASSERT_NIL_P(claims.claim("boiler", oven));
    auto again = ASSERT_NIL_P(claims.claim("boiler", oven));
    first.reset();
    ASSERT_OCCURRED_AS_P(
        claims.claim("boiler", task("press")),
        driver::errors::CONFIGURATION_ERROR
    );
    again.reset();
    const auto press = ASSERT_NIL_P(claims.claim("boiler", task("press")));
}

/// @brief it should refuse a second task on an output, name the output, the device, and
/// the first task, and accept the second once the first is gone.
TEST(OutputClaims, RefusesSecondTaskOnOutput) {
    OutputClaims claims;
    const auto press = task("press");
    auto first = ASSERT_NIL_P(
        claims.claim(task("oven"), {{"42", "rig", "1000", "DAC0"}})
    );
    const auto [refused, err] = claims.claim(press, {{"42", "rig", "1000", "DAC0"}});
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "The task 'oven' controls DAC0 on 'rig'. Stop that task first."
    );
    first.clear();
    const auto second = ASSERT_NIL_P(
        claims.claim(press, {{"42", "rig", "1000", "DAC0"}})
    );
}

/// @brief it should let two tasks hold different outputs of one device, and the same
/// output of two devices.
TEST(OutputClaims, HoldsEachOutputOfEachDeviceAlone) {
    OutputClaims claims;
    const auto oven = ASSERT_NIL_P(
        claims.claim(task("oven"), {{"42", "rig", "1000", "DAC0"}})
    );
    const auto press = ASSERT_NIL_P(claims.claim(
        task("press"),
        {{"42", "rig", "1002", "DAC1"}, {"42", "rig", "2000", "FIO0"}}
    ));
    const auto mixer = ASSERT_NIL_P(
        claims.claim(task("mixer"), {{"43", "spare", "1000", "DAC0"}})
    );
}

/// @brief it should keep no output of a task that it refuses, on any device.
TEST(OutputClaims, KeepsNoOutputOfARefusedTask) {
    OutputClaims claims;
    const auto oven = ASSERT_NIL_P(
        claims.claim(task("oven"), {{"42", "rig", "1000", "DAC0"}})
    );
    ASSERT_OCCURRED_AS_P(
        claims.claim(
            task("press"),
            {{"43", "spare", "1002", "DAC1"}, {"42", "rig", "1000", "DAC0"}}
        ),
        driver::errors::CONFIGURATION_ERROR
    );
    const auto mixer = ASSERT_NIL_P(
        claims.claim(task("mixer"), {{"43", "spare", "1002", "DAC1"}})
    );
}

/// @brief it should share the claims between its copies.
TEST(OutputClaims, SharesClaimsBetweenCopies) {
    OutputClaims claims;
    auto copy = claims;
    const auto oven = ASSERT_NIL_P(
        claims.claim(task("oven"), {{"42", "rig", "1000", "DAC0"}})
    );
    ASSERT_OCCURRED_AS_P(
        copy.claim(task("press"), {{"42", "rig", "1000", "DAC0"}}),
        driver::errors::CONFIGURATION_ERROR
    );
}
}
