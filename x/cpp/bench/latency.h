// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <array>
#include <chrono>
#include <cstdint>

#include "benchmark/benchmark.h"

namespace x::bench {
/// @brief a histogram of latencies in nanoseconds. It holds a fixed array, so a record
/// never allocates and does not add a spike to the tail it measures. A percentile
/// below P100 is the upper bound of its bucket, at most 1/64 over the true value. P100
/// is exact.
class Latency {
public:
    /// @brief the number of buckets for each power of two.
    static constexpr int64_t SUB_BUCKETS = 64;
    /// @brief the bucket count: one per value under 2 * SUB_BUCKETS, then SUB_BUCKETS
    /// for each power of two up to 2^63.
    static constexpr size_t BUCKETS = (2 + 57) * SUB_BUCKETS;

    /// @brief records one latency. A negative latency records as zero.
    void record(std::chrono::nanoseconds latency);

    /// @brief returns the number of recorded latencies.
    [[nodiscard]] int64_t count() const { return this->total; }

    /// @brief returns the latency that p percent of the recorded latencies are at or
    /// under, in nanoseconds, by nearest rank. Returns 0 when nothing is recorded.
    /// @param p the percentile, from 0 to 100. 100 returns the exact maximum.
    [[nodiscard]] int64_t percentile(double p) const;

    /// @brief sets the p50_ns, p99_ns and p100_ns counters of state. Google Benchmark
    /// then gives the mean, median and standard deviation of each counter over the
    /// repetitions of the case.
    void report(benchmark::State &state) const;

private:
    std::array<int64_t, BUCKETS> buckets{};
    int64_t total = 0;
    int64_t max = 0;
};

/// @brief runs body once per iteration of state, times each call, and reports P50,
/// P99 and P100 with Latency::report. The two clock reads add about 20 to 50 ns to
/// each iteration, so use it for operations that take a microsecond or more.
template<typename F>
void run_with_latency(benchmark::State &state, const F &body) {
    Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        body();
        latency.record(std::chrono::steady_clock::now() - start);
    }
    latency.report(state);
}
}
