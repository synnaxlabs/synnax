// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>

#include "x/cpp/telem/time_span.h"

namespace x::telem {
/// @brief A stopwatch for measuring elapsed time using a monotonic clock.
/// This class provides a simple interface for timing code execution and returns
/// results as telem::TimeSpan for consistency with other time-related utilities.
class Stopwatch {
    std::chrono::steady_clock::time_point start;

public:
    /// @brief Constructs a Stopwatch and starts timing immediately.
    Stopwatch(): start(std::chrono::steady_clock::now()) {}

    /// @brief Returns the elapsed time since construction or last reset.
    [[nodiscard]] TimeSpan elapsed() const {
        const auto now = std::chrono::steady_clock::now();
        const auto ns = std::chrono::duration_cast<std::chrono::nanoseconds>(
                            now - this->start
        )
                            .count();
        return TimeSpan(ns);
    }

    /// @brief Resets the stopwatch to start timing from now.
    void reset() { this->start = std::chrono::steady_clock::now(); }
};
}
