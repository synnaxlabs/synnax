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
#include <memory>
#include <numbers>
#include <random>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "driver/common/sample_clock.h"

namespace driver::common {
namespace {
/// @returns the config of a clock that samples at 2 Hz, streams at 1 Hz, reads the
/// system time from now, and corrects nothing.
HardwareTimedSampleClockConfig config(const x::telem::TimeSpan &now) {
    return {
        .now = [&now] { return x::telem::Timestamp(now); },
        .sample_rate = x::telem::HERTZ * 2,
        .stream_rate = x::telem::HERTZ * 1,
        .k_p = 0,
        .k_i = 0,
        .k_d = 0,
    };
}
}

/// @brief it should correctly use the system clock to time samples.
TEST(TestSampleClock, testSoftwareTimedSampleClock) {
    auto clock = SoftwareTimedSampleClock(x::telem::HERTZ * 250);
    auto now = x::telem::Timestamp::now();
    x::breaker::Breaker b;
    const auto start = clock.wait(b);
    EXPECT_GE(start, now);
    now = x::telem::Timestamp::now();
    const auto end = clock.end();
    ASSERT_GE(end, now);
}

/// @brief it should correctly rely on steady sample spacing to time samples.
TEST(TestSampleClock, testHardwareTimedSampleClockNominal) {
    auto now_v = 0 * x::telem::SECOND;
    auto clock = HardwareTimedSampleClock(config(now_v));
    x::breaker::Breaker b;

    auto start = clock.wait(b);
    ASSERT_EQ(start, x::telem::Timestamp(now_v));
    now_v = x::telem::SECOND * 1;
    auto end = clock.end();
    ASSERT_EQ(end, x::telem::Timestamp(x::telem::SECOND * 1));

    start = clock.wait(b);
    ASSERT_EQ(start, x::telem::Timestamp(x::telem::SECOND * 1));
    now_v = x::telem::SECOND * 2;
    end = clock.end();
    ASSERT_EQ(end, x::telem::Timestamp(x::telem::SECOND * 2));
}

/// @brief it should apply proportional correction when system time runs late.
TEST(TestSampleClock, testHardwareTimedSampleClockNowIsLater) {
    auto now_v = 0 * x::telem::SECOND;
    constexpr double k_p = 0.1;
    auto cfg = config(now_v);
    cfg.k_p = k_p;
    auto clock = HardwareTimedSampleClock(cfg);
    x::breaker::Breaker b;

    auto start = clock.wait(b);
    ASSERT_EQ(start, x::telem::Timestamp(now_v));
    now_v = x::telem::SECOND * 1;
    auto end = clock.end();
    ASSERT_EQ(end, x::telem::Timestamp(x::telem::SECOND * 1));

    start = clock.wait(b);
    ASSERT_EQ(start, x::telem::Timestamp(x::telem::SECOND * 1));

    const auto skew = x::telem::MILLISECOND * 250;
    now_v = x::telem::SECOND * 2 + skew;
    end = clock.end();
    ASSERT_EQ(x::telem::TimeSpan(end.nanoseconds()), x::telem::SECOND * 2 + skew * k_p);
}

/// @brief it should not corrupt the end time when no system time passes between
/// two readings of the clock.
TEST(TestSampleClock, testHardwareTimedSampleClockFrozenNow) {
    const auto now_f = [] { return x::telem::Timestamp(x::telem::SECOND * 5); };
    auto clock = HardwareTimedSampleClock(
        {.now = now_f,
         .sample_rate = x::telem::HERTZ * 2,
         .stream_rate = x::telem::HERTZ * 1,
         .k_p = 0,
         .k_i = 0,
         .k_d = 0}
    );
    x::breaker::Breaker b;
    const auto start = clock.wait(b);
    ASSERT_EQ(start, x::telem::Timestamp(x::telem::SECOND * 5));
    ASSERT_EQ(clock.end(), x::telem::Timestamp(x::telem::SECOND * 6));
}

/// @brief it should reset clock state for new acquisition cycle.
TEST(TestSampleClock, testHardwareTimedSampleClockReset) {
    auto now_v = x::telem::SECOND * 5;
    auto clock = HardwareTimedSampleClock(config(now_v));
    x::breaker::Breaker b;

    // First cycle
    auto start = clock.wait(b);
    ASSERT_EQ(start, x::telem::Timestamp(now_v));
    now_v += x::telem::SECOND * 1;
    auto end = clock.end();

    clock.reset();

    start = clock.wait(b);
    ASSERT_EQ(start, x::telem::Timestamp(now_v));
    now_v += x::telem::SECOND * 1;
    end = clock.end();
    ASSERT_EQ(end, x::telem::Timestamp(now_v));
}

/// @brief it should time the samples from the reset when the first read comes late,
/// so the samples that the hardware buffered in the meantime keep their spacing.
TEST(TestSampleClock, testHardwareTimedSampleClockFirstReadLate) {
    constexpr auto period = x::telem::MILLISECOND * 40;
    constexpr auto first_read = x::telem::MILLISECOND * 100;
    constexpr auto latency = x::telem::MILLISECOND;
    constexpr auto origin = x::telem::SECOND * 5;
    auto now_v = origin;
    auto cfg = HardwareTimedSampleClockConfig::create_simple(
        x::telem::HERTZ * 1000,
        x::telem::HERTZ * 25
    );
    cfg.now = [&now_v] { return x::telem::Timestamp(now_v); };
    auto clock = HardwareTimedSampleClock(cfg);
    x::breaker::Breaker b;
    clock.reset();
    now_v = origin + first_read;
    for (int f = 0; f < 100; f++) {
        const auto start = clock.wait(b);
        // A read returns once the hardware has the last sample of the frame, or at
        // once while it holds samples from before the first read.
        now_v = std::max(now_v, origin + period * (f + 1)) + latency;
        const auto end = clock.end();
        const auto want = x::telem::Timestamp(origin + period * f);
        ASSERT_LE(std::abs((start - want).nanoseconds()), (latency * 2).nanoseconds())
            << "frame " << f << " starts at " << start << ", not " << want;
        ASSERT_GT(end, start);
    }
}

/// @brief it should time a first read that comes later than the buffer of the hardware
/// keeps samples from the oldest sample that the buffer still holds.
TEST(TestSampleClock, testHardwareTimedSampleClockFirstReadPastBuffer) {
    constexpr auto period = x::telem::MILLISECOND * 40;
    constexpr auto buffer = x::telem::MILLISECOND * 500;
    constexpr auto latency = x::telem::MILLISECOND;
    constexpr auto origin = x::telem::SECOND * 5;
    constexpr auto first_read = origin + x::telem::SECOND * 10;
    auto now_v = origin;
    auto cfg = HardwareTimedSampleClockConfig::create_simple(
        x::telem::HERTZ * 1000,
        x::telem::HERTZ * 25
    );
    cfg.now = [&now_v] { return x::telem::Timestamp(now_v); };
    cfg.buffer = buffer;
    auto clock = HardwareTimedSampleClock(cfg);
    x::breaker::Breaker b;
    clock.reset();
    now_v = first_read;
    // The hardware overwrote every sample older than the buffer.
    const auto oldest = first_read - buffer;
    // The P term moves the frames by up to tens of milliseconds while the read drains
    // the full buffer, so later frames get a wider bound than the first.
    for (int f = 0; f < 100; f++) {
        const auto start = clock.wait(b);
        now_v = std::max(now_v, oldest + period * (f + 1)) + latency;
        clock.end();
        const auto want = x::telem::Timestamp(oldest + period * f);
        const auto bound = f == 0 ? latency : buffer / 10;
        ASSERT_LE(std::abs((start - want).nanoseconds()), bound.nanoseconds())
            << "frame " << f << " starts at " << start << ", not " << want;
    }
}

/// @brief it should apply PID correction when system runs slower than expected.
TEST(TestSampleClock, testHardwareTimedSampleClockPIDCorrection) {
    auto now_v = 0 * x::telem::SECOND;
    auto cfg = config(now_v);
    cfg.k_p = 0.5;
    cfg.k_i = 0.1;
    cfg.k_d = 0.1;
    auto clock = HardwareTimedSampleClock(cfg);
    x::breaker::Breaker b;

    // First sample - establish baseline
    const auto start = clock.wait(b);
    ASSERT_EQ(start, x::telem::Timestamp(now_v));

    // Simulate system running slower than expected
    now_v = x::telem::SECOND * 1 + x::telem::MILLISECOND * 100; // 100ms delay
    const auto end = clock.end();

    // The PID controller should attempt to correct for the delay
    // The exact value depends on the PID parameters, but it should be less than
    // the actual system time to compensate for the delay
    ASSERT_LT(end, x::telem::Timestamp(now_v.nanoseconds()));
}

/// @brief it should maintain timing continuity across multiple consecutive cycles.
TEST(TestSampleClock, testHardwareTimedSampleClockConsecutiveCycles) {
    auto now_v = 0 * x::telem::SECOND;
    auto clock = HardwareTimedSampleClock(config(now_v));
    x::breaker::Breaker b;

    // Test multiple consecutive cycles
    for (int i = 0; i < 3; i++) {
        auto start = clock.wait(b);
        ASSERT_EQ(start, x::telem::Timestamp(now_v));
        now_v += x::telem::SECOND * 1; // Advance time by exactly one period
        auto end = clock.end();
        ASSERT_EQ(end, x::telem::Timestamp(now_v));

        // Verify that the next start time matches the previous end time
        auto next_start = clock.wait(b);
        ASSERT_EQ(next_start, end);
    }
}

/// @brief it should limit back correction to prevent excessive timestamp adjustments.
TEST(TestSampleClock, testHardwareTimedSampleClockMaxBackCorrection) {
    auto now_v = 0 * x::telem::SECOND;
    // Set a large P gain to ensure correction would exceed max if unconstrained
    constexpr double k_p = 2.0;
    constexpr double max_back_correction_factor = 0.1; // 10% of period
    auto cfg = config(now_v);
    cfg.k_p = k_p;
    cfg.max_back_correction_factor = max_back_correction_factor;
    auto clock = HardwareTimedSampleClock(cfg);
    x::breaker::Breaker b;

    const auto start = clock.wait(b);
    ASSERT_EQ(start, x::telem::Timestamp(now_v));
    /// now is way way earlier than end.
    now_v = x::telem::MILLISECOND * 500;
    const auto end = clock.end();
    const auto expected_time = x::telem::Timestamp(x::telem::MILLISECOND * 900);
    ASSERT_EQ(end, expected_time);
}

struct PIDTestParams {
    x::telem::Rate sample_rate;
    x::telem::Rate stream_rate;
    double k_p;
    double k_i;
    double k_d;
    // Timing error patterns
    x::telem::TimeSpan constant_offset;
    // Custom jitter function that takes cycle count and returns time offset
    std::function<x::telem::TimeSpan(int)> jitter_func;
    int n_cycles;
};

class HardwareTimedSampleClockPIDTest : public testing::TestWithParam<PIDTestParams> {
protected:
    x::telem::TimeSpan current_time = 0 * x::telem::SECOND;
    int current_cycle = 0;

    [[nodiscard]] x::telem::Timestamp now_func() const {
        return x::telem::Timestamp(current_time);
    }

    void advance_system_time(const x::telem::TimeSpan expected_advance) {
        const auto &params = GetParam();
        auto actual_advance = expected_advance + params.constant_offset;

        if (params.jitter_func) { actual_advance += params.jitter_func(current_cycle); }

        current_time += actual_advance;
        current_cycle++;
    }
};

/// @brief it should converge timing errors using PID controller.
TEST_P(HardwareTimedSampleClockPIDTest, ConvergenceTest) {
    const auto &params = GetParam();

    auto clock = HardwareTimedSampleClock(
        {.now = [this] { return this->now_func(); },
         .sample_rate = params.sample_rate,
         .stream_rate = params.stream_rate,
         .k_p = params.k_p,
         .k_i = params.k_i,
         .k_d = params.k_d}
    );

    x::breaker::Breaker b;
    std::vector<x::telem::TimeSpan> timing_errors;
    const int n_cycles = params.n_cycles;

    // Run the clock for multiple cycles
    for (int i = 0; i < n_cycles; i++) {
        const auto start = clock.wait(b);
        const auto expected_period = params.stream_rate.period();

        auto system_start = this->now_func();
        // Simulate system time advancing with error
        advance_system_time(expected_period);

        const auto system_end = this->now_func();
        const auto end = clock.end();

        // Calculate timing error (difference between expected and actual period)
        if (i > 0) {
            const auto sample_period = end - start;
            const auto actual_period = system_end - system_start;
            timing_errors.push_back(sample_period - actual_period);
        }
    }

    std::vector<long long> timing_errors_ns(timing_errors.size());
    for (size_t i = 0; i < timing_errors.size(); ++i)
        timing_errors_ns[i] = timing_errors[i].nanoseconds();

    // Analyze the steady state, taken as the last fifth of the run.
    const auto window = static_cast<std::ptrdiff_t>(n_cycles / 5);
    const auto avg_error = x::telem::TimeSpan(
        std::accumulate(timing_errors_ns.end() - window, timing_errors_ns.end(), 0LL) /
        window
    );
    const auto max_error = x::telem::TimeSpan(*std::max_element(
        timing_errors_ns.end() - window,
        timing_errors_ns.end(),
        [](const long long a, const long long b) { return std::abs(a) < std::abs(b); }
    ));

    // 1. The controller should work off the systematic offset, leaving a residual far
    //    below it. Jitter averages out, so this holds even when it arrives part way
    //    through the run. An uncorrected clock leaves the whole offset behind.
    EXPECT_LT(avg_error.abs(), params.constant_offset * 0.05);

    // 2. No single cycle should stray far, even with jitter riding on the offset.
    EXPECT_LT(max_error.abs(), params.stream_rate.period() * 0.05);
}

INSTANTIATE_TEST_SUITE_P(
    PIDTests,
    HardwareTimedSampleClockPIDTest,
    testing::Values(
        // Test case 1: Fast stream rate, constant jitter
        PIDTestParams{
            .sample_rate = x::telem::HERTZ * 1000,
            .stream_rate = x::telem::HERTZ * 100,
            .k_p = 0.1,
            .k_i = 0.01,
            .k_d = 0.001,
            .constant_offset = x::telem::MILLISECOND * 1,
            .jitter_func =
                [](int cycle) {
                    return x::telem::TimeSpan(0); // No jitter
                },
            .n_cycles = 1000
        },
        // Test case 2: Slow stream rate with sinusoidal jitter
        PIDTestParams{
            .sample_rate = x::telem::HERTZ * 100,
            .stream_rate = x::telem::HERTZ * 10,
            .k_p = 0.2,
            .k_i = 0.05,
            .k_d = 0.01,
            .constant_offset = x::telem::MILLISECOND * 2,
            .jitter_func =
                [](int cycle) {
                    // Sinusoidal jitter with 1ms amplitude and 100-cycle period
                    return x::telem::TimeSpan(
                        static_cast<int64_t>(
                            std::sin(2 * std::numbers::pi * cycle / 100.0) *
                            x::telem::MILLISECOND.nanoseconds()
                        )
                    );
                },
            .n_cycles = 1000
        },
        // Test case 3: Aggressive PID parameters
        PIDTestParams{
            .sample_rate = x::telem::HERTZ * 500,
            .stream_rate = x::telem::HERTZ * 50,
            .k_p = 0.5,
            .k_i = 0.1,
            .k_d = 0.05,
            .constant_offset = x::telem::MILLISECOND * 1,
            .jitter_func =
                [](int cycle) {
                    return x::telem::TimeSpan(0); // No jitter
                },
            .n_cycles = 1000
        },
        // Test case 4: Very slow rate with minimal correction
        PIDTestParams{
            .sample_rate = x::telem::HERTZ * 50,
            .stream_rate = x::telem::HERTZ * 1,
            .k_p = 0.05,
            .k_i = 0.005,
            .k_d = 0.001,
            .constant_offset = x::telem::MILLISECOND * 5,
            .jitter_func =
                [](int cycle) {
                    return x::telem::TimeSpan(0); // No jitter
                },
            .n_cycles = 100
        },
        // Test case 5: High frequency with tight timing
        PIDTestParams{
            .sample_rate = x::telem::HERTZ * 2000,
            .stream_rate = x::telem::HERTZ * 200,
            .k_p = 0.1,
            .k_i = 0.01,
            .k_d = 0.000,
            .constant_offset = x::telem::MICROSECOND * 500,
            .jitter_func =
                [](int cycle) {
                    return x::telem::TimeSpan(0); // No jitter
                },
            .n_cycles = 20000
        },
        // Test case 6: Steady then sudden jitter
        PIDTestParams{
            .sample_rate = x::telem::HERTZ * 1000,
            .stream_rate = x::telem::HERTZ * 100,
            .k_p = 0.3,
            .k_i = 0.02,
            .k_d = 0.05,
            .constant_offset = x::telem::MICROSECOND * 100,
            .jitter_func =
                // NOLINTNEXTLINE(bugprone-random-generator-seed): a repeatable jitter.
            [gen = std::mt19937(42),
             dist = std::uniform_int_distribution<int64_t>(
                 -80 * x::telem::MICROSECOND.nanoseconds(),
                 80 * x::telem::MICROSECOND.nanoseconds()
             )](int cycle) mutable {
                if (cycle < 10000) return x::telem::TimeSpan(0);
                return x::telem::TimeSpan(dist(gen));
            },
            .n_cycles = 15000
        }
    )
);

/// @brief it should time each task that shares a frame at its own rate, each as the
/// time of its own group.
TEST(TestSampleClock, testTimesEachTaskAtItsOwnRate) {
    const auto slow_now = x::telem::SECOND * 3;
    const auto fast_now = x::telem::SECOND * 8;
    HardwareTimedSampleClock slow(config(slow_now));
    auto fast_config = config(fast_now);
    fast_config.sample_rate = x::telem::HERTZ * 4;
    HardwareTimedSampleClock fast(fast_config);
    x::breaker::Breaker cancel;

    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(std::vector{11, 12}));
    fr.emplace(2, x::telem::Series(std::vector{31, 32, 33, 34}));

    const auto fast_start = fast.wait(cancel);
    emplace_group_time(fr, 1, fast_start, fast.end(), 4);
    const auto slow_start = slow.wait(cancel);
    emplace_group_time(fr, 0, slow_start, slow.end(), 2);

    ASSERT_EQ(fr.size(), 2);
    ASSERT_EQ(fr.times->size(), 2);
    const auto &fast_time = fr.times->at(0);
    const auto &slow_time = fr.times->at(1);
    EXPECT_EQ(fast_time.group, 1);
    EXPECT_EQ(slow_time.group, 0);
    ASSERT_EQ(slow_time.series.size(), 2);
    EXPECT_EQ(
        slow_time.series.at<x::telem::Timestamp>(0),
        x::telem::Timestamp(slow_now)
    );
    EXPECT_EQ(
        slow_time.series.at<x::telem::Timestamp>(1),
        x::telem::Timestamp(slow_now + x::telem::MILLISECOND * 500)
    );
    ASSERT_EQ(fast_time.series.size(), 4);
    for (int i = 0; i < 4; i++)
        EXPECT_EQ(
            fast_time.series.at<x::telem::Timestamp>(i),
            x::telem::Timestamp(fast_now + x::telem::MILLISECOND * (250 * i))
        );
    EXPECT_EQ(fr.at<int>(1, 1), 12);
    EXPECT_EQ(fr.at<int>(2, 3), 34);
}

namespace {
/// @returns inputs of float64 channels with the given keys.
std::vector<Input> read_inputs(const std::vector<synnax::channel::Key> &keys) {
    std::vector<Input> inputs;
    inputs.reserve(keys.size());
    for (const auto key: keys)
        inputs.push_back({.ch = {.key = key, .data_type = x::telem::FLOAT64_T}});
    return inputs;
}

/// @returns the stamps of s in nanoseconds.
std::vector<std::int64_t> stamps_of(const x::telem::Series &s) {
    std::vector<std::int64_t> out;
    out.reserve(s.size());
    for (size_t i = 0; i < s.size(); i++)
        out.push_back(s.at<x::telem::Timestamp>(static_cast<int>(i)).nanoseconds());
    return out;
}
}

/// @brief it should add the time of a group as evenly spaced timestamps when the frame
/// holds none for the group.
TEST(TestSampleClock, testEmplaceGroupTimeAddsTheTimeOfAGroup) {
    x::telem::Frame fr;
    emplace_group_time(fr, 2, x::telem::Timestamp(1000), x::telem::Timestamp(4000), 3);
    ASSERT_NE(fr.times, nullptr);
    ASSERT_EQ(fr.times->size(), 1);
    EXPECT_EQ(fr.times->at(0).group, 2);
    EXPECT_EQ(fr.times->at(0).series.data_type(), x::telem::TIMESTAMP_T);
    EXPECT_EQ(
        stamps_of(fr.times->at(0).series),
        (std::vector<std::int64_t>{1000, 2000, 3000})
    );
    EXPECT_TRUE(fr.empty());
}

/// @brief it should write the time of a group into the buffer the frame holds for it,
/// and leave the times of other groups alone.
TEST(TestSampleClock, testEmplaceGroupTimeReusesTheBufferOfTheGroup) {
    x::telem::Frame fr;
    initialize_frame(fr, read_inputs({1}), 2, 4);
    const auto *buffer = fr.times->at(1).series.data();
    emplace_group_time(fr, 1, x::telem::Timestamp(0), x::telem::Timestamp(300), 3);
    EXPECT_EQ(fr.times->at(1).series.data(), buffer);
    EXPECT_EQ(
        stamps_of(fr.times->at(1).series),
        (std::vector<std::int64_t>{0, 100, 200})
    );
    emplace_group_time(fr, 1, x::telem::Timestamp(300), x::telem::Timestamp(500), 2);
    EXPECT_EQ(fr.times->at(1).series.data(), buffer);
    EXPECT_EQ(stamps_of(fr.times->at(1).series), (std::vector<std::int64_t>{300, 400}));
    EXPECT_EQ(fr.times->at(0).series.size(), 0);
    EXPECT_EQ(fr.times->size(), 2);
}

/// @brief it should replace the time of a group whose buffer has no room for the read.
TEST(TestSampleClock, testEmplaceGroupTimeGrowsATimeWithNoRoom) {
    x::telem::Frame fr;
    initialize_frame(fr, read_inputs({1}), 1, 2);
    emplace_group_time(fr, 0, x::telem::Timestamp(0), x::telem::Timestamp(400), 4);
    EXPECT_EQ(
        stamps_of(fr.times->at(0).series),
        (std::vector<std::int64_t>{0, 100, 200, 300})
    );
    EXPECT_EQ(fr.times->size(), 1);
}

/// @brief it should make a series for each input and a time for each group, by
/// position, and keep them on a later call.
TEST(TestSampleClock, testInitializeFrameMakesATimePerGroup) {
    x::telem::Frame fr;
    const auto inputs = read_inputs({1, 2});
    initialize_frame(fr, inputs, 2, 5);
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{1, 2}));
    for (const auto &s: *fr.series) {
        EXPECT_EQ(s.data_type(), x::telem::FLOAT64_T);
        EXPECT_EQ(s.cap(), 5);
    }
    ASSERT_NE(fr.times, nullptr);
    ASSERT_EQ(fr.times->size(), 2);
    for (std::uint32_t g = 0; g < 2; g++) {
        EXPECT_EQ(fr.times->at(g).group, g);
        EXPECT_EQ(fr.times->at(g).series.data_type(), x::telem::TIMESTAMP_T);
        EXPECT_EQ(fr.times->at(g).series.cap(), 5);
    }
    const auto *buffer = fr.series->at(0).data();
    const auto *time = fr.times->at(1).series.data();
    initialize_frame(fr, inputs, 2, 5);
    EXPECT_EQ(fr.size(), 2);
    EXPECT_EQ(fr.times->size(), 2);
    EXPECT_EQ(fr.series->at(0).data(), buffer);
    EXPECT_EQ(fr.times->at(1).series.data(), time);
}
/// @brief it should make the series of an input in the type that its source fills.
TEST(TestSampleClock, testInitializeFrameUsesTheReadType) {
    x::telem::Frame fr;
    const synnax::channel::Channel ch{.key = 1, .data_type = x::telem::INT16_T};
    auto scaled = ch;
    scaled.key = 2;
    initialize_frame(
        fr,
        {{.ch = ch}, {.ch = scaled, .curve = x::curve::LinearCurve{}}},
        1,
        5
    );
    EXPECT_EQ(fr.series->at(0).data_type(), x::telem::INT16_T);
    EXPECT_EQ(fr.series->at(1).data_type(), x::telem::FLOAT64_T);
}
}
