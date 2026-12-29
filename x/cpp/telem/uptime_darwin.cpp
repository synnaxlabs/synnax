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
TimeSpan uptime() {
    return TimeSpan(
        static_cast<std::int64_t>(clock_gettime_nsec_np(CLOCK_MONOTONIC_RAW))
    );
}
}
