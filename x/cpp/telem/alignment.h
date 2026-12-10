// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>

namespace x::telem {
// Alignment is the position of a sample in an array of arrays: a domain index, which
// selects the array, and a sample index, which selects the sample in it. The 15th
// sample of the second array is Alignment(1, 14). One number that counts the samples of
// the arrays before it needs the size of each array, which is not always known.
// Alignment packs both indexes into a uint64, so in one domain a larger value comes
// after a smaller one. Domains have no order in time: a stream can step to a lower one.
class Alignment {
    std::uint64_t value;

public:
    explicit Alignment(const std::uint64_t value = 0): value(value) {}

    Alignment(const std::uint32_t domain_index, const std::uint32_t sample_index):
        value(static_cast<std::uint64_t>(domain_index) << 32 | sample_index) {}

    /// @returns the value of the Alignment as a uint64_t.
    [[nodiscard]] std::uint64_t uint64() const { return this->value; }

    /// @returns the domain index of the Alignment. This is the index in
    /// the array of arrays.
    [[nodiscard]] std::uint32_t domain_index() const {
        return static_cast<uint32_t>(this->value >> 32);
    }

    /// @returns the sample index of the Alignment. This is the index
    /// inside a particular array.
    [[nodiscard]] std::uint32_t sample_index() const {
        return static_cast<uint32_t>(this->value);
    }

    bool operator==(const Alignment &other) const { return value == other.value; }

    bool operator!=(const Alignment &other) const { return value != other.value; }

    bool operator==(const std::uint64_t &other) const { return value == other; }

    bool operator!=(const std::uint64_t &other) const { return value != other; }

    Alignment operator+(const Alignment &other) const {
        return Alignment(value + other.value);
    }

    Alignment &operator+=(const Alignment &other) {
        value += other.value;
        return *this;
    }

    Alignment operator-(const Alignment &other) const {
        return Alignment(value - other.value);
    }

    Alignment &operator-=(const Alignment &other) {
        value -= other.value;
        return *this;
    }
};
}
