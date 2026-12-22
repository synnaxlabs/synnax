// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <filesystem>
#include <memory>
#include <thread>
#include <vector>

#include "benchmark/benchmark.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/spool/drainer.h"

namespace driver::spool {
namespace {
/// @brief measures how fast a Drainer sends a segment of frames to a Core, with
/// state.range(0) samples per channel in each frame.
void drain(benchmark::State &state) {
    const auto samples = static_cast<std::size_t>(state.range(0));
    constexpr std::size_t frames = 200;
    const auto dir = std::filesystem::temp_directory_path() /
                     ("drainer_bench_" + x::uuid::create().to_string());
    auto [spool, err] = Spool::open({.dir = dir});
    if (err) {
        state.SkipWithError(err.message());
        return;
    }
    std::shared_ptr<Spool> shared = std::move(spool);
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto [cluster, c_err] = x::uuid::UUID::parse(
        client->connectivity->check().cluster_key
    );
    if (c_err) {
        state.SkipWithError(c_err.message());
        return;
    }
    auto [index, data] = create_indexed_pair(*client);
    const Header header{
        .cluster = cluster,
        .channels = {index.key, data.key},
        .indexes = {index.key, index.key},
        .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
        .subject = {.key = "drainer_bench", .name = "drainer_bench"},
    };
    auto drainer = std::make_unique<Drainer>(DrainerConfig{
        .spool = shared,
        .client = client,
        .cluster = cluster,
        .poll_interval = x::telem::MILLISECOND,
    });
    auto t = x::telem::Timestamp::now() - x::telem::HOUR * 24;
    std::uint64_t bytes = 0;
    for (auto _: state) {
        {
            const benchmark::ScopedPauseTiming pause(state);
            auto [writer, w_err] = shared->open_writer(header);
            if (w_err) {
                state.SkipWithError(w_err.message());
                break;
            }
            for (std::size_t f = 0; f < frames; f++) {
                std::vector<x::telem::Timestamp> times(samples);
                for (auto &ts: times) {
                    ts = t;
                    t = t + x::telem::MICROSECOND;
                }
                x::telem::Frame fr;
                fr.emplace(index.key, x::telem::Series(times));
                fr.emplace(
                    data.key,
                    x::telem::Series(std::vector<float>(samples, 1.5f))
                );
                bytes += samples * (sizeof(std::int64_t) + sizeof(float));
                if (const auto write_err = writer->write(fr)) {
                    state.SkipWithError(write_err.message());
                    break;
                }
            }
            static_cast<void>(writer->close());
        }
        while (!shared->segments().empty())
            std::this_thread::sleep_for(std::chrono::microseconds(100));
    }
    state.SetBytesProcessed(static_cast<std::int64_t>(bytes));
    state.SetItemsProcessed(static_cast<std::int64_t>(state.iterations() * frames));
    drainer = nullptr;
    shared = nullptr;
    std::filesystem::remove_all(dir);
}
}

BENCHMARK(drain)->Arg(100)->Arg(10000)->Unit(benchmark::kMillisecond)->UseRealTime();
}
