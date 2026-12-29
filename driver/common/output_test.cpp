// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/scale/scale.h"
#include "client/cpp/scale/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/curve/types.gen.h"
#include "x/cpp/spatial/types.gen.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/output.h"
#include "driver/errors/errors.h"

namespace driver::common {
namespace {
using synnax::scale::testutil::line;
using synnax::scale::testutil::Transport;

/// @returns an output of 0 to 5 V that takes commands on the channel with key.
ScaledOutput output(const synnax::channel::Key key, const synnax::scale::Key scale) {
    return {
        .command =
            {
                .key = key,
                .name = "PV-" + std::to_string(key),
                .data_type = x::telem::FLOAT32_T,
            },
        .scale = scale,
        .range = {.lower = 0, .upper = 5},
    };
}

/// @returns a scale with the given curve.
synnax::scale::Scale scale_of(x::curve::Curve curve) {
    return {.key = x::uuid::create(), .name = "Scale", .curve = std::move(curve)};
}
}

/// @brief it should invert the scale of each output, by its command channel.
TEST(TestInvertScales, testInvertsEachScale) {
    const auto rising = line(100);
    const auto falling = line(-20, 100);
    const auto client = std::make_shared<Transport>(std::vector{falling, rising});
    const auto inverses = ASSERT_NIL_P(invert_scales(
        synnax::scale::Client(client),
        {output(1, rising.key), output(2, falling.key)}
    ));
    ASSERT_EQ(inverses.size(), 2);
    EXPECT_EQ(inverses.at(1).evaluate(250).value(), 2.5);
    EXPECT_EQ(inverses.at(1).values().upper, 500);
    EXPECT_EQ(inverses.at(2).evaluate(20).value(), 4);
    EXPECT_EQ(inverses.at(2).values().lower, 0);
    EXPECT_EQ(client->requests, 1);
}

/// @brief it should send no request when no output has a scale.
TEST(TestInvertScales, testSendsNoRequestWithNoOutputs) {
    const auto client = std::make_shared<Transport>(
        std::vector<synnax::scale::Scale>{}
    );
    EXPECT_TRUE(ASSERT_NIL_P(invert_scales(synnax::scale::Client(client), {})).empty());
    EXPECT_EQ(client->requests, 0);
}

/// @brief it should name the command channel whose scale does not exist.
TEST(TestInvertScales, testRefusesAMissingScale) {
    const auto client = std::make_shared<Transport>(
        std::vector<synnax::scale::Scale>{}
    );
    const auto [_, err] = invert_scales(
        synnax::scale::Client(client),
        {output(1, x::uuid::create())}
    );
    ASSERT_MATCHES(err, errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "The scale of channel PV-1 does not exist. Pick another scale for it."
    );
}

/// @brief it should refuse a curve that gives one command for two signals in the range
/// of the output, and name the channel.
TEST(TestInvertScales, testRefusesACurveThatTurnsInTheRange) {
    const auto turning = scale_of(
        x::curve::TableCurve{.breakpoints = {{0, 0}, {2, 10}, {5, 5}}}
    );
    const auto [_, err] = invert_scales(
        synnax::scale::testutil::client({turning}),
        {output(1, turning.key)}
    );
    ASSERT_MATCHES(err, errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "Channel PV-1 cannot use its scale over the range of its output, 0 to 5: the "
        "curve does not only rise or only fall in the range. Pick another scale for it."
    );
}

/// @brief it should refuse a table with no point in the range of the output.
TEST(TestInvertScales, testRefusesATableOutsideTheRange) {
    const auto outside = scale_of(
        x::curve::TableCurve{.breakpoints = {{6, 0}, {10, 10}}}
    );
    const auto [_, err] = invert_scales(
        synnax::scale::testutil::client({outside}),
        {output(1, outside.key)}
    );
    ASSERT_MATCHES(err, errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "Channel PV-1 cannot use its scale over the range of its output, 0 to 5: no "
        "part of the table is in the range. Pick another scale for it."
    );
}

/// @brief it should name the channel that two outputs use.
TEST(TestSharedChannelMessage, testNamesTheChannel) {
    const auto client = new_test_client();
    const auto ch = create_virtual_channel(client);
    EXPECT_EQ(
        shared_channel_message(client.channels, ch.key, "DAC0", "DAC1"),
        "DAC0 and DAC1 both use channel " + ch.name +
            ". Give each its own channel, then deploy the task."
    );
}

/// @brief it should name both outputs when the channel does not exist.
TEST(TestSharedChannelMessage, testNamesTheOutputsOfADeletedChannel) {
    EXPECT_EQ(
        shared_channel_message(new_test_client().channels, 1, "DAC0", "DAC1"),
        "DAC0 and DAC1 both use one channel. Give each its own channel, then deploy "
        "the task."
    );
}
}
