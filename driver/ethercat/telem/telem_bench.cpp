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

#include "driver/ethercat/telem/telem.h"

namespace driver::ethercat::telem { namespace {

/// @brief the number of samples of one entry in one read.
constexpr std::size_t SAMPLES = 1000;
/// @brief the byte size of one process image.
constexpr std::size_t IMAGE = 16;

/// @brief decodes one entry from SAMPLES process images into a series of the channel
/// type dt, as the EtherCAT reader does for each entry of a read.
void decode(
    benchmark::State &state,
    const std::uint8_t bit_offset,
    const std::uint8_t bit_length,
    const x::telem::DataType &dt
) {
    const Decoder decoder(bit_offset, bit_length, dt);
    std::vector<std::uint8_t> images(SAMPLES * IMAGE, 0xA5);
    std::vector<std::uint8_t> values(SAMPLES * decoder.type().density());
    x::telem::Series series(dt, SAMPLES);
    for (auto _: state) {
        for (std::size_t s = 0; s < SAMPLES; s++)
            decoder.decode(
                images.data() + s * IMAGE,
                values.data() + s * decoder.type().density()
            );
        series.clear();
        series.write_casted(values.data(), SAMPLES, decoder.type());
        benchmark::DoNotOptimize(series);
    }
    state.SetItemsProcessed(state.iterations() * static_cast<std::int64_t>(SAMPLES));
}

void register_benchmarks() {
    benchmark::RegisterBenchmark(
        "BM_EtherCATDecode/int16",
        decode,
        0,
        16,
        x::telem::INT16_T
    );
    benchmark::RegisterBenchmark(
        "BM_EtherCATDecode/int16_shifted",
        decode,
        3,
        16,
        x::telem::INT16_T
    );
    benchmark::RegisterBenchmark(
        "BM_EtherCATDecode/bit",
        decode,
        5,
        1,
        x::telem::UINT8_T
    );
    benchmark::RegisterBenchmark(
        "BM_EtherCATDecode/int24",
        decode,
        0,
        24,
        x::telem::INT32_T
    );
}
}}

int main(int argc, char **argv) {
    driver::ethercat::telem::register_benchmarks();
    benchmark::Initialize(&argc, argv);
    if (benchmark::ReportUnrecognizedArguments(argc, argv)) return 1;
    benchmark::RunSpecifiedBenchmarks();
    benchmark::Shutdown();
    return 0;
}
