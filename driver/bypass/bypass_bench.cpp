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
#include <memory>
#include <mutex>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/bench/latency.h"

#include "driver/bypass/bypass.h"

namespace {
x::telem::Frame make_frame(const uint32_t num_channels, const size_t samples) {
    std::vector<float> data(samples, 1.0f);
    x::telem::Frame frame(num_channels);
    for (uint32_t ch = 1; ch <= num_channels; ch++)
        frame.emplace(ch, x::telem::Series(data));
    return frame;
}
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

namespace {
/// @brief a bus with an index channel 1 and data channels 2 to channels + 1 on it, a
/// subscriber that reads every data channel, and one open writer per benchmark thread
/// whose one time group holds every data channel.
struct GroupRig {
    driver::bypass::Bus bus;
    std::shared_ptr<driver::bypass::Subscription> sub;
    std::vector<std::shared_ptr<const driver::bypass::Origin>> origins;
    std::vector<x::telem::Frame> frames;

    GroupRig(const uint32_t channels, const int writers) {
        std::vector<synnax::channel::Channel> records(channels + 1);
        records[0].key = 1;
        records[0].is_index = true;
        std::vector<synnax::channel::Key> keys(channels);
        for (uint32_t i = 0; i < channels; i++) {
            records[i + 1].key = i + 2;
            records[i + 1].index = 1;
            keys[i] = i + 2;
        }
        this->bus.register_channels(records);
        this->sub = this->bus.subscribe(keys);
        for (int w = 0; w < writers; w++) {
            auto origin = std::make_shared<const driver::bypass::Origin>(
                static_cast<std::uint64_t>(w + 1),
                std::vector<std::vector<synnax::channel::Key>>{keys}
            );
            this->bus.open_writer(origin);
            x::telem::Frame frame(channels);
            for (const auto key: keys)
                frame.emplace(key, x::telem::Series(std::vector{1.0f}));
            frame.emplace_time(0, x::telem::Series(x::telem::Timestamp(1)));
            origin->group(frame);
            this->frames.push_back(std::move(frame));
            this->origins.push_back(std::move(origin));
        }
    }
};

/// @brief builds one GroupRig per benchmark run, for whichever thread arrives first.
class GroupBench : public benchmark::Fixture {
    std::mutex mu;
    std::shared_ptr<GroupRig> rig;

public:
    void SetUp(benchmark::State &state) override {
        std::lock_guard lock(this->mu);
        if (this->rig != nullptr) return;
        this->rig = std::make_shared<GroupRig>(
            static_cast<uint32_t>(state.range(0)),
            state.threads()
        );
    }

    void TearDown(benchmark::State &) override {
        std::lock_guard lock(this->mu);
        this->rig = nullptr;
    }

    std::shared_ptr<GroupRig> current() {
        std::lock_guard lock(this->mu);
        return this->rig;
    }
};
}

/// @brief the latency of one publish to the bus by a writer of one time group, which
/// takes an exclusive hold of the counters of the bus. Each thread is one writer, so
/// the threads wait for each other on that hold. Each thread drains the subscriber
/// after its publish: the time per iteration counts the drain, and P50, P99 and P100
/// do not. P50, P99 and P100 are those of the first thread, since a counter sums
/// across threads. Args: data channels per frame.
BENCHMARK_DEFINE_F(GroupBench, Publish)(benchmark::State &state) {
    const auto rig = this->current();
    const auto &origin = *rig->origins[state.thread_index()];
    const auto &frame = rig->frames[state.thread_index()];
    x::bench::Latency latency;
    x::telem::Frame drained;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        rig->bus.publish(frame, origin);
        latency.record(std::chrono::steady_clock::now() - start);
        while (rig->sub->try_pop(drained)) {}
    }
    if (state.thread_index() == 0) latency.report(state);
}

BENCHMARK_REGISTER_F(GroupBench, Publish)
    ->Arg(10)
    ->Arg(1000)
    ->Threads(1)
    ->Threads(8)
    ->UseRealTime();
