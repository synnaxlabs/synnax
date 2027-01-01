// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <memory>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/math/math.h"
#include "arc/cpp/stl/testutil/testutil.h"

namespace arc::stl::math { namespace {

using testutil::make_node;
using testutil::param;

/// @brief the number of samples in each batch a filter benchmark sends.
constexpr int64_t BATCH = 1024;

/// @brief measures one pass of a filter node over a batch of BATCH samples 1 ms apart,
/// and reports the time per sample.
/// @brief runs a filter over samples 1 ms apart, give or take jitter nanoseconds.
void bench_filter(
    benchmark::State &bench,
    const std::string &node_type,
    const std::vector<types::Param> &cutoffs,
    const int64_t jitter = 0
) {
    ir::IR prog;
    prog.nodes.push_back(make_node(
        "source",
        "producer",
        {},
        {param(ir::default_output_param, types::Kind::F64)}
    ));
    std::vector<types::Param> inputs{param(ir::default_input_param, types::Kind::F64)};
    inputs.insert(inputs.end(), cutoffs.begin(), cutoffs.end());
    prog.nodes.push_back(make_node(
        "target",
        node_type,
        inputs,
        {param(ir::default_output_param, types::Kind::F64)}
    ));
    prog.edges.emplace_back(
        ir::Handle{"source", ir::default_output_param},
        ir::Handle{"target", ir::default_input_param},
        ir::EdgeKind::Continuous
    );
    const auto state = testutil::open_state(prog);
    auto [target, target_err] = state->node("target");
    if (target_err) throw std::runtime_error(target_err.message());
    Module module;
    auto [node, err] = module.create(
        runtime::node::Config(prog, prog.nodes[1], std::move(target))
    );
    if (err) throw std::runtime_error(err.message());
    auto [source, source_err] = state->node("source");
    if (source_err) throw std::runtime_error(source_err.message());
    std::vector<double> values(BATCH);
    for (int64_t i = 0; i < BATCH; i++)
        values[i] = static_cast<double>(i % 17);
    std::vector<int64_t> stamps(BATCH);
    auto ctx = testutil::make_context();
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    int64_t base = 0;
    for (auto _: bench) {
        for (int64_t i = 0; i < BATCH; i++)
            stamps[i] = base + i * ms + i * i % 7 * jitter;
        base += BATCH * ms;
        source.output(0) = x::mem::make_local_shared<x::telem::Series>(values);
        source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(stamps);
        source.mark_fresh(0);
        if (const auto next_err = node->next(ctx))
            throw std::runtime_error(next_err.message());
    }
    bench.counters["ns/sample"] = benchmark::Counter(
        static_cast<double>(bench.iterations() * BATCH),
        benchmark::Counter::kIsRate | benchmark::Counter::kInvert
    );
}

types::Param order_param(const int64_t order) {
    return param("order", types::Kind::I64, order);
}

void BM_LowPass(benchmark::State &bench) {
    bench_filter(
        bench,
        "low_pass",
        {param("cutoff", types::Kind::F64, 10.0), order_param(bench.range(0))}
    );
}
BENCHMARK(BM_LowPass)->Arg(1)->Arg(2)->Arg(4)->Arg(8);

void BM_LowPassUneven(benchmark::State &bench) {
    bench_filter(
        bench,
        "low_pass",
        {param("cutoff", types::Kind::F64, 10.0), order_param(bench.range(0))},
        x::telem::MICROSECOND.nanoseconds()
    );
}
BENCHMARK(BM_LowPassUneven)->Arg(2)->Arg(8);

void BM_HighPass(benchmark::State &bench) {
    bench_filter(
        bench,
        "high_pass",
        {param("cutoff", types::Kind::F64, 10.0), order_param(1)}
    );
}
BENCHMARK(BM_HighPass);

void BM_BandPass(benchmark::State &bench) {
    bench_filter(
        bench,
        "band_pass",
        {param("low", types::Kind::F64, 1.0),
         param("high", types::Kind::F64, 10.0),
         order_param(1)}
    );
}
BENCHMARK(BM_BandPass);

}}
