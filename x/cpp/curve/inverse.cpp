// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cmath>
#include <cstddef>
#include <functional>
#include <numeric>
#include <optional>
#include <utility>
#include <variant>
#include <vector>

#include "x/cpp/curve/curve.h"
#include "x/cpp/curve/inverse.h"
#include "x/cpp/curve/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/spatial/types.gen.h"

namespace x::curve {
namespace {
double value_at(const Curve &curve, double reading) {
    evaluate(curve, {&reading, 1});
    return reading;
}

/// @brief returns the reading from lower to upper that gives value, where the curve
/// rises or falls past value between the two.
double bisect(const Curve &curve, const double value, double lower, double upper) {
    const bool rises = value_at(curve, lower) < value_at(curve, upper);
    while (true) {
        const double middle = std::midpoint(lower, upper);
        const double at_middle = value_at(curve, middle);
        // The second test ends the search when no number lies between the two.
        if (at_middle == value || middle <= lower || middle >= upper) return middle;
        if ((at_middle < value) == rises)
            lower = middle;
        else
            upper = middle;
    }
}

/// @brief returns lower, each reading between lower and upper where the polynomial of
/// coeffs turns, and upper, in order.
std::vector<double>
turns_of(const std::vector<double> &coeffs, const double lower, const double upper) {
    std::vector turns{lower};
    if (coeffs.size() > 2) {
        PolynomialCurve slope;
        for (std::size_t i = 1; i < coeffs.size(); i++)
            slope.coeffs.push_back(static_cast<double>(i) * coeffs[i]);
        // Between two of its own turns, the slope is zero at one reading at most.
        const auto ends = turns_of(slope.coeffs, lower, upper);
        const Curve curve = std::move(slope);
        for (std::size_t i = 1; i < ends.size(); i++) {
            const double from = value_at(curve, ends[i - 1]);
            const double to = value_at(curve, ends[i]);
            if ((from < 0 && to > 0) || (from > 0 && to < 0))
                turns.push_back(bisect(curve, 0, ends[i - 1], ends[i]));
        }
    }
    turns.push_back(upper);
    return turns;
}

/// @brief returns the part of table from lower to upper, which are both inside of it.
TableCurve trim(const Curve &table, const double lower, const double upper) {
    TableCurve part{.breakpoints = {{lower, value_at(table, lower)}}};
    for (const auto &p: std::get<TableCurve>(table).breakpoints)
        if (p.pre_scaled > lower && p.pre_scaled < upper) part.breakpoints.push_back(p);
    part.breakpoints.push_back({upper, value_at(table, upper)});
    return part;
}

double reading_at(const LinearCurve &c, const double value) {
    return (value - c.offset) / c.slope;
}

double reading_at(const MapCurve &c, const double value) {
    const double width = c.pre_scaled.upper - c.pre_scaled.lower;
    const double rise = c.scaled.upper - c.scaled.lower;
    return (value - c.scaled.lower) / rise * width + c.pre_scaled.lower;
}
}

Inverse::Inverse(Curve curve, const spatial::ClosedBounds readings):
    curve(std::move(curve)),
    readings(readings),
    at_lower(value_at(this->curve, readings.lower)),
    at_upper(value_at(this->curve, readings.upper)) {}

std::pair<Inverse, errors::Error>
Inverse::make(Curve curve, spatial::ClosedBounds readings) {
    // The curve only rises, only falls, or is flat between each two of parts.
    std::vector parts{readings.lower, readings.upper};
    if (const auto *polynomial = std::get_if<PolynomialCurve>(&curve))
        parts = turns_of(polynomial->coeffs, readings.lower, readings.upper);
    else if (const auto *table = std::get_if<TableCurve>(&curve)) {
        const auto &points = table->breakpoints;
        readings.lower = std::max(readings.lower, points.front().pre_scaled);
        readings.upper = std::min(readings.upper, points.back().pre_scaled);
        if (readings.lower >= readings.upper)
            return {
                Inverse(std::move(curve), readings),
                errors::Error(
                    errors::VALIDATION,
                    "no part of the table is in the range"
                )
            };
        auto part = trim(curve, readings.lower, readings.upper);
        parts.clear();
        for (const auto &p: part.breakpoints)
            parts.push_back(p.pre_scaled);
        curve = std::move(part);
    }
    curve::evaluate(curve, parts);
    const bool rises = std::ranges::adjacent_find(parts, std::greater_equal{}) ==
                       parts.end();
    const bool falls = std::ranges::adjacent_find(parts, std::less_equal{}) ==
                       parts.end();
    Inverse inverse(std::move(curve), readings);
    if (rises || falls) return {std::move(inverse), errors::NIL};
    return {
        std::move(inverse),
        errors::Error(
            errors::VALIDATION,
            "the curve does not only rise or only fall in the range"
        )
    };
}

spatial::ClosedBounds Inverse::values() const {
    return {
        .lower = std::min(this->at_lower, this->at_upper),
        .upper = std::max(this->at_lower, this->at_upper),
    };
}

std::optional<double> Inverse::evaluate(const double value) const {
    const auto [lowest, highest] = this->values();
    const double slack = (highest - lowest) * 1e-9;
    if (std::isnan(value) || value < lowest - slack || value > highest + slack)
        return std::nullopt;
    const bool rises = this->at_lower < this->at_upper;
    if (rises ? value <= this->at_lower : value >= this->at_lower)
        return this->readings.lower;
    if (rises ? value >= this->at_upper : value <= this->at_upper)
        return this->readings.upper;
    double reading = 0;
    if (const auto *line = std::get_if<LinearCurve>(&this->curve))
        reading = reading_at(*line, value);
    else if (const auto *map = std::get_if<MapCurve>(&this->curve))
        reading = reading_at(*map, value);
    else if (const auto *table = std::get_if<TableCurve>(&this->curve)) {
        const auto hi = std::ranges::partition_point(
            table->breakpoints,
            [&](const Breakpoint &p) {
                return rises ? p.scaled < value : p.scaled > value;
            }
        );
        const auto lo = hi - 1;
        const double t = (value - lo->scaled) / (hi->scaled - lo->scaled);
        reading = lo->pre_scaled + t * (hi->pre_scaled - lo->pre_scaled);
    } else
        reading = bisect(
            this->curve,
            value,
            this->readings.lower,
            this->readings.upper
        );
    // The error of the math could put the reading past an end.
    return std::clamp(reading, this->readings.lower, this->readings.upper);
}
}
