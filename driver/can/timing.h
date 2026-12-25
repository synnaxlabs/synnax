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
#include <optional>

namespace driver::can {
/// @brief BitTiming divides the clock of a CAN controller into one bit. A bit is a sync
/// quantum, then before quanta up to the sample point, then after quanta.
struct BitTiming {
    /// @brief prescaler is the number of clock cycles in a quantum.
    std::uint32_t prescaler = 0;
    std::uint32_t before = 0;
    std::uint32_t after = 0;
    /// @brief jump is the most quanta that the controller moves the sample point by, to
    /// follow the clock of another node.
    std::uint32_t jump = 0;

    bool operator==(const BitTiming &) const = default;
};

/// @brief TimingLimits are the bit timings that a CAN controller can run.
struct TimingLimits {
    /// @brief clock is the clock of the controller, in Hz.
    std::uint32_t clock = 0;
    std::uint32_t before_min = 1;
    std::uint32_t before_max = 0;
    std::uint32_t after_min = 1;
    std::uint32_t after_max = 0;
    std::uint32_t jump_max = 1;
    std::uint32_t prescaler_min = 1;
    std::uint32_t prescaler_max = 1;
    /// @brief prescaler_step is the difference between two prescalers.
    std::uint32_t prescaler_step = 1;
};

/// @brief FD_SAMPLE_POINT is the sample point of both phases of a CAN FD bus, in tenths
/// of a percent of the bit, as SAE J2284-4 sets it for 500 kbit/s and 2 Mbit/s.
constexpr std::uint32_t FD_SAMPLE_POINT = 800;

/// @returns the sample point of a classic bus at bitrate, in tenths of a percent of the
/// bit, as CiA 301 recommends it.
std::uint32_t classic_sample_point(std::uint32_t bitrate);

/// @returns true when a controller that runs at actual can talk to nodes at wanted, in
/// bits/s: they differ by 0.5% or less.
bool reaches(double actual, std::uint32_t wanted);

/// @returns the bit timing within limits that is closest to bitrate, in bits/s, and
/// then to sample_point, in tenths of a percent of the bit, with the most quanta.
/// Nothing when no bit timing reaches bitrate.
std::optional<BitTiming> bit_timing(
    const TimingLimits &limits,
    std::uint32_t bitrate,
    std::uint32_t sample_point
);
}
