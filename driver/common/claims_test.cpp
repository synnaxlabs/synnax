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

#include "client/cpp/channel/channel.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/channel/channel.pb.h"
#include "driver/common/claims.h"

namespace driver::common {
namespace {
const std::string
    HINT = ". Give each its own channel, or switch one off, then deploy the task.";
}

/// @brief it should let each entry claim a channel of its own, with no request to the
/// Core.
TEST(ChannelClaimsTest, testAcceptsAChannelPerEntry) {
    const synnax::channel::Client channels(channel_retrieve({}, 0), nullptr);
    x::json::Parser parser(x::json::json::object());
    ChannelClaims claims;
    EXPECT_TRUE(claims.claim(channels, parser, "channel", 1, "DAC0"));
    EXPECT_TRUE(claims.claim(channels, parser, "channel", 2, "DAC1"));
    ASSERT_NIL(parser.error());
}

/// @brief it should name the channel and both entries at the path of the second one.
TEST(ChannelClaimsTest, testNamesTheChannelAndBothEntries) {
    synnax::channel::Channel ch;
    ch.key = 1;
    ch.name = "heater";
    const synnax::channel::Client channels(channel_retrieve({ch}), nullptr);
    x::json::Parser parser(x::json::json::object());
    ChannelClaims claims;
    EXPECT_TRUE(claims.claim(channels, parser, "0.channel", 1, "DAC0"));
    EXPECT_FALSE(claims.claim(channels, parser, "1.channel", 1, "DAC1"));
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
    const auto errors = parser.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "1.channel");
    EXPECT_EQ(errors[0]["message"], "DAC0 and DAC1 both use channel heater" + HINT);
}

/// @brief it should say that two entries share the channel when they have one name.
TEST(ChannelClaimsTest, testNamesTwoEntriesWithOneNameOnce) {
    synnax::channel::Channel ch;
    ch.key = 1;
    ch.name = "heater";
    const synnax::channel::Client channels(channel_retrieve({ch}), nullptr);
    x::json::Parser parser(x::json::json::object());
    ChannelClaims claims;
    EXPECT_TRUE(claims.claim(channels, parser, "channel", 1, "DAC0"));
    EXPECT_FALSE(claims.claim(channels, parser, "channel", 1, "DAC0"));
    EXPECT_EQ(
        parser.error_json()["errors"][0]["message"],
        "Two entries for DAC0 use channel heater" + HINT
    );
}

/// @brief it should name both entries when the channel does not exist.
TEST(ChannelClaimsTest, testNamesTheEntriesOfADeletedChannel) {
    const synnax::channel::Client channels(channel_retrieve({}), nullptr);
    x::json::Parser parser(x::json::json::object());
    ChannelClaims claims;
    EXPECT_TRUE(claims.claim(channels, parser, "channel", 1, "DAC0"));
    EXPECT_FALSE(claims.claim(channels, parser, "channel", 1, "DAC1"));
    EXPECT_EQ(
        parser.error_json()["errors"][0]["message"],
        "DAC0 and DAC1 both use one channel" + HINT
    );
}
}
