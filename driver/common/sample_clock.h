// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <set>
#include <utility>

#include "client/cpp/channel/channel.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/log/log.h"
#include "x/cpp/loop/loop.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/mono_clock.h"
#include "x/cpp/telem/series.h"

namespace driver::common {
/// @brief used to regulate the acquisition speed of a task, and provide timing
/// information for generating timestamps.
struct SampleClock {
    virtual ~SampleClock() = default;

    /// @brief resets the sample clock, making it ready for task startup. Call it just
    /// after the hardware starts to sample: a hardware-timed clock times the first
    /// sample at the call, not at the first wait.
    virtual void reset() {}

    /// @brief waits for the next acquisition loop to begin, returning the timestamp
    /// of the first sample.
    virtual x::telem::Timestamp wait(x::breaker::Breaker &breaker) = 0;

    /// @brief ends the acquisition loop, interpolating an ending timestamp based
    /// on the number of samples read.
    virtual x::telem::Timestamp end() = 0;
};

/// @brief common timing options for all tasks.
struct TimingConfig {
    /// @brief whether to automatically correct clock skew in hardware timed sample
    /// clocks.
    bool correct_skew = true;

    template<typename Parser>
    void override(Parser &p) {
        this->correct_skew = p.field("correct_skew", this->correct_skew);
    }

    friend std::ostream &operator<<(std::ostream &os, const TimingConfig &cfg) {
        os << "  " << x::log::SHALE() << "clock skew correction" << x::log::RESET()
           << ": " << (cfg.correct_skew ? "enabled" : "disabled");
        return os;
    }
};

/// @brief a sample clock that regulates the acquisition rate at the application
/// layer by using a software timer.
class SoftwareTimedSampleClock final : public SampleClock {
    /// @brief the timer used to regulate the acquisition rate.
    x::loop::Timer timer;

public:
    explicit SoftwareTimedSampleClock(const x::telem::Rate &stream_rate):
        timer(stream_rate) {}

    x::telem::Timestamp wait(x::breaker::Breaker &breaker) override {
        const auto start = x::telem::Timestamp::now();
        this->timer.wait(breaker);
        return start;
    }

    x::telem::Timestamp end() override { return x::telem::Timestamp::now(); }
};

struct HardwareTimedSampleClockConfig {
    /// @brief allows the sample clock to use a custom time function for testing.
    x::telem::NowFunc now = x::telem::Timestamp::now;
    /// @brief the rate at which the hardware samples, and the rate at which the task
    /// streams.
    x::telem::Rate sample_rate, stream_rate;
    /// @brief the proportional, integral, and derivative gains of the PID
    /// controller. See: https://en.wikipedia.org/wiki/PID_controller
    ///
    /// The PID controller implements the following equation:
    /// u(t) = Kp * e(t) + Ki * ∫e(t)dt + Kd * de/dt
    ///
    /// where:
    /// - e(t) = expected_end_time - system_end_time
    ///   (error between expected end time based on period and the actual system
    ///   time)
    /// - u(t) = correction time to subtract from the expected end time
    /// - Kp = proportional gain (unitless)
    /// - Ki = integral gain (1/nanoseconds)
    /// - Kd = derivative gain (nanoseconds)
    ///
    double k_p = 0.01, k_i = 0, k_d = 0;
    /// @brief the maximum value of the integral term of the PID controller, which
    /// prevents windup. It is a fraction of the stream period, so the term stays
    /// effective at different sampling rates.
    double max_integral = 0.1;
    /// @brief max_back_correction_factor sets the maximum that the PID controller
    /// can shift the end time of the acquisition cycle backwards. It keeps the
    /// controller from moving a cycle to before the previous one, which would make
    /// timestamps out of order.
    ///
    /// Expressed as a fraction of the stream period i.e.
    /// (stream_rate.period() * max_back_correction_factor);
    double max_back_correction_factor = 0.5;
    /// @brief the age of the oldest sample that the hardware keeps unread. Hardware
    /// that overwrites unread samples gives a late first read the samples of the last
    /// buffer span, so the clock times that read from then on. Zero sets no bound.
    x::telem::TimeSpan buffer = x::telem::TimeSpan(0);

    [[nodiscard]] x::telem::TimeSpan max_back_correction() const {
        return this->stream_rate.period() * this->max_back_correction_factor;
    }

    [[nodiscard]] double effective_max_integral() const {
        return max_integral * static_cast<double>(stream_rate.period().nanoseconds());
    }

    static HardwareTimedSampleClockConfig create_simple(
        const x::telem::Rate &sample_rate,
        const x::telem::Rate &stream_rate,
        const bool enable_skew_correction = true
    ) {
        common::HardwareTimedSampleClockConfig cfg{
            .sample_rate = sample_rate,
            .stream_rate = stream_rate,
        };
        if (enable_skew_correction) return cfg;
        cfg.k_p = 0;
        cfg.k_d = 0;
        cfg.k_i = 0;
        return cfg;
    }

    void validate() const {
        if (this->k_p < 0) throw std::invalid_argument("k_p must be non-negative");
        if (this->k_i < 0) throw std::invalid_argument("k_i must be non-negative");
        if (this->k_d < 0) throw std::invalid_argument("k_d must be non-negative");
    }
};

/// @brief a sample clock that relies on an external, steady hardware clock to
/// regulate the acquisition rate. Timestamps are interpolated based on a fixed
/// sample rate.
class HardwareTimedSampleClock final : public SampleClock {
    HardwareTimedSampleClockConfig cfg;
    /// @brief track the system time marking the end of the previous acquisition
    /// loop.
    x::telem::Timestamp prev_system_end = x::telem::Timestamp(0);
    /// @brief timestamp of the first sample in the current acquisition loop.
    x::telem::Timestamp curr_start_sample_time = x::telem::Timestamp(0);
    /// @brief the current integral term of the PID controller.
    double integral = 0.0;
    /// @brief the previous error term of the PID controller.
    double prev_error = 0.0;
    /// @brief the number of samples per channel acquired during each acquisition
    /// loop.
    size_t samples_per_chan = 0;
    /// @brief true from a reset until the first wait.
    bool started = false;

public:
    explicit HardwareTimedSampleClock(HardwareTimedSampleClockConfig cfg):
        cfg(std::move(cfg)),
        samples_per_chan(this->cfg.sample_rate / this->cfg.stream_rate) {
        this->cfg.validate();
    }

    void reset() override {
        // The hardware samples from now on, even when the first read comes later, such
        // as after a slow writer open. The first wait would time the samples late.
        const auto now = this->cfg.now();
        this->prev_system_end = now;
        this->curr_start_sample_time = now;
        this->integral = 0.0;
        this->prev_error = 0.0;
        this->started = true;
    }

    x::telem::Timestamp wait(x::breaker::Breaker &_) override {
        if (std::exchange(this->started, false) &&
            this->cfg.buffer > x::telem::TimeSpan(0)) {
            const auto oldest = this->cfg.now() - this->cfg.buffer;
            if (this->curr_start_sample_time < oldest) {
                this->curr_start_sample_time = oldest;
                this->prev_system_end = oldest;
            }
        }
        if (this->curr_start_sample_time == 0) {
            const auto now = this->cfg.now();
            this->curr_start_sample_time = now;
            this->prev_system_end = now;
        }
        return this->curr_start_sample_time;
    }

    x::telem::Timestamp end() override {
        // The increment uses the sample rate, not the stream rate. The stream rate is
        // not exact when it does not divide the sample rate, such as a 2.5 kHz sample
        // rate and a 200 Hz stream rate, which give 12.5 samples per channel.
        const auto fixed_increment = this->cfg.sample_rate.period() *
                                     this->samples_per_chan;
        auto sample_end = this->curr_start_sample_time + fixed_increment;
        const auto system_end = this->cfg.now();
        const double error = static_cast<double>(
            (sample_end - system_end).nanoseconds()
        );
        const double dt = static_cast<double>(
            (system_end - this->prev_system_end).nanoseconds()
        );
        const double p_term = this->cfg.k_p * error;
        this->integral += error * dt;
        this->integral = std::clamp(
            this->integral,
            -this->cfg.effective_max_integral(),
            this->cfg.effective_max_integral()
        );
        const double i_term = this->cfg.k_i * this->integral;
        const double d_term = dt > 0 ? this->cfg.k_d * (error - this->prev_error) / dt
                                     : 0.0;
        this->prev_error = error;
        const auto pid_output = p_term + i_term + d_term;
        auto correction = x::telem::TimeSpan(static_cast<int64_t>(pid_output));
        if (correction > this->cfg.max_back_correction())
            correction = this->cfg.max_back_correction();
        sample_end = sample_end - correction;
        this->prev_system_end = system_end;
        this->curr_start_sample_time = sample_end;
        return sample_end;
    }
};

inline void generate_index_data(
    const x::telem::Frame &f,
    const std::set<synnax::channel::Key> &index_keys,
    const x::telem::Timestamp &start,
    const x::telem::Timestamp &end,
    const size_t n_read,
    const size_t offset
) {
    if (index_keys.empty()) return;
    // One index is the usual case, and it needs no deep copy.
    if (index_keys.size() == 1) {
        auto &s = f.series->at(offset);
        s.clear();
        s.write_linspace(start, end, n_read);
        return;
    }
    const auto index_data = x::telem::Series::linspace(start, end, n_read);
    for (size_t i = offset; i < index_keys.size() + offset; i++) {
        auto &s = f.series->at(i);
        s.clear();
        s.write(index_data);
    }
}

/// @brief writes n timestamps spaced evenly from start to end as the time of the
/// group at the given position of f. Reuses the buffer of the time that f holds for
/// the group when it has room.
/// @param f the frame to write the time to.
/// @param group the position of the group in the time groups of the writer.
/// @param start the timestamp of the first sample.
/// @param end the timestamp after the last sample.
/// @param n the number of samples.
inline void emplace_group_time(
    x::telem::Frame &f,
    const std::uint32_t group,
    const x::telem::Timestamp &start,
    const x::telem::Timestamp &end,
    const size_t n
) {
    if (f.times != nullptr)
        for (auto &t: *f.times) {
            if (t.group != group) continue;
            if (t.series.cap() < n) {
                t.series = x::telem::Series::linspace(start, end, n);
                return;
            }
            t.series.clear();
            t.series.write_linspace(start, end, n);
            return;
        }
    f.emplace_time(group, x::telem::Series::linspace(start, end, n));
}

/// @brief makes fr hold a series for each of channels and a time for each of the
/// given number of time groups, by position, each with room for samples_per_chan
/// samples. Does nothing when fr already holds them, so a read reuses the buffers.
template<typename ChannelContainer>
void initialize_frame(
    x::telem::Frame &fr,
    const ChannelContainer &channels,
    const size_t groups,
    const size_t samples_per_chan
) {
    const auto timed = fr.times != nullptr ? fr.times->size() : 0;
    if (fr.size() == channels.size() && timed == groups) return;
    fr.clear();
    fr.reserve(channels.size());
    for (const auto &ch: channels)
        fr.emplace(
            ch->synnax_key,
            x::telem::Series(ch->ch.data_type, samples_per_chan)
        );
    for (std::uint32_t g = 0; g < groups; g++)
        fr.emplace_time(g, x::telem::Series(x::telem::TIMESTAMP_T, samples_per_chan));
}
}
