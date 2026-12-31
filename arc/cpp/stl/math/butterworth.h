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
#include <cstddef>
#include <cstdint>
#include <numbers>
#include <span>

namespace arc::stl::math {
/// @brief the product of a cutoff and a sample period at and above which the cutoff
/// is near the Nyquist frequency.
inline constexpr double NYQUIST_RATIO = 0.49;
/// @brief the highest order of a filter. The Go runtime says why.
inline constexpr int64_t MAX_FILTER_ORDER = 8;

/// @brief OnePole is a first-order section. low is its low-pass output, and high is the
/// input minus low.
struct OnePole {
    double low = 0;
    double high = 0;

    /// @brief folds x into the section with the warped step g, and returns the
    /// high-pass or the low-pass output.
    double next(const double x, const double g, const bool pass_high) {
        this->low = (this->low + g * (this->high + x)) / (1 + g);
        this->high = x - this->low;
        return pass_high ? this->high : this->low;
    }
};

/// @brief TwoPole is a second-order section in state-variable form. It keeps its
/// outputs and not products with a step, so each step can have its own length.
struct TwoPole {
    double low = 0;
    double band = 0;
    double high = 0;
    /// @brief the inverse of the quality factor.
    double damping = 0;
    /// @brief 1 / (1 + g * (g + damping)) for the current warped step g.
    double gain = 0;

    /// @brief folds x into the section with the warped step g, and returns the
    /// high-pass or the low-pass output.
    double next(const double x, const double g, const bool pass_high) {
        const double band_part = this->band + g * this->high;
        const double low_part = this->low + g * this->band;
        this->band = this->gain * (band_part + g * (x - low_part));
        this->low = low_part + g * this->band;
        this->high = x - this->damping * this->band - this->low;
        return pass_high ? this->high : this->low;
    }
};

/// @brief Butterworth is a low-pass or high-pass Butterworth filter of an order above
/// 1. It integrates each step with the trapezoidal rule. No step length can make it
/// unstable.
class Butterworth {
    int64_t order = 0;
    /// @brief the product of the cutoff and the time step that g and the gains are for.
    double step = 0;
    /// @brief the warped step, tan(pi * step).
    double g = 0;
    /// @brief in use for an odd order.
    OnePole one;
    std::array<TwoPole, MAX_FILTER_ORDER / 2> two;

    [[nodiscard]] std::span<TwoPole> sections() {
        return std::span(this->two).first(static_cast<size_t>(this->order / 2));
    }

public:
    /// @brief puts the filter at rest at the input x, and returns the output.
    double start(double x, const int64_t new_order, const bool pass_high) {
        *this = Butterworth();
        this->order = new_order;
        if (new_order % 2 == 1) {
            this->one.low = x;
            if (pass_high) x = 0;
        }
        // The most damped section is first, which keeps the values between the sections
        // small.
        auto n = new_order / 2;
        for (auto &section: this->sections()) {
            const double angle = std::numbers::pi * static_cast<double>(2 * n - 1) /
                                 static_cast<double>(2 * new_order);
            section.low = x;
            section.damping = 2 * std::sin(angle);
            if (pass_high) x = 0;
            n--;
        }
        return x;
    }

    /// @brief folds x, sampled dt seconds after the last sample, into the filter at the
    /// cutoff fc, and returns the output. A cutoff near the Nyquist frequency of the
    /// step moves down to NYQUIST_RATIO of its rate.
    double next(double x, const double fc, const double dt, const bool pass_high) {
        const auto active = this->sections();
        if (const double s = std::min(fc * dt, NYQUIST_RATIO); s != this->step) {
            this->step = s;
            this->g = std::tan(std::numbers::pi * s);
            for (auto &section: active)
                section.gain = 1 / (1 + this->g * (this->g + section.damping));
        }
        if (this->order % 2 == 1) x = this->one.next(x, this->g, pass_high);
        for (auto &section: active)
            x = section.next(x, this->g, pass_high);
        return x;
    }
};
}
