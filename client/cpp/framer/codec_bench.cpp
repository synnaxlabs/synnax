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

#include "client/cpp/framer/framer.h"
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
    for (auto _: state)
        benchmark::DoNotOptimize(codec.encode(fr, out));
}
BENCHMARK(BM_CodecEncode)->Arg(1)->Arg(40)->Arg(400);

/// @brief decodes a frame of 10 float64 channels and one index of range(0) samples, as
/// a streamer does with each frame from the Core.
static void BM_CodecDecode(benchmark::State &state) {
    auto encoder = create_codec();
    auto decoder = create_codec();
    const auto fr = create_frame(state.range(0));
    // The first frame declares the data types, which the later frames skip.
    std::vector<uint8_t> first;
    std::vector<uint8_t> data;
    if (const auto err = encoder.encode(fr, first)) {
        state.SkipWithError(err.message());
        return;
    }
    if (const auto err = encoder.encode(fr, data)) {
        state.SkipWithError(err.message());
        return;
    }
    for (const auto *bytes: {&first, &data})
        if (const auto [decoded, err] = decoder.decode(*bytes);
            err || decoded.size() != fr.size() ||
            decoded.series->at(0).size() != fr.series->at(0).size()) {
            state.SkipWithError("the decoded frame does not match");
            return;
        }
    for (auto _: state)
        benchmark::DoNotOptimize(decoder.decode(data));
    if (decoder.decode(data).second) state.SkipWithError("a decode failed");
    state.SetBytesProcessed(
        state.iterations() * static_cast<std::int64_t>(data.size())
    );
}
BENCHMARK(BM_CodecDecode)->Arg(1)->Arg(40)->Arg(400);
