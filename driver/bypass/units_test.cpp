// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <memory>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/unit/unit.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/units.h"

namespace driver::bypass {
namespace {
using synnax::framer::Units;

/// @returns a frame that holds series for each channel, in the unit that has no key.
x::telem::Frame
frame_of(const synnax::channel::Key channel, const std::vector<float> &samples) {
    return {channel, x::telem::Series(samples)};
}

/// @returns the frame that a reader in to gets when a writer in from writes frame.
x::telem::Frame read(const x::telem::Frame &frame, const Units &from, Units to) {
    Bus bus;
    auto sub = bus.subscribe(*frame.channels);
    bus.publish(frame, Origin(1, {}, from));
    Delivery next;
    EXPECT_TRUE(sub->try_pop(next));
    UnitReader(std::move(to)).convert(next.frame, next.units ? *next.units : Units{});
    return std::move(next.frame);
}
}

/// @brief it should give a reader the unit it reads, with the key of that unit.
TEST(UnitReaderTest, ConvertsIntoTheUnitOfTheReader) {
    const auto out = read(
        frame_of(5, {1, 50}),
        {{5, {.key = 2, .text = "bar"}}},
        {{5, {.key = 1, .text = "psi"}}}
    );
    const auto &series = out.series->at(0);
    EXPECT_EQ(series.unit_key, 1);
    EXPECT_EQ(series.data_type(), x::telem::FLOAT32_T);
    EXPECT_FLOAT_EQ(series.at<float>(0), 14.503774F);
    EXPECT_FLOAT_EQ(series.at<float>(1), 725.18869F);
}

/// @brief it should convert between two units that only a text names.
TEST(UnitReaderTest, ConvertsUnitsWithNoKey) {
    const auto out = read(
        frame_of(5, {2}),
        {{5, {.key = x::unit::NAMED_KEY, .text = "kPa"}}},
        {{5, {.key = x::unit::NAMED_KEY, .text = "Pa"}}}
    );
    EXPECT_FLOAT_EQ(out.series->at(0).at<float>(0), 2000);
}

/// @brief it should convert for one reader and leave the samples of another one, since
/// both hold the buffer that the writer wrote.
TEST(UnitReaderTest, LeavesTheSamplesOfOtherReaders) {
    Bus bus;
    auto psi = bus.subscribe({5});
    auto bar = bus.subscribe({5});
    const Units from{{5, {.key = 2, .text = "bar"}}};
    bus.publish(frame_of(5, {1}), Origin(1, {}, from));
    Delivery converted;
    ASSERT_TRUE(psi->try_pop(converted));
    UnitReader(
        {{5, {.key = 1, .text = "psi"}}}
    ).convert(converted.frame, *converted.units);
    Delivery same;
    ASSERT_TRUE(bar->try_pop(same));
    UnitReader(from).convert(same.frame, *same.units);
    EXPECT_FLOAT_EQ(converted.frame.series->at(0).at<float>(0), 14.503774F);
    EXPECT_FLOAT_EQ(same.frame.series->at(0).at<float>(0), 1);
    EXPECT_EQ(same.frame.series->at(0).unit_key, 2);
}

/// @brief it should convert only the channels in another unit, each by its own units.
TEST(UnitReaderTest, ConvertsEachChannelByItsOwnUnits) {
    auto frame = frame_of(5, {1});
    frame.emplace(6, x::telem::Series(std::vector<float>{2}));
    frame.emplace(7, x::telem::Series(std::vector<float>{3}));
    const auto out = read(
        frame,
        {{5, {.key = 1, .text = "V"}}, {6, {.key = 1, .text = "V"}}},
        {{5, {.key = 1, .text = "V"}},
         {6, {.key = 0, .text = "mV"}},
         {7, {.key = 0, .text = "mV"}}}
    );
    EXPECT_FLOAT_EQ(out.series->at(0).at<float>(0), 1);
    EXPECT_FLOAT_EQ(out.series->at(1).at<float>(0), 2000);
    EXPECT_FLOAT_EQ(out.series->at(2).at<float>(0), 3);
}

/// @brief it should give the samples of a channel that lost its unit as they are, and
/// say that they have none, to a reader in a unit only.
TEST(UnitReaderTest, SaysThatSamplesHaveNoUnit) {
    const auto unit_key = [](const synnax::channel::Unit &from, const Units &to) {
        const auto out = read(frame_of(5, {1}), {{5, from}}, to);
        EXPECT_FLOAT_EQ(out.series->at(0).at<float>(0), 1);
        return out.series->at(0).unit_key;
    };
    const Units psi{{5, {.key = 1, .text = "psi"}}};
    EXPECT_EQ(unit_key({.key = 2}, psi), x::unit::UNKNOWN_KEY);
    EXPECT_EQ(unit_key({.key = 0}, psi), 0);
    EXPECT_EQ(unit_key({.key = 2}, {{5, {.key = 3}}}), 2);
}

/// @brief it should give samples that do not convert as they are, with the key of
/// their own unit, so the reader can tell them apart.
TEST(UnitReaderTest, KeepsSamplesThatDoNotConvert) {
    for (const auto &[from, to]: std::vector<std::pair<std::string, std::string>>{
             {"psi", "psig"},
             {"counts", "psi"},
             {"psi", "counts"},
             {"psi", ""},
         }) {
        const auto out = read(
            frame_of(5, {1}),
            {{5, {.key = 2, .text = from}}},
            {{5, {.key = 1, .text = to}}}
        );
        EXPECT_FLOAT_EQ(out.series->at(0).at<float>(0), 1) << from << " to " << to;
        EXPECT_EQ(out.series->at(0).unit_key, 2) << from << " to " << to;
    }
}

/// @brief it should give the key of the reader, with the same numbers, when both keys
/// have one text, even a text that names no known unit.
TEST(UnitReaderTest, TakesTwoKeysWithOneTextAsOneUnit) {
    const auto out = read(
        frame_of(5, {1}),
        {{5, {.key = 2, .text = "counts"}}},
        {{5, {.key = 1, .text = "counts"}}}
    );
    EXPECT_FLOAT_EQ(out.series->at(0).at<float>(0), 1);
    EXPECT_EQ(out.series->at(0).unit_key, 1);
}

/// @brief it should compare by key, so a corrected label changes no number for a reader
/// that opened before the correction.
TEST(UnitReaderTest, KeepsTheNumbersOfOneKeyThroughACorrectedLabel) {
    const auto out = read(
        frame_of(5, {1}),
        {{5, {.key = 1, .text = "bar"}}},
        {{5, {.key = 1, .text = "psi"}}}
    );
    EXPECT_FLOAT_EQ(out.series->at(0).at<float>(0), 1);
    EXPECT_EQ(out.series->at(0).unit_key, 1);
}

/// @brief it should give a reader from before the channel had a unit the first unit of
/// the channel, also when the first frame that it gets is in a later one.
TEST(UnitReaderTest, ReadsInTheFirstUnitWithNoUnitOfItsOwn) {
    UnitReader reader({{5, {}}});
    const auto read_in = [&](const synnax::channel::Unit &unit) {
        auto frame = frame_of(5, {1});
        const Units from{{5, unit}};
        reader.convert(frame, from);
        return std::pair{
            frame.series->at(0).at<float>(0),
            frame.series->at(0).unit_key
        };
    };
    const synnax::channel::Unit bar{
        .key = 2,
        .text = "bar",
        .first_key = 1,
        .first_text = "psi"
    };
    const synnax::channel::Unit psi{
        .key = 1,
        .text = "psi",
        .first_key = 1,
        .first_text = "psi"
    };
    auto [value, key] = read_in(bar);
    EXPECT_FLOAT_EQ(value, 14.503774F);
    EXPECT_EQ(key, 1);
    std::tie(value, key) = read_in(psi);
    EXPECT_FLOAT_EQ(value, 1);
    std::tie(value, key) = read_in(bar);
    EXPECT_FLOAT_EQ(value, 14.503774F);
}

/// @brief it should convert a new unit of a channel by that unit, not by the last one.
TEST(UnitReaderTest, FollowsAWriterInAnotherUnit) {
    UnitReader reader({{5, {.key = 0, .text = "V"}}});
    const auto read_in = [&](const synnax::channel::Unit &unit) {
        auto frame = frame_of(5, {1});
        const Units from{{5, unit}};
        reader.convert(frame, from);
        return frame.series->at(0).at<float>(0);
    };
    EXPECT_FLOAT_EQ(read_in({.key = 1, .text = "mV"}), 0.001F);
    EXPECT_FLOAT_EQ(read_in({.key = 2, .text = "kV"}), 1000);
    EXPECT_FLOAT_EQ(read_in({.key = 1, .text = "mV"}), 0.001F);
}

/// @brief it should widen an integer series to float64, as the Core does.
TEST(UnitReaderTest, WidensIntegers) {
    const auto out = read(
        {5, x::telem::Series(std::vector<std::int16_t>{4700})},
        {{5, {.key = 1, .text = "mV"}}},
        {{5, {.key = 0, .text = "V"}}}
    );
    EXPECT_EQ(out.series->at(0).data_type(), x::telem::FLOAT64_T);
    EXPECT_DOUBLE_EQ(out.series->at(0).at<double>(0), 4.7);
}

/// @brief it should leave text as it is, since it measures nothing, with the key of the
/// reader.
TEST(UnitReaderTest, LeavesText) {
    const auto out = read(
        {5, x::telem::Series(std::vector<std::string>{"on"})},
        {{5, {.key = 1, .text = "mV"}}},
        {{5, {.key = 0, .text = "V"}}}
    );
    EXPECT_EQ(out.series->at(0).strings(), (std::vector<std::string>{"on"}));
    EXPECT_EQ(out.series->at(0).unit_key, 0);
}

/// @brief it should give a frame of a writer that names no unit as it is, and say that
/// nobody knows its unit.
TEST(UnitReaderTest, LeavesAWriterThatNamesNoUnit) {
    const auto out = read(frame_of(5, {1}), {}, {{5, {.key = 1, .text = "psi"}}});
    EXPECT_FLOAT_EQ(out.series->at(0).at<float>(0), 1);
    EXPECT_EQ(out.series->at(0).unit_key, x::unit::UNKNOWN_KEY);
}

/// @brief it should give a reader that names no unit the unit that the writer named.
TEST(UnitReaderTest, GivesTheKeyOfTheWriterToAReaderThatNamesNone) {
    const auto out = read(frame_of(5, {1}), {{5, {.key = 3, .text = "psi"}}}, {});
    EXPECT_FLOAT_EQ(out.series->at(0).at<float>(0), 1);
    EXPECT_EQ(out.series->at(0).unit_key, 3);
}
}
