// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <limits>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/sample_value.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/logix/address/address.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/value/value.h"

namespace driver::logix::value {
namespace {
using Bytes = std::vector<std::uint8_t>;
using x::telem::SampleValue;

/// @brief asserts that err refuses a tag with the given text.
void expect_refused(const x::errors::Error &err, const std::string &text) {
    EXPECT_TRUE(err.matches(errors::REFUSED));
    EXPECT_EQ(err.data(), text);
}
}

/// @brief it should name each type as Rockwell's tools do, with a data type that a
/// channel of a task can have.
TEST(Value, NamesAndDataTypes) {
    const std::vector<std::tuple<Type, std::string, x::telem::DataType>> cases{
        {Type::BOOL, "BOOL", x::telem::BOOLEAN_T},
        {Type::SINT, "SINT", x::telem::INT8_T},
        {Type::INT, "INT", x::telem::INT16_T},
        {Type::DINT, "DINT", x::telem::INT32_T},
        {Type::LINT, "LINT", x::telem::INT64_T},
        {Type::USINT, "USINT", x::telem::UINT8_T},
        {Type::UINT, "UINT", x::telem::UINT16_T},
        {Type::UDINT, "UDINT", x::telem::UINT32_T},
        {Type::ULINT, "ULINT", x::telem::UINT64_T},
        {Type::REAL, "REAL", x::telem::FLOAT32_T},
        {Type::LREAL, "LREAL", x::telem::FLOAT64_T},
        {Type::DWORD, "BOOL", x::telem::BOOLEAN_T},
    };
    for (const auto &[type, text, expected]: cases) {
        EXPECT_EQ(name(type), text);
        EXPECT_EQ(data_type(type), expected) << text;
        EXPECT_TRUE(is_channel_type(expected)) << text;
    }
}

/// @brief it should decode and encode the bytes of every type that holds one number.
TEST(Value, RoundTrip) {
    const std::vector<std::tuple<Type, Bytes, SampleValue>> cases{
        {Type::BOOL, {0xFF}, std::uint8_t{1}},
        {Type::BOOL, {0x00}, std::uint8_t{0}},
        {Type::SINT, {0x85}, std::int8_t{-123}},
        {Type::INT, {0x18, 0xFC}, std::int16_t{-1000}},
        {Type::DINT, {0x16, 0x02, 0x00, 0x00}, std::int32_t{534}},
        {Type::LINT,
         {0xFE, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF},
         std::int64_t{-2}},
        {Type::USINT, {0xFE}, std::uint8_t{254}},
        {Type::UINT, {0xFF, 0xFF}, std::uint16_t{65535}},
        {Type::UDINT, {0x00, 0x00, 0x00, 0x80}, std::uint32_t{2147483648}},
        {Type::ULINT,
         {0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80},
         std::uint64_t{9223372036854775809U}},
        {Type::REAL, {0x00, 0x00, 0x20, 0x40}, 2.5F},
        {Type::LREAL, {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x04, 0x40}, 2.5},
        {Type::DWORD, {0x02, 0x00, 0x00, 0x00}, std::uint32_t{2}},
    };
    for (const auto &[type, bytes, v]: cases) {
        SCOPED_TRACE(static_cast<int>(type));
        EXPECT_EQ(size(type), bytes.size());
        EXPECT_EQ(decode(type, bytes.data()), v);
        EXPECT_EQ(ASSERT_NIL_P(encode(type, v)), bytes);
        EXPECT_EQ(
            ASSERT_NIL_P(parse_type(Bytes{static_cast<std::uint8_t>(type), 0})),
            type
        );
    }
}

/// @brief it should take any nonzero BOOL as true.
TEST(Value, DecodeBool) {
    const Bytes one{0x01};
    EXPECT_EQ(decode(Type::BOOL, one.data()), SampleValue(std::uint8_t{1}));
}

/// @brief it should count the bits of an integer from the lowest one.
TEST(Value, DecodeBit) {
    const Bytes data{0x10, 0x00, 0x00, 0x80};
    EXPECT_TRUE(decode_bit(data.data(), 4));
    EXPECT_FALSE(decode_bit(data.data(), 5));
    EXPECT_TRUE(decode_bit(data.data(), 31));
}

/// @brief it should convert a command to the type of its tag.
TEST(Value, EncodeConverts) {
    EXPECT_EQ(ASSERT_NIL_P(encode(Type::INT, 7.9)), (Bytes{0x07, 0x00}));
    EXPECT_EQ(ASSERT_NIL_P(encode(Type::BOOL, 1.0F)), Bytes{0xFF});
    EXPECT_EQ(
        ASSERT_NIL_P(encode(Type::REAL, std::int32_t{-2})),
        (Bytes{0x00, 0x00, 0x00, 0xC0})
    );
}

/// @brief it should refuse a command that the type does not hold.
TEST(Value, EncodeOutOfRange) {
    expect_refused(
        encode(Type::SINT, std::int32_t{300}).second,
        "300 is out of range for a SINT tag"
    );
    expect_refused(
        encode(Type::UDINT, -1.0).second,
        "-1 is out of range for a UDINT tag"
    );
    expect_refused(
        encode(Type::BOOL, std::uint8_t{2}).second,
        "2 is out of range for a BOOL tag"
    );
    expect_refused(
        encode(Type::DINT, std::numeric_limits<double>::quiet_NaN()).second,
        "NaN is out of range for a DINT tag"
    );
    expect_refused(
        encode(Type::DINT, std::string("on")).second,
        "cannot convert the sample to int32"
    );
}

/// @brief it should take only 0 and 1 as a command to a bit.
TEST(Value, ToBit) {
    EXPECT_TRUE(ASSERT_NIL_P(to_bit(1.0)));
    EXPECT_FALSE(ASSERT_NIL_P(to_bit(std::uint8_t{0})));
    expect_refused(to_bit(0.5).second, "0.5 is out of range for a BOOL tag");
    expect_refused(
        to_bit(std::string("on")).second,
        "cannot convert the sample to float64"
    );
}

/// @brief it should refuse a tag that is not one number and say what to pick.
TEST(Value, ParseTypeErrors) {
    expect_refused(
        parse_type(Bytes{0xA0, 0x02, 0xCE, 0x0F}).second,
        "it is a STRING, and Synnax reads only numbers and BOOLs"
    );
    expect_refused(
        parse_type(Bytes{0xA0, 0x02, 0x34, 0x12}).second,
        "it is a structure: name one of its members, such as Motor.Speed"
    );
    const std::string unsupported = "Synnax does not support its type: pick a number "
                                    "or a BOOL";
    expect_refused(parse_type(Bytes{0xDA, 0x00}).second, unsupported);
    expect_refused(parse_type(Bytes{}).second, unsupported);
}

/// @brief it should refuse a bit or a missing index that the type does not allow.
TEST(Value, Check) {
    const auto at = [](const std::string &text) { return address::parse(text).first; };
    EXPECT_NIL(check(at("Speed"), Type::REAL));
    EXPECT_NIL(check(at("Status.31"), Type::DINT));
    EXPECT_NIL(check(at("Flags[33]"), Type::DWORD));
    expect_refused(
        check(at("Status.32"), Type::DINT),
        "it has no bit 32: the last bit of a DINT is 31"
    );
    expect_refused(
        check(at("Status.16"), Type::INT),
        "it has no bit 16: the last bit of an INT is 15"
    );
    expect_refused(
        check(at("Speed.4"), Type::REAL),
        "it is a REAL, which has no bits: remove the .4"
    );
    expect_refused(
        check(at("Flags[33].4"), Type::DWORD),
        "it is a BOOL, which has no bits: remove the .4"
    );
    expect_refused(
        check(at("Flags"), Type::DWORD),
        "it is an array of BOOLs: add an index, such as Flags[0]"
    );
}

/// @brief it should allow only channels of numbers and booleans.
TEST(Value, IsChannelType) {
    EXPECT_TRUE(is_channel_type(x::telem::BOOLEAN_T));
    EXPECT_TRUE(is_channel_type(x::telem::FLOAT32_T));
    EXPECT_FALSE(is_channel_type(x::telem::STRING_T));
    EXPECT_FALSE(is_channel_type(x::telem::TIMESTAMP_T));
}
}
