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
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/payload/number.h"
#include "x/cpp/testutil/testutil.h"

namespace x::payload {
constexpr double INF = std::numeric_limits<double>::infinity();
constexpr std::int64_t INT64_MIN_VALUE = std::numeric_limits<std::int64_t>::min();
constexpr std::uint64_t UINT64_MAX_VALUE = std::numeric_limits<std::uint64_t>::max();

/// @brief it should parse a float from a JSON number.
TEST(PayloadFloat, ParseNumber) {
    const x::json::Parser parser(x::json::json(1.5));
    const auto f = Float::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(f.value, 1.5);
}

/// @brief it should parse a non-finite float from its text.
TEST(PayloadFloat, ParseNonFiniteText) {
    const x::json::Parser parser(x::json::json("-Infinity"));
    const auto f = Float::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(f.value, -INF);
}

/// @brief it should parse NaN from its text.
TEST(PayloadFloat, ParseNaNText) {
    const x::json::Parser parser(x::json::json("NaN"));
    const auto f = Float::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_TRUE(std::isnan(f.value));
}

/// @brief it should reject text that names no float.
TEST(PayloadFloat, ParseInvalidText) {
    const x::json::Parser parser(x::json::json("inf"));
    Float::parse(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
}

/// @brief it should write a float as a number when finite and as text when not.
TEST(PayloadFloat, ToJSON) {
    EXPECT_EQ(Float{2.5}.to_json(), 2.5);
    EXPECT_EQ(Float{INF}.to_json(), "Infinity");
    EXPECT_EQ(Float{-INF}.to_json(), "-Infinity");
    EXPECT_EQ(Float{std::numeric_limits<double>::quiet_NaN()}.to_json(), "NaN");
}

/// @brief it should parse an integer from a string of decimal digits or a number.
TEST(PayloadInteger, Parse) {
    const x::json::Parser parser(x::json::json("-9223372036854775808"));
    const auto i = Integer::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(i.value, INT64_MIN_VALUE);
    const x::json::Parser number_parser(x::json::json(-12));
    const auto number = Integer::parse(number_parser);
    ASSERT_NIL(number_parser.error());
    EXPECT_EQ(number.value, -12);
}

/// @brief it should reject an integer that is out of range or not decimal digits.
TEST(PayloadInteger, ParseInvalid) {
    for (const auto &value: std::vector<x::json::json>{
             "9223372036854775808",
             "+1",
             "1.5",
             " 1",
             "",
             9223372036854775808ULL,
             true,
         }) {
        SCOPED_TRACE(value.dump());
        const x::json::Parser parser(value);
        Integer::parse(parser);
        ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
        EXPECT_EQ(
            parser.errors->at(0)["message"],
            "cannot parse an integer from " + value.dump()
        );
    }
}

/// @brief it should write every digit of an integer as a string.
TEST(PayloadInteger, ToJSON) {
    EXPECT_EQ(Integer{INT64_MIN_VALUE}.to_json(), "-9223372036854775808");
    EXPECT_EQ(Integer{1}.to_json(), "1");
}

/// @brief it should parse an unsigned integer from a string of decimal digits.
TEST(PayloadUnsigned, Parse) {
    const x::json::Parser parser(x::json::json("18446744073709551615"));
    const auto u = Unsigned::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(u.value, UINT64_MAX_VALUE);
}

/// @brief it should parse an unsigned integer from a positive signed JSON number.
TEST(PayloadUnsigned, ParseSignedNumber) {
    const x::json::Parser parser(x::json::json(5));
    const auto u = Unsigned::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(u.value, 5);
}

/// @brief it should reject a negative or out of range unsigned integer.
TEST(PayloadUnsigned, ParseInvalid) {
    for (const auto &value:
         std::vector<x::json::json>{"-1", "18446744073709551616", -1, "+1"}) {
        SCOPED_TRACE(value.dump());
        const x::json::Parser parser(value);
        Unsigned::parse(parser);
        ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
        EXPECT_EQ(
            parser.errors->at(0)["message"],
            "cannot parse an unsigned integer from " + value.dump()
        );
    }
}

/// @brief it should write every digit of an unsigned integer as a string.
TEST(PayloadUnsigned, ToJSON) {
    EXPECT_EQ(Unsigned{UINT64_MAX_VALUE}.to_json(), "18446744073709551615");
}

/// @brief it should keep a non-finite float through its protobuf form.
TEST(PayloadFloat, RoundTripsNonFiniteProto) {
    EXPECT_EQ(Float::from_proto(Float{-INF}.to_proto()).value, -INF);
    EXPECT_TRUE(
        std::isnan(
            Float::from_proto(
                Float{std::numeric_limits<double>::quiet_NaN()}.to_proto()
            )
                .value
        )
    );
}

/// @brief it should keep the least signed integer through its protobuf form.
TEST(PayloadInteger, RoundTripsLimitProto) {
    EXPECT_EQ(
        Integer::from_proto(Integer{INT64_MIN_VALUE}.to_proto()).value,
        INT64_MIN_VALUE
    );
}

/// @brief it should keep the greatest unsigned integer through its protobuf form.
TEST(PayloadUnsigned, RoundTripsLimitProto) {
    EXPECT_EQ(
        Unsigned::from_proto(Unsigned{UINT64_MAX_VALUE}.to_proto()).value,
        UINT64_MAX_VALUE
    );
}
}
