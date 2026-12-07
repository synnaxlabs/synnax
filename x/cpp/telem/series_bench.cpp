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

static void BM_SeriesWriteTimeStamp(benchmark::State &state) {
    const auto n = static_cast<size_t>(state.range(0));
    x::telem::Series s(x::telem::TIMESTAMP_T, n);
    for (auto _: state) {
        s.clear();
        for (size_t i = 0; i < n; i++)
            s.write(x::telem::TimeStamp(static_cast<int64_t>(i)));
        benchmark::DoNotOptimize(s.data());
    }
    state.SetItemsProcessed(static_cast<int64_t>(state.iterations() * n));
}
BENCHMARK(BM_SeriesWriteTimeStamp)->Arg(400);
