// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/telem/stopwatch.h"
#include "x/cpp/telem/uptime.h"

namespace x::telem {
/// @brief it should advance as the steady clock does while the host is awake.
TEST(Uptime, AdvancesWithTheSteadyClock) {
    const Stopwatch outer;
    const auto first = uptime();
    const Stopwatch inner;
    ASSERT_NE(first, TimeSpan(0));
    while (inner.elapsed() < 10 * MILLISECOND) {}
    const auto least = inner.elapsed();
    const auto elapsed = uptime() - first;
    const auto most = outer.elapsed();
    // The rate of the two clocks can differ.
    EXPECT_GE(elapsed.nanoseconds(), least.nanoseconds() * 9 / 10);
    EXPECT_LE(elapsed.nanoseconds(), most.nanoseconds() * 11 / 10);
}

/// @brief it should never go back.
TEST(Uptime, DoesNotGoBack) {
    auto last = uptime();
    for (int i = 0; i < 1000; i++) {
        const auto next = uptime();
        ASSERT_GE(next, last);
        last = next;
    }
}
}
