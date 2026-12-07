// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/telem/timestamp.h"

namespace x::telem {
/// @brief - it should initialize a timestamp from a long.
TEST(TimeStampTests, testConstructor) {
    const auto ts = TimeStamp(5);
    ASSERT_EQ(ts.nanoseconds(), 5);
}

/// @brief it should add two timestamps together.
TEST(TimeStampTests, testAddition) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    const auto ts3 = ts + ts2;
    ASSERT_EQ(ts3.nanoseconds(), 10);
}

/// @brief it should subtract two timestamps.
TEST(TimeStampTests, testSubtraction) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    const auto ts3 = ts - ts2;
    ASSERT_EQ(ts3.nanoseconds(), 0);
}

/// @brief it should multiply two timestamps.
TEST(TimeStampTests, testMultiplication) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    const auto ts3 = ts * ts2;
    ASSERT_EQ(ts3.nanoseconds(), 25);
}

/// @brief it should divide two timestamps.
TEST(TimeStampTests, testDivision) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    const auto ts3 = ts / ts2;
    ASSERT_EQ(ts3.nanoseconds(), 1);
}

/// @brief it should compare two timestamps for equality.
TEST(TimeStampTests, testEquality) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    ASSERT_TRUE(ts == ts2);
}

/// @brief it should compare two timestamps for inequality.
TEST(TimeStampTests, testInequality) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(6);
    ASSERT_TRUE(ts != ts2);
}

/// @brief it should compare two timestamps with less than.
TEST(TimeStampTests, testLessThan) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(6);
    ASSERT_TRUE(ts < ts2);
}

/// @brief it should compare two timestamps with less than or equal.
TEST(TimeStampTests, testLessThanEqual) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    ASSERT_TRUE(ts <= ts2);
}

/// @brief it should compare two timestamps with greater than.
TEST(TimeStampTests, testGreaterThan) {
    const auto ts = TimeStamp(6);
    const auto ts2 = TimeStamp(5);
    ASSERT_TRUE(ts > ts2);
}

/// @brief it should compare two timestamps with greater than or equal.
TEST(TimeStampTests, testGreaterThanEqual) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    ASSERT_TRUE(ts >= ts2);
}

/// @brief it should calculate modulo of two timestamps.
TEST(TimeStampTests, testModulo) {
    const auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(2);
    const auto ts3 = ts % ts2;
    ASSERT_EQ(ts3.nanoseconds(), 1);
}

/// @brief it should add and assign timestamps.
TEST(TimeStampTests, testAdditionAssignment) {
    auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    ts += ts2;
    ASSERT_EQ(ts.nanoseconds(), 10);
}

/// @brief it should subtract and assign timestamps.
TEST(TimeStampTests, testSubtractionAssignment) {
    auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    ts -= ts2;
    ASSERT_EQ(ts.nanoseconds(), 0);
}

/// @brief it should multiply and assign timestamps.
TEST(TimeStampTests, testMultiplicationAssignment) {
    auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    ts *= ts2;
    ASSERT_EQ(ts.nanoseconds(), 25);
}

/// @brief it should divide and assign timestamps.
TEST(TimeStampTests, testDivisionAssignment) {
    auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(5);
    ts /= ts2;
    ASSERT_EQ(ts.nanoseconds(), 1);
}

/// @brief it should calculate modulo and assign timestamps.
TEST(TimeStampTests, testModuloAssignment) {
    auto ts = TimeStamp(5);
    const auto ts2 = TimeStamp(2);
    ts %= ts2;
    ASSERT_EQ(ts.nanoseconds(), 1);
}

/// @brief it should return microseconds since epoch.
TEST(TimeStampTests, testMicroseconds) {
    const auto ts = TimeStamp(1234567890000000000LL);
    ASSERT_DOUBLE_EQ(ts.microseconds(), 1234567890000000.0);
}

/// @brief it should return fractional microseconds for sub-microsecond values.
TEST(TimeStampTests, testMicrosecondsFractional) {
    const auto ts = TimeStamp(1500);
    ASSERT_DOUBLE_EQ(ts.microseconds(), 1.5);
}

/// @brief it should return zero microseconds for epoch.
TEST(TimeStampTests, testMicrosecondsZero) {
    const auto ts = TimeStamp(0);
    ASSERT_DOUBLE_EQ(ts.microseconds(), 0.0);
}

/// @brief it should return negative microseconds.
TEST(TimeStampTests, testMicrosecondsNegative) {
    const auto ts = TimeStamp(-1500);
    ASSERT_DOUBLE_EQ(ts.microseconds(), -1.5);
}

/// @brief it should return milliseconds since epoch.
TEST(TimeStampTests, testMilliseconds) {
    const auto ts = TimeStamp(1234567890000000000LL);
    ASSERT_DOUBLE_EQ(ts.milliseconds(), 1234567890000.0);
}

/// @brief it should return fractional milliseconds for sub-millisecond values.
TEST(TimeStampTests, testMillisecondsFractional) {
    const auto ts = TimeStamp(1500000);
    ASSERT_DOUBLE_EQ(ts.milliseconds(), 1.5);
}

/// @brief it should return zero milliseconds for epoch.
TEST(TimeStampTests, testMillisecondsZero) {
    const auto ts = TimeStamp(0);
    ASSERT_DOUBLE_EQ(ts.milliseconds(), 0.0);
}

/// @brief it should return negative milliseconds.
TEST(TimeStampTests, testMillisecondsNegative) {
    const auto ts = TimeStamp(-1500000);
    ASSERT_DOUBLE_EQ(ts.milliseconds(), -1.5);
}

/// @brief it should return seconds since epoch.
TEST(TimeStampTests, testSeconds) {
    const auto ts = TimeStamp(1234567890000000000LL);
    ASSERT_DOUBLE_EQ(ts.seconds(), 1234567890.0);
}

/// @brief it should return fractional seconds for sub-second values.
TEST(TimeStampTests, testSecondsFractional) {
    const auto ts = TimeStamp(1500000000LL);
    ASSERT_DOUBLE_EQ(ts.seconds(), 1.5);
}

/// @brief it should return zero seconds for epoch.
TEST(TimeStampTests, testSecondsZero) {
    const auto ts = TimeStamp(0);
    ASSERT_DOUBLE_EQ(ts.seconds(), 0.0);
}

/// @brief it should return negative seconds.
TEST(TimeStampTests, testSecondsNegative) {
    const auto ts = TimeStamp(-500000000LL);
    ASSERT_DOUBLE_EQ(ts.seconds(), -0.5);
}

/// @brief it should return ISO 8601 string for epoch.
TEST(TimeStampTests, testISO8601Epoch) {
    const auto ts = TimeStamp(0);
    ASSERT_EQ(ts.iso8601(), "1970-01-01T00:00:00Z");
}

/// @brief it should return ISO 8601 string for a known date.
TEST(TimeStampTests, testISO8601KnownDate) {
    const auto ts = TimeStamp(1000000000000000000LL);
    ASSERT_EQ(ts.iso8601(), "2001-09-09T01:46:40Z");
}

/// @brief it should include fractional seconds in ISO 8601 output.
TEST(TimeStampTests, testISO8601Fractional) {
    const auto ts = TimeStamp(1500000000LL);
    ASSERT_EQ(ts.iso8601(), "1970-01-01T00:00:01.5Z");
}

/// @brief it should preserve nanosecond precision in ISO 8601 output.
TEST(TimeStampTests, testISO8601Nanoseconds) {
    const auto ts = TimeStamp(1000000001);
    ASSERT_EQ(ts.iso8601(), "1970-01-01T00:00:01.000000001Z");
}

/// @brief it should return ISO 8601 string for a negative timestamp.
TEST(TimeStampTests, testISO8601Negative) {
    const auto ts = TimeStamp(-1000000000000000000LL);
    ASSERT_EQ(ts.iso8601(), "1938-04-24T22:13:20Z");
}

/// @brief it should print an offset east or west of UTC instead of Z.
TEST(TimeStampTests, testISO8601WithAnOffset) {
    const auto ts = TimeStamp(1'772'895'845'250'000'000);
    ASSERT_EQ(ts.iso8601(-7 * 3600), "2026-03-07T08:04:05.25-07:00");
    ASSERT_EQ(
        TimeStamp(1'772'895'845'000'000'000).iso8601(19'800),
        "2026-03-07T20:34:05+05:30"
    );
    ASSERT_EQ(ts.iso8601(0), "2026-03-07T15:04:05.25Z");
}

/// @brief it should drop the seconds of an offset, as Go does.
TEST(TimeStampTests, testISO8601DropsTheSecondsOfAnOffset) {
    // Denver's local mean time on January 1, 1800 was UTC-6:59:56.
    ASSERT_EQ(
        TimeStamp(-5'364'662'400'000'000'000).iso8601(-25'196),
        "1799-12-31T17:00:04-06:59"
    );
}

/// @brief it should print a large offset at the ends of the timestamp range.
TEST(TimeStampTests, testISO8601WithAnOffsetAtTheEndsOfTheRange) {
    ASSERT_EQ(
        TimeStamp(INT64_MAX).iso8601(14 * 3600),
        "2262-04-12T13:47:16.854775807+14:00"
    );
    ASSERT_EQ(
        TimeStamp(INT64_MIN).iso8601(-12 * 3600),
        "1677-09-20T12:12:43.145224192-12:00"
    );
}

/// @brief it should format the ends of the timestamp range without overflow.
TEST(TimeStampTests, testISO8601EndsOfTheRange) {
    ASSERT_EQ(TimeStamp(INT64_MIN).iso8601(), "1677-09-21T00:12:43.145224192Z");
    ASSERT_EQ(TimeStamp(INT64_MAX).iso8601(), "2262-04-11T23:47:16.854775807Z");
    ASSERT_EQ(TimeStamp(-1).iso8601(), "1969-12-31T23:59:59.999999999Z");
}

/// @brief it should add a scalar nanosecond count to a TimeStamp.
TEST(TimeStampInt64Tests, testAddition) {
    const auto ts = TimeStamp(5);
    const auto result = ts + std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 8);
}

/// @brief it should add a TimeStamp to a scalar nanosecond count.
TEST(TimeStampInt64Tests, testAdditionFriend) {
    const auto ts = TimeStamp(5);
    const auto result = std::int64_t{3} + ts;
    ASSERT_EQ(result.nanoseconds(), 8);
}

/// @brief it should subtract a scalar nanosecond count from a TimeStamp.
TEST(TimeStampInt64Tests, testSubtraction) {
    const auto ts = TimeStamp(5);
    const auto result = ts - std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 2);
}

/// @brief it should subtract a TimeStamp from a scalar, returning a TimeSpan.
TEST(TimeStampInt64Tests, testSubtractionFriend) {
    const auto ts = TimeStamp(3);
    const TimeSpan result = std::int64_t{5} - ts;
    ASSERT_EQ(result.nanoseconds(), 2);
}

/// @brief it should multiply a TimeStamp by a scalar.
TEST(TimeStampInt64Tests, testMultiplication) {
    const auto ts = TimeStamp(5);
    const auto result = ts * std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 15);
}

/// @brief it should multiply a scalar by a TimeStamp.
TEST(TimeStampInt64Tests, testMultiplicationFriend) {
    const auto ts = TimeStamp(5);
    const auto result = std::int64_t{3} * ts;
    ASSERT_EQ(result.nanoseconds(), 15);
}

/// @brief it should divide a TimeStamp by a scalar.
TEST(TimeStampInt64Tests, testDivision) {
    const auto ts = TimeStamp(15);
    const auto result = ts / std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 5);
}

/// @brief it should divide a scalar by a TimeStamp.
TEST(TimeStampInt64Tests, testDivisionFriend) {
    const auto ts = TimeStamp(3);
    const auto result = std::int64_t{15} / ts;
    ASSERT_EQ(result.nanoseconds(), 5);
}

/// @brief it should compute modulo of a TimeStamp by a scalar.
TEST(TimeStampInt64Tests, testModulo) {
    const auto ts = TimeStamp(7);
    const auto result = ts % std::int64_t{3};
    ASSERT_EQ(result.nanoseconds(), 1);
}

/// @brief it should compute modulo of a scalar by a TimeStamp.
TEST(TimeStampInt64Tests, testModuloFriend) {
    const auto ts = TimeStamp(3);
    const auto result = std::int64_t{7} % ts;
    ASSERT_EQ(result.nanoseconds(), 1);
}

/// @brief it should add and assign a scalar to a TimeStamp.
TEST(TimeStampInt64Tests, testAdditionAssignment) {
    auto ts = TimeStamp(5);
    ts += std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 8);
}

/// @brief it should subtract and assign a scalar to a TimeStamp.
TEST(TimeStampInt64Tests, testSubtractionAssignment) {
    auto ts = TimeStamp(5);
    ts -= std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 2);
}

/// @brief it should multiply and assign a scalar to a TimeStamp.
TEST(TimeStampInt64Tests, testMultiplicationAssignment) {
    auto ts = TimeStamp(5);
    ts *= std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 15);
}

/// @brief it should divide and assign a scalar to a TimeStamp.
TEST(TimeStampInt64Tests, testDivisionAssignment) {
    auto ts = TimeStamp(15);
    ts /= std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 5);
}

/// @brief it should compute modulo and assign a scalar to a TimeStamp.
TEST(TimeStampInt64Tests, testModuloAssignment) {
    auto ts = TimeStamp(7);
    ts %= std::int64_t{3};
    ASSERT_EQ(ts.nanoseconds(), 1);
}

/// @brief it should compare a TimeStamp to a scalar for equality.
TEST(TimeStampInt64Tests, testEquality) {
    const auto ts = TimeStamp(5);
    ASSERT_TRUE(ts == std::int64_t{5});
    ASSERT_FALSE(ts == std::int64_t{6});
}

/// @brief it should compare a TimeStamp to a scalar for inequality.
TEST(TimeStampInt64Tests, testInequality) {
    const auto ts = TimeStamp(5);
    ASSERT_TRUE(ts != std::int64_t{6});
    ASSERT_FALSE(ts != std::int64_t{5});
}

/// @brief it should compare a TimeStamp to a scalar with less than.
TEST(TimeStampInt64Tests, testLessThan) {
    const auto ts = TimeStamp(5);
    ASSERT_TRUE(ts < std::int64_t{6});
    ASSERT_FALSE(ts < std::int64_t{5});
}

/// @brief it should compare a TimeStamp to a scalar with greater than.
TEST(TimeStampInt64Tests, testGreaterThan) {
    const auto ts = TimeStamp(5);
    ASSERT_TRUE(ts > std::int64_t{4});
    ASSERT_FALSE(ts > std::int64_t{5});
}

/// @brief it should compare a TimeStamp to a scalar with less than or equal.
TEST(TimeStampInt64Tests, testLessThanEqual) {
    const auto ts = TimeStamp(5);
    ASSERT_TRUE(ts <= std::int64_t{5});
    ASSERT_TRUE(ts <= std::int64_t{6});
    ASSERT_FALSE(ts <= std::int64_t{4});
}

/// @brief it should compare a TimeStamp to a scalar with greater than or equal.
TEST(TimeStampInt64Tests, testGreaterThanEqual) {
    const auto ts = TimeStamp(5);
    ASSERT_TRUE(ts >= std::int64_t{5});
    ASSERT_TRUE(ts >= std::int64_t{4});
    ASSERT_FALSE(ts >= std::int64_t{6});
}
}
