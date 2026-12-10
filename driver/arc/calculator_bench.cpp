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
/// @brief the first key of the channels in a frame that no calculation reads. No
/// channel of the Core has it.
constexpr synnax::channel::Key UNREAD_KEY = 1U << 30;

/// @brief a calculator for a chain of depth calculated channels over one int64 base
/// channel, each one the one before it plus one.
struct Chain {
    synnax::channel::Key base = 0;
    synnax::channel::Key last = 0;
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
    synnax::channel::Key last = base.key;
    for (std::int64_t i = 0; i < depth; i++) {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name("bench_calc"),
            .data_type = x::telem::INT64_T,
            .is_virtual = true,
            .expression = "return " + prev + " + 1",
        };
        must(client->channels.create(ch));
        prev = ch.name;
        last = ch.key;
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
        .retrieve_channels = [client](const std::vector<::arc::types::ChannelKey> &keys)
            -> std::pair<
                std::vector<::arc::runtime::state::ChannelDigest>,
                x::errors::Error> {
            auto [channels, err] = client->channels.retrieve(keys);
            if (err) return {{}, err};
            std::vector<::arc::runtime::state::ChannelDigest> digests;
            for (const auto &c: channels)
                digests.push_back({c.key, c.data_type, c.index, c.name});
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
    return {base.key, last, std::move(calculator)};
}

/// @brief computes a chain of range(1) calculations on a frame of range(0) samples of
/// the base channel. The frame also holds range(2) channels that no calculation reads,
/// as a frame from the Core does.
void BM_Compute(benchmark::State &state) {
    auto chain = create_chain(state.range(1));
    std::vector<std::int64_t> values(state.range(0));
    for (std::size_t i = 0; i < values.size(); i++)
        values[i] = static_cast<std::int64_t>(i);
    const x::telem::Series series(values);
    // The streamer builds the frame, so the frame is built once and only its base
    // series moves on each time.
    x::telem::Frame frame(static_cast<std::size_t>(state.range(2)) + 1);
    for (std::int64_t i = 0; i < state.range(2); i++)
        frame.emplace(
            UNREAD_KEY + static_cast<synnax::channel::Key>(i),
            series.shallow_copy()
        );
    frame.emplace(chain.base, series.shallow_copy());
    const auto inputs = static_cast<std::ptrdiff_t>(frame.size());
    std::uint64_t alignment = 0;
    // The runtime skips data that it has read, so each frame comes after the last.
    const auto next = [&]() -> x::telem::Frame & {
        frame.channels->erase(frame.channels->begin() + inputs, frame.channels->end());
        frame.series->erase(frame.series->begin() + inputs, frame.series->end());
        frame.series->back().alignment = x::telem::Alignment(alignment);
        alignment += values.size();
        return frame;
    };
    for (int i = 0; i < 2; i++) {
        auto &check = next();
        chain.calculator.compute(check);
        if (!check.contains(chain.last) ||
            check.at<std::int64_t>(chain.last, -1) != values.back() + state.range(1))
            throw std::runtime_error("calculator did not compute the chain");
    }
    x::bench::run_with_alloc_tracking(state, [&] {
        chain.calculator.compute(next());
        benchmark::DoNotOptimize(frame);
    });
    state.SetItemsProcessed(state.iterations() * state.range(0));
}

BENCHMARK(BM_Compute)
    ->ArgsProduct({{1, 40, 400}, {1, 3}, {0, 20}})
    ->ArgNames({"samples", "depth", "unread"})
    ->Unit(benchmark::kMicrosecond);
}}
