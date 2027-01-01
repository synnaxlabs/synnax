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
#include <future>
#include <memory>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/telem.h"

#include "driver/errors/errors.h"
#include "driver/pipeline/control.h"

namespace driver::pipeline { namespace {

/// @brief the number of frames that one run of the pipeline reads.
constexpr std::int64_t FRAMES = 200000;
/// @brief the max command age of a write task, which adds an age check to each frame.
const x::telem::TimeSpan MAX_COMMAND_AGE = 5 * x::telem::SECOND;

/// @brief a streamer that returns a frame of shared series at once, as a Core that
/// streams commands, and fails after FRAMES frames to end the run.
class Streamer final : public pipeline::Streamer {
    std::vector<x::telem::Series> data;
    std::int64_t remaining = FRAMES;
    std::chrono::steady_clock::time_point first;
    std::promise<std::chrono::nanoseconds> &done;

public:
    Streamer(const std::int64_t channels, std::promise<std::chrono::nanoseconds> &done):
        done(done) {
        for (std::int64_t i = 0; i < channels; i++)
            this->data.emplace_back(std::vector<std::uint8_t>(1, 1));
    }

    std::pair<x::telem::Frame, x::errors::Error> read() override {
        if (this->remaining == FRAMES) this->first = std::chrono::steady_clock::now();
        if (this->remaining-- == 0) {
            this->done.set_value(std::chrono::steady_clock::now() - this->first);
            return {x::telem::Frame(), driver::errors::NOMINAL_SHUTDOWN_ERROR};
        }
        x::telem::Frame fr(this->data.size());
        for (std::size_t i = 0; i < this->data.size(); i++)
            fr.emplace(static_cast<std::uint32_t>(i + 1), this->data[i].shallow_copy());
        return {std::move(fr), x::errors::NIL};
    }

    x::errors::Error close() override { return x::errors::NIL; }

    void close_send() override {}

    x::errors::Error set_channels(
        const std::vector<synnax::channel::Key> &,
        const synnax::framer::Units &
    ) override {
        return x::errors::NIL;
    }
};

class StreamerFactory final : public pipeline::StreamerFactory {
    std::int64_t channels;
    std::promise<std::chrono::nanoseconds> &done;

public:
    StreamerFactory(
        const std::int64_t channels,
        std::promise<std::chrono::nanoseconds> &d
    ):
        channels(channels), done(d) {}

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Streamer>(this->channels, this->done), x::errors::NIL};
    }
};

/// @brief a sink that takes every command frame at once.
class Sink final : public pipeline::Sink {
public:
    x::errors::Error write(x::telem::Frame &frame) override {
        benchmark::DoNotOptimize(frame);
        return x::errors::NIL;
    }
};

/// @brief the time of one command frame of range(0) channels through the control
/// pipeline, from the read of the streamer to the write of the sink. The time of a run
/// counts FRAMES frames, and per_frame is the time of one.
void BM_ControlFrame(benchmark::State &state) {
    for (auto _: state) {
        std::promise<std::chrono::nanoseconds> done;
        auto elapsed = done.get_future();
        Control pipeline(
            std::make_shared<StreamerFactory>(state.range(0), done),
            synnax::framer::StreamerConfig{},
            std::make_shared<Sink>(),
            x::breaker::Config{.name = "bench"},
            "",
            MAX_COMMAND_AGE
        );
        pipeline.start();
        state.SetIterationTime(std::chrono::duration<double>(elapsed.get()).count());
        pipeline.stop();
    }
    state.counters["per_frame"] = benchmark::Counter(
        static_cast<double>(FRAMES),
        benchmark::Counter::kIsIterationInvariantRate | benchmark::Counter::kInvert
    );
}
BENCHMARK(BM_ControlFrame)
    ->Arg(1)
    ->Arg(32)
    ->ArgName("channels")
    ->UseManualTime()
    ->Iterations(1)
    ->Repetitions(5)
    ->Unit(benchmark::kMillisecond);
}}

BENCHMARK_MAIN();
