// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <array>
#include <cmath>
#include <complex>
#include <cstddef>
#include <cstdint>
#include <numbers>
#include <span>

namespace arc::stl::math {
/// @brief the highest order of a filter. The Go runtime says why.
inline constexpr int64_t MAX_FILTER_ORDER = 8;

/// @brief Mode is the part of a filter that one pole of its upper half plane sets,
/// together with the conjugate of that pole.
struct Mode {
    std::complex<double> pole;
    /// @brief the factor of the state in the output.
    std::complex<double> weight;
    /// @brief how far the mode is from rest at the last input. It is 0 at rest.
    std::complex<double> state;
    /// @brief the factor of the state over the current step.
    std::complex<double> decay;
    /// @brief the factor of the change of the input over the current step.
    std::complex<double> drive;

    /// @brief sets the factors of the mode for a step, in radians at the cutoff.
    void prepare(const double step) {
        // decay - 1 loses its digits for a small step, so it comes first.
        const double grow = std::expm1(this->pole.real() * step);
        const double angle = this->pole.imag() * step / 2;
        const double sin = std::sin(angle), cos = std::cos(angle);
        const std::complex change(
            grow - 2 * (1 + grow) * sin * sin,
            2 * (1 + grow) * sin * cos
        );
        this->decay = 1.0 + change;
        // The pole is on the unit circle, so its conjugate is its inverse.
        this->drive = change * (std::conj(this->pole) / step);
    }
};

/// @brief Butterworth is a low-pass or high-pass Butterworth filter of an order above
/// 1. Each output is exact for an input that changes in a straight line from sample to
/// sample, so a step can have any length.
class Butterworth {
    int64_t order = 0;
    /// @brief the time step that the modes are ready for, in radians at the cutoff.
    double step = 0;
    /// @brief the last input.
    double input = 0;
    std::array<Mode, (MAX_FILTER_ORDER + 1) / 2> all;

    [[nodiscard]] std::span<Mode> modes() {
        return std::span(this->all).first(static_cast<size_t>((this->order + 1) / 2));
    }

public:
    /// @brief puts the filter at rest at the input x, and returns the output.
    double start(const double x, const int64_t new_order, const bool pass_high) {
        *this = Butterworth();
        this->order = new_order;
        this->input = x;
        const auto pole = [&](const int64_t k) {
            const double angle = std::numbers::pi *
                                 static_cast<double>(2 * k + new_order + 1) /
                                 static_cast<double>(2 * new_order);
            return std::polar(1.0, angle);
        };
        int64_t k = 0;
        for (auto &mode: this->modes()) {
            mode.pole = pole(k);
            // The weight is the residue of the filter at the pole, divided by the pole.
            mode.weight = 1.0 / mode.pole;
            for (int64_t j = 0; j < new_order; j++) {
                if (j != k) mode.weight /= mode.pole - pole(j);
                if (pass_high) mode.weight *= mode.pole;
            }
            // The real pole of an odd order has no conjugate.
            if (2 * k + 1 != new_order) mode.weight *= 2;
            k++;
        }
        return pass_high ? 0 : x;
    }

    /// @brief folds x, sampled dt seconds after the last sample, into the filter at the
    /// cutoff fc, and returns the output.
    double
    next(const double x, const double fc, const double dt, const bool pass_high) {
        const auto active = this->modes();
        // The bounds only keep an extreme cutoff from giving NaN.
        const double s = std::clamp(2 * std::numbers::pi * fc * dt, 1e-300, 1e300);
        if (s != this->step) {
            this->step = s;
            for (auto &mode: active)
                mode.prepare(s);
        }
        const double change = x - this->input;
        this->input = x;
        double out = pass_high ? 0 : x;
        for (auto &mode: active) {
            mode.state = mode.decay * mode.state + change * mode.drive;
            // A constant input would leave the state subnormal, which is slow on x86.
            if (std::abs(mode.state.real()) + std::abs(mode.state.imag()) < 1e-200)
                mode.state = 0;
            out += mode.weight.real() * mode.state.real() -
                   mode.weight.imag() * mode.state.imag();
        }
        return out;
    }
};
}
