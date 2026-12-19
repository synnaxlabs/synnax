// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/ni/json.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::ni {
namespace {
/// @brief returns an analog read config with an enabled and a disabled channel.
x::json::json analog_read(const double stream_rate) {
    return x::json::json{
        {"sample_rate", 1e9},
        {"stream_rate", stream_rate},
        {"channels",
         {
             {{"type", "ai_voltage"}, {"key", "a"}, {"port", 0}},
             {{"type", "ai_temp_builtin"}, {"key", "b"}, {"disabled", true}},
         }},
    };
}
}

/// @brief it should refuse a read that holds more than 100,000,000 samples.
TEST(AnalogReadConfig, RefuseReadOverSamplesLimit) {
    x::json::Parser parser(analog_read(9.9));
    AnalogReadConfig::parse(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ((*parser.errors)[0]["path"], "sample_rate");
}

/// @brief it should count only the enabled channels of every variant.
TEST(AnalogReadConfig, CountEnabledChannels) {
    x::json::Parser parser(analog_read(10));
    AnalogReadConfig::parse(parser);
    ASSERT_NIL(parser.error());
}
}
