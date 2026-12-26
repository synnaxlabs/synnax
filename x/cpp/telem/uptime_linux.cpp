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
bool read(const clockid_t clock, std::int64_t &ns) {
    timespec ts{};
    if (clock_gettime(clock, &ts) != 0) return false;
    ns = static_cast<std::int64_t>(ts.tv_sec) * 1'000'000'000 + ts.tv_nsec;
    return true;
}
}

TimeSpan uptime() {
    // The raw clock ignores the rate changes of NTP but stops in a sleep. The other two
    // differ by the time slept. In this order, a pause between two reads still gives a
    // time within the call.
    std::int64_t raw = 0;
    std::int64_t awake = 0;
    std::int64_t total = 0;
    if (!read(CLOCK_MONOTONIC_RAW, raw) || !read(CLOCK_MONOTONIC, awake) ||
        !read(CLOCK_BOOTTIME, total))
        return TimeSpan(0);
    return TimeSpan(raw + total - awake);
}
}
