// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <cstdint>
#include <random>
#include <string>
#include <thread>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/bench/latency.h"

#include "driver/common/command_log.h"
#include "driver/common/write_task.h"

namespace {
using std::chrono::steady_clock;

class Sink final : public driver::common::Sink {
public:
    using driver::common::Sink::Sink;

    x::errors::Error write(x::telem::Frame &frame) override {
        this->convert(frame);
        this->set_state();
        return x::errors::NIL;
    }
};

void spin_for(const std::chrono::nanoseconds d) {
    const auto until = steady_clock::now() + d;
    while (steady_clock::now() < until) {}
}
}

/// Measures how long a command takes to show up in a state frame. Arg 0 is the state
/// rate in Hz. Arg 1 is the time in microseconds that the state loop spends writing
/// each state frame to the Core. Commands arrive at random points in the state period.
static void BM_CommandToState(benchmark::State &state) {
    const auto rate = x::telem::HERTZ * static_cast<float>(state.range(0));
    const auto write_cost = std::chrono::microseconds(state.range(1));
    const auto period = rate.period().chrono();
    synnax::channel::Channel state_ch;
    state_ch.key = 2;
    state_ch.data_type = x::telem::INT64_T;
    Sink sink(rate, {{1, state_ch, x::telem::INT64_T, "cmd"}}, false);
    std::atomic<bool> done{false};
    std::atomic<int64_t> seen{0};
    std::atomic<int64_t> seen_at_ns{0};
    std::thread state_loop([&] {
        x::breaker::Breaker breaker;
        driver::pipeline::Authorities authorities;
        x::telem::Frame fr;
        while (!done.load()) {
            static_cast<void>(sink.read(breaker, fr, authorities));
            const auto value = fr.at<int64_t>(2, 0);
            if (value != seen.load()) {
                seen_at_ns.store(steady_clock::now().time_since_epoch().count());
                seen.store(value);
            }
            spin_for(write_cost);
        }
    });
    // NOLINTNEXTLINE(bugprone-random-generator-seed): repeatable command offsets.
    std::mt19937 rng(42);
    std::uniform_int_distribution<int64_t> offset_ns(0, period.count());
    x::bench::Latency latency;
    int64_t slow = 0;
    int64_t i = 0;
    for (auto _: state) {
        i++;
        std::this_thread::sleep_for(std::chrono::nanoseconds(offset_ns(rng)));
        x::telem::Frame cmd(1);
        cmd.emplace(1, x::telem::Series(i));
        const auto sent_at = steady_clock::now();
        static_cast<void>(sink.write(cmd));
        while (seen.load() < i) {}
        const steady_clock::time_point seen_at(
            steady_clock::duration(seen_at_ns.load())
        );
        const auto took = seen_at - sent_at;
        state.SetIterationTime(std::chrono::duration<double>(took).count());
        latency.record(took);
        if (took > period / 2) slow++;
    }
    done.store(true);
    state_loop.join();
    latency.report(state);
    state.counters["period_ms"] = std::chrono::duration<double, std::milli>(period)
                                      .count();
    state.counters["slow_over_half_period"] = static_cast<double>(slow);
}

// Each case repeats 5 times so that P100, the median of 5 maxima, is stable from run
// to run.
BENCHMARK(BM_CommandToState)
    ->UseManualTime()
    ->Args({2000, 50})
    ->Iterations(2000)
    ->Repetitions(5);
BENCHMARK(BM_CommandToState)
    ->UseManualTime()
    ->Args({100, 50})
    ->Iterations(200)
    ->Repetitions(5);

/// Measures what the command log adds to a write that the rate limit skips: the check
/// of the limit. Each iteration after the first MAX_LINES_PER_SECOND of a second is
/// skipped.
static void BM_CommandLogSkipped(benchmark::State &state) {
    driver::common::CommandLog log("bench (1)", {{1, "valve"}});
    x::telem::Frame frame(1);
    frame.emplace(1, x::telem::Series(static_cast<std::int64_t>(1)));
    for (auto _: state)
        if (const auto skipped = log.take())
            benchmark::DoNotOptimize(log.describe(frame));
}
BENCHMARK(BM_CommandLogSkipped);

/// Measures the line that the command log builds for a write it logs, without the
/// write of the line to the log.
static void BM_CommandLogLine(benchmark::State &state) {
    const driver::common::CommandLog log("bench (1)", {{1, "valve"}, {2, "setpoint"}});
    x::telem::Frame frame(2);
    frame.emplace(1, x::telem::Series(static_cast<std::int64_t>(1)));
    frame.emplace(2, x::telem::Series(20.5));
    const std::vector<std::string> answers{"POST http://device/api 200 {\"ok\":true}"};
    for (auto _: state)
        benchmark::DoNotOptimize(
            driver::common::CommandLog::write_line(
                log.describe(frame),
                true,
                x::errors::NIL,
                {},
                answers
            )
        );
}
BENCHMARK(BM_CommandLogLine);
