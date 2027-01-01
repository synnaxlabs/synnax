// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <iostream>
#include <limits>

#include "gtest/gtest.h"

#include "x/cpp/loop/loop.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "x/go/telem/pb/telem.pb.h"

namespace x::telem {
template<typename T>
class NumericSeriesTest : public ::testing::Test {
protected:
    void validate_vec_ctor(const std::vector<T> &vals, const DataType &expected_type) {
        const Series s{vals};
        ASSERT_EQ(s.data_type(), expected_type);
        const auto v = s.values<T>();
        ASSERT_EQ(v.size(), vals.size());
        for (size_t i = 0; i < vals.size(); i++)
            ASSERT_EQ(v[i], vals[i]);
    }

    void validate_single_value_ctor(const T value) {
        const auto s = Series(value);
        ASSERT_EQ(s.data_type(), DataType::infer<T>());
        ASSERT_EQ(s.size(), 1);
        ASSERT_EQ(s.byte_size(), sizeof(T));
        const auto v = s.values<T>();
        ASSERT_EQ(v[0], value);
        ASSERT_EQ(s.at<T>(0), value);
    }

    void validate_sample_value_ctor(const T value) {
        SampleValue val = value;
        Series s(val);
        ASSERT_EQ(s.data_type(), DataType::infer<T>());
        ASSERT_EQ(s.size(), 1);
        ASSERT_EQ(s.at<T>(0), value);
    }
};

using NumericTypes = ::testing::Types<
    uint8_t,
    uint16_t,
    uint32_t,
    uint64_t,
    int8_t,
    int16_t,
    int32_t,
    int64_t,
    float,
    double>;

TYPED_TEST_SUITE(NumericSeriesTest, NumericTypes);

/// @brief it should correctly construct the series from a vector.
TYPED_TEST(NumericSeriesTest, testNumericVectorConstruction) {
    std::vector<TypeParam> vals;
    if constexpr (std::is_floating_point_v<TypeParam>)
        vals = {1.0, 2.0, 3.0, 4.0, 5.0};
    else
        vals = {1, 2, 3, 4, 5};
    this->validate_vec_ctor(vals, DataType::infer<TypeParam>());
}

/// @brief it should correctly construct a series from a single numeric value.
TYPED_TEST(NumericSeriesTest, testSingleValueConstruction) {
    if constexpr (std::is_floating_point_v<TypeParam>)
        this->validate_single_value_ctor(TypeParam{1.0});
    else
        this->validate_single_value_ctor(TypeParam{1});
}

/// @brief it should correctly construct a series from a single sample value.
TYPED_TEST(NumericSeriesTest, testSampleValueConstruction) {
    if constexpr (std::is_floating_point_v<TypeParam>)
        this->validate_sample_value_ctor(TypeParam{42.5});
    else
        this->validate_sample_value_ctor(TypeParam{42});
}

template<typename T>
class FixedSeriesAccessTest : public ::testing::Test {};

using FixedTypes = ::testing::Types<
    uint8_t,
    uint16_t,
    uint32_t,
    uint64_t,
    int8_t,
    int16_t,
    int32_t,
    int64_t,
    float,
    double,
    bool>;

TYPED_TEST_SUITE(FixedSeriesAccessTest, FixedTypes);

/// @brief it should read back each sample written to a fixed-width series.
TYPED_TEST(FixedSeriesAccessTest, testWriteAt) {
    const std::array<TypeParam, 3> vals{
        std::numeric_limits<TypeParam>::min(),
        static_cast<TypeParam>(1),
        std::numeric_limits<TypeParam>::max(),
    };
    Series s{DataType::infer<TypeParam>(), vals.size()};
    for (const auto v: vals)
        ASSERT_EQ(s.write(v), 1);
    ASSERT_EQ(s.write(vals[0]), 0);
    ASSERT_EQ(s.size(), vals.size());
    for (size_t i = 0; i < vals.size(); i++)
        ASSERT_EQ(s.at<TypeParam>(static_cast<int>(i)), vals[i]);
    ASSERT_EQ(s.at<TypeParam>(-1), vals.back());
    ASSERT_EQ(s.at<TypeParam>(-3), vals.front());
}

/// @brief it should reject a read before the first or after the last sample.
TYPED_TEST(FixedSeriesAccessTest, testAtOutOfBounds) {
    Series s{DataType::infer<TypeParam>(), 2};
    ASSERT_THROW((void) s.at<TypeParam>(0), std::runtime_error);
    s.write(static_cast<TypeParam>(1));
    ASSERT_THROW((void) s.at<TypeParam>(1), std::runtime_error);
    ASSERT_THROW((void) s.at<TypeParam>(-2), std::runtime_error);
}

/// @brief it should reject a read or write of a type wider or narrower than the
/// series data type.
TYPED_TEST(FixedSeriesAccessTest, testDensityMismatch) {
    using Other = std::conditional_t<sizeof(TypeParam) == 1, int16_t, int8_t>;
    Series s{DataType::infer<TypeParam>(), 2};
    ASSERT_THROW(s.write(Other{1}), std::runtime_error);
    ASSERT_EQ(s.size(), 0);
    s.write(static_cast<TypeParam>(1));
    ASSERT_THROW((void) s.at<Other>(0), std::runtime_error);
}

/// @brief it should write and read timestamps on a timestamp series.
TEST(TestSeries, testWriteAtTimestamp) {
    Series s{TIMESTAMP_T, 3};
    ASSERT_EQ(s.write(Timestamp(10)), 1);
    ASSERT_EQ(s.write<Timestamp>(Timestamp(20)), 1);
    ASSERT_EQ(s.write(std::int64_t{30}), 1);
    ASSERT_EQ(s.write(Timestamp(40)), 0);
    ASSERT_EQ(s.at<Timestamp>(0), Timestamp(10));
    ASSERT_EQ(s.at<Timestamp>(-2), Timestamp(20));
    ASSERT_EQ(s.at<std::int64_t>(2), 30);
}

/// @brief it should reject a timestamp read or write on a narrower series.
TEST(TestSeries, testTimestampDensityMismatch) {
    Series s{INT32_T, 2};
    ASSERT_THROW(s.write(Timestamp(10)), std::runtime_error);
    s.write(std::int32_t{1});
    ASSERT_THROW((void) s.at<Timestamp>(0), std::runtime_error);
}

/// @brief it should name both types in the error for a mismatched read.
TEST(TestSeries, testDensityMismatchMessage) {
    const Series s(std::vector<double>{1.5});
    try {
        (void) s.at<std::int32_t>(0);
        FAIL() << "expected a density mismatch";
    } catch (const std::runtime_error &e) {
        ASSERT_EQ(
            std::string(e.what()),
            "cannot access a 4 byte sample on a series of type float64 (8 bytes)"
        );
    }
}

/// @brief it should reject a fixed-width read or write on a variable series.
TEST(TestSeries, testFixedAccessOnVariable) {
    Series s(std::vector<std::string>{"a"});
    ASSERT_THROW((void) s.at<std::uint8_t>(0), std::runtime_error);
    ASSERT_THROW(s.write(std::uint8_t{1}), std::runtime_error);
}

//// @brief it should correctly initialize and parse a string series.
TEST(TestSeries, testStringVectorConstruction) {
    const std::vector<std::string> vals = {"hello", "world"};
    const Series s{vals};
    ASSERT_EQ(s.data_type(), STRING_T);
    ASSERT_EQ(s.size(), 2);
    ASSERT_EQ(s.byte_size(), 18);
    const auto v = s.strings();
    for (size_t i = 0; i < vals.size(); i++)
        ASSERT_EQ(v[i], vals[i]);
}

/// @brief it should correctly construct a series from a vector of timestamps.
TEST(TestSeries, testTimestampVectorConstruction) {
    const std::vector<Timestamp> vals = {
        Timestamp(MILLISECOND * 1),
        Timestamp(MILLISECOND * 2),
        Timestamp(MILLISECOND * 3)
    };
    const Series s{vals};
    ASSERT_EQ(s.data_type(), TIMESTAMP_T);
    ASSERT_EQ(s.size(), 3);
    ASSERT_EQ(s.byte_size(), 24);
    ASSERT_EQ(s.at<int64_t>(0), MILLISECOND.nanoseconds());
    ASSERT_EQ(s.at<int64_t>(1), MILLISECOND.nanoseconds() * 2);
    ASSERT_EQ(s.at<int64_t>(2), MILLISECOND.nanoseconds() * 3);
}

/// @brief it should correctly construct a series from a single string.
TEST(TestSeries, testStringConstruction) {
    const std::string val = "hello";
    const Series s{val};
    ASSERT_EQ(s.data_type(), STRING_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.byte_size(), 9);
    const auto v = s.strings();
    ASSERT_EQ(v[0], val);
}

/// @brief it should correctly construct a series from a single json::json string.
TEST(TestSeries, testJSONStringConstruction) {
    const std::string raw = R"({ "key": "abc" })";
    const Series s(raw, JSON_T);
    ASSERT_EQ(s.data_type(), JSON_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.byte_size(), 20);
    const auto v = s.strings();
    ASSERT_EQ(v[0], raw);
}

/// @brief it should correctly construct a series from a timestamp.
TEST(TestSeries, testTimestampConstruction) {
    const Series s(Timestamp(100));
    ASSERT_EQ(s.data_type(), TIMESTAMP_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.byte_size(), 8);
    const auto v = s.values<std::uint64_t>();
    ASSERT_EQ(v[0], 100);
}

/// @brief it should correctly construct a series at the current time.
TEST(TestSeries, testTimestampNowConstruction) {
    const auto now = Timestamp::now();
    const Series s(now);
    ASSERT_EQ(s.data_type(), TIMESTAMP_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.byte_size(), 8);
    const auto v = s.values<std::int64_t>();
    ASSERT_EQ(v[0], now.nanoseconds());
}

/// @brief it should correctly construct the series from a timestamp sample value.
TEST(TestSeries, testSampleValueConstructionTimestamp) {
    Timestamp ts(1000);
    SampleValue val = ts;
    Series s(val);
    ASSERT_EQ(s.data_type(), TIMESTAMP_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.at<uint64_t>(0), 1000);
}

/// @brief it should correctly construct the series from a string sample value.
TEST(TestSeries, testSampleValueConstructionString) {
    SampleValue val = std::string("test");
    Series s(val);
    ASSERT_EQ(s.data_type(), STRING_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.at<std::string>(0), "test");
}

/// @brief it should keep the given data type of a string sample.
TEST(TestSeries, testSampleValueConstructionKeepsVariableType) {
    for (const auto &dt: {STRING_T, JSON_T, BYTES_T, VIDEO_T}) {
        const Series s(SampleValue(std::string("{\"a\":1}")), dt);
        ASSERT_EQ(s.data_type(), dt);
        ASSERT_EQ(s.size(), 1);
        ASSERT_EQ(s.at<std::string>(0), "{\"a\":1}");
    }
}

/// @brief it should build a uuid series from the 16 bytes of a UUID.
TEST(TestSeries, testSampleValueConstructionUUID) {
    const auto uuid = x::uuid::create();
    const Series s(
        SampleValue(std::string(reinterpret_cast<const char *>(uuid.data()), 16)),
        UUID_T
    );
    ASSERT_EQ(s.data_type(), UUID_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.at<x::uuid::UUID>(0), uuid);
    ASSERT_EQ(s.uuids(), std::vector{uuid});
}

/// @brief it should reject a uuid sample that does not hold 16 bytes.
TEST(TestSeries, testSampleValueConstructionUUIDWrongSize) {
    ASSERT_THROW(Series(SampleValue(std::string("abc")), UUID_T), std::runtime_error);
}

/// @brief it should keep a numeric sample of the given data type.
TEST(TestSeries, testSampleValueConstructionNumeric) {
    const Series f(SampleValue(1.5), FLOAT64_T);
    ASSERT_EQ(f.data_type(), FLOAT64_T);
    ASSERT_EQ(f.at<double>(0), 1.5);
    const Series b(SampleValue(static_cast<uint8_t>(1)), BOOLEAN_T);
    ASSERT_EQ(b.data_type(), BOOLEAN_T);
    ASSERT_EQ(b.at<uint8_t>(0), 1);
}

/// @brief it should reject a sample that the data type does not hold.
TEST(TestSeries, testSampleValueConstructionMismatch) {
    ASSERT_THROW(Series(SampleValue(1.5), INT32_T), std::runtime_error);
    ASSERT_THROW(Series(SampleValue(1.5), JSON_T), std::runtime_error);
    ASSERT_THROW(Series(SampleValue(1.5), UUID_T), std::runtime_error);
    ASSERT_THROW(Series(SampleValue(std::string("1")), FLOAT64_T), std::runtime_error);
}

/// @brief it should reject a read at an index equal to the size of the series.
TEST(TestSeries, testAtIndexEqualToSize) {
    const Series f(std::vector<float>{1, 2});
    ASSERT_THROW((void) f.at<float>(2), std::runtime_error);
    const Series s(std::vector<std::string>{"a"});
    ASSERT_THROW((void) s.at<std::string>(1), std::runtime_error);
    ASSERT_THROW(
        (void) Series(std::vector<std::string>{}, BYTES_T).at<std::string>(0),
        std::runtime_error
    );
}

/// @brief it should read each UUID of a uuid series by index.
TEST(TestSeries, testAtUUID) {
    const auto a = x::uuid::create();
    const auto b = x::uuid::create();
    Series s(UUID_T, 2);
    s.write(a.data(), 1);
    s.write(b.data(), 1);
    ASSERT_EQ(s.at<x::uuid::UUID>(0), a);
    ASSERT_EQ(s.at<x::uuid::UUID>(-1), b);
    ASSERT_THROW((void) s.at<x::uuid::UUID>(2), std::runtime_error);
    ASSERT_THROW((void) Series(1.0).at<x::uuid::UUID>(0), std::runtime_error);
}

/// @brief it should correctly construct a series from an inline vector.
TEST(TestSeries, testInlineVectorConstruction) {
    const auto s = Series(std::vector<float>{1, 2, 3});
    ASSERT_EQ(s.data_type(), FLOAT32_T);
    ASSERT_EQ(s.size(), 3);
    ASSERT_EQ(s.cap(), 3);
    ASSERT_EQ(s.at<float>(0), 1);
    ASSERT_EQ(s.at<float>(1), 2);
    ASSERT_EQ(s.at<float>(2), 3);
}

/// @brief it should correctly serialize and deserialize the series from protobuf.
TEST(TestSeries, testProto) {
    const std::vector<uint16_t> vals = {1, 2, 3, 4, 5};
    const Series s{vals};
    const auto s2 = s.to_proto();
    const auto s3 = ASSERT_NIL_P(Series::from_proto(s2));
    const auto v = s3.values<std::uint16_t>();
    for (size_t i = 0; i < vals.size(); i++)
        ASSERT_EQ(v[i], vals[i]);
}

/// @brief it should correctly construct a series from a single value.
TEST(TestSeries, testConstructionSingleValue) {
    constexpr std::uint64_t value = 1;
    const auto s = Series(value);
    ASSERT_EQ(s.data_type(), UINT64_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.byte_size(), 8);
    const auto v = s.values<std::uint64_t>();
    ASSERT_EQ(v[0], 1);
    ASSERT_EQ(s.at<std::uint64_t>(0), value);
}

/// @brief it should correctly construct a series of size 1 from a bool.
TEST(TestSeries, testConstructionSingleBool) {
    const auto s_true = Series(true);
    ASSERT_EQ(s_true.data_type(), BOOLEAN_T);
    ASSERT_EQ(s_true.size(), 1);
    ASSERT_EQ(s_true.byte_size(), 1);
    ASSERT_EQ(s_true.at<uint8_t>(0), 0x01);

    const auto s_false = Series(false);
    ASSERT_EQ(s_false.data_type(), BOOLEAN_T);
    ASSERT_EQ(s_false.at<uint8_t>(0), 0x00);
}

/// @brief DataType::infer<bool>() should return BOOLEAN_T.
TEST(DataTypeTests, testInferBool) {
    ASSERT_EQ(DataType::infer<bool>(), BOOLEAN_T);
}

/// @brief casting a numeric SampleValue to BOOLEAN_T should normalize nonzero to 1.
TEST(DataTypeTests, testCastToBoolNormalizesNonzero) {
    const auto bool_t = BOOLEAN_T;
    ASSERT_EQ(std::get<uint8_t>(bool_t.cast(SampleValue{int32_t{0}})), 0);
    ASSERT_EQ(std::get<uint8_t>(bool_t.cast(SampleValue{int32_t{1}})), 1);
    ASSERT_EQ(std::get<uint8_t>(bool_t.cast(SampleValue{int32_t{42}})), 1);
    ASSERT_EQ(std::get<uint8_t>(bool_t.cast(SampleValue{int32_t{-3}})), 1);
    ASSERT_EQ(std::get<uint8_t>(bool_t.cast(SampleValue{double{0.0}})), 0);
    ASSERT_EQ(std::get<uint8_t>(bool_t.cast(SampleValue{double{0.5}})), 1);
    ASSERT_EQ(std::get<uint8_t>(bool_t.cast(SampleValue{double{-1.5}})), 1);
}

/// @brief it should construct a variable density series from it's protobuf
/// representation.
TEST(TestSeries, testConstructionFromVariableProtoSeries) {
    const std::vector<std::string> vals = {"hello", "world22"};
    const Series s{vals};
    const auto s2 = s.to_proto();
    const auto s3 = ASSERT_NIL_P(Series::from_proto(s2));
    const auto v = s3.strings();
    for (size_t i = 0; i < vals.size(); i++)
        ASSERT_EQ(v[i], vals[i]);
}

/// @brief it should correctly return the value at a particular index for a fixed
/// density data type.
TEST(TestSeries, testAtFixed) {
    const std::vector<uint8_t> vals = {1, 2, 3, 4, 5};
    const Series s{vals};
    ASSERT_EQ(s.at<uint8_t>(0), 1);
    ASSERT_EQ(s.at<uint8_t>(1), 2);
    ASSERT_EQ(s.at<uint8_t>(2), 3);
    ASSERT_EQ(s.at<uint8_t>(3), 4);
    ASSERT_EQ(s.at<uint8_t>(4), 5);
}

/// @brief it should correctly return the value at a particular index for a variable
/// length data type.
TEST(TestSeries, testAtVar) {
    const std::vector<std::string> vals = {"hello", "world"};
    const Series s{vals};
    const auto v = s.at<std::string>(0);
    ASSERT_EQ(v, "hello");
    const auto v2 = s.at<std::string>(1);
    ASSERT_EQ(v2, "world");
}

/// @brief it should return the last sample with its alignment advanced.
TEST(TestSeries, testLastFixed) {
    Series s{std::vector<int32_t>{1, 2, 3}};
    s.alignment = Alignment(2, 5);
    s.time_range = TimeRange(Timestamp(10), Timestamp(40));
    const auto last = s.last();
    ASSERT_EQ(last.data_type(), INT32_T);
    ASSERT_EQ(last.size(), 1);
    ASSERT_EQ(last.at<int32_t>(0), 3);
    ASSERT_EQ(last.alignment, Alignment(2, 7));
    ASSERT_EQ(last.time_range, s.time_range);
}

/// @brief it should return the last sample of a variable density series.
TEST(TestSeries, testLastVar) {
    const Series s{std::vector<std::string>{"a", "bc", "def"}};
    const auto last = s.last();
    ASSERT_EQ(last.data_type(), STRING_T);
    ASSERT_EQ(last.size(), 1);
    ASSERT_EQ(last.at<std::string>(0), "def");
}

/// @brief it should throw when the series is empty.
TEST(TestSeries, testLastEmptyThrows) {
    const Series s{INT32_T, 0};
    ASSERT_THROW((void) s.last(), std::runtime_error);
}

/// @brief it should return sample i of a uuid series, with the alignment of the sample.
TEST(TestSeries, testSampleUUID) {
    const auto id = x::uuid::create();
    Series ids(UUID_T, 2);
    ids.write(id.data(), 1);
    ids.write(x::uuid::create().data(), 1);
    ids.alignment = Alignment(2, 5);
    const auto s = ids.sample(0);
    ASSERT_EQ(s.data_type(), UUID_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.at<x::uuid::UUID>(0), id);
    ASSERT_EQ(s.alignment, Alignment(2, 5));
    ASSERT_EQ(ids.last().alignment, Alignment(2, 6));
}

/// @brief it should step the alignment of sample i by the alignment multiple.
TEST(TestSeries, testSampleAlignmentMultiple) {
    Series s(std::vector<std::int32_t>{1, 2, 3, 4});
    s.alignment = Alignment(2, 10);
    s.alignment_multiple = 3;
    ASSERT_EQ(s.sample(0).alignment, Alignment(2, 10));
    ASSERT_EQ(s.sample(2).alignment, Alignment(2, 16));
    ASSERT_EQ(s.last().alignment, Alignment(2, 19));
}

/// @brief it should count a negative i from the end, and throw out of bounds.
TEST(TestSeries, testSampleBounds) {
    const Series s{std::vector<std::string>{"a", "bc"}};
    ASSERT_EQ(s.sample(-2).at<std::string>(0), "a");
    ASSERT_THROW((void) s.sample(2), std::runtime_error);
}

/// @brief it should allocate a series with a fixed capacity.
TEST(TestSeries, testAllocation) {
    const Series s{UINT32_T, 5};
    ASSERT_EQ(s.data_type(), UINT32_T);
    ASSERT_EQ(s.size(), 0);
    ASSERT_EQ(s.cap(), 5);
    ASSERT_EQ(s.byte_size(), 0);
    ASSERT_EQ(s.byte_cap(), 20);
}

/// @brief it should pre-allocate a variable length series with a fixed capacity instead
/// of a fixed size.
TEST(TestSeries, testAllocationVariable) {
    const Series s{STRING_T, 20};
    ASSERT_EQ(s.data_type(), STRING_T);
    ASSERT_EQ(s.size(), 0);
    ASSERT_EQ(s.cap(), 0);
    ASSERT_EQ(s.byte_size(), 0);
    ASSERT_EQ(s.byte_cap(), 20);
}

/// @brief it should correctly write a value to the series.
TEST(TestSeries, testWrite) {
    Series s{UINT32_T, 5};
    std::uint32_t value = 1;
    ASSERT_EQ(s.write(value), 1);
    value++;
    ASSERT_EQ(s.write(value), 1);
    value++;
    ASSERT_EQ(s.write(value), 1);
    value++;
    ASSERT_EQ(s.write(value), 1);
    value++;
    ASSERT_EQ(s.write(value), 1);
    value++;
    ASSERT_EQ(s.write(value), 0);
    ASSERT_EQ(s.size(), 5);
    ASSERT_EQ(s.at<std::uint32_t>(0), 1);
    ASSERT_EQ(s.at<std::uint32_t>(1), 2);
    ASSERT_EQ(s.at<std::uint32_t>(2), 3);
    ASSERT_EQ(s.at<std::uint32_t>(3), 4);
    ASSERT_EQ(s.at<std::uint32_t>(4), 5);
}

/// @brief it should correctly write a vector of values to the series.
TEST(TestSeries, testWriteVector) {
    Series s{FLOAT32_T, 5};
    const std::vector<float> values = {1.0, 2.0, 3.0, 4.0, 5.0};
    ASSERT_EQ(s.write(values), 5);
    ASSERT_EQ(s.write(values), 0);
    ASSERT_EQ(s.size(), 5);
    const auto v = s.values<float>();
    ASSERT_EQ(s.at<float>(1), 2.0);
    for (size_t i = 0; i < values.size(); i++)
        ASSERT_EQ(v[i], values[i]);
}

/// @brief it should append a vector after the existing values, up to the capacity.
TEST(TestSeries, testWriteVectorAppends) {
    Series s{UINT32_T, 4};
    s.write(std::uint32_t{1});
    ASSERT_EQ(s.write(std::vector<std::uint32_t>{2, 3, 4, 5}), 3);
    ASSERT_EQ(s.values<std::uint32_t>(), (std::vector<std::uint32_t>{1, 2, 3, 4}));
}

/// @brief it should append an array after the existing values, up to the capacity.
TEST(TestSeries, testWritePointerAppends) {
    Series s{UINT32_T, 4};
    s.write(std::uint32_t{1});
    constexpr std::array<std::uint32_t, 4> data{2, 3, 4, 5};
    ASSERT_EQ(s.write(data.data(), data.size()), 3);
    ASSERT_EQ(s.values<std::uint32_t>(), (std::vector<std::uint32_t>{1, 2, 3, 4}));
}

/// @brief it should correctly print out the series.
TEST(TestSeries, testOstreamOperatorForAllTypes) {
    // Refactored tests to match the new format "Series(type: TYPE, size: SIZE, cap:
    // CAP, data: [DATA ])"
    Series s_uint32{UINT32_T, 3};
    for (std::uint32_t i = 1; i <= 3; ++i)
        s_uint32.write(i);
    std::ostringstream oss_uint32;
    oss_uint32 << s_uint32;
    ASSERT_EQ(
        oss_uint32.str(),
        "Series(type: uint32, size: 3, cap: 3, data: [1 2 3 ])"
    );

    Series s_float32{FLOAT32_T, 3};
    for (const float v: {1.5f, 2.5f, 3.5f})
        s_float32.write(v);
    std::ostringstream oss_float32;
    oss_float32 << s_float32;
    ASSERT_EQ(
        oss_float32.str(),
        "Series(type: float32, size: 3, cap: 3, data: [1.5 2.5 3.5 ])"
    );

    Series s_int32{INT32_T, 3};
    for (int i = -1; i >= -3; --i)
        s_int32.write(i);
    std::ostringstream oss_int32;
    oss_int32 << s_int32;
    ASSERT_EQ(
        oss_int32.str(),
        "Series(type: int32, size: 3, cap: 3, data: [-1 -2 -3 ])"
    );

    Series s_uint64{UINT64_T, 3};
    for (std::uint64_t i = 1; i <= 3; ++i)
        s_uint64.write(i);
    std::ostringstream oss_uint64;
    oss_uint64 << s_uint64;
    ASSERT_EQ(
        oss_uint64.str(),
        "Series(type: uint64, size: 3, cap: 3, data: [1 2 3 ])"
    );

    Series s_int64{INT64_T, 3};
    for (std::int64_t i = -1; i >= -3; --i)
        s_int64.write(i);
    std::ostringstream oss_int64;
    oss_int64 << s_int64;
    ASSERT_EQ(
        oss_int64.str(),
        "Series(type: int64, size: 3, cap: 3, data: [-1 -2 -3 ])"
    );

    Series s_float64{FLOAT64_T, 3};
    for (const double v: {1.5, 2.5, 3.5})
        s_float64.write(v);
    std::ostringstream oss_float64;
    oss_float64 << s_float64;
    ASSERT_EQ(
        oss_float64.str(),
        "Series(type: float64, size: 3, cap: 3, data: [1.5 2.5 3.5 ])"
    );
    Series s_uint8{UINT8_T, 3};
    for (std::uint8_t i = 1; i <= 3; ++i)
        s_uint8.write(i);
    std::ostringstream oss_uint8;
    oss_uint8 << s_uint8;
    ASSERT_EQ(oss_uint8.str(), "Series(type: uint8, size: 3, cap: 3, data: [1 2 3 ])");
}

/// @brief it should print the samples of an int8 series as numbers.
TEST(TestSeries, testOstreamOperatorInt8) {
    const Series s{std::vector<std::int8_t>{-1, 2, 65}};
    std::ostringstream oss;
    oss << s;
    ASSERT_EQ(oss.str(), "Series(type: int8, size: 3, cap: 3, data: [-1 2 65 ])");
}

/// @brief it should print the samples of a UUID series as UUID strings.
TEST(TestSeries, testOstreamOperatorUUID) {
    const auto id = ASSERT_NIL_P(
        x::uuid::UUID::parse("123e4567-e89b-12d3-a456-426614174000")
    );
    Series s{UUID_T, 1};
    s.write(id.data(), 1);
    std::ostringstream oss;
    oss << s;
    ASSERT_EQ(
        oss.str(),
        "Series(type: uuid, size: 1, cap: 1, data: "
        "[123e4567-e89b-12d3-a456-426614174000 ])"
    );
}

/// @brief it should print the samples of a bytes series as hex.
TEST(TestSeries, testOstreamOperatorBytes) {
    const Series s(
        std::vector<std::string>{std::string("\x00\xff\x10", 3), ""},
        BYTES_T
    );
    std::ostringstream oss;
    oss << s;
    ASSERT_EQ(oss.str(), "Series(type: bytes, size: 2, cap: 2, data: [00ff10  ])");
}

/// @brief it should print the samples of a video series as hex.
TEST(TestSeries, testOstreamOperatorVideo) {
    const Series s(std::vector<std::string>{std::string("\x01\x01\x00", 3)}, VIDEO_T);
    std::ostringstream oss;
    oss << s;
    ASSERT_EQ(oss.str(), "Series(type: video, size: 1, cap: 1, data: [010100 ])");
}

class SeriesAtTest : public ::testing::Test {
protected:
    template<typename T>
    void validateAt(
        const Series &s,
        const std::vector<T> &vals,
        const DataType &expected_type
    ) {
        ASSERT_EQ(s.data_type(), expected_type)
            << "Expected data type " << expected_type << " but got " << s.data_type();

        for (size_t i = 0; i < vals.size(); i++) {
            if constexpr (std::is_floating_point_v<T>)
                ASSERT_DOUBLE_EQ(s.at<T>(i), vals[i]);
            else
                ASSERT_EQ(s.at<T>(i), vals[i]);
        }
    }
};

/// @brief it should retrieve uint8 values at specific indices.
TEST_F(SeriesAtTest, testAtUInt8) {
    const std::vector<uint8_t> vals = {1, 2, 3, 4, 5};
    const Series s{vals};
    validateAt(s, vals, UINT8_T);
}

/// @brief it should retrieve uint32 values at specific indices.
TEST_F(SeriesAtTest, testAtUInt32) {
    const std::vector<uint32_t> vals = {100000, 200000, 300000};
    const Series s{vals};
    validateAt(s, vals, UINT32_T);
}

/// @brief it should retrieve uint64 values at specific indices.
TEST_F(SeriesAtTest, testAtUInt64) {
    const std::vector<uint64_t> vals = {1000000000ULL, 2000000000ULL, 3000000000ULL};
    const Series s{vals};
    validateAt(s, vals, UINT64_T);
}

/// @brief it should retrieve int32 values at specific indices.
TEST_F(SeriesAtTest, testAtInt32) {
    const std::vector<int32_t> vals = {-100000, 0, 100000};
    const Series s{vals};
    validateAt(s, vals, INT32_T);
}

/// @brief it should retrieve int64 values at specific indices.
TEST_F(SeriesAtTest, testAtInt64) {
    const std::vector<int64_t> vals = {-1000000000LL, 0, 1000000000LL};
    const Series s{vals};
    validateAt(s, vals, INT64_T);
}

/// @brief it should retrieve float32 values at specific indices.
TEST_F(SeriesAtTest, testAtFloat32) {
    const std::vector vals = {-1.5f, 0.0f, 1.5f};
    const Series s{vals};
    validateAt(s, vals, FLOAT32_T);
}

/// @brief it should retrieve float64 values at specific indices.
TEST_F(SeriesAtTest, testAtFloat64) {
    const std::vector vals = {-1.5, 0.0, 1.5};
    const Series s{vals};
    validateAt(s, vals, FLOAT64_T);
}

/// @brief it should retrieve timestamp values at specific indices.
TEST_F(SeriesAtTest, testAtTimestamp) {
    const std::vector vals = {Timestamp(1000), Timestamp(2000), Timestamp(3000)};
    const auto s = Series(vals);
    SampleValue sample = s.at(0);
    ASSERT_EQ(std::get<Timestamp>(sample).nanoseconds(), 1000);
}

/// @brief it should construct a series from JSON values.
TEST(TestSeries, testJSONValueConstruction) {
    json::json obj = {{"key", "value"}};
    Series s1(obj);
    ASSERT_EQ(s1.data_type(), JSON_T);
    ASSERT_EQ(s1.size(), 1);
    auto v1 = s1.strings();
    ASSERT_EQ(v1[0], obj.dump());

    json::json complex_obj = {
        {"string", "hello"},
        {"number", 42},
        {"array", {1, 2, 3}},
        {"nested", {{"a", 1}, {"b", 2}}}
    };
    Series s2(complex_obj);
    ASSERT_EQ(s2.data_type(), JSON_T);
    ASSERT_EQ(s2.size(), 1);
    auto v2 = s2.strings();
    ASSERT_EQ(v2[0], complex_obj.dump());

    json::json arr = json::json::array({1, 2, 3});
    Series s3(arr);
    ASSERT_EQ(s3.data_type(), JSON_T);
    ASSERT_EQ(s3.size(), 1);
    auto v3 = s3.strings();
    ASSERT_EQ(v3[0], arr.dump());
}

/// @brief it should deep copy a fixed data type series.
TEST(TestSeries, testDeepCopy) {
    Series s1{UINT32_T, 3};
    s1.write(1);
    s1.write(2);
    s1.write(3);
    s1.alignment = Alignment(5, 10);
    s1.time_range = TimeRange(Timestamp(10), Timestamp(40));

    const Series s2 = s1.deep_copy();
    ASSERT_EQ(s2.size(), 3);
    ASSERT_EQ(s2.at<std::uint32_t>(0), 1);
    ASSERT_EQ(s2.at<std::uint32_t>(1), 2);
    ASSERT_EQ(s2.at<std::uint32_t>(2), 3);
    ASSERT_EQ(s2.data_type(), UINT32_T);
    ASSERT_EQ(s2.byte_size(), s1.byte_size());
    ASSERT_EQ(s2.cap(), s1.cap());
    ASSERT_EQ(s2.alignment.uint64(), s1.alignment.uint64());
    ASSERT_EQ(s2.time_range, s1.time_range);
}

/// @brief it should allocate the spare capacity of the source in a deep copy. The
/// capacity is large so that an overflow crashes without a sanitizer.
TEST(TestSeries, testDeepCopyWriteIntoSpareCapacity) {
    constexpr size_t cap = 1 << 22;
    Series s1{UINT32_T, cap};
    s1.write(std::uint32_t{1});
    Series s2 = s1.deep_copy();
    ASSERT_EQ(s2.cap(), cap);
    ASSERT_EQ(s2.write(Series(std::vector<std::uint32_t>(cap - 1, 7))), cap - 1);
    ASSERT_EQ(s2.size(), cap);
    ASSERT_EQ(s2.at<std::uint32_t>(0), 1);
    ASSERT_EQ(s2.at<std::uint32_t>(-1), 7);
}

/// @brief it should append the strings of another string series.
TEST(TestSeries, testWriteStringSeries) {
    Series s(std::vector<std::string>{"a"});
    ASSERT_EQ(s.write(Series(std::vector<std::string>{"bc", "def"})), 2);
    ASSERT_EQ(s.size(), 3);
    ASSERT_EQ(s.strings(), (std::vector<std::string>{"a", "bc", "def"}));
}

/// @brief it should throw when writing a series of another data type.
TEST(TestSeries, testWriteSeriesTypeMismatch) {
    Series s(FLOAT64_T, 4);
    EXPECT_THROW(s.write(Series(std::vector<int32_t>{1, 2})), std::runtime_error);
    ASSERT_EQ(s.size(), 0);
}

/// @brief it should keep the spare byte capacity of a variable series in a deep copy.
TEST(TestSeries, testDeepCopyVariableSpareCapacity) {
    const Series s1{STRING_T, 64};
    const Series s2 = s1.deep_copy();
    ASSERT_EQ(s2.byte_cap(), 64);
}

/// @brief it should deep copy a variable data type series.
TEST(TestSeries, testDeepCopyVariableDataType) {
    Series s1{std::vector<std::string>{"hello", "world", "test"}};
    s1.alignment = Alignment(7, 42);
    ASSERT_EQ(s1.size(), 3);
    const Series s2 = s1.deep_copy();
    ASSERT_EQ(s2.size(), 3);
    ASSERT_EQ(s2.at<std::string>(0), "hello");
    ASSERT_EQ(s2.at<std::string>(1), "world");
    ASSERT_EQ(s2.at<std::string>(2), "test");
    ASSERT_EQ(s2.data_type(), STRING_T);
    ASSERT_EQ(s2.byte_size(), s1.byte_size());
    ASSERT_EQ(s2.cap(), s1.cap());
    ASSERT_EQ(s2.alignment.uint64(), s1.alignment.uint64());
}

/// @brief it should preserve alignment when moving a series.
TEST(TestSeries, testMovePreservesAlignment) {
    Series s1{UINT32_T, 3};
    s1.write(1);
    s1.write(2);
    s1.write(3);
    s1.alignment = Alignment(5, 10);

    Series s2 = std::move(s1);
    ASSERT_EQ(s2.size(), 3);
    ASSERT_EQ(s2.at<std::uint32_t>(0), 1);
    ASSERT_EQ(s2.at<std::uint32_t>(1), 2);
    ASSERT_EQ(s2.at<std::uint32_t>(2), 3);
    ASSERT_EQ(s2.data_type(), UINT32_T);
    ASSERT_EQ(s2.alignment.uint64(), Alignment(5, 10).uint64());
}

/// @brief it should carry the byte capacity of a variable series in a move, so a string
/// write grows the buffer it holds.
TEST(TestSeries, testMoveVariableByteCap) {
    Series s1{STRING_T, 64};
    const Series s2 = std::move(s1);
    ASSERT_EQ(s2.byte_cap(), 64);
    Series s3{STRING_T, 64};
    s3 = Series{STRING_T, 8};
    ASSERT_EQ(s3.byte_cap(), 8);
    ASSERT_EQ(s3.write(std::string(32, 'a')), 1);
    ASSERT_EQ(s3.strings(), std::vector<std::string>{std::string(32, 'a')});
}

/// @brief it should generate evenly spaced timestamps.
TEST(TestSeriesLinspace, BasicEvenSpacing) {
    const auto start = Timestamp(100);
    const auto end = Timestamp(500);
    constexpr size_t count = 5;
    const auto s = Series::linspace(start, end, count);
    ASSERT_EQ(s.data_type(), TIMESTAMP_T);
    ASSERT_EQ(s.size(), count);
    const auto values = s.values<uint64_t>();
    ASSERT_EQ(values[0], 100);
    ASSERT_EQ(values[1], 180);
    ASSERT_EQ(values[2], 260);
    ASSERT_EQ(values[3], 340);
    ASSERT_EQ(values[4], 420);
}

/// @brief it should generate a single point linspace series.
TEST(TestSeriesLinspace, SinglePoint) {
    const auto start = Timestamp(100);
    const auto end = Timestamp(500);
    const auto s = Series::linspace(start, end, 1);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.at<uint64_t>(0), 100); // Should be starting value
}

/// @brief it should generate linspace with large timestamps.
TEST(TestSeriesLinspace, LargeTimestamps) {
    const auto start = Timestamp(1000000000000ULL);
    const auto end = Timestamp(1000000001000ULL);
    constexpr size_t count = 3;
    const auto s = Series::linspace(start, end, count);
    const auto values = s.values<uint64_t>();
    ASSERT_EQ(values[0], 1000000000000ULL);
    ASSERT_EQ(values[1], 1000000000333ULL);
    ASSERT_EQ(values[2], 1000000000666ULL);
}

/// @brief it should generate constant values when start equals end.
TEST(TestSeriesLinspace, EqualStartEnd) {
    const auto timestamp = Timestamp(100);
    const auto s = Series::linspace(timestamp, timestamp, 5);
    const auto values = s.values<uint64_t>();
    for (size_t i = 0; i < 5; i++)
        ASSERT_EQ(values[i], 100);
}

/// @brief it should keep the spacing of count samples when the capacity holds fewer.
TEST(TestSeriesLinspace, CappedKeepsSpacing) {
    Series s(TIMESTAMP_T, 2);
    ASSERT_EQ(s.write_linspace(Timestamp(0), Timestamp(100), 4), 2);
    ASSERT_EQ(s.values<int64_t>(), (std::vector<int64_t>{0, 25}));
}

/// @brief it should write the start when an inclusive linspace has room for one.
TEST(TestSeriesLinspace, InclusiveCappedToOne) {
    Series s(TIMESTAMP_T, 1);
    ASSERT_EQ(s.write_linspace(Timestamp(10), Timestamp(100), 3, true), 1);
    ASSERT_EQ(s.at<int64_t>(0), 10);
}

/// @brief it should generate an empty series with zero count.
TEST(TestSeriesLinspace, ZeroCount) {
    const auto start = Timestamp(100);
    const auto end = Timestamp(500);
    const auto s = Series::linspace(start, end, 0);
    ASSERT_EQ(s.data_type(), TIMESTAMP_T);
    ASSERT_EQ(s.size(), 0);
    ASSERT_EQ(s.byte_size(), 0);
}

const std::vector<uint8_t> UINT8_DATA = {1, 2, 3, 4, 5};
const std::vector<uint16_t> UINT16_DATA = {1, 2, 3, 4, 5};
const std::vector<uint32_t> UINT32_DATA = {1, 2, 3, 4, 5};
const std::vector<uint64_t> UINT64_DATA = {1, 2, 3, 4, 5};
const std::vector<int8_t> INT8_DATA = {1, 2, 3, 4, 5};
const std::vector<int16_t> INT16_DATA = {1, 2, 3, 4, 5};
const std::vector<int32_t> INT32_DATA = {1, 2, 3, 4, 5};
const std::vector<int64_t> INT64_DATA = {1, 2, 3, 4, 5};
const std::vector<float> FLOAT32_DATA = {1.0f, 2.0f, 3.0f, 4.0f, 5.0f};
const std::vector<double> FLOAT64_DATA = {1.0, 2.0, 3.0, 4.0, 5.0};

#define TEST_ALL_CASTS_FROM_SOURCE(SOURCE_TYPE, SOURCE_DATA)                           \
    ASSERT_EQ(                                                                         \
        Series::cast(UINT8_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())              \
            .values<uint8_t>(),                                                        \
        UINT8_DATA                                                                     \
    );                                                                                 \
    ASSERT_EQ(                                                                         \
        Series::cast(UINT16_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())             \
            .values<uint16_t>(),                                                       \
        UINT16_DATA                                                                    \
    );                                                                                 \
    ASSERT_EQ(                                                                         \
        Series::cast(UINT32_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())             \
            .values<uint32_t>(),                                                       \
        UINT32_DATA                                                                    \
    );                                                                                 \
    ASSERT_EQ(                                                                         \
        Series::cast(UINT64_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())             \
            .values<uint64_t>(),                                                       \
        UINT64_DATA                                                                    \
    );                                                                                 \
    ASSERT_EQ(                                                                         \
        Series::cast(INT8_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())               \
            .values<int8_t>(),                                                         \
        INT8_DATA                                                                      \
    );                                                                                 \
    ASSERT_EQ(                                                                         \
        Series::cast(INT16_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())              \
            .values<int16_t>(),                                                        \
        INT16_DATA                                                                     \
    );                                                                                 \
    ASSERT_EQ(                                                                         \
        Series::cast(INT32_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())              \
            .values<int32_t>(),                                                        \
        INT32_DATA                                                                     \
    );                                                                                 \
    ASSERT_EQ(                                                                         \
        Series::cast(INT64_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())              \
            .values<int64_t>(),                                                        \
        INT64_DATA                                                                     \
    );                                                                                 \
    ASSERT_EQ(                                                                         \
        Series::cast(FLOAT32_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())            \
            .values<float>(),                                                          \
        FLOAT32_DATA                                                                   \
    );                                                                                 \
    ASSERT_EQ(                                                                         \
        Series::cast(FLOAT64_T, (SOURCE_DATA).data(), (SOURCE_DATA).size())            \
            .values<double>(),                                                         \
        FLOAT64_DATA                                                                   \
    )

/// @brief it should cast series data between all numeric types.
TEST(TestSeries, testCast) {
    TEST_ALL_CASTS_FROM_SOURCE(uint8_t, UINT8_DATA);
    TEST_ALL_CASTS_FROM_SOURCE(uint16_t, UINT16_DATA);
    TEST_ALL_CASTS_FROM_SOURCE(uint32_t, UINT32_DATA);
    TEST_ALL_CASTS_FROM_SOURCE(uint64_t, UINT64_DATA);
    TEST_ALL_CASTS_FROM_SOURCE(int8_t, INT8_DATA);
    TEST_ALL_CASTS_FROM_SOURCE(int16_t, INT16_DATA);
    TEST_ALL_CASTS_FROM_SOURCE(int32_t, INT32_DATA);
    TEST_ALL_CASTS_FROM_SOURCE(int64_t, INT64_DATA);
    TEST_ALL_CASTS_FROM_SOURCE(float, FLOAT32_DATA);
    TEST_ALL_CASTS_FROM_SOURCE(double, FLOAT64_DATA);
}

#define TEST_CAST_FROM_VOID_POINTER(SOURCE_TYPE, SOURCE_DATA)                          \
    do {                                                                               \
        auto const_void_ptr = static_cast<const void *>((SOURCE_DATA).data());         \
        auto source_type = DataType::infer<SOURCE_TYPE>();                             \
        ASSERT_EQ(                                                                     \
            Series::cast(UINT8_T, const_void_ptr, (SOURCE_DATA).size(), source_type)   \
                .values<uint8_t>(),                                                    \
            UINT8_DATA                                                                 \
        );                                                                             \
        ASSERT_EQ(                                                                     \
            Series::cast(UINT16_T, const_void_ptr, (SOURCE_DATA).size(), source_type)  \
                .values<uint16_t>(),                                                   \
            UINT16_DATA                                                                \
        );                                                                             \
        ASSERT_EQ(                                                                     \
            Series::cast(UINT32_T, const_void_ptr, (SOURCE_DATA).size(), source_type)  \
                .values<uint32_t>(),                                                   \
            UINT32_DATA                                                                \
        );                                                                             \
        ASSERT_EQ(                                                                     \
            Series::cast(UINT64_T, const_void_ptr, (SOURCE_DATA).size(), source_type)  \
                .values<uint64_t>(),                                                   \
            UINT64_DATA                                                                \
        );                                                                             \
        ASSERT_EQ(                                                                     \
            Series::cast(INT8_T, const_void_ptr, (SOURCE_DATA).size(), source_type)    \
                .values<int8_t>(),                                                     \
            INT8_DATA                                                                  \
        );                                                                             \
        ASSERT_EQ(                                                                     \
            Series::cast(INT16_T, const_void_ptr, (SOURCE_DATA).size(), source_type)   \
                .values<int16_t>(),                                                    \
            INT16_DATA                                                                 \
        );                                                                             \
        ASSERT_EQ(                                                                     \
            Series::cast(INT32_T, const_void_ptr, (SOURCE_DATA).size(), source_type)   \
                .values<int32_t>(),                                                    \
            INT32_DATA                                                                 \
        );                                                                             \
        ASSERT_EQ(                                                                     \
            Series::cast(INT64_T, const_void_ptr, (SOURCE_DATA).size(), source_type)   \
                .values<int64_t>(),                                                    \
            INT64_DATA                                                                 \
        );                                                                             \
        ASSERT_EQ(                                                                     \
            Series::cast(FLOAT32_T, const_void_ptr, (SOURCE_DATA).size(), source_type) \
                .values<float>(),                                                      \
            FLOAT32_DATA                                                               \
        );                                                                             \
        ASSERT_EQ(                                                                     \
            Series::cast(FLOAT64_T, const_void_ptr, (SOURCE_DATA).size(), source_type) \
                .values<double>(),                                                     \
            FLOAT64_DATA                                                               \
        );                                                                             \
    } while (0)

/// @brief it should cast series data from void pointer with source type.
TEST(TestSeries, testCastVoidPointer) {
    TEST_CAST_FROM_VOID_POINTER(uint8_t, UINT8_DATA);
    TEST_CAST_FROM_VOID_POINTER(uint16_t, UINT16_DATA);
    TEST_CAST_FROM_VOID_POINTER(uint32_t, UINT32_DATA);
    TEST_CAST_FROM_VOID_POINTER(uint64_t, UINT64_DATA);
    TEST_CAST_FROM_VOID_POINTER(int8_t, INT8_DATA);
    TEST_CAST_FROM_VOID_POINTER(int16_t, INT16_DATA);
    TEST_CAST_FROM_VOID_POINTER(int32_t, INT32_DATA);
    TEST_CAST_FROM_VOID_POINTER(int64_t, INT64_DATA);
    TEST_CAST_FROM_VOID_POINTER(float, FLOAT32_DATA);
    TEST_CAST_FROM_VOID_POINTER(double, FLOAT64_DATA);
}

/// @brief it should add a scalar value inplace to all series elements.
TEST(TestSeriesInplace, testAddInplace) {
    std::vector int_data = {1, 2, 3, 4, 5};
    Series int_series(int_data);
    int_series.add_inplace(2);
    auto int_result = int_series.values<int32_t>();
    std::vector<int32_t> expected_int = {3, 4, 5, 6, 7};
    ASSERT_EQ(int_result, expected_int);

    std::vector float_data = {1.5f, 2.5f, 3.5f, 4.5f, 5.5f};
    Series float_series(float_data);
    float_series.add_inplace(1.5f);
    auto float_result = float_series.values<float>();
    std::vector<float> expected_float = {3.0f, 4.0f, 5.0f, 6.0f, 7.0f};
    ASSERT_EQ(float_result, expected_float);
}

/// @brief it should subtract a scalar value inplace from all series elements.
TEST(TestSeriesInplace, testSubInplace) {
    std::vector int_data = {5, 6, 7, 8, 9};
    Series int_series(int_data);
    int_series.sub_inplace(2);
    auto int_result = int_series.values<int32_t>();
    std::vector<int32_t> expected_int = {3, 4, 5, 6, 7};
    ASSERT_EQ(int_result, expected_int);

    std::vector float_data = {3.5f, 4.5f, 5.5f, 6.5f, 7.5f};
    Series float_series(float_data);
    float_series.sub_inplace(1.5f);
    auto float_result = float_series.values<float>();
    std::vector<float> expected_float = {2.0f, 3.0f, 4.0f, 5.0f, 6.0f};
    ASSERT_EQ(float_result, expected_float);
}

/// @brief it should multiply a scalar value inplace to all series elements.
TEST(TestSeriesInplace, testMultiplyInplace) {
    std::vector int_data = {1, 2, 3, 4, 5};
    Series int_series(int_data);
    int_series.multiply_inplace(2);
    auto int_result = int_series.values<int32_t>();
    std::vector expected_int = {2, 4, 6, 8, 10};
    ASSERT_EQ(int_result, expected_int);

    std::vector float_data = {1.5f, 2.5f, 3.5f, 4.5f, 5.5f};
    Series float_series(float_data);
    float_series.multiply_inplace(2.0f);
    auto float_result = float_series.values<float>();
    std::vector expected_float = {3.0f, 5.0f, 7.0f, 9.0f, 11.0f};
    ASSERT_EQ(float_result, expected_float);
}

/// @brief it should divide all series elements inplace by a scalar value.
TEST(TestSeriesInplace, testDivideInplace) {
    std::vector int_data = {2, 4, 6, 8, 10};
    Series int_series(int_data);
    int_series.divide_inplace(2);
    auto int_result = int_series.values<int32_t>();
    std::vector expected_int = {1, 2, 3, 4, 5};
    ASSERT_EQ(int_result, expected_int);

    std::vector float_data = {3.0f, 5.0f, 7.0f, 9.0f, 11.0f};
    Series float_series(float_data);
    float_series.divide_inplace(2.0f);
    auto float_result = float_series.values<float>();
    std::vector<float> expected_float = {1.5f, 2.5f, 3.5f, 4.5f, 5.5f};
    ASSERT_EQ(float_result, expected_float);

    Series zero_test(std::vector{1, 2, 3});
    ASSERT_THROW(zero_test.divide_inplace(0), std::runtime_error);
}

/// @brief it should replace each element with the result of the function.
TEST(TestSeriesInplace, testMapInplace) {
    Series float_series(std::vector{1.0, 2.0, 3.0});
    float_series.map_inplace([](const double v) { return v * v; });
    ASSERT_EQ(float_series.values<double>(), (std::vector{1.0, 4.0, 9.0}));

    Series int_series(std::vector<int32_t>{1, 2, 3});
    int_series.map_inplace([](const double v) { return v / 2; });
    ASSERT_EQ(int_series.values<int32_t>(), (std::vector<int32_t>{0, 1, 1}));
}

/// @brief it should leave a shallow copy of the series unchanged.
TEST(TestSeriesInplace, testMapInplaceSharedBuffer) {
    Series series(std::vector{1.0, 2.0});
    const auto copy = series.shallow_copy();
    series.map_inplace([](const double v) { return v + 1; });
    ASSERT_EQ(series.values<double>(), (std::vector{2.0, 3.0}));
    ASSERT_EQ(copy.values<double>(), (std::vector{1.0, 2.0}));
}

/// @brief it should give the samples to change in place, and leave a shallow copy of
/// the series unchanged.
TEST(TestSeriesInplace, testSamplesInplace) {
    const Series series(std::vector{1.0, 2.0});
    const auto copy = series.shallow_copy();
    const auto samples = series.samples_inplace<double>();
    ASSERT_EQ(samples.size(), 2);
    samples[1] = 5;
    ASSERT_EQ(series.values<double>(), (std::vector{1.0, 5.0}));
    ASSERT_EQ(copy.values<double>(), (std::vector{1.0, 2.0}));
}

/// @brief it should throw when the samples of the series are of another type.
TEST(TestSeriesInplace, testSamplesInplaceOfAnotherType) {
    const Series series(std::vector<float>{1, 2});
    ASSERT_THROW((void) series.samples_inplace<double>(), std::runtime_error);
}

/// @brief it should throw when the series is not numeric.
TEST(TestSeriesInplace, testMapInplaceNonNumeric) {
    const Series series(std::vector<std::string>{"a", "b"});
    ASSERT_THROW(
        series.map_inplace([](const double v) { return v; }),
        std::runtime_error
    );
}

/// @brief it should perform inplace operations on different numeric types.
TEST(TestSeriesInplace, testMultipleTypes) {
    std::vector<uint8_t> uint8_data = {1, 2, 3, 4, 5};
    Series uint8_series(uint8_data);
    uint8_series.add_inplace(1);
    uint8_series.multiply_inplace(2);
    uint8_series.sub_inplace(2);
    uint8_series.divide_inplace(2);
    auto uint8_result = uint8_series.values<uint8_t>();
    std::vector<uint8_t> expected_uint8 = {1, 2, 3, 4, 5};
    ASSERT_EQ(uint8_result, expected_uint8);

    std::vector double_data = {1.0, 2.0, 3.0, 4.0, 5.0};
    Series double_series(double_data);
    double_series.add_inplace(1.0);
    double_series.multiply_inplace(2.0);
    double_series.sub_inplace(2.0);
    double_series.divide_inplace(2.0);
    auto double_result = double_series.values<double>();
    std::vector expected_double = {1.0, 2.0, 3.0, 4.0, 5.0};
    ASSERT_EQ(double_result, expected_double);
}

/// @brief it should construct a series from a vector of json::json values.
TEST(TestSeries, testJSONVectorConstruction) {
    std::vector<json::json> simple_values = {
        json::json{{"key1", "value1"}},
        json::json{{"key2", "value2"}}
    };
    Series s1(simple_values);
    ASSERT_EQ(s1.data_type(), JSON_T);
    ASSERT_EQ(s1.size(), 2);
    auto strings1 = s1.strings();
    ASSERT_EQ(strings1[0], R"({"key1":"value1"})");
    ASSERT_EQ(strings1[1], R"({"key2":"value2"})");

    // Test with mixed JSON types including nulls and booleans
    std::vector<json::json> complex_values = {
        json::json{{"string", "hello"}},
        json::json{{"number", 42}},
        json::json{{"null_value", nullptr}},
        json::json{{"bool_value", true}},
        json::json::array({1, 2, 3}),
        json::json{{"nested", {{"a", 1}, {"b", 2}, {"c", false}, {"d", nullptr}}}}
    };
    Series s2(complex_values);
    ASSERT_EQ(s2.data_type(), JSON_T);
    ASSERT_EQ(s2.size(), 6);
    auto strings2 = s2.strings();
    ASSERT_EQ(strings2[0], R"({"string":"hello"})");
    ASSERT_EQ(strings2[1], R"({"number":42})");
    ASSERT_EQ(strings2[2], R"({"null_value":null})");
    ASSERT_EQ(strings2[3], R"({"bool_value":true})");
    ASSERT_EQ(strings2[4], R"([1,2,3])");
    ASSERT_EQ(strings2[5], R"({"nested":{"a":1,"b":2,"c":false,"d":null}})");

    // Test with empty vector
    std::vector<json::json> empty_values;
    Series s3(empty_values);
    ASSERT_EQ(s3.data_type(), JSON_T);
    ASSERT_EQ(s3.size(), 0);
    ASSERT_EQ(s3.byte_size(), 0);
}

/// @brief it should retrieve json::json values from a series.
TEST(TestSeries, testJSONValuesBasic) {
    std::vector<json::json> input_values = {
        json::json{{"key1", "value1"}},
        json::json{{"key2", 42}},
        json::json{{"null_field", nullptr}},
        json::json{{"bool_true", true}},
        json::json{{"bool_false", false}},
        json::json::array({1, 2, nullptr, true, false}),
        json::json{{"nested", {{"a", 1}, {"b", "test"}, {"c", nullptr}, {"d", true}}}}
    };

    const Series s(input_values);
    const auto output_values = s.json_values();

    ASSERT_EQ(output_values.size(), input_values.size());
    for (size_t i = 0; i < input_values.size(); i++)
        ASSERT_EQ(output_values[i], input_values[i]);
}

/// @brief it should return empty vector for empty json::json series.
TEST(TestSeries, testJSONValuesEmpty) {
    const Series empty_series(std::vector<json::json>{});
    auto empty_values = empty_series.json_values();
    ASSERT_TRUE(empty_values.empty());
}

/// @brief it should throw error when getting json::json values from non-json::json
/// series.
TEST(TestSeries, testJSONValuesErrorOnNonJSON) {
    const Series non_json_series(std::vector<int>{1, 2, 3});
    ASSERT_THROW((void) non_json_series.json_values(), std::runtime_error);
}

/// @brief it should fill series from binary reader with fixed size data.
TEST(TestSeries, testFillFromFixedSize) {
    std::vector<uint32_t> source_data = {1, 2, 3, 4, 5};
    std::vector<uint8_t> binary_data;
    binary::Writer writer(binary_data, source_data.size() * sizeof(uint32_t));
    writer.write(source_data.data(), source_data.size() * sizeof(uint32_t));

    Series series(UINT32_T, 10);
    binary::Reader reader(binary_data);

    size_t bytes_read = series.fill_from(reader);

    ASSERT_EQ(bytes_read, source_data.size() * sizeof(uint32_t));
    ASSERT_EQ(series.size(), source_data.size());
    auto values = series.values<uint32_t>();
    ASSERT_EQ(values, source_data);
}

/// @brief it should fill series from binary reader with string data.
TEST(TestSeries, testFillFromString) {
    std::vector<std::string> source_strings = {"hello", "world", "test"};
    std::vector<uint8_t> binary_data;
    size_t total_size = 0;
    for (const auto &str: source_strings)
        total_size += str.size() + 4;

    binary::Writer writer(binary_data, total_size);
    for (const auto &str: source_strings) {
        auto len = static_cast<uint32_t>(str.size());
        writer.write(&len, sizeof(len));
        writer.write(str.data(), str.size());
    }

    Series series(STRING_T, total_size);
    binary::Reader reader(binary_data);

    size_t bytes_read = series.fill_from(reader);

    ASSERT_EQ(bytes_read, total_size);
    ASSERT_EQ(series.size(), source_strings.size());
    auto values = series.strings();
    ASSERT_EQ(values, source_strings);
}

/// @brief it should build a fixed series from the bytes of its samples.
TEST(SeriesFromBytes, Fixed) {
    const std::vector<float> values = {1.5f, -2};
    const auto *bytes = reinterpret_cast<const std::uint8_t *>(values.data());
    const auto n = Series::byte_count(FLOAT32_T, values.size());
    ASSERT_EQ(n, 8);
    const auto s = Series::from_bytes(FLOAT32_T, values.size(), {bytes, n});
    ASSERT_EQ(s.data_type(), FLOAT32_T);
    ASSERT_EQ(s.values<float>(), values);
}

/// @brief it should build a variable series from its length-prefixed samples.
TEST(SeriesFromBytes, Variable) {
    const std::vector<std::uint8_t> bytes = {2, 0, 0, 0, 'h', 'i', 1, 0, 0, 0, 'x'};
    ASSERT_EQ(Series::byte_count(STRING_T, bytes.size()), bytes.size());
    const auto s = Series::from_bytes(STRING_T, bytes.size(), bytes);
    ASSERT_EQ(s.strings(), (std::vector<std::string>{"hi", "x"}));
}

/// @brief it should keep only the samples before one whose length passes the end.
TEST(SeriesFromBytes, VariableKeepsWholeSamples) {
    const std::vector<std::uint8_t> bytes = {2, 0, 0, 0, 'h', 'i', 9, 0, 0, 0, 'x'};
    const auto s = Series::from_bytes(STRING_T, bytes.size(), bytes);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.byte_size(), 6);
    ASSERT_EQ(s.strings(), std::vector<std::string>{"hi"});
    std::vector<std::string_view> views;
    s.view_samples(views);
    ASSERT_EQ(views, std::vector<std::string_view>{"hi"});
    ASSERT_EQ(s.at<std::string>(0), "hi");
}

/// @brief it should keep only the samples of a message before one whose length passes
/// the end.
TEST(SeriesFromProto, VariableKeepsWholeSamples) {
    auto pb = Series(std::vector<std::string>{"hi", "x"}).to_proto();
    (*pb.mutable_data())[6] = 9;
    const auto s = ASSERT_NIL_P(Series::from_proto(pb));
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.byte_size(), 6);
    ASSERT_EQ(s.strings(), std::vector<std::string>{"hi"});
}

/// @brief it should build a boolean series from samples packed one to a bit, lowest bit
/// first.
TEST(SeriesFromBytes, PackedBoolean) {
    const std::vector<std::uint8_t> bytes = {0b0000'0101, 0b0000'0010};
    ASSERT_EQ(Series::byte_count(BOOLEAN_T, 10), 2);
    const auto s = Series::from_bytes(BOOLEAN_T, 10, bytes);
    ASSERT_EQ(
        s.values<std::uint8_t>(),
        (std::vector<std::uint8_t>{1, 0, 1, 0, 0, 0, 0, 0, 0, 1})
    );
}

/// @brief it should fill series partially when capacity is less than data.
TEST(TestSeries, testFillFromPartial) {
    std::vector<uint16_t> source_data = {1, 2, 3, 4, 5};
    std::vector<uint8_t> binary_data;
    binary::Writer writer(binary_data, source_data.size() * sizeof(uint16_t));
    writer.write(source_data.data(), source_data.size() * sizeof(uint16_t));

    Series series(UINT16_T, 3); // Only space for 3 elements
    binary::Reader reader(binary_data);

    size_t bytes_read = series.fill_from(reader);

    ASSERT_EQ(bytes_read, 3 * sizeof(uint16_t));
    ASSERT_EQ(series.size(), 3);
    auto values = series.values<uint16_t>();
    ASSERT_EQ(values.size(), 3);
    for (size_t i = 0; i < 3; i++)
        ASSERT_EQ(values[i], source_data[i]);
}

/// @brief it should handle empty binary reader for fill_from.
TEST(TestSeries, testFillFromEmpty) {
    std::vector<uint8_t> empty_data;
    binary::Reader reader(empty_data);

    Series series(UINT32_T, 5);
    size_t bytes_read = series.fill_from(reader);

    ASSERT_EQ(bytes_read, 0);
    ASSERT_EQ(series.size(), 0);
}

/// @brief it should not read past the capacity when filling a partly full series.
TEST(TestSeries, testFillFromStopsAtCapacity) {
    const std::vector<uint8_t> first_data = {1, 2};
    const std::vector<uint8_t> second_data = {3, 4, 5, 6};
    Series series(UINT8_T, 4);
    binary::Reader first(first_data);
    ASSERT_EQ(series.fill_from(first), 2);
    binary::Reader second(second_data);
    ASSERT_EQ(series.fill_from(second), 2);
    ASSERT_EQ(series.size(), 4);
    ASSERT_EQ(series.values<uint8_t>(), (std::vector<uint8_t>{1, 2, 3, 4}));
}

/// @brief it should fill series from multiple binary reader reads.
TEST(TestSeries, testFillFromMultipleReads) {
    std::vector source_data1 = {1.0f, 2.0f, 3.0f};
    std::vector source_data2 = {4.0f, 5.0f};

    std::vector<uint8_t> binary_data1, binary_data2;
    binary::Writer writer1(binary_data1, source_data1.size() * sizeof(float));
    binary::Writer writer2(binary_data2, source_data2.size() * sizeof(float));

    writer1.write(source_data1.data(), source_data1.size() * sizeof(float));
    writer2.write(source_data2.data(), source_data2.size() * sizeof(float));

    Series series(FLOAT32_T, 5);

    binary::Reader reader1(binary_data1);
    size_t bytes_read1 = series.fill_from(reader1);
    ASSERT_EQ(bytes_read1, source_data1.size() * sizeof(float));
    ASSERT_EQ(series.size(), source_data1.size());

    binary::Reader reader2(binary_data2);
    size_t bytes_read2 = series.fill_from(reader2);
    ASSERT_EQ(bytes_read2, source_data2.size() * sizeof(float));
    ASSERT_EQ(series.size(), source_data1.size() + source_data2.size());

    auto values = series.values<float>();
    std::vector<float> expected;
    expected.insert(expected.end(), source_data1.begin(), source_data1.end());
    expected.insert(expected.end(), source_data2.begin(), source_data2.end());
    ASSERT_EQ(values, expected);
}

TEST(TestSeries, testResizeGrow) {
    Series s(FLOAT32_T, 10);
    s.write(1.0f);
    s.write(2.0f);
    ASSERT_EQ(s.size(), 2);

    s.resize(5);
    ASSERT_EQ(s.size(), 5);
    ASSERT_EQ(s.cap(), 10);
    ASSERT_EQ(s.at<float>(0), 1.0f);
    ASSERT_EQ(s.at<float>(1), 2.0f);
}

TEST(TestSeries, testResizeShrink) {
    Series s(INT32_T, 10);
    for (int i = 0; i < 5; i++) {
        s.write(i);
    }
    ASSERT_EQ(s.size(), 5);

    s.resize(2);
    ASSERT_EQ(s.size(), 2);
    ASSERT_EQ(s.cap(), 10);
    ASSERT_EQ(s.at<int32_t>(0), 0);
    ASSERT_EQ(s.at<int32_t>(1), 1);
}

TEST(TestSeries, testResizeNoOp) {
    Series s(UINT64_T, 10);
    for (int i = 0; i < 5; i++) {
        s.write(static_cast<uint64_t>(i));
    }

    s.resize(5);
    ASSERT_EQ(s.size(), 5);
    ASSERT_EQ(s.cap(), 10);
}

TEST(TestSeries, testResizeExceedsCapacity) {
    Series s(FLOAT64_T, 5);
    s.write(1.0);
    s.write(2.0);
    ASSERT_EQ(s.size(), 2);
    ASSERT_EQ(s.cap(), 5);

    s.resize(10);
    ASSERT_EQ(s.size(), 10);
    ASSERT_EQ(s.cap(), 10);
    ASSERT_EQ(s.at<double>(0), 1.0);
    ASSERT_EQ(s.at<double>(1), 2.0);
}

TEST(TestSeries, testResizeVariableType) {
    Series s(std::vector<std::string>{"hello", "world"});

    ASSERT_THROW(s.resize(1), std::runtime_error);
}

TEST(TestSeries, testResizeToZero) {
    Series s(INT16_T, 10);
    s.write(static_cast<int16_t>(1));
    s.write(static_cast<int16_t>(2));

    s.resize(0);
    ASSERT_EQ(s.size(), 0);
    ASSERT_TRUE(s.empty());
}

/// @brief it should correctly set a SampleValue at an index for numeric types
TEST(TestSeries, testSetSampleValueF32) {
    Series s(FLOAT32_T, 5);
    s.write(1.0f);
    s.write(2.0f);
    s.write(3.0f);
    s.write(4.0f);
    s.write(5.0f);

    // Test setting with different numeric types in SampleValue
    SampleValue val_double = 42.5f;
    s.set(0, val_double);
    ASSERT_EQ(s.at<float>(0), 42.5f);
}

/// @brief it should correctly set a SampleValue at a negative index
TEST(TestSeries, testSetSampleValueNegativeIndex) {
    Series s(INT32_T, 5);
    for (int i = 1; i <= 5; i++)
        s.write(i);

    SampleValue val = 999;
    s.set(-1, val);
    ASSERT_EQ(s.at<int32_t>(4), 999);

    s.set(-3, val);
    ASSERT_EQ(s.at<int32_t>(2), 999);
}

/// @brief it should correctly set a Timestamp SampleValue
TEST(TestSeries, testSetSampleValueTimestamp) {
    Series s(TIMESTAMP_T, 3);
    s.write(Timestamp(100));
    s.write(Timestamp(200));
    s.write(Timestamp(300));

    SampleValue val = Timestamp(9999);
    s.set(1, val);
    ASSERT_EQ(s.at<Timestamp>(1).nanoseconds(), 9999);
}

/// @brief it should throw an error when setting SampleValue on variable-size series
TEST(TestSeries, testSetSampleValueVariableError) {
    Series s(std::vector<std::string>{"hello", "world"});

    SampleValue val = std::string("test");
    ASSERT_THROW(s.set(0, val), std::runtime_error);
}

/// @brief it should throw an error when setting string SampleValue on non-string series
TEST(TestSeries, testSetSampleValueStringError) {
    Series s(INT32_T, 3);
    s.write(1);
    s.write(2);
    s.write(3);

    SampleValue val = std::string("test");
    ASSERT_THROW(s.set(0, val), std::runtime_error);
}

/// @brief it should throw an error when index is out of bounds
TEST(TestSeries, testSetSampleValueOutOfBounds) {
    Series s(UINT32_T, 3);
    s.write(1u);
    s.write(2u);
    s.write(3u);

    SampleValue val = 999u;
    ASSERT_THROW(s.set(5, val), std::runtime_error);
    ASSERT_THROW(s.set(-10, val), std::runtime_error);
}

/// @brief it should work with all numeric data types
TEST(TestSeries, testSetSampleValueAllNumericTypes) {
    // Test uint8_t
    Series s_uint8(UINT8_T, 3);
    for (uint8_t i = 1; i <= 3; i++)
        s_uint8.write(i);
    SampleValue val_uint8 = static_cast<uint8_t>(99);
    s_uint8.set(1, val_uint8);
    ASSERT_EQ(s_uint8.at<uint8_t>(1), 99);

    // Test int64_t
    Series s_int64(INT64_T, 3);
    for (int64_t i = 1; i <= 3; i++)
        s_int64.write(i);
    SampleValue val_int64 = static_cast<int64_t>(123456789);
    s_int64.set(2, val_int64);
    ASSERT_EQ(s_int64.at<int64_t>(2), 123456789);

    // Test float64
    Series s_float64(FLOAT64_T, 3);
    for (int i = 1; i <= 3; i++)
        s_float64.write(static_cast<double>(i));
    SampleValue val_float64 = 3.14159;
    s_float64.set(0, val_float64);
    ASSERT_DOUBLE_EQ(s_float64.at<double>(0), 3.14159);
}

/// @brief it should set a vector of samples starting at an index.
TEST(TestSeries, testSetVector) {
    Series s(std::vector<int32_t>{1, 2, 3, 4, 5});
    s.set(std::vector<int32_t>{8, 9}, 1);
    ASSERT_EQ(s.values<int32_t>(), (std::vector<int32_t>{1, 8, 9, 4, 5}));
}

/// @brief it should treat a negative index as an offset from the end of the series.
TEST(TestSeries, testSetVectorNegativeIndex) {
    Series s(std::vector<int32_t>{1, 2, 3, 4, 5});
    s.set(std::vector<int32_t>{8, 9}, -2);
    ASSERT_EQ(s.values<int32_t>(), (std::vector<int32_t>{1, 2, 3, 8, 9}));
}

/// @brief it should throw and leave the series unchanged when a vector write runs
/// past the last sample or starts before the first one.
TEST(TestSeries, testSetVectorOutOfBounds) {
    Series s(std::vector<int32_t>{1, 2, 3});
    const auto expect_throw = [&s](const int index, const std::string &message) {
        try {
            s.set(std::vector<int32_t>{8, 9}, index);
            FAIL() << "expected std::runtime_error for index " << index;
        } catch (const std::runtime_error &e) {
            ASSERT_EQ(std::string(e.what()), message);
        }
    };
    expect_throw(2, "index 2 out of bounds for series of size 3");
    expect_throw(-4, "index -4 out of bounds for series of size 3");
    ASSERT_EQ(s.values<int32_t>(), (std::vector<int32_t>{1, 2, 3}));
}

/// @brief Tests Series + Series addition operator.
TEST(SeriesOperators, AdditionSameLength) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto b = Series(std::vector<double>{4.0, 5.0, 6.0});
    auto result = a + b;
    ASSERT_EQ(result.size(), 3);
    ASSERT_EQ(result.data_type(), FLOAT64_T);
    ASSERT_DOUBLE_EQ(result.at<double>(0), 5.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 7.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 9.0);
}

/// @brief Tests Series - Series subtraction operator.
TEST(SeriesOperators, SubtractionSameLength) {
    auto a = Series(std::vector<double>{10.0, 20.0, 30.0});
    auto b = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto result = a - b;
    ASSERT_EQ(result.size(), 3);
    ASSERT_DOUBLE_EQ(result.at<double>(0), 9.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 18.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 27.0);
}

/// @brief Tests Series * Series multiplication operator.
TEST(SeriesOperators, MultiplicationSameLength) {
    auto a = Series(std::vector<double>{2.0, 3.0, 4.0});
    auto b = Series(std::vector<double>{5.0, 6.0, 7.0});
    auto result = a * b;
    ASSERT_EQ(result.size(), 3);
    ASSERT_DOUBLE_EQ(result.at<double>(0), 10.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 18.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 28.0);
}

/// @brief Tests Series / Series division operator.
TEST(SeriesOperators, DivisionSameLength) {
    auto a = Series(std::vector<double>{10.0, 20.0, 30.0});
    auto b = Series(std::vector<double>{2.0, 4.0, 5.0});
    auto result = a / b;
    ASSERT_EQ(result.size(), 3);
    ASSERT_DOUBLE_EQ(result.at<double>(0), 5.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 5.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 6.0);
}

/// @brief Tests that length mismatch throws for binary operations.
TEST(SeriesOperators, LengthMismatchThrows) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto b = Series(std::vector<double>{4.0, 5.0});
    ASSERT_THROW(a + b, std::runtime_error);
    ASSERT_THROW(a - b, std::runtime_error);
    ASSERT_THROW(a * b, std::runtime_error);
    ASSERT_THROW(a / b, std::runtime_error);
}

/// @brief Tests that type mismatch throws for binary operations.
TEST(SeriesOperators, TypeMismatchThrows) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto b = Series(std::vector<int32_t>{4, 5, 6});
    ASSERT_THROW(a + b, std::runtime_error);
    ASSERT_THROW(a - b, std::runtime_error);
    ASSERT_THROW(a * b, std::runtime_error);
    ASSERT_THROW(a / b, std::runtime_error);
}

/// @brief Tests Series + scalar operator.
TEST(SeriesOperators, ScalarAddition) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto result = a + 10.0;
    ASSERT_EQ(result.size(), 3);
    ASSERT_DOUBLE_EQ(result.at<double>(0), 11.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 12.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 13.0);
    // Original should be unchanged
    ASSERT_DOUBLE_EQ(a.at<double>(0), 1.0);
}

/// @brief Tests scalar + Series operator (commutative).
TEST(SeriesOperators, ScalarOnLeftAddition) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto result = 10.0 + a;
    ASSERT_DOUBLE_EQ(result.at<double>(0), 11.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 12.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 13.0);
}

/// @brief Tests Series - scalar operator.
TEST(SeriesOperators, ScalarSubtraction) {
    auto a = Series(std::vector<double>{10.0, 20.0, 30.0});
    auto result = a - 5.0;
    ASSERT_DOUBLE_EQ(result.at<double>(0), 5.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 15.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 25.0);
}

/// @brief Tests scalar - Series operator (non-commutative).
TEST(SeriesOperators, ScalarOnLeftSubtraction) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto result = 10.0 - a;
    ASSERT_DOUBLE_EQ(result.at<double>(0), 9.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 8.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 7.0);
}

/// @brief Tests Series * scalar operator.
TEST(SeriesOperators, ScalarMultiplication) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto result = a * 3.0;
    ASSERT_DOUBLE_EQ(result.at<double>(0), 3.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 6.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 9.0);
}

/// @brief Tests scalar * Series operator (commutative).
TEST(SeriesOperators, ScalarOnLeftMultiplication) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto result = 3.0 * a;
    ASSERT_DOUBLE_EQ(result.at<double>(0), 3.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 6.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 9.0);
}

/// @brief Tests Series / scalar operator.
TEST(SeriesOperators, ScalarDivision) {
    auto a = Series(std::vector<double>{10.0, 20.0, 30.0});
    auto result = a / 2.0;
    ASSERT_DOUBLE_EQ(result.at<double>(0), 5.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 10.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 15.0);
}

/// @brief Tests scalar / Series operator (non-commutative).
TEST(SeriesOperators, ScalarOnLeftDivision) {
    auto a = Series(std::vector<double>{1.0, 2.0, 4.0});
    auto result = 8.0 / a;
    ASSERT_DOUBLE_EQ(result.at<double>(0), 8.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 4.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 2.0);
}

/// @brief Tests division by zero throws.
TEST(SeriesOperators, DivisionByZeroThrows) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    ASSERT_THROW(a / 0.0, std::runtime_error);
}

/// @brief it should wrap a signed minimum divided by -1 to the minimum.
TEST(SeriesOperators, SignedMinDividedByNegativeOneWraps) {
    constexpr auto min = std::numeric_limits<int64_t>::min();
    auto a = Series(std::vector<int64_t>{min, 6});
    auto b = Series(std::vector<int64_t>{-1, -1});
    auto series = a / b;
    ASSERT_EQ(series.at<int64_t>(0), min);
    ASSERT_EQ(series.at<int64_t>(1), -6);
    ASSERT_EQ((a / int64_t{-1}).at<int64_t>(0), min);
    ASSERT_EQ((min / Series(std::vector<int64_t>{-1})).at<int64_t>(0), min);
}

/// @brief it should return zero for a signed minimum modulo -1.
TEST(SeriesOperators, SignedMinModuloNegativeOneIsZero) {
    constexpr auto min = std::numeric_limits<int32_t>::min();
    auto a = Series(std::vector<int32_t>{min, 7});
    auto b = Series(std::vector<int32_t>{-1, 3});
    auto series = a % b;
    ASSERT_EQ(series.at<int32_t>(0), 0);
    ASSERT_EQ(series.at<int32_t>(1), 1);
    ASSERT_EQ((a % int32_t{-1}).at<int32_t>(0), 0);
    ASSERT_EQ((min % Series(std::vector<int32_t>{-1})).at<int32_t>(0), 0);
}

/// @brief Tests > comparison operator.
TEST(SeriesOperators, GreaterThanReturnsBool) {
    auto a = Series(std::vector<double>{1.0, 5.0, 3.0});
    auto b = Series(std::vector<double>{2.0, 3.0, 3.0});
    auto result = a > b;
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.size(), 3);
    ASSERT_EQ(result.at<uint8_t>(0), 0); // 1.0 > 2.0 = false
    ASSERT_EQ(result.at<uint8_t>(1), 1); // 5.0 > 3.0 = true
    ASSERT_EQ(result.at<uint8_t>(2), 0); // 3.0 > 3.0 = false
}

/// @brief Tests < comparison operator.
TEST(SeriesOperators, LessThanReturnsBool) {
    auto a = Series(std::vector<double>{1.0, 5.0, 3.0});
    auto b = Series(std::vector<double>{2.0, 3.0, 3.0});
    auto result = a < b;
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 1); // 1.0 < 2.0 = true
    ASSERT_EQ(result.at<uint8_t>(1), 0); // 5.0 < 3.0 = false
    ASSERT_EQ(result.at<uint8_t>(2), 0); // 3.0 < 3.0 = false
}

/// @brief Tests >= comparison operator.
TEST(SeriesOperators, GreaterThanOrEqualReturnsBool) {
    auto a = Series(std::vector<double>{1.0, 5.0, 3.0});
    auto b = Series(std::vector<double>{2.0, 3.0, 3.0});
    auto result = a >= b;
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 0); // 1.0 >= 2.0 = false
    ASSERT_EQ(result.at<uint8_t>(1), 1); // 5.0 >= 3.0 = true
    ASSERT_EQ(result.at<uint8_t>(2), 1); // 3.0 >= 3.0 = true
}

/// @brief Tests <= comparison operator.
TEST(SeriesOperators, LessThanOrEqualReturnsBool) {
    auto a = Series(std::vector<double>{1.0, 5.0, 3.0});
    auto b = Series(std::vector<double>{2.0, 3.0, 3.0});
    auto result = a <= b;
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 1); // 1.0 <= 2.0 = true
    ASSERT_EQ(result.at<uint8_t>(1), 0); // 5.0 <= 3.0 = false
    ASSERT_EQ(result.at<uint8_t>(2), 1); // 3.0 <= 3.0 = true
}

/// @brief Tests == comparison operator.
TEST(SeriesOperators, EqualityReturnsBool) {
    auto a = Series(std::vector<double>{1.0, 3.0, 3.0});
    auto b = Series(std::vector<double>{2.0, 3.0, 4.0});
    auto result = a == b;
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 0); // 1.0 == 2.0 = false
    ASSERT_EQ(result.at<uint8_t>(1), 1); // 3.0 == 3.0 = true
    ASSERT_EQ(result.at<uint8_t>(2), 0); // 3.0 == 4.0 = false
}

/// @brief Tests != comparison operator.
TEST(SeriesOperators, InequalityReturnsBool) {
    auto a = Series(std::vector<double>{1.0, 3.0, 3.0});
    auto b = Series(std::vector<double>{2.0, 3.0, 4.0});
    auto result = a != b;
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 1); // 1.0 != 2.0 = true
    ASSERT_EQ(result.at<uint8_t>(1), 0); // 3.0 != 3.0 = false
    ASSERT_EQ(result.at<uint8_t>(2), 1); // 3.0 != 4.0 = true
}

/// @brief Tests comparison operators throw on length mismatch.
TEST(SeriesOperators, ComparisonLengthMismatchThrows) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto b = Series(std::vector<double>{4.0, 5.0});
    ASSERT_THROW((void) (a > b), std::runtime_error);
    ASSERT_THROW((void) (a < b), std::runtime_error);
    ASSERT_THROW((void) (a >= b), std::runtime_error);
    ASSERT_THROW((void) (a <= b), std::runtime_error);
    ASSERT_THROW((void) (a == b), std::runtime_error);
    ASSERT_THROW((void) (a != b), std::runtime_error);
}

/// @brief Tests operations with empty series.
TEST(SeriesOperators, EmptySeriesOperations) {
    auto a = Series(FLOAT64_T, 0);
    auto b = Series(FLOAT64_T, 0);
    auto result = a + b;
    ASSERT_EQ(result.size(), 0);
}

/// @brief Tests operations with single element series.
TEST(SeriesOperators, SingleElementOperations) {
    auto a = Series(std::vector<double>{5.0});
    auto b = Series(std::vector<double>{3.0});
    auto result = a + b;
    ASSERT_EQ(result.size(), 1);
    ASSERT_DOUBLE_EQ(result.at<double>(0), 8.0);
}

/// @brief Tests operations with int32_t type.
TEST(SeriesOperators, Int32Operations) {
    auto a = Series(std::vector<int32_t>{1, 2, 3});
    auto b = Series(std::vector<int32_t>{4, 5, 6});
    auto result = a + b;
    ASSERT_EQ(result.data_type(), INT32_T);
    ASSERT_EQ(result.at<int32_t>(0), 5);
    ASSERT_EQ(result.at<int32_t>(1), 7);
    ASSERT_EQ(result.at<int32_t>(2), 9);
}

/// @brief Tests operations with float32 type.
TEST(SeriesOperators, Float32Operations) {
    auto a = Series(std::vector<float>{1.0f, 2.0f, 3.0f});
    auto b = Series(std::vector<float>{4.0f, 5.0f, 6.0f});
    auto result = a + b;
    ASSERT_EQ(result.data_type(), FLOAT32_T);
    ASSERT_FLOAT_EQ(result.at<float>(0), 5.0f);
    ASSERT_FLOAT_EQ(result.at<float>(1), 7.0f);
    ASSERT_FLOAT_EQ(result.at<float>(2), 9.0f);
}

/// @brief Tests operations with uint8_t type.
TEST(SeriesOperators, Uint8Operations) {
    auto a = Series(std::vector<uint8_t>{10, 20, 30});
    auto b = Series(std::vector<uint8_t>{5, 10, 15});
    auto result = a + b;
    ASSERT_EQ(result.data_type(), UINT8_T);
    ASSERT_EQ(result.at<uint8_t>(0), 15);
    ASSERT_EQ(result.at<uint8_t>(1), 30);
    ASSERT_EQ(result.at<uint8_t>(2), 45);
}

/// @brief Tests operations with int64_t type.
TEST(SeriesOperators, Int64Operations) {
    auto a = Series(std::vector<int64_t>{100, 200, 300});
    auto b = Series(std::vector<int64_t>{10, 20, 30});
    auto result = a - b;
    ASSERT_EQ(result.data_type(), INT64_T);
    ASSERT_EQ(result.at<int64_t>(0), 90);
    ASSERT_EQ(result.at<int64_t>(1), 180);
    ASSERT_EQ(result.at<int64_t>(2), 270);
}

/// @brief Tests chained operations.
TEST(SeriesOperators, ChainedOperations) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto b = Series(std::vector<double>{2.0, 2.0, 2.0});
    // (a + b) * 3 - 1
    auto result = (a + b) * 3.0 - 1.0;
    ASSERT_DOUBLE_EQ(result.at<double>(0), 8.0); // (1+2)*3-1 = 8
    ASSERT_DOUBLE_EQ(result.at<double>(1), 11.0); // (2+2)*3-1 = 11
    ASSERT_DOUBLE_EQ(result.at<double>(2), 14.0); // (3+2)*3-1 = 14
}

/// @brief Tests that original series is not modified by operators.
TEST(SeriesOperators, OriginalUnmodified) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto b = Series(std::vector<double>{4.0, 5.0, 6.0});
    auto result = a + b;

    // Original series should be unchanged
    ASSERT_DOUBLE_EQ(a.at<double>(0), 1.0);
    ASSERT_DOUBLE_EQ(a.at<double>(1), 2.0);
    ASSERT_DOUBLE_EQ(a.at<double>(2), 3.0);
    ASSERT_DOUBLE_EQ(b.at<double>(0), 4.0);
    ASSERT_DOUBLE_EQ(b.at<double>(1), 5.0);
    ASSERT_DOUBLE_EQ(b.at<double>(2), 6.0);
}

/// @brief Tests unary negation operator with double.
TEST(SeriesOperators, UnaryNegateFloat64) {
    auto a = Series(std::vector<double>{1.0, -2.0, 3.0, 0.0});
    auto result = -a;
    ASSERT_EQ(result.data_type(), FLOAT64_T);
    ASSERT_EQ(result.size(), 4);
    ASSERT_DOUBLE_EQ(result.at<double>(0), -1.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 2.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), -3.0);
    ASSERT_DOUBLE_EQ(result.at<double>(3), 0.0);
    // Original should be unchanged
    ASSERT_DOUBLE_EQ(a.at<double>(0), 1.0);
}

/// @brief Tests unary negation operator with float.
TEST(SeriesOperators, UnaryNegateFloat32) {
    auto a = Series(std::vector<float>{1.5f, -2.5f, 3.5f});
    auto result = -a;
    ASSERT_EQ(result.data_type(), FLOAT32_T);
    ASSERT_FLOAT_EQ(result.at<float>(0), -1.5f);
    ASSERT_FLOAT_EQ(result.at<float>(1), 2.5f);
    ASSERT_FLOAT_EQ(result.at<float>(2), -3.5f);
}

/// @brief Tests unary negation operator with int32.
TEST(SeriesOperators, UnaryNegateInt32) {
    auto a = Series(std::vector<int32_t>{1, -2, 3, 0, -100});
    auto result = -a;
    ASSERT_EQ(result.data_type(), INT32_T);
    ASSERT_EQ(result.at<int32_t>(0), -1);
    ASSERT_EQ(result.at<int32_t>(1), 2);
    ASSERT_EQ(result.at<int32_t>(2), -3);
    ASSERT_EQ(result.at<int32_t>(3), 0);
    ASSERT_EQ(result.at<int32_t>(4), 100);
}

/// @brief Tests unary negation operator with int64.
TEST(SeriesOperators, UnaryNegateInt64) {
    auto a = Series(std::vector<int64_t>{1000000000LL, -2000000000LL});
    auto result = -a;
    ASSERT_EQ(result.data_type(), INT64_T);
    ASSERT_EQ(result.at<int64_t>(0), -1000000000LL);
    ASSERT_EQ(result.at<int64_t>(1), 2000000000LL);
}

/// @brief Tests unary negation operator with int16.
TEST(SeriesOperators, UnaryNegateInt16) {
    auto a = Series(std::vector<int16_t>{100, -200, 300});
    auto result = -a;
    ASSERT_EQ(result.data_type(), INT16_T);
    ASSERT_EQ(result.at<int16_t>(0), -100);
    ASSERT_EQ(result.at<int16_t>(1), 200);
    ASSERT_EQ(result.at<int16_t>(2), -300);
}

/// @brief Tests unary negation operator with int8.
TEST(SeriesOperators, UnaryNegateInt8) {
    auto a = Series(std::vector<int8_t>{10, -20, 30});
    auto result = -a;
    ASSERT_EQ(result.data_type(), INT8_T);
    ASSERT_EQ(result.at<int8_t>(0), -10);
    ASSERT_EQ(result.at<int8_t>(1), 20);
    ASSERT_EQ(result.at<int8_t>(2), -30);
}

/// @brief Tests unary negation with empty series.
TEST(SeriesOperators, UnaryNegateEmpty) {
    auto a = Series(FLOAT64_T, 0);
    auto result = -a;
    ASSERT_EQ(result.size(), 0);
    ASSERT_EQ(result.data_type(), FLOAT64_T);
}

/// @brief Tests unary negation with single element.
TEST(SeriesOperators, UnaryNegateSingleElement) {
    auto a = Series(std::vector<double>{5.0});
    auto result = -a;
    ASSERT_EQ(result.size(), 1);
    ASSERT_DOUBLE_EQ(result.at<double>(0), -5.0);
}

/// @brief Tests double negation returns original values.
TEST(SeriesOperators, DoubleNegation) {
    auto a = Series(std::vector<double>{1.0, -2.0, 3.0});
    auto result = -(-a);
    ASSERT_DOUBLE_EQ(result.at<double>(0), 1.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), -2.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 3.0);
}

/// @brief it should compute the operators on the samples of a timestamp series.
TEST(SeriesOperators, TimestampSeries) {
    const auto a = Series(std::vector<Timestamp>{Timestamp(10), Timestamp(20)});
    const auto b = Series(std::vector<Timestamp>{Timestamp(1), Timestamp(25)});
    EXPECT_EQ((a + int64_t{5}).values<int64_t>(), (std::vector<int64_t>{15, 25}));
    EXPECT_EQ((a - b).values<int64_t>(), (std::vector<int64_t>{9, -5}));
    EXPECT_EQ((int64_t{30} - a).values<int64_t>(), (std::vector<int64_t>{20, 10}));
    EXPECT_EQ((-a).values<int64_t>(), (std::vector<int64_t>{-10, -20}));
    EXPECT_EQ((a > b).values<uint8_t>(), (std::vector<uint8_t>{1, 0}));
    EXPECT_EQ((a > int64_t{15}).values<uint8_t>(), (std::vector<uint8_t>{0, 1}));
    auto c = a.deep_copy();
    c.multiply_inplace(int64_t{2});
    EXPECT_EQ(c.values<int64_t>(), (std::vector<int64_t>{20, 40}));
}

/// @brief Tests logical NOT with uint8 (0 -> 1, non-zero -> 0).
TEST(SeriesOperators, LogicalNotUint8) {
    auto a = Series(std::vector<uint8_t>{0, 1, 255, 0, 42});
    auto result = a.logical_not();
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 1); // 0 -> 1
    ASSERT_EQ(result.at<uint8_t>(1), 0); // 1 -> 0
    ASSERT_EQ(result.at<uint8_t>(2), 0); // 255 -> 0
    ASSERT_EQ(result.at<uint8_t>(3), 1); // 0 -> 1
    ASSERT_EQ(result.at<uint8_t>(4), 0); // 42 -> 0
}

/// @brief Tests logical NOT with int32.
TEST(SeriesOperators, LogicalNotInt32) {
    auto a = Series(std::vector<int32_t>{0, 1, -1, 100, 0});
    auto result = a.logical_not();
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 1); // 0 -> 1
    ASSERT_EQ(result.at<uint8_t>(1), 0); // 1 -> 0
    ASSERT_EQ(result.at<uint8_t>(2), 0); // -1 -> 0
    ASSERT_EQ(result.at<uint8_t>(3), 0); // 100 -> 0
    ASSERT_EQ(result.at<uint8_t>(4), 1); // 0 -> 1
}

/// @brief Tests logical NOT with float64.
TEST(SeriesOperators, LogicalNotFloat64) {
    auto a = Series(std::vector<double>{0.0, 1.0, -1.0, 0.5, 0.0});
    auto result = a.logical_not();
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 1); // 0.0 -> 1
    ASSERT_EQ(result.at<uint8_t>(1), 0); // 1.0 -> 0
    ASSERT_EQ(result.at<uint8_t>(2), 0); // -1.0 -> 0
    ASSERT_EQ(result.at<uint8_t>(3), 0); // 0.5 -> 0
    ASSERT_EQ(result.at<uint8_t>(4), 1); // 0.0 -> 1
}

/// @brief Tests double logical NOT preserves truthiness.
TEST(SeriesOperators, DoubleLogicalNot) {
    auto a = Series(std::vector<uint8_t>{0, 1, 0, 255});
    auto result = a.logical_not().logical_not();
    // Double NOT should give 0 for false, 1 for true (normalized)
    ASSERT_EQ(result.at<uint8_t>(0), 0); // 0 -> 1 -> 0
    ASSERT_EQ(result.at<uint8_t>(1), 1); // 1 -> 0 -> 1
    ASSERT_EQ(result.at<uint8_t>(2), 0); // 0 -> 1 -> 0
    ASSERT_EQ(result.at<uint8_t>(3), 1); // 255 -> 0 -> 1
}

/// @brief Tests logical AND on equal length boolean series.
TEST(SeriesOperators, LogicalAndEqualLength) {
    auto a = Series(std::vector<uint8_t>{1, 1, 0, 0}, BOOLEAN_T);
    auto b = Series(std::vector<uint8_t>{1, 0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_and(b);
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.size(), 4);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 0);
    ASSERT_EQ(result.at<uint8_t>(2), 0);
    ASSERT_EQ(result.at<uint8_t>(3), 0);
}

/// @brief Tests logical AND repeats the shorter operand's last value.
TEST(SeriesOperators, LogicalAndDifferentLengthRepeatsLastValue) {
    auto a = Series(std::vector<uint8_t>{1, 0}, BOOLEAN_T);
    auto b = Series(std::vector<uint8_t>{1, 1, 1, 1, 1}, BOOLEAN_T);
    auto result = a.logical_and(b);
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.size(), 5);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 0);
    ASSERT_EQ(result.at<uint8_t>(2), 0);
    ASSERT_EQ(result.at<uint8_t>(3), 0);
    ASSERT_EQ(result.at<uint8_t>(4), 0);
}

/// @brief Tests logical AND with an all-true operand.
TEST(SeriesOperators, LogicalAndAllTrueOperand) {
    auto a = Series(std::vector<uint8_t>{1, 1, 1}, BOOLEAN_T);
    auto b = Series(std::vector<uint8_t>{1, 0, 1}, BOOLEAN_T);
    auto result = a.logical_and(b);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 0);
    ASSERT_EQ(result.at<uint8_t>(2), 1);
}

/// @brief Tests logical OR on equal length boolean series.
TEST(SeriesOperators, LogicalOrEqualLength) {
    auto a = Series(std::vector<uint8_t>{1, 1, 0, 0}, BOOLEAN_T);
    auto b = Series(std::vector<uint8_t>{1, 0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_or(b);
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.size(), 4);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 1);
    ASSERT_EQ(result.at<uint8_t>(2), 1);
    ASSERT_EQ(result.at<uint8_t>(3), 0);
}

/// @brief Tests logical OR repeats the shorter operand's last value.
TEST(SeriesOperators, LogicalOrDifferentLengthRepeatsLastValue) {
    auto a = Series(std::vector<uint8_t>{1, 0}, BOOLEAN_T);
    auto b = Series(std::vector<uint8_t>{0, 0, 0, 0, 0}, BOOLEAN_T);
    auto result = a.logical_or(b);
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.size(), 5);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 0);
    ASSERT_EQ(result.at<uint8_t>(2), 0);
    ASSERT_EQ(result.at<uint8_t>(3), 0);
    ASSERT_EQ(result.at<uint8_t>(4), 0);
}

/// @brief Tests logical OR with an all-true operand.
TEST(SeriesOperators, LogicalOrAllTrueOperand) {
    auto a = Series(std::vector<uint8_t>{1, 1, 1}, BOOLEAN_T);
    auto b = Series(std::vector<uint8_t>{0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_or(b);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 1);
    ASSERT_EQ(result.at<uint8_t>(2), 1);
}

/// @brief Tests logical NOT on a boolean series.
TEST(SeriesOperators, LogicalNotBoolSeries) {
    auto a = Series(std::vector<uint8_t>{1, 0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_not();
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 0);
    ASSERT_EQ(result.at<uint8_t>(1), 1);
    ASSERT_EQ(result.at<uint8_t>(2), 0);
    ASSERT_EQ(result.at<uint8_t>(3), 1);
}

/// @brief Tests logical NOT on an empty boolean series.
TEST(SeriesOperators, LogicalNotEmptyBoolSeries) {
    auto a = Series(BOOLEAN_T, 0);
    auto result = a.logical_not();
    ASSERT_EQ(result.size(), 0);
}

/// @brief Tests logical NOT on a single element boolean series.
TEST(SeriesOperators, LogicalNotSingleElementBool) {
    auto a = Series(std::vector<uint8_t>{1}, BOOLEAN_T);
    auto result = a.logical_not();
    ASSERT_EQ(result.size(), 1);
    ASSERT_EQ(result.at<uint8_t>(0), 0);
}

/// @brief Tests logical NOT across alternating value combinations.
TEST(SeriesOperators, LogicalNotAllValueCombinations) {
    auto a = Series(std::vector<uint8_t>{1, 0, 1, 0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_not();
    ASSERT_EQ(result.at<uint8_t>(0), 0);
    ASSERT_EQ(result.at<uint8_t>(1), 1);
    ASSERT_EQ(result.at<uint8_t>(2), 0);
    ASSERT_EQ(result.at<uint8_t>(3), 1);
    ASSERT_EQ(result.at<uint8_t>(4), 0);
    ASSERT_EQ(result.at<uint8_t>(5), 1);
}

/// @brief Tests combining logical AND and OR operations.
TEST(SeriesOperators, LogicalCombinedAndOr) {
    auto a = Series(std::vector<uint8_t>{1, 1, 0, 0}, BOOLEAN_T);
    auto b = Series(std::vector<uint8_t>{1, 0, 1, 0}, BOOLEAN_T);
    auto c = Series(std::vector<uint8_t>{1, 1, 1, 1}, BOOLEAN_T);
    auto result = a.logical_and(b).logical_or(c);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 1);
    ASSERT_EQ(result.at<uint8_t>(2), 1);
    ASSERT_EQ(result.at<uint8_t>(3), 1);
}

/// @brief Tests logical NOT of a logical AND result.
TEST(SeriesOperators, LogicalNotOfAndResult) {
    auto a = Series(std::vector<uint8_t>{1, 1, 0, 0}, BOOLEAN_T);
    auto b = Series(std::vector<uint8_t>{1, 0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_and(b).logical_not();
    ASSERT_EQ(result.at<uint8_t>(0), 0);
    ASSERT_EQ(result.at<uint8_t>(1), 1);
    ASSERT_EQ(result.at<uint8_t>(2), 1);
    ASSERT_EQ(result.at<uint8_t>(3), 1);
}

/// @brief Tests logical AND with a true scalar leaves values unchanged.
TEST(SeriesOperators, LogicalAndScalarTrue) {
    auto a = Series(std::vector<uint8_t>{1, 0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_and(true);
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.size(), 4);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 0);
    ASSERT_EQ(result.at<uint8_t>(2), 1);
    ASSERT_EQ(result.at<uint8_t>(3), 0);
}

/// @brief Tests logical AND with a false scalar zeroes every value.
TEST(SeriesOperators, LogicalAndScalarFalse) {
    auto a = Series(std::vector<uint8_t>{1, 0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_and(false);
    ASSERT_EQ(result.at<uint8_t>(0), 0);
    ASSERT_EQ(result.at<uint8_t>(1), 0);
    ASSERT_EQ(result.at<uint8_t>(2), 0);
    ASSERT_EQ(result.at<uint8_t>(3), 0);
}

/// @brief Tests logical OR with a true scalar fills every value.
TEST(SeriesOperators, LogicalOrScalarTrue) {
    auto a = Series(std::vector<uint8_t>{1, 0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_or(true);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 1);
    ASSERT_EQ(result.at<uint8_t>(2), 1);
    ASSERT_EQ(result.at<uint8_t>(3), 1);
}

/// @brief Tests logical OR with a false scalar leaves values unchanged.
TEST(SeriesOperators, LogicalOrScalarFalse) {
    auto a = Series(std::vector<uint8_t>{1, 0, 1, 0}, BOOLEAN_T);
    auto result = a.logical_or(false);
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 0);
    ASSERT_EQ(result.at<uint8_t>(2), 1);
    ASSERT_EQ(result.at<uint8_t>(3), 0);
}

/// @brief Tests element-wise equality between boolean series.
TEST(SeriesOperators, EqualityOnBoolSeries) {
    auto a = Series(std::vector<uint8_t>{1, 0, 1}, BOOLEAN_T);
    auto b = Series(std::vector<uint8_t>{1, 1, 1}, BOOLEAN_T);
    auto result = a == b;
    ASSERT_EQ(result.data_type(), BOOLEAN_T);
    ASSERT_EQ(result.at<uint8_t>(0), 1);
    ASSERT_EQ(result.at<uint8_t>(1), 0);
    ASSERT_EQ(result.at<uint8_t>(2), 1);
}

/// @brief Tests negation can be chained with other operations.
TEST(SeriesOperators, NegationChainedWithOperations) {
    auto a = Series(std::vector<double>{1.0, 2.0, 3.0});
    auto b = Series(std::vector<double>{4.0, 5.0, 6.0});
    // -a + b should give {3.0, 3.0, 3.0}
    auto result = (-a) + b;
    ASSERT_DOUBLE_EQ(result.at<double>(0), 3.0);
    ASSERT_DOUBLE_EQ(result.at<double>(1), 3.0);
    ASSERT_DOUBLE_EQ(result.at<double>(2), 3.0);
}

TEST(SeriesClear, NumericClear) {
    auto s = Series(std::vector<int32_t>{1, 2, 3});
    ASSERT_EQ(s.size(), 3);
    ASSERT_FALSE(s.empty());
    s.clear();
    ASSERT_EQ(s.size(), 0);
    ASSERT_TRUE(s.empty());
    ASSERT_EQ(s.byte_size(), 0);
}

TEST(SeriesClear, StringClearResetsSize) {
    auto s = Series(std::vector<std::string>{"hello", "world"}, STRING_T);
    ASSERT_EQ(s.size(), 2);
    ASSERT_GT(s.byte_size(), 0);
    s.clear();
    ASSERT_EQ(s.size(), 0);
    ASSERT_TRUE(s.empty());
    ASSERT_EQ(s.byte_size(), 0);
}

TEST(SeriesClear, StringClearReturnsEmptyStrings) {
    auto s = Series(std::vector<std::string>{"hello", "world"}, STRING_T);
    ASSERT_EQ(s.strings().size(), 2);
    s.clear();
    ASSERT_EQ(s.strings().size(), 0);
}

TEST(SeriesClear, JsonClearResetsSize) {
    auto s = Series(std::vector<std::string>{R"({"a":1})", R"({"b":2})"}, JSON_T);
    ASSERT_EQ(s.size(), 2);
    ASSERT_GT(s.byte_size(), 0);
    s.clear();
    ASSERT_EQ(s.size(), 0);
    ASSERT_TRUE(s.empty());
    ASSERT_EQ(s.byte_size(), 0);
    ASSERT_EQ(s.strings().size(), 0);
}

TEST(SeriesClear, ClearedStringSeriesCanBeRebuilt) {
    auto s = Series(std::vector<std::string>{"old_a", "old_b"}, STRING_T);
    s.clear();
    auto rebuilt = Series(std::vector<std::string>{"new"}, STRING_T);
    auto merged = s.strings();
    auto incoming = rebuilt.strings();
    merged.insert(merged.end(), incoming.begin(), incoming.end());
    ASSERT_EQ(merged.size(), 1);
    ASSERT_EQ(merged[0], "new");
}

/// @brief it should write strings past the byte capacity of a pre-allocated series.
TEST(SeriesWrite, StringGrowsPreallocatedSeries) {
    auto s = Series(STRING_T, 4);
    ASSERT_EQ(s.write(std::string("hello")), 1);
    ASSERT_EQ(s.write(std::string("world!")), 1);
    ASSERT_EQ(s.size(), 2);
    ASSERT_EQ(s.strings(), (std::vector<std::string>{"hello", "world!"}));
}

/// @brief it should write strings again after a clear, reusing the buffer.
TEST(SeriesWrite, StringAfterClear) {
    auto s = Series(STRING_T, 64);
    s.write(std::string("first"));
    s.clear();
    ASSERT_EQ(s.write(SampleValue(std::string("second"))), 1);
    ASSERT_EQ(s.strings(), (std::vector<std::string>{"second"}));
    ASSERT_EQ(s.byte_cap(), 64);
}

/// @brief it should grow the buffer to fit a vector of strings written after a clear.
TEST(SeriesWrite, StringVectorAfterClear) {
    auto s = Series(STRING_T, 4);
    s.write(std::string("a"));
    s.clear();
    const std::vector strs{std::string(64, 'x'), std::string(32, 'y')};
    ASSERT_EQ(s.write(strs), 2);
    ASSERT_EQ(s.strings(), strs);
}

/// @brief it should append samples of raw bytes, with an empty sample among them.
TEST(SeriesWrite, BytesGrowSeries) {
    Series s(BYTES_T, 0);
    ASSERT_EQ(s.write_bytes(std::string_view("a\0b", 3)), 1);
    ASSERT_EQ(s.write_bytes(""), 1);
    ASSERT_EQ(s.write_bytes("cd"), 1);
    ASSERT_EQ(s.size(), 3);
    ASSERT_EQ(
        s.strings(),
        (std::vector<std::string>{std::string("a\0b", 3), "", "cd"})
    );
}

/// @brief it should refuse raw bytes for a series of a fixed-length data type.
TEST(SeriesWrite, BytesRefuseFixedLength) {
    Series s(FLOAT32_T, 1);
    ASSERT_THROW(s.write_bytes("a"), std::runtime_error);
}

/// @brief it should view each sample without a copy, and drop the earlier views.
TEST(SeriesViewSamples, Variable) {
    const Series s(std::vector<std::string>{"a", "", "bcd"}, STRING_T);
    std::vector<std::string_view> views{"old"};
    s.view_samples(views);
    ASSERT_EQ(views, (std::vector<std::string_view>{"a", "", "bcd"}));
    const auto *data = reinterpret_cast<const char *>(s.data());
    ASSERT_EQ(views[0].data(), data + 4);
}

/// @brief it should refuse to view a series of a fixed-length data type.
TEST(SeriesViewSamples, FixedLength) {
    const Series s(1.0);
    std::vector<std::string_view> views;
    ASSERT_THROW(s.view_samples(views), std::runtime_error);
}

/// @brief it should not change the source of a shallow copy when writing a string.
TEST(SeriesWrite, StringLeavesShallowCopyIntact) {
    auto s = Series(std::vector<std::string>{"a"}, STRING_T);
    const auto copy = s.shallow_copy();
    s.write(std::string("b"));
    ASSERT_EQ(copy.strings(), (std::vector<std::string>{"a"}));
    ASSERT_EQ(s.strings(), (std::vector<std::string>{"a", "b"}));
}

/// @brief shallow_copy should produce a series with identical data.
TEST(SeriesShallowCopy, ReadsMatchOriginal) {
    auto original = Series(std::vector<float>{1.0f, 2.0f, 3.0f});
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.size(), 3);
    ASSERT_EQ(copy.data_type(), FLOAT32_T);
    ASSERT_EQ(copy.at<float>(0), 1.0f);
    ASSERT_EQ(copy.at<float>(1), 2.0f);
    ASSERT_EQ(copy.at<float>(2), 3.0f);
}

/// @brief shallow_copy should share the underlying data buffer.
TEST(SeriesShallowCopy, SharesBuffer) {
    auto original = Series(std::vector<double>{10.0, 20.0});
    auto copy = original.shallow_copy();
    ASSERT_EQ(original.data(), copy.data());
}

/// @brief shallow_copy should preserve metadata.
TEST(SeriesShallowCopy, PreservesMetadata) {
    auto original = Series(std::vector<int32_t>{1, 2, 3, 4, 5});
    original.time_range = TimeRange(Timestamp(100), Timestamp(500));
    original.alignment = Alignment(3, 7);
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.data_type(), INT32_T);
    ASSERT_EQ(copy.size(), 5);
    ASSERT_EQ(copy.cap(), 5);
    ASSERT_EQ(copy.byte_size(), original.byte_size());
    ASSERT_EQ(copy.time_range.start, Timestamp(100));
    ASSERT_EQ(copy.time_range.end, Timestamp(500));
    ASSERT_EQ(copy.alignment, Alignment(3, 7));
}

/// @brief mutating a shallow copy via write should not affect the original.
TEST(SeriesShallowCopy, WriteOnCopyDoesNotAffectOriginal) {
    auto original = Series(FLOAT32_T, 4);
    original.write(std::vector<float>{1.0f, 2.0f});
    auto copy = original.shallow_copy();
    copy.write(3.0f);
    ASSERT_EQ(original.size(), 2);
    ASSERT_EQ(original.at<float>(0), 1.0f);
    ASSERT_EQ(original.at<float>(1), 2.0f);
    ASSERT_EQ(copy.size(), 3);
    ASSERT_EQ(copy.at<float>(2), 3.0f);
}

/// @brief mutating a shallow copy via set should not affect the original.
TEST(SeriesShallowCopy, SetOnCopyDoesNotAffectOriginal) {
    auto original = Series(std::vector<int32_t>{10, 20, 30});
    auto copy = original.shallow_copy();
    copy.set<int32_t>(0, 999);
    ASSERT_EQ(original.at<int32_t>(0), 10);
    ASSERT_EQ(copy.at<int32_t>(0), 999);
}

/// @brief mutating the original after shallow_copy should not affect the copy.
TEST(SeriesShallowCopy, MutateOriginalDoesNotAffectCopy) {
    auto original = Series(std::vector<float>{1.0f, 2.0f, 3.0f});
    auto copy = original.shallow_copy();
    original.set<float>(0, 99.0f);
    ASSERT_EQ(copy.at<float>(0), 1.0f);
    ASSERT_NE(original.data(), copy.data());
}

/// @brief in-place arithmetic on a shallow copy should not affect the original.
TEST(SeriesShallowCopy, InPlaceArithmeticOnCopy) {
    auto original = Series(std::vector<double>{2.0, 4.0, 6.0});
    auto copy = original.shallow_copy();
    copy.add_inplace(10.0);
    ASSERT_DOUBLE_EQ(original.at<double>(0), 2.0);
    ASSERT_DOUBLE_EQ(original.at<double>(1), 4.0);
    ASSERT_DOUBLE_EQ(original.at<double>(2), 6.0);
    ASSERT_DOUBLE_EQ(copy.at<double>(0), 12.0);
    ASSERT_DOUBLE_EQ(copy.at<double>(1), 14.0);
    ASSERT_DOUBLE_EQ(copy.at<double>(2), 16.0);
}

/// @brief resize on a shallow copy should not affect the original.
TEST(SeriesShallowCopy, ResizeOnCopy) {
    auto original = Series(std::vector<int32_t>{1, 2, 3});
    auto copy = original.shallow_copy();
    copy.resize(10);
    ASSERT_EQ(original.size(), 3);
    ASSERT_EQ(original.cap(), 3);
    ASSERT_EQ(copy.size(), 10);
    ASSERT_EQ(copy.cap(), 10);
    ASSERT_EQ(original.at<int32_t>(0), 1);
    ASSERT_EQ(original.at<int32_t>(1), 2);
    ASSERT_EQ(original.at<int32_t>(2), 3);
}

/// @brief write_casted on a shallow copy should not affect the original.
TEST(SeriesShallowCopy, WriteCastedOnCopy) {
    auto original = Series(FLOAT64_T, 4);
    original.write(std::vector<double>{1.0, 2.0});
    auto copy = original.shallow_copy();
    std::vector<float> new_data = {3.0f, 4.0f};
    copy.write_casted(new_data.data(), new_data.size());
    ASSERT_EQ(original.size(), 2);
    ASSERT_EQ(copy.size(), 4);
    ASSERT_DOUBLE_EQ(original.at<double>(0), 1.0);
    ASSERT_DOUBLE_EQ(original.at<double>(1), 2.0);
}

/// @brief writing a Series into a shallow copy should not affect the original.
TEST(SeriesShallowCopy, WriteSeriesIntoCopy) {
    auto original = Series(FLOAT32_T, 6);
    original.write(std::vector<float>{1.0f, 2.0f});
    auto copy = original.shallow_copy();
    auto extra = Series(std::vector<float>{3.0f, 4.0f});
    copy.write(extra);
    ASSERT_EQ(original.size(), 2);
    ASSERT_EQ(copy.size(), 4);
    ASSERT_EQ(copy.at<float>(2), 3.0f);
    ASSERT_EQ(copy.at<float>(3), 4.0f);
}

/// @brief the original should survive after the shallow copy is destroyed.
TEST(SeriesShallowCopy, OriginalSurvivesCopyDestruction) {
    auto original = Series(std::vector<int64_t>{100, 200, 300});
    {
        auto copy = original.shallow_copy();
        ASSERT_EQ(copy.at<int64_t>(0), 100);
    }
    ASSERT_EQ(original.size(), 3);
    ASSERT_EQ(original.at<int64_t>(0), 100);
    ASSERT_EQ(original.at<int64_t>(1), 200);
    ASSERT_EQ(original.at<int64_t>(2), 300);
}

/// @brief a shallow copy should survive after the original is destroyed.
TEST(SeriesShallowCopy, CopySurvivesOriginalDestruction) {
    Series copy(FLOAT32_T, 0);
    {
        auto original = Series(std::vector<float>{7.0f, 8.0f, 9.0f});
        copy = original.shallow_copy();
    }
    ASSERT_EQ(copy.size(), 3);
    ASSERT_EQ(copy.at<float>(0), 7.0f);
    ASSERT_EQ(copy.at<float>(1), 8.0f);
    ASSERT_EQ(copy.at<float>(2), 9.0f);
}

/// @brief multiple shallow copies should all share the same buffer.
TEST(SeriesShallowCopy, MultipleShallowCopiesShareBuffer) {
    auto original = Series(std::vector<uint32_t>{1, 2, 3});
    auto copy1 = original.shallow_copy();
    auto copy2 = original.shallow_copy();
    auto copy3 = copy1.shallow_copy();
    ASSERT_EQ(original.data(), copy1.data());
    ASSERT_EQ(original.data(), copy2.data());
    ASSERT_EQ(original.data(), copy3.data());
}

/// @brief mutating one of many shallow copies should only detach that one.
TEST(SeriesShallowCopy, MutatingOneCopyDetachesOnlyThatCopy) {
    auto original = Series(std::vector<float>{1.0f, 2.0f});
    auto copy1 = original.shallow_copy();
    auto copy2 = original.shallow_copy();
    copy1.set<float>(0, 99.0f);
    ASSERT_NE(copy1.data(), original.data());
    ASSERT_EQ(original.data(), copy2.data());
    ASSERT_EQ(original.at<float>(0), 1.0f);
    ASSERT_EQ(copy2.at<float>(0), 1.0f);
    ASSERT_EQ(copy1.at<float>(0), 99.0f);
}

/// @brief shallow copy of an empty series should produce an empty series.
TEST(SeriesShallowCopy, EmptySeries) {
    auto original = Series(FLOAT64_T, 0);
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.size(), 0);
    ASSERT_TRUE(copy.empty());
    ASSERT_EQ(copy.data_type(), FLOAT64_T);
}

/// @brief shallow copy of a single-element series.
TEST(SeriesShallowCopy, SingleElement) {
    auto original = Series(42.0f);
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.size(), 1);
    ASSERT_EQ(copy.at<float>(0), 42.0f);
    ASSERT_EQ(copy.data(), original.data());
}

/// @brief shallow copy of a string series should share the buffer.
TEST(SeriesShallowCopy, StringSeries) {
    auto original = Series(std::vector<std::string>{"hello", "world"});
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.data(), original.data());
    ASSERT_EQ(copy.size(), 2);
    ASSERT_EQ(copy.data_type(), STRING_T);
    auto strings = copy.strings();
    ASSERT_EQ(strings[0], "hello");
    ASSERT_EQ(strings[1], "world");
}

/// @brief shallow copy of a variable-size series should preserve byte_cap.
TEST(SeriesShallowCopy, StringSeriesPreservesByteCap) {
    auto original = Series(STRING_T, 128);
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.byte_cap(), original.byte_cap());
    ASSERT_EQ(copy.byte_cap(), 128);
}

/// @brief shallow copy of a JSON series with explicit capacity should preserve
/// byte_cap.
TEST(SeriesShallowCopy, JSONSeriesPreservesByteCap) {
    auto original = Series(JSON_T, 256);
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.byte_cap(), original.byte_cap());
    ASSERT_EQ(copy.byte_cap(), 256);
}

/// @brief shallow copy of a JSON series should share the buffer.
TEST(SeriesShallowCopy, JSONSeries) {
    auto original = Series(
        std::vector<std::string>{R"({"a":1})", R"({"b":2})"},
        JSON_T
    );
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.data(), original.data());
    ASSERT_EQ(copy.size(), 2);
    auto vals = copy.json_values();
    ASSERT_EQ(vals[0]["a"], 1);
    ASSERT_EQ(vals[1]["b"], 2);
}

/// @brief shallow copy of a timestamp series.
TEST(SeriesShallowCopy, TimestampSeries) {
    auto original = Series(
        std::vector<Timestamp>{
            Timestamp(MILLISECOND * 1),
            Timestamp(MILLISECOND * 2),
        }
    );
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.data(), original.data());
    ASSERT_EQ(copy.size(), 2);
    ASSERT_EQ(copy.data_type(), TIMESTAMP_T);
    ASSERT_EQ(copy.at<int64_t>(0), MILLISECOND.nanoseconds());
    ASSERT_EQ(copy.at<int64_t>(1), MILLISECOND.nanoseconds() * 2);
}

/// @brief non-mutating operations on a shared series should not trigger a copy.
TEST(SeriesShallowCopy, ReadOnlyOperationsDoNotDetach) {
    auto original = Series(std::vector<float>{1.0f, 2.0f, 3.0f});
    auto copy = original.shallow_copy();
    [[maybe_unused]] auto val = copy.at<float>(0);
    [[maybe_unused]] auto vals = copy.values<float>();
    [[maybe_unused]] auto sz = copy.size();
    [[maybe_unused]] auto bs = copy.byte_size();
    [[maybe_unused]] const auto &dt = copy.data_type();
    [[maybe_unused]] auto emp = copy.empty();
    ASSERT_EQ(original.data(), copy.data());
}

/// @brief values() on a shallow copy should return a correct deep-copied vector.
TEST(SeriesShallowCopy, ValuesReturnsCorrectData) {
    auto original = Series(std::vector<int32_t>{10, 20, 30});
    auto copy = original.shallow_copy();
    auto vals = copy.values<int32_t>();
    ASSERT_EQ(vals.size(), 3);
    ASSERT_EQ(vals[0], 10);
    ASSERT_EQ(vals[1], 20);
    ASSERT_EQ(vals[2], 30);
}

/// @brief detach_buffer should allocate a new buffer when shared.
TEST(SeriesDetachBuffer, AllocatesNewBufferWhenShared) {
    auto original = Series(std::vector<float>{1.0f, 2.0f, 3.0f});
    auto copy = original.shallow_copy();
    ASSERT_EQ(original.data(), copy.data());
    original.detach_buffer();
    ASSERT_NE(original.data(), copy.data());
}

/// @brief detach_buffer should reset size to zero.
TEST(SeriesDetachBuffer, ResetsSizeToZero) {
    auto original = Series(std::vector<float>{1.0f, 2.0f, 3.0f});
    auto copy = original.shallow_copy();
    original.detach_buffer();
    ASSERT_EQ(original.size(), 0);
    ASSERT_TRUE(original.empty());
}

/// @brief detach_buffer should preserve capacity.
TEST(SeriesDetachBuffer, PreservesCapacity) {
    auto original = Series(FLOAT32_T, 10);
    original.write(std::vector<float>{1.0f, 2.0f});
    auto copy = original.shallow_copy();
    original.detach_buffer();
    ASSERT_EQ(original.cap(), 10);
    ASSERT_EQ(original.size(), 0);
}

/// @brief detach_buffer should leave the shallow copy intact.
TEST(SeriesDetachBuffer, CopyRetainsOriginalData) {
    auto original = Series(std::vector<double>{5.0, 10.0, 15.0});
    auto copy = original.shallow_copy();
    original.detach_buffer();
    ASSERT_EQ(copy.size(), 3);
    ASSERT_DOUBLE_EQ(copy.at<double>(0), 5.0);
    ASSERT_DOUBLE_EQ(copy.at<double>(1), 10.0);
    ASSERT_DOUBLE_EQ(copy.at<double>(2), 15.0);
}

/// @brief detach_buffer then write should produce independent data.
TEST(SeriesDetachBuffer, WriteAfterDetachIsIndependent) {
    auto original = Series(FLOAT32_T, 4);
    original.write(std::vector<float>{1.0f, 2.0f});
    auto copy = original.shallow_copy();
    original.detach_buffer();
    original.write(std::vector<float>{99.0f, 100.0f});
    ASSERT_EQ(copy.at<float>(0), 1.0f);
    ASSERT_EQ(copy.at<float>(1), 2.0f);
    ASSERT_EQ(original.at<float>(0), 99.0f);
    ASSERT_EQ(original.at<float>(1), 100.0f);
}

/// @brief detach_buffer on an unshared series should not reallocate.
TEST(SeriesDetachBuffer, NoAllocWhenExclusive) {
    auto original = Series(std::vector<float>{1.0f, 2.0f});
    auto *ptr_before = original.data();
    original.detach_buffer();
    ASSERT_EQ(original.data(), ptr_before);
    ASSERT_EQ(original.size(), 0);
}

/// @brief the publish-and-reset pattern: shallow_copy followed by detach_buffer.
TEST(SeriesDetachBuffer, PublishAndResetPattern) {
    auto buffer = Series(FLOAT32_T, 100);
    buffer.write(std::vector<float>{1.0f, 2.0f, 3.0f});

    auto published = buffer.shallow_copy();
    buffer.detach_buffer();

    ASSERT_EQ(published.size(), 3);
    ASSERT_EQ(published.at<float>(0), 1.0f);
    ASSERT_EQ(published.at<float>(1), 2.0f);
    ASSERT_EQ(published.at<float>(2), 3.0f);

    buffer.write(std::vector<float>{10.0f, 20.0f});
    ASSERT_EQ(buffer.size(), 2);
    ASSERT_EQ(buffer.at<float>(0), 10.0f);

    ASSERT_EQ(published.at<float>(0), 1.0f);
    ASSERT_EQ(published.at<float>(1), 2.0f);
    ASSERT_EQ(published.at<float>(2), 3.0f);
}

/// @brief repeated publish-and-reset cycles should not leak or corrupt data.
TEST(SeriesDetachBuffer, RepeatedPublishCycles) {
    auto buffer = Series(FLOAT32_T, 10);
    std::vector<Series> published;

    for (int cycle = 0; cycle < 5; cycle++) {
        buffer.write(static_cast<float>(cycle));
        published.push_back(buffer.shallow_copy());
        buffer.detach_buffer();
    }

    for (int cycle = 0; cycle < 5; cycle++) {
        ASSERT_EQ(published[cycle].size(), 1);
        ASSERT_EQ(published[cycle].at<float>(0), static_cast<float>(cycle));
    }
}

/// @brief it should correctly construct a BYTES series from a vector of byte blobs
/// represented as strings, and report the correct size and byte_size.
TEST(SeriesBytes, VectorConstruction) {
    const std::vector<std::string> blobs = {
        std::string("\x01\x02\x03", 3),
        std::string("\xDE\xAD\xBE\xEF", 4),
    };
    const Series s(blobs, BYTES_T);
    ASSERT_EQ(s.data_type(), BYTES_T);
    ASSERT_EQ(s.size(), 2);
    ASSERT_EQ(s.byte_size(), 15);
}

/// @brief it should correctly construct a BYTES series from an empty vector.
TEST(SeriesBytes, EmptyVectorConstruction) {
    const Series s(std::vector<std::string>{}, BYTES_T);
    ASSERT_EQ(s.data_type(), BYTES_T);
    ASSERT_EQ(s.size(), 0);
    ASSERT_EQ(s.byte_size(), 0);
    ASSERT_TRUE(s.empty());
}

/// @brief it should correctly construct a single-element BYTES series.
TEST(SeriesBytes, SingleElementConstruction) {
    const std::vector<std::string> blobs = {std::string("\xAB\xCD", 2)};
    const Series s(blobs, BYTES_T);
    ASSERT_EQ(s.data_type(), BYTES_T);
    ASSERT_EQ(s.size(), 1);
    ASSERT_EQ(s.byte_size(), 6);
}

/// @brief raw data pointer should reflect the length-prefixed binary layout.
TEST(SeriesBytes, RawDataLayout) {
    const std::string blob("\x01\x02\x03", 3);
    const Series s(std::vector<std::string>{blob}, BYTES_T);
    const auto *raw = reinterpret_cast<const uint8_t *>(s.data());
    ASSERT_EQ(raw[0], 3);
    ASSERT_EQ(raw[1], 0);
    ASSERT_EQ(raw[2], 0);
    ASSERT_EQ(raw[3], 0);
    ASSERT_EQ(raw[4], 0x01);
    ASSERT_EQ(raw[5], 0x02);
    ASSERT_EQ(raw[6], 0x03);
}

/// @brief clear should reset size and byte_size to zero.
TEST(SeriesBytes, ClearResetsSize) {
    auto s = Series(
        std::vector<std::string>{std::string("\x01\x02", 2), std::string("\x03", 1)},
        BYTES_T
    );
    ASSERT_EQ(s.size(), 2);
    ASSERT_GT(s.byte_size(), 0);
    s.clear();
    ASSERT_EQ(s.size(), 0);
    ASSERT_TRUE(s.empty());
    ASSERT_EQ(s.byte_size(), 0);
}

/// @brief it should read the samples of a BYTES series as strings.
TEST(SeriesBytes, Strings) {
    const std::vector<std::string> blobs = {
        std::string("\x00\x01", 2),
        "",
        std::string("\xFF", 1),
    };
    auto s = Series(blobs, BYTES_T);
    ASSERT_EQ(s.strings(), blobs);
    ASSERT_EQ(s.at<std::string>(-1), blobs[2]);
    ASSERT_EQ(std::get<std::string>(s.at(0)), blobs[0]);
    s.write(std::string("\x02", 1));
    ASSERT_EQ(s.size(), 4);
    ASSERT_EQ(s.at<std::string>(3), std::string("\x02", 1));
}

/// @brief it should construct a BYTES series from a single string.
TEST(SeriesBytes, StringConstruction) {
    const Series s(std::string("\x00\x01", 2), BYTES_T);
    ASSERT_EQ(s.data_type(), BYTES_T);
    ASSERT_EQ(s.at<std::string>(0), std::string("\x00\x01", 2));
}

/// @brief pre-allocated BYTES series should have zero size but non-zero byte_cap.
TEST(SeriesBytes, AllocationVariable) {
    const Series s(BYTES_T, 32);
    ASSERT_EQ(s.data_type(), BYTES_T);
    ASSERT_EQ(s.size(), 0);
    ASSERT_EQ(s.byte_size(), 0);
    ASSERT_EQ(s.byte_cap(), 32);
}

/// @brief shallow copy of a BYTES series should share the underlying buffer.
TEST(SeriesBytes, ShallowCopySharesBuffer) {
    auto original = Series(
        std::vector<std::string>{std::string("\xAA\xBB", 2), std::string("\xCC", 1)},
        BYTES_T
    );
    auto copy = original.shallow_copy();
    ASSERT_EQ(copy.data(), original.data());
    ASSERT_EQ(copy.size(), 2);
    ASSERT_EQ(copy.data_type(), BYTES_T);
    ASSERT_EQ(copy.byte_size(), original.byte_size());
}

/// @brief deep copy of a BYTES series should produce an independent buffer with
/// identical content.
TEST(SeriesBytes, DeepCopyIsIndependent) {
    auto original = Series(
        std::vector<std::string>{
            std::string("\x01\x02\x03", 3),
            std::string("\x04\x05", 2),
        },
        BYTES_T
    );
    original.alignment = Alignment(2, 7);
    const Series copy = original.deep_copy();
    ASSERT_NE(copy.data(), original.data());
    ASSERT_EQ(copy.size(), 2);
    ASSERT_EQ(copy.data_type(), BYTES_T);
    ASSERT_EQ(copy.byte_size(), original.byte_size());
    ASSERT_EQ(copy.cap(), original.cap());
    ASSERT_EQ(copy.alignment.uint64(), original.alignment.uint64());
    const auto *orig_raw = reinterpret_cast<const uint8_t *>(original.data());
    const auto *copy_raw = reinterpret_cast<const uint8_t *>(copy.data());
    ASSERT_EQ(memcmp(orig_raw, copy_raw, original.byte_size()), 0);
}

/// @brief uuids() should recover the same UUIDs written into a UUID series.
TEST(SeriesUUID, TestUUIDsRoundTrip) {
    const std::vector<x::uuid::UUID> expected = {
        x::uuid::create(),
        x::uuid::create(),
        x::uuid::create(),
    };
    std::vector<uint8_t> raw(expected.size() * x::uuid::UUID::size());
    for (size_t i = 0; i < expected.size(); i++)
        memcpy(
            raw.data() + i * x::uuid::UUID::size(),
            expected[i].data(),
            x::uuid::UUID::size()
        );
    Series s(UUID_T, expected.size());
    s.write(raw.data(), expected.size());
    ASSERT_EQ(s.data_type(), UUID_T);
    ASSERT_EQ(s.size(), expected.size());
    const auto actual = s.uuids();
    ASSERT_EQ(actual.size(), expected.size());
    for (size_t i = 0; i < expected.size(); i++)
        ASSERT_EQ(actual[i], expected[i]);
}

/// @brief uuids() should return an empty vector for an empty UUID series.
TEST(SeriesUUID, TestUUIDsEmpty) {
    const Series s(UUID_T, 0);
    ASSERT_TRUE(s.uuids().empty());
}

/// @brief uuids() should throw when called on a non-UUID series.
TEST(SeriesUUID, TestUUIDsThrowsForNonUUIDType) {
    const Series s(std::vector<int64_t>{1, 2, 3});
    ASSERT_THROW((void) s.uuids(), std::runtime_error);
}

/// @brief copy_from() should copy data and metadata into the receiver.
TEST(SeriesCopyFrom, CopiesDataAndMetadataIntoTheReceiver) {
    Series src(std::vector<int64_t>{1, 2, 3});
    src.time_range = TimeRange(Timestamp(100), Timestamp(200));
    src.alignment = Alignment(1, 5);
    Series dst(UINT8_T, 0);
    dst.copy_from(src);
    ASSERT_EQ(dst.data_type(), INT64_T);
    ASSERT_EQ(dst.time_range, src.time_range);
    ASSERT_EQ(dst.alignment, src.alignment);
    ASSERT_EQ(dst.values<int64_t>(), std::vector<int64_t>({1, 2, 3}));
}

/// @brief copy_from() should not share data with the source.
TEST(SeriesCopyFrom, DoesNotShareDataWithTheSource) {
    Series src(std::vector<int64_t>{1, 2, 3});
    Series dst(UINT8_T, 0);
    dst.copy_from(src);
    src.set(0, static_cast<int64_t>(99));
    ASSERT_EQ(dst.at<int64_t>(0), 1);
}

/// @brief copy_from() should reuse the receiver's buffer across copies.
TEST(SeriesCopyFrom, ReusesTheReceiversBufferAcrossCopies) {
    Series dst(UINT8_T, 0);
    dst.copy_from(Series(std::vector<int64_t>{1, 2, 3}));
    const auto *first = dst.data();
    dst.copy_from(Series(std::vector<int64_t>{7}));
    ASSERT_EQ(dst.data(), first);
    ASSERT_EQ(dst.values<int64_t>(), std::vector<int64_t>({7}));
}

/// @brief copy_from() should replace a shared buffer instead of writing through it.
TEST(SeriesCopyFrom, ReplacesABufferSharedViaShallowCopy) {
    Series dst(std::vector<int64_t>{1, 2, 3});
    const Series shared = dst.shallow_copy();
    dst.copy_from(Series(std::vector<int64_t>{7, 8, 9}));
    ASSERT_NE(dst.data(), shared.data());
    ASSERT_EQ(shared.values<int64_t>(), std::vector<int64_t>({1, 2, 3}));
    ASSERT_EQ(dst.values<int64_t>(), std::vector<int64_t>({7, 8, 9}));
}

/// @brief copy_from() should work with variable density types.
TEST(SeriesCopyFrom, WorksWithVariableDensityTypes) {
    const Series src(std::vector<std::string>{"foo", "bar"});
    Series dst(UINT8_T, 0);
    dst.copy_from(src);
    ASSERT_EQ(dst.data_type(), STRING_T);
    ASSERT_EQ(dst.strings(), std::vector<std::string>({"foo", "bar"}));
}

/// @brief it should keep the fractional part of float values when the scalar is an
/// integer.
TEST(TestSeriesInplace, IntegerScalarKeepsFloatFractions) {
    Series added(std::vector<float>{1.5f, 2.5f});
    added.add_inplace(1);
    ASSERT_EQ(added.values<float>(), std::vector<float>({2.5f, 3.5f}));
    Series subtracted(std::vector<float>{1.5f, 2.5f});
    subtracted.sub_inplace(1);
    ASSERT_EQ(subtracted.values<float>(), std::vector<float>({0.5f, 1.5f}));
    Series multiplied(std::vector<float>{1.5f, 2.5f});
    multiplied.multiply_inplace(2);
    ASSERT_EQ(multiplied.values<float>(), std::vector<float>({3.0f, 5.0f}));
    Series divided(std::vector<float>{1.5f, 2.5f});
    divided.divide_inplace(2);
    ASSERT_EQ(divided.values<float>(), std::vector<float>({0.75f, 1.25f}));
}

/// @brief it should keep the fractional part of float values in scalar operators
/// when the scalar is an integer.
TEST(TestSeriesOperators, IntegerScalarKeepsFloatFractions) {
    const Series s(std::vector<double>{1.5, 2.5});
    ASSERT_EQ((s + 1).values<double>(), std::vector<double>({2.5, 3.5}));
    ASSERT_EQ((s - 1).values<double>(), std::vector<double>({0.5, 1.5}));
    ASSERT_EQ((s * 2).values<double>(), std::vector<double>({3.0, 5.0}));
    ASSERT_EQ((s / 2).values<double>(), std::vector<double>({0.75, 1.25}));
    ASSERT_EQ((s % 2).values<double>(), std::vector<double>({1.5, 0.5}));
    ASSERT_EQ((4 - s).values<double>(), std::vector<double>({2.5, 1.5}));
    ASSERT_EQ((15 / s).values<double>(), std::vector<double>({10.0, 6.0}));
    ASSERT_EQ((5 % s).values<double>(), std::vector<double>({0.5, 0.0}));
}

/// @brief it should throw instead of trapping when an integer series is divided by a
/// scalar that truncates to zero.
TEST(TestSeriesOperators, IntegerSeriesZeroDivisorThrows) {
    Series s(std::vector<int32_t>{4, 6});
    ASSERT_THROW(s.divide_inplace(0.5), std::runtime_error);
    ASSERT_THROW(s / 0.5, std::runtime_error);
    ASSERT_THROW(s % 0.5, std::runtime_error);
    const Series zero(std::vector<int32_t>{1, 0});
    ASSERT_THROW(1.0 / zero, std::runtime_error);
    ASSERT_THROW(1.0 % zero, std::runtime_error);
}

/// @brief it should throw instead of trapping when an integer series is divided by a
/// series that holds a zero.
TEST(TestSeriesOperators, IntegerSeriesZeroSeriesDivisorThrows) {
    const Series s(std::vector<int32_t>{4, 6});
    const Series zero(std::vector<int32_t>{2, 0});
    ASSERT_THROW(s / zero, std::runtime_error);
    ASSERT_THROW(s % zero, std::runtime_error);
}

/// @brief it should apply a floating-point scalar to an integer series using
/// integer arithmetic.
TEST(TestSeriesOperators, FloatScalarOnIntegerSeries) {
    const Series s(std::vector<int32_t>{4, 6});
    ASSERT_EQ((s + 1.5).values<int32_t>(), std::vector<int32_t>({5, 7}));
    ASSERT_EQ((s / 2.5).values<int32_t>(), std::vector<int32_t>({2, 3}));
}

/// @brief it should give a series no clock unless one is set.
TEST(SeriesTest, ClockDefaultsToZero) {
    const Series s(std::vector<float>{1, 2});
    ASSERT_EQ(s.clock, 0);
}

/// @brief it should carry the clock through copies, moves, and the proto form.
TEST(SeriesTest, ClockKeptByDerivedSeries) {
    Series s(std::vector<float>{1, 2, 3});
    s.clock = 5;
    ASSERT_EQ(s.deep_copy().clock, 5);
    ASSERT_EQ(s.shallow_copy().clock, 5);
    ASSERT_EQ(s.last().clock, 5);
    Series dst(FLOAT32_T, 3);
    dst.copy_from(s);
    ASSERT_EQ(dst.clock, 5);
    const auto pb = s.to_proto();
    ASSERT_EQ(pb.clock(), 5);
    ASSERT_EQ(ASSERT_NIL_P(Series::from_proto(pb)).clock, 5);
    Series moved = std::move(dst);
    ASSERT_EQ(moved.clock, 5);
    Series assigned(FLOAT32_T, 1);
    assigned = std::move(moved);
    ASSERT_EQ(assigned.clock, 5);
}

/// @brief it should carry the unit through copies, moves, and the proto form.
TEST(SeriesTest, UnitKeptByDerivedSeries) {
    Series s(std::vector<float>{1, 2, 3});
    ASSERT_EQ(s.unit_key, 0);
    s.unit_key = 5;
    ASSERT_EQ(s.deep_copy().unit_key, 5);
    ASSERT_EQ(s.shallow_copy().unit_key, 5);
    ASSERT_EQ(s.last().unit_key, 5);
    Series dst(FLOAT32_T, 3);
    dst.copy_from(s);
    ASSERT_EQ(dst.unit_key, 5);
    const auto pb = s.to_proto();
    ASSERT_EQ(pb.unit_key(), 5);
    ASSERT_EQ(ASSERT_NIL_P(Series::from_proto(pb)).unit_key, 5);
    Series moved = std::move(dst);
    ASSERT_EQ(moved.unit_key, 5);
    Series assigned(FLOAT32_T, 1);
    assigned = std::move(moved);
    ASSERT_EQ(assigned.unit_key, 5);
}

/// @brief it should carry the alignment multiple through copies, moves, and the proto
/// form.
TEST(SeriesTest, AlignmentMultipleKeptByDerivedSeries) {
    Series s(std::vector<float>{1, 2, 3});
    ASSERT_EQ(s.alignment_multiple, 0);
    s.alignment_multiple = 4;
    ASSERT_EQ(s.deep_copy().alignment_multiple, 4);
    ASSERT_EQ(s.shallow_copy().alignment_multiple, 4);
    ASSERT_EQ(s.last().alignment_multiple, 4);
    Series dst(FLOAT32_T, 3);
    dst.copy_from(s);
    ASSERT_EQ(dst.alignment_multiple, 4);
    const auto pb = s.to_proto();
    ASSERT_EQ(pb.alignment_multiple(), 4);
    ASSERT_EQ(ASSERT_NIL_P(Series::from_proto(pb)).alignment_multiple, 4);
    Series moved = std::move(dst);
    ASSERT_EQ(moved.alignment_multiple, 4);
    Series assigned(FLOAT32_T, 1);
    assigned = std::move(moved);
    ASSERT_EQ(assigned.alignment_multiple, 4);
}
}
