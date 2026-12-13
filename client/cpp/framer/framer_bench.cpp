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
#include <string>
#include <vector>

#include "benchmark/benchmark.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/bench/latency.h"

namespace synnax::framer { namespace {

/// @brief the frames that each repetition of a case writes.
constexpr int64_t FRAMES = 2000;
/// @brief the longest the warm-up waits for the streamer to receive a frame.
constexpr auto WARM_UP_TIMEOUT = std::chrono::seconds(30);

/// @brief a writer and a streamer on one index channel and its data channels, as the
/// Driver opens for a read task and a control loop.
struct Rig {
    synnax::Synnax client = ::new_test_client();
    std::vector<channel::Key> keys;
    Writer writer;
    Streamer streamer;
    bool writer_open = false;
    bool streamer_open = false;
    x::telem::Timestamp last;

    x::errors::Error open(const std::size_t channels) {
        auto [idx, idx_err] = this->client.channels.create(
            ::make_unique_channel_name("bench_idx"),
            x::telem::TIMESTAMP_T,
            0,
            true
        );
        if (idx_err) return idx_err;
        this->keys.push_back(idx.key);
        for (std::size_t i = 0; i < channels; i++) {
            auto [ch, err] = this->client.channels.create(
                ::make_unique_channel_name("bench_data"),
                x::telem::FLOAT64_T,
                idx.key
            );
            if (err) return err;
            this->keys.push_back(ch.key);
        }
        auto [streamer, s_err] = this->client.telem.open_streamer({this->keys});
        if (s_err) return s_err;
        this->streamer = std::move(streamer);
        this->streamer_open = true;
        this->last = x::telem::Timestamp::now();
        auto [writer, w_err] = this->client.telem.open_writer(
            ::absolute_writer_config(this->keys, this->last, "bench")
        );
        if (w_err) return w_err;
        this->writer = std::move(writer);
        this->writer_open = true;
        return this->warm_up();
    }

    /// @brief builds a frame of one sample on each channel, stamped after the last.
    x::telem::Frame next() {
        this->last = std::max(x::telem::Timestamp::now(), this->last + 1);
        x::telem::Frame fr(this->keys.size());
        fr.emplace(this->keys[0], x::telem::Series(this->last));
        for (std::size_t i = 1; i < this->keys.size(); i++)
            fr.emplace(this->keys[i], x::telem::Series(1.5));
        return fr;
    }

    /// @brief waits for the frame stamped ts, and skips older frames.
    x::errors::Error read_until(const x::telem::Timestamp ts) {
        while (true) {
            auto [fr, err] = this->streamer.read();
            if (err) return err;
            for (std::size_t i = 0; i < fr.size(); i++)
                if (fr.channels->at(i) == this->keys[0] &&
                    fr.series->at(i).at<x::telem::Timestamp>(-1) >= ts)
                    return x::errors::NIL;
        }
    }

    /// @brief writes until the streamer receives a frame, since the Core starts to
    /// send to a streamer some time after it opens. On a failed write or a timeout, it
    /// closes the sending end of the streamer, so the pending read ends.
    x::errors::Error warm_up() {
        auto read = std::async(std::launch::async, [&] {
            return this->streamer.read().second;
        });
        const auto deadline = std::chrono::steady_clock::now() + WARM_UP_TIMEOUT;
        while (read.wait_for(std::chrono::milliseconds(10)) !=
               std::future_status::ready) {
            auto err = this->writer.write(this->next());
            if (!err && std::chrono::steady_clock::now() > deadline)
                err = x::errors::Error(
                    x::errors::UNEXPECTED,
                    "the streamer received no frame during the warm-up"
                );
            if (err) {
                this->streamer.close_send();
                this->streamer_open = false;
                return err;
            }
        }
        return read.get();
    }

    ~Rig() {
        if (this->writer_open && this->writer.close()) {}
        if (this->streamer_open && this->streamer.close()) {}
    }
};

/// @brief the time from a write to the moment the streamer of the same client
/// receives it, through the Core. One frame is in flight at a time.
void BM_WriteToStream(benchmark::State &state) {
    Rig rig;
    if (auto err = rig.open(static_cast<std::size_t>(state.range(0)))) {
        state.SkipWithError(err.message());
        return;
    }
    for (auto _: state) {
        x::bench::Latency latency;
        const auto begin = std::chrono::steady_clock::now();
        for (int64_t i = 0; i < FRAMES; i++) {
            auto fr = rig.next();
            const auto start = std::chrono::steady_clock::now();
            if (auto err = rig.writer.write(fr)) {
                state.SkipWithError(err.message());
                return;
            }
            if (auto err = rig.read_until(rig.last)) {
                state.SkipWithError(err.message());
                return;
            }
            latency.record(std::chrono::steady_clock::now() - start);
        }
        const std::chrono::duration<double> elapsed = std::chrono::steady_clock::now() -
                                                      begin;
        state.SetIterationTime(elapsed.count());
        latency.report(state);
    }
}

/// @brief the time a write call takes while the writer streams frames back to back,
/// as an acquisition loop calls it. The repetition ends at a commit, which waits for
/// the Core to take the writes, since the Core can drop frames that the streamer does
/// not read.
void BM_Write(benchmark::State &state) {
    Rig rig;
    if (auto err = rig.open(static_cast<std::size_t>(state.range(0)))) {
        state.SkipWithError(err.message());
        return;
    }
    for (auto _: state) {
        x::bench::Latency latency;
        const auto begin = std::chrono::steady_clock::now();
        for (int64_t i = 0; i < FRAMES; i++) {
            auto fr = rig.next();
            const auto start = std::chrono::steady_clock::now();
            if (auto err = rig.writer.write(fr)) {
                state.SkipWithError(err.message());
                return;
            }
            latency.record(std::chrono::steady_clock::now() - start);
        }
        if (auto err = rig.writer.commit().second) {
            state.SkipWithError(err.message());
            return;
        }
        const std::chrono::duration<double> elapsed = std::chrono::steady_clock::now() -
                                                      begin;
        state.SetIterationTime(elapsed.count());
        latency.report(state);
    }
}

BENCHMARK(BM_WriteToStream)
    ->ArgName("channels")
    ->Arg(1)
    ->Arg(32)
    ->UseManualTime()
    ->Iterations(1)
    ->Repetitions(5)
    ->Unit(benchmark::kMicrosecond);
BENCHMARK(BM_Write)
    ->ArgName("channels")
    ->Arg(1)
    ->Arg(32)
    ->UseManualTime()
    ->Iterations(1)
    ->Repetitions(5)
    ->Unit(benchmark::kMicrosecond);
}}

BENCHMARK_MAIN();
