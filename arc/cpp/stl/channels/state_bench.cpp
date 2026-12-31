// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/stl/channels/state.h"

namespace arc::stl::channels {
namespace {
constexpr std::uint32_t CLOCK = 1000001, IDLE_CLOCK = 1000002, IDLE = 1000003;

/// @brief returns one sample at alignment on clock.
x::telem::Series sample(const std::uint64_t alignment, const std::uint32_t clock) {
    x::telem::Series series(static_cast<std::int64_t>(alignment));
    series.alignment = x::telem::Alignment(alignment);
    series.clock = clock;
    return series;
}

/// @brief measures one cycle of a program that reads range(0) channels in psi, whose
/// samples of range(1) values come in bar.
void convert(benchmark::State &state) {
    std::vector<Digest> digests;
    for (std::int64_t i = 1; i <= state.range(0); i++)
        digests.push_back({
            .key = static_cast<std::uint32_t>(i),
            .data_type = x::telem::FLOAT64_T,
            .unit = 1,
            .units = {{1, "psi"}, {2, "bar"}},
        });
    State channels(digests, {});
    const auto now = x::telem::Timestamp::now();
    x::telem::Frame out;
    x::telem::Series values(
        std::vector<double>(static_cast<std::size_t>(state.range(1)), 1.0)
    );
    values.unit_key = 2;
    for (auto _: state) {
        x::telem::Frame frame(state.range(0));
        for (std::int64_t i = 1; i <= state.range(0); i++)
            frame.emplace(static_cast<std::uint32_t>(i), values.deep_copy());
        channels.ingest(frame);
        for (const auto &digest: digests)
            benchmark::DoNotOptimize(channels.read_series(digest.key));
        channels.flush_into(out, now);
    }
    state.SetItemsProcessed(state.iterations() * state.range(0));
}

/// @brief measures one cycle of a program that reads range(0) channels of one clock,
/// while range(1) series of another channel wait for their times.
void cycle(benchmark::State &state) {
    std::vector<Digest> digests{{.key = IDLE, .data_type = x::telem::INT64_T}};
    for (std::int64_t i = 1; i <= state.range(0); i++)
        digests.push_back(
            {.key = static_cast<std::uint32_t>(i), .data_type = x::telem::INT64_T}
        );
    State channels(digests, {});
    const auto now = x::telem::Timestamp::now();
    x::telem::Frame out;
    for (std::int64_t i = 0; i < state.range(1); i++) {
        channels.ingest(x::telem::Frame(IDLE, sample(i, IDLE_CLOCK)));
        channels.flush_into(out, now);
    }
    std::uint64_t alignment = 0;
    for (auto _: state) {
        x::telem::Frame frame(state.range(0));
        for (std::int64_t i = 1; i <= state.range(0); i++)
            frame.emplace(static_cast<std::uint32_t>(i), sample(alignment, CLOCK));
        frame.emplace_time(x::telem::NO_GROUP, sample(alignment, CLOCK));
        alignment++;
        channels.ingest(frame);
        for (const auto &digest: digests)
            benchmark::DoNotOptimize(channels.read_series(digest.key));
        channels.flush_into(out, now);
    }
    state.SetItemsProcessed(state.iterations() * state.range(0));
}

/// @brief measures one cycle that brings a series of range(0) samples of a channel,
/// while a function that reads it as a chan series runs every range(1) cycles.
void read_new(benchmark::State &state) {
    State channels({{.key = 1, .data_type = x::telem::FLOAT32_T}}, {});
    channels.set_node("reader");
    const auto now = x::telem::Timestamp::now();
    const x::telem::Series data(
        std::vector<float>(static_cast<std::size_t>(state.range(0)))
    );
    x::telem::Frame out;
    std::int64_t cycles = 0;
    for (auto _: state) {
        channels.ingest(x::telem::Frame(1, data.shallow_copy()));
        if (++cycles % state.range(1) == 0) {
            channels.start_run();
            benchmark::DoNotOptimize(channels.read_new(1, x::telem::FLOAT32_T));
        }
        channels.flush_into(out, now);
    }
}
}

BENCHMARK(read_new)
    ->ArgsProduct({{1, 1000}, {1, 100}})
    ->ArgNames({"samples", "slower"});
BENCHMARK(cycle)
    ->ArgsProduct({{1, 40, 400}, {0, 1, 1000}})
    ->ArgNames({"channels", "waiting"});
BENCHMARK(convert)
    ->ArgsProduct({{1, 40, 400}, {1, 100}})
    ->ArgNames({"channels", "samples"});
}
