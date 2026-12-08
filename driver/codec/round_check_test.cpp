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
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/icd/types.gen.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/codec/binary.h"
#include "driver/codec/json.h"

namespace driver::codec {
namespace {
constexpr double NaN = std::numeric_limits<double>::quiet_NaN();
constexpr double INF = std::numeric_limits<double>::infinity();

/// @brief returns an encoder of one JSON field at /v whose channel is a float64.
template<typename Field>
JSONEncoder json_encoder(const double scale = 1, const double offset = 0) {
    Field f;
    f.key = x::uuid::create();
    f.name = "v";
    f.pointer = "/v";
    f.scale = scale;
    f.offset = offset;
    synnax::icd::JSONPayload payload;
    payload.fields.emplace_back(f);
    return ASSERT_NIL_P(
        JSONEncoder::create(
            {.name = "m",
             .payload = payload,
             .bindings = {{.field = f.key, .data_type = x::telem::FLOAT64_T}}}
        )
    );
}

/// @brief returns an encoder of one 8-bit binary field whose channel is a float64.
template<typename Field>
BinaryEncoder binary_encoder(const double scale = 1) {
    Field f;
    f.key = x::uuid::create();
    f.name = "v";
    f.start_bit = 0;
    f.bit_length = 8;
    f.scale = scale;
    synnax::icd::BinaryPayload payload;
    payload.fields.emplace_back(f);
    return ASSERT_NIL_P(
        BinaryEncoder::create(
            {.name = "m",
             .payload = payload,
             .bindings = {{.field = f.key, .data_type = x::telem::FLOAT64_T}}}
        )
    );
}

/// @brief returns the text of /v in the document that enc writes for v, or the error.
std::pair<std::string, x::errors::Error> json_text(JSONEncoder &enc, const double v) {
    std::vector<x::telem::Series> samples;
    samples.emplace_back(v);
    std::vector<std::uint8_t> payload;
    if (auto err = enc.encode(samples, payload)) return {"", err};
    const auto doc = nlohmann::json::parse(std::string(payload.begin(), payload.end()));
    return {doc.at("v").dump(), x::errors::NIL};
}

/// @brief returns the byte that enc writes for v, or the error.
std::pair<std::uint8_t, x::errors::Error>
binary_byte(BinaryEncoder &enc, const double v) {
    std::vector<x::telem::Series> samples;
    samples.emplace_back(v);
    std::vector<std::uint8_t> payload;
    if (auto err = enc.encode(samples, payload)) return {0, err};
    EXPECT_EQ(payload.size(), 1);
    return {payload.at(0), x::errors::NIL};
}
}

/// @brief a JSON integer field rounds half away from zero, as Go's math.Round does.
TEST(RoundCheck, JSONIntegerRoundsToNearest) {
    auto enc = json_encoder<synnax::icd::IntegerJSONField>();
    const std::vector<std::pair<double, std::string>> cases = {
        {1.5, "2"},
        {2.5, "3"},
        {-1.5, "-2"},
        {-2.5, "-3"},
        {-0.5, "-1"},
        {0.49999999999999994, "0"},
        {1.4999999999999998, "1"},
        {-0.4, "0"},
        {2.0, "2"},
        {4503599627370497.0, "4503599627370497"},
    };
    for (const auto &[v, want]: cases) {
        const auto [text, err] = json_text(enc, v);
        ASSERT_FALSE(err) << v << ": " << err;
        EXPECT_EQ(text, want) << v;
    }
}

/// @brief a JSON unsigned field takes a value that rounds to 0 and refuses one that
/// rounds below it.
TEST(RoundCheck, JSONUnsignedRoundsBeforeTheRangeCheck) {
    auto enc = json_encoder<synnax::icd::UnsignedJSONField>();
    const auto [zero, err] = json_text(enc, -0.4);
    ASSERT_FALSE(err) << err;
    EXPECT_EQ(zero, "0");
    const auto [half, half_err] = json_text(enc, 0.5);
    ASSERT_FALSE(half_err) << half_err;
    EXPECT_EQ(half, "1");
    for (const double v: {-0.5, -1.0, NaN, INF, -INF, 0x1p64}) {
        const auto [text, refused] = json_text(enc, v);
        EXPECT_TRUE(refused.matches(x::errors::VALIDATION)) << v << ": " << text;
    }
}

/// @brief a JSON integer field refuses NaN, infinity, and 2^63.
TEST(RoundCheck, JSONIntegerRefusesNonFiniteAndOverflow) {
    auto enc = json_encoder<synnax::icd::IntegerJSONField>();
    for (const double v: {NaN, INF, -INF, 0x1p63, -0x1p64}) {
        const auto [text, err] = json_text(enc, v);
        EXPECT_TRUE(err.matches(x::errors::VALIDATION)) << v << ": " << text;
    }
    const auto [min, err] = json_text(enc, -0x1p63);
    ASSERT_FALSE(err) << err;
    EXPECT_EQ(min, "-9223372036854775808");
}

/// @brief a scaled JSON integer field rounds the raw value, not the scaled one.
TEST(RoundCheck, JSONScaledIntegerRoundsTheRawValue) {
    auto enc = json_encoder<synnax::icd::IntegerJSONField>(0.5, 1);
    const std::vector<std::pair<double, std::string>> cases = {
        {1.75, "2"},
        {1.5, "1"},
        {0.25, "-2"},
        {0.75, "-1"},
    };
    for (const auto &[v, want]: cases) {
        const auto [text, err] = json_text(enc, v);
        ASSERT_FALSE(err) << v << ": " << err;
        EXPECT_EQ(text, want) << v;
    }
}

/// @brief an 8-bit signed binary field rounds half away from zero and refuses a value
/// that rounds past its bits.
TEST(RoundCheck, BinarySignedRoundsToNearestWithinBits) {
    auto enc = binary_encoder<synnax::icd::IntegerBinaryField>();
    const std::vector<std::pair<double, std::uint8_t>> cases = {
        {1.5, 2},
        {-1.5, 0xFE},
        {2.5, 3},
        {127.4, 127},
        {-128.4, 0x80},
        {-0.4, 0},
    };
    for (const auto &[v, want]: cases) {
        const auto [b, err] = binary_byte(enc, v);
        ASSERT_FALSE(err) << v << ": " << err;
        EXPECT_EQ(b, want) << v;
    }
    for (const double v: {127.5, -128.5, NaN, INF, -INF}) {
        const auto [b, err] = binary_byte(enc, v);
        EXPECT_TRUE(err.matches(x::errors::VALIDATION)) << v << ": " << int{b};
    }
}

/// @brief an 8-bit unsigned binary field takes 255.4 and -0.4 and refuses 255.5 and
/// -0.5.
TEST(RoundCheck, BinaryUnsignedRoundsToNearestWithinBits) {
    auto enc = binary_encoder<synnax::icd::UnsignedBinaryField>();
    for (const auto &[v, want]: std::vector<std::pair<double, std::uint8_t>>{
             {255.4, 255},
             {-0.4, 0},
             {0.5, 1},
         }) {
        const auto [b, err] = binary_byte(enc, v);
        ASSERT_FALSE(err) << v << ": " << err;
        EXPECT_EQ(b, want) << v;
    }
    for (const double v: {255.5, -0.5, NaN}) {
        const auto [b, err] = binary_byte(enc, v);
        EXPECT_TRUE(err.matches(x::errors::VALIDATION)) << v << ": " << int{b};
    }
}

/// @brief a scaled binary field rounds the raw value: at scale 0.5, 0.75 is a raw 1.5,
/// which sends 2.
TEST(RoundCheck, BinaryScaledRoundsTheRawValue) {
    auto enc = binary_encoder<synnax::icd::IntegerBinaryField>(0.5);
    const auto [b, err] = binary_byte(enc, 0.75);
    ASSERT_FALSE(err) << err;
    EXPECT_EQ(b, 2);
    const auto [past, past_err] = binary_byte(enc, 63.75);
    EXPECT_TRUE(past_err.matches(x::errors::VALIDATION)) << int{past};
}
}
