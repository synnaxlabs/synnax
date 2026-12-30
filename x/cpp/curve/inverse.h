// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <optional>
#include <utility>

#include "x/cpp/curve/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/spatial/types.gen.h"

namespace x::curve {
/// @brief a curve used backwards over a range of readings: it turns a value into the
/// reading that gives it, such as a command into the volts of an analog output.
class Inverse {
    Curve curve;
    spatial::ClosedBounds readings;
    /// @brief the value at the lower end of readings.
    double at_lower;
    /// @brief the value at the upper end of readings.
    double at_upper;

    Inverse(Curve curve, spatial::ClosedBounds readings);

public:
    /// @param curve the curve, as parse_curve or curve_from_proto returns it with no
    /// error.
    /// @param readings the range that every reading stays in. A table that ends inside
    /// of it narrows it to the points of the table.
    /// @returns errors::VALIDATION when the curve does not only rise or only fall over
    /// readings, because one value then has more than one reading, or none.
    static std::pair<Inverse, errors::Error>
    make(Curve curve, spatial::ClosedBounds readings);

    /// @returns the lowest and the highest value that a reading in the range gives.
    [[nodiscard]] spatial::ClosedBounds values() const;

    /// @returns the reading in the range that gives value, or nullopt when value is NaN
    /// or outside of values(). A value that is outside only by a rounding error gives
    /// the reading at the end.
    [[nodiscard]] std::optional<double> evaluate(double value) const;
};
}
