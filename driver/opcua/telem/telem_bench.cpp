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
#include "open62541/types.h"

#include "x/cpp/telem/telem.h"

#include "driver/opcua/telem/telem.h"

namespace driver::opcua::telem { namespace {

/// @brief the number of channels in one scalar read.
constexpr std::size_t CHANNELS = 32;

/// @brief converts one scalar read of CHANNELS double nodes to float32 samples, as the
/// OPC UA read task does with each node of a read.
void BM_OPCUAScalarToSample(benchmark::State &state) {
    std::vector<double> values(CHANNELS, 1.5);
    std::vector<UA_Variant> variants(CHANNELS);
    for (std::size_t i = 0; i < CHANNELS; i++)
        UA_Variant_setScalar(&variants[i], &values[i], &UA_TYPES[UA_TYPES_DOUBLE]);
    std::vector<x::telem::Series> series;
    series.reserve(CHANNELS);
    for (std::size_t i = 0; i < CHANNELS; i++)
        series.emplace_back(x::telem::FLOAT32_T, 1);
    for (auto _: state) {
        for (std::size_t i = 0; i < CHANNELS; i++) {
            auto [sample, err] = to_sample(variants[i], x::telem::FLOAT32_T);
            if (err) {
                state.SkipWithError(err.message());
                return;
            }
            series[i].clear();
            series[i].write(sample);
        }
        benchmark::DoNotOptimize(series);
    }
    state.SetItemsProcessed(state.iterations() * static_cast<std::int64_t>(CHANNELS));
}
BENCHMARK(BM_OPCUAScalarToSample);

/// @brief writes an array node of range(0) doubles to a float32 series, as the OPC UA
/// array read task does with each node of a read.
void BM_OPCUAArrayToSeries(benchmark::State &state) {
    const auto n = static_cast<std::size_t>(state.range(0));
    std::vector<double> values(n, 1.5);
    UA_Variant v;
    UA_Variant_setArray(&v, values.data(), n, &UA_TYPES[UA_TYPES_DOUBLE]);
    for (auto _: state) {
        x::telem::Series s(x::telem::FLOAT32_T, n);
        auto [written, err] = ua_array_write_to_series(s, &v, n);
        if (err || written != n) {
            state.SkipWithError("the array did not convert");
            return;
        }
        benchmark::DoNotOptimize(s);
    }
    state.SetItemsProcessed(state.iterations() * state.range(0));
}
BENCHMARK(BM_OPCUAArrayToSeries)->Arg(10)->Arg(1000);
}}

BENCHMARK_MAIN();
