// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Measures the spill of a Forwarder whose queue is full: the time a write holds the
// task thread, and the frames per second that the forwarder sends back from the spool
// compared to frames from its queue.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <filesystem>
#include <memory>
#include <mutex>
#include <thread>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/uuid/uuid.h"

#include "driver/bypass/pipeline/forwarder.h"
#include "driver/spool/spool.h"

namespace driver::bypass::pipeline {
namespace {
/// @brief opens Core writers that take frames only once open, and count them.
class GateFactory final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    bool open = false;
    size_t written = 0;

    class Writer final : public ::driver::pipeline::Writer {
        GateFactory &factory;

    public:
        explicit Writer(GateFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            std::unique_lock lock(this->factory.mu);
            this->factory.cv.wait(lock, [this] { return this->factory.open; });
            this->factory.written++;
            this->factory.cv.notify_all();
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    void set_open() {
        {
            std::lock_guard lock(this->mu);
            this->open = true;
        }
        this->cv.notify_all();
    }

    void wait_for(const size_t frames) {
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [&] { return this->written >= frames; });
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

x::telem::Frame make_frame(const size_t channels, const size_t samples) {
    x::telem::Frame fr(channels);
    for (size_t c = 0; c < channels; c++)
        fr.emplace(
            static_cast<synnax::channel::Key>(c + 1),
            x::telem::Series(std::vector<float>(samples, 1.5f))
        );
    return fr;
}

struct Fixture {
    std::filesystem::path dir;
    std::shared_ptr<spool::Spool> spool;
    std::shared_ptr<GateFactory> server = std::make_shared<GateFactory>();
    std::unique_ptr<Forwarder> forwarder;

    Fixture(const size_t channels, const bool spilled) {
        this->dir = std::filesystem::temp_directory_path() /
                    ("spill_bench_" + x::uuid::create().to_string());
        auto [opened, err] = spool::Spool::open({.dir = this->dir});
        if (err) throw std::runtime_error(err.message());
        this->spool = std::move(opened);
        spool::Header header{.cluster = x::uuid::create()};
        for (size_t c = 0; c < channels; c++) {
            header.channels.push_back(static_cast<std::uint32_t>(c + 1));
            header.indexes.push_back(0);
            header.data_types.push_back(x::telem::FLOAT32_T);
        }
        std::vector<synnax::channel::Key> keys(
            header.channels.begin(),
            header.channels.end()
        );
        this->forwarder = std::make_unique<Forwarder>(
            this->server,
            synnax::framer::WriterConfig{.channels = keys},
            ForwarderConfig{
                .budget = std::make_shared<Budget>(spilled ? 1 : size_t{1} << 34),
                .spool = this->spool,
                .segment_header =
                    [header] {
                        return std::pair<spool::Header, x::errors::Error>{
                            header,
                            x::errors::NIL
                        };
                    },
                .spill_size = size_t{1} << 34,
            }
        );
    }

    ~Fixture() {
        this->server->set_open();
        this->forwarder = nullptr;
        this->spool = nullptr;
        std::filesystem::remove_all(this->dir);
    }
};

/// @brief the time that a write holds the task thread while the queue is full.
void spill_write(benchmark::State &state) {
    const auto channels = static_cast<size_t>(state.range(0));
    const auto samples = static_cast<size_t>(state.range(1));
    Fixture fx(channels, true);
    const auto fr = make_frame(channels, samples);
    for (auto _: state) {
        auto copy = fr.shallow_copy();
        static_cast<void>(fx.forwarder->write(copy));
    }
    state.SetItemsProcessed(state.iterations());
}

/// @brief the frames per second that the forwarder sends to the Core once it opens,
/// from the spool when spilled and from its queue when not.
void send_back(benchmark::State &state) {
    const auto channels = static_cast<size_t>(state.range(0));
    const auto samples = static_cast<size_t>(state.range(1));
    const bool spilled = state.range(2) != 0;
    constexpr size_t frames = 20000;
    const auto fr = make_frame(channels, samples);
    for (auto _: state) {
        Fixture fx(channels, spilled);
        for (size_t i = 0; i < frames; i++) {
            auto copy = fr.shallow_copy();
            static_cast<void>(fx.forwarder->write(copy));
        }
        const auto start = std::chrono::steady_clock::now();
        fx.server->set_open();
        fx.server->wait_for(frames);
        state.SetIterationTime(
            std::chrono::duration<double>(std::chrono::steady_clock::now() - start)
                .count()
        );
    }
    state.SetItemsProcessed(static_cast<std::int64_t>(state.iterations() * frames));
}

/// @brief the frames per second that a held and buffered spool segment stores, as a
/// spill does, and reads back.
void spool_codec(benchmark::State &state) {
    const auto channels = static_cast<size_t>(state.range(0));
    const auto samples = static_cast<size_t>(state.range(1));
    const bool read = state.range(2) != 0;
    constexpr size_t frames = 20000;
    const auto fr = make_frame(channels, samples);
    for (auto _: state) {
        const auto dir = std::filesystem::temp_directory_path() /
                         ("spool_codec_" + x::uuid::create().to_string());
        auto [opened, err] = spool::Spool::open({.dir = dir});
        if (err) throw std::runtime_error(err.message());
        std::shared_ptr<spool::Spool> sp = std::move(opened);
        spool::Header header{.cluster = x::uuid::create()};
        for (size_t c = 0; c < channels; c++) {
            header.channels.push_back(static_cast<std::uint32_t>(c + 1));
            header.indexes.push_back(0);
            header.data_types.push_back(x::telem::FLOAT32_T);
        }
        auto start = std::chrono::steady_clock::now();
        {
            auto [writer, w_err] = sp->open_writer(header, true, true);
            for (size_t i = 0; i < frames; i++)
                static_cast<void>(writer->write(fr));
            static_cast<void>(writer->close());
        }
        if (read) {
            start = std::chrono::steady_clock::now();
            auto [reader, r_err] = sp->open_reader(0);
            while (reader->read().first.has_value()) {}
        }
        state.SetIterationTime(
            std::chrono::duration<double>(std::chrono::steady_clock::now() - start)
                .count()
        );
        sp = nullptr;
        std::filesystem::remove_all(dir);
    }
    state.SetItemsProcessed(static_cast<std::int64_t>(state.iterations() * frames));
}

/// @brief the time of one stored read offset, the sync that a spill replay pays at
/// each commit.
void offset_commit(benchmark::State &state) {
    const auto dir = std::filesystem::temp_directory_path() /
                     ("offset_commit_" + x::uuid::create().to_string());
    auto [sp, err] = spool::Spool::open({.dir = dir});
    if (err) throw std::runtime_error(err.message());
    const auto fr = make_frame(1, 1);
    {
        auto [writer, w_err] = sp->open_writer(
            {.cluster = x::uuid::create(),
             .channels = {1},
             .indexes = {0},
             .data_types = {x::telem::FLOAT32_T}},
            true
        );
        static_cast<void>(writer->write(fr));
        static_cast<void>(writer->close());
    }
    auto [reader, r_err] = sp->open_reader(0);
    static_cast<void>(reader->read());
    for (auto _: state)
        if (const auto c_err = reader->commit())
            throw std::runtime_error(c_err.message());
    reader.reset();
    sp = nullptr;
    std::filesystem::remove_all(dir);
}

/// @brief the time of a claim at the first open of a writer, over a spool with
/// state.range(0) segments of other tasks.
void claim(benchmark::State &state) {
    const auto dir = std::filesystem::temp_directory_path() /
                     ("claim_" + x::uuid::create().to_string());
    auto [sp, err] = spool::Spool::open({.dir = dir});
    if (err) throw std::runtime_error(err.message());
    const auto fr = make_frame(1, 1);
    const spool::Header header{
        .cluster = x::uuid::create(),
        .channels = {1},
        .indexes = {0},
        .data_types = {x::telem::FLOAT32_T},
        .task = x::uuid::create(),
    };
    for (std::int64_t i = 0; i < state.range(0); i++) {
        auto other = header;
        other.task = x::uuid::create();
        auto [writer, w_err] = sp->open_writer(other);
        static_cast<void>(writer->write(fr));
        static_cast<void>(writer->close());
    }
    for (auto _: state)
        benchmark::DoNotOptimize(sp->claim([&](const spool::Header &h) {
            return h.task == header.task;
        }));
    sp = nullptr;
    std::filesystem::remove_all(dir);
}

/// @brief the time to open a spool that holds state.range(0) segments of one frame,
/// as a Driver does at its start.
void open(benchmark::State &state) {
    const auto dir = std::filesystem::temp_directory_path() /
                     ("open_" + x::uuid::create().to_string());
    {
        auto [sp, err] = spool::Spool::open({.dir = dir});
        if (err) throw std::runtime_error(err.message());
        const auto fr = make_frame(1, 1);
        const spool::Header header{
            .cluster = x::uuid::create(),
            .channels = {1},
            .indexes = {0},
            .data_types = {x::telem::FLOAT32_T},
            .task = x::uuid::create(),
        };
        for (std::int64_t i = 0; i < state.range(0); i++) {
            auto [writer, w_err] = sp->open_writer(header);
            static_cast<void>(writer->write(fr));
            static_cast<void>(writer->close());
        }
    }
    for (auto _: state) {
        auto [sp, err] = spool::Spool::open({.dir = dir});
        if (err) throw std::runtime_error(err.message());
        benchmark::DoNotOptimize(sp);
    }
    std::filesystem::remove_all(dir);
}

/// @brief a Core writer that records the time from each write() of the forwarder to
/// its arrival.
class LatencyFactory final : public ::driver::pipeline::WriterFactory {
public:
    std::atomic<std::int64_t> sent_at{0};
    std::atomic<std::int64_t> latency{-1};

private:
    class Writer final : public ::driver::pipeline::Writer {
        LatencyFactory &factory;

    public:
        explicit Writer(LatencyFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            const auto
                now = std::chrono::steady_clock::now().time_since_epoch().count();
            this->factory.latency.store(
                now - this->factory.sent_at.load(std::memory_order_acquire),
                std::memory_order_release
            );
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

/// @returns the value at p of the sorted values.
double at_percentile(const std::vector<std::int64_t> &sorted, const double p) {
    const auto i = static_cast<size_t>(p * static_cast<double>(sorted.size() - 1));
    return static_cast<double>(sorted[i]);
}

/// @brief the time from a write to its arrival at the Core writer, on the live path of
/// a forwarder with a spool and no outage pending. One frame is in flight at a time.
void live_latency(benchmark::State &state) {
    const auto channels = static_cast<size_t>(state.range(0));
    const auto dir = std::filesystem::temp_directory_path() /
                     ("live_latency_" + x::uuid::create().to_string());
    auto [sp, err] = spool::Spool::open({.dir = dir});
    if (err) throw std::runtime_error(err.message());
    std::shared_ptr<spool::Spool> spool_ptr = std::move(sp);
    spool::Header header{.cluster = x::uuid::create()};
    for (size_t c = 0; c < channels; c++) {
        header.channels.push_back(static_cast<std::uint32_t>(c + 1));
        header.indexes.push_back(0);
        header.data_types.push_back(x::telem::FLOAT32_T);
    }
    const auto server = std::make_shared<LatencyFactory>();
    std::vector<std::int64_t> latencies;
    latencies.reserve(state.max_iterations);
    {
        Forwarder forwarder(
            server,
            synnax::framer::WriterConfig{
                .channels = {header.channels.begin(), header.channels.end()}
            },
            ForwarderConfig{
                .spool = std::move(spool_ptr),
                .segment_header = [header] {
                    return std::pair<spool::Header, x::errors::Error>{
                        header,
                        x::errors::NIL
                    };
                },
            }
        );
        if (const auto o_err = forwarder.opened())
            throw std::runtime_error(o_err.message());
        for (auto _: state) {
            auto fr = make_frame(channels, 1);
            server->latency.store(-1, std::memory_order_release);
            server->sent_at.store(
                std::chrono::steady_clock::now().time_since_epoch().count(),
                std::memory_order_release
            );
            if (const auto w_err = forwarder.write(fr))
                throw std::runtime_error(w_err.message());
            std::int64_t latency = -1;
            while ((latency = server->latency.load(std::memory_order_acquire)) < 0)
                std::this_thread::yield();
            latencies.push_back(latency);
        }
        static_cast<void>(forwarder.close());
    }
    sp = nullptr;
    std::filesystem::remove_all(dir);
    std::ranges::sort(latencies);
    state.counters["p50_us"] = at_percentile(latencies, 0.5) / 1e3;
    state.counters["p99_us"] = at_percentile(latencies, 0.99) / 1e3;
    state.counters["p100_us"] = at_percentile(latencies, 1.0) / 1e3;
}
}

BENCHMARK(live_latency)->Arg(1)->Arg(100)->Iterations(100000);

/// @brief opens Core writers once the Core is reachable, and notes when a frame whose
/// first sample is LIVE reaches one.
class OutageFactory final : public ::driver::pipeline::WriterFactory {
public:
    static constexpr float LIVE = 2.5f;

private:
    std::mutex mu;
    std::condition_variable cv;
    bool reachable = false;
    bool live = false;

    class Writer final : public ::driver::pipeline::Writer {
        OutageFactory &factory;

    public:
        explicit Writer(OutageFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            if (fr.empty() || fr.series->front().at<float>(0) != LIVE)
                return x::errors::NIL;
            {
                std::lock_guard lock(this->factory.mu);
                this->factory.live = true;
            }
            this->factory.cv.notify_all();
            return x::errors::NIL;
        }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    void restore() {
        std::lock_guard lock(this->mu);
        this->reachable = true;
    }

    void wait_for_live() {
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [&] { return this->live; });
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        std::lock_guard lock(this->mu);
        if (!this->reachable) return {nullptr, freighter::UNREACHABLE};
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

/// @brief the time from the return of the Core to the first live frame that reaches
/// it, after an outage of state.range(0) frames in the spool. The task reads the live
/// frame once the writer opens. after_open_ms leaves out the open, whose sync of the
/// spool depends on how much of the outage is not yet on disk.
void first_live(benchmark::State &state) {
    const auto frames = static_cast<size_t>(state.range(0));
    constexpr size_t channels = 10;
    // Each frame carries the time range of its samples, as a read of the task does.
    const auto at = [](const size_t i, const float value) {
        auto fr = make_frame(channels, 1);
        for (auto &series: *fr.series) {
            series = x::telem::Series(std::vector{value});
            series.time_range = {
                x::telem::Timestamp(static_cast<std::int64_t>(i) + 1),
                x::telem::Timestamp(static_cast<std::int64_t>(i) + 2),
            };
        }
        return fr;
    };
    double after_open = 0;
    for (auto _: state) {
        const auto dir = std::filesystem::temp_directory_path() /
                         ("spill_bench_" + x::uuid::create().to_string());
        auto [opened, err] = spool::Spool::open({.dir = dir});
        if (err) throw std::runtime_error(err.message());
        std::shared_ptr<spool::Spool> sp = std::move(opened);
        spool::Header header{.cluster = x::uuid::create(), .task = x::uuid::create()};
        for (size_t c = 0; c < channels; c++) {
            header.channels.push_back(static_cast<std::uint32_t>(c + 1));
            header.indexes.push_back(0);
            header.data_types.push_back(x::telem::FLOAT32_T);
        }
        const auto server = std::make_shared<OutageFactory>();
        auto stored = std::make_shared<std::atomic<size_t>>(0);
        auto is_open = std::make_shared<std::atomic<bool>>(false);
        const auto budget = std::make_shared<Budget>(OutageConfig{}.queue_size);
        auto forwarder = std::make_unique<Forwarder>(
            server,
            synnax::framer::WriterConfig{
                .channels = {header.channels.begin(), header.channels.end()}
            },
            ForwarderConfig{
                .budget = budget,
                .on_open = [is_open] { *is_open = true; },
                .breaker = {.base_interval = x::telem::HOUR},
                .spool = sp,
                .segment_header =
                    [header] {
                        return std::pair<spool::Header, x::errors::Error>{
                            header,
                            x::errors::NIL
                        };
                    },
                .filter =
                    [stored](const x::telem::Frame &f) {
                        ++*stored;
                        return f.shallow_copy();
                    },
            }
        );
        for (size_t i = 0; i < frames; i++) {
            auto fr = at(i, 1.5f);
            static_cast<void>(forwarder->write(fr));
        }
        // The filter sees each frame at the write or at the spool, and the queue frees
        // its budget once the spool holds the frames.
        while (stored->load() < frames || budget->used() > 0)
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
        const auto start = std::chrono::steady_clock::now();
        server->restore();
        forwarder->retry();
        // A frame read before the open would join the outage.
        while (!is_open->load())
            std::this_thread::yield();
        const auto open = std::chrono::steady_clock::now();
        auto live = at(frames, OutageFactory::LIVE);
        static_cast<void>(forwarder->write(live));
        server->wait_for_live();
        const auto end = std::chrono::steady_clock::now();
        state.SetIterationTime(std::chrono::duration<double>(end - start).count());
        after_open += std::chrono::duration<double, std::milli>(end - open).count();
        static_cast<void>(forwarder->close());
        forwarder = nullptr;
        sp = nullptr;
        std::filesystem::remove_all(dir);
    }
    state.counters["after_open_ms"] = after_open /
                                      static_cast<double>(state.iterations());
}

BENCHMARK(first_live)
    ->Arg(20000)
    ->Arg(200000)
    ->Unit(benchmark::kMillisecond)
    ->UseManualTime()
    ->Iterations(3);
BENCHMARK(claim)->Arg(10)->Arg(100)->Arg(1000)->Unit(benchmark::kMillisecond);
BENCHMARK(open)->Arg(10)->Arg(100)->Arg(1000)->Unit(benchmark::kMillisecond);
BENCHMARK(offset_commit)->Unit(benchmark::kMillisecond)->Iterations(200);
BENCHMARK(spool_codec)
    ->Args({10, 1, 0})
    ->Args({10, 1, 1})
    ->Args({100, 4, 0})
    ->Args({100, 4, 1})
    ->Unit(benchmark::kMillisecond)
    ->UseManualTime()
    ->Iterations(3);
BENCHMARK(spill_write)->Args({10, 1})->Args({100, 4})->Iterations(100000);
BENCHMARK(spill_write)->Args({100, 1000})->Iterations(2000);
BENCHMARK(send_back)
    ->Args({10, 1, 0})
    ->Args({10, 1, 1})
    ->Args({100, 4, 0})
    ->Args({100, 4, 1})
    ->Unit(benchmark::kMillisecond)
    ->UseManualTime()
    ->Iterations(3);
}
