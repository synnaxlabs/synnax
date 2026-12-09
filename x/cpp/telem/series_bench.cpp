// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "benchmark/benchmark.h"

#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

namespace {
x::telem::Series make_float64_series(const size_t n) {
    x::telem::Series s(x::telem::FLOAT64_T, n);
    for (size_t i = 0; i < n; i++)
        s.write(static_cast<double>(i));
    return s;
}
}

static void BM_SeriesAt(benchmark::State &state) {
    const auto n = static_cast<size_t>(state.range(0));
    const auto s = make_float64_series(n);
    for (auto _: state) {
        double sum = 0;
        for (size_t i = 0; i < n; i++)
            sum += s.at<double>(static_cast<int>(i));
        benchmark::DoNotOptimize(sum);
    }
    state.SetItemsProcessed(static_cast<int64_t>(state.iterations() * n));
}
BENCHMARK(BM_SeriesAt)->Arg(400);

static void BM_SeriesRawRead(benchmark::State &state) {
    const auto n = static_cast<size_t>(state.range(0));
    const auto s = make_float64_series(n);
    for (auto _: state) {
        double sum = 0;
        const auto *p = reinterpret_cast<const double *>(s.data());
        for (size_t i = 0; i < n; i++)
            sum += p[i];
        benchmark::DoNotOptimize(sum);
    }
    state.SetItemsProcessed(static_cast<int64_t>(state.iterations() * n));
}
BENCHMARK(BM_SeriesRawRead)->Arg(400);

static void BM_SeriesWrite(benchmark::State &state) {
    const auto n = static_cast<size_t>(state.range(0));
    x::telem::Series s(x::telem::FLOAT64_T, n);
    for (auto _: state) {
        s.clear();
        for (size_t i = 0; i < n; i++)
            s.write(static_cast<double>(i));
        benchmark::DoNotOptimize(s.data());
    }
    state.SetItemsProcessed(static_cast<int64_t>(state.iterations() * n));
}
BENCHMARK(BM_SeriesWrite)->Arg(400);

static void BM_SeriesWriteTimestamp(benchmark::State &state) {
    const auto n = static_cast<size_t>(state.range(0));
    x::telem::Series s(x::telem::TIMESTAMP_T, n);
    for (auto _: state) {
        s.clear();
        for (size_t i = 0; i < n; i++)
            s.write(x::telem::Timestamp(static_cast<int64_t>(i)));
        benchmark::DoNotOptimize(s.data());
    }
    state.SetItemsProcessed(static_cast<int64_t>(state.iterations() * n));
}
BENCHMARK(BM_SeriesWriteTimestamp)->Arg(400);

/// @brief converts a driver buffer of doubles into a series of another data type, as
/// read tasks do for each channel on every read. Arg: the data type, 0 for float32 and
/// 1 for int16.
static void BM_SeriesWriteCasted(benchmark::State &state) {
    constexpr size_t n = 1000;
    const auto dt = state.range(0) == 0 ? x::telem::FLOAT32_T : x::telem::INT16_T;
    const std::vector<double> buf(n, 1.0);
    x::telem::Series s(dt, n);
    for (auto _: state) {
        s.clear();
        s.write_casted(buf.data(), n);
        benchmark::DoNotOptimize(s.data());
    }
    state.SetItemsProcessed(static_cast<int64_t>(state.iterations() * n));
}
BENCHMARK(BM_SeriesWriteCasted)->Arg(0)->Arg(1);

/// @brief fills an index series with evenly spaced timestamps, as a read task does for
/// its index channel on every read.
static void BM_SeriesWriteLinspace(benchmark::State &state) {
    constexpr size_t n = 1000;
    const x::telem::Timestamp start(0);
    const x::telem::Timestamp end(static_cast<int64_t>(n) * 1000);
    x::telem::Series s(x::telem::TIMESTAMP_T, n);
    for (auto _: state) {
        s.clear();
        s.write_linspace(start, end, n);
        benchmark::DoNotOptimize(s.data());
    }
    state.SetItemsProcessed(static_cast<int64_t>(state.iterations() * n));
}
BENCHMARK(BM_SeriesWriteLinspace);
