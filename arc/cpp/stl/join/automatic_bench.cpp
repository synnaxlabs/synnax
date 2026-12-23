// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <limits>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/stl/join/join.h"

namespace arc::stl::join { namespace {
/// @brief joins two inputs in frames of 40 ms, by a primary or with none. One iteration
/// is one frame. The arguments are 1 for no primary, the rate in Hz, and the number of
/// clocks.
void join_frames(benchmark::State &state) {
    const auto rate = state.range(1);
    const auto size = static_cast<size_t>(rate / 25);
    const bool automatic = state.range(0) == 1;
    std::int64_t now = 0;
    Config cfg{
        .inputs =
            {{.data_type = x::telem::FLOAT64_T}, {.data_type = x::telem::FLOAT64_T}},
        .primary = automatic ? AUTOMATIC : 0,
        .now = [&] { return now; },
    };
    auto [join, err] = Join::create(cfg);
    if (err) {
        state.SkipWithError(err.message());
        return;
    }
    const auto interval = x::telem::SECOND.nanoseconds() / rate;
    const x::telem::Series data(std::vector<double>(size, 1));
    x::telem::Series time(x::telem::TIMESTAMP_T, size);
    time.resize(size);
    auto *ts = reinterpret_cast<std::int64_t *>(time.data());
    Output out;
    std::uint64_t first = 0;
    size_t outputs = 0;
    for (auto _: state) {
        for (std::uint32_t i = 0; i < 2; i++) {
            const auto clock = state.range(2) == 1 ? 1 : i + 1;
            for (size_t k = 0; k < size; k++)
                ts[k] = static_cast<std::int64_t>(first + k) * interval + clock;
            time.alignment = x::telem::Alignment(first);
            time.clock = clock;
            now = ts[size - 1];
            if (join->push(i, data, time)) state.SkipWithError("push failed");
        }
        out.reset();
        join->next(std::numeric_limits<std::int64_t>::max(), out);
        for (size_t r = 0; r < out.count; r++)
            outputs += out.runs[r].stamps.size();
        first += size;
    }
    if (outputs + 2 * size < first) state.SkipWithError("too few outputs");
}

BENCHMARK(join_frames)
    ->ArgNames({"automatic", "rate", "clocks"})
    ->Args({0, 1000, 1})
    ->Args({1, 1000, 1})
    ->Args({0, 100000, 1})
    ->Args({1, 100000, 1})
    ->Args({0, 1000, 2})
    ->Args({1, 1000, 2});

/// @brief joins the most samples that can wait for a stored read, in the one pass after
/// it lands. The argument is 1 for no primary.
void land(benchmark::State &state) {
    const x::telem::Series data(std::vector<double>(MOST, 1));
    std::vector<x::telem::Timestamp> stamps;
    stamps.reserve(MOST);
    for (size_t k = 1; k <= MOST; k++)
        stamps.emplace_back(static_cast<std::int64_t>(k) * 1'000'000);
    x::telem::Series time(stamps);
    time.clock = 1;
    x::telem::Series stored(std::vector{x::telem::Timestamp(1)});
    stored.clock = 2;
    for (auto _: state) {
        state.PauseTiming();
        auto [join, err] = Join::create({
            .inputs =
                {{.data_type = x::telem::FLOAT64_T},
                 {.data_type = x::telem::FLOAT64_T}},
            .primary = state.range(0) == 1 ? AUTOMATIC : 0,
            .now = [] { return std::int64_t{0}; },
        });
        if (err || join->push(0, data, time)) state.SkipWithError("push failed");
        Output out;
        state.ResumeTiming();
        if (join->load(1, x::telem::Series(std::vector{1.0}), stored))
            state.SkipWithError("load failed");
        join->next(std::numeric_limits<std::int64_t>::max(), out);
        state.PauseTiming();
        size_t outputs = 0;
        for (size_t r = 0; r < out.count; r++)
            outputs += out.runs[r].stamps.size();
        if (outputs != MOST) state.SkipWithError("wrong count of outputs");
        state.ResumeTiming();
    }
}

BENCHMARK(land)->ArgName("automatic")->Arg(0)->Arg(1)->Unit(benchmark::kMillisecond);
}}
