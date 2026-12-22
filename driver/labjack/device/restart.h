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
#include <utility>

#include "x/cpp/loop/loop.h"
#include "x/cpp/telem/telem.h"

namespace driver::labjack::device {
/// @brief the register that counts TIMER_TICK periods since the device booted, as a
/// UINT32. A T7 has it from firmware 1.0071.
constexpr auto TIMER_REGISTER = "SYSTEM_TIMER_20HZ";
/// @brief the period of TIMER_REGISTER.
const auto TIMER_TICK = 50 * x::telem::MILLISECOND;

/// @brief one read of TIMER_REGISTER.
struct TimerReading {
    /// @brief the value of the register.
    std::uint32_t ticks;
    /// @brief the steady host time just before the request.
    x::loop::hs_clock::time_point sent;
    /// @brief the steady host time just after the response.
    x::loop::hs_clock::time_point received;
};

/// @brief finds a device restart from successive readings of the device timer. The
/// timer starts from 0 at boot, so after a restart it moved less than the host clock,
/// even when it already passed its value from before the restart.
class RestartDetector {
    /// @brief the last reading, or none before the first.
    std::optional<TimerReading> last;

    /// @brief returns how far the timer can differ from a host span with no restart.
    /// 250 ms covers the tick, and is less than the time that a T4 took to start its
    /// timer in a reboot (600 ms). The rest is 100 ppm of clock drift, ten times what a
    /// T4 showed over 18 days.
    static x::telem::TimeSpan margin(const x::telem::TimeSpan &span) {
        return 250 * x::telem::MILLISECOND + span / 10'000;
    }

public:
    /// @brief records a reading.
    /// @returns true if the device restarted after the reading before it. The first
    /// reading returns false.
    bool update(const TimerReading &reading) {
        const auto prev = std::exchange(this->last, reading);
        if (!prev.has_value()) return false;
        // Unsigned subtraction gives the right count when the timer wraps, which takes
        // 6.8 years.
        const std::uint32_t ticks = reading.ticks - prev->ticks;
        const auto moved = TIMER_TICK * static_cast<std::int64_t>(ticks);
        // The device reads its timer at an unknown time in each request.
        const auto shortest = x::telem::TimeSpan(reading.sent - prev->received);
        const auto longest = x::telem::TimeSpan(reading.received - prev->sent);
        if (moved < shortest - margin(shortest)) return true;
        // A lower count is a wrap only when the host clock agrees.
        return reading.ticks < prev->ticks && moved > longest + margin(longest);
    }

    /// @brief forgets the last reading.
    void reset() { this->last.reset(); }
};
}
