// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/stl/channels/state.h"

/// Mirrors arc/go/stl/channels/unread_test.go.
namespace arc::stl::channels {
namespace {
using Doubles = std::vector<double>;

/// @brief runs function nodes over channels 1 and 2 of 64-bit floats.
class UnreadTest : public testing::Test {
protected:
    State state{
        {{.key = 1, .data_type = x::telem::FLOAT64_T, .name = "fast"},
         {.key = 2, .data_type = x::telem::FLOAT64_T, .name = "other"}},
        {}
    };

    void ingest(const types::ChannelKey key, x::telem::Series data) {
        this->state.ingest(x::telem::Frame(key, std::move(data)));
    }

    /// @brief ingests data for key in a cycle that runs no reader.
    void cycle(const types::ChannelKey key, x::telem::Series data) {
        this->ingest(key, std::move(data));
        this->state.clear_reads(x::telem::Timestamp(1));
    }

    /// @brief ingests n samples for key in a cycle that runs no reader.
    void cycle_many(const types::ChannelKey key, const size_t n) {
        this->cycle(key, x::telem::Series(Doubles(n)));
    }

    /// @brief runs node, which reads key once.
    x::telem::Series read(const std::string &node, const types::ChannelKey key) {
        this->state.set_node(node);
        this->state.start_run();
        return ASSERT_NIL_P(this->state.read_new(key, x::telem::FLOAT64_T));
    }

    Doubles values(const std::string &node, const types::ChannelKey key) {
        return this->read(node, key).values<double>();
    }
};

/// @brief 4 MiB of 64-bit floats, a quarter of the limit.
constexpr size_t QUARTER = MAX_UNREAD_BYTES / 4 / sizeof(double);
}

/// @brief it should give each run the samples since the last one of its node.
TEST_F(UnreadTest, GivesTheSamplesSinceTheLastRunOfTheNode) {
    EXPECT_TRUE(values("a", 1).empty());
    cycle(1, x::telem::Series(1.0));
    cycle(1, x::telem::Series(2.0));
    EXPECT_TRUE(values("b", 1).empty());
    cycle(1, x::telem::Series(3.0));
    EXPECT_EQ(values("a", 1), (Doubles{1, 2, 3}));
    EXPECT_TRUE(values("a", 1).empty());
    EXPECT_EQ(values("b", 1), (Doubles{3}));
}

/// @brief it should give each read of one run the same samples.
TEST_F(UnreadTest, GivesEachReadOfARunTheSameSamples) {
    state.set_node("a");
    state.start_run();
    ingest(1, x::telem::Series(Doubles{1, 2}));
    for (int i = 0; i < 2; i++) {
        auto got = ASSERT_NIL_P(state.read_new(1, x::telem::FLOAT64_T));
        EXPECT_EQ(got.values<double>(), (Doubles{1, 2}));
        // A program can change what it read.
        got.set(0, 9.0);
    }
    state.start_run();
    EXPECT_TRUE(ASSERT_NIL_P(state.read_new(1, x::telem::FLOAT64_T)).empty());
}

/// @brief it should give the first run the samples since the last clear_reads.
TEST_F(UnreadTest, GivesTheFirstRunTheSamplesOfItsCycle) {
    cycle(1, x::telem::Series(1.0));
    ingest(1, x::telem::Series(2.0));
    ingest(1, x::telem::Series(3.0));
    EXPECT_EQ(values("a", 1), (Doubles{2, 3}));
}

/// @brief it should keep a position for each channel of a node.
TEST_F(UnreadTest, KeepsAPositionForEachChannel) {
    read("a", 1);
    read("a", 2);
    cycle(1, x::telem::Series(1.0));
    cycle(2, x::telem::Series(2.0));
    EXPECT_EQ(values("a", 2), (Doubles{2}));
    EXPECT_EQ(values("a", 1), (Doubles{1}));
}

/// @brief it should convert the samples of an earlier data type.
TEST_F(UnreadTest, ConvertsTheSamplesOfAnEarlierType) {
    read("a", 1);
    cycle(1, x::telem::Series(std::vector<std::int32_t>{1, 2}));
    cycle(1, x::telem::Series(3.5));
    EXPECT_EQ(values("a", 1), (Doubles{1, 2, 3.5}));
}

/// @brief it should join the samples of several series of strings.
TEST_F(UnreadTest, JoinsStrings) {
    ingest(2, x::telem::Series(std::vector<std::string>{"a", ""}));
    ingest(2, x::telem::Series(std::string("bc")));
    state.set_node("a");
    state.start_run();
    EXPECT_EQ(
        ASSERT_NIL_P(state.read_new(2, x::telem::STRING_T)).strings(),
        (std::vector<std::string>{"a", "", "bc"})
    );
}

/// @brief it should fail once for samples that do not convert, then go on.
TEST_F(UnreadTest, FailsOnceForSamplesThatDoNotConvert) {
    read("a", 1);
    cycle(1, x::telem::Series(1.0));
    cycle(1, x::telem::Series(std::string("a")));
    state.set_node("a");
    state.start_run();
    ASSERT_OCCURRED_AS_P(
        state.read_new(1, x::telem::FLOAT64_T),
        x::telem::CONVERSION_ERROR
    );
    cycle(1, x::telem::Series(2.0));
    EXPECT_EQ(values("a", 1), (Doubles{2}));
}

/// @brief it should start again after clear_node, and keep the position of other nodes.
TEST_F(UnreadTest, StartsAgainAfterClearNode) {
    read("a", 1);
    read("b", 1);
    cycle(1, x::telem::Series(1.0));
    state.clear_node("a");
    cycle(1, x::telem::Series(2.0));
    EXPECT_TRUE(values("a", 1).empty());
    EXPECT_EQ(values("b", 1), (Doubles{1, 2}));
}

/// @brief it should forget each reader at a reset.
TEST_F(UnreadTest, StartsAgainAfterAReset) {
    read("a", 1);
    cycle(1, x::telem::Series(1.0));
    state.reset();
    ingest(1, x::telem::Series(2.0));
    EXPECT_EQ(values("a", 1), (Doubles{2}));
}

/// @brief it should drop the oldest series past MAX_UNREAD and record one skip.
TEST_F(UnreadTest, DropsTheOldestSeriesPastTheCount) {
    read("a", 1);
    for (size_t i = 0; i < MAX_UNREAD; i++)
        cycle(1, x::telem::Series(static_cast<double>(i)));
    EXPECT_TRUE(state.take_skips().empty());
    for (size_t i = 0; i < 3; i++)
        cycle(1, x::telem::Series(static_cast<double>(MAX_UNREAD + i)));
    const auto skips = state.take_skips();
    ASSERT_EQ(skips.size(), 1);
    EXPECT_EQ(skips[0].key, 1);
    EXPECT_EQ(skips[0].name, "fast");
    EXPECT_TRUE(skips[0].unread);
    const auto got = values("a", 1);
    ASSERT_EQ(got.size(), MAX_UNREAD);
    EXPECT_EQ(got.front(), 3);
    EXPECT_EQ(got.back(), MAX_UNREAD + 2);
}

/// @brief it should bound the bytes of all channels and keep the newest series.
TEST_F(UnreadTest, DropsTheOldestSeriesPastTheBytesOfTheProgram) {
    read("a", 1);
    read("a", 2);
    for (const types::ChannelKey key: {2, 2, 1, 1})
        cycle_many(key, QUARTER);
    EXPECT_TRUE(state.take_skips().empty());
    cycle(1, x::telem::Series(1.0));
    EXPECT_EQ(state.take_skips().size(), 1);
    EXPECT_EQ(read("a", 1).size(), QUARTER + 1);
    EXPECT_EQ(read("a", 2).size(), 2 * QUARTER);
    // The samples that each reader took count nothing.
    for (int i = 0; i < 4; i++)
        cycle_many(1, QUARTER);
    EXPECT_EQ(read("a", 1).size(), 4 * QUARTER);
    // One series that passes the limit alone stays.
    cycle_many(1, 5 * QUARTER);
    EXPECT_EQ(read("a", 1).size(), 5 * QUARTER);
    EXPECT_TRUE(state.take_skips().empty());
}

/// @brief it should drop the samples of the channel that holds the most bytes.
TEST_F(UnreadTest, DropsTheSamplesOfTheChannelWithTheMostBytes) {
    read("slow", 1);
    read("a", 2);
    for (int i = 0; i < 4; i++)
        cycle_many(1, QUARTER);
    for (const double v: {1.0, 2.0, 3.0})
        cycle(2, x::telem::Series(v));
    const auto skips = state.take_skips();
    ASSERT_EQ(skips.size(), 1);
    EXPECT_EQ(skips[0].key, 1);
    EXPECT_EQ(values("a", 2), (Doubles{1, 2, 3}));
    EXPECT_EQ(read("slow", 1).size(), 3 * QUARTER);
}

/// @brief it should count nothing for a node that clear_node forgot.
TEST_F(UnreadTest, KeepsNothingAfterClearNode) {
    read("a", 1);
    for (int i = 0; i < 4; i++)
        cycle_many(1, QUARTER);
    state.clear_node("a");
    read("a", 2);
    for (int i = 0; i < 4; i++)
        cycle_many(2, QUARTER);
    EXPECT_TRUE(state.take_skips().empty());
}

}
