// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/bench/latency.h"

#include "driver/bypass/bypass.h"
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

[[maybe_unused]] const FrameWorkload WORKLOADS[] = {
    {"small_cmd", 10, 1},
    {"medium", 10, 1000},
    {"large_acq", 30, 4000},
};
[[maybe_unused]] constexpr int NUM_WORKLOADS = 3;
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
