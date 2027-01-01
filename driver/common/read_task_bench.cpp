// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstdint>
#include <memory>
#include <string>
#include <vector>

#include "benchmark/benchmark.h"

#include "client/cpp/task/task.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/input.h"
#include "driver/common/read_task.h"
#include "driver/common/sample_clock.h"
#include "driver/common/status.h"
#include "driver/common/tare.h"
#include "driver/task/task.h"

namespace driver::common { namespace {

/// @brief the work of a hardware-timed read task around each hardware read of range(1)
/// samples of range(0) float32 channels, as the NI read task does it: the new series of
/// the frame, the sample clock, the copy of the read buffer, the timestamps, and the
/// tare of each channel. scaler_bench measures the scales.
void BM_HardwareTimedRead(benchmark::State &state) {
    const auto channels = static_cast<std::size_t>(state.range(0));
    const auto samples = static_cast<std::size_t>(state.range(1));
    const x::telem::Rate stream_rate(100);
    const auto sample_rate = stream_rate * static_cast<double>(samples);
    x::telem::Timestamp now(1);
    auto cfg = HardwareTimedSampleClockConfig::create_simple(sample_rate, stream_rate);
    // The hardware returns each read on time.
    cfg.now = [&now] { return now; };
    HardwareTimedSampleClock clock(cfg);
    x::breaker::Breaker breaker;
    std::vector<Input> inputs;
    inputs.reserve(channels);
    synnax::task::Task task;
    for (std::size_t i = 0; i < channels; i++) {
        inputs.push_back({
            .ch = {
                .key = static_cast<synnax::channel::Key>(i + 1),
                .name = "ch_" + std::to_string(i),
                .data_type = x::telem::FLOAT32_T,
            },
        });
        task.tares.push_back({
            .channel = inputs.back().ch.key,
            .offset = 0.5,
            .input = hash(inputs.back()),
        });
    }
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    StatusHandler status(ctx, task);
    Tare tare(ctx, inputs, status);
    const std::vector<double> buf(channels * samples, 1.5);
    x::telem::Frame fr;
    for (auto _: state) {
        // The pipeline clears the frame after each write.
        fr.clear();
        initialize_frame(fr, inputs, 1, samples);
        const auto start = clock.wait(breaker);
        now = now + stream_rate.period();
        const auto end = clock.end();
        transfer_buf(buf, fr, channels, samples);
        emplace_group_time(fr, 0, start, end, samples);
        tare.transform(fr);
        benchmark::DoNotOptimize(fr);
    }
    if (fr.series->at(0).at<float>(0) != 1.0F)
        state.SkipWithError("the tare did not run");
    state.SetItemsProcessed(
        state.iterations() * static_cast<std::int64_t>(channels * samples)
    );
}
BENCHMARK(BM_HardwareTimedRead)
    ->ArgsProduct({{1, 32}, {10, 1000}})
    ->ArgNames({"channels", "samples"});
}}
