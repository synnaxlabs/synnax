// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <optional>
#include <string>
#include <vector>

#include "benchmark/benchmark.h"

#include "driver/common/raw.h"
#include "driver/common/scaler.h"

namespace {
constexpr std::size_t CHANNELS = 32;
/// @brief the samples of one read of a channel at 10 kHz, streamed at 25 Hz.
constexpr std::size_t SAMPLES = 400;

x::curve::Curve table(const std::size_t points) {
    x::curve::TableCurve t;
    for (std::size_t i = 0; i < points; i++) {
        const auto x = static_cast<double>(i);
        t.breakpoints.push_back({.pre_scaled = x, .scaled = x * x});
    }
    return t;
}
}

/// Measures the scaling of one read of 32 inputs. Each iteration also builds the frame
/// that a source fills, and the case with no scale gives that cost alone. With
/// saves_raw, each input also saves its readings.
static void BM_Scale(
    benchmark::State &state,
    const std::optional<x::curve::Curve> &curve,
    const x::telem::DataType &data_type,
    const bool saves_raw = false
) {
    std::vector<driver::common::Input> inputs;
    inputs.reserve(CHANNELS);
    for (std::size_t i = 0; i < CHANNELS; i++)
        inputs.push_back({
            .ch =
                {.key = static_cast<synnax::channel::Key>(i + 1),
                 .name = "ch_" + std::to_string(i),
                 .data_type = data_type},
            .curve = curve,
        });
    if (saves_raw)
        for (auto &in: inputs)
            in.raw_ch = {
                .key = static_cast<synnax::channel::Key>(in.ch.key + CHANNELS),
                .data_type = x::telem::FLOAT64_T,
            };
    const driver::common::RawCopier raw(inputs);
    driver::common::Scaler scaler(inputs);
    std::vector<double> readings(SAMPLES);
    for (std::size_t i = 0; i < SAMPLES; i++)
        readings[i] = 10.0 * static_cast<double>(i) / SAMPLES;
    for (auto _: state) {
        x::telem::Frame fr(saves_raw ? 2 * CHANNELS : CHANNELS);
        for (const auto &in: inputs)
            fr.emplace(in.ch.key, x::telem::Series(readings));
        raw.copy(fr);
        scaler.scale(fr);
        benchmark::DoNotOptimize(scaler.convert(fr));
        benchmark::DoNotOptimize(fr);
    }
    state.SetItemsProcessed(
        static_cast<int64_t>(state.iterations() * CHANNELS * SAMPLES)
    );
}

BENCHMARK_CAPTURE(BM_Scale, none, std::nullopt, x::telem::FLOAT64_T);
BENCHMARK_CAPTURE(
    BM_Scale,
    linear,
    x::curve::LinearCurve{.slope = 2, .offset = 0.5},
    x::telem::FLOAT64_T
);
BENCHMARK_CAPTURE(
    BM_Scale,
    linear_saves_raw,
    x::curve::LinearCurve{.slope = 2, .offset = 0.5},
    x::telem::FLOAT64_T,
    true
);
BENCHMARK_CAPTURE(BM_Scale, table_11, table(11), x::telem::FLOAT64_T);
BENCHMARK_CAPTURE(BM_Scale, table_1000, table(1000), x::telem::FLOAT64_T);
BENCHMARK_CAPTURE(
    BM_Scale,
    polynomial_5,
    x::curve::PolynomialCurve{.coeffs = {1, 2, 3, 4, 5, 6}},
    x::telem::FLOAT64_T
);
BENCHMARK_CAPTURE(
    BM_Scale,
    polynomial_5_to_float32,
    x::curve::PolynomialCurve{.coeffs = {1, 2, 3, 4, 5, 6}},
    x::telem::FLOAT32_T
);
