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

#include "x/cpp/telem/convert.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace x::telem {
namespace {
/// @brief returns a series of the given values, of the data type that T infers.
template<typename T>
Series series_of(const std::vector<T> &values) {
    return Series(values);
}

/// @brief returns a series of the given values with data type dt.
template<typename T>
Series series_of(const std::vector<T> &values, const DataType &dt) {
    return Series(values.data(), values.size(), dt);
}

/// @brief returns a uuid series of ids.
Series uuid_series(const std::vector<uuid::UUID> &ids) {
    Series s(UUID_T, ids.size());
    for (const auto &id: ids)
        s.write(id.data(), 1);
    return s;
}

/// @brief asserts that s converts to dt with samples expected, read as T.
template<typename T>
void expect_converts(
    const Series &s,
    const DataType &dt,
    const std::vector<T> &expected
) {
    const auto converted = ASSERT_NIL_P(convert(s, dt));
    EXPECT_EQ(converted.data_type(), dt);
    EXPECT_EQ(converted.values<T>(), expected);
}

/// @brief asserts that s fails to convert to dt with err and message msg.
void expect_fails(
    const Series &s,
    const DataType &dt,
    const errors::Error &err,
    const std::string &msg
) {
    auto [converted, convert_err] = convert(s, dt);
    EXPECT_TRUE(convert_err.matches(err)) << convert_err;
    EXPECT_EQ(convert_err.data(), msg);
    EXPECT_TRUE(converted.empty());
}

constexpr auto I64_MAX = std::numeric_limits<std::int64_t>::max();
constexpr auto I64_MIN = std::numeric_limits<std::int64_t>::min();
constexpr auto I32_MAX = std::numeric_limits<std::int32_t>::max();
constexpr auto I32_MIN = std::numeric_limits<std::int32_t>::min();
}

/// @brief it should convert each sample of an int16 series to a float64.
TEST(ConvertTest, Int16ToFloat64) {
    expect_converts<double>(
        series_of<std::int16_t>({-1, 300}),
        FLOAT64_T,
        {-1.0, 300.0}
    );
}

/// @brief it should truncate a float toward zero for an integer type.
TEST(ConvertTest, Float64ToInt32Truncates) {
    expect_converts<std::int32_t>(series_of<double>({1.9, -1.9}), INT32_T, {1, -1});
}

/// @brief it should report the pairs of types that drop the fraction of a sample.
TEST(ConvertTest, Truncates) {
    EXPECT_TRUE(truncates(FLOAT32_T, INT64_T));
    EXPECT_TRUE(truncates(FLOAT64_T, UINT8_T));
    EXPECT_TRUE(truncates(FLOAT64_T, TIMESTAMP_T));
    EXPECT_FALSE(truncates(FLOAT64_T, FLOAT32_T));
    EXPECT_FALSE(truncates(FLOAT64_T, BOOLEAN_T));
    EXPECT_FALSE(truncates(FLOAT64_T, STRING_T));
    EXPECT_FALSE(truncates(INT64_T, UINT8_T));
    EXPECT_FALSE(truncates(STRING_T, INT64_T));
    EXPECT_FALSE(truncates(FLOAT64_T, DataType()));
}

/// @brief it should lose the integers above 2^53 from int64 to float64.
TEST(ConvertTest, Int64ToFloat64LosesPrecision) {
    expect_converts<double>(
        series_of<std::int64_t>({(std::int64_t{1} << 53) + 1}),
        FLOAT64_T,
        {std::ldexp(1.0, 53)}
    );
}

/// @brief it should convert a number to true unless it is zero.
TEST(ConvertTest, Uint8ToBoolean) {
    expect_converts<std::uint8_t>(series_of<std::uint8_t>({0, 2}), BOOLEAN_T, {0, 1});
}

/// @brief it should convert a boolean to 1 or 0.
TEST(ConvertTest, BooleanToFloat32) {
    expect_converts<float>(
        series_of<std::uint8_t>({1, 0}, BOOLEAN_T),
        FLOAT32_T,
        {1.0F, 0.0F}
    );
}

/// @brief it should convert a timestamp as an int64.
TEST(ConvertTest, TimestampToInt64) {
    expect_converts<std::int64_t>(
        series_of<std::int64_t>({-1, SECOND.nanoseconds()}, TIMESTAMP_T),
        INT64_T,
        {-1, SECOND.nanoseconds()}
    );
}

/// @brief it should convert a number to a timestamp.
TEST(ConvertTest, Float32ToTimestamp) {
    expect_converts<std::int64_t>(series_of<float>({2.0F}), TIMESTAMP_T, {2});
}

/// @brief it should convert a uuid series to the canonical text of each value, and
/// keep its alignment and clock.
TEST(ConvertTest, UUIDToString) {
    const auto a = uuid::create();
    const auto b = uuid::create();
    auto s = uuid_series({a, b});
    s.alignment = Alignment(10);
    s.clock = 7;
    const auto converted = ASSERT_NIL_P(convert(s, STRING_T));
    EXPECT_EQ(converted.data_type(), STRING_T);
    EXPECT_EQ(
        converted.strings(),
        (std::vector<std::string>{a.to_string(), b.to_string()})
    );
    EXPECT_EQ(converted.alignment, Alignment(10));
    EXPECT_EQ(converted.clock, 7);
}

/// @brief it should parse the canonical text of each uuid of a string series.
TEST(ConvertTest, StringToUUID) {
    const auto a = uuid::create();
    const auto b = uuid::create();
    Series s(std::vector<std::string>{a.to_string(), b.to_string()});
    s.alignment = Alignment(10);
    s.clock = 7;
    const auto converted = ASSERT_NIL_P(convert(s, UUID_T));
    EXPECT_EQ(converted.data_type(), UUID_T);
    EXPECT_EQ(converted.at<uuid::UUID>(0), a);
    EXPECT_EQ(converted.at<uuid::UUID>(1), b);
    EXPECT_EQ(converted.alignment, Alignment(10));
    EXPECT_EQ(converted.clock, 7);
}

/// @brief it should fail on a string that is not the canonical text of a uuid.
TEST(ConvertTest, StringNotUUID) {
    for (const std::string text: {
             "not-a-uuid",
             "{f81d4fae-7dec-11d0-a765-00a0c91e6bf6}",
             "urn:uuid:f81d4fae-7dec-11d0-a765-00a0c91e6bf6",
             "f81d4fae7dec11d0a76500a0c91e6bf6",
             "",
         }) {
        SCOPED_TRACE(text);
        expect_fails(
            Series(std::vector<std::string>{uuid::create().to_string(), text}),
            UUID_T,
            CONVERSION_ERROR,
            "value \"" + text + "\" of a string series is not a uuid"
        );
    }
}

/// @brief it should convert between string and JSON as they are.
TEST(ConvertTest, StringAndJSON) {
    Series s(std::vector<std::string>{R"({"a":1})"});
    s.alignment = Alignment(10);
    const auto json = ASSERT_NIL_P(convert(s, JSON_T));
    EXPECT_EQ(json.data_type(), JSON_T);
    EXPECT_EQ(json.strings(), s.strings());
    EXPECT_EQ(json.alignment, Alignment(10));
    const auto str = ASSERT_NIL_P(convert(json, STRING_T));
    EXPECT_EQ(str.data_type(), STRING_T);
    EXPECT_EQ(str.strings(), s.strings());
}

/// @brief it should keep the alignment, time range, clock, and unit of the series.
TEST(ConvertTest, KeepsFields) {
    auto s = series_of<std::int16_t>({1, 2});
    s.alignment = Alignment(10);
    s.clock = 7;
    s.unit_key = 3;
    s.time_range = TimeRange(Timestamp(1), Timestamp(3));
    const auto converted = ASSERT_NIL_P(convert(s, FLOAT32_T));
    EXPECT_EQ(converted.values<float>(), (std::vector{1.0F, 2.0F}));
    EXPECT_EQ(converted.alignment, Alignment(10));
    EXPECT_EQ(converted.clock, 7);
    EXPECT_EQ(converted.unit_key, 3);
    EXPECT_EQ(converted.time_range, s.time_range);
}

/// @brief it should return a series of the data type with its buffer shared.
TEST(ConvertTest, SameTypeShares) {
    const auto s = series_of<std::int16_t>({1, 2});
    const auto converted = ASSERT_NIL_P(convert(s, INT16_T));
    EXPECT_EQ(converted.data(), s.data());
}

/// @brief it should fail between text and numbers.
TEST(ConvertTest, TextAndNumbers) {
    expect_fails(
        Series(std::vector<std::string>{"a"}),
        FLOAT32_T,
        CONVERSION_ERROR,
        "cannot convert a string series to float32"
    );
    expect_fails(
        series_of<float>({1.0F}),
        STRING_T,
        CONVERSION_ERROR,
        "cannot convert a float32 series to string"
    );
    expect_fails(
        uuid_series({uuid::UUID{}}),
        INT64_T,
        CONVERSION_ERROR,
        "cannot convert a uuid series to int64"
    );
    expect_fails(
        Series(std::vector<std::string>{"a"}, JSON_T),
        UUID_T,
        CONVERSION_ERROR,
        "cannot convert a json series to uuid"
    );
}

/// @brief it should hold both ends of each integer range.
TEST(ConvertTest, IntegerRangeEnds) {
    expect_converts<std::uint8_t>(series_of<std::int16_t>({0, 255}), UINT8_T, {0, 255});
    expect_converts<std::uint16_t>(
        series_of<std::int32_t>({0, 65535}),
        UINT16_T,
        {0, 65535}
    );
    expect_converts<std::uint32_t>(
        series_of<std::int64_t>({0, 4294967295}),
        UINT32_T,
        {0, 4294967295}
    );
    expect_converts<std::uint64_t>(
        series_of<std::int64_t>({0, I64_MAX}),
        UINT64_T,
        {0, static_cast<std::uint64_t>(I64_MAX)}
    );
    expect_converts<std::int8_t>(
        series_of<std::int16_t>({-128, 127}),
        INT8_T,
        {-128, 127}
    );
    expect_converts<std::int16_t>(
        series_of<std::int32_t>({-32768, 32767}),
        INT16_T,
        {-32768, 32767}
    );
    expect_converts<std::int32_t>(
        series_of<std::int64_t>({I32_MIN, I32_MAX}),
        INT32_T,
        {I32_MIN, I32_MAX}
    );
    expect_converts<std::int64_t>(
        series_of<std::uint64_t>({0, static_cast<std::uint64_t>(I64_MAX)}),
        INT64_T,
        {0, I64_MAX}
    );
    expect_converts<std::int64_t>(
        series_of<double>({-std::ldexp(1.0, 63)}),
        INT64_T,
        {I64_MIN}
    );
}

/// @brief it should fail on a sample out of the range of the data type.
TEST(ConvertTest, OutOfRange) {
    const auto fails = [](const Series &s, const DataType &dt, const std::string &msg) {
        SCOPED_TRACE(msg);
        expect_fails(s, dt, OUT_OF_RANGE, msg);
    };
    fails(
        series_of<std::int16_t>({256}),
        UINT8_T,
        "value 256 of an int16 series is out of range of uint8"
    );
    fails(
        series_of<std::int16_t>({-1}),
        UINT8_T,
        "value -1 of an int16 series is out of range of uint8"
    );
    fails(
        series_of<std::int32_t>({65536}),
        UINT16_T,
        "value 65536 of an int32 series is out of range of uint16"
    );
    fails(
        series_of<std::int64_t>({4294967296}),
        UINT32_T,
        "value 4294967296 of an int64 series is out of range of uint32"
    );
    fails(
        series_of<std::int64_t>({-1}),
        UINT64_T,
        "value -1 of an int64 series is out of range of uint64"
    );
    fails(
        series_of<std::int16_t>({128}),
        INT8_T,
        "value 128 of an int16 series is out of range of int8"
    );
    fails(
        series_of<std::int16_t>({-129}),
        INT8_T,
        "value -129 of an int16 series is out of range of int8"
    );
    fails(
        series_of<std::int32_t>({32768}),
        INT16_T,
        "value 32768 of an int32 series is out of range of int16"
    );
    fails(
        series_of<std::int32_t>({-32769}),
        INT16_T,
        "value -32769 of an int32 series is out of range of int16"
    );
    fails(
        series_of<std::int64_t>({std::int64_t{I32_MAX} + 1}),
        INT32_T,
        "value 2147483648 of an int64 series is out of range of int32"
    );
    fails(
        series_of<std::int64_t>({std::int64_t{I32_MIN} - 1}),
        INT32_T,
        "value -2147483649 of an int64 series is out of range of int32"
    );
    fails(
        series_of<std::uint64_t>({static_cast<std::uint64_t>(I64_MAX) + 1}),
        INT64_T,
        "value 9223372036854775808 of a uint64 series is out of range of int64"
    );
    fails(
        series_of<double>({std::numeric_limits<double>::quiet_NaN()}),
        INT32_T,
        "value NaN of a float64 series is out of range of int32"
    );
    for (const auto &[v, dt]: std::vector<std::pair<double, DataType>>{
             {std::ldexp(1.0, 64), UINT64_T},
             {-std::ldexp(1.0, 64), INT64_T},
             {1e39, FLOAT32_T},
             {0x1.ffffffp127, FLOAT32_T},
         }) {
        auto [converted, err] = convert(series_of<double>({v}), dt);
        EXPECT_TRUE(err.matches(OUT_OF_RANGE)) << err;
        EXPECT_TRUE(
            err.data().ends_with(" of a float64 series is out of range of " + dt.name())
        ) << err;
    }
}

/// @brief it should round a float64 past the largest float32 to it.
TEST(ConvertTest, RoundsToFloat32Max) {
    constexpr auto max = std::numeric_limits<float>::max();
    const auto converted = ASSERT_NIL_P(
        convert(series_of<double>({3.4028235e38, -3.4028235e38}), FLOAT32_T)
    );
    EXPECT_EQ(converted.values<float>(), (std::vector{max, -max}));
}

/// @brief it should keep a NaN and an infinity from float64 to float32.
TEST(ConvertTest, Float32KeepsNaNAndInfinity) {
    const auto converted = ASSERT_NIL_P(convert(
        series_of<double>(
            {std::numeric_limits<double>::quiet_NaN(),
             std::numeric_limits<double>::infinity()}
        ),
        FLOAT32_T
    ));
    EXPECT_TRUE(std::isnan(converted.at<float>(0)));
    EXPECT_TRUE(std::isinf(converted.at<float>(1)));
}

/// @brief it should truncate each sample of a float64 series that the type holds, and
/// keep the fields of the series.
TEST(SaturateTest, Converts) {
    auto s = series_of<double>({2.5, -2.5, 0});
    s.alignment = Alignment(3);
    const auto [out, misfit] = saturate(s, INT16_T);
    EXPECT_FALSE(misfit);
    EXPECT_EQ(out.data_type(), INT16_T);
    EXPECT_EQ(out.values<std::int16_t>(), (std::vector<std::int16_t>{2, -2, 0}));
    EXPECT_EQ(out.alignment, s.alignment);
}

/// @brief it should give the closest value of an integer type for a sample out of its
/// range, and 0 for a NaN.
TEST(SaturateTest, ClosestInteger) {
    constexpr auto INF = std::numeric_limits<double>::infinity();
    constexpr auto NAN_VALUE = std::numeric_limits<double>::quiet_NaN();
    const auto [narrow, narrow_misfit] = saturate(
        series_of<double>({-1, 300, 7.9, NAN_VALUE}),
        UINT8_T
    );
    EXPECT_TRUE(narrow_misfit);
    EXPECT_EQ(narrow.values<std::uint8_t>(), (std::vector<std::uint8_t>{0, 255, 7, 0}));
    const auto [wide, wide_misfit] = saturate(
        series_of<double>({-INF, INF, 0x1p63}),
        INT64_T
    );
    EXPECT_TRUE(wide_misfit);
    constexpr auto MIN = std::numeric_limits<std::int64_t>::min();
    constexpr auto MAX = std::numeric_limits<std::int64_t>::max();
    EXPECT_EQ(wide.values<std::int64_t>(), (std::vector{MIN, MAX, MAX}));
}

/// @brief it should give the largest float32 for a float64 that would round to an
/// infinity, and keep an infinity and a NaN.
TEST(SaturateTest, ClosestFloat32) {
    constexpr auto INF = std::numeric_limits<double>::infinity();
    constexpr auto MAX = std::numeric_limits<float>::max();
    const auto [out, misfit] = saturate(series_of<double>({1e300, -1e300}), FLOAT32_T);
    EXPECT_TRUE(misfit);
    EXPECT_EQ(out.values<float>(), (std::vector{MAX, -MAX}));
    const auto [held, held_misfit] = saturate(
        series_of<double>({INF, std::numeric_limits<double>::quiet_NaN()}),
        FLOAT32_T
    );
    EXPECT_FALSE(held_misfit);
    EXPECT_TRUE(std::isinf(held.at<float>(0)));
    EXPECT_TRUE(std::isnan(held.at<float>(1)));
}

/// @brief it should throw for a series that is not float64 and for a type that is not
/// a number.
TEST(SaturateTest, NotNumbers) {
    EXPECT_THROW((void) saturate(series_of<float>({1}), INT16_T), std::runtime_error);
    EXPECT_THROW((void) saturate(series_of<double>({1}), STRING_T), std::runtime_error);
}

/// @brief it should convert one number to the type of the target.
TEST(ConvertSampleTest, Converts) {
    EXPECT_EQ(
        ASSERT_NIL_P(convert(SampleValue(std::int16_t{-7}), FLOAT64_T)),
        SampleValue(-7.0)
    );
    EXPECT_EQ(
        ASSERT_NIL_P(convert(SampleValue(2.9F), INT32_T)),
        SampleValue(std::int32_t{2})
    );
    EXPECT_EQ(
        ASSERT_NIL_P(convert(SampleValue(0.5), BOOLEAN_T)),
        SampleValue(std::uint8_t{1})
    );
    EXPECT_EQ(
        ASSERT_NIL_P(convert(SampleValue(std::uint8_t{0}), BOOLEAN_T)),
        SampleValue(std::uint8_t{0})
    );
}

/// @brief it should fail on a number that the target does not hold.
TEST(ConvertSampleTest, OutOfRange) {
    const auto err = convert(SampleValue(std::int32_t{300}), UINT8_T).second;
    ASSERT_MATCHES(err, OUT_OF_RANGE);
    EXPECT_EQ(err.data(), "value 300 is out of range of uint8");
    ASSERT_OCCURRED_AS_P(
        convert(SampleValue(std::numeric_limits<double>::quiet_NaN()), INT64_T),
        OUT_OF_RANGE
    );
}

/// @brief it should fail on text, on a timestamp, and on a target that is not a number.
TEST(ConvertSampleTest, NotNumbers) {
    const auto err = convert(SampleValue(std::string("a")), FLOAT32_T).second;
    ASSERT_OCCURRED_AS(err, CONVERSION_ERROR);
    EXPECT_EQ(err.data(), "cannot convert the sample to float32");
    ASSERT_OCCURRED_AS_P(convert(SampleValue(Timestamp(1)), INT64_T), CONVERSION_ERROR);
    ASSERT_OCCURRED_AS_P(convert(SampleValue(1.0), STRING_T), CONVERSION_ERROR);
    ASSERT_OCCURRED_AS_P(convert(SampleValue(1.0), TIMESTAMP_T), CONVERSION_ERROR);
}

/// @brief it should return a sample converted to the type.
TEST(ValueAsTest, Converts) {
    EXPECT_EQ(
        ASSERT_NIL_P(value_as<double>(series_of<std::int32_t>({1, 300}), -1)),
        300.0
    );
    EXPECT_EQ(
        ASSERT_NIL_P(value_as<std::int32_t>(series_of<double>({2.9, -2.9}), 1)),
        -2
    );
}

/// @brief it should return a sample of the same type as it is.
TEST(ValueAsTest, SameType) {
    EXPECT_EQ(
        ASSERT_NIL_P(value_as<std::int16_t>(series_of<std::int16_t>({-7}), 0)),
        -7
    );
}

/// @brief it should fail on a sample out of range.
TEST(ValueAsTest, OutOfRange) {
    const auto [v, err] = value_as<std::uint8_t>(series_of<std::int16_t>({300}), 0);
    ASSERT_MATCHES(err, OUT_OF_RANGE);
    EXPECT_EQ(err.data(), "value 300 of an int16 series is out of range of uint8");
    EXPECT_EQ(v, 0);
}

/// @brief it should fail on text.
TEST(ValueAsTest, Text) {
    const auto [v, err] = value_as<float>(Series(std::vector<std::string>{"a"}), 0);
    ASSERT_MATCHES(err, CONVERSION_ERROR);
    EXPECT_EQ(err.data(), "cannot convert a string series to float32");
    EXPECT_EQ(v, 0.0F);
}

/// @brief it should return true for a number that is not zero.
TEST(ValueAsTest, BoolOfNumber) {
    const auto s = series_of<double>({0.0, -0.5});
    EXPECT_FALSE(ASSERT_NIL_P(value_as<bool>(s, 0)));
    EXPECT_TRUE(ASSERT_NIL_P(value_as<bool>(s, -1)));
    EXPECT_TRUE(ASSERT_NIL_P(value_as<bool>(series_of<std::int64_t>({7}), 0)));
}

/// @brief it should return a boolean sample as it is.
TEST(ValueAsTest, BoolOfBoolean) {
    const auto s = series_of<std::uint8_t>({1, 0}, BOOLEAN_T);
    EXPECT_TRUE(ASSERT_NIL_P(value_as<bool>(s, 0)));
    EXPECT_FALSE(ASSERT_NIL_P(value_as<bool>(s, 1)));
}

/// @brief it should fail to read text as a boolean.
TEST(ValueAsTest, BoolOfText) {
    const auto [v, err] = value_as<bool>(Series(std::vector<std::string>{"a"}), 0);
    ASSERT_MATCHES(err, CONVERSION_ERROR);
    EXPECT_EQ(err.data(), "cannot convert a string series to boolean");
    EXPECT_FALSE(v);
}
}
