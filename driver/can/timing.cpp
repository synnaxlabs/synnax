// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstdlib>
#include <optional>
#include <tuple>

#include "driver/can/timing.h"

namespace driver::can {
std::uint32_t classic_sample_point(const std::uint32_t bitrate) {
    if (bitrate > 800'000) return 750;
    if (bitrate > 500'000) return 800;
    return 875;
}

bool reaches(const double actual, const std::uint32_t wanted) {
    return std::abs(actual - wanted) * 200 <= wanted;
}

std::optional<BitTiming> bit_timing(
    const TimingLimits &limits,
    const std::uint32_t bitrate,
    const std::uint32_t sample_point
) {
    // The limits come from an adapter, so their sums can pass 32 bits.
    const auto fewest = std::int64_t{1} + limits.before_min + limits.after_min;
    const auto most = std::int64_t{1} + limits.before_max + limits.after_max;
    const double clock = limits.clock;
    const std::int64_t first = std::max(limits.prescaler_min, 1U);
    const std::int64_t last = limits.prescaler_max;
    const std::int64_t step = std::max(limits.prescaler_step, 1U);
    std::optional<BitTiming> best;
    std::tuple<double, double> best_miss;
    for (auto prescaler = first; prescaler <= last; prescaler += step) {
        const std::int64_t quanta = std::llround(
            clock / static_cast<double>(prescaler) / bitrate
        );
        if (quanta < fewest) break;
        if (quanta > most) continue;
        const auto actual = clock / static_cast<double>(prescaler * quanta);
        const auto low = std::max<std::int64_t>(
            limits.before_min,
            quanta - 1 - limits.after_max
        );
        const auto high = std::min<std::int64_t>(
            limits.before_max,
            quanta - 1 - limits.after_min
        );
        if (low > high || !reaches(actual, bitrate)) continue;
        const auto before = std::clamp<std::int64_t>(
            std::llround(static_cast<double>(quanta * sample_point) / 1000) - 1,
            low,
            high
        );
        const auto after = quanta - 1 - before;
        const auto point = static_cast<double>(1 + before) * 1000 /
                           static_cast<double>(quanta);
        const std::tuple miss{
            std::abs(actual - bitrate),
            std::abs(point - sample_point),
        };
        if (best.has_value() && miss >= best_miss) continue;
        best_miss = miss;
        best = BitTiming{
            .prescaler = static_cast<std::uint32_t>(prescaler),
            .before = static_cast<std::uint32_t>(before),
            .after = static_cast<std::uint32_t>(after),
            .jump = static_cast<std::uint32_t>(
                std::min<std::int64_t>({before, after, std::max(limits.jump_max, 1U)})
            ),
        };
    }
    return best;
}
}
