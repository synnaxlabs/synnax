// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <iostream>

#include "x/cpp/json/json.h"
#include "x/cpp/telem/time_span.h"

namespace x::telem {
class Rate {
    double value;

public:
    [[nodiscard]] constexpr double hz() const { return this->value; }

    Rate() = default;

    constexpr explicit Rate(const int i): value(i) {}

    constexpr explicit Rate(const double i): value(i) {}

    constexpr explicit Rate(const TimeSpan period): value(1 / period.seconds()) {}

    constexpr bool operator==(const Rate &other) const { return value == other.value; }

    constexpr bool operator!=(const Rate &other) const { return value != other.value; }

    constexpr bool operator<(const Rate &other) const { return value < other.value; }

    constexpr bool operator>(const Rate &other) const { return value > other.value; }

    constexpr bool operator<=(const Rate &other) const { return value <= other.value; }

    constexpr bool operator>=(const Rate &other) const { return value >= other.value; }

    constexpr Rate operator+(const Rate &other) const {
        return Rate(value + other.value);
    }

    constexpr Rate operator-(const Rate &other) const {
        return Rate(value - other.value);
    }

    constexpr Rate operator*(const Rate &other) const {
        return Rate(value * other.value);
    }

    constexpr size_t operator/(const Rate &other) const {
        return static_cast<size_t>(value / other.value);
    }

    friend constexpr Rate operator+(const double &lhs, const Rate &rhs) {
        return Rate(lhs + rhs.value);
    }
    constexpr Rate operator+(const double &other) const { return Rate(value + other); }

    friend constexpr Rate operator-(const double &lhs, const Rate &rhs) {
        return Rate(lhs - rhs.value);
    }

    constexpr Rate operator-(const double &other) const { return Rate(value - other); }

    friend constexpr Rate operator*(const double &lhs, const Rate &rhs) {
        return Rate(lhs * rhs.value);
    }

    constexpr Rate operator*(const double &other) const { return Rate(value * other); }

    constexpr Rate operator/(const double &other) const { return Rate(value / other); }

    constexpr Rate operator/(const int &other) const {
        return Rate(value / static_cast<double>(other));
    }

    constexpr Rate operator/(const size_t &other) const {
        return Rate(value / static_cast<double>(other));
    }

    [[nodiscard]] TimeSpan period() const {
        return TimeSpan(std::llround(static_cast<double>(details::SECOND) / value));
    }

    friend std::ostream &operator<<(std::ostream &os, const Rate &r) {
        os << r.value << " Hz";
        return os;
    }

    friend void to_json(x::json::json &j, const Rate &r) { j = r.value; }

    friend void from_json(const x::json::json &j, Rate &r) {
        r = Rate(j.get<double>());
    }

    /// @brief converts the Rate to protobuf representation.
    [[nodiscard]] double to_proto() const { return this->value; }

    /// @brief creates a Rate from protobuf representation.
    static Rate from_proto(const double pb) { return Rate(pb); }
};

/// @brief a single hertz
inline constexpr Rate HERTZ = Rate(1);
/// @brief a single kilohertz
inline constexpr Rate KILOHERTZ = 1000 * HERTZ;
/// @brief a single megahertz
inline constexpr Rate MEGAHERTZ = 1000 * KILOHERTZ;
}
