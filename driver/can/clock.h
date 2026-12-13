// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <deque>
#include <optional>

#include "x/cpp/telem/telem.h"

namespace driver::can {
/// @brief CLOCK_WINDOW is how often an AdapterClock fits its estimate again, and how
/// long it takes to move onto the new one.
const x::telem::TimeSpan CLOCK_WINDOW = x::telem::SECOND;
/// @brief CLOCK_HISTORY is the number of windows that an AdapterClock fits.
constexpr std::size_t CLOCK_HISTORY = 32;
/// @brief CLOCK_MAX_DRIFT is the fastest drift between an adapter and the host that an
/// AdapterClock follows. CAN adapters drift by less than a tenth of it.
constexpr double CLOCK_MAX_DRIFT = 1e-3;
/// @brief CLOCK_MAX_SLEW is the largest error that an AdapterClock removes in one
/// window.
const x::telem::TimeSpan CLOCK_MAX_SLEW = 10 * x::telem::MILLISECOND;
/// @brief CLOCK_JUMP is the error past which the clock of an adapter jumped.
const x::telem::TimeSpan CLOCK_JUMP = 100 * x::telem::MILLISECOND;

/// @brief AdapterClock turns the times of the clock of an adapter into host times. It
/// estimates the offset and the drift between the two clocks from the frames that
/// arrive: the host receives each frame some time after the adapter does, and the
/// frames with the least delay lie on a line. The estimate moves onto a new line over
/// CLOCK_WINDOW and never steps. It starts again when the clock of the adapter jumps.
class AdapterClock {
    /// @brief Pair is the adapter time of a frame, and the host time of the frame minus
    /// that time.
    struct Pair {
        std::int64_t adapter = 0;
        std::int64_t offset = 0;
    };

    /// @brief lows holds the pair with the least delay of each past window, in order.
    std::deque<Pair> lows;
    /// @brief low is the pair with the least delay of the current window, or nothing
    /// before its first pair.
    std::optional<Pair> low;
    /// @brief opened is the adapter time at which the current window starts, or nothing
    /// before the first frame.
    std::optional<std::int64_t> opened;
    /// @brief latest is the latest adapter time.
    std::int64_t latest = 0;

    /// @brief anchor is the pair at which the current line starts. From it, the offset
    /// changes by drift, and by slew over the first CLOCK_WINDOW.
    Pair anchor;
    double drift = 0;
    double slew = 0;

    /// @brief last is the last time that align returned.
    x::telem::Timestamp last;

    /// @returns the estimate of the offset at the time adapter.
    [[nodiscard]] std::int64_t offset(std::int64_t adapter) const;
    /// @returns how much later than the estimate the host received p.
    [[nodiscard]] std::int64_t delay(const Pair &p) const;
    /// @brief starts the estimate again at p.
    void restart(const Pair &p);
    /// @brief adds the frame of p to the estimate.
    void observe(const Pair &p);
    /// @brief ends the current window, whose pair with the least delay is low, at the
    /// time now, and moves onto the line under the pairs of every window.
    void fit(const Pair &low, std::int64_t now);

public:
    /// @brief adds a frame to the estimate. A frame that the host sent counts too: the
    /// adapter stamps it when it leaves, and the host gets it back after that.
    /// @param adapter the time of the frame on the clock of the adapter.
    /// @param host the time at which the host received the frame.
    /// @returns the host time of adapter, which is not before the time of the last
    /// frame. When the host clock itself goes back by more than CLOCK_JUMP, the times
    /// follow it.
    x::telem::Timestamp align(x::telem::Timestamp adapter, x::telem::Timestamp host);

    /// @brief drops the estimate, as when the adapter opens again. The next frame
    /// starts a new one.
    void reset();
};
}
