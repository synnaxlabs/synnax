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
#include <variant>
#include <vector>

#include "benchmark/benchmark.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/bench/bench.h"

#include "driver/arc/calculator.h"

namespace driver::arc { namespace {

/// @brief a calculator for a chain of depth calculated channels over one int64 base
/// channel, each one the one before it plus one.
struct Chain {
    synnax::channel::Key base;
    Calculator calculator;
};

Chain create_chain(const std::int64_t depth) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto must = [](const x::errors::Error &err) {
        if (err) throw std::runtime_error(err.message());
    };
    auto [base, base_err] = client->channels.create(
        make_unique_channel_name("bench_base"),
        x::telem::INT64_T,
        true
    );
    must(base_err);
    std::string prev = base.name;
    for (std::int64_t i = 0; i < depth; i++) {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name("bench_calc"),
            .data_type = x::telem::INT64_T,
            .is_virtual = true,
            .expression = "return " + prev + " + 1",
        };
        must(client->channels.create(ch));
        prev = ch.name;
    }
    auto [out, out_err] = client->channels.create(
        make_unique_channel_name("bench_out"),
        x::telem::INT64_T,
        true
    );
    must(out_err);
    synnax::arc::Arc arc = synnax::arc::AutomationArc{{
        .name = make_unique_channel_name("bench_calculator"),
        .source = synnax::arc::TextSource{.text = {.raw = prev + " -> " + out.name}},
    }};
    must(client->arcs.create(arc));
    auto [retrieved, retrieve_err] = client->arcs.retrieve(
        synnax::arc::base(arc).key,
        synnax::arc::RetrieveOptions{.include_program = true}
    );
    must(retrieve_err);
    const ::arc::runtime::Config cfg{
        .retrieve_channels =
            [client](const std::vector<::arc::types::ChannelKey> &keys)
            -> std::pair<
                std::vector<::arc::runtime::state::ChannelDigest>,
                x::errors::Error> {
            auto [channels, err] = client->channels.retrieve(keys);
            if (err) return {{}, err};
            std::vector<::arc::runtime::state::ChannelDigest> digests;
            for (const auto &c: channels)
                digests.push_back({c.key, c.data_type, c.index});
            return {digests, x::errors::NIL};
        },
        .report = [](const std::string &, const std::string &) {},
    };
    auto [calculator, load_err] = Calculator::load(
        std::get<synnax::arc::AutomationArc>(retrieved).calculations,
        cfg,
        ::arc::runtime::scheduler::noop_handler
    );
    must(load_err);
    return {base.key, std::move(calculator)};
}

/// @brief computes a chain of range(1) calculations on a frame of range(0) samples of
/// the base channel.
void BM_Compute(benchmark::State &state) {
    auto chain = create_chain(state.range(1));
    std::vector<std::int64_t> values(state.range(0));
    for (std::size_t i = 0; i < values.size(); i++)
        values[i] = static_cast<std::int64_t>(i);
    const x::telem::Series series(values);
    x::bench::run_with_alloc_tracking(state, [&] {
        x::telem::Frame frame(chain.base, series.shallow_copy());
        chain.calculator.compute(frame);
        benchmark::DoNotOptimize(frame);
    });
    state.SetItemsProcessed(state.iterations() * state.range(0));
}

BENCHMARK(BM_Compute)
    ->ArgsProduct({{1, 100, 10000}, {1, 3}})
    ->ArgNames({"samples", "depth"})
    ->Unit(benchmark::kMicrosecond);
}
}
