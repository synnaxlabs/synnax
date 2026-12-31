// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/scale/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/input.h"
#include "driver/errors/errors.h"

namespace driver::common {
/// @brief creates the channels that the inputs of a test fill and save readings to.
class TestBindRawChannels : public testing::Test {
protected:
    synnax::Synnax client = new_test_client();

    /// @returns a new channel of type dt.
    [[nodiscard]] synnax::channel::Channel
    create(const x::telem::DataType &dt, const bool is_virtual = true) const {
        return ASSERT_NIL_P(this->client.channels.create(
            make_unique_channel_name("raw"),
            dt,
            is_virtual
        ));
    }

    /// @brief binds inputs and expects it to refuse them with message.
    void refuses(std::vector<Input> inputs, const std::string &message) const {
        const auto err = bind_raw_channels(this->client.channels, inputs);
        ASSERT_MATCHES(err, errors::CONFIGURATION_ERROR);
        EXPECT_EQ(err.data(), message);
    }
};

/// @brief it should give each input the channel that saves its readings.
TEST_F(TestBindRawChannels, testBindsEachChannel) {
    const auto first = this->create(x::telem::FLOAT32_T);
    const auto second = this->create(x::telem::INT16_T);
    std::vector<Input> inputs{
        {.ch = this->create(x::telem::FLOAT32_T), .raw = {{second.key}}},
        {.ch = this->create(x::telem::STRING_T)},
        {.ch = this->create(x::telem::FLOAT64_T), .raw = {{first.key}}},
    };
    inputs[0].ch.data_type = x::telem::INT16_T;
    ASSERT_NIL(bind_raw_channels(this->client.channels, inputs));
    EXPECT_EQ(inputs[0].raw_ch.value().name, second.name);
    EXPECT_FALSE(inputs[1].raw_ch.has_value());
    EXPECT_EQ(inputs[2].raw_ch.value().name, first.name);
}

/// @brief it should send no request when no input saves its readings.
TEST_F(TestBindRawChannels, testSendsNoRequestWithNoRawReadings) {
    std::vector<Input> inputs{{.ch = {.name = "a", .data_type = x::telem::STRING_T}}};
    ASSERT_NIL(bind_raw_channels(synnax::channel::Client(), inputs));
}

/// @brief it should return the error of the retrieve for a channel that does not exist.
TEST_F(TestBindRawChannels, testRefusesAMissingChannel) {
    std::vector<Input> inputs{
        {.ch = this->create(x::telem::FLOAT64_T), .raw = {{4294967295}}}
    };
    ASSERT_OCCURRED_AS(
        bind_raw_channels(this->client.channels, inputs),
        x::errors::NOT_FOUND
    );
}

/// @brief it should refuse raw readings with no channel to save them.
TEST_F(TestBindRawChannels, testRefusesNoChannel) {
    this->refuses(
        {{.ch = {.key = 1, .name = "PT-1", .data_type = x::telem::FLOAT64_T},
          .raw = {{0}}}},
        "Channel PT-1 saves its raw readings, but has no channel for them. Set one, or "
        "turn raw readings off."
    );
}

/// @brief it should refuse the raw readings of an input that reads no numbers, before
/// it asks for a channel that no such input can use.
TEST_F(TestBindRawChannels, testRefusesReadingsThatAreNoNumbers) {
    this->refuses(
        {{.ch = {.key = 1, .name = "PT-1", .data_type = x::telem::STRING_T},
          .raw = {{0}}}},
        "Channel PT-1 saves its raw readings, but its data type is string. Turn raw "
        "readings off: only numbers have them."
    );
}

/// @brief it should refuse a channel whose type does not hold every reading.
TEST_F(TestBindRawChannels, testRefusesATypeThatLosesReadings) {
    const auto raw = this->create(x::telem::INT16_T);
    this->refuses(
        {{.ch = {.key = 1, .name = "PT-1", .data_type = x::telem::INT16_T},
          .raw = {{raw.key}},
          .curve = x::curve::LinearCurve{}}},
        "Channel " + raw.name +
            " cannot take the raw readings of PT-1: its data type is int16. Pick a "
            "float64 channel."
    );
}

/// @brief it should refuse a channel that the task already writes.
TEST_F(TestBindRawChannels, testRefusesAChannelThatTheTaskWrites) {
    const auto raw = this->create(x::telem::FLOAT64_T);
    const Input first{
        .ch = {.key = 1, .name = "PT-1", .data_type = x::telem::FLOAT64_T},
        .raw = {{raw.key}},
    };
    auto second = first;
    second.ch.key = 2;
    second.ch.name = "PT-2";
    const std::string reason = ": the task already writes to it. Pick another channel.";
    this->refuses(
        {first, second},
        "Channel " + raw.name + " cannot take the raw readings of PT-2" + reason
    );
    this->refuses(
        {first, {.ch = raw}},
        "Channel " + raw.name + " cannot take the raw readings of PT-1" + reason
    );
}

/// @brief it should refuse a stored channel for the readings of a virtual one.
TEST_F(TestBindRawChannels, testRefusesAStoredChannelOfAVirtualInput) {
    const auto raw = this->create(x::telem::FLOAT64_T, false);
    this->refuses(
        {{.ch =
              {.key = 1,
               .name = "PT-1",
               .data_type = x::telem::FLOAT64_T,
               .is_virtual = true},
          .raw = {{raw.key}}}},
        "Channel " + raw.name +
            " cannot take the raw readings of PT-1: it stores its samples, but PT-1 is "
            "virtual, so they have no time. Pick a virtual channel."
    );
}

/// @brief it should give an input both its curve and the channel of its readings, whose
/// type the scaled readings decide.
TEST_F(TestBindRawChannels, testBindInputsBindsBoth) {
    const auto twice = synnax::scale::testutil::line(2);
    const auto raw = this->create(x::telem::FLOAT64_T);
    std::vector<Input> inputs{{
        .ch = {.key = 1, .name = "PT-1", .data_type = x::telem::INT16_T},
        .scale = twice.key,
        .raw = {{raw.key}},
    }};
    const auto scales = synnax::scale::testutil::client({twice});
    ASSERT_NIL(bind_inputs(this->client.channels, scales, inputs));
    EXPECT_TRUE(inputs[0].curve.has_value());
    EXPECT_EQ(inputs[0].raw_ch.value().key, raw.key);
}
}
