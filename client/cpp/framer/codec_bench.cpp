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
