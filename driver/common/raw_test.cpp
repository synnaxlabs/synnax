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
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/common/raw.h"

namespace driver::common {
namespace {
/// @brief returns an input that fills a channel of type dt and saves its readings to a
/// channel of type raw_dt, whose key is 10 times key.
Input saved(
    const synnax::channel::Key key,
    const x::telem::DataType &dt,
    const x::telem::DataType &raw_dt,
    const bool raw_virtual = false
) {
    return {
        .ch = {.key = key, .data_type = dt},
        .raw_ch = synnax::channel::Channel{
            .key = key * 10,
            .data_type = raw_dt,
            .is_virtual = raw_virtual,
        },
    };
}
}

/// @brief it should add a copy of the readings that a channel saves, which keeps them
/// when the readings change, and leave the other inputs alone.
TEST(TestRawCopier, testCopiesTheReadingsThatAChannelSaves) {
    const RawCopier copier({
        saved(1, x::telem::FLOAT64_T, x::telem::FLOAT64_T),
        {.ch = {.key = 2, .data_type = x::telem::FLOAT64_T}},
    });
    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(std::vector{1.5, 2.5}));
    fr.emplace(2, x::telem::Series(std::vector{3.5, 4.5}));
    copier.copy(fr);
    ASSERT_EQ(fr.size(), 3);
    EXPECT_EQ(fr.channels->at(2), 10);
    fr.series->at(0).sub_inplace(1.5);
    EXPECT_EQ(fr.series->at(0).values<double>(), (std::vector{0.0, 1.0}));
    EXPECT_EQ(fr.series->at(2).values<double>(), (std::vector{1.5, 2.5}));
}

/// @brief it should copy the readings in the type of the channel that saves them.
TEST(TestRawCopier, testConvertsTheCopy) {
    const RawCopier copier({
        saved(1, x::telem::INT16_T, x::telem::FLOAT64_T),
        saved(2, x::telem::FLOAT64_T, x::telem::FLOAT32_T),
        saved(3, x::telem::FLOAT32_T, x::telem::FLOAT64_T),
        saved(4, x::telem::UINT8_T, x::telem::UINT8_T),
    });
    x::telem::Frame fr(4);
    fr.emplace(1, x::telem::Series(std::vector<std::int16_t>{-3, 7}));
    fr.emplace(2, x::telem::Series(std::vector{0.5, 1e300}));
    fr.emplace(3, x::telem::Series(std::vector{0.25F, std::nanf("")}));
    fr.emplace(4, x::telem::Series(std::vector<std::uint8_t>{1, 255}));
    copier.copy(fr);
    ASSERT_EQ(fr.size(), 8);
    EXPECT_EQ(fr.series->at(4).values<double>(), (std::vector{-3.0, 7.0}));
    EXPECT_EQ(
        fr.series->at(5).values<float>(),
        (std::vector{0.5F, std::numeric_limits<float>::max()})
    );
    EXPECT_EQ(fr.series->at(6).at<double>(0), 0.25);
    EXPECT_TRUE(std::isnan(fr.series->at(6).at<double>(1)));
    EXPECT_EQ(
        fr.series->at(7).values<std::uint8_t>(),
        (std::vector<std::uint8_t>{1, 255})
    );
}

/// @brief it should save nothing for an input that is not in the frame, such as a field
/// of a message that did not arrive.
TEST(TestRawCopier, testSkipsAnInputWithNoReadings) {
    const RawCopier copier({
        saved(1, x::telem::FLOAT64_T, x::telem::FLOAT64_T),
        saved(2, x::telem::FLOAT64_T, x::telem::FLOAT64_T),
    });
    x::telem::Frame fr(2, x::telem::Series(1.5));
    copier.copy(fr);
    ASSERT_EQ(fr.size(), 2);
    EXPECT_EQ(fr.at<double>(20, 0), 1.5);
}

/// @brief it should write each channel that saves readings in its own type, and time a
/// stored one with the channel of its input.
TEST(TestAddRawChannels, testJoinsTheTimeGroupOfTheInput) {
    synnax::framer::WriterConfig cfg{
        .channels = {1, 2, 3},
        .time_groups = {{1}, {2, 3}},
    };
    add_raw_channels(
        cfg,
        {
            {.ch = {.key = 1, .data_type = x::telem::FLOAT64_T}},
            saved(2, x::telem::INT16_T, x::telem::FLOAT64_T),
            saved(3, x::telem::FLOAT32_T, x::telem::FLOAT32_T, true),
        }
    );
    using Keys = std::vector<synnax::channel::Key>;
    EXPECT_EQ(cfg.channels, (Keys{1, 2, 3, 20, 30}));
    EXPECT_EQ(cfg.time_groups, (std::vector<Keys>{{1}, {2, 3, 20}}));
    EXPECT_EQ(cfg.data_types.size(), 2);
    EXPECT_EQ(cfg.data_types.at(20), x::telem::FLOAT64_T);
    EXPECT_EQ(cfg.data_types.at(30), x::telem::FLOAT32_T);
}
}
