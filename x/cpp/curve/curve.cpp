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
#include <ranges>
#include <span>
#include <variant>
#include <vector>

#include "x/cpp/curve/curve.h"

namespace x::curve {
namespace {
/// @brief returns the value of reading on the straight lines between points, which
/// holds the first or the last value outside of them.
double interpolate(const std::vector<Breakpoint> &points, const double reading) {
    if (std::isnan(reading)) return reading;
    if (reading <= points.front().pre_scaled) return points.front().scaled;
    if (reading >= points.back().pre_scaled) return points.back().scaled;
    const auto
        hi = std::ranges::upper_bound(points, reading, {}, &Breakpoint::pre_scaled);
    const auto lo = hi - 1;
    const double t = (reading - lo->pre_scaled) / (hi->pre_scaled - lo->pre_scaled);
    return lo->scaled + t * (hi->scaled - lo->scaled);
}

void evaluate_curve(const LinearCurve &c, const std::span<double> readings) {
    for (auto &r: readings)
        r = c.slope * r + c.offset;
}

void evaluate_curve(const MapCurve &c, const std::span<double> readings) {
    const double from = c.pre_scaled.lower;
    const double width = c.pre_scaled.upper - from;
    const double to = c.scaled.lower;
    const double rise = c.scaled.upper - to;
    for (auto &r: readings)
        r = (r - from) / width * rise + to;
}

void evaluate_curve(const TableCurve &c, const std::span<double> readings) {
    for (auto &r: readings)
        r = interpolate(c.breakpoints, r);
}

void evaluate_curve(const PolynomialCurve &c, const std::span<double> readings) {
    for (auto &r: readings) {
        double value = 0;
        for (const double coeff: std::views::reverse(c.coeffs))
            value = value * r + coeff;
        r = value;
    }
}
}

void evaluate(const Curve &curve, const std::span<double> readings) {
    std::visit([&](const auto &c) { evaluate_curve(c, readings); }, curve);
}
}
