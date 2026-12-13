// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <mutex>
#include <stdexcept>
#include <utility>
#include <vector>

#include "benchmark/benchmark.h"

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/frame.h"
#include "driver/can/joiner.h"
#include "driver/can/port.h"
#include "driver/can/session.h"
#include "driver/can/testutil.h"

namespace driver::can { namespace {
/// @brief FRAMES is the number of frames of one iteration, which fit the queue of a
/// subscription.
constexpr std::size_t FRAMES = QUEUE_SIZE;

/// @brief Replay gives the frames of each iteration to the receive loop, and times what
/// the loop does between its reads.
class Replay final : public Backend {
    struct State {
        std::mutex mu;
        std::condition_variable cv;
        std::vector<Frame> frames;
        std::size_t next = 0;
        std::size_t batch = 0;
        bool timing = false;
        std::chrono::steady_clock::time_point returned;
        std::chrono::nanoseconds spent{0};
    };

    class ReplayPort final : public Port {
        std::shared_ptr<State> state;

    public:
        explicit ReplayPort(std::shared_ptr<State> state): state(std::move(state)) {}

        x::errors::Error read(Batch &batch, const x::telem::TimeSpan timeout) override {
            const auto entered = std::chrono::steady_clock::now();
            auto &s = *this->state;
            std::unique_lock lock(s.mu);
            if (s.timing) s.spent += entered - s.returned;
            batch.frames.clear();
            if (s.next == s.frames.size()) {
                s.timing = false;
                s.cv.notify_all();
                s.cv.wait_for(lock, timeout.chrono(), [&s] {
                    return s.next < s.frames.size();
                });
                if (s.next == s.frames.size()) return x::errors::NIL;
            }
            const auto n = std::min(s.batch, s.frames.size() - s.next);
            const auto begin = s.frames.begin() + static_cast<std::ptrdiff_t>(s.next);
            batch.frames.assign(begin, begin + static_cast<std::ptrdiff_t>(n));
            s.next += n;
            s.timing = true;
            s.returned = std::chrono::steady_clock::now();
            return x::errors::NIL;
        }

        x::errors::Error write(const Frame &, x::telem::TimeSpan) override {
            return x::errors::NIL;
        }

        x::errors::Error set_filters(const std::vector<Filter> &) override {
            return x::errors::NIL;
        }

        x::errors::Error restart() override { return x::errors::NIL; }

        void close() override {}
    };

    std::shared_ptr<State> state = std::make_shared<State>();

public:
    /// @brief gives frames to the receive loop in batches of batch frames.
    /// @returns how long the loop took between its reads.
    [[nodiscard]] std::chrono::nanoseconds
    replay(const std::vector<Frame> &frames, const std::size_t batch) const {
        auto &s = *this->state;
        std::unique_lock lock(s.mu);
        s.frames = frames;
        s.next = 0;
        s.batch = batch;
        s.spent = std::chrono::nanoseconds(0);
        s.cv.notify_all();
        s.cv.wait(lock, [&s] { return s.next == s.frames.size() && !s.timing; });
        return s.spent;
    }

    std::pair<std::unique_ptr<Port>, x::errors::Error>
    open(const synnax::can::bus::Bus &) override {
        return {std::make_unique<ReplayPort>(this->state), x::errors::NIL};
    }
};

/// @returns a classic CAN bus.
synnax::can::bus::Bus bus() {
    synnax::can::bus::Bus b;
    b.adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"};
    return b;
}

/// @brief times the receive loop for each frame of frames, which arrive in batches of
/// state.range(0) frames for one task with selected.
void run(
    benchmark::State &state,
    const std::vector<Frame> &frames,
    std::vector<Selector> selected
) {
    const auto backend = std::make_shared<Replay>();
    Sessions sessions(Session::Config{.backend = backend});
    auto [session, err] = sessions.acquire(bus(), testutil::NO_REPORT);
    if (err) throw std::runtime_error(err.message());
    const auto sub = session->subscribe(std::move(selected));
    const auto batch = static_cast<std::size_t>(state.range(0));
    for (auto _: state) {
        state.SetIterationTime(
            std::chrono::duration<double>(backend->replay(frames, batch)).count()
        );
        std::vector<Message> got;
        while (true) {
            const auto res = sub->read(got, x::telem::TimeSpan(0), FRAMES);
            if (res.first.queue > 0) throw std::runtime_error("dropped frames");
            if (got.empty()) break;
        }
    }
    state.SetItemsProcessed(
        static_cast<std::int64_t>(state.iterations()) *
        static_cast<std::int64_t>(frames.size())
    );
}

/// @brief one task that reads state.range(1) messages of one frame each.
void BM_FrameTask(benchmark::State &state) {
    const auto n = static_cast<std::uint32_t>(state.range(1));
    std::vector<Selector> selected;
    selected.reserve(n);
    for (std::uint32_t id = 0; id < n; id++)
        selected.push_back(selector(synnax::icd::CANIdentifier{.id = id}));
    std::vector<Frame> frames;
    frames.reserve(FRAMES);
    for (std::uint32_t i = 0; i < FRAMES; i++)
        frames.push_back(testutil::data_frame(i % n, {1, 2, 3, 4, 5, 6, 7, 8}));
    run(state, frames, selected);
}
BENCHMARK(BM_FrameTask)
    ->ArgNames({"batch", "messages"})
    ->ArgsProduct({{1, 1024}, {1, 32}})
    ->UseManualTime();

/// @returns the frames of message again and again, up to FRAMES.
std::vector<Frame> repeat(const std::vector<Frame> &message) {
    std::vector<Frame> frames;
    while (frames.size() + message.size() <= FRAMES)
        frames.insert(frames.end(), message.begin(), message.end());
    return frames;
}

/// @returns the selector of a J1939 group from one source.
Selector faults() {
    return selector(
        synnax::icd::CANIdentifier{
            .id = 0x18FECA21,
            .extended = true,
            .transport = synnax::icd::J1939Transport{},
        }
    );
}

/// @brief one task that reads a J1939 broadcast of state.range(1) bytes.
void BM_J1939Task(benchmark::State &state) {
    const auto size = static_cast<std::size_t>(state.range(1));
    const auto message = testutil::transfer(
        0x21,
        testutil::ALL,
        0xFECA,
        testutil::bytes(size)
    );
    run(state, repeat(message), {faults()});
}
BENCHMARK(BM_J1939Task)
    ->ArgNames({"batch", "bytes"})
    ->ArgsProduct({{1, 1024}, {9, 1785}})
    ->UseManualTime();

/// @brief one task that reads a fast packet of 223 bytes.
void BM_FastPacketTask(benchmark::State &state) {
    const synnax::icd::CANIdentifier position{
        .id = 0x0DF80521,
        .extended = true,
        .transport = synnax::icd::FastPacketTransport{},
    };
    const auto message = testutil::fast_packet(position.id, 1, testutil::bytes(223));
    run(state, repeat(message), {selector(position)});
}
BENCHMARK(BM_FastPacketTask)->ArgName("batch")->Arg(1)->Arg(1024)->UseManualTime();

/// @brief one task that reads a message of one frame and a J1939 group, on a bus that
/// carries only the first.
void BM_FrameOfJ1939Task(benchmark::State &state) {
    const auto frame = testutil::data_frame(0x100, {1, 2, 3, 4, 5, 6, 7, 8});
    run(state,
        repeat({frame}),
        {selector(synnax::icd::CANIdentifier{.id = 0x100}), faults()});
}
BENCHMARK(BM_FrameOfJ1939Task)->ArgName("batch")->Arg(1)->Arg(1024)->UseManualTime();

/// @brief one task that reads a J1939 group from every source, on a bus full of starts
/// of it that no data follows, so each start past the limit loses a transfer.
void BM_J1939TaskOnBusFullOfStarts(benchmark::State &state) {
    const auto every = selector(
        synnax::icd::CANIdentifier{
            .id = 0x18FECA00,
            .extended = true,
            .mask = 0x03FFFF00,
            .transport = synnax::icd::J1939Transport{},
        }
    );
    std::vector<Frame> frames;
    frames.reserve(FRAMES);
    for (std::size_t i = 0; i < FRAMES; i++)
        frames.push_back(
            testutil::control(
                static_cast<std::uint8_t>(i / 250),
                static_cast<std::uint8_t>(i % 250),
                {16, 0xF9, 6, 255, 0xFF},
                0xFECA
            )
        );
    run(state, frames, {every});
}
BENCHMARK(BM_J1939TaskOnBusFullOfStarts)
    ->ArgName("batch")
    ->Arg(1)
    ->Arg(1024)
    ->UseManualTime();
}}

BENCHMARK_MAIN();
