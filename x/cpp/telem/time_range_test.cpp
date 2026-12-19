// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/telem/time_range.h"
#include "x/cpp/testutil/testutil.h"

namespace x::telem {
/// @brief it should check if a timestamp is contained within a time range.
TEST(TimeRangeTests, testContains) {
    const auto tr = TimeRange(5, 10);
    const auto ts = Timestamp(7);
    ASSERT_TRUE(tr.contains(ts));
}

/// @brief it should check if a time range is contained within another time range.
TEST(TimeRangeTests, testContainsRange) {
    const auto tr = TimeRange(5, 10);
    const auto tr2 = TimeRange(6, 9);
    ASSERT_TRUE(tr.contains(tr2));
}

/// @brief it should return true for equal time ranges.
TEST(TimeRangeTests, testEqualOperatorEqual) {
    const auto tr = TimeRange(5, 10);
    const auto tr2 = TimeRange(5, 10);
    ASSERT_TRUE(tr == tr2);
}

/// @brief it should return false for unequal time ranges.
TEST(TimeRangeTests, testEqualOperatorNotEqual) {
    const auto tr = TimeRange(5, 10);
    const auto tr2 = TimeRange(5, 11);
    ASSERT_FALSE(tr == tr2);
}

/// @brief it should return false for the not-equal operator on equal time ranges.
TEST(TimeRangetests, testNotEqualOperatorEqual) {
    const auto tr = TimeRange(5, 10);
    const auto tr2 = TimeRange(5, 10);
    ASSERT_FALSE(tr != tr2);
}

/// @brief it should return true for the not-equal operator on unequal time ranges.
TEST(TimeRangeTests, testNotEqualOperatorNotEqual) {
    const auto tr = TimeRange(5, 10);
    const auto tr2 = TimeRange(5, 11);
    ASSERT_TRUE(tr != tr2);
}

/// @brief it should round-trip a time range through JSON.
TEST(TimeRangeTests, testJSON) {
    const auto tr = TimeRange(5, 10);
    const auto j = tr.to_json();
    EXPECT_EQ(j["start"], 5);
    EXPECT_EQ(j["end"], 10);
    x::json::Parser parser(j);
    EXPECT_EQ(TimeRange::parse(parser), tr);
    ASSERT_NIL(parser.error());
}

/// @brief it should parse a time range whose bounds are strings.
TEST(TimeRangeTests, testParseStrings) {
    x::json::Parser parser(x::json::json{{"start", "5"}, {"end", "10"}});
    EXPECT_EQ(TimeRange::parse(parser), TimeRange(5, 10));
    ASSERT_NIL(parser.error());
}

/// @brief it should report a missing bound.
TEST(TimeRangeTests, testParseMissing) {
    x::json::Parser parser(x::json::json{{"start", 5}});
    TimeRange::parse(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
}

/// @brief it should return true only when the end is the maximum timestamp.
TEST(TimeRangeTests, testIsOpenEnded) {
    ASSERT_TRUE(TimeRange(Timestamp::zero(), Timestamp::max()).is_open_ended());
    ASSERT_TRUE(TimeRange(Timestamp::max(), Timestamp::max()).is_open_ended());
    const auto closed = Timestamp(Timestamp::max().nanoseconds() - 1);
    ASSERT_FALSE(TimeRange(Timestamp::zero(), closed).is_open_ended());
    ASSERT_FALSE(TimeRange(0, 0).is_open_ended());
}
}
