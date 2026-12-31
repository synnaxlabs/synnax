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
constexpr double NaN = std::numeric_limits<double>::quiet_NaN();
constexpr double INF = std::numeric_limits<double>::infinity();

const std::vector<DataType> INTEGER_TYPES = {
    INT8_T,
    INT16_T,
    INT32_T,
    INT64_T,
    UINT8_T,
    UINT16_T,
    UINT32_T,
    UINT64_T,
};

/// @brief expects convert and value_as to refuse sample v of type S at dt with
/// OUT_OF_RANGE.
template<typename T, typename S>
void expect_out_of_range(const S v, const DataType &dt) {
    const Series s(v);
    const auto [converted, err] = convert(s, dt);
    EXPECT_TRUE(err.matches(OUT_OF_RANGE))
        << s.data_type() << " " << v << " to " << dt << ": " << err;
    const auto [value, value_err] = value_as<T>(s, 0);
    EXPECT_TRUE(value_err.matches(OUT_OF_RANGE))
        << "value_as " << s.data_type() << " " << v << " to " << dt << ": "
        << value_err;
}

/// @brief expects convert and value_as to give want for sample v of type S at dt.
template<typename T, typename S>
void expect_converts(const S v, const DataType &dt, const T want) {
    const Series s(v);
    SCOPED_TRACE(testing::Message() << s.data_type() << " " << v << " to " << dt);
    const auto converted = ASSERT_NIL_P(convert(s, dt));
    EXPECT_EQ(converted.data_type(), dt);
    EXPECT_EQ(converted.at<T>(0), want) << s.data_type() << " " << v << " to " << dt;
    SCOPED_TRACE(testing::Message() << "value_as " << v << " to " << dt);
    const auto value = ASSERT_NIL_P(value_as<T>(s, 0));
    EXPECT_EQ(value, want) << "value_as " << s.data_type() << " " << v;
}
}

/// @brief it should convert the limits of each integer type and refuse a value one past
/// them.
TEST(ConvertCheck, IntegerRangeEdges) {
    expect_converts<std::int8_t>(std::int64_t{127}, INT8_T, 127);
    expect_converts<std::int8_t>(std::int64_t{-128}, INT8_T, -128);
    expect_out_of_range<std::int8_t>(std::int64_t{128}, INT8_T);
    expect_out_of_range<std::int8_t>(std::int64_t{-129}, INT8_T);
    expect_converts<std::int16_t>(std::int64_t{32767}, INT16_T, 32767);
    expect_converts<std::int16_t>(std::int64_t{-32768}, INT16_T, -32768);
    expect_out_of_range<std::int16_t>(std::int64_t{32768}, INT16_T);
    expect_out_of_range<std::int16_t>(std::int64_t{-32769}, INT16_T);
    expect_converts<std::int32_t>(std::int64_t{2147483647}, INT32_T, 2147483647);
    expect_converts<std::int32_t>(
        std::int64_t{-2147483648LL},
        INT32_T,
        std::numeric_limits<std::int32_t>::min()
    );
    expect_out_of_range<std::int32_t>(std::int64_t{2147483648LL}, INT32_T);
    expect_out_of_range<std::int32_t>(std::int64_t{-2147483649LL}, INT32_T);
    expect_converts<std::uint8_t>(std::int64_t{255}, UINT8_T, 255);
    expect_converts<std::uint8_t>(std::int64_t{0}, UINT8_T, 0);
    expect_out_of_range<std::uint8_t>(std::int64_t{256}, UINT8_T);
    expect_out_of_range<std::uint8_t>(std::int64_t{-1}, UINT8_T);
    expect_converts<std::uint16_t>(std::int64_t{65535}, UINT16_T, 65535);
    expect_out_of_range<std::uint16_t>(std::int64_t{65536}, UINT16_T);
    expect_out_of_range<std::uint16_t>(std::int8_t{-1}, UINT16_T);
    expect_converts<std::uint32_t>(std::int64_t{4294967295LL}, UINT32_T, 4294967295U);
    expect_out_of_range<std::uint32_t>(std::int64_t{4294967296LL}, UINT32_T);
    expect_out_of_range<std::uint64_t>(std::int64_t{-1}, UINT64_T);
    expect_out_of_range<std::uint64_t>(std::int32_t{-1}, UINT64_T);
}

/// @brief it should refuse a uint64 above the int64 maximum for every signed type.
TEST(ConvertCheck, Uint64AboveInt64) {
    constexpr auto max = static_cast<std::uint64_t>(
        std::numeric_limits<std::int64_t>::max()
    );
    expect_converts<std::int64_t>(
        max,
        INT64_T,
        std::numeric_limits<std::int64_t>::max()
    );
    expect_out_of_range<std::int64_t>(max + 1, INT64_T);
    expect_out_of_range<std::int64_t>(
        std::numeric_limits<std::uint64_t>::max(),
        INT64_T
    );
    expect_out_of_range<std::int32_t>(max + 1, INT32_T);
    expect_out_of_range<std::int8_t>(max + 1, INT8_T);
    expect_converts<std::uint64_t>(
        std::numeric_limits<std::uint64_t>::max(),
        UINT64_T,
        std::numeric_limits<std::uint64_t>::max()
    );
}

/// @brief it should truncate a float toward zero and refuse a truncated value that does
/// not fit.
TEST(ConvertCheck, FloatToIntegerEdges) {
    expect_converts<std::int8_t>(127.9, INT8_T, 127);
    expect_converts<std::int8_t>(-128.9, INT8_T, -128);
    expect_out_of_range<std::int8_t>(128.0, INT8_T);
    expect_out_of_range<std::int8_t>(-129.0, INT8_T);
    expect_converts<std::uint8_t>(255.9, UINT8_T, 255);
    expect_converts<std::uint8_t>(-0.9, UINT8_T, 0);
    expect_out_of_range<std::uint8_t>(-1.0, UINT8_T);
    expect_out_of_range<std::uint8_t>(256.0, UINT8_T);
    expect_out_of_range<std::int64_t>(0x1p63, INT64_T);
    expect_converts<std::int64_t>(
        -0x1p63,
        INT64_T,
        std::numeric_limits<std::int64_t>::min()
    );
    expect_converts<std::int64_t>(
        std::nextafter(0x1p63, 0.0),
        INT64_T,
        static_cast<std::int64_t>(std::nextafter(0x1p63, 0.0))
    );
    expect_out_of_range<std::int64_t>(std::nextafter(-0x1p63, -INF), INT64_T);
    expect_out_of_range<std::uint64_t>(0x1p64, UINT64_T);
    expect_converts<std::uint64_t>(
        std::nextafter(0x1p64, 0.0),
        UINT64_T,
        static_cast<std::uint64_t>(std::nextafter(0x1p64, 0.0))
    );
    expect_out_of_range<std::int32_t>(2147483648.0F, INT32_T);
    expect_converts<std::int32_t>(-2147483648.0F, INT32_T, -2147483648);
}

/// @brief it should refuse NaN and infinity for every integer type, from a float64 or a
/// float32.
TEST(ConvertCheck, NaNAndInfinityToIntegers) {
    for (const auto &dt: INTEGER_TYPES)
        for (const double v: {NaN, INF, -INF}) {
            const Series f64(v);
            const Series f32(static_cast<float>(v));
            for (const Series *s: {&f64, &f32}) {
                const auto [converted, err] = convert(*s, dt);
                EXPECT_TRUE(err.matches(OUT_OF_RANGE))
                    << s->data_type() << " " << v << " to " << dt << ": " << err;
            }
        }
    expect_out_of_range<std::int64_t>(NaN, INT64_T);
    expect_out_of_range<std::uint64_t>(INF, UINT64_T);
    expect_out_of_range<std::int32_t>(-INF, INT32_T);
    expect_out_of_range<std::uint8_t>(NaN, UINT8_T);
    expect_out_of_range<std::int64_t>(NaN, TIMESTAMP_T);
}

/// @brief it should refuse a finite float64 past the float32 range and keep NaN and
/// infinity.
TEST(ConvertCheck, Float64ToFloat32) {
    expect_out_of_range<float>(1e39, FLOAT32_T);
    expect_out_of_range<float>(-1e39, FLOAT32_T);
    expect_converts<float>(
        static_cast<double>(std::numeric_limits<float>::max()),
        FLOAT32_T,
        std::numeric_limits<float>::max()
    );
    expect_converts<float>(INF, FLOAT32_T, std::numeric_limits<float>::infinity());
    const auto nan = ASSERT_NIL_P(convert(Series(NaN), FLOAT32_T));
    EXPECT_TRUE(std::isnan(nan.at<float>(0)));
}

/// @brief it should refuse a uuid, a string, or JSON as a number with a conversion
/// error, not a range error.
TEST(ConvertCheck, TextAndUUIDToNumbers) {
    const auto uuids = ASSERT_NIL_P(
        convert(Series(std::vector<std::string>{uuid::create().to_string()}), UUID_T)
    );
    std::vector<Series> texts;
    texts.push_back(uuids.deep_copy());
    texts.emplace_back(std::vector<std::string>{"1"});
    texts.emplace_back(std::vector<std::string>{"1"}, JSON_T);
    for (const auto &s: texts)
        for (const auto &dt:
             {INT8_T,
              INT64_T,
              UINT64_T,
              FLOAT32_T,
              FLOAT64_T,
              BOOLEAN_T,
              TIMESTAMP_T}) {
            const auto [converted, err] = convert(s, dt);
            EXPECT_TRUE(err.matches(CONVERSION_ERROR))
                << s.data_type() << " to " << dt << ": " << err;
            EXPECT_FALSE(err.matches(OUT_OF_RANGE))
                << s.data_type() << " to " << dt << ": " << err;
        }
    const auto [value, err] = value_as<std::int64_t>(texts[0], 0);
    EXPECT_TRUE(err.matches(CONVERSION_ERROR)) << err;
    const auto [str, str_err] = value_as<double>(texts[1], 0);
    EXPECT_TRUE(str_err.matches(CONVERSION_ERROR)) << str_err;
}

/// @brief it should refuse the whole series when one sample is out of range.
TEST(ConvertCheck, OneSampleRefusesTheSeries) {
    const Series s(std::vector<std::int64_t>{1, 2, 300});
    const auto [converted, err] = convert(s, UINT8_T);
    EXPECT_TRUE(err.matches(OUT_OF_RANGE)) << err;
    const auto first = ASSERT_NIL_P(value_as<std::uint8_t>(s, 0));
    EXPECT_EQ(first, 1);
    const auto [last, last_err] = value_as<std::uint8_t>(s, -1);
    EXPECT_TRUE(last_err.matches(OUT_OF_RANGE)) << last_err;
}

/// @brief it should make a number true as a boolean unless it is 0, NaN included, as in
/// Go.
TEST(ConvertCheck, NumbersToBoolean) {
    const auto check = [](const Series &s, const std::uint8_t want) {
        SCOPED_TRACE(testing::Message() << s);
        const auto converted = ASSERT_NIL_P(convert(s, BOOLEAN_T));
        EXPECT_EQ(converted.at<std::uint8_t>(0), want) << s;
        const auto b = ASSERT_NIL_P(value_as<bool>(s, 0));
        EXPECT_EQ(b, want == 1) << s;
    };
    check(Series(NaN), 1);
    check(Series(-INF), 1);
    check(Series(0.0), 0);
    check(Series(-0.0), 0);
    check(Series(0.5), 1);
    check(Series(std::int64_t{-1}), 1);
    check(Series(std::uint64_t{256}), 1);
}
}
