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
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/number.h"
#include "x/cpp/json/text.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"

namespace x::json {
namespace {
constexpr double INF = std::numeric_limits<double>::infinity();
constexpr double NaN = std::numeric_limits<double>::quiet_NaN();
constexpr std::uint64_t UINT64_MAX_VALUE = std::numeric_limits<std::uint64_t>::max();

/// @brief checks that text parses to a number with the given integer and float values.
void expect_number(
    const std::string &text,
    const std::optional<std::int64_t> i,
    const std::optional<std::uint64_t> u,
    const double f
) {
    const auto n = ASSERT_NIL_P(Number::parse(text));
    EXPECT_EQ(n.to_int64(), i);
    EXPECT_EQ(n.to_uint64(), u);
    EXPECT_EQ(n.to_float64(), f);
}

/// @brief checks that text parses as a quoted number with the given integer and float
/// values.
void expect_quoted(
    const std::string &text,
    const std::optional<std::int64_t> i,
    const std::optional<std::uint64_t> u,
    const double f
) {
    const auto n = ASSERT_NIL_P(Number::parse_quoted(text));
    EXPECT_EQ(n.to_int64(), i);
    EXPECT_EQ(n.to_uint64(), u);
    EXPECT_EQ(n.to_float64(), f);
}

/// @brief returns the error that check_fits gives for the number text and dt.
errors::Error fits(const std::string &text, const telem::DataType &dt) {
    return ASSERT_NIL_P(Number::parse(text)).check_fits(dt);
}
}

/// @brief it should hold a small integer exactly.
TEST(Number, ParsesSmallInteger) {
    expect_number("3", 3, 3, 3.0);
}

/// @brief it should hold a whole decimal as an integer.
TEST(Number, ParsesWholeDecimal) {
    expect_number("3.0", 3, 3, 3.0);
}

/// @brief it should hold an integer written with an exponent as an integer.
TEST(Number, ParsesIntegerWithExponent) {
    expect_number("1e2", 100, 100, 100.0);
}

/// @brief it should hold a negative integer only as a signed integer.
TEST(Number, ParsesNegativeInteger) {
    expect_number("-3", -3, std::nullopt, -3.0);
}

/// @brief it should hold an integer past the precision of a double exactly.
TEST(Number, ParsesIntegerPastFloatPrecision) {
    expect_number(
        "9007199254740993",
        9007199254740993,
        9007199254740993,
        9007199254740992.0
    );
}

/// @brief it should keep a fraction that a double rounds away from being an integer.
TEST(Number, KeepsFractionThatFloatRoundsAway) {
    expect_number("9007199254740993.5", std::nullopt, std::nullopt, 9007199254740994.0);
}

/// @brief it should hold an integer past an int64 as a uint64.
TEST(Number, ParsesIntegerPastInt64) {
    expect_number(
        "18446744073709551615",
        std::nullopt,
        UINT64_MAX_VALUE,
        1.8446744073709552e19
    );
}

/// @brief it should hold the smallest int64 exactly.
TEST(Number, ParsesSmallestInt64) {
    expect_number(
        "-9223372036854775808",
        std::numeric_limits<std::int64_t>::min(),
        std::nullopt,
        -9223372036854775808.0
    );
}

/// @brief it should hold an integer past a uint64 as a double.
TEST(Number, ParsesIntegerPastUint64) {
    expect_number("1e20", std::nullopt, std::nullopt, 1e20);
}

/// @brief it should hold the largest int64 in hex exactly.
TEST(Number, ParsesQuotedLargestInt64Hex) {
    const auto max = std::numeric_limits<std::int64_t>::max();
    expect_quoted("0x7FFFFFFFFFFFFFFF", max, max, 9223372036854775807.0);
}

/// @brief it should hold the smallest int64 in hex exactly.
TEST(Number, ParsesQuotedSmallestInt64Hex) {
    expect_quoted(
        "-0x8000000000000000",
        std::numeric_limits<std::int64_t>::min(),
        std::nullopt,
        -9223372036854775808.0
    );
}

/// @brief it should hold the largest uint64 in hex only as a uint64.
TEST(Number, ParsesQuotedLargestUint64Hex) {
    expect_quoted(
        "0xffffffffffffffff",
        std::nullopt,
        UINT64_MAX_VALUE,
        1.8446744073709552e19
    );
}

/// @brief it should hold a hex integer past a uint64 as a double.
TEST(Number, ParsesQuotedHexPastUint64) {
    expect_quoted(
        "0x10000000000000000",
        std::nullopt,
        std::nullopt,
        1.8446744073709552e19
    );
}

/// @brief it should read a hex fraction and a binary exponent.
TEST(Number, ParsesQuotedHexFraction) {
    expect_quoted("0x1.8", std::nullopt, std::nullopt, 1.5);
    expect_quoted("0X1P4", 16, 16, 16.0);
}

/// @brief it should read each form of infinity in any case, with a sign.
TEST(Number, ParsesQuotedInfinity) {
    for (const std::string text: {"inf", "+Infinity", "INF"})
        EXPECT_EQ(ASSERT_NIL_P(Number::parse_quoted(text)).to_float64(), INF) << text;
    for (const std::string text: {"-inf", "-INFINITY"})
        EXPECT_EQ(ASSERT_NIL_P(Number::parse_quoted(text)).to_float64(), -INF) << text;
}

/// @brief it should read each form of NaN in any case, with a sign.
TEST(Number, ParsesQuotedNaN) {
    for (const std::string text: {"nan", "-NaN", "NAN()", "nan(chars_1)"})
        EXPECT_TRUE(std::isnan(ASSERT_NIL_P(Number::parse_quoted(text)).to_float64()))
            << text;
}

/// @brief it should trim whitespace from each end of its text.
TEST(Number, TrimsQuotedWhitespace) {
    expect_quoted(" \t\n12\r ", 12, 12, 12.0);
    expect_quoted("\v0x10\f", 16, 16, 16.0);
}

/// @brief it should reject text that is not one whole number.
TEST(Number, RejectsQuotedTextThatIsNotNumber) {
    for (const std::string text: {"0x", "0x1.8pz", "nan(a b)", "1 2"}) {
        const auto err = Number::parse_quoted(text).second;
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        EXPECT_EQ(err.data(), "invalid number \"" + text + "\"");
    }
}

/// @brief it should keep the sign of a negative zero as a double.
TEST(Number, KeepsNegativeZero) {
    const auto n = ASSERT_NIL_P(Number::parse("-0.0"));
    ASSERT_EQ(n.to_int64(), 0);
    ASSERT_EQ(n.to_uint64(), 0U);
    ASSERT_TRUE(std::signbit(n.to_float64()));
}

/// @brief it should multiply an integer by a factor.
TEST(Number, MultipliesIntegerToInt64) {
    ASSERT_EQ(Number(std::int64_t{-3}).to_int64_times(1000), -3000);
}

/// @brief it should refuse a product of an integer that an int64 does not hold.
TEST(Number, RefusesProductPastInt64) {
    ASSERT_FALSE(Number(std::int64_t{1} << 62).to_int64_times(2).has_value());
}

/// @brief it should truncate the product of a float toward zero.
TEST(Number, TruncatesFloatProductToInt64) {
    ASSERT_EQ(Number(-1.25).to_int64_times(2), -2);
}

/// @brief it should refuse an integer that 64 bits do not hold, though a double rounds
/// it into range.
TEST(Number, RefusesProductOfIntegerBelowInt64) {
    const auto n = ASSERT_NIL_P(Number::parse("-9223372036854775809"));
    ASSERT_FALSE(n.to_int64_times(1).has_value());
}

/// @brief it should convert a whole double to an exact integer.
TEST(Number, ConvertsWholeDoubleToInteger) {
    const Number n(3.0);
    ASSERT_EQ(n.to_int64(), 3);
    ASSERT_EQ(n.to_uint64(), 3U);
}

/// @brief it should convert a numeric sample to a number without losing precision.
TEST(Number, ConvertsSample) {
    const auto max = std::numeric_limits<std::uint64_t>::max();
    ASSERT_EQ(to_number(max).value().to_uint64(), max);
    ASSERT_EQ(to_number(std::int8_t{-3}).value().to_int64(), -3);
    ASSERT_EQ(to_number(0.5F).value().to_float64(), 0.5);
}

/// @brief it should not convert a sample that is not numeric.
TEST(Number, RejectsSampleThatIsNotNumeric) {
    ASSERT_FALSE(to_number(std::string("1")).has_value());
}

/// @brief it should hold a fraction only as a double.
TEST(Number, ParsesFraction) {
    expect_number("2.5", std::nullopt, std::nullopt, 2.5);
}

/// @brief it should read a number too small for a double as zero.
TEST(Number, ParsesUnderflowAsZero) {
    expect_number("1e-400", std::nullopt, std::nullopt, 0.0);
}

/// @brief it should read a number at the smallest exponent.
TEST(Number, ParsesSmallestExponent) {
    expect_number("1e-1048576", std::nullopt, std::nullopt, 0.0);
}

/// @brief it should hold an integer negative zero as the integer zero.
TEST(Number, ParsesIntegerNegativeZero) {
    expect_number("-0", 0, 0, 0.0);
}

/// @brief it should read a decimal of several digits as the nearest double.
TEST(Number, ParsesDecimalOfSeveralDigits) {
    expect_number("1234.5678", std::nullopt, std::nullopt, 1234.5678);
}

/// @brief it should read a whole number with a negative exponent as a fraction.
TEST(Number, ParsesWholeNumberWithNegativeExponent) {
    expect_number("25e-1", std::nullopt, std::nullopt, 2.5);
}

/// @brief it should read powers of ten at and past the exact ones as the nearest
/// double.
TEST(Number, ParsesPowersOfTenPastExactOnes) {
    expect_number("1e22", std::nullopt, std::nullopt, 1e22);
    expect_number("1e23", std::nullopt, std::nullopt, 1e23);
    expect_number("1e-23", std::nullopt, std::nullopt, 1e-23);
}

/// @brief it should read more digits than a double holds as the nearest double.
TEST(Number, ParsesMoreDigitsThanDoubleHolds) {
    expect_number("0.30000000000000000001", std::nullopt, std::nullopt, 0.3);
}

/// @brief it should reject text that is not a number.
TEST(Number, RejectsWord) {
    const auto [n, err] = Number::parse("x");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), R"(invalid number "x")");
}

/// @brief it should reject text that is not a decimal number.
TEST(Number, RejectsMalformedDecimal) {
    for (const std::string text: {"-", ".", "1.2.3", "1e", "1e-1048577", "0e1048577"}) {
        const auto [n, err] = Number::parse(text);
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        ASSERT_EQ(err.data(), "invalid number \"" + text + "\"");
    }
}

/// @brief it should reject a sign that another sign follows.
TEST(Number, RejectsDoubleSign) {
    const auto [n, err] = Number::parse("+-5");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), R"(invalid number "+-5")");
}

/// @brief it should reject a number past the range of a double.
TEST(Number, RejectsNumberPastFloat) {
    const auto [n, err] = Number::parse("1e999");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), R"(invalid number "1e999")");
}

/// @brief it should reject a fraction for an integer data type.
TEST(NumberCheckFits, RejectsFractionForInteger) {
    const auto err = fits("1.5", telem::INT64_T);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "1.5 is not an integer");
}

/// @brief it should print the text of a fraction that a double rounds away.
TEST(NumberCheckFits, PrintsTextOfRoundedFraction) {
    const auto err = fits("9007199254740993.5", telem::INT64_T);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "9007199254740993.5 is not an integer");
}

/// @brief it should reject a uint64 past an int64 for an int64 data type.
TEST(NumberCheckFits, RejectsUint64ForInt64) {
    const auto err = fits("18446744073709551615", telem::INT64_T);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "18446744073709551615 is out of range for int64");
}

/// @brief it should reject an integer below an int64 that a double rounds to the
/// smallest int64.
TEST(NumberCheckFits, RejectsIntegerBelowInt64) {
    const auto err = fits("-9223372036854775809", telem::INT64_T);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "-9223372036854775809 is out of range for int64");
}

/// @brief it should reject a negative number for an unsigned data type.
TEST(NumberCheckFits, RejectsNegativeForUnsigned) {
    const auto err = fits("-1", telem::UINT64_T);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "-1 is out of range for uint64");
}

/// @brief it should reject an integer past the range of a small data type.
TEST(NumberCheckFits, RejectsIntegerPastInt8) {
    const auto err = fits("128", telem::INT8_T);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "128 is out of range for int8");
}

/// @brief it should take the bounds of a small data type.
TEST(NumberCheckFits, AcceptsInt8Bounds) {
    ASSERT_NIL(fits("-128", telem::INT8_T));
    ASSERT_NIL(fits("127", telem::INT8_T));
}

/// @brief it should take a whole double at the top of an unsigned range.
TEST(NumberCheckFits, AcceptsWholeFloatAtUint8Bound) {
    ASSERT_NIL(Number(255.0).check_fits(telem::UINT8_T));
}

/// @brief it should reject a float past the range of a float32.
TEST(NumberCheckFits, RejectsFloat32Overflow) {
    const auto err = fits("1e39", telem::FLOAT32_T);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "1e39 overflows float32");
}

/// @brief it should take any number for a float64 data type.
TEST(NumberCheckFits, AcceptsAnyNumberForFloat64) {
    ASSERT_NIL(fits("1e300", telem::FLOAT64_T));
    ASSERT_NIL(fits("9007199254740993.5", telem::FLOAT64_T));
}

/// @brief it should reject NaN for an integer data type.
TEST(NumberCheckFits, RejectsNaNForInteger) {
    const auto err = Number(NaN).check_fits(telem::INT8_T);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "NaN is not an integer");
}

/// @brief it should reject a whole float past the range of an integer data type.
TEST(NumberCheckFits, RejectsWholeFloatPastInt8) {
    const auto err = Number(300.0).check_fits(telem::INT8_T);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "300 is out of range for int8");
}

/// @brief it should print a number that is not finite by name.
TEST(NumberToString, PrintsNonFiniteByName) {
    ASSERT_EQ(Number(NaN).to_string(), "NaN");
    ASSERT_EQ(Number(INF).to_string(), "Infinity");
    ASSERT_EQ(Number(-INF).to_string(), "-Infinity");
}

/// @brief it should print a double in plain form from 1e-6 up to 1e21.
TEST(NumberToString, PrintsPlainForm) {
    ASSERT_EQ(Number(1.5).to_string(), "1.5");
    ASSERT_EQ(Number(123456.0).to_string(), "123456");
    ASSERT_EQ(Number(0.000123).to_string(), "0.000123");
    ASSERT_EQ(Number(-0.0).to_string(), "-0");
    ASSERT_EQ(Number(1e6).to_string(), "1000000");
    ASSERT_EQ(Number(1e-5).to_string(), "0.00001");
    ASSERT_EQ(Number(9007199254740994.0).to_string(), "9007199254740994");
}

/// @brief it should print a double with an exponent below 1e-6 and from 1e21.
TEST(NumberToString, PrintsExponentForm) {
    ASSERT_EQ(Number(1e21).to_string(), "1e+21");
    ASSERT_EQ(Number(1.5e-7).to_string(), "1.5e-7");
    ASSERT_EQ(Number(1e100).to_string(), "1e+100");
}

/// @brief it should print an integer parsed from text without its exponent.
TEST(NumberToString, PrintsParsedIntegerExactly) {
    const auto n = ASSERT_NIL_P(Number::parse("1e2"));
    ASSERT_EQ(n.to_string(), "100");
}

/// @brief it should parse a decimal number as the nearest double.
TEST(ParseFloat64, Parses) {
    EXPECT_EQ(ASSERT_NIL_P(parse_float64("-122.41941550000")), -122.4194155);
    EXPECT_EQ(ASSERT_NIL_P(parse_float64("1e3")), 1000);
    EXPECT_EQ(ASSERT_NIL_P(parse_float64(".5")), 0.5);
    EXPECT_EQ(ASSERT_NIL_P(parse_float64("+7")), 7);
    EXPECT_EQ(
        ASSERT_NIL_P(parse_float64("18446744073709551617")),
        18446744073709551616.0
    );
    EXPECT_EQ(ASSERT_NIL_P(parse_float64("1e-400")), 0);
}

/// @brief it should reject text that is not a decimal number or is past the range of a
/// double.
TEST(ParseFloat64, Rejects) {
    for (const auto *text: {"", "nan", "inf", "0x10", "1e999", "1.2.3", " 1"}) {
        const auto [v, err] = parse_float64(text);
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        EXPECT_EQ(err.data(), "invalid number " + quote(text));
    }
}

/// @brief it should reject a number whose exponent is past ±2^20.
TEST(ParseFloat64, RejectsExponentPastBound) {
    for (const auto *text: {"1e-1048577", "0e1048577"}) {
        const auto [v, err] = parse_float64(text);
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        EXPECT_EQ(err.data(), "invalid number " + quote(text));
    }
}

/// @brief it should append the shortest JSON number that reads back as the double.
TEST(AppendFloat, AppendsShortestNumber) {
    for (const auto &[v, expected]: std::vector<std::pair<double, std::string>>{
             {40.0, "40"},
             {0.1, "0.1"},
             {-0.0, "-0"},
             {1e-6, "0.000001"},
             {1e20, "100000000000000000000"},
             {1e21, "1e+21"},
             {1e-7, "1e-7"},
             {1.5e-10, "1.5e-10"},
             {5e-324, "5e-324"},
             {std::numeric_limits<double>::max(), "1.7976931348623157e+308"},
         }) {
        std::string out = "x";
        ASSERT_NIL(append_float(v, out));
        EXPECT_EQ(out, "x" + expected);
    }
}

/// @brief it should reject a double that JSON cannot hold, appending nothing.
TEST(AppendFloat, RejectsNumberJSONCannotHold) {
    for (const auto &[v, expected]: std::vector<std::pair<double, std::string>>{
             {NaN, "NaN is not a JSON number"},
             {INF, "Infinity is not a JSON number"},
             {-INF, "-Infinity is not a JSON number"},
         }) {
        std::string out;
        const auto err = append_float(v, out);
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        EXPECT_EQ(err.data(), expected);
        EXPECT_EQ(out, "");
    }
}
}
