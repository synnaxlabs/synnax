// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <limits>
#include <map>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/args/args.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/time_span.h"
#include "x/cpp/testutil/testutil.h"

namespace x::telem {
/// @brief it should initialize a timespan from a long.
TEST(TimeSpanTests, testConstructor) {
    const auto ts = TimeSpan(5);
    ASSERT_EQ(ts.nanoseconds(), 5);
}

/// @brief it should define each unit at compile time.
TEST(TimeSpanTests, testUnits) {
    static_assert(NANOSECOND.nanoseconds() == 1);
    static_assert(MICROSECOND.nanoseconds() == 1'000);
    static_assert(MILLISECOND.nanoseconds() == 1'000'000);
    static_assert(SECOND.nanoseconds() == 1'000'000'000);
    static_assert(MINUTE.nanoseconds() == 60'000'000'000);
    static_assert(HOUR.nanoseconds() == 3'600'000'000'000);
    static_assert(DAY.nanoseconds() == 86'400'000'000'000);
}

/// @brief it should add two time spans together.
TEST(TimeSpanTests, testAddition) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    const auto ts3 = ts + ts2;
    ASSERT_EQ(ts3.nanoseconds(), 10);
}

/// @brief it should subtract two time spans.
TEST(TimeSpanTests, testSubtraction) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    const auto ts3 = ts - ts2;
    ASSERT_EQ(ts3.nanoseconds(), 0);
}

/// @brief it should multiply two time spans.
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

/// @brief it should divide two time spans.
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

/// @brief it should compare two time spans for equality.
TEST(TimeSpanTests, testEquality) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    ASSERT_TRUE(ts == ts2);
}

/// @brief it should compare two time spans for inequality.
TEST(TimeSpanTests, testInequality) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(6);
    ASSERT_TRUE(ts != ts2);
}

/// @brief it should compare two time spans with less than.
TEST(TimeSpanTests, testLessThan) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(6);
    ASSERT_TRUE(ts < ts2);
}

/// @brief it should compare two time spans with less than or equal.
TEST(TimeSpanTests, testLessThanEqual) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    ASSERT_TRUE(ts <= ts2);
}

/// @brief it should compare two time spans with greater than.
TEST(TimeSpanTests, testGreaterThan) {
    const auto ts = TimeSpan(6);
    const auto ts2 = TimeSpan(5);
    ASSERT_TRUE(ts > ts2);
}

/// @brief it should compare two time spans with greater than or equal.
TEST(TimeSpanTests, testGreaterThanEqual) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(5);
    ASSERT_TRUE(ts >= ts2);
}

/// @brief it should calculate modulo of two time spans.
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

/// @brief it should calculate the delta between two time spans.
TEST(TimeSpanTests, testDelta) {
    const auto ts = TimeSpan(5);
    const auto ts2 = TimeSpan(2);
    const auto ts3 = ts.delta(ts2);
    ASSERT_EQ(ts3.nanoseconds(), 3);
}

/// @brief it should perform arithmetic operations with scalars.
TEST(TimeSpanTests, testScalarOperations) {
    const auto ts = TimeSpan(10);

    const auto ts2 = ts + 5;
    ASSERT_EQ(ts2.nanoseconds(), 15);
    const auto ts3 = 5 + ts;
    ASSERT_EQ(ts3.nanoseconds(), 15);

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

    const auto zero = TimeSpan(0);
    ASSERT_EQ(zero.to_string(), "0s");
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

/// @brief it should parse runs of amounts and units.
TEST(TimeSpanTests, testParseUnitRuns) {
    const std::vector<std::pair<std::string, TimeSpan>> cases = {
        {"30s", 30 * SECOND},
        {"2h 30m", 150 * MINUTE},
        {"2h30m", 150 * MINUTE},
        {"1.5h", 90 * MINUTE},
        {"90min", 90 * MINUTE},
        {"500ms", 500 * MILLISECOND},
        {"250us", 250 * MICROSECOND},
        {"250\xC2\xB5"
         "s",
         250 * MICROSECOND},
        {"250\xCE\xBC"
         "s",
         250 * MICROSECOND},
        {"10ns", 10 * NANOSECOND},
        {"2D 3H", 2 * DAY + 3 * HOUR},
        {".5h", 30 * MINUTE},
        {"14min 7s", 14 * MINUTE + 7 * SECOND},
        {"1 hour 30 minutes", 90 * MINUTE},
        {"2 days", 2 * DAY},
        {"3 secs", 3 * SECOND},
        {"2hrs", 2 * HOUR},
        {"2w", 14 * DAY},
        {"1 week", 7 * DAY},
        {"1mo", 30 * DAY},
        {"2 months", 60 * DAY},
        {"1y", 365 * DAY},
        {"1 Year", 365 * DAY},
        {"5 msec", 5 * MILLISECOND},
        {"3 microseconds", 3 * MICROSECOND},
        {"4 nanoseconds", 4 * NANOSECOND},
        {"  1h 30m  ", 90 * MINUTE},
        {"\xC2\xA0"
         "1\xE2\x80\x89"
         "h\xC2\xA0"
         "30m\xE3\x80\x80",
         90 * MINUTE},
    };
    for (const auto &[text, expected]: cases)
        EXPECT_EQ(ASSERT_NIL_P(TimeSpan::parse(text)), expected) << text;
}

/// @brief it should parse uncommon units.
TEST(TimeSpanTests, testParseUncommonUnits) {
    const std::vector<std::pair<std::string, TimeSpan>> cases = {
        {"2 shakes", 20 * NANOSECOND},
        {"3cs", 30 * MILLISECOND},
        {"3 centiseconds", 30 * MILLISECOND},
        {"4ds", 400 * MILLISECOND},
        {"1 decisecond", 100 * MILLISECOND},
        {"2das", 20 * SECOND},
        {"1 decasecond", 10 * SECOND},
        {"3hs", 300 * SECOND},
        {"1 hectosecond", 100 * SECOND},
        {"2ks", 2000 * SECOND},
        {"1 kilosecond", 1000 * SECOND},
        {"1Ms", 1000000 * SECOND},
        {"1 megasecond", 1000000 * SECOND},
        {"1 milliday", 86400 * MILLISECOND},
        {"2 moments", 180 * SECOND},
        {"1 centiday", 864 * SECOND},
        {"1 deciday", 8640 * SECOND},
        {"1 decaday", 10 * DAY},
        {"1 fortnight", 14 * DAY},
        {"1 microfortnight", 1209600 * MICROSECOND},
        {"1 semester", 180 * DAY},
        {"1 olympiad", 1460 * DAY},
        {"2 lustra", 3650 * DAY},
        {"1 decade", 3650 * DAY},
        {"1 decade 2 decadays", 3670 * DAY},
    };
    for (const auto &[text, expected]: cases)
        EXPECT_EQ(ASSERT_NIL_P(TimeSpan::parse(text)), expected) << text;
}

/// @brief it should read Ms as megaseconds and other cases of it as milliseconds.
TEST(TimeSpanTests, testParseMegasecondCase) {
    ASSERT_EQ(ASSERT_NIL_P(TimeSpan::parse("5Ms")), 5000000 * SECOND);
    for (const auto *text: {"5ms", "5MS", "5mS"})
        EXPECT_EQ(ASSERT_NIL_P(TimeSpan::parse(text)), 5 * MILLISECOND) << text;
}

/// @brief it should parse clock form as hours, minutes, and seconds.
TEST(TimeSpanTests, testParseClock) {
    const std::vector<std::pair<std::string, TimeSpan>> cases = {
        {"1:30", 90 * MINUTE},
        {"0:05", 5 * MINUTE},
        {"1:30:29", 90 * MINUTE + 29 * SECOND},
        {"36:00:00", 36 * HOUR},
        {"0:00:30.25", 30250 * MILLISECOND},
    };
    for (const auto &[text, expected]: cases)
        EXPECT_EQ(ASSERT_NIL_P(TimeSpan::parse(text)), expected) << text;
}

/// @brief it should round trip through to_string.
TEST(TimeSpanTests, testParseToStringRoundTrip) {
    const auto span = 2 * DAY + 3 * HOUR + 500 * MILLISECOND + 7 * MICROSECOND +
                      9 * NANOSECOND;
    ASSERT_EQ(ASSERT_NIL_P(TimeSpan::parse(span.to_string())), span);
}

/// @brief it should return a validation error for text that is not a unit run or a
/// clock.
TEST(TimeSpanTests, testParseInvalid) {
    for (const auto *text:
         {"",
          "   ",
          "soon",
          "5 parsecs",
          "1:",
          "1:30:",
          "1:30:00:00",
          "1h 1:30",
          "45",
          "-5s",
          "2h and 5m",
          "5 minutely",
          "1.h",
          "99999999999999999999s",
          "300y"}) {
        SCOPED_TRACE(text);
        ASSERT_OCCURRED_AS_P(TimeSpan::parse(text), errors::VALIDATION);
    }
}

/// @brief it should read a JSON duration as text or as a number of the given unit.
TEST(SpanFieldTests, testJSON) {
    json::Parser p(json::json{{"text", "1h 30m"}, {"number", 1.5}, {"digits", "2"}});
    ASSERT_EQ(span_field(p, "text", SECOND, SECOND), 90 * MINUTE);
    ASSERT_EQ(span_field(p, "number", SECOND, SECOND), 1500 * MILLISECOND);
    ASSERT_EQ(span_field(p, "digits", SECOND, MILLISECOND), 2 * MILLISECOND);
    ASSERT_EQ(span_field(p, "missing", 3 * SECOND, SECOND), 3 * SECOND);
    ASSERT_NIL(p.error());
}

/// @brief it should read an integer number of nanoseconds exactly.
TEST(SpanFieldTests, testJSONExactNanoseconds) {
    const auto max = std::numeric_limits<std::int64_t>::max();
    json::Parser p(json::json{{"max", max}});
    ASSERT_EQ(span_field(p, "max", SECOND, NANOSECOND), TimeSpan::max());
    ASSERT_NIL(p.error());
}

/// @brief it should round a fractional number to the nearest nanosecond, as
/// TimeSpan::parse does.
TEST(SpanFieldTests, testFractionRounds) {
    json::Parser p(json::json{{"number", 1.001}, {"text", "1.001"}});
    ASSERT_EQ(span_field(p, "number", SECOND, SECOND), 1001 * MILLISECOND);
    ASSERT_EQ(span_field(p, "text", SECOND, SECOND), 1001 * MILLISECOND);
    ASSERT_NIL(p.error());
}

/// @brief it should bind a field error to a number whose span overflows.
TEST(SpanFieldTests, testJSONOverflow) {
    json::Parser p(
        json::json{
            {"whole", std::numeric_limits<std::int64_t>::max()},
            {"fraction", 1e300},
        }
    );
    ASSERT_EQ(span_field(p, "whole", SECOND, SECOND), SECOND);
    ASSERT_EQ(span_field(p, "fraction", SECOND, SECOND), SECOND);
    ASSERT_OCCURRED_AS(p.error(), errors::VALIDATION);
}

/// @brief it should bind a field error to a JSON duration that is not text or a
/// number.
TEST(SpanFieldTests, testJSONInvalid) {
    json::Parser p(json::json{{"text", "soon"}, {"flag", true}});
    ASSERT_EQ(span_field(p, "text", SECOND, SECOND), SECOND);
    ASSERT_EQ(span_field(p, "flag", SECOND, SECOND), SECOND);
    ASSERT_OCCURRED_AS(p.error(), errors::VALIDATION);
}

/// @brief it should read an argument as text or as a number of the given unit.
TEST(SpanFieldTests, testArgs) {
    args::Parser p(std::vector<std::string>{"program", "--a", "500ms", "--b", "30"});
    ASSERT_EQ(span_field(p, "a", SECOND, SECOND), 500 * MILLISECOND);
    ASSERT_EQ(span_field(p, "b", SECOND, SECOND), 30 * SECOND);
    ASSERT_EQ(span_field(p, "c", 3 * SECOND, SECOND), 3 * SECOND);
    ASSERT_NIL(p.error());
}

/// @brief it should bind a field error to an argument that is not text or a number.
TEST(SpanFieldTests, testArgsInvalid) {
    args::Parser p(std::vector<std::string>{"program", "--a", "30x"});
    ASSERT_EQ(span_field(p, "a", SECOND, SECOND), SECOND);
    ASSERT_OCCURRED_AS(p.error(), errors::VALIDATION);
}

/// @brief it should serialize to JSON as a number of nanoseconds, alone, in a list, and
/// in a map.
TEST(TimeSpanTests, testJSON) {
    const x::json::json j = 5 * SECOND;
    EXPECT_EQ(j, x::json::json(5000000000));
    EXPECT_EQ(TimeSpan::parse(x::json::Parser(j)), 5 * SECOND);
    const x::json::json list = std::vector{TimeSpan(5), TimeSpan(7)};
    EXPECT_EQ(list, x::json::json::parse("[5, 7]"));
    const x::json::json map = std::map<std::string, TimeSpan>{{"a", TimeSpan(5)}};
    EXPECT_EQ(map, x::json::json::parse(R"({"a": 5})"));
}
}
