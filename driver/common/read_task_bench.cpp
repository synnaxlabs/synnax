// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <set>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/read_task.h"
#include "driver/common/sample_clock.h"
#include "driver/transform/transform.h"

namespace driver::common { namespace {

/// @brief the key of the index channel, after the data channels.
constexpr synnax::channel::Key INDEX_KEY = 1000;

/// @brief the work of a hardware-timed read task after each hardware read of range(1)
/// samples of range(0) float32 channels, as the NI read task does it: the end of the
/// sample clock, the copy of the read buffer into the frame, the timestamps of the
/// index, and a linear scale of each channel.
void BM_HardwareTimedRead(benchmark::State &state) {
    const auto channels = static_cast<std::size_t>(state.range(0));
    const auto samples = static_cast<std::size_t>(state.range(1));
    const x::telem::Rate stream_rate(100);
    const auto sample_rate = stream_rate * static_cast<double>(samples);
    x::telem::TimeStamp now(1);
    auto cfg = HardwareTimedSampleClockConfig::create_simple(sample_rate, stream_rate);
    // The hardware returns each read on time.
    cfg.now = [&now] { return now; };
    HardwareTimedSampleClock clock(cfg);
    x::breaker::Breaker breaker;
    std::vector<double> buf(channels * samples, 1.5);
    x::telem::Frame fr(channels + 1);
    transform::Scale scale;
    for (std::size_t i = 0; i < channels; i++) {
        const auto key = static_cast<synnax::channel::Key>(i + 1);
        fr.emplace(key, x::telem::Series(x::telem::FLOAT32_T, samples));
        scale.add(key, transform::UnaryLinearScale(2.0, 1.0, x::telem::FLOAT32_T));
    }
    fr.emplace(INDEX_KEY, x::telem::Series(x::telem::TIMESTAMP_T, samples));
    const std::set<synnax::channel::Key> indexes{INDEX_KEY};
    for (auto _: state) {
        const auto start = clock.wait(breaker);
        now = now + stream_rate.period();
        const auto end = clock.end();
        transfer_buf(buf, fr, channels, samples);
        generate_index_data(fr, indexes, start, end, samples, channels);
        if (const auto err = scale.transform(fr)) {
            state.SkipWithError(err.message());
            break;
        }
        benchmark::DoNotOptimize(fr);
    }
    if (fr.series->at(0).at<float>(0) != 4.0F)
        state.SkipWithError("the scale did not run");
    state.SetItemsProcessed(
        state.iterations() * static_cast<std::int64_t>(channels * samples)
    );
}
BENCHMARK(BM_HardwareTimedRead)
    ->ArgsProduct({{1, 32}, {10, 1000}})
    ->ArgNames({"channels", "samples"});
}}
