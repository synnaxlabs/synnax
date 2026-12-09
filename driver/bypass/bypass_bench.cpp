// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstring>
#include <memory>
#include <thread>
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

// --- Publish benchmarks ---

static void BM_BusPublish_NoSubs(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    driver::bypass::Bus bus;
    auto frame = make_frame(w.channels, w.samples);
    for (auto _: state)
        bus.publish(frame);
    state.SetLabel(w.name);
}

BENCHMARK(BM_BusPublish_NoSubs)->DenseRange(0, NUM_WORKLOADS - 1);

static void BM_BusPublish_1Sub(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    driver::bypass::Bus bus;
    std::vector<synnax::channel::Key> keys(w.channels);
    for (uint32_t i = 0; i < w.channels; i++)
        keys[i] = i + 1;
    auto sub = bus.subscribe(keys);
    auto frame = make_frame(w.channels, w.samples);
    for (auto _: state) {
        bus.publish(frame);
        x::telem::Frame drain;
        while (sub->try_pop(drain)) {}
    }
    state.SetBytesProcessed(
        static_cast<int64_t>(state.iterations()) * static_cast<int64_t>(w.total_bytes())
    );
    state.SetLabel(w.name);
}

BENCHMARK(BM_BusPublish_1Sub)->DenseRange(0, NUM_WORKLOADS - 1);

static void BM_BusPublish_NSubs(benchmark::State &state) {
    const auto num_subs = state.range(0);
    const auto &w = WORKLOADS[2];
    driver::bypass::Bus bus;
    std::vector<synnax::channel::Key> keys(w.channels);
    for (uint32_t i = 0; i < w.channels; i++)
        keys[i] = i + 1;
    std::vector<std::shared_ptr<driver::bypass::Subscription>> subs;
    subs.reserve(num_subs);
    for (int i = 0; i < num_subs; i++)
        subs.push_back(bus.subscribe(keys));
    auto frame = make_frame(w.channels, w.samples);
    for (auto _: state) {
        bus.publish(frame);
        for (auto &sub: subs) {
            x::telem::Frame drain;
            while (sub->try_pop(drain)) {}
        }
    }
    state.SetLabel(w.name);
}

BENCHMARK(BM_BusPublish_NSubs)->Arg(1)->Arg(2)->Arg(5);

// --- Subscription benchmarks ---

static void BM_SubscriptionPushPop(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    std::vector<synnax::channel::Key> keys(w.channels);
    for (uint32_t i = 0; i < w.channels; i++)
        keys[i] = i + 1;
    driver::bypass::Subscription sub(keys);
    for (auto _: state) {
        sub.push(make_frame(w.channels, w.samples));
        x::telem::Frame out;
        sub.try_pop(out);
        benchmark::DoNotOptimize(out);
    }
    state.SetBytesProcessed(
        static_cast<int64_t>(state.iterations()) * static_cast<int64_t>(w.total_bytes())
    );
    state.SetLabel(w.name);
}

BENCHMARK(BM_SubscriptionPushPop)->DenseRange(0, NUM_WORKLOADS - 1);

static void BM_SubscriptionCrossThread(benchmark::State &state) {
    const auto &w = WORKLOADS[2];
    std::vector<synnax::channel::Key> keys(w.channels);
    for (uint32_t i = 0; i < w.channels; i++)
        keys[i] = i + 1;
    driver::bypass::Subscription sub(keys);
    std::atomic<bool> done{false};
    std::thread producer([&] {
        while (!done.load(std::memory_order_relaxed))
            sub.push(make_frame(w.channels, w.samples));
    });
    for (auto _: state) {
        x::telem::Frame out;
        sub.pop(out);
        benchmark::DoNotOptimize(out);
    }
    done.store(true);
    sub.close();
    producer.join();
    state.SetLabel(w.name);
}

BENCHMARK(BM_SubscriptionCrossThread);

// --- Authority filter benchmarks ---

static void BM_AuthorityFilter_AllPass(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    driver::control::States states;
    x::control::Subject subject{.key = "bench-key", .name = "bench"};
    auto frame = make_frame(w.channels, w.samples);
    for (auto _: state) {
        auto filtered = states.filter(frame, subject);
        benchmark::DoNotOptimize(filtered);
    }
    state.SetBytesProcessed(
        static_cast<int64_t>(state.iterations()) * static_cast<int64_t>(w.total_bytes())
    );
    state.SetLabel(w.name);
}

BENCHMARK(BM_AuthorityFilter_AllPass)->DenseRange(0, NUM_WORKLOADS - 1);

static void BM_AuthorityFilter_HalfPass(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    driver::control::States states;
    x::control::Subject subject{.key = "bench-key", .name = "bench"};
    x::control::Subject other{.key = "other-key", .name = "other"};
    for (uint32_t ch = 1; ch <= w.channels; ch++) {
        if (ch % 2 == 0) {
            x::control::Update<synnax::channel::Key> update;
            update.transfers.push_back(
                x::control::Transfer<synnax::channel::Key>{
                    .from = std::nullopt,
                    .to = x::control::State<synnax::channel::Key>{
                        .subject = other,
                        .resource = ch
                    },
                }
            );
            states.apply(update);
        }
    }
    auto frame = make_frame(w.channels, w.samples);
    for (auto _: state) {
        auto filtered = states.filter(frame, subject);
        benchmark::DoNotOptimize(filtered);
    }
    state.SetLabel(w.name);
}

BENCHMARK(BM_AuthorityFilter_HalfPass)->DenseRange(0, NUM_WORKLOADS - 1);

static void BM_AuthorityFilter_NonePass(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    driver::control::States states;
    x::control::Subject subject{.key = "bench-key", .name = "bench"};
    x::control::Subject other{.key = "other-key", .name = "other"};
    for (uint32_t ch = 1; ch <= w.channels; ch++) {
        x::control::Update<synnax::channel::Key> update;
        update.transfers.push_back(
            x::control::Transfer<synnax::channel::Key>{
                .from = std::nullopt,
                .to = x::control::State<synnax::channel::Key>{
                    .subject = other,
                    .resource = ch
                },
            }
        );
        states.apply(update);
    }
    auto frame = make_frame(w.channels, w.samples);
    for (auto _: state) {
        auto filtered = states.filter(frame, subject);
        benchmark::DoNotOptimize(filtered);
    }
    state.SetLabel(w.name);
}

BENCHMARK(BM_AuthorityFilter_NonePass)->DenseRange(0, NUM_WORKLOADS - 1);

// --- Move-based authority filter benchmarks ---

static void BM_AuthorityFilterMove_AllPass(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    driver::control::States states;
    x::control::Subject subject{.key = "bench-key", .name = "bench"};
    for (auto _: state) {
        state.PauseTiming();
        auto frame = make_frame(w.channels, w.samples);
        state.ResumeTiming();
        auto filtered = states.filter(std::move(frame), subject);
        benchmark::DoNotOptimize(filtered);
    }
    state.SetBytesProcessed(
        static_cast<int64_t>(state.iterations()) * static_cast<int64_t>(w.total_bytes())
    );
    state.SetLabel(w.name);
}

BENCHMARK(BM_AuthorityFilterMove_AllPass)->DenseRange(0, NUM_WORKLOADS - 1);

static void BM_AuthorityFilterMove_HalfPass(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    driver::control::States states;
    x::control::Subject subject{.key = "bench-key", .name = "bench"};
    x::control::Subject other{.key = "other-key", .name = "other"};
    for (uint32_t ch = 1; ch <= w.channels; ch++) {
        if (ch % 2 == 0) {
            x::control::Update<synnax::channel::Key> update;
            update.transfers.push_back(
                x::control::Transfer<synnax::channel::Key>{
                    .from = std::nullopt,
                    .to = x::control::State<synnax::channel::Key>{
                        .subject = other,
                        .resource = ch
                    },
                }
            );
            states.apply(update);
        }
    }
    for (auto _: state) {
        state.PauseTiming();
        auto frame = make_frame(w.channels, w.samples);
        state.ResumeTiming();
        auto filtered = states.filter(std::move(frame), subject);
        benchmark::DoNotOptimize(filtered);
    }
    state.SetLabel(w.name);
}

BENCHMARK(BM_AuthorityFilterMove_HalfPass)->DenseRange(0, NUM_WORKLOADS - 1);

static void BM_AuthorityFilterMove_NonePass(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    driver::control::States states;
    x::control::Subject subject{.key = "bench-key", .name = "bench"};
    x::control::Subject other{.key = "other-key", .name = "other"};
    for (uint32_t ch = 1; ch <= w.channels; ch++) {
        x::control::Update<synnax::channel::Key> update;
        update.transfers.push_back(
            x::control::Transfer<synnax::channel::Key>{
                .from = std::nullopt,
                .to = x::control::State<synnax::channel::Key>{
                    .subject = other,
                    .resource = ch
                },
            }
        );
        states.apply(update);
    }
    for (auto _: state) {
        state.PauseTiming();
        auto frame = make_frame(w.channels, w.samples);
        state.ResumeTiming();
        auto filtered = states.filter(std::move(frame), subject);
        benchmark::DoNotOptimize(filtered);
    }
    state.SetLabel(w.name);
}

BENCHMARK(BM_AuthorityFilterMove_NonePass)->DenseRange(0, NUM_WORKLOADS - 1);

// --- End-to-end benchmarks ---

namespace {
/// @brief a Core writer that copies each frame, as an encode for the Core does, and
/// keeps nothing, so the bench does not grow its memory with every write.
class CopyWriter final : public driver::pipeline::Writer {
public:
    x::errors::Error write(const x::telem::Frame &fr) override {
#if defined(BENCH_NOCOPY)
        benchmark::DoNotOptimize(fr);
#elif defined(BENCH_BUSY)
        const auto until = std::chrono::steady_clock::now() +
                           std::chrono::nanoseconds(BENCH_BUSY);
        while (std::chrono::steady_clock::now() < until) {}
        benchmark::DoNotOptimize(fr);
#elif defined(BENCH_TOUCH)
        thread_local std::vector<std::byte> buf;
        size_t n = 0;
        for (const auto &s: *fr.series)
            n += s.byte_size();
        if (buf.size() < n) buf.resize(n);
        size_t at = 0;
        for (const auto &s: *fr.series) {
            std::memcpy(buf.data() + at, s.data(), s.byte_size());
            at += s.byte_size();
        }
        benchmark::DoNotOptimize(buf.data());
#else
        auto copy = fr.deep_copy();
        benchmark::DoNotOptimize(copy);
#endif
        return x::errors::NIL;
    }

    x::errors::Error close() override { return x::errors::NIL; }
};

/// @brief opens a CopyWriter.
class CopyWriterFactory final : public driver::pipeline::WriterFactory {
public:
    std::pair<std::unique_ptr<driver::pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<CopyWriter>(), x::errors::NIL};
    }
};

/// @brief a bypass writer that forwards to a CopyWriter, with a bus subscription to its
/// channels. It registers the channels and their authority as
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
            this->states->apply_increase(subject, key, x::control::AUTHORITY_ABSOLUTE);
        this->writer = std::make_unique<driver::bypass::pipeline::Writer>(
            std::make_unique<driver::bypass::pipeline::Forwarder>(
                std::make_shared<CopyWriterFactory>(),
                synnax::framer::WriterConfig{.channels = this->keys}
            ),
            this->bus,
            this->states,
            synnax::framer::WriterConfig{.channels = this->keys, .subject = subject}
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

/// Writes a new frame each iteration through write_and_clear, as a task does after
/// each read. The frame shares
/// the sample buffers of one template frame, so the bench times the write, not a fill.
static void BM_EndToEnd(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    EndToEnd e2e(w);
    const auto source = make_frame(w.channels, w.samples);
    x::telem::Frame frame(w.channels);
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        for (size_t i = 0; i < source.size(); i++)
            frame.emplace(
                source.channels->at(i),
#ifdef BENCH_FRESH
                source.series->at(i).deep_copy()
#else
                source.series->at(i).shallow_copy()
#endif
            );
        static_cast<void>(e2e.writer->write_and_clear(frame));
        e2e.pop();
        latency.record(std::chrono::steady_clock::now() - start);
    }
    latency.report(state);
    report(state, w);
}

BENCHMARK(BM_EndToEnd)->DenseRange(0, NUM_WORKLOADS - 1);

/// Writes as BM_EndToEnd does, but starts one write each 10 times the P50 of a write on
/// the task thread, as a task that reads at a fixed rate does. The forwarder keeps up,
/// so the case times the hand-off alone.
static void BM_EndToEndFixedRate(benchmark::State &state) {
    const auto &w = WORKLOADS[state.range(0)];
    EndToEnd e2e(w);
    const auto source = make_frame(w.channels, w.samples);
    x::telem::Frame frame(w.channels);
    const auto interval = std::chrono::microseconds(w.samples >= 4000 ? 500 : 20);
    auto next = std::chrono::steady_clock::now();
    x::bench::Latency latency;
    for (auto _: state) {
        state.PauseTiming();
        next += interval;
        while (std::chrono::steady_clock::now() < next) {}
        state.ResumeTiming();
        const auto start = std::chrono::steady_clock::now();
        for (size_t i = 0; i < source.size(); i++)
            frame.emplace(source.channels->at(i), source.series->at(i).shallow_copy());
        static_cast<void>(e2e.writer->write_and_clear(frame));
        e2e.pop();
        latency.record(std::chrono::steady_clock::now() - start);
    }
    latency.report(state);
    report(state, w);
}

BENCHMARK(BM_EndToEndFixedRate)->DenseRange(0, NUM_WORKLOADS - 1);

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
