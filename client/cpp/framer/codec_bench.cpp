// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <vector>

#include "benchmark/benchmark.h"

#include "client/cpp/framer/framer.h"
#include "x/cpp/bench/latency.h"

namespace {
constexpr size_t N_CHANNELS = 10;
constexpr synnax::channel::Key INDEX_KEY = 100;

x::telem::Frame create_frame(const size_t n) {
    x::telem::Frame fr(N_CHANNELS + 1);
    for (size_t c = 0; c < N_CHANNELS; c++) {
        x::telem::Series s(x::telem::FLOAT64_T, n);
        for (size_t i = 0; i < n; i++)
            s.write(static_cast<double>(i));
        fr.emplace(c + 1, std::move(s));
    }
    x::telem::Series idx(x::telem::TIMESTAMP_T, n);
    for (size_t i = 0; i < n; i++)
        idx.write(static_cast<int64_t>(i));
    fr.emplace(INDEX_KEY, std::move(idx));
    return fr;
}

synnax::framer::Codec create_codec() {
    std::vector<synnax::channel::Key> keys;
    std::vector<x::telem::DataType> data_types;
    for (size_t c = 0; c < N_CHANNELS; c++) {
        keys.push_back(c + 1);
        data_types.push_back(x::telem::FLOAT64_T);
    }
    keys.push_back(INDEX_KEY);
    data_types.push_back(x::telem::TIMESTAMP_T);
    return synnax::framer::Codec(keys, data_types);
}
}

static void BM_CodecEncode(benchmark::State &state) {
    auto codec = create_codec();
    const auto fr = create_frame(state.range(0));
    std::vector<uint8_t> out;
    // The first encode declares the data types, which later encodes skip.
    if (const auto err = codec.encode(fr, out)) {
        state.SkipWithError(err.message());
        return;
    }
    // Only an encode of a microsecond or more is long enough to time on its own.
    if (state.range(0) < 400) {
        for (auto _: state)
            benchmark::DoNotOptimize(codec.encode(fr, out));
        return;
    }
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        benchmark::DoNotOptimize(codec.encode(fr, out));
        latency.record(std::chrono::steady_clock::now() - start);
    }
    latency.report(state);
}
BENCHMARK(BM_CodecEncode)->Arg(1)->Arg(40)->Arg(400);

namespace {
constexpr std::uint32_t GROUP_CLOCKS[] = {INDEX_KEY + 1, INDEX_KEY + 2};

/// @brief returns a frame of n samples for the channels of group, half of the
/// channels each, with the time of the group.
x::telem::Frame create_group_frame(const size_t n, const std::uint32_t group) {
    x::telem::Frame fr(N_CHANNELS / 2);
    for (size_t c = group * N_CHANNELS / 2; c < (group + 1) * N_CHANNELS / 2; c++) {
        x::telem::Series s(x::telem::FLOAT64_T, n);
        for (size_t i = 0; i < n; i++)
            s.write(static_cast<double>(i));
        s.clock = GROUP_CLOCKS[group];
        fr.emplace(c + 1, std::move(s));
    }
    x::telem::Series time(x::telem::TIMESTAMP_T, n);
    for (size_t i = 0; i < n; i++)
        time.write(static_cast<int64_t>(i));
    fr.emplace_time(group, std::move(time));
    return fr;
}
}

/// @brief encodes frames that each hold one of two time groups, in turn, so each
/// encode declares its clock again.
static void BM_CodecEncodeTimeGroupsInTurn(benchmark::State &state) {
    std::vector<synnax::channel::Key> keys;
    std::vector<x::telem::DataType> data_types;
    for (size_t c = 0; c < N_CHANNELS; c++) {
        keys.push_back(c + 1);
        data_types.push_back(x::telem::FLOAT64_T);
    }
    synnax::framer::Codec codec(keys, data_types);
    const std::vector<std::uint32_t> clocks(
        std::begin(GROUP_CLOCKS),
        std::end(GROUP_CLOCKS)
    );
    const x::telem::Frame frames[] = {
        create_group_frame(state.range(0), 0),
        create_group_frame(state.range(0), 1),
    };
    std::vector<uint8_t> out;
    if (const auto err = codec.encode(frames[0], out, clocks)) {
        state.SkipWithError(err.message());
        return;
    }
    size_t i = 0;
    for (auto _: state)
        benchmark::DoNotOptimize(codec.encode(frames[++i % 2], out, clocks));
}
BENCHMARK(BM_CodecEncodeTimeGroupsInTurn)->Arg(1)->Arg(40)->Arg(400);

/// @brief decodes one frame of a string channel and a float64 channel.
static void BM_CodecDecode(benchmark::State &state) {
    const auto n = static_cast<size_t>(state.range(0));
    const bool text = state.range(1) != 0;
    const auto dt = text ? x::telem::STRING_T : x::telem::FLOAT64_T;
    synnax::framer::Codec encoder({1}, {dt});
    synnax::framer::Codec decoder({1}, {dt});
    x::telem::Frame fr(1);
    if (text)
        fr.emplace(
            1,
            x::telem::Series(std::vector<std::string>(n, "sixteen bytes ok"))
        );
    else
        fr.emplace(1, x::telem::Series(std::vector<double>(n, 1.0)));
    std::vector<uint8_t> first, next;
    // The first frame declares the data types, which later frames omit.
    if (const auto err = encoder.encode(fr, first)) {
        state.SkipWithError(err.message());
        return;
    }
    if (const auto err = encoder.encode(fr, next)) {
        state.SkipWithError(err.message());
        return;
    }
    if (const auto err = decoder.decode(first).second) {
        state.SkipWithError(err.message());
        return;
    }
    for (auto _: state)
        benchmark::DoNotOptimize(decoder.decode(next));
}
BENCHMARK(BM_CodecDecode)
    ->ArgNames({"n", "text"})
    ->ArgsProduct({{1, 40, 4000}, {0, 1}});
