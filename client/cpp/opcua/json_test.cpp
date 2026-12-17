// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/opcua/json.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::opcua {
namespace {
/// @brief returns a read config with an enabled and a disabled channel.
x::json::json read(const double stream_rate) {
    return x::json::json{
        {"sample_rate", 1e9},
        {"stream_rate", stream_rate},
        {"channels",
         {
             {{"key", "a"}, {"node_id", "ns=2;i=1"}},
             {{"key", "b"}, {"node_id", "ns=2;i=2"}, {"disabled", true}},
         }},
    };
}
}

/// @brief it should refuse a read that holds more than 100,000,000 samples.
TEST(ReadConfig, RefuseReadOverSamplesLimit) {
    x::json::Parser parser(read(9.9));
    ReadConfig::parse(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ((*parser.errors)[0]["path"], "sample_rate");
}

/// @brief it should count only the enabled channels.
TEST(ReadConfig, CountEnabledChannels) {
    x::json::Parser parser(read(10));
    ReadConfig::parse(parser);
    ASSERT_NIL(parser.error());
}

/// @brief it should not bound a read with a stream rate of 0.
TEST(ReadConfig, SkipZeroStreamRate) {
    x::json::Parser parser(read(0));
    ReadConfig::parse(parser);
    ASSERT_NIL(parser.error());
}
}
