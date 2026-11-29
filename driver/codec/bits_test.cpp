// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <limits>
#include <optional>
#include <random>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/icd/types.gen.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/codec/bits.h"

namespace driver::codec {
namespace {
namespace icd = synnax::icd;

icd::BinaryBaseField
field(const std::uint16_t start, const std::uint8_t length, const bool big) {
    icd::BinaryBaseField f;
    f.start_bit = start;
    f.bit_length = length;
    f.byte_order = big ? icd::BYTE_ORDER_BIG_ENDIAN : icd::BYTE_ORDER_LITTLE_ENDIAN;
    return f;
}

/// @brief Walker visits the bits of a field one at a time by the DBC rules: up from the
/// start bit for little-endian fields, and down through each byte from the start bit,
/// then on to bit 7 of the next byte, for big-endian fields.
struct Walker {
    std::size_t start;
    std::size_t length;
    bool big;

    /// @brief returns the payload position of each bit of the field, least significant
    /// first.
    [[nodiscard]] std::vector<std::size_t> positions() const {
        std::vector<std::size_t> out;
        if (!this->big) {
            for (std::size_t i = 0; i < this->length; i++)
                out.push_back(this->start + i);
            return out;
        }
        std::size_t pos = this->start;
        for (std::size_t i = 0; i < this->length; i++) {
            out.push_back(pos);
            pos = pos % 8 == 0 ? pos + 15 : pos - 1;
        }
        std::ranges::reverse(out);
        return out;
    }

    [[nodiscard]] std::size_t end() const {
        return std::ranges::max(this->positions()) / 8 + 1;
    }

    [[nodiscard]] std::uint64_t read(const std::vector<std::uint8_t> &payload) const {
        std::uint64_t raw = 0;
        const auto ps = this->positions();
        for (std::size_t i = 0; i < ps.size(); i++)
            raw |= static_cast<std::uint64_t>((payload[ps[i] / 8] >> (ps[i] % 8)) & 1)
                << i;
        return raw;
    }

    void write(std::vector<std::uint8_t> &payload, const std::uint64_t raw) const {
        const auto ps = this->positions();
        for (std::size_t i = 0; i < ps.size(); i++) {
            const auto mask = static_cast<std::uint8_t>(1U << (ps[i] % 8));
            if (((raw >> i) & 1) != 0)
                payload[ps[i] / 8] |= mask;
            else
                payload[ps[i] / 8] &= static_cast<std::uint8_t>(~mask);
        }
    }
};

/// @brief returns an integer binary field of kind F and the given bit length.
template<typename F>
icd::BinaryField integer_field(const std::uint8_t length) {
    F f;
    f.bit_length = length;
    return f;
}

icd::RawValue integer(const std::int64_t v) {
    return icd::IntegerRawValue{.value = v};
}

icd::RawValue unsigned_value(const std::uint64_t v) {
    return icd::UnsignedRawValue{.value = v};
}
}

/// @brief it should give the 64-bit two's complement bits of a value of either variant
/// that its field holds.
TEST(RawBits, GiveTwosComplementBits) {
    using Signed = icd::IntegerBinaryField;
    using Unsigned = icd::UnsignedBinaryField;
    constexpr auto max = std::numeric_limits<std::uint64_t>::max();
    EXPECT_EQ(raw_bits(integer_field<Signed>(8), integer(-1)), max);
    EXPECT_EQ(
        raw_bits(integer_field<Signed>(8), unsigned_value(127)),
        std::uint64_t{127}
    );
    EXPECT_EQ(raw_bits(integer_field<Unsigned>(8), integer(255)), std::uint64_t{255});
    EXPECT_EQ(
        raw_bits(integer_field<Unsigned>(32), unsigned_value(std::uint64_t{1} << 31)),
        std::uint64_t{1} << 31
    );
    EXPECT_EQ(raw_bits(integer_field<Unsigned>(64), unsigned_value(max)), max);
    EXPECT_EQ(
        raw_bits(
            integer_field<Signed>(64),
            integer(std::numeric_limits<std::int64_t>::min())
        ),
        std::uint64_t{1} << 63
    );
}

/// @brief it should give nothing for a value that its field cannot hold.
TEST(RawBits, RefuseValueFieldCannotHold) {
    using Signed = icd::IntegerBinaryField;
    using Unsigned = icd::UnsignedBinaryField;
    EXPECT_EQ(raw_bits(integer_field<Unsigned>(8), unsigned_value(256)), std::nullopt);
    EXPECT_EQ(raw_bits(integer_field<Unsigned>(8), integer(-1)), std::nullopt);
    EXPECT_EQ(raw_bits(integer_field<Signed>(8), integer(-129)), std::nullopt);
    EXPECT_EQ(raw_bits(integer_field<Signed>(8), unsigned_value(128)), std::nullopt);
    EXPECT_EQ(
        raw_bits(integer_field<Signed>(64), unsigned_value(std::uint64_t{1} << 63)),
        std::nullopt
    );
}

/// @brief it should give a value of either variant in decimal.
TEST(RawValue, ToStringInDecimal) {
    EXPECT_EQ(
        to_string(integer(std::numeric_limits<std::int64_t>::min())),
        "-9223372036854775808"
    );
    EXPECT_EQ(
        to_string(unsigned_value(std::numeric_limits<std::uint64_t>::max())),
        "18446744073709551615"
    );
}

/// @brief it should read and write the same bits as a walk of the DBC rules, for any
/// layout.
TEST(BitRange, MatchDBCWalk) {
    // NOLINTNEXTLINE(bugprone-random-generator-seed): a fixed seed repeats each run.
    std::mt19937_64 rng(6321);
    for (int trial = 0; trial < 20000; trial++) {
        const bool big = rng() % 2 == 0;
        const auto length = static_cast<std::uint8_t>(rng() % 64 + 1);
        const auto size = static_cast<std::size_t>(rng() % 16 + 9);
        const auto start = static_cast<std::uint16_t>(rng() % (size * 8));
        const Walker ref{.start = start, .length = length, .big = big};
        if (ref.end() > size) continue;
        SCOPED_TRACE(
            "start " + std::to_string(start) + ", length " + std::to_string(length) +
            (big ? ", big-endian" : ", little-endian")
        );
        const auto r = ASSERT_NIL_P(BitRange::create(field(start, length, big)));
        ASSERT_EQ(r.end(), ref.end());
        std::vector<std::uint8_t> payload(size);
        for (auto &b: payload)
            b = static_cast<std::uint8_t>(rng());
        const auto raw = ref.read(payload);
        ASSERT_EQ(r.read(payload.data()), raw);
        const auto shift = 64 - length;
        ASSERT_EQ(
            r.read_signed(payload.data()),
            static_cast<std::int64_t>(raw << shift) >> shift
        );
        const auto next = rng();
        auto written = payload;
        auto expected = payload;
        r.write(written.data(), next);
        ref.write(expected, next);
        ASSERT_EQ(written, expected);
    }
}
}
