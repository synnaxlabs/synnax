// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <ctime>

#include "x/cpp/telem/uptime.h"

namespace x::telem {
namespace {
std::int64_t read(const clockid_t clock) {
    timespec ts{};
    // Linux has each of the clocks below since 2.6.39, so this cannot fail.
    clock_gettime(clock, &ts);
    return static_cast<std::int64_t>(ts.tv_sec) * 1'000'000'000 + ts.tv_nsec;
}
}

TimeSpan uptime() {
    // The raw clock ignores the rate changes of NTP but stops in a sleep. The other two
    // differ by the time slept. A pause before the last read counts at the NTP rate, so
    // the result can pass the end of the call by the rate difference times the pause.
    const auto raw = read(CLOCK_MONOTONIC_RAW);
    const auto awake = read(CLOCK_MONOTONIC);
    const auto total = read(CLOCK_BOOTTIME);
    return TimeSpan(raw + total - awake);
}
}
