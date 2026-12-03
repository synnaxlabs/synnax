// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "benchmark/benchmark.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/pipeline/writer.h"
#include "driver/control/state.h"

namespace {
class NullWriter final : public driver::pipeline::Writer {
public:
    x::errors::Error write(const x::telem::Frame &) override { return x::errors::NIL; }
    x::errors::Error close() override { return x::errors::NIL; }
};

class NullFactory final : public driver::pipeline::WriterFactory {
public:
    std::pair<std::unique_ptr<driver::pipeline::Writer>, x::errors::Error>
    open_writer(const synnax::framer::WriterConfig &) override {
        return {std::make_unique<NullWriter>(), x::errors::NIL};
    }
};

std::pair<std::vector<synnax::channel::Channel>, x::errors::Error>
retrieve(const std::vector<synnax::channel::Key> &keys) {
    std::vector<synnax::channel::Channel> channels(keys.size());
    for (size_t i = 0; i < keys.size(); i++)
        channels[i].key = keys[i];
    return {channels, x::errors::NIL};
}

std::vector<synnax::channel::Key> keys(const int64_t count) {
    std::vector<synnax::channel::Key> out;
    for (int64_t i = 1; i <= count; i++)
        out.push_back(static_cast<synnax::channel::Key>(i));
    return out;
}

x::telem::Frame make_frame(const std::vector<synnax::channel::Key> &channels) {
    x::telem::Frame frame(channels.size());
    for (const auto key: channels)
        frame.emplace(key, x::telem::Series(std::vector<float>{1.0f}));
    return frame;
}

/// @brief writers that the bypass WriterFactory opens on the same channels, the last
/// with the most authority.
struct Writers {
    std::shared_ptr<driver::control::States> states;
    driver::bypass::pipeline::WriterFactory factory;
    std::vector<std::unique_ptr<driver::pipeline::Writer>> all;

    Writers(
        const std::vector<synnax::channel::Key> &channels,
        const int64_t count,
        std::shared_ptr<driver::control::States> states =
            std::make_shared<driver::control::States>()
    ):
        states(std::move(states)),
        factory(
            std::make_shared<NullFactory>(),
            std::make_shared<driver::bypass::Bus>(),
            this->states,
            0,
            retrieve
        ) {
        for (int64_t i = 0; i < count; i++) {
            const auto name = "w" + std::to_string(i);
            auto [writer, err] = this->factory.open_writer({
                .channels = channels,
                .authorities = {static_cast<x::control::Authority>(100 + i)},
                .subject = {.key = name, .name = name},
            });
            this->all.push_back(std::move(writer));
        }
    }

    Writers(const Writers &) = delete;
    Writers &operator=(const Writers &) = delete;

    ~Writers() {
        for (auto &writer: this->all)
            benchmark::DoNotOptimize(writer->close());
    }
};

/// @brief writes frames as the acquisition pipeline does: each a new frame that the
/// writer may take.
x::errors::Error write(driver::pipeline::Writer &writer, x::telem::Frame &frame) {
    return writer.write_and_clear(frame);
}

/// @brief new frames for the writes of a benchmark, made outside its timing.
class Frames {
    static constexpr size_t BATCH = 1000;
    std::vector<synnax::channel::Key> channels;
    std::vector<x::telem::Frame> frames;
    size_t next = 0;

public:
    explicit Frames(std::vector<synnax::channel::Key> channels):
        channels(std::move(channels)) {}

    x::telem::Frame &next_frame(benchmark::State &state) {
        if (this->next == this->frames.size()) {
            state.PauseTiming();
            this->frames.clear();
            for (size_t i = 0; i < BATCH; i++)
                this->frames.push_back(make_frame(this->channels));
            this->next = 0;
            state.ResumeTiming();
        }
        return this->frames[this->next++];
    }
};
}

/// @brief the cost of a write by the writer that holds every channel. Args: channels
/// per frame and writers open on those channels.
static void BM_WriteByHolder(benchmark::State &state) {
    const auto channels = keys(state.range(0));
    Writers writers(channels, state.range(1));
    Frames frames(channels);
    auto &holder = *writers.all.back();
    for (auto _: state)
        benchmark::DoNotOptimize(write(holder, frames.next_frame(state)));
    state.SetItemsProcessed(state.iterations());
}

BENCHMARK(BM_WriteByHolder)->ArgsProduct({{10, 100}, {1, 4}});

/// @brief the cost of a write by a writer that holds no channel, so the bus gets
/// nothing. Args: channels per frame and writers open on those channels.
static void BM_WriteWithoutControl(benchmark::State &state) {
    const auto channels = keys(state.range(0));
    Writers writers(channels, state.range(1));
    Frames frames(channels);
    auto &other = *writers.all.front();
    for (auto _: state)
        benchmark::DoNotOptimize(write(other, frames.next_frame(state)));
    state.SetItemsProcessed(state.iterations());
}

BENCHMARK(BM_WriteWithoutControl)->ArgsProduct({{10, 100}, {4}});

/// @brief the cost of a write that the pipeline repeats after a failed write. The
/// caller keeps the frame, so the writer copies it. Args: channels per frame.
static void BM_Rewrite(benchmark::State &state) {
    const auto channels = keys(state.range(0));
    Writers writers(channels, 1);
    const auto frame = make_frame(channels);
    auto &holder = *writers.all.back();
    for (auto _: state)
        benchmark::DoNotOptimize(holder.rewrite(frame));
    state.SetItemsProcessed(state.iterations());
}

BENCHMARK(BM_Rewrite)->Arg(10)->Arg(100);

/// @brief the cost of an authority change and its return while the Core is connected:
/// the holder lowers its authority below the next writer, then raises it again. Args:
/// channels per writer.
static void BM_AuthorityChange(benchmark::State &state) {
    const auto channels = keys(state.range(0));
    Writers writers(channels, 2);
    auto &holder = *writers.all.back();
    for (auto _: state) {
        benchmark::DoNotOptimize(holder.set_authority({.authorities = {50}}));
        benchmark::DoNotOptimize(holder.set_authority({.authorities = {200}}));
    }
    state.SetItemsProcessed(state.iterations());
}

BENCHMARK(BM_AuthorityChange)->Arg(10)->Arg(100);

/// @brief the cost of a local hand-off and its return while the Core is lost: the
/// holder lowers its authority, so the next writer takes its channels, then raises it
/// and takes them back. Args: channels per writer.
static void BM_HandOff(benchmark::State &state) {
    const auto channels = keys(state.range(0));
    auto states = std::make_shared<driver::control::States>();
    states->disconnect();
    Writers writers(channels, 2, states);
    auto &holder = *writers.all.back();
    for (auto _: state) {
        benchmark::DoNotOptimize(holder.set_authority({.authorities = {50}}));
        benchmark::DoNotOptimize(holder.set_authority({.authorities = {200}}));
    }
    state.SetItemsProcessed(state.iterations());
}

BENCHMARK(BM_HandOff)->Arg(10)->Arg(100);
