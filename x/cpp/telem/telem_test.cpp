// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <limits>
#include <sstream>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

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

/// @brief it should initialize a timespan from a long.
TEST(TimeSpanTests, testConstructor) {
    const auto ts = TimeSpan(5);
    ASSERT_EQ(ts.nanoseconds(), 5);
}

/// @brief it should add two timespans together.
TEST(TimeSpanTests, testAddition) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    const auto ts3 = ts + ts2;
    ASSERT_EQ(ts3.nanoseconds(), 10);
}

/// @brief it should subtract two timespans.
TEST(TimeSpanTests, testSubtraction) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    const auto ts3 = ts - ts2;
    ASSERT_EQ(ts3.nanoseconds(), 0);
}

/// @brief it should multiply two timespans.
TEST(TimeSpanTests, testMultiplication) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    const auto ts3 = ts * ts2;
    ASSERT_EQ(ts3.nanoseconds(), 25);

    const auto ts4 = TimeSpan(5);
    const auto ts5 = ts4 * 5;
    ASSERT_EQ(ts5.nanoseconds(), 25);

    const auto ts6 = TimeSpan(5);
    const auto ts7 = 5 * ts6;
    ASSERT_EQ(ts7.nanoseconds(), 25);

    const auto ts8 = TimeSpan(5);
    const auto ts9 = ts8 * 5.0;
    ASSERT_EQ(ts9.nanoseconds(), 25);

    const auto ts10 = TimeSpan(5);
    const auto ts11 = ts10 * 5.0f;
    ASSERT_EQ(ts11.nanoseconds(), 25);
}

/// @brief it should divide two timespans.
TEST(TimeSpanTests, testDivision) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    const auto ts3 = ts / ts2;
    ASSERT_EQ(ts3.nanoseconds(), 1);

    const auto ts4 = TimeSpan(5);
    const auto ts5 = ts4 / 5;
    ASSERT_EQ(ts5.nanoseconds(), 1);

    const auto ts6 = TimeSpan(5);
    const auto ts7 = 5 / ts6;
    ASSERT_EQ(ts7.nanoseconds(), 1);
}

/// @brief it should compare two timespans for equality.
TEST(TimeSpanTests, testEquality) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    ASSERT_TRUE(ts == ts2);
}

/// @brief it should compare two timespans for inequality.
TEST(TimeSpanTests, testInequality) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(6);
    ASSERT_TRUE(ts != ts2);
}

/// @brief it should compare two timespans with less than.
TEST(TimeSpanTests, testLessThan) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(6);
    ASSERT_TRUE(ts < ts2);
}

/// @brief it should compare two timespans with less than or equal.
TEST(TimeSpanTests, testLessThanEqual) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    ASSERT_TRUE(ts <= ts2);
}

/// @brief it should compare two timespans with greater than.
TEST(TimeSpanTests, testGreaterThan) {
    const auto ts = TimeSpan(6);
    const auto ts2 = TimeSpan(5);
    ASSERT_TRUE(ts > ts2);
}

/// @brief it should compare two timespans with greater than or equal.
TEST(TimeSpanTests, testGreaterThanEqual) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    ASSERT_TRUE(ts >= ts2);
}

/// @brief it should calculate modulo of two timespans.
TEST(TimeSpanTests, testModulo) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(2);
    const auto ts3 = ts % ts2;
    ASSERT_EQ(ts3.nanoseconds(), 1);

    const auto ts4 = TimeSpan(5);
    const auto ts5 = 2 % ts4;
    ASSERT_EQ(ts5.nanoseconds(), 2);

    const auto ts6 = TimeSpan(5);
    const auto ts7 = ts6 % 2;
    ASSERT_EQ(ts7.nanoseconds(), 1);
}

/// @brief it should truncate a timespan to a given unit.
TEST(TimeSpanTests, testTruncate) {
    const auto ts = SECOND * 5 + MICROSECOND * 10;
    const auto ts3 = ts.truncate(SECOND);
    ASSERT_EQ(ts3, SECOND * 5);
}

/// @brief it should return the original timespan when truncating to zero.
TEST(TimeSpanTests, testTruncateZeroTarget) {
    const auto ts = SECOND * 5;
    const auto target = TimeSpan(0);
    const auto ts3 = ts.truncate(target);
    ASSERT_EQ(ts3, ts);
}

/// @brief it should calculate the delta between two timespans.
TEST(TimeSpanTests, testDelta) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(2);
    const auto ts3 = ts.delta(ts2);
    ASSERT_EQ(ts3.nanoseconds(), 3);
}

/// @brief it should perform arithmetic operations with scalars.
TEST(TimeSpanTests, testScalarOperations) {
    const auto ts = TimeSpan(10);

    // Addition with scalar
    const auto ts2 = ts + 5;
    ASSERT_EQ(ts2.nanoseconds(), 15);
    const auto ts3 = 5 + ts;
    ASSERT_EQ(ts3.nanoseconds(), 15);

    // Subtraction with scalar
    const auto ts4 = ts - 5;
    ASSERT_EQ(ts4.nanoseconds(), 5);
    const auto ts5 = 15 - ts;
    ASSERT_EQ(ts5.nanoseconds(), 5);
}

/// @brief it should perform compound assignment operations with scalars.
TEST(TimeSpanTests, testScalarAssignments) {
    auto ts = TimeSpan(10);

    ts += 5;
    ASSERT_EQ(ts.nanoseconds(), 15);

    ts -= 5;
    ASSERT_EQ(ts.nanoseconds(), 10);

    ts *= 2;
    ASSERT_EQ(ts.nanoseconds(), 20);

    ts /= 2;
    ASSERT_EQ(ts.nanoseconds(), 10);

    ts %= 3;
    ASSERT_EQ(ts.nanoseconds(), 1);
}

/// @brief it should convert a timespan to a human-readable string.
TEST(TimeSpanTests, testToString) {
    const auto ts = TimeSpan(
        details::DAY + details::HOUR + details::MINUTE + details::SECOND +
        details::MILLISECOND + details::MICROSECOND + 1
    ); // 1 day, 1 hour, 1 minute, 1 second, 1ms, 1us, 1ns
    const auto str = ts.to_string();
    ASSERT_EQ(str, "1d 1h 1m 1s 1ms 1us 1ns");

    // Test zero case
    const auto zero = TimeSpan(0);
    ASSERT_EQ(zero.to_string(), "0ns");
}

/// @brief it should convert a timespan to a std::chrono duration.
TEST(TimeSpanTests, testChronoConversion) {
    const auto ts = TimeSpan(details::SECOND);
    const auto chrono_duration = ts.chrono();
    ASSERT_EQ(chrono_duration.count(), details::SECOND);
}

/// @brief it should return a zero timespan from the static method.
TEST(TimeSpanTests, testZeroStatic) {
    const auto zero = TimeSpan::ZERO();
    ASSERT_EQ(zero.nanoseconds(), 0);
}

/// @brief it should return the absolute value of a timespan.
TEST(TimeSpanTests, testAbs) {
    const auto positive = TimeSpan(5);
    ASSERT_EQ(positive.abs().nanoseconds(), 5);

    const auto negative = TimeSpan(-5);
    ASSERT_EQ(negative.abs().nanoseconds(), 5);

    const auto zero = TimeSpan(0);
    ASSERT_EQ(zero.abs().nanoseconds(), 0);
}

/// @brief it should check if a timestamp is contained within a time range.
TEST(TimeRangeTests, testContains) {
    const auto tr = TimeRange(5, 10);
    const auto ts = TimeStamp(7);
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

/// @brief it should calculate the period from a rate.
TEST(RateTests, testPeriod) {
    const auto r = Rate(1);
    ASSERT_EQ(r.period(), SECOND);
    const auto r2 = Rate(2);
    ASSERT_EQ(r2.period(), SECOND / 2);
}

/// @brief it should initialize a rate from a frequency.
TEST(RateTests, testContructor) {
    const auto r = Rate(5);
    ASSERT_EQ(r.hz(), 5);
}

/// @brief it should hold a rate with double precision.
TEST(RateTests, testDoublePrecision) {
    ASSERT_EQ(Rate(0.1).hz(), 0.1);
    ASSERT_EQ(Rate(16777217.0).hz(), 16777217.0);
    x::json::json j = Rate(0.1);
    ASSERT_EQ(j.get<double>(), 0.1);
    ASSERT_EQ(j.get<Rate>().hz(), 0.1);
}

/// @brief it should add two rates together.
TEST(RateTests, testAddition) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    const auto r3 = r + r2;
    ASSERT_EQ(r3.hz(), 10);
}

/// @brief it should subtract two rates.
TEST(RateTests, testSubtraction) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    const auto r3 = r - r2;
    ASSERT_EQ(r3.hz(), 0);
}

/// @brief it should multiply two rates.
TEST(RateTests, testMultiplication) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    const auto r3 = r * r2;
    ASSERT_EQ(r3.hz(), 25);

    const auto r4 = Rate(5);
    const auto r5 = r4 * 5;
    ASSERT_EQ(r5.hz(), 25);

    const auto r6 = Rate(5);
    const auto r7 = 5 * r6;
    ASSERT_EQ(r7.hz(), 25);

    const auto r8 = Rate(5);
    const auto r9 = r8 * 5.0;
    ASSERT_EQ(r9.hz(), 25);

    const auto r10 = Rate(5);
    const auto r11 = r10 * 5.0f;
    ASSERT_EQ(r11.hz(), 25);

    const auto r12 = Rate(5);
    const auto r13 = r12 * 5.0l;
    ASSERT_EQ(r13.hz(), 25);
}

/// @brief it should divide two rates.
TEST(RateTests, testDivision) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    const auto multiple = r / r2;
    ASSERT_EQ(multiple, 1);

    const auto r4 = Rate(5);
    const auto r5 = r4 / 5;
    ASSERT_EQ(r5.hz(), 1);
}

/// @brief it should compare two rates for equality.
TEST(RateTests, testEquality) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    ASSERT_TRUE(r == r2);
}

/// @brief it should compare two rates for inequality.
TEST(RateTests, testInequality) {
    const auto r = Rate(5);
    const auto r2 = Rate(6);
    ASSERT_TRUE(r != r2);
}

/// @brief it should compare two rates with less than.
TEST(RateTests, testLessThan) {
    const auto r = Rate(5);
    const auto r2 = Rate(6);
    ASSERT_TRUE(r < r2);
}

/// @brief it should compare two rates with less than or equal.
TEST(RateTests, testLessThanEqual) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    ASSERT_TRUE(r <= r2);
}

/// @brief it should compare two rates with greater than.
TEST(RateTests, testGreaterThan) {
    const auto r = Rate(6);
    const auto r2 = Rate(5);
    ASSERT_TRUE(r > r2);
}

/// @brief it should compare two rates with greater than or equal.
TEST(RateTests, testGreaterThanEqual) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    ASSERT_TRUE(r >= r2);
}

/// @brief it should calculate periods for various frequencies.
TEST(RateTests, testPeriodVariousFrequencies) {
    // Test common frequencies
    ASSERT_EQ(Rate(1).period(), SECOND); // 1 Hz = 1s
    ASSERT_EQ(Rate(2).period(), SECOND / 2); // 2 Hz = 500ms
    ASSERT_EQ(Rate(5).period(), SECOND / 5); // 5 Hz = 200ms
    ASSERT_EQ(Rate(10).period(), SECOND / 10); // 10 Hz = 100ms
    ASSERT_EQ(Rate(20).period(), SECOND / 20); // 20 Hz = 50ms
    ASSERT_EQ(Rate(50).period(), SECOND / 50); // 50 Hz = 20ms
    ASSERT_EQ(Rate(100).period(), SECOND / 100); // 100 Hz = 10ms
    ASSERT_EQ(Rate(1000).period(), SECOND / 1000); // 1kHz = 1ms

    // Verify actual time values
    ASSERT_EQ(Rate(20).period().milliseconds(), 50); // 20 Hz should be 50ms
    ASSERT_EQ(Rate(50).period().milliseconds(), 20); // 50 Hz should be 20ms
    ASSERT_EQ(Rate(100).period().milliseconds(), 10); // 100 Hz should be 10ms
    ASSERT_EQ(Rate(1000).period().milliseconds(), 1); // 1kHz should be 1ms
}

/// @brief Test that Rate can be streamed with << operator
TEST(RateTests, testRateStreamOperator) {
    Rate rate_25(25.0);
    std::ostringstream oss;
    oss << rate_25;
    EXPECT_EQ(oss.str(), "25 Hz");

    Rate rate_100(100.5);
    std::ostringstream oss2;
    oss2 << rate_100;
    EXPECT_EQ(oss2.str(), "100.5 Hz");

    Rate rate_zero(0.0);
    std::ostringstream oss3;
    oss3 << rate_zero;
    EXPECT_EQ(oss3.str(), "0 Hz");
}

/// @brief Test that Rate operator<< works in error messages
TEST(RateTests, testRateInErrorMessage) {
    const Rate configured_rate(25.0);
    std::ostringstream msg;
    msg << "configured sample rate (" << configured_rate << ") is below device minimum";
    EXPECT_TRUE(msg.str().contains("25 Hz"));
    EXPECT_FALSE(msg.str().contains(".hz()"));
}

/// @brief it should serialize to a plain JSON number and round-trip back.
TEST(RateTests, testJSON) {
    const Rate r(50);
    const x::json::json j = r;
    EXPECT_TRUE(j.is_number());
    EXPECT_EQ(j.get<double>(), 50.0);
    EXPECT_EQ(j.get<Rate>(), r);
}

/// @brief it should convert to a protobuf double in Hz and round-trip back.
TEST(RateTests, testProto) {
    const Rate r(50);
    EXPECT_EQ(r.to_proto(), 50.0);
    EXPECT_EQ(Rate::from_proto(r.to_proto()), r);
}

class DataTypeTests : public ::testing::Test {};

struct TypeTestCase {
    DataType expected;
    std::function<DataType()> inferFn;
};

class DataTypeInferTest : public testing::TestWithParam<TypeTestCase> {};

/// @brief it should infer the correct data type for built-in types.
TEST_P(DataTypeInferTest, testInferBuiltInTypes) {
    const auto &[expected, infer_fn] = GetParam();
    const auto dt = infer_fn();
    ASSERT_EQ(dt, expected);
}

INSTANTIATE_TEST_SUITE_P(
    DataTypes,
    DataTypeInferTest,
    testing::Values(
        TypeTestCase{INT8_T, []() { return DataType::infer<int8_t>(); }},
        TypeTestCase{UINT8_T, []() { return DataType::infer<uint8_t>(); }},
        TypeTestCase{INT16_T, []() { return DataType::infer<int16_t>(); }},
        TypeTestCase{UINT16_T, []() { return DataType::infer<uint16_t>(); }},
        TypeTestCase{INT32_T, []() { return DataType::infer<int32_t>(); }},
        TypeTestCase{UINT32_T, []() { return DataType::infer<uint32_t>(); }},
        TypeTestCase{INT64_T, []() { return DataType::infer<int64_t>(); }},
        TypeTestCase{UINT64_T, []() { return DataType::infer<uint64_t>(); }},
        TypeTestCase{FLOAT32_T, []() { return DataType::infer<float>(); }},
        TypeTestCase{FLOAT64_T, []() { return DataType::infer<double>(); }},
        TypeTestCase{TIMESTAMP_T, []() { return DataType::infer<TimeStamp>(); }},
        TypeTestCase{STRING_T, []() { return DataType::infer<std::string>(); }}
    )
);

/// @brief it should allow overriding the inferred data type.
TEST(DataTypeTests, testInferOveride) {
    const auto dt = DataType::infer<int8_t>(INT16_T);
    ASSERT_EQ(dt, INT16_T);
}

/// @brief it should return the name of a data type.
TEST(DataTypeTests, testName) {
    const auto dt = FLOAT32_T;
    ASSERT_EQ(dt.name(), "float32");
}

/// @brief it should return the byte density for each data type.
TEST(DataTypeTests, testDensity) {
    ASSERT_EQ(FLOAT64_T.density(), 8);
    ASSERT_EQ(FLOAT32_T.density(), 4);
    ASSERT_EQ(INT8_T.density(), 1);
    ASSERT_EQ(INT16_T.density(), 2);
    ASSERT_EQ(INT32_T.density(), 4);
    ASSERT_EQ(INT64_T.density(), 8);
    ASSERT_EQ(UINT8_T.density(), 1);
    ASSERT_EQ(UINT16_T.density(), 2);
    ASSERT_EQ(UINT32_T.density(), 4);
    ASSERT_EQ(UINT64_T.density(), 8);
    ASSERT_EQ(TIMESTAMP_T.density(), 8);
    ASSERT_EQ(UUID_T.density(), 16);
    ASSERT_EQ(STRING_T.density(), 0);
    ASSERT_EQ(JSON_T.density(), 0);
    ASSERT_EQ(BOOLEAN_T.density(), 1);
}

/// @brief it should identify variable-length data types.
TEST(DataTypeTests, testIsVariable) {
    ASSERT_TRUE(STRING_T.is_variable());
    ASSERT_TRUE(JSON_T.is_variable());
    ASSERT_FALSE(FLOAT32_T.is_variable());
    ASSERT_FALSE(INT64_T.is_variable());
    ASSERT_FALSE(BOOLEAN_T.is_variable());
}

/// @brief it should check if a data type matches a set of types.
TEST(DataTypeTests, testMatches) {
    const auto dt = FLOAT32_T;

    const std::vector types = {FLOAT32_T, FLOAT64_T};
    ASSERT_TRUE(dt.matches(types));

    const std::vector non_matching = {INT32_T, INT64_T};
    ASSERT_FALSE(dt.matches(non_matching));
}

/// @brief it should compare two data types for equality.
TEST(DataTypeTests, testEquality) {
    const auto dt1 = FLOAT32_T;
    const auto dt2 = FLOAT32_T;
    const auto dt3 = FLOAT64_T;

    ASSERT_TRUE(dt1 == dt2);
    ASSERT_FALSE(dt1 == dt3);
}

/// @brief it should compare two data types for inequality.
TEST(DataTypeTests, testInequality) {
    const auto dt1 = FLOAT32_T;
    const auto dt2 = FLOAT32_T;
    const auto dt3 = FLOAT64_T;

    ASSERT_FALSE(dt1 != dt2);
    ASSERT_TRUE(dt1 != dt3);
}

/// @brief it should stream a data type to an output stream.
TEST(DataTypeTests, testStreamOperator) {
    const auto dt = FLOAT32_T;
    std::stringstream ss;
    ss << dt;
    ASSERT_EQ(ss.str(), "float32");
}

/// @brief it should return the domain index from an alignment.
TEST(AlignmentTests, testDomainIndex) {
    const Alignment a(1, 0);
    ASSERT_EQ(a.domain_index(), 1);
}

/// @brief it should return the sample index from an alignment.
TEST(AlignmentTests, testSampleIndex) {
    const Alignment a(0, 1);
    ASSERT_EQ(a.sample_index(), 1);
}

/// @brief it should construct an alignment from a uint64.
TEST(AlignmentTests, testConstructionFromUint64) {
    const Alignment a(20);
    ASSERT_EQ(a.domain_index(), 0);
    ASSERT_EQ(a.sample_index(), 20);
}

/// @brief it should compare two alignments for equality.
TEST(AlignmentTests, testEquality) {
    const auto a = Alignment(1, 2);
    const auto b = Alignment(1, 2);
    const auto c = Alignment(2, 1);
    ASSERT_TRUE(a == b);
    ASSERT_FALSE(a != b);
    ASSERT_FALSE(a == c);
    ASSERT_TRUE(a != c);
}

/// @brief it should compare an alignment with a uint64 value.
TEST(AlignmentTests, testUint64Equality) {
    const auto a = Alignment(1, 2);
    ASSERT_TRUE(a == 4294967298);
    ASSERT_FALSE(a != 4294967298);
    ASSERT_FALSE(a == 4294967292);
    ASSERT_TRUE(a != 4294967294);
}

TEST(AlignmentTests, testAddition) {
    const auto a = Alignment(100);
    const auto b = Alignment(75);
    const auto c = a + b;
    ASSERT_EQ(c, Alignment(175));
}

TEST(AlignmentTests, testAddAssign) {
    auto a = Alignment(100);
    a += Alignment(75);
    ASSERT_EQ(a, Alignment(175));
}

TEST(AlignmentTests, testSubtraction) {
    const auto a = Alignment(175);
    const auto b = Alignment(75);
    const auto c = a - b;
    ASSERT_EQ(c, Alignment(100));
}

TEST(AlignmentTests, testSubAssign) {
    auto a = Alignment(175);
    a -= Alignment(75);
    ASSERT_EQ(a, Alignment(100));
}

/// @brief it should convert a double to a string.
TEST(ToStringTests, testDoubleConversion) {
    const SampleValue value = 123.456;
    ASSERT_EQ(to_string(value), "123.456");
}

/// @brief it should convert a float to a string.
TEST(ToStringTests, testFloatConversion) {
    const SampleValue value = 123.456f;
    ASSERT_EQ(to_string(value), "123.456");
}

/// @brief it should convert NaN and the infinities to strings.
TEST(ToStringTests, testSpecialFloatConversion) {
    ASSERT_EQ(to_string(SampleValue(std::numeric_limits<double>::quiet_NaN())), "NaN");
    ASSERT_EQ(
        to_string(SampleValue(std::numeric_limits<double>::infinity())),
        "Infinity"
    );
    ASSERT_EQ(
        to_string(SampleValue(-std::numeric_limits<float>::infinity())),
        "-Infinity"
    );
}

/// @brief it should convert an int64 to a string.
TEST(ToStringTests, testInt64Conversion) {
    const SampleValue value = static_cast<int64_t>(123456789);
    ASSERT_EQ(to_string(value), "123456789");
}

/// @brief it should convert an int32 to a string.
TEST(ToStringTests, testInt32Conversion) {
    const SampleValue value = static_cast<int32_t>(123456);
    ASSERT_EQ(to_string(value), "123456");
}

/// @brief it should convert an int16 to a string.
TEST(ToStringTests, testInt16Conversion) {
    const SampleValue value = static_cast<int16_t>(12345);
    ASSERT_EQ(to_string(value), "12345");
}

/// @brief it should convert an int8 to a string.
TEST(ToStringTests, testInt8Conversion) {
    const SampleValue value = static_cast<int8_t>(123);
    ASSERT_EQ(to_string(value), "123");
}

/// @brief it should convert a uint64 to a string.
TEST(ToStringTests, testUint64Conversion) {
    const SampleValue value = static_cast<uint64_t>(123456789);
    ASSERT_EQ(to_string(value), "123456789");
}

/// @brief it should convert a uint32 to a string.
TEST(ToStringTests, testUint32Conversion) {
    const SampleValue value = static_cast<uint32_t>(123456);
    ASSERT_EQ(to_string(value), "123456");
}

/// @brief it should convert a uint16 to a string.
TEST(ToStringTests, testUint16Conversion) {
    const SampleValue value = static_cast<uint16_t>(12345);
    ASSERT_EQ(to_string(value), "12345");
}

/// @brief it should convert a uint8 to a string.
TEST(ToStringTests, testUint8Conversion) {
    const SampleValue value = static_cast<uint8_t>(123);
    ASSERT_EQ(to_string(value), "123");
}

/// @brief it should convert a timestamp to a string.
TEST(ToStringTests, testTimeStampConversion) {
    const SampleValue value = TimeStamp(1234567890123456789);
    ASSERT_EQ(to_string(value), "1234567890123456789");
}

/// @brief it should return a string unchanged.
TEST(ToStringTests, testStringConversion) {
    const SampleValue value = std::string("hello world");
    ASSERT_EQ(to_string(value), "hello world");
}

/// @brief it should convert negative numbers to strings.
TEST(ToStringTests, testNegativeNumbers) {
    const SampleValue neg_int64 = static_cast<int64_t>(-123456789);
    ASSERT_EQ(to_string(neg_int64), "-123456789");

    const SampleValue neg_int32 = static_cast<int32_t>(-123456);
    ASSERT_EQ(to_string(neg_int32), "-123456");

    const SampleValue neg_int16 = static_cast<int16_t>(-12345);
    ASSERT_EQ(to_string(neg_int16), "-12345");

    const SampleValue neg_int8 = static_cast<int8_t>(-123);
    ASSERT_EQ(to_string(neg_int8), "-123");

    const SampleValue neg_double = -123.456;
    ASSERT_EQ(to_string(neg_double), "-123.456");

    const SampleValue neg_float = -123.456f;
    ASSERT_EQ(to_string(neg_float), "-123.456");
}

/// @brief it should convert zero values to strings.
TEST(ToStringTests, testZeroValues) {
    const SampleValue zero_int64 = static_cast<int64_t>(0);
    ASSERT_EQ(to_string(zero_int64), "0");

    const SampleValue zero_double = 0.0;
    ASSERT_EQ(to_string(zero_double), "0");

    const SampleValue zero_float = 0.0f;
    ASSERT_EQ(to_string(zero_float), "0");

    const SampleValue zero_timestamp = TimeStamp(0);
    ASSERT_EQ(to_string(zero_timestamp), "0");
}

/// @brief it should handle empty strings.
TEST(ToStringTests, testEmptyString) {
    const SampleValue value = std::string("");
    ASSERT_EQ(to_string(value), "");
}

/// @brief it should convert a protobuf number value to SampleValue.
TEST(ProtoConversionTests, testFromProtoNumber) {
    google::protobuf::Value pb;
    pb.set_number_value(42.5);
    const SampleValue sv = from_proto(pb);
    ASSERT_DOUBLE_EQ(std::get<double>(sv), 42.5);
}

/// @brief it should convert a protobuf string value to SampleValue.
TEST(ProtoConversionTests, testFromProtoString) {
    google::protobuf::Value pb;
    pb.set_string_value("hello");
    const SampleValue sv = from_proto(pb);
    ASSERT_EQ(std::get<std::string>(sv), "hello");
}

/// @brief it should convert a protobuf bool true to uint8_t 1.
TEST(ProtoConversionTests, testFromProtoBoolTrue) {
    google::protobuf::Value pb;
    pb.set_bool_value(true);
    const SampleValue sv = from_proto(pb);
    ASSERT_EQ(std::get<uint8_t>(sv), 1);
}

/// @brief it should convert a protobuf bool false to uint8_t 0.
TEST(ProtoConversionTests, testFromProtoBoolFalse) {
    google::protobuf::Value pb;
    pb.set_bool_value(false);
    const SampleValue sv = from_proto(pb);
    ASSERT_EQ(std::get<uint8_t>(sv), 0);
}

/// @brief it should convert a protobuf null value to default double 0.
TEST(ProtoConversionTests, testFromProtoNull) {
    google::protobuf::Value pb;
    pb.set_null_value(google::protobuf::NULL_VALUE);
    const SampleValue sv = from_proto(pb);
    ASSERT_DOUBLE_EQ(std::get<double>(sv), 0.0);
}

/// @brief it should convert a double SampleValue to protobuf.
TEST(ProtoConversionTests, testToProtoDouble) {
    const SampleValue sv = 123.456;
    google::protobuf::Value pb;
    to_proto(sv, &pb);
    ASSERT_EQ(pb.kind_case(), google::protobuf::Value::kNumberValue);
    ASSERT_DOUBLE_EQ(pb.number_value(), 123.456);
}

/// @brief it should convert an int64 SampleValue to protobuf.
TEST(ProtoConversionTests, testToProtoInt64) {
    const SampleValue sv = static_cast<int64_t>(9876543210);
    google::protobuf::Value pb;
    to_proto(sv, &pb);
    ASSERT_EQ(pb.kind_case(), google::protobuf::Value::kNumberValue);
    ASSERT_DOUBLE_EQ(pb.number_value(), 9876543210.0);
}

/// @brief it should convert a string SampleValue to protobuf.
TEST(ProtoConversionTests, testToProtoString) {
    const SampleValue sv = std::string("world");
    google::protobuf::Value pb;
    to_proto(sv, &pb);
    ASSERT_EQ(pb.kind_case(), google::protobuf::Value::kStringValue);
    ASSERT_EQ(pb.string_value(), "world");
}

/// @brief it should convert a TimeStamp SampleValue to protobuf.
TEST(ProtoConversionTests, testToProtoTimeStamp) {
    const SampleValue sv = TimeStamp(1234567890);
    google::protobuf::Value pb;
    to_proto(sv, &pb);
    ASSERT_EQ(pb.kind_case(), google::protobuf::Value::kNumberValue);
    ASSERT_DOUBLE_EQ(pb.number_value(), 1234567890.0);
}

/// @brief it should round-trip a double through protobuf.
TEST(ProtoConversionTests, testRoundTripDouble) {
    const SampleValue original = 99.99;
    google::protobuf::Value pb;
    to_proto(original, &pb);
    const SampleValue result = from_proto(pb);
    ASSERT_DOUBLE_EQ(std::get<double>(result), 99.99);
}

/// @brief it should round-trip a string through protobuf.
TEST(ProtoConversionTests, testRoundTripString) {
    const SampleValue original = std::string("test string");
    google::protobuf::Value pb;
    to_proto(original, &pb);
    const SampleValue result = from_proto(pb);
    ASSERT_EQ(std::get<std::string>(result), "test string");
}

/// @brief it should measure elapsed time from construction.
TEST(StopwatchTests, testElapsedFromConstruction) {
    const auto sw = Stopwatch();
    std::this_thread::sleep_for((10 * MILLISECOND).chrono());
    const auto elapsed = sw.elapsed();
    ASSERT_GE(elapsed, 10 * MILLISECOND);
    ASSERT_LE(elapsed, 50 * MILLISECOND);
}

/// @brief it should reset and measure new elapsed time.
TEST(StopwatchTests, testReset) {
    auto sw = Stopwatch();
    std::this_thread::sleep_for((10 * MILLISECOND).chrono());
    sw.reset();
    const auto elapsed = sw.elapsed();
    ASSERT_LT(elapsed, 5 * MILLISECOND);
}

/// @brief it should return increasing elapsed times.
TEST(StopwatchTests, testIncreasingElapsed) {
    const auto sw = Stopwatch();
    const auto elapsed1 = sw.elapsed();
    std::this_thread::sleep_for((1 * MILLISECOND).chrono());
    const auto elapsed2 = sw.elapsed();
    ASSERT_GT(elapsed2, elapsed1);
}

/// @brief it should measure sub-millisecond times.
TEST(StopwatchTests, testSubMillisecondPrecision) {
    const auto sw = Stopwatch();
    const auto elapsed = sw.elapsed();
    ASSERT_GE(elapsed.nanoseconds(), 0);
    ASSERT_LT(elapsed, MILLISECOND);
}

/// @brief it should return a TimeSpan with correct value.
TEST(StopwatchTests, testReturnsTimeSpan) {
    const auto sw = Stopwatch();
    const TimeSpan elapsed = sw.elapsed();
    ASSERT_GE(elapsed.nanoseconds(), 0);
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

/// @brief it should use decimal units.
TEST(SizeTests, testUnits) {
    ASSERT_EQ(BYTE.bytes(), 1);
    ASSERT_EQ(KILOBYTE.bytes(), 1'000);
    ASSERT_EQ(MEGABYTE.bytes(), 1'000'000);
    ASSERT_EQ(GIGABYTE.bytes(), 1'000'000'000);
    ASSERT_EQ(TERABYTE.bytes(), 1'000'000'000'000);
}

/// @brief it should convert to fractional units.
TEST(SizeTests, testUnitConversions) {
    const auto s = 1500 * MEGABYTE;
    ASSERT_DOUBLE_EQ(s.gigabytes(), 1.5);
    ASSERT_DOUBLE_EQ(s.megabytes(), 1500);
    ASSERT_DOUBLE_EQ(s.kilobytes(), 1'500'000);
    ASSERT_DOUBLE_EQ((2500 * GIGABYTE).terabytes(), 2.5);
}

/// @brief it should have a zero size.
TEST(SizeTests, testZero) {
    ASSERT_EQ(Size::ZERO(), Size(0));
}

/// @brief it should scale a size by a fraction, rounding to the nearest byte.
TEST(SizeTests, testMultiplyByDouble) {
    ASSERT_EQ(1.9 * KILOBYTE, Size(1900));
    ASSERT_EQ(KILOBYTE * 0.5, Size(500));
    ASSERT_EQ(BYTE * 0.6, Size(1));
    ASSERT_EQ(MEGABYTE * 1.5f, Size(1'500'000));
}

/// @brief it should saturate a scaled size to the int64 range on every platform.
TEST(SizeTests, testMultiplyByDoubleSaturates) {
    constexpr auto max = std::numeric_limits<std::int64_t>::max();
    constexpr auto min = std::numeric_limits<std::int64_t>::min();
    constexpr auto inf = std::numeric_limits<double>::infinity();
    ASSERT_EQ(TERABYTE * 1e10, Size(max));
    ASSERT_EQ(TERABYTE * -1e10, Size(min));
    ASSERT_EQ(BYTE * inf, Size(max));
    ASSERT_EQ(BYTE * -inf, Size(min));
    ASSERT_EQ(Size(max) * 1.0, Size(max));
    ASSERT_EQ(Size(min) * 1.0, Size(min));
}

/// @brief it should give zero for a NaN scale.
TEST(SizeTests, testMultiplyByNaN) {
    ASSERT_EQ(KILOBYTE * std::numeric_limits<double>::quiet_NaN(), Size());
    ASSERT_EQ(Size() * std::numeric_limits<double>::infinity(), Size());
}

/// @brief it should add, subtract, scale, and divide sizes.
TEST(SizeTests, testArithmetic) {
    auto s = 2 * MEGABYTE;
    ASSERT_EQ(s + KILOBYTE, Size(2'001'000));
    ASSERT_EQ(s - KILOBYTE, Size(1'999'000));
    ASSERT_EQ(s * 3, 6 * MEGABYTE);
    ASSERT_EQ(s / 2, MEGABYTE);
    ASSERT_EQ(s / KILOBYTE, 2'000);
    ASSERT_EQ((s + BYTE) % KILOBYTE, BYTE);
    s += MEGABYTE;
    ASSERT_EQ(s, 3 * MEGABYTE);
    s -= 2 * MEGABYTE;
    ASSERT_EQ(s, MEGABYTE);
}

/// @brief it should compare sizes.
TEST(SizeTests, testComparison) {
    ASSERT_LT(KILOBYTE, MEGABYTE);
    ASSERT_GT(GIGABYTE, MEGABYTE);
    ASSERT_LE(KILOBYTE, KILOBYTE);
    ASSERT_GE(KILOBYTE, KILOBYTE);
    ASSERT_NE(KILOBYTE, MEGABYTE);
    ASSERT_EQ(Size(), Size(0));
}

/// @brief it should format a size as TypeScript's Size.toString does.
TEST(SizeTests, testToString) {
    ASSERT_EQ(Size().to_string(), "0B");
    ASSERT_EQ(BYTE.to_string(), "1B");
    ASSERT_EQ(KILOBYTE.to_string(), "1KB");
    ASSERT_EQ((256 * MEGABYTE).to_string(), "256MB");
    ASSERT_EQ((GIGABYTE + 500 * MEGABYTE + 3 * BYTE).to_string(), "1GB 500MB 3B");
    ASSERT_EQ((2 * TERABYTE + KILOBYTE).to_string(), "2TB 1KB");
    ASSERT_EQ((5000 * TERABYTE).to_string(), "5000TB");
    std::stringstream ss;
    ss << 4 * MEGABYTE;
    ASSERT_EQ(ss.str(), "4MB");
}

/// @brief it should parse a plain number of bytes.
TEST(SizeTests, testParsePlainBytes) {
    ASSERT_EQ(ASSERT_NIL_P(Size::parse("1024")), Size(1024));
    ASSERT_EQ(ASSERT_NIL_P(Size::parse(" 0 ")), Size());
}

/// @brief it should parse numbers with units.
TEST(SizeTests, testParseUnits) {
    ASSERT_EQ(ASSERT_NIL_P(Size::parse("256MB")), 256 * MEGABYTE);
    ASSERT_EQ(ASSERT_NIL_P(Size::parse("4 MB")), 4 * MEGABYTE);
    ASSERT_EQ(ASSERT_NIL_P(Size::parse("1GB")), GIGABYTE);
    ASSERT_EQ(ASSERT_NIL_P(Size::parse("10kb")), 10 * KILOBYTE);
    ASSERT_EQ(ASSERT_NIL_P(Size::parse("7 B")), 7 * BYTE);
    ASSERT_EQ(ASSERT_NIL_P(Size::parse("3tb")), 3 * TERABYTE);
    ASSERT_EQ(
        ASSERT_NIL_P(Size::parse("1GB 500MB 3B")),
        GIGABYTE + 500 * MEGABYTE + 3 * BYTE
    );
}

/// @brief it should parse back every string it formats.
TEST(SizeTests, testRoundTrip) {
    for (const auto s:
         {Size(),
          BYTE,
          999 * BYTE,
          KILOBYTE,
          256 * MEGABYTE,
          GIGABYTE + 500 * MEGABYTE + 3 * BYTE,
          2 * TERABYTE + KILOBYTE,
          Size(std::numeric_limits<std::int64_t>::max())})
        ASSERT_EQ(ASSERT_NIL_P(Size::parse(s.to_string())), s);
}

/// @brief it should reject malformed size strings.
TEST(SizeTests, testParseInvalid) {
    for (const auto *text:
         {"",
          "   ",
          "MB",
          "-1MB",
          "1.5GB",
          "4 XB",
          "4 MBs",
          "1 2",
          "1MB 2",
          "1MB 1GB",
          "1MB 1MB",
          "1MB,2KB",
          "1KB1B",
          "256\xc2\xa0MB",
          "4 \xd0\x9c\xd0\x91"}) {
        SCOPED_TRACE(text);
        ASSERT_OCCURRED_AS_P(Size::parse(text), errors::VALIDATION);
    }
}

/// @brief it should accept any whitespace around and between unit groups.
TEST(SizeTests, testParseWhitespace) {
    ASSERT_EQ(ASSERT_NIL_P(Size::parse("\t1GB\n500MB\r\n")), GIGABYTE + 500 * MEGABYTE);
}

/// @brief it should name the problem in each parse error.
TEST(SizeTests, testParseErrorReasons) {
    constexpr auto
        no_number = "expected a number followed by a unit (B, KB, MB, GB, TB)";
    constexpr auto unit_order = "each unit may appear at most once, largest first";
    const std::vector<std::pair<std::string, std::string>> cases = {
        {"-5", "sizes cannot be negative"},
        {"1.5GB", "fractional numbers are not allowed"},
        {"1KB1B", "expected a space after each unit"},
        {"1MB 1GB", unit_order},
        {"1KB 1KB", unit_order},
        {"", no_number},
        {" \t", no_number},
    };
    for (const auto &[text, reason]: cases) {
        SCOPED_TRACE(text);
        const auto [_, err] = Size::parse(text);
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        ASSERT_EQ(err.data().substr(err.data().find("': ") + 3), reason);
    }
}

/// @brief it should cut a long input to 64 characters in a parse error.
TEST(SizeTests, testParseErrorTruncatesInput) {
    const std::string text = std::string(100, 'x');
    const auto [_, err] = Size::parse(text);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "invalid size '" + std::string(64, 'x') +
            "...': expected a number followed by a unit (B, KB, MB, GB, TB)"
    );
}

/// @brief it should not cut a UTF-8 character when it shortens the input in an error.
TEST(SizeTests, testParseErrorTruncatesOnCharacterBoundary) {
    const auto text = std::string(63, 'x') + "\xd0\x9c" + std::string(40, 'x');
    json::Parser parser(json::json{{"max", text}});
    parser.field<Size>("max");
    const auto err = parser.error();
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_TRUE(err.data().contains("'" + std::string(63, 'x') + "...'"));
}

/// @brief it should replace invalid UTF-8 in a short input when it echoes it in an
/// error.
TEST(SizeTests, testParseErrorReplacesInvalidUTF8) {
    for (const auto *text: {"1\xff", "\xc0\xaf", "4 \xed\xa0\x80", "1\xd0"}) {
        SCOPED_TRACE(text);
        json::Parser parser(json::json{{"m", std::string(text)}});
        parser.field<Size>("m");
        const auto err = parser.error();
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    }
    const auto [_, err] = Size::parse("1\xff");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_TRUE(err.data().starts_with("invalid size '1?'"));
}

/// @brief it should keep valid multi-byte characters when it echoes an input.
TEST(SizeTests, testParseErrorKeepsValidUTF8) {
    const auto [_, err] = Size::parse("4 \xd0\x9c\xd0\x91");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_TRUE(err.data().starts_with("invalid size '4 \xd0\x9c\xd0\x91'"));
}

/// @brief it should reject sizes beyond an int64.
TEST(SizeTests, testParseOverflow) {
    ASSERT_OCCURRED_AS_P(Size::parse("9223372036854775808"), errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(Size::parse("9223373TB"), errors::VALIDATION);
    ASSERT_OCCURRED_AS_P(Size::parse("9223372TB 36854775808B"), errors::VALIDATION);
}

/// @brief it should name the text and the problem in a parse error.
TEST(SizeTests, testParseErrorMessage) {
    const auto [_, err] = Size::parse("4 XB");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "invalid size '4 XB': unknown unit 'XB', expected B, KB, MB, GB, or TB"
    );
}

/// @brief it should read a config field from a number of bytes or a size string.
TEST(SizeTests, testParseField) {
    json::Parser parser(
        json::json{{"number", 1024}, {"text", "256MB"}, {"spaced", "4 MB"}}
    );
    ASSERT_EQ(parser.field<Size>("number"), Size(1024));
    ASSERT_EQ(parser.field<Size>("text"), 256 * MEGABYTE);
    ASSERT_EQ(parser.field<Size>("spaced"), 4 * MEGABYTE);
    ASSERT_EQ(parser.field<Size>("missing", GIGABYTE), GIGABYTE);
    ASSERT_TRUE(parser.ok());
}

/// @brief it should bind an error to a malformed size field.
TEST(SizeTests, testParseFieldInvalid) {
    json::Parser parser(json::json{{"max", "4 XB"}});
    ASSERT_EQ(parser.field<Size>("max"), Size());
    ASSERT_FALSE(parser.ok());
    const auto errs = parser.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    ASSERT_EQ(
        errs[0]["message"],
        "invalid size '4 XB': unknown unit 'XB', expected B, KB, MB, GB, or TB"
    );
}

/// @brief it should bind an error to a negative or non-integer size field.
TEST(SizeTests, testParseFieldInvalidNumber) {
    json::Parser parser(json::json{{"negative", -1}, {"object", {{"a", 1}}}});
    parser.field<Size>("negative");
    parser.field<Size>("object");
    ASSERT_EQ(parser.error_json()["errors"].size(), 2);
}

/// @brief it should reject a fractional JSON number and accept a whole one.
TEST(SizeTests, testParseFieldFractionalNumber) {
    json::Parser parser(json::json{{"fraction", 1.5}, {"whole", 2.0}});
    ASSERT_EQ(parser.field<Size>("fraction"), Size());
    ASSERT_EQ(parser.field<Size>("whole"), Size(2));
    const auto errs = parser.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    ASSERT_EQ(errs[0]["path"], "fraction");
    ASSERT_EQ(errs[0]["message"], "fractional numbers are not allowed");
}

/// @brief it should write a size to JSON as a number of bytes.
TEST(SizeTests, testToJSON) {
    ASSERT_EQ((4 * MEGABYTE).to_json(), 4'000'000);
}
}
