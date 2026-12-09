// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <memory>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/bench/latency.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/pipeline/writer.h"
#include "driver/control/state.h"

namespace {
x::telem::Frame make_frame(const uint32_t num_channels, const size_t samples) {
    std::vector<float> data(samples, 1.0f);
    x::telem::Frame frame(num_channels);
    for (uint32_t ch = 1; ch <= num_channels; ch++)
        frame.emplace(ch, x::telem::Series(data));
    return frame;
}

struct FrameWorkload {
    const char *name;
    uint32_t channels;
    size_t samples;

    [[nodiscard]] size_t total_bytes() const {
        return channels * samples * sizeof(float);
    }
};

const FrameWorkload WORKLOADS[] = {
    {"small_cmd", 10, 1},
    {"medium", 10, 1000},
    {"large_acq", 30, 4000},
};
constexpr int NUM_WORKLOADS = 3;
}

namespace {
/// @brief a bus with channels 1 to channels registered, as the bypass writer registers
/// them, and subscribers that each read every channel.
struct PublishRig {
    driver::bypass::Bus bus;
    std::vector<std::shared_ptr<driver::bypass::Subscription>> subs;

    PublishRig(const uint32_t channels, const int64_t subscribers) {
        std::vector<synnax::channel::Channel> records(channels);
        std::vector<synnax::channel::Key> keys(channels);
        for (uint32_t i = 0; i < channels; i++) {
            records[i].key = i + 1;
            keys[i] = i + 1;
        }
        this->bus.register_channels(records);
        for (int64_t i = 0; i < subscribers; i++)
            this->subs.push_back(this->bus.subscribe(keys));
    }
};
}

/// @brief the latency of one publish to the bus, which the bypass writer makes for
/// every frame. A publish copies each series by reference, so the cost depends on the
/// channel count and the subscriber count, not the sample count. Each subscriber
/// drains after the publish, as a streamer thread would: the time per iteration counts
/// the drain, and P50, P99 and P100 do not. Args: channels per frame and subscribers.
static void BM_BusPublish(benchmark::State &state) {
    const auto channels = static_cast<uint32_t>(state.range(0));
    PublishRig rig(channels, state.range(1));
    const auto frame = make_frame(channels, 1);
    x::bench::Latency latency;
    x::telem::Frame drained;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        rig.bus.publish(frame);
        latency.record(std::chrono::steady_clock::now() - start);
        for (const auto &sub: rig.subs)
            while (sub->try_pop(drained)) {}
    }
    latency.report(state);
}

BENCHMARK(BM_BusPublish)->ArgsProduct({{10, 100}, {1, 2, 5}});

// --- End-to-end benchmarks ---

namespace {
/// @brief a Core writer that copies each frame, as an encode for the Core does, and
/// keeps nothing, so the bench does not grow its memory with every write.
class CopyWriter final : public driver::pipeline::Writer {
public:
    x::errors::Error write(const x::telem::Frame &fr) override {
        auto copy = fr.deep_copy();
        benchmark::DoNotOptimize(copy);
        return x::errors::NIL;
    }

    x::errors::Error close() override { return x::errors::NIL; }
};

/// @brief opens a CopyWriter for each Core writer that a forwarder opens.
class CopyFactory final : public driver::pipeline::WriterFactory {
public:
    std::pair<std::unique_ptr<driver::pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<CopyWriter>(), x::errors::NIL};
    }
};

/// @brief a bypass writer that forwards to a CopyWriter, with a bus subscription to
/// its channels. It registers the channels and their authority as
/// WriterFactory::open_writer does, with the first channel as the index of the rest.
struct EndToEnd {
    std::shared_ptr<driver::bypass::Bus> bus = std::make_shared<driver::bypass::Bus>();
    std::shared_ptr<driver::control::States>
        states = std::make_shared<driver::control::States>();
    std::vector<synnax::channel::Key> keys;
    std::unique_ptr<driver::bypass::pipeline::Writer> writer;
    std::shared_ptr<driver::bypass::Subscription> sub;

    explicit EndToEnd(const FrameWorkload &w): keys(w.channels) {
        std::vector<synnax::channel::Channel> channels(w.channels);
        for (uint32_t i = 0; i < w.channels; i++) {
            this->keys[i] = i + 1;
            channels[i].key = i + 1;
            channels[i].is_index = i == 0;
            channels[i].index = 1;
        }
        const x::control::Subject subject{.key = "bench-key", .name = "bench"};
        this->bus->register_channels(channels);
        for (const auto key: this->keys)
            this->states->apply({
                .transfers = {{
                    .to = x::control::State<synnax::channel::Key>{
                        .subject = subject,
                        .resource = key,
                        .authority = x::control::AUTHORITY_ABSOLUTE,
                    },
                }},
            });
        this->writer = std::make_unique<driver::bypass::pipeline::Writer>(
            std::make_unique<driver::bypass::pipeline::Forwarder>(
                std::make_shared<CopyFactory>(),
                synnax::framer::WriterConfig{.channels = this->keys}
            ),
            this->bus,
            this->states,
            synnax::framer::WriterConfig{.channels = this->keys, .subject = subject},
            this->states->writer_id(),
            nullptr
        );
        this->sub = this->bus->subscribe(this->keys);
    }

    /// @brief takes the frame that the last write published, as a bus reader does.
    void pop() const {
        x::telem::Frame local;
        this->sub->try_pop(local);
        benchmark::DoNotOptimize(local);
    }
};

void report(benchmark::State &state, const FrameWorkload &w) {
    state.SetBytesProcessed(
        static_cast<int64_t>(state.iterations()) * static_cast<int64_t>(w.total_bytes())
    );
    state.SetLabel(w.name);
}
}

/// Writes a new frame each iteration, as a task does after each read. The frame shares
/// the sample buffers of one template frame, so the bench times the write, not a fill.
static void BM_EndToEnd(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    EndToEnd e2e(w);
    const auto source = make_frame(w.channels, w.samples);
    x::telem::Frame frame(w.channels);
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        frame.clear();
        for (size_t i = 0; i < source.size(); i++)
            frame.emplace(source.channels->at(i), source.series->at(i).shallow_copy());
        static_cast<void>(e2e.writer->write(frame));
        e2e.pop();
        latency.record(std::chrono::steady_clock::now() - start);
    }
    latency.report(state);
    report(state, w);
}

BENCHMARK(BM_EndToEnd)->DenseRange(0, NUM_WORKLOADS - 1);

/// Writes the same frame each iteration through write(const Frame &).
static void BM_EndToEndConst(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    EndToEnd e2e(w);
    const auto frame = make_frame(w.channels, w.samples);
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        static_cast<void>(e2e.writer->write(frame));
        e2e.pop();
        latency.record(std::chrono::steady_clock::now() - start);
    }
    latency.report(state);
    report(state, w);
}

BENCHMARK(BM_EndToEndConst)->DenseRange(0, NUM_WORKLOADS - 1);
