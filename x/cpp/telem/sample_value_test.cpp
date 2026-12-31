// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <limits>
#include <string>

#include "gtest/gtest.h"

#include "x/cpp/telem/sample_value.h"

namespace x::telem {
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
TEST(ToStringTests, testTimestampConversion) {
    const SampleValue value = Timestamp(1234567890123456789);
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

    const SampleValue zero_timestamp = Timestamp(0);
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

/// @brief it should convert a Timestamp SampleValue to protobuf.
TEST(ProtoConversionTests, testToProtoTimestamp) {
    const SampleValue sv = Timestamp(1234567890);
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
}
