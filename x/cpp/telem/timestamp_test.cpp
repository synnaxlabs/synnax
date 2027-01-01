// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <map>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/json/json.h"
#include "x/cpp/telem/timestamp.h"

namespace x::telem {
/// @brief - it should initialize a timestamp from a long.
TEST(TimestampTests, testConstructor) {
    const auto ts = Timestamp(5);
    ASSERT_EQ(ts.nanoseconds(), 5);
}

/// @brief it should make a timestamp from a timespan at compile time.
TEST(TimestampTests, testConstant) {
    static_assert((Timestamp(SECOND) + MILLISECOND).nanoseconds() == 1'001'000'000);
}

/// @brief it should add two timestamps together.
TEST(TimestampTests, testAddition) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    const auto ts3 = ts + ts2;
    ASSERT_EQ(ts3.nanoseconds(), 10);
}

/// @brief it should subtract two timestamps.
TEST(TimestampTests, testSubtraction) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    const auto ts3 = ts - ts2;
    ASSERT_EQ(ts3.nanoseconds(), 0);
}

/// @brief it should multiply two timestamps.
TEST(TimestampTests, testMultiplication) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    const auto ts3 = ts * ts2;
    ASSERT_EQ(ts3.nanoseconds(), 25);
}

/// @brief it should divide two timestamps.
TEST(TimestampTests, testDivision) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    const auto ts3 = ts / ts2;
    ASSERT_EQ(ts3.nanoseconds(), 1);
}

/// @brief it should compare two timestamps for equality.
TEST(TimestampTests, testEquality) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    ASSERT_TRUE(ts == ts2);
}

/// @brief it should compare two timestamps for inequality.
TEST(TimestampTests, testInequality) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(6);
    ASSERT_TRUE(ts != ts2);
}

/// @brief it should compare two timestamps with less than.
TEST(TimestampTests, testLessThan) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(6);
    ASSERT_TRUE(ts < ts2);
}

/// @brief it should compare two timestamps with less than or equal.
TEST(TimestampTests, testLessThanEqual) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    ASSERT_TRUE(ts <= ts2);
}

/// @brief it should compare two timestamps with greater than.
TEST(TimestampTests, testGreaterThan) {
    const auto ts = Timestamp(6);
    const auto ts2 = Timestamp(5);
    ASSERT_TRUE(ts > ts2);
}

/// @brief it should compare two timestamps with greater than or equal.
TEST(TimestampTests, testGreaterThanEqual) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    ASSERT_TRUE(ts >= ts2);
}

/// @brief it should calculate modulo of two timestamps.
TEST(TimestampTests, testModulo) {
    const auto ts = Timestamp(5);
    const auto ts2 = Timestamp(2);
    const auto ts3 = ts % ts2;
    ASSERT_EQ(ts3.nanoseconds(), 1);
}

/// @brief it should add and assign timestamps.
TEST(TimestampTests, testAdditionAssignment) {
    auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    ts += ts2;
    ASSERT_EQ(ts.nanoseconds(), 10);
}

/// @brief it should subtract and assign timestamps.
TEST(TimestampTests, testSubtractionAssignment) {
    auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    ts -= ts2;
    ASSERT_EQ(ts.nanoseconds(), 0);
}

/// @brief it should multiply and assign timestamps.
TEST(TimestampTests, testMultiplicationAssignment) {
    auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    ts *= ts2;
    ASSERT_EQ(ts.nanoseconds(), 25);
}

/// @brief it should divide and assign timestamps.
TEST(TimestampTests, testDivisionAssignment) {
    auto ts = Timestamp(5);
    const auto ts2 = Timestamp(5);
    ts /= ts2;
    ASSERT_EQ(ts.nanoseconds(), 1);
}

/// @brief it should calculate modulo and assign timestamps.
TEST(TimestampTests, testModuloAssignment) {
    auto ts = Timestamp(5);
    const auto ts2 = Timestamp(2);
    ts %= ts2;
    ASSERT_EQ(ts.nanoseconds(), 1);
}

/// @brief it should return microseconds since epoch.
TEST(TimestampTests, testMicroseconds) {
    const auto ts = Timestamp(1234567890000000000LL);
    ASSERT_DOUBLE_EQ(ts.microseconds(), 1234567890000000.0);
}

/// @brief it should return fractional microseconds for sub-microsecond values.
TEST(TimestampTests, testMicrosecondsFractional) {
    const auto ts = Timestamp(1500);
    ASSERT_DOUBLE_EQ(ts.microseconds(), 1.5);
}

/// @brief it should return zero microseconds for epoch.
TEST(TimestampTests, testMicrosecondsZero) {
    const auto ts = Timestamp(0);
    ASSERT_DOUBLE_EQ(ts.microseconds(), 0.0);
}

/// @brief it should return negative microseconds.
TEST(TimestampTests, testMicrosecondsNegative) {
    const auto ts = Timestamp(-1500);
    ASSERT_DOUBLE_EQ(ts.microseconds(), -1.5);
}

/// @brief it should return milliseconds since epoch.
TEST(TimestampTests, testMilliseconds) {
    const auto ts = Timestamp(1234567890000000000LL);
    ASSERT_DOUBLE_EQ(ts.milliseconds(), 1234567890000.0);
}

/// @brief it should return fractional milliseconds for sub-millisecond values.
TEST(TimestampTests, testMillisecondsFractional) {
    const auto ts = Timestamp(1500000);
    ASSERT_DOUBLE_EQ(ts.milliseconds(), 1.5);
}

/// @brief it should return zero milliseconds for epoch.
TEST(TimestampTests, testMillisecondsZero) {
    const auto ts = Timestamp(0);
    ASSERT_DOUBLE_EQ(ts.milliseconds(), 0.0);
}

/// @brief it should return negative milliseconds.
TEST(TimestampTests, testMillisecondsNegative) {
    const auto ts = Timestamp(-1500000);
    ASSERT_DOUBLE_EQ(ts.milliseconds(), -1.5);
}

/// @brief it should return seconds since epoch.
TEST(TimestampTests, testSeconds) {
    const auto ts = Timestamp(1234567890000000000LL);
    ASSERT_DOUBLE_EQ(ts.seconds(), 1234567890.0);
}

/// @brief it should return fractional seconds for sub-second values.
TEST(TimestampTests, testSecondsFractional) {
    const auto ts = Timestamp(1500000000LL);
    ASSERT_DOUBLE_EQ(ts.seconds(), 1.5);
}

/// @brief it should return zero seconds for epoch.
TEST(TimestampTests, testSecondsZero) {
    const auto ts = Timestamp(0);
    ASSERT_DOUBLE_EQ(ts.seconds(), 0.0);
}

/// @brief it should return negative seconds.
TEST(TimestampTests, testSecondsNegative) {
    const auto ts = Timestamp(-500000000LL);
    ASSERT_DOUBLE_EQ(ts.seconds(), -0.5);
}

/// @brief it should return ISO 8601 string for epoch.
TEST(TimestampTests, testISO8601Epoch) {
    const auto ts = Timestamp(0);
    ASSERT_EQ(ts.iso8601(), "1970-01-01T00:00:00Z");
}

/// @brief it should return ISO 8601 string for a known date.
TEST(TimestampTests, testISO8601KnownDate) {
    const auto ts = Timestamp(1000000000000000000LL);
    ASSERT_EQ(ts.iso8601(), "2001-09-09T01:46:40Z");
}

/// @brief it should include fractional seconds in ISO 8601 output.
TEST(TimestampTests, testISO8601Fractional) {
    const auto ts = Timestamp(1500000000LL);
    ASSERT_EQ(ts.iso8601(), "1970-01-01T00:00:01.5Z");
}

/// @brief it should preserve nanosecond precision in ISO 8601 output.
TEST(TimestampTests, testISO8601Nanoseconds) {
    const auto ts = Timestamp(1000000001);
    ASSERT_EQ(ts.iso8601(), "1970-01-01T00:00:01.000000001Z");
}

/// @brief it should return ISO 8601 string for a negative timestamp.
TEST(TimestampTests, testISO8601Negative) {
    const auto ts = Timestamp(-1000000000000000000LL);
    ASSERT_EQ(ts.iso8601(), "1938-04-24T22:13:20Z");
}

/// @brief it should print an offset east or west of UTC instead of Z.
TEST(TimestampTests, testISO8601WithAnOffset) {
    const auto ts = Timestamp(1'772'895'845'250'000'000);
    ASSERT_EQ(ts.iso8601(-7 * 3600), "2026-03-07T08:04:05.25-07:00");
    ASSERT_EQ(
        Timestamp(1'772'895'845'000'000'000).iso8601(19'800),
        "2026-03-07T20:34:05+05:30"
    );
    ASSERT_EQ(ts.iso8601(0), "2026-03-07T15:04:05.25Z");
}

/// @brief it should drop the seconds of an offset, as Go does.
TEST(TimestampTests, testISO8601DropsTheSecondsOfAnOffset) {
    // Denver's local mean time on January 1, 1800 was UTC-6:59:56.
    ASSERT_EQ(
        Timestamp(-5'364'662'400'000'000'000).iso8601(-25'196),
        "1799-12-31T17:00:04-06:59"
    );
}

/// @brief it should print a large offset at the ends of the timestamp range.
TEST(TimestampTests, testISO8601WithAnOffsetAtTheEndsOfTheRange) {
    ASSERT_EQ(
        Timestamp(INT64_MAX).iso8601(14 * 3600),
        "2262-04-12T13:47:16.854775807+14:00"
    );
    ASSERT_EQ(
        Timestamp(INT64_MIN).iso8601(-12 * 3600),
        "1677-09-20T12:12:43.145224192-12:00"
    );
}

/// @brief it should format the ends of the timestamp range without overflow.
TEST(TimestampTests, testISO8601EndsOfTheRange) {
    ASSERT_EQ(Timestamp(INT64_MIN).iso8601(), "1677-09-21T00:12:43.145224192Z");
    ASSERT_EQ(Timestamp(INT64_MAX).iso8601(), "2262-04-11T23:47:16.854775807Z");
    ASSERT_EQ(Timestamp(-1).iso8601(), "1969-12-31T23:59:59.999999999Z");
}

/// @brief it should add a scalar nanosecond count to a Timestamp.
TEST(TimestampInt64Tests, testAddition) {
    const auto ts = Timestamp(5);
    const auto result = ts + std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 8);
}

/// @brief it should add a Timestamp to a scalar nanosecond count.
TEST(TimestampInt64Tests, testAdditionFriend) {
    const auto ts = Timestamp(5);
    const auto result = std::int64_t{3} + ts;
    ASSERT_EQ(result.nanoseconds(), 8);
}

/// @brief it should subtract a scalar nanosecond count from a Timestamp.
TEST(TimestampInt64Tests, testSubtraction) {
    const auto ts = Timestamp(5);
    const auto result = ts - std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 2);
}

/// @brief it should subtract a Timestamp from a scalar, returning a TimeSpan.
TEST(TimestampInt64Tests, testSubtractionFriend) {
    const auto ts = Timestamp(3);
    const TimeSpan result = std::int64_t{5} - ts;
    ASSERT_EQ(result.nanoseconds(), 2);
}

/// @brief it should multiply a Timestamp by a scalar.
TEST(TimestampInt64Tests, testMultiplication) {
    const auto ts = Timestamp(5);
    const auto result = ts * std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 15);
}

/// @brief it should multiply a scalar by a Timestamp.
TEST(TimestampInt64Tests, testMultiplicationFriend) {
    const auto ts = Timestamp(5);
    const auto result = std::int64_t{3} * ts;
    ASSERT_EQ(result.nanoseconds(), 15);
}

/// @brief it should divide a Timestamp by a scalar.
TEST(TimestampInt64Tests, testDivision) {
    const auto ts = Timestamp(15);
    const auto result = ts / std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 5);
}

/// @brief it should divide a scalar by a Timestamp.
TEST(TimestampInt64Tests, testDivisionFriend) {
    const auto ts = Timestamp(3);
    const auto result = std::int64_t{15} / ts;
    ASSERT_EQ(result.nanoseconds(), 5);
}

/// @brief it should compute modulo of a Timestamp by a scalar.
TEST(TimestampInt64Tests, testModulo) {
    const auto ts = Timestamp(7);
    const auto result = ts % std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 1);
}

/// @brief it should compute modulo of a scalar by a Timestamp.
TEST(TimestampInt64Tests, testModuloFriend) {
    const auto ts = Timestamp(3);
    const auto result = std::int64_t{7} % ts;
    ASSERT_EQ(result.nanoseconds(), 1);
}

/// @brief it should add and assign a scalar to a Timestamp.
TEST(TimestampInt64Tests, testAdditionAssignment) {
    auto ts = Timestamp(5);
    ts += std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 8);
}

/// @brief it should subtract and assign a scalar to a Timestamp.
TEST(TimestampInt64Tests, testSubtractionAssignment) {
    auto ts = Timestamp(5);
    ts -= std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 2);
}

/// @brief it should multiply and assign a scalar to a Timestamp.
TEST(TimestampInt64Tests, testMultiplicationAssignment) {
    auto ts = Timestamp(5);
    ts *= std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 15);
}

/// @brief it should divide and assign a scalar to a Timestamp.
TEST(TimestampInt64Tests, testDivisionAssignment) {
    auto ts = Timestamp(15);
    ts /= std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 5);
}

/// @brief it should compute modulo and assign a scalar to a Timestamp.
TEST(TimestampInt64Tests, testModuloAssignment) {
    auto ts = Timestamp(7);
    ts %= std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 1);
}

/// @brief it should compare a Timestamp to a scalar for equality.
TEST(TimestampInt64Tests, testEquality) {
    const auto ts = Timestamp(5);
    ASSERT_TRUE(ts == std::int64_t{5});
    ASSERT_FALSE(ts == std::int64_t{6});
}

/// @brief it should compare a Timestamp to a scalar for inequality.
TEST(TimestampInt64Tests, testInequality) {
    const auto ts = Timestamp(5);
    ASSERT_TRUE(ts != std::int64_t{6});
    ASSERT_FALSE(ts != std::int64_t{5});
}

/// @brief it should compare a Timestamp to a scalar with less than.
TEST(TimestampInt64Tests, testLessThan) {
    const auto ts = Timestamp(5);
    ASSERT_TRUE(ts < std::int64_t{6});
    ASSERT_FALSE(ts < std::int64_t{5});
}

/// @brief it should compare a Timestamp to a scalar with greater than.
TEST(TimestampInt64Tests, testGreaterThan) {
    const auto ts = Timestamp(5);
    ASSERT_TRUE(ts > std::int64_t{4});
    ASSERT_FALSE(ts > std::int64_t{5});
}

/// @brief it should compare a Timestamp to a scalar with less than or equal.
TEST(TimestampInt64Tests, testLessThanEqual) {
    const auto ts = Timestamp(5);
    ASSERT_TRUE(ts <= std::int64_t{5});
    ASSERT_TRUE(ts <= std::int64_t{6});
    ASSERT_FALSE(ts <= std::int64_t{4});
}

/// @brief it should compare a Timestamp to a scalar with greater than or equal.
TEST(TimestampInt64Tests, testGreaterThanEqual) {
    const auto ts = Timestamp(5);
    ASSERT_TRUE(ts >= std::int64_t{5});
    ASSERT_TRUE(ts >= std::int64_t{4});
    ASSERT_FALSE(ts >= std::int64_t{6});
}

/// @brief it should return true only for the maximum timestamp.
TEST(TimestampTests, testIsMax) {
    ASSERT_TRUE(Timestamp::max().is_max());
    ASSERT_FALSE(Timestamp(Timestamp::max().nanoseconds() - 1).is_max());
    ASSERT_FALSE(Timestamp::zero().is_max());
}

/// @brief it should serialize to JSON as a number of nanoseconds, alone, in a list, and
/// in a map.
TEST(TimestampTests, testJSON) {
    const x::json::json j = Timestamp(5);
    EXPECT_EQ(j, x::json::json(5));
    EXPECT_EQ(Timestamp::parse(x::json::Parser(j)), Timestamp(5));
    const x::json::json list = std::vector{Timestamp(5), Timestamp(7)};
    EXPECT_EQ(list, x::json::json::parse("[5, 7]"));
    const x::json::json map = std::map<std::string, Timestamp>{{"a", Timestamp(5)}};
    EXPECT_EQ(map, x::json::json::parse(R"({"a": 5})"));
}
}
