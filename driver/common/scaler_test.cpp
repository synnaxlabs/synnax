// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>
#include <cstdint>
#include <limits>
#include <stdexcept>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/common/scaler.h"

namespace driver::common {
namespace {
/// @brief returns an input that fills a channel of type dt, with a curve of 2x + 0.5.
Input scaled(
    const synnax::channel::Key key,
    const std::string &name,
    const x::telem::DataType &dt
) {
    return {
        .ch = {.key = key, .name = name, .data_type = dt},
        .curve = x::curve::LinearCurve{.slope = 2, .offset = 0.5},
    };
}

/// @brief returns a frame of one series of readings for the channel with key 1.
x::telem::Frame frame(const std::vector<double> &readings) {
    return {1, x::telem::Series(readings)};
}
}

/// @brief it should scale the inputs that have a curve and leave the others alone.
TEST(TestScaler, testScalesTheInputsWithACurve) {
    Scaler scaler({
        scaled(1, "a", x::telem::FLOAT32_T),
        {.ch = {.key = 2, .name = "b", .data_type = x::telem::INT16_T}},
    });
    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(std::vector{1.0, 2.0}));
    fr.emplace(2, x::telem::Series(std::vector<std::int16_t>{3, 4}));
    scaler.scale(fr);
    EXPECT_EQ(fr.series->at(0).values<double>(), (std::vector{2.5, 4.5}));
    EXPECT_FALSE(scaler.convert(fr));
    EXPECT_EQ(fr.series->at(0).data_type(), x::telem::FLOAT32_T);
    EXPECT_EQ(fr.series->at(0).values<float>(), (std::vector{2.5f, 4.5f}));
    EXPECT_EQ(
        fr.series->at(1).values<std::int16_t>(),
        (std::vector<std::int16_t>{3, 4})
    );
    EXPECT_TRUE(scaler.warning().empty());
}

/// @brief it should throw when a source does not fill a scaled input as float64.
TEST(TestScaler, testRefusesAnotherReadType) {
    const Scaler scaler({scaled(1, "a", x::telem::FLOAT32_T)});
    const x::telem::Frame fr(1, x::telem::Series(1.0f));
    EXPECT_THROW(scaler.scale(fr), std::runtime_error);
}

/// @brief it should drop the fraction of a value of an integer channel, and warn that
/// it does from the start.
TEST(TestScaler, testDropsTheFractionForAnInteger) {
    Scaler scaler({scaled(1, "PT-1", x::telem::INT16_T)});
    const auto warning = scaler.warning();
    EXPECT_EQ(warning.message, "Scaled values lose their fraction");
    EXPECT_EQ(
        warning.description,
        "The Driver drops the fraction of each scaled value in channel PT-1 (int16). "
        "To keep it, use a float channel."
    );
    const auto fr = frame({1.0, -1.0});
    scaler.scale(fr);
    EXPECT_FALSE(scaler.convert(fr));
    EXPECT_EQ(
        fr.series->at(0).values<std::int16_t>(),
        (std::vector<std::int16_t>{2, -1})
    );
    EXPECT_EQ(scaler.warning(), warning);
}

/// @brief it should write the closest value for one that the channel does not hold, and
/// name the channel in its warning until the next reset.
TEST(TestScaler, testWarnsOfAValueThatDoesNotFit) {
    Scaler scaler({
        scaled(1, "PT-1", x::telem::UINT8_T),
        scaled(2, "PT-2", x::telem::UINT8_T),
    });
    const auto truncated = scaler.warning();
    const auto fr = frame({200, -4, std::numeric_limits<double>::quiet_NaN()});
    scaler.scale(fr);
    EXPECT_TRUE(scaler.convert(fr));
    EXPECT_EQ(
        fr.series->at(0).values<std::uint8_t>(),
        (std::vector<std::uint8_t>{255, 0, 0})
    );
    const auto warning = scaler.warning();
    EXPECT_EQ(warning.message, "Scaled values do not fit");
    EXPECT_EQ(
        warning.description,
        "Some scaled values are out of the range of channel PT-1 (uint8), so the "
        "Driver writes the closest value that fits. Check the scale, or use a float64 "
        "channel."
    );
    const auto again = frame({200});
    scaler.scale(again);
    EXPECT_FALSE(scaler.convert(again));
    const auto fits = frame({1});
    scaler.scale(fits);
    EXPECT_FALSE(scaler.convert(fits));
    EXPECT_EQ(scaler.warning(), warning);
    scaler.reset();
    EXPECT_EQ(scaler.warning(), truncated);
}

/// @brief it should name each channel with no scale that dropped a fraction until the
/// next reset, beside the scaled ones.
TEST(TestScaler, testWarnsOfChannelsTheSourceTruncated) {
    Scaler scaler({scaled(1, "PT-1", x::telem::INT16_T)});
    const auto before = scaler.warning();
    EXPECT_FALSE(scaler.add_truncated({}));
    EXPECT_TRUE(scaler.add_truncated({"PT-2 (int32)"}));
    EXPECT_FALSE(scaler.add_truncated({"PT-2 (int32)"}));
    const auto warning = scaler.warning();
    EXPECT_EQ(warning.message, "Values lose their fraction");
    EXPECT_EQ(
        warning.description,
        "The Driver drops the fraction of each value in channels PT-1 (int16), PT-2 "
        "(int32). To keep it, use a float channel."
    );
    scaler.reset();
    EXPECT_EQ(scaler.warning(), before);
}
}
