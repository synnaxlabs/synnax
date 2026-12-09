// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <string>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "driver/modbus/util/util.h"

namespace driver::modbus::util { namespace {

/// @brief the number of channels in one read.
constexpr std::size_t CHANNELS = 32;

/// @brief decodes one read of CHANNELS registers of type dt into float64 series, as
/// the Modbus read task does with each channel: it parses the sample, casts it to the
/// channel's data type, and writes it.
void decode(benchmark::State &state, const x::telem::DataType &dt) {
    const auto words = std::max<std::size_t>(dt.density() / 2, 1);
    std::vector<std::uint16_t> registers(CHANNELS * words, 0x4142);
    std::vector<x::telem::Series> series;
    series.reserve(CHANNELS);
    for (std::size_t i = 0; i < CHANNELS; i++)
        series.emplace_back(x::telem::FLOAT64_T, 1);
    for (auto _: state) {
        for (std::size_t i = 0; i < CHANNELS; i++) {
            auto [value, err] = parse_register_value(
                registers.data() + i * words,
                dt,
                true,
                false
            );
            if (err) {
                state.SkipWithError(err.message());
                return;
            }
            auto &s = series[i];
            s.clear();
            s.write(s.data_type().cast(value));
        }
        benchmark::DoNotOptimize(series);
    }
    state.SetItemsProcessed(state.iterations() * static_cast<std::int64_t>(CHANNELS));
}

void register_benchmarks() {
    for (const auto &dt:
         {x::telem::UINT16_T,
          x::telem::INT32_T,
          x::telem::FLOAT32_T,
          x::telem::FLOAT64_T})
        benchmark::RegisterBenchmark("BM_ModbusDecode/" + dt.name(), decode, dt);
}
}}

int main(int argc, char **argv) {
    driver::modbus::util::register_benchmarks();
    benchmark::Initialize(&argc, argv);
    if (benchmark::ReportUnrecognizedArguments(argc, argv)) return 1;
    benchmark::RunSpecifiedBenchmarks();
    benchmark::Shutdown();
    return 0;
}
