// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <functional>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/data_type.h"

namespace x::telem {
class DataTypeTests : public ::testing::Test {};

struct TypeTestCase {
    DataType expected;
    std::function<DataType()> inferFn;
};

class DataTypeInferTest : public testing::TestWithParam<TypeTestCase> {};

/// @brief it should infer the correct data type for built-in types.
TEST_P(DataTypeInferTest, testInferBuiltinTypes) {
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
        TypeTestCase{TIMESTAMP_T, []() { return DataType::infer<Timestamp>(); }},
        TypeTestCase{STRING_T, []() { return DataType::infer<std::string>(); }}
    )
);

/// @brief it should allow overriding the inferred data type.
TEST(DataTypeTests, testInferOverride) {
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
    ASSERT_EQ(VIDEO_T.density(), 0);
    ASSERT_EQ(BOOLEAN_T.density(), 1);
}

/// @brief it should identify variable-length data types.
TEST(DataTypeTests, testIsVariable) {
    ASSERT_TRUE(STRING_T.is_variable());
    ASSERT_TRUE(JSON_T.is_variable());
    ASSERT_TRUE(VIDEO_T.is_variable());
    ASSERT_FALSE(FLOAT32_T.is_variable());
    ASSERT_FALSE(INT64_T.is_variable());
    ASSERT_FALSE(BOOLEAN_T.is_variable());
}

/// @brief it should identify the integer and floating point number types.
TEST(DataTypeTests, testIsNumber) {
    for (const auto &dt:
         {FLOAT64_T,
          FLOAT32_T,
          INT64_T,
          INT32_T,
          INT16_T,
          INT8_T,
          UINT64_T,
          UINT32_T,
          UINT16_T,
          UINT8_T})
        EXPECT_TRUE(dt.is_number()) << dt.name();
    for (const auto &dt:
         {TIMESTAMP_T,
          UUID_T,
          STRING_T,
          JSON_T,
          BYTES_T,
          BOOLEAN_T,
          VIDEO_T,
          DataType()})
        EXPECT_FALSE(dt.is_number()) << dt.name();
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

/// @brief it should throw when inferring the data type of an unknown C++ type.
TEST(DataTypeTests, testInferUnknownType) {
    struct Unknown {};
    ASSERT_THROW(DataType::infer<Unknown>(), std::runtime_error);
}

/// @brief it should cast a sample value to each fixed-size integer type.
TEST(DataTypeTests, testCastIntegerTypes) {
    const SampleValue v = 42.0;
    ASSERT_EQ(std::get<int32_t>(INT32_T.cast(v)), 42);
    ASSERT_EQ(std::get<int16_t>(INT16_T.cast(v)), 42);
    ASSERT_EQ(std::get<int8_t>(INT8_T.cast(v)), 42);
    ASSERT_EQ(std::get<uint32_t>(UINT32_T.cast(v)), 42);
    ASSERT_EQ(std::get<uint16_t>(UINT16_T.cast(v)), 42);
}

/// @brief it should cast a sample value to a timestamp.
TEST(DataTypeTests, testCastTimestamp) {
    const SampleValue v = static_cast<int64_t>(42);
    ASSERT_EQ(std::get<Timestamp>(TIMESTAMP_T.cast(v)), Timestamp(42));
}

/// @brief it should cast timestamps and strings to booleans.
TEST(DataTypeTests, testCastBooleanFromTimestampAndString) {
    ASSERT_EQ(std::get<uint8_t>(BOOLEAN_T.cast(SampleValue(Timestamp(5)))), 1);
    ASSERT_EQ(std::get<uint8_t>(BOOLEAN_T.cast(SampleValue(Timestamp(0)))), 0);
    ASSERT_EQ(std::get<uint8_t>(BOOLEAN_T.cast(SampleValue(std::string("a")))), 1);
    ASSERT_EQ(std::get<uint8_t>(BOOLEAN_T.cast(SampleValue(std::string()))), 0);
}

/// @brief it should throw when casting to an unknown data type.
TEST(DataTypeTests, testCastUnknownType) {
    const auto dt = DataType("unknown");
    ASSERT_THROW(static_cast<void>(dt.cast(SampleValue(1.0))), std::runtime_error);
}
}
