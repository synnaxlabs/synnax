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
    [[nodiscard]] double hz() const { return this->value; }

    Rate() = default;

    explicit Rate(const int i): value(i) {}

    explicit Rate(const double i): value(i) {}

    explicit Rate(const TimeSpan period): value(1 / period.seconds()) {}

    bool operator==(const Rate &other) const { return value == other.value; }

    bool operator!=(const Rate &other) const { return value != other.value; }

    bool operator<(const Rate &other) const { return value < other.value; }

    bool operator>(const Rate &other) const { return value > other.value; }

    bool operator<=(const Rate &other) const { return value <= other.value; }

    bool operator>=(const Rate &other) const { return value >= other.value; }

    Rate operator+(const Rate &other) const { return Rate(value + other.value); }

    Rate operator-(const Rate &other) const { return Rate(value - other.value); }

    Rate operator*(const Rate &other) const { return Rate(value * other.value); }

    size_t operator/(const Rate &other) const {
        return static_cast<size_t>(value / other.value);
    }

    friend Rate operator+(const double &lhs, const Rate &rhs) {
        return Rate(lhs + rhs.value);
    }
    Rate operator+(const double &other) const { return Rate(value + other); }

    friend Rate operator-(const double &lhs, const Rate &rhs) {
        return Rate(lhs - rhs.value);
    }

    Rate operator-(const double &other) const { return Rate(value - other); }

    friend Rate operator*(const double &lhs, const Rate &rhs) {
        return Rate(lhs * rhs.value);
    }

    Rate operator*(const double &other) const { return Rate(value * other); }

    Rate operator/(const double &other) const { return Rate(value / other); }

    Rate operator/(const int &other) const {
        return Rate(value / static_cast<double>(other));
    }

    Rate operator/(const size_t &other) const {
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
inline const auto HERTZ = Rate(1);
/// @brief a single kilohertz
inline const Rate KILOHERTZ = 1000 * HERTZ;
/// @brief a single megahertz
inline const Rate MEGAHERTZ = 1000 * KILOHERTZ;
}
