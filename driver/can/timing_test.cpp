// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>

#include "gtest/gtest.h"

#include "driver/can/timing.h"

namespace driver::can {
namespace {
/// @brief BXCAN is the controller of an adapter with an STM32F0.
constexpr TimingLimits BXCAN{
    .clock = 48'000'000,
    .before_max = 16,
    .after_max = 8,
    .jump_max = 4,
    .prescaler_max = 1'024,
};
}

/// @brief it should reach each common bitrate exactly, at the sample point of CiA 301.
TEST(BitTimingTest, ReachesCommonBitrates) {
    struct Case {
        std::uint32_t bitrate = 0;
        BitTiming want;
    };
    for (const auto &[bitrate, want]: {
             Case{1'000'000, {.prescaler = 3, .before = 11, .after = 4, .jump = 4}},
             Case{800'000, {.prescaler = 3, .before = 15, .after = 4, .jump = 4}},
             Case{500'000, {.prescaler = 6, .before = 13, .after = 2, .jump = 2}},
             Case{250'000, {.prescaler = 12, .before = 13, .after = 2, .jump = 2}},
             Case{125'000, {.prescaler = 24, .before = 13, .after = 2, .jump = 2}},
             Case{10'000, {.prescaler = 300, .before = 13, .after = 2, .jump = 2}},
         })
        EXPECT_EQ(bit_timing(BXCAN, bitrate, classic_sample_point(bitrate)), want)
            << bitrate;
}

/// @brief it should take the closest bitrate that other nodes can still talk to, and
/// refuse one that is further away.
TEST(BitTimingTest, AllowsHalfAPercent) {
    const auto timing = bit_timing(BXCAN, 83'333, 875);
    ASSERT_TRUE(timing.has_value());
    const auto [prescaler, before, after, _] = timing.value();
    EXPECT_EQ(prescaler * (1 + before + after), 576U);
    EXPECT_EQ(bit_timing(BXCAN, 7'000'000, 750), std::nullopt);
    EXPECT_TRUE(reaches(1'005'000, 1'000'000));
    EXPECT_FALSE(reaches(1'005'001, 1'000'000));
    EXPECT_FALSE(reaches(994'999, 1'000'000));
}

/// @brief it should keep to the limits of the controller when they miss the sample
/// point.
TEST(BitTimingTest, KeepsToLimits) {
    auto limits = BXCAN;
    limits.before_max = 8;
    limits.after_min = 2;
    limits.prescaler_min = 2;
    limits.prescaler_step = 2;
    EXPECT_EQ(
        bit_timing(limits, 500'000, 875),
        (BitTiming{.prescaler = 8, .before = 8, .after = 3, .jump = 3})
    );
}

/// @brief it should give nothing for limits that no bit timing meets, such as the zeros
/// of an adapter that answers with garbage, or for no bitrate.
TEST(BitTimingTest, GivesNothingForBrokenLimits) {
    EXPECT_EQ(bit_timing(BXCAN, 0, 875), std::nullopt);
    EXPECT_EQ(bit_timing({.prescaler_step = 0}, 500'000, 875), std::nullopt);
    EXPECT_EQ(
        bit_timing({.clock = 48'000'000, .prescaler_max = 0}, 500'000, 875),
        std::nullopt
    );
    auto swapped = BXCAN;
    swapped.before_min = 12;
    swapped.before_max = 2;
    swapped.after_max = 64;
    EXPECT_EQ(bit_timing(swapped, 500'000, 875), std::nullopt);
    const TimingLimits widest{
        .clock = UINT32_MAX,
        .before_min = UINT32_MAX,
        .before_max = UINT32_MAX,
        .after_min = UINT32_MAX,
        .after_max = UINT32_MAX,
        .prescaler_max = UINT32_MAX,
    };
    EXPECT_EQ(bit_timing(widest, 1, 875), std::nullopt);
}
}
