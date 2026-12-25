// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <bit>
#include <cmath>
#include <cstdint>
#include <limits>
#include <string>
#include <string_view>
#include <tuple>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/convert.h"
#include "x/cpp/json/field.h"
#include "x/cpp/payload/types.gen.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace x::json {
namespace {
constexpr std::int64_t PAST_2_TO_53 = (std::int64_t{1} << 53) + 1;
constexpr auto INT64_MIN_VALUE = std::numeric_limits<std::int64_t>::min();
constexpr auto INT64_MAX_VALUE = std::numeric_limits<std::int64_t>::max();
constexpr auto UINT64_MAX_VALUE = std::numeric_limits<std::uint64_t>::max();
constexpr double NaN = std::numeric_limits<double>::quiet_NaN();

std::vector<Enum> on_off() {
    return {{"OFF", 0.0}, {"ON", 1.0}};
}

/// @brief returns the series that a Decoder for field appends raw to.
telem::Series decode(Field field, const std::string_view raw) {
    telem::Series dst(field.data_type, 2);
    auto d = ASSERT_NIL_P(Decoder::create(std::move(field)));
    EXPECT_NIL(d.append(raw, dst));
    EXPECT_EQ(dst.size(), 1);
    return dst;
}

/// @brief returns the error that a Decoder for field gives for raw, checking that it
/// appends nothing.
errors::Error decode_error(Field field, const std::string_view raw) {
    telem::Series dst(field.data_type, 2);
    auto d = ASSERT_NIL_P(Decoder::create(std::move(field)));
    auto err = d.append(raw, dst);
    EXPECT_EQ(dst.size(), 0);
    return err;
}

/// @brief returns the error that creating a Decoder for field gives.
errors::Error create_error(Field field) {
    return Decoder::create(std::move(field)).second;
}

/// @brief returns the series that a Decoder for field appends v to.
telem::Series decode_float(Field field, const double v) {
    telem::Series dst(field.data_type, 2);
    const auto d = ASSERT_NIL_P(Decoder::create(std::move(field)));
    EXPECT_NIL(d.append_float(v, dst));
    return dst;
}

/// @brief returns the error that a Decoder for field gives for v.
errors::Error decode_float_error(Field field, const double v) {
    telem::Series dst(field.data_type, 2);
    const auto d = ASSERT_NIL_P(Decoder::create(std::move(field)));
    return d.append_float(v, dst);
}

/// @brief returns the JSON text that an Encoder for field gives for v.
std::string encode(Field field, const telem::SampleValue &v) {
    const telem::Series s(v, field.data_type);
    const auto e = ASSERT_NIL_P(Encoder::create(std::move(field)));
    std::string out;
    EXPECT_NIL(e.append(s, 0, out));
    return out;
}

/// @brief returns the error that an Encoder for field gives for v, checking that it
/// appends nothing.
errors::Error encode_error(Field field, const telem::SampleValue &v) {
    const telem::Series s(v, field.data_type);
    const auto e = ASSERT_NIL_P(Encoder::create(std::move(field)));
    std::string out = "x";
    auto err = e.append(s, 0, out);
    EXPECT_EQ(out, "x");
    return err;
}

/// @brief returns the error that creating an Encoder for field gives.
errors::Error create_encoder_error(Field field) {
    return Encoder::create(std::move(field)).second;
}

struct EncodeCase {
    Field field;
    telem::SampleValue sample;
    std::string expected;
};

void expect_encodes(const std::vector<EncodeCase> &cases) {
    for (const auto &c: cases)
        EXPECT_EQ(encode(c.field, c.sample), c.expected);
}
}

/// @brief it should convert a float.
TEST(Decoder, ConvertsFloat) {
    ASSERT_EQ(decode({.data_type = telem::FLOAT64_T}, "1.5").at<double>(0), 1.5);
}

/// @brief it should convert a float32.
TEST(Decoder, ConvertsFloat32) {
    ASSERT_EQ(decode({.data_type = telem::FLOAT32_T}, "0.25").at<float>(0), 0.25F);
}

/// @brief it should convert a number past the largest float32 that rounds to it.
TEST(Decoder, ConvertsRoundedFloat32Max) {
    constexpr auto max = std::numeric_limits<float>::max();
    ASSERT_EQ(
        decode({.data_type = telem::FLOAT32_T}, "3.4028235e38").at<float>(0),
        max
    );
    ASSERT_EQ(
        decode({.data_type = telem::FLOAT32_T}, R"("-3.4028235e+38")").at<float>(0),
        -max
    );
}

/// @brief it should convert an int64 past the precision of a double.
TEST(Decoder, ConvertsInt64PastFloatPrecision) {
    ASSERT_EQ(
        decode({.data_type = telem::INT64_T}, "9007199254740993").at<std::int64_t>(0),
        PAST_2_TO_53
    );
}

/// @brief it should convert the largest uint64.
TEST(Decoder, ConvertsLargestUint64) {
    ASSERT_EQ(
        decode({.data_type = telem::UINT64_T}, "18446744073709551615")
            .at<std::uint64_t>(0),
        UINT64_MAX_VALUE
    );
}

/// @brief it should convert a negative int8.
TEST(Decoder, ConvertsNegativeInt8) {
    ASSERT_EQ(
        decode({.data_type = telem::INT8_T}, "-2").at<std::int8_t>(0),
        std::int8_t{-2}
    );
}

/// @brief it should convert a whole float into an integer.
TEST(Decoder, ConvertsWholeFloatToInteger) {
    ASSERT_EQ(
        decode({.data_type = telem::INT16_T}, "-3.0").at<std::int16_t>(0),
        std::int16_t{-3}
    );
}

/// @brief it should convert a whole decimal past the precision of a double.
TEST(Decoder, ConvertsWholeDecimalPastFloatPrecision) {
    ASSERT_EQ(
        decode({.data_type = telem::INT64_T}, "9007199254740993.0").at<std::int64_t>(0),
        PAST_2_TO_53
    );
}

/// @brief it should convert an exponent past the precision of a double.
TEST(Decoder, ConvertsExponentPastFloatPrecision) {
    ASSERT_EQ(
        decode({.data_type = telem::INT64_T}, "9007199254740993e0").at<std::int64_t>(0),
        PAST_2_TO_53
    );
}

/// @brief it should convert a whole number with a negative exponent.
TEST(Decoder, ConvertsNegativeExponentToWholeNumber) {
    ASSERT_EQ(decode({.data_type = telem::INT32_T}, "4000e-3").at<std::int32_t>(0), 4);
}

/// @brief it should convert the largest uint64 with an exponent.
TEST(Decoder, ConvertsLargestUint64WithExponent) {
    ASSERT_EQ(
        decode({.data_type = telem::UINT64_T}, "1.8446744073709551615e19")
            .at<std::uint64_t>(0),
        UINT64_MAX_VALUE
    );
}

/// @brief it should convert the smallest int64 with a decimal point.
TEST(Decoder, ConvertsSmallestInt64WithDecimalPoint) {
    ASSERT_EQ(
        decode({.data_type = telem::INT64_T}, "-9223372036854775808.0")
            .at<std::int64_t>(0),
        INT64_MIN_VALUE
    );
}

/// @brief it should convert a negative zero into an unsigned integer.
TEST(Decoder, ConvertsNegativeZeroToUnsigned) {
    ASSERT_EQ(
        decode({.data_type = telem::UINT8_T}, "-0.0").at<std::uint8_t>(0),
        std::uint8_t{0}
    );
}

/// @brief it should convert true into a number.
TEST(Decoder, ConvertsTrueToNumber) {
    ASSERT_EQ(
        decode({.data_type = telem::UINT8_T}, "true").at<std::uint8_t>(0),
        std::uint8_t{1}
    );
}

/// @brief it should convert a number other than 0 into true.
TEST(Decoder, ConvertsNumberToBoolean) {
    ASSERT_EQ(
        decode({.data_type = telem::BOOLEAN_T}, "2").at<std::uint8_t>(0),
        std::uint8_t{1}
    );
}

/// @brief it should convert an enum label.
TEST(Decoder, ConvertsEnumLabel) {
    ASSERT_EQ(
        decode({.data_type = telem::UINT8_T, .enums = on_off()}, R"("ON")")
            .at<std::uint8_t>(0),
        std::uint8_t{1}
    );
}

/// @brief it should convert an enum label that holds an escape.
TEST(Decoder, ConvertsEscapedEnumLabel) {
    ASSERT_EQ(
        decode({.data_type = telem::UINT8_T, .enums = on_off()}, R"("\u004fN")")
            .at<std::uint8_t>(0),
        std::uint8_t{1}
    );
}

/// @brief it should report an enum label, escaped or not, as a label.
TEST(Decoder, ReportsLabel) {
    auto d = ASSERT_NIL_P(
        Decoder::create({.data_type = telem::FLOAT64_T, .enums = on_off()})
    );
    ASSERT_TRUE(d.labeled(R"("ON")"));
    ASSERT_TRUE(d.labeled(R"("\u004fN")"));
}

/// @brief it should not report a string that is no enum label as a label.
TEST(Decoder, DoesNotReportOtherStringAsLabel) {
    auto d = ASSERT_NIL_P(
        Decoder::create({.data_type = telem::FLOAT64_T, .enums = on_off()})
    );
    ASSERT_FALSE(d.labeled(R"("1")"));
}

/// @brief it should not report a string as a label for a field with no enums.
TEST(Decoder, DoesNotReportLabelOfFieldWithNoEnums) {
    auto d = ASSERT_NIL_P(Decoder::create({.data_type = telem::FLOAT64_T}));
    ASSERT_FALSE(d.labeled(R"("ON")"));
}

/// @brief it should not report a value that is not a string as a label.
TEST(Decoder, DoesNotReportValueThatIsNotStringAsLabel) {
    auto d = ASSERT_NIL_P(
        Decoder::create({.data_type = telem::FLOAT64_T, .enums = on_off()})
    );
    ASSERT_FALSE(d.labeled("1"));
}

/// @brief it should convert an int64 enum past 2^53.
TEST(Decoder, ConvertsInt64EnumPast2To53) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::INT64_T,
             .enums = {{"BIG", std::int64_t{PAST_2_TO_53}}}},
            R"("BIG")"
        )
            .at<std::int64_t>(0),
        PAST_2_TO_53
    );
}

/// @brief it should convert the largest uint64 enum.
TEST(Decoder, ConvertsLargestUint64Enum) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::UINT64_T, .enums = {{"MAX", UINT64_MAX_VALUE}}},
            R"("MAX")"
        )
            .at<std::uint64_t>(0),
        UINT64_MAX_VALUE
    );
}

/// @brief it should convert a boolean enum into a number.
TEST(Decoder, ConvertsBooleanEnumToNumber) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::INT8_T, .enums = {{"ON", std::uint8_t{1}}}},
            R"("ON")"
        )
            .at<std::int8_t>(0),
        std::int8_t{1}
    );
}

/// @brief it should convert an enum label whose number is outside the range.
TEST(Decoder, ConvertsEnumOutsideRange) {
    const auto s = decode(
        {.data_type = telem::FLOAT64_T,
         .enums = {{"OFF", -1.0}, {"FAULT", NaN}},
         .range = telem::UINT64_T},
        R"("OFF")"
    );
    ASSERT_EQ(s.at<double>(0), -1.0);
}

/// @brief it should convert a NaN enum label in an integer range.
TEST(Decoder, ConvertsNaNEnumInRange) {
    const auto s = decode(
        {.data_type = telem::FLOAT64_T,
         .enums = {{"FAULT", NaN}},
         .range = telem::INT64_T},
        R"("FAULT")"
    );
    ASSERT_TRUE(std::isnan(s.at<double>(0)));
}

/// @brief it should reject a repeated name in a large JSON object.
TEST(Decoder, RejectsRepeatedNameInLargeJSONObject) {
    std::string raw = "{";
    for (int i = 0; i < 50000; i++)
        raw += "\"" + std::to_string(i) + "\":0,";
    raw += R"("7":0})";
    const auto err = decode_error({.data_type = telem::JSON_T}, raw);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), R"(duplicate object member name "7")");
}

/// @brief it should convert an integer in range into a float.
TEST(Decoder, ConvertsIntegerInRangeToFloat) {
    ASSERT_EQ(
        decode({.data_type = telem::FLOAT64_T, .range = telem::INT64_T}, "-3")
            .at<double>(0),
        -3.0
    );
}

/// @brief it should convert a whole decimal in range into a float32.
TEST(Decoder, ConvertsWholeDecimalInRangeToFloat32) {
    ASSERT_EQ(
        decode({.data_type = telem::FLOAT32_T, .range = telem::UINT64_T}, "7.0")
            .at<float>(0),
        7.0F
    );
}

/// @brief it should convert true in an unsigned range.
TEST(Decoder, ConvertsTrueInUnsignedRange) {
    ASSERT_EQ(
        decode({.data_type = telem::FLOAT64_T, .range = telem::UINT64_T}, "true")
            .at<double>(0),
        1.0
    );
}

/// @brief it should convert an ISO 8601 timestamp.
TEST(Decoder, ConvertsISO8601) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_ISO_8601},
            R"("2026-01-02T03:04:05.000000006Z")"
        )
            .at<std::int64_t>(0),
        1767323045000000006
    );
}

/// @brief it should convert an ISO 8601 timestamp with a space and a lowercase zone.
TEST(Decoder, ConvertsISO8601WithSpaceAndLowercaseZone) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_ISO_8601},
            R"("2026-01-02 03:04:05z")"
        )
            .at<std::int64_t>(0),
        1767323045000000000
    );
}

/// @brief it should convert an ISO 8601 timestamp with a zone offset.
TEST(Decoder, ConvertsISO8601WithOffset) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_ISO_8601},
            R"("2026-01-02T03:04:05.5+01:00")"
        )
            .at<std::int64_t>(0),
        1767319445500000000
    );
}

/// @brief it should truncate an ISO 8601 fraction past the nanosecond.
TEST(Decoder, TruncatesISO8601PastNanoseconds) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_ISO_8601},
            R"("2026-01-02T03:04:05.1234567891Z")"
        )
            .at<std::int64_t>(0),
        1767323045123456789
    );
}

/// @brief it should convert the smallest ISO 8601 timestamp.
TEST(Decoder, ConvertsSmallestISO8601) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_ISO_8601},
            R"("1677-09-21T00:12:43.145224192Z")"
        )
            .at<std::int64_t>(0),
        INT64_MIN_VALUE
    );
}

/// @brief it should convert the largest ISO 8601 timestamp.
TEST(Decoder, ConvertsLargestISO8601) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_ISO_8601},
            R"("2262-04-11T23:47:16.854775807Z")"
        )
            .at<std::int64_t>(0),
        INT64_MAX_VALUE
    );
}

/// @brief it should convert Unix seconds with every digit to the nanosecond.
TEST(Decoder, ConvertsUnixSecondsToNanosecond) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_UNIX_SEC},
            "1767323045.123456789"
        )
            .at<std::int64_t>(0),
        1767323045123456789
    );
}

/// @brief it should convert Unix milliseconds in a string.
TEST(Decoder, ConvertsUnixMillisecondsInString) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_UNIX_MS},
            R"("1767323045123")"
        )
            .at<std::int64_t>(0),
        1767323045123000000
    );
}

/// @brief it should convert Unix microseconds with an exponent.
TEST(Decoder, ConvertsUnixMicrosecondsWithExponent) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_UNIX_US},
            "1.5e3"
        )
            .at<std::int64_t>(0),
        1500000
    );
}

/// @brief it should convert negative Unix seconds.
TEST(Decoder, ConvertsNegativeUnixSeconds) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_UNIX_SEC},
            "-1.5"
        )
            .at<std::int64_t>(0),
        -1500000000
    );
}

/// @brief it should truncate a fraction of a nanosecond.
TEST(Decoder, TruncatesFractionOfNanosecond) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_UNIX_NS},
            "10.9"
        )
            .at<std::int64_t>(0),
        10
    );
}

/// @brief it should convert Unix seconds in hex with whitespace.
TEST(Decoder, ConvertsHexUnixSecondsWithWhitespace) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_UNIX_SEC},
            R"(" 0x10\t")"
        )
            .at<std::int64_t>(0),
        16000000000
    );
}

/// @brief it should keep every digit of Unix seconds in a string with whitespace.
TEST(Decoder, ConvertsTrimmedUnixSecondsToNanosecond) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_UNIX_SEC},
            R"(" 1767323045.123456789 ")"
        )
            .at<std::int64_t>(0),
        1767323045123456789
    );
}

/// @brief it should truncate a hex float of nanoseconds toward zero.
TEST(Decoder, TruncatesHexFloatNanoseconds) {
    ASSERT_EQ(
        decode(
            {.data_type = telem::TIMESTAMP_T,
             .time_format = payload::TIME_FORMAT_UNIX_NS},
            R"("-0x1.8")"
        )
            .at<std::int64_t>(0),
        -1
    );
}

/// @brief it should convert a NaN enum.
TEST(Decoder, ConvertsNaNEnum) {
    const auto s = decode(
        {.data_type = telem::FLOAT32_T, .enums = {{"FAULT", NaN}}},
        R"("FAULT")"
    );
    ASSERT_TRUE(std::isnan(s.at<float>(0)));
}

/// @brief it should keep the sign of a negative zero for a float.
TEST(Decoder, KeepsNegativeZeroForFloat) {
    ASSERT_TRUE(
        std::signbit(decode({.data_type = telem::FLOAT64_T}, "-0.0").at<double>(0))
    );
}

/// @brief it should convert a string enum.
TEST(Decoder, ConvertsStringEnum) {
    const auto s = decode(
        {.data_type = telem::STRING_T, .enums = {{"ON", "1"}}},
        R"("ON")"
    );
    ASSERT_EQ(s.strings(), std::vector<std::string>{"1"});
}

/// @brief it should keep a string that is not an enum label.
TEST(Decoder, KeepsStringThatIsNotEnumLabel) {
    const auto s = decode(
        {.data_type = telem::STRING_T, .enums = {{"ON", "1"}}},
        R"("OFF")"
    );
    ASSERT_EQ(s.strings(), std::vector<std::string>{"OFF"});
}

/// @brief it should decode the escapes of a string.
TEST(Decoder, ConvertsString) {
    const auto s = decode({.data_type = telem::STRING_T}, R"("a\nb")");
    ASSERT_EQ(s.strings(), std::vector<std::string>{"a\nb"});
}

/// @brief it should compact JSON but keep its spelling.
TEST(Decoder, CompactsJSON) {
    const auto s = decode(
        {.data_type = telem::JSON_T},
        R"({ "z" : 1.0, "a" : [ 1 , 2 ], "s": " {x} " })"
    );
    ASSERT_EQ(
        s.strings(),
        std::vector<std::string>{R"({"z":1.0,"a":[1,2],"s":" {x} "})"}
    );
}

/// @brief it should allow repeated names in sibling objects of JSON.
TEST(Decoder, AllowsRepeatedNamesInSiblingJSONObjects) {
    const auto s = decode({.data_type = telem::JSON_T}, R"([{"a":1},{"a":2}])");
    ASSERT_EQ(s.strings(), std::vector<std::string>{R"([{"a":1},{"a":2}])"});
}

/// @brief it should allow repeated strings in an array of JSON.
TEST(Decoder, AllowsRepeatedStringsInJSONArray) {
    const auto s = decode({.data_type = telem::JSON_T}, R"({"a":["a","a"],"b":"a"})");
    ASSERT_EQ(s.strings(), std::vector<std::string>{R"({"a":["a","a"],"b":"a"})"});
}

/// @brief it should keep a scalar as JSON as it is.
TEST(Decoder, KeepsScalarAsJSON) {
    const auto s = decode({.data_type = telem::JSON_T}, "1e999");
    ASSERT_EQ(s.strings(), std::vector<std::string>{"1e999"});
}

/// @brief it should convert a UUID.
TEST(Decoder, ConvertsUUID) {
    const auto id = ASSERT_NIL_P(
        uuid::UUID::parse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")
    );
    const auto s = decode({.data_type = telem::UUID_T}, "\"" + id.to_string() + "\"");
    ASSERT_EQ(s.uuids(), std::vector<uuid::UUID>{id});
}

/// @brief it should decode base64, including an escaped slash.
TEST(Decoder, ConvertsBase64) {
    const auto s = decode({.data_type = telem::BYTES_T}, R"("AP8\/")");
    ASSERT_EQ(s.strings(), std::vector<std::string>{std::string("\x00\xff\x3f", 3)});
}

/// @brief it should convert an empty string into empty bytes.
TEST(Decoder, ConvertsEmptyBytes) {
    const auto s = decode({.data_type = telem::BYTES_T}, R"("")");
    ASSERT_EQ(s.strings(), std::vector<std::string>{""});
}

/// @brief it should append samples one after another.
TEST(Decoder, AppendsSamplesInOrder) {
    auto d = ASSERT_NIL_P(Decoder::create({.data_type = telem::STRING_T}));
    telem::Series dst(telem::STRING_T, 0);
    ASSERT_NIL(d.append(R"("a")", dst));
    ASSERT_NIL(d.append(R"("bc")", dst));
    ASSERT_EQ(dst.strings(), (std::vector<std::string>{"a", "bc"}));
}

/// @brief it should write a number as its JSON text to a string, which takes no enum
/// label.
TEST(Decoder, ConvertsNumberToStringAsJSONText) {
    const auto s = decode(
        {.data_type = telem::STRING_T, .enums = {{"1.50", "ON"}}},
        "1.50"
    );
    ASSERT_EQ(s.strings(), std::vector<std::string>{"1.50"});
}

/// @brief it should write a boolean as its JSON text to a string.
TEST(Decoder, ConvertsBooleanToStringAsJSONText) {
    const auto s = decode({.data_type = telem::STRING_T}, "true");
    ASSERT_EQ(s.strings(), std::vector<std::string>{"true"});
}

/// @brief it should write an object as its compacted JSON text to a string.
TEST(Decoder, ConvertsObjectToStringAsCompactedJSONText) {
    const auto s = decode({.data_type = telem::STRING_T}, R"({ "a" : [ 1 , 2 ] })");
    ASSERT_EQ(s.strings(), std::vector<std::string>{R"({"a":[1,2]})"});
}

/// @brief it should reject a string that holds no number for a number.
TEST(Decoder, RejectsStringOfNoNumberForNumber) {
    const auto err = decode_error({.data_type = telem::FLOAT64_T}, R"("x")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid number \"x\"");
}

/// @brief it should convert a number in a string with whitespace and a sign.
TEST(Decoder, ConvertsNumberInStringWithWhitespaceAndSign) {
    const auto s = decode({.data_type = telem::FLOAT64_T}, R"(" +1.5e1\n")");
    ASSERT_EQ(s.at<double>(0), 15.0);
}

/// @brief it should convert a hex integer in a string past the precision of a float.
TEST(Decoder, ConvertsHexIntegerInStringPastFloatPrecision) {
    const auto s = decode({.data_type = telem::INT64_T}, R"("0x20000000000001")");
    ASSERT_EQ(s.at<std::int64_t>(0), 9007199254740993);
}

/// @brief it should convert a hex float in a string.
TEST(Decoder, ConvertsHexFloatInString) {
    ASSERT_EQ(
        decode({.data_type = telem::FLOAT64_T}, R"("-0x1.8p1")").at<double>(0),
        -3.0
    );
}

/// @brief it should convert infinity in a string.
TEST(Decoder, ConvertsInfinityInString) {
    const auto s = decode({.data_type = telem::FLOAT64_T}, R"("-Infinity")");
    ASSERT_EQ(s.at<double>(0), -std::numeric_limits<double>::infinity());
}

/// @brief it should convert NaN in a string.
TEST(Decoder, ConvertsNaNInString) {
    const auto s = decode({.data_type = telem::FLOAT64_T}, R"json("nan(1)")json");
    ASSERT_TRUE(std::isnan(s.at<double>(0)));
}

/// @brief it should reject a string that holds two numbers for a number.
TEST(Decoder, RejectsStringOfTwoNumbersForNumber) {
    const auto err = decode_error({.data_type = telem::FLOAT64_T}, R"("1 2")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid number \"1 2\"");
}

/// @brief it should reject a quoted decimal with an exponent past -2^20.
TEST(Decoder, RejectsQuotedDecimalPastSmallestExponent) {
    const auto err = decode_error({.data_type = telem::FLOAT64_T}, R"("1e-1048577")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid number \"1e-1048577\"");
}

/// @brief it should reject a quoted hex number with an exponent past -2^20.
TEST(Decoder, RejectsQuotedHexPastSmallestExponent) {
    const auto err = decode_error({.data_type = telem::FLOAT64_T}, R"("0x1p-1048577")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid number \"0x1p-1048577\"");
}

/// @brief it should reject a hex prefix with no digits for a number.
TEST(Decoder, RejectsHexPrefixWithNoDigitsForNumber) {
    const auto err = decode_error({.data_type = telem::FLOAT64_T}, R"("0x")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid number \"0x\"");
}

/// @brief it should reject NaN in a string for an integer.
TEST(Decoder, RejectsNaNInStringForInteger) {
    const auto err = decode_error({.data_type = telem::INT32_T}, R"("NaN")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "NaN is not an integer");
}

/// @brief it should reject a string that is no label for a number with enums.
TEST(Decoder, RejectsStringOfNoLabelForNumberWithEnums) {
    const auto err = decode_error(
        {.data_type = telem::UINT8_T, .enums = on_off()},
        R"("1x")"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "unknown enum label \"1x\"");
}

/// @brief it should reject null for a number.
TEST(Decoder, RejectsNullForNumber) {
    const auto err = decode_error({.data_type = telem::FLOAT64_T}, "null");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "expected a number or boolean, got null");
}

/// @brief it should reject a number past an int8.
TEST(Decoder, RejectsNumberPastInt8) {
    const auto err = decode_error({.data_type = telem::INT8_T}, "128");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "128 is out of range for int8");
}

/// @brief it should reject a negative number for an unsigned integer.
TEST(Decoder, RejectsNegativeForUnsigned) {
    const auto err = decode_error({.data_type = telem::UINT8_T}, "-1");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "-1 is out of range for uint8");
}

/// @brief it should reject a fraction for an integer.
TEST(Decoder, RejectsFractionForInteger) {
    const auto err = decode_error({.data_type = telem::INT32_T}, "1.5");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "1.5 is not an integer");
}

/// @brief it should reject a fraction that a double rounds away.
TEST(Decoder, RejectsFractionThatFloatRoundsAway) {
    const auto err = decode_error({.data_type = telem::INT64_T}, "9007199254740993.5");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "9007199254740993.5 is not an integer");
}

/// @brief it should reject a whole decimal past an int64.
TEST(Decoder, RejectsWholeDecimalPastInt64) {
    const auto err = decode_error({.data_type = telem::INT64_T}, "1e19");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "10000000000000000000 is out of range for int64");
}

/// @brief it should reject a number past a float32.
TEST(Decoder, RejectsFloatPastFloat32) {
    const auto err = decode_error({.data_type = telem::FLOAT32_T}, "1e39");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "1e39 overflows float32");
}

/// @brief it should reject a number halfway past the largest float32.
TEST(Decoder, RejectsFloatHalfwayPastFloat32) {
    const auto err = decode_error(
        {.data_type = telem::FLOAT32_T},
        "3.4028235677973366e38"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "3.4028235677973366e38 overflows float32");
}

/// @brief it should reject an object for a UUID.
TEST(Decoder, RejectsObjectForUUID) {
    const auto err = decode_error({.data_type = telem::UUID_T}, "{}");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "expected a UUID string, got an object");
}

/// @brief it should reject text that is not a UUID.
TEST(Decoder, RejectsInvalidUUID) {
    const auto err = decode_error({.data_type = telem::UUID_T}, R"("x")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid UUID \"x\"");
}

/// @brief it should reject a number for an ISO 8601 timestamp.
TEST(Decoder, RejectsNumberForISO8601) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_ISO_8601},
        "1"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "expected an ISO 8601 string, got a number");
}

/// @brief it should reject text that is not ISO 8601.
TEST(Decoder, RejectsInvalidISO8601) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_ISO_8601},
        R"("now")"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid ISO 8601 timestamp \"now\"");
}

/// @brief it should reject a day past the end of its month.
TEST(Decoder, RejectsDayPastMonth) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_ISO_8601},
        R"("2026-02-29T00:00:00Z")"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid ISO 8601 timestamp \"2026-02-29T00:00:00Z\"");
}

/// @brief it should reject an ISO 8601 timestamp with no zone.
TEST(Decoder, RejectsISO8601WithoutZone) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_ISO_8601},
        R"("2026-01-02T03:04:05")"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid ISO 8601 timestamp \"2026-01-02T03:04:05\"");
}

/// @brief it should reject an ISO 8601 timestamp before the smallest timestamp.
TEST(Decoder, RejectsISO8601PastTimestamp) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_ISO_8601},
        R"("1677-09-21T00:12:43.145224191Z")"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "\"1677-09-21T00:12:43.145224191Z\" is out of range for a timestamp"
    );
}

/// @brief it should reject a boolean for Unix seconds.
TEST(Decoder, RejectsBooleanForUnixSeconds) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_UNIX_SEC},
        "true"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "expected a number, got a boolean");
}

/// @brief it should reject text that is not a number for Unix seconds.
TEST(Decoder, RejectsWordForUnixSeconds) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_UNIX_SEC},
        R"("soon")"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid number \"soon\"");
}

/// @brief it should reject Unix seconds past the range of a timestamp.
TEST(Decoder, RejectsUnixSecondsPastTimestamp) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_UNIX_SEC},
        "1e12"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "1e12 is out of range for a unix_sec timestamp");
}

/// @brief it should reject Unix seconds with an exponent past -2^20.
TEST(Decoder, RejectsUnixSecondsPastSmallestExponent) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_UNIX_SEC},
        "1e-1048577"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "invalid number \"1e-1048577\"");
}

/// @brief it should reject infinity in Unix seconds.
TEST(Decoder, RejectsInfiniteUnixSeconds) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_UNIX_SEC},
        R"("inf")"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "inf is out of range for a unix_sec timestamp");
}

/// @brief it should reject hex Unix seconds past the range of a timestamp.
TEST(Decoder, RejectsHexUnixSecondsPastTimestamp) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_UNIX_SEC},
        R"("0x7fffffffffffffff")"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "0x7fffffffffffffff is out of range for a unix_sec timestamp"
    );
}

/// @brief it should reject hex Unix nanoseconds below an int64.
TEST(Decoder, RejectsHexUnixNanosecondsBelowInt64) {
    const auto err = decode_error(
        {.data_type = telem::TIMESTAMP_T, .time_format = payload::TIME_FORMAT_UNIX_NS},
        R"("-0x8000000000000001")"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "-0x8000000000000001 is out of range for a unix_ns timestamp"
    );
}

/// @brief it should reject JSON that repeats a member name.
TEST(Decoder, RejectsRepeatedJSONMember) {
    const auto err = decode_error({.data_type = telem::JSON_T}, R"({"a":1,"a":2})");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "duplicate object member name \"a\"");
}

/// @brief it should reject JSON that repeats a member name in a nested object.
TEST(Decoder, RejectsRepeatedNestedJSONMember) {
    const auto err = decode_error(
        {.data_type = telem::JSON_T},
        R"({"a":[{"b":1,"b":2}]})"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "duplicate object member name \"b\"");
}

/// @brief it should reject a number for bytes.
TEST(Decoder, RejectsNumberForBytes) {
    const auto err = decode_error({.data_type = telem::BYTES_T}, "1");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "expected a base64 string, got a number");
}

/// @brief it should reject text that is not base64.
TEST(Decoder, RejectsInvalidBase64) {
    const auto err = decode_error({.data_type = telem::BYTES_T}, R"("a*b=")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "not canonical base64");
}

/// @brief it should reject base64 without padding.
TEST(Decoder, RejectsUnpaddedBase64) {
    const auto err = decode_error({.data_type = telem::BYTES_T}, R"("YQ")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "not canonical base64");
}

/// @brief it should reject base64 with padding bits set.
TEST(Decoder, RejectsBase64PaddingBits) {
    const auto err = decode_error({.data_type = telem::BYTES_T}, R"("YR==")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "not canonical base64");
}

/// @brief it should reject base64 with a line feed.
TEST(Decoder, RejectsBase64LineFeed) {
    const auto err = decode_error({.data_type = telem::BYTES_T}, R"("Y\nQ==")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "base64 must not hold a line break");
}

/// @brief it should reject base64 with a carriage return.
TEST(Decoder, RejectsBase64CarriageReturn) {
    const auto err = decode_error({.data_type = telem::BYTES_T}, R"("YQ==\r")");
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "base64 must not hold a line break");
}

/// @brief it should reject a fraction that a double rounds away from an integer range.
TEST(Decoder, RejectsRoundedFractionInRange) {
    const auto err = decode_error(
        {.data_type = telem::FLOAT64_T, .range = telem::INT64_T},
        "9007199254740993.5"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "9007199254740993.5 is not an integer");
}

/// @brief it should reject a negative number outside an unsigned range.
TEST(Decoder, RejectsNegativeOutsideUnsignedRange) {
    const auto err = decode_error(
        {.data_type = telem::INT64_T, .range = telem::UINT64_T},
        "-1"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "-1 is out of range for uint64");
}

/// @brief it should reject a whole decimal past an integer range.
TEST(Decoder, RejectsWholeDecimalPastRange) {
    const auto err = decode_error(
        {.data_type = telem::FLOAT64_T, .range = telem::INT64_T},
        "1e19"
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "10000000000000000000 is out of range for int64");
}

/// @brief it should reject a data type that no JSON value converts to.
TEST(Decoder, RejectsUnknownDataType) {
    const auto err = create_error({.data_type = telem::DataType("custom")});
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "cannot convert a JSON value to custom");
}

/// @brief it should reject a timestamp field with no time format or an unknown one.
TEST(Decoder, RejectsUnknownTimeFormat) {
    for (const std::string format: {"", "unix_min"}) {
        const auto err = create_error(
            {.data_type = telem::TIMESTAMP_T, .time_format = format}
        );
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        ASSERT_EQ(
            err.data(),
            "unknown time format \"" + format +
                "\": expected \"iso8601\", \"unix_sec\", \"unix_ms\", \"unix_us\", or "
                "\"unix_ns\""
        );
    }
}

/// @brief it should need no time format for a data type that is not a timestamp.
TEST(Decoder, NeedsNoTimeFormatForInt64) {
    ASSERT_NIL(create_error({.data_type = telem::INT64_T}));
}

/// @brief it should reject a range that is not an integer data type.
TEST(Decoder, RejectsFloatRange) {
    const auto err = create_error(
        {.data_type = telem::FLOAT64_T, .range = telem::FLOAT32_T}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "range float32 is not an integer data type");
}

/// @brief it should reject a fraction enum for an integer.
TEST(Decoder, RejectsFractionEnumForInteger) {
    const auto err = create_error(
        {.data_type = telem::UINT8_T, .enums = {{"HALF", 0.5}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "enum label \"HALF\": 0.5 is not an integer");
}

/// @brief it should reject an enum past the data type.
TEST(Decoder, RejectsEnumPastDataType) {
    const auto err = create_error(
        {.data_type = telem::INT8_T, .enums = {{"BIG", std::int64_t{128}}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "enum label \"BIG\": 128 is out of range for int8");
}

/// @brief it should reject a NaN enum for an integer.
TEST(Decoder, RejectsNaNEnumForInteger) {
    const auto err = create_error(
        {.data_type = telem::INT32_T, .enums = {{"FAULT", NaN}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "enum label \"FAULT\": NaN is not an integer");
}

/// @brief it should reject a fraction enum for a boolean.
TEST(Decoder, RejectsFractionEnumForBoolean) {
    const auto err = create_error(
        {.data_type = telem::BOOLEAN_T, .enums = {{"HALF", 0.5}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "enum label \"HALF\": 0.5 is not a boolean");
}

/// @brief it should reject a negative enum for a boolean.
TEST(Decoder, RejectsNegativeEnumForBoolean) {
    const auto err = create_error(
        {.data_type = telem::BOOLEAN_T, .enums = {{"ERR", std::int64_t{-1}}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "enum label \"ERR\": -1 is not a boolean");
}

/// @brief it should reject a NaN enum for a boolean.
TEST(Decoder, RejectsNaNEnumForBoolean) {
    const auto err = create_error(
        {.data_type = telem::BOOLEAN_T, .enums = {{"FAULT", NaN}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "enum label \"FAULT\": NaN is not a boolean");
}

/// @brief it should reject a number enum for a string.
TEST(Decoder, RejectsNumberEnumForString) {
    const auto err = create_error(
        {.data_type = telem::STRING_T, .enums = {{"ON", 1.0}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "enum label \"ON\": a float64 value does not convert to string"
    );
}

/// @brief it should reject a string enum for a number.
TEST(Decoder, RejectsStringEnumForNumber) {
    const auto err = create_error(
        {.data_type = telem::FLOAT64_T, .enums = {{"ON", "1"}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "enum label \"ON\": a string value does not convert to float64"
    );
}

/// @brief it should reject an enum for a timestamp.
TEST(Decoder, RejectsEnumForTimestamp) {
    const auto err = create_error({
        .data_type = telem::TIMESTAMP_T,
        .time_format = payload::TIME_FORMAT_ISO_8601,
        .enums = {{"EPOCH", std::int64_t{0}}},
    });
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "enum label \"EPOCH\": a int64 value does not convert to timestamp"
    );
}

/// @brief it should convert a double into a float64.
TEST(DecoderAppendFloat, ConvertsFloat64) {
    ASSERT_EQ(decode_float({.data_type = telem::FLOAT64_T}, 0.1).at<double>(0), 0.1);
}

/// @brief it should convert a double into a float32.
TEST(DecoderAppendFloat, ConvertsFloat32) {
    ASSERT_EQ(decode_float({.data_type = telem::FLOAT32_T}, 0.25).at<float>(0), 0.25F);
}

/// @brief it should convert a double past the largest float32 that rounds to it.
TEST(DecoderAppendFloat, ConvertsRoundedFloat32Max) {
    ASSERT_EQ(
        decode_float({.data_type = telem::FLOAT32_T}, 3.4028235e38).at<float>(0),
        std::numeric_limits<float>::max()
    );
}

/// @brief it should convert a whole double into an integer.
TEST(DecoderAppendFloat, ConvertsWholeFloatToInteger) {
    ASSERT_EQ(
        decode_float({.data_type = telem::INT16_T}, -3.0).at<std::int16_t>(0),
        std::int16_t{-3}
    );
}

/// @brief it should convert a whole double in an integer range.
TEST(DecoderAppendFloat, ConvertsWholeFloatInRange) {
    const auto s = decode_float(
        {.data_type = telem::FLOAT64_T, .range = telem::INT64_T},
        4.0
    );
    ASSERT_EQ(s.at<double>(0), 4.0);
}

/// @brief it should append infinity into a float64.
TEST(DecoderAppendFloat, AppendsInfinity) {
    const auto inf = std::numeric_limits<double>::infinity();
    const auto s = decode_float({.data_type = telem::FLOAT64_T}, -inf);
    ASSERT_EQ(s.at<double>(0), -inf);
}

/// @brief it should append NaN into a float32.
TEST(DecoderAppendFloat, AppendsNaN) {
    const auto s = decode_float({.data_type = telem::FLOAT32_T}, NaN);
    ASSERT_TRUE(std::isnan(s.at<float>(0)));
}

/// @brief it should reject NaN into an integer.
TEST(DecoderAppendFloat, RejectsNaNIntoInteger) {
    const auto err = decode_float_error({.data_type = telem::INT32_T}, NaN);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "NaN is not an integer");
}

/// @brief it should reject infinity into an integer.
TEST(DecoderAppendFloat, RejectsInfinityIntoInteger) {
    const auto err = decode_float_error(
        {.data_type = telem::INT64_T},
        std::numeric_limits<double>::infinity()
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "Infinity is out of range for int64");
}

/// @brief it should reject a double past a float32.
TEST(DecoderAppendFloat, RejectsFloatPastFloat32) {
    const auto err = decode_float_error({.data_type = telem::FLOAT32_T}, 1e39);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "1e+39 overflows float32");
}

/// @brief it should reject a fraction for an integer.
TEST(DecoderAppendFloat, RejectsFractionForInteger) {
    const auto err = decode_float_error({.data_type = telem::INT32_T}, 1.5);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "1.5 is not an integer");
}

/// @brief it should reject a fraction outside an integer range.
TEST(DecoderAppendFloat, RejectsFractionOutsideRange) {
    const auto err = decode_float_error(
        {.data_type = telem::FLOAT64_T, .range = telem::INT64_T},
        2.5
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "2.5 is not an integer");
}

/// @brief it should reject a double for a string.
TEST(DecoderAppendFloat, RejectsFloatForString) {
    const auto err = decode_float_error({.data_type = telem::STRING_T}, 1.0);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "cannot convert a float to string");
}

/// @brief it should write a number as the shortest JSON number that reads back as it.
TEST(Encoder, WritesNumber) {
    expect_encodes({
        {{.data_type = telem::FLOAT64_T}, 100000.0, "100000"},
        {{.data_type = telem::FLOAT64_T}, 0.1, "0.1"},
        {{.data_type = telem::FLOAT64_T}, -0.0, "-0"},
        {{.data_type = telem::FLOAT64_T}, 1e21, "1e+21"},
        {{.data_type = telem::FLOAT64_T}, 1e-7, "1e-7"},
        {{.data_type = telem::FLOAT32_T}, 0.5f, "0.5"},
        {{.data_type = telem::UINT64_T}, UINT64_MAX_VALUE, "18446744073709551615"},
        {{.data_type = telem::INT64_T}, INT64_MIN_VALUE, "-9223372036854775808"},
        {{.data_type = telem::INT16_T}, std::int16_t{-300}, "-300"},
        {{.data_type = telem::BOOLEAN_T}, std::uint8_t{2}, "1"},
    });
}

/// @brief it should write a number as a boolean that is true when it is not zero.
TEST(Encoder, WritesNumberAsBoolean) {
    expect_encodes({
        {{.data_type = telem::UINT8_T, .type = Type::Boolean}, std::uint8_t{2}, "true"},
        {{.data_type = telem::INT32_T, .type = Type::Boolean},
         std::int32_t{0},
         "false"},
        {{.data_type = telem::FLOAT64_T, .type = Type::Boolean},
         -std::numeric_limits<double>::infinity(),
         "true"},
        {{.data_type = telem::BOOLEAN_T, .type = Type::Boolean},
         std::uint8_t{1},
         "true"},
    });
}

/// @brief it should write a number as a string of its text, including a number that
/// is not finite.
TEST(Encoder, WritesNumberAsString) {
    const auto inf = std::numeric_limits<float>::infinity();
    expect_encodes({
        {{.data_type = telem::FLOAT32_T, .type = Type::String}, 0.5f, R"("0.5")"},
        {{.data_type = telem::FLOAT32_T, .type = Type::String}, 0.1f, R"("0.1")"},
        {{.data_type = telem::FLOAT64_T, .type = Type::String}, 1e21, R"("1e+21")"},
        {{.data_type = telem::UINT8_T, .type = Type::String, .enums = on_off()},
         std::uint8_t{5},
         R"("5")"},
        {{.data_type = telem::FLOAT64_T, .type = Type::String}, NaN, R"("NaN")"},
        {{.data_type = telem::FLOAT32_T, .type = Type::String}, inf, R"("Infinity")"},
        {{.data_type = telem::FLOAT32_T, .type = Type::String}, -inf, R"("-Infinity")"},
    });
}

/// @brief it should write a sample as the label of the first enum that matches it,
/// whatever the type.
TEST(Encoder, WritesEnumLabel) {
    expect_encodes({
        {{.data_type = telem::UINT8_T, .type = Type::String, .enums = on_off()},
         std::uint8_t{1},
         R"("ON")"},
        {{.data_type = telem::FLOAT64_T, .enums = on_off()}, 1.0, R"("ON")"},
        {{.data_type = telem::FLOAT64_T, .type = Type::Boolean, .enums = on_off()},
         -0.0,
         R"("OFF")"},
        {{.data_type = telem::INT64_T,
          .enums = {{"LOW", PAST_2_TO_53 - 1}, {"HIGH", PAST_2_TO_53}}},
         PAST_2_TO_53,
         R"("HIGH")"},
        {{.data_type = telem::UINT64_T,
          .enums = {{"LOW", UINT64_MAX_VALUE - 1}, {"HIGH", UINT64_MAX_VALUE}}},
         UINT64_MAX_VALUE,
         R"("HIGH")"},
        {{.data_type = telem::FLOAT32_T, .enums = {{"TENTH", 0.1}}},
         0.1f,
         R"("TENTH")"},
        {{.data_type = telem::FLOAT64_T,
          .enums = {{"OVER", std::numeric_limits<double>::infinity()}}},
         std::numeric_limits<double>::infinity(),
         R"("OVER")"},
        {{.data_type = telem::BOOLEAN_T, .enums = {{"ON", std::uint8_t{1}}}},
         std::uint8_t{2},
         R"("ON")"},
        {{.data_type = telem::STRING_T,
          .type = Type::String,
          .enums = {{"ON", std::string("1")}}},
         std::string("1"),
         R"("ON")"},
        {{.data_type = telem::UINT8_T, .enums = {{"a\"b", std::uint8_t{1}}}},
         std::uint8_t{1},
         R"("a\"b")"},
    });
}

/// @brief it should write any NaN as the label of a NaN enum.
TEST(Encoder, WritesAnyNaNAsNaNEnum) {
    ASSERT_EQ(
        encode(
            {.data_type = telem::FLOAT32_T, .enums = {{"FAULT", NaN}}},
            std::bit_cast<float>(std::uint32_t{0x7fc00001})
        ),
        R"("FAULT")"
    );
}

/// @brief it should find the enum label of a sample, and no label for any other.
TEST(Encoder, FindsEnumLabel) {
    const auto enc = ASSERT_NIL_P(
        Encoder::create({.data_type = telem::FLOAT64_T, .enums = on_off()})
    );
    const auto *on = enc.label(1.0);
    ASSERT_NE(on, nullptr);
    ASSERT_EQ(*on, R"("ON")");
    ASSERT_EQ(enc.label(2.0), nullptr);
}

/// @brief it should find the enum label of a number of equal value in another number
/// type, and no label for a string or a number of another value.
TEST(Encoder, FindsEnumLabelOfNumberInAnotherType) {
    const auto enc = ASSERT_NIL_P(
        Encoder::create({.data_type = telem::FLOAT64_T, .enums = on_off()})
    );
    const auto *on = enc.label(std::int64_t{1});
    ASSERT_NE(on, nullptr);
    ASSERT_EQ(*on, R"("ON")");
    const auto *off = enc.label(std::uint8_t{0});
    ASSERT_NE(off, nullptr);
    ASSERT_EQ(*off, R"("OFF")");
    ASSERT_EQ(enc.label(std::int64_t{2}), nullptr);
    ASSERT_EQ(enc.label(std::string("1")), nullptr);
}

/// @brief it should write text, UUIDs, and bytes as JSON strings.
TEST(Encoder, WritesString) {
    const auto id = ASSERT_NIL_P(
        uuid::UUID::parse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")
    );
    const std::string id_bytes(reinterpret_cast<const char *>(id.data()), 16);
    expect_encodes({
        {{.data_type = telem::STRING_T, .type = Type::String},
         std::string("a\"b"),
         R"("a\"b")"},
        {{.data_type = telem::JSON_T, .type = Type::String},
         std::string(R"({"a":1})"),
         R"("{\"a\":1}")"},
        {{.data_type = telem::UUID_T, .type = Type::String},
         id_bytes,
         R"("6ba7b810-9dad-11d1-80b4-00c04fd430c8")"},
        {{.data_type = telem::BYTES_T, .type = Type::String},
         std::string("\x00\xff\x3f", 3),
         R"("AP8/")"},
        {{.data_type = telem::BYTES_T, .type = Type::String},
         std::string("\xff"),
         R"("/w==")"},
        {{.data_type = telem::BYTES_T, .type = Type::String}, std::string(), R"("")"},
    });
}

/// @brief it should write a timestamp in the time format of the field.
TEST(Encoder, WritesTimestamp) {
    expect_encodes({
        {{.data_type = telem::TIMESTAMP_T,
          .time_format = payload::TIME_FORMAT_ISO_8601,
          .type = Type::Boolean},
         telem::Timestamp(1500000006),
         R"("1970-01-01T00:00:01.500000006Z")"},
        {{.data_type = telem::TIMESTAMP_T,
          .time_format = payload::TIME_FORMAT_UNIX_SEC},
         telem::Timestamp(1767323045123456789),
         "1767323045.123456789"},
    });
}

/// @brief it should append the sample at an index after what out holds.
TEST(Encoder, AppendsSampleAtIndex) {
    const telem::Series s(std::vector<std::int32_t>{4, 5});
    const auto e = ASSERT_NIL_P(Encoder::create({.data_type = telem::INT32_T}));
    std::string out = "[4,";
    ASSERT_NIL(e.append(s, 1, out));
    ASSERT_EQ(out, "[4,5");
}

/// @brief it should reject a sample that has no JSON value, appending nothing.
TEST(Encoder, RejectsSampleWithNoJSONValue) {
    const std::vector<std::tuple<Field, telem::SampleValue, std::string>> cases{
        {{.data_type = telem::FLOAT64_T}, NaN, "NaN is not a JSON number"},
        {{.data_type = telem::FLOAT32_T},
         std::numeric_limits<float>::infinity(),
         "Infinity is not a JSON number"},
        {{.data_type = telem::FLOAT64_T, .enums = on_off()},
         NaN,
         "NaN is not a JSON number"},
        {{.data_type = telem::FLOAT32_T, .type = Type::Boolean},
         std::numeric_limits<float>::quiet_NaN(),
         "NaN is not a JSON boolean"},
        {{.data_type = telem::STRING_T, .type = Type::String},
         std::string("a\xff"),
         "invalid UTF-8"},
    };
    for (const auto &[field, sample, message]: cases) {
        const auto err = encode_error(field, sample);
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        EXPECT_EQ(err.data(), message);
    }
}

/// @brief it should reject a type that cannot hold a sample of the data type.
TEST(Encoder, RejectsTypeThatCannotHoldDataType) {
    for (const auto &[dt, type]: std::vector<std::pair<telem::DataType, Type>>{
             {telem::STRING_T, Type::Number},
             {telem::UUID_T, Type::Boolean},
             {telem::JSON_T, Type::Number},
             {telem::BYTES_T, Type::Number},
         }) {
        const auto err = create_encoder_error({.data_type = dt, .type = type});
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        EXPECT_EQ(
            err.data(),
            "data type " + dt.name() + " only serializes as a string"
        );
    }
}

/// @brief it should reject a data type that no JSON value converts from.
TEST(Encoder, RejectsUnknownDataType) {
    const auto err = create_encoder_error(
        {.data_type = telem::DataType("custom"), .type = Type::String}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "cannot convert custom to a JSON value");
}

/// @brief it should reject a timestamp field with no time format or an unknown one.
TEST(Encoder, RejectsUnknownTimeFormat) {
    for (const std::string format: {"", "unix_min"}) {
        const auto err = create_encoder_error(
            {.data_type = telem::TIMESTAMP_T, .time_format = format}
        );
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        ASSERT_EQ(
            err.data(),
            "unknown time format \"" + format +
                "\": expected \"iso8601\", \"unix_sec\", \"unix_ms\", \"unix_us\", or "
                "\"unix_ns\""
        );
    }
}

/// @brief it should need no time format for a data type that is not a timestamp.
TEST(Encoder, NeedsNoTimeFormatForInt64) {
    ASSERT_NIL(create_encoder_error({.data_type = telem::INT64_T}));
}

/// @brief it should reject an enum value that does not convert to the data type.
TEST(Encoder, RejectsEnumThatDoesNotConvert) {
    const auto err = create_encoder_error(
        {.data_type = telem::UINT8_T, .enums = {{"HALF", 0.5}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "enum label \"HALF\": 0.5 is not an integer");
}

/// @brief it should reject an enum label that is not valid UTF-8.
TEST(Encoder, RejectsEnumLabelThatIsNotUTF8) {
    const auto err = create_encoder_error(
        {.data_type = telem::UINT8_T, .enums = {{"a\xff", std::uint8_t{1}}}}
    );
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    ASSERT_EQ(err.data(), "enum label \"a\\xff\": invalid UTF-8");
}

/// @brief it should accept one JSON value in which no object repeats a member name.
TEST(Valid, AcceptsValueWithNoRepeatedName) {
    for (const auto *text:
         {R"({"a":1,"b":{"a":2}})", R"([{"a":1},{"a":2}])", R"( "a" )", "1", "null"})
        ASSERT_TRUE(valid(text)) << text;
}

/// @brief it should refuse an object that repeats a member name, nested or not.
TEST(Valid, RefusesRepeatedName) {
    for (const auto *text:
         {R"({"a":1,"a":2})",
          R"({"o":[{"a":1,"\u0061":2}]})",
          R"([{"b":{"a":1,"a":2}}])"})
        ASSERT_FALSE(valid(text)) << text;
}

/// @brief it should refuse text that is not one JSON value.
TEST(Valid, RefusesTextThatIsNotJSON) {
    for (const auto *text: {"", R"({"a":)", "1 2", "{'a':1}"})
        ASSERT_FALSE(valid(text)) << text;
}
}
