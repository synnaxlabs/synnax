// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/bench/latency.h"

namespace x::bench {
using std::chrono::nanoseconds;

/// @brief it should return zero for every percentile when nothing is recorded.
TEST(LatencyTest, EmptyPercentilesAreZero) {
    const Latency latency;
    ASSERT_EQ(latency.count(), 0);
    ASSERT_EQ(latency.percentile(50), 0);
    ASSERT_EQ(latency.percentile(100), 0);
}

/// @brief it should give exact percentiles for latencies under 128 ns.
TEST(LatencyTest, SmallLatenciesAreExact) {
    Latency latency;
    for (int64_t i = 1; i <= 100; i++)
        latency.record(nanoseconds(i));
    ASSERT_EQ(latency.count(), 100);
    ASSERT_EQ(latency.percentile(50), 50);
    ASSERT_EQ(latency.percentile(99), 99);
    ASSERT_EQ(latency.percentile(100), 100);
    ASSERT_EQ(latency.percentile(0), 1);
}

/// @brief it should keep each percentile within 1/64 over the true value.
TEST(LatencyTest, LargeLatenciesAreWithinOneBucket) {
    Latency latency;
    for (int64_t i = 1; i <= 10000; i++)
        latency.record(nanoseconds(i * 1000));
    const auto p50 = latency.percentile(50);
    ASSERT_GE(p50, 5000000);
    ASSERT_LE(p50, 5000000 + 5000000 / 64);
    const auto p99 = latency.percentile(99);
    ASSERT_GE(p99, 9900000);
    ASSERT_LE(p99, 9900000 + 9900000 / 64);
}

/// @brief it should give the exact maximum as P100.
TEST(LatencyTest, MaximumIsExact) {
    Latency latency;
    latency.record(nanoseconds(1000));
    latency.record(nanoseconds(123456789));
    ASSERT_EQ(latency.percentile(100), 123456789);
    ASSERT_EQ(latency.percentile(99), 123456789);
}

/// @brief it should never report a percentile over the maximum.
TEST(LatencyTest, PercentileDoesNotPassMaximum) {
    Latency latency;
    latency.record(nanoseconds(1000));
    ASSERT_EQ(latency.percentile(50), 1000);
}

/// @brief it should record a negative latency as zero.
TEST(LatencyTest, NegativeLatencyIsZero) {
    Latency latency;
    latency.record(nanoseconds(-5));
    ASSERT_EQ(latency.percentile(100), 0);
    ASSERT_EQ(latency.count(), 1);
}

/// @brief it should record the largest latency an int64 holds.
TEST(LatencyTest, LargestLatency) {
    Latency latency;
    latency.record(nanoseconds(INT64_MAX));
    ASSERT_EQ(latency.percentile(50), INT64_MAX);
    ASSERT_EQ(latency.percentile(100), INT64_MAX);
}

namespace {
class CaptureReporter final : public benchmark::BenchmarkReporter {
public:
    std::vector<Run> runs;

    bool ReportContext(const Context &) override { return true; }

    void ReportRuns(const std::vector<Run> &report) override {
        this->runs.insert(this->runs.end(), report.begin(), report.end());
    }
};
}

/// @brief it should time each iteration and publish P50, P99 and P100 as counters.
TEST(LatencyTest, RunWithLatencyReportsCounters) {
    int64_t calls = 0;
    benchmark::RegisterBenchmark(
        "LatencyTest/RunWithLatency",
        [&](benchmark::State &state) { run_with_latency(state, [&] { calls++; }); }
    )->Iterations(100);
    CaptureReporter reporter;
    ASSERT_EQ(
        benchmark::RunSpecifiedBenchmarks(&reporter, "LatencyTest/RunWithLatency"),
        1
    );
    ASSERT_EQ(calls, 100);
    ASSERT_EQ(reporter.runs.size(), 1);
    const auto &counters = reporter.runs[0].counters;
    ASSERT_TRUE(counters.contains("p50_ns"));
    ASSERT_TRUE(counters.contains("p99_ns"));
    ASSERT_TRUE(counters.contains("p100_ns"));
    ASSERT_LE(counters.at("p50_ns").value, counters.at("p99_ns").value);
    ASSERT_LE(counters.at("p99_ns").value, counters.at("p100_ns").value);
}
}
