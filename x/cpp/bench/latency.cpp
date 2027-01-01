// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <bit>
#include <cmath>
#include <cstddef>
#include <cstdint>

#include "x/cpp/bench/latency.h"

namespace x::bench {
namespace {
constexpr int64_t SUB = Latency::SUB_BUCKETS;
constexpr int64_t LINEAR = 2 * SUB;
constexpr int SUB_BITS = std::bit_width(static_cast<uint64_t>(LINEAR)) - 1;

size_t index_of(const int64_t ns) {
    if (ns < LINEAR) return static_cast<size_t>(ns);
    const int64_t shift = std::bit_width(static_cast<uint64_t>(ns)) - SUB_BITS;
    const int64_t top = ns >> shift;
    return static_cast<size_t>(LINEAR + ((shift - 1) * SUB) + (top - SUB));
}

int64_t upper_bound_of(const size_t index) {
    const auto i = static_cast<int64_t>(index);
    if (i < LINEAR) return i;
    const int64_t shift = ((i - LINEAR) / SUB) + 1;
    const int64_t top = ((i - LINEAR) % SUB) + SUB;
    return (top << shift) + ((int64_t{1} << shift) - 1);
}
}

void Latency::record(const std::chrono::nanoseconds latency) {
    const int64_t ns = std::max<int64_t>(latency.count(), 0);
    this->buckets[index_of(ns)]++;
    this->total++;
    this->max = std::max(this->max, ns);
}

int64_t Latency::percentile(const double p) const {
    if (this->total == 0) return 0;
    if (p >= 100) return this->max;
    const auto rank = std::max<int64_t>(
        static_cast<int64_t>(std::ceil(p / 100 * static_cast<double>(this->total))),
        1
    );
    int64_t seen = 0;
    for (size_t i = 0; i < this->buckets.size(); i++) {
        seen += this->buckets[i];
        if (seen >= rank) return std::min(upper_bound_of(i), this->max);
    }
    return this->max;
}

void Latency::report(benchmark::State &state) const {
    state.counters["p50_ns"] = static_cast<double>(this->percentile(50));
    state.counters["p99_ns"] = static_cast<double>(this->percentile(99));
    state.counters["p100_ns"] = static_cast<double>(this->percentile(100));
}
}
