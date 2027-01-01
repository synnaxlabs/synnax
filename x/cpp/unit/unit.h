// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cmath>
#include <cstdint>
#include <optional>
#include <string>

#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/unit/types.gen.h"

namespace x::unit {
/// @brief the key of the unit of samples whose unit nobody knows, or that have none
/// after their channel lost its unit. Readers take their numbers as they are.
constexpr std::uint16_t UNKNOWN_KEY = 65535;

/// @brief the key of the unit of samples that the Core converted to a unit that their
/// channel never had.
constexpr std::uint16_t NAMED_KEY = 65534;

/// @brief finds the unit that text names, by its symbol or an alias. The Core stores
/// the symbol of each unit that it knows, so this reads no other way to write one.
/// @returns the unit, or nullptr when text names none.
[[nodiscard]] const Unit *find(const std::string &text);

/// @returns true when samples of dt can have a unit. Every number type can. Text, a
/// boolean, and a timestamp measure nothing.
[[nodiscard]] bool measures(const telem::DataType &dt);

/// @brief turns values in one unit into another unit.
class Conversion {
    /// @brief how far stray digits can move an answer, as a share of its size. Over each
    /// pair of units, they moved no round answer by more than 4e-16.
    static constexpr double MAX_STRAY = 1e-15;
    /// @brief the ratio of the two sizes. One number for both would add stray digits to
    /// a round answer, such as 3 ft in inches.
    double up, down;
    /// @brief the zeros of the two units, or 0 when the ratio alone converts.
    double from, to;
    /// @brief how far apart the two zeros are, in the new unit.
    double offset;

    Conversion(double up, double down, double from, double to, double offset);

    /// @returns v in the new unit, with stray digits.
    [[nodiscard]] double raw(const double v) const {
        return (v - this->from) * this->up / this->down + this->to;
    }

    /// @brief does what value does for a float32 sample, which is only near a number
    /// such as 4.2. The answer is the whole number when that one is the same sample in
    /// the old unit.
    [[nodiscard]] double value32(const double v) const {
        const auto next = this->raw(v);
        const auto whole = std::nearbyint(next);
        const auto back = (whole - this->to) * this->down / this->up + this->from;
        return static_cast<float>(back) == static_cast<float>(v) ? whole : next;
    }

public:
    /// @returns the conversion of values in the unit from into the unit to, or
    /// std::nullopt when the two measure different quantities, such as psi and psig.
    [[nodiscard]] static std::optional<Conversion>
    between(const Unit &from, const Unit &to);

    /// @returns v in the new unit. An answer that is a whole number has no stray digits,
    /// so 4.1 bar is 410 kPa, and not 409.99999999999994, which an integer cuts to 409.
    [[nodiscard]] double value(const double v) const {
        const auto next = this->raw(v);
        const auto whole = std::nearbyint(next);
        const auto stray = MAX_STRAY * (std::abs(whole) + this->offset);
        return std::abs(next - whole) <= stray ? whole : next;
    }

    /// @returns s with its samples in the new unit, in a new buffer. A float32 series
    /// stays float32, and any other number type becomes float64, so no fraction is
    /// lost. A series of a type that measures nothing comes back as it is. The unit_key
    /// of s stays the same.
    [[nodiscard]] telem::Series series(const telem::Series &s) const;
};
}
