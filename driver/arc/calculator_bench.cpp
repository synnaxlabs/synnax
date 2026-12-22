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
#include <vector>

#include "benchmark/benchmark.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/bench/bench.h"

#include "driver/arc/calculator.h"
#include "driver/arc/task.h"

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
        auto [ch, ch_err] = create_calculated_channel(
            *client,
            make_unique_channel_name("bench_calc"),
            "return " + prev + " + 1"
        );
        must(ch_err);
        prev = ch.name;
        last = ch.key;
    }
    auto [calculations, calculations_err] = client->arcs.calculations({last});
    must(calculations_err);
    const ::arc::runtime::Config cfg{
        .retrieve_channels = [client](const std::vector<::arc::types::ChannelKey> &keys)
            -> std::pair<
                std::vector<::arc::runtime::state::ChannelDigest>,
                x::errors::Error> {
            auto [channels, err] = client->channels.retrieve(keys);
            if (err) return {{}, err};
            std::vector<::arc::runtime::state::ChannelDigest> digests;
            for (const auto &c: channels)
                digests.push_back(digest_of(c));
            return {digests, x::errors::NIL};
        },
        .report = [](const std::string &, const std::string &) {},
    };
    auto [calculator, load_err] = Calculator::load(
        calculations.calculations,
        cfg,
        {.on_error = ::arc::runtime::scheduler::noop_handler}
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

/// @brief a calculator for the sum of two int64 channels, each on its own index.
struct Joined {
    synnax::channel::Key a = 0;
    synnax::channel::Key a_time = 0;
    synnax::channel::Key b = 0;
    synnax::channel::Key b_time = 0;
    synnax::channel::Key sum = 0;
    Calculator calculator;
};

Joined create_joined() {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto must = [](const x::errors::Error &err) {
        if (err) throw std::runtime_error(err.message());
    };
    const auto indexed = [&](const std::string &name) {
        synnax::channel::Channel index{
            .name = make_unique_channel_name(name + "_time"),
            .data_type = x::telem::TIMESTAMP_T,
            .is_index = true,
        };
        must(client->channels.create(index));
        synnax::channel::Channel data{
            .name = make_unique_channel_name(name),
            .data_type = x::telem::INT64_T,
            .index = index.key,
        };
        must(client->channels.create(data));
        return std::pair{data, index};
    };
    const auto [a, a_time] = indexed("bench_a");
    const auto [b, b_time] = indexed("bench_b");
    auto [sum, sum_err] = create_calculated_channel(
        *client,
        make_unique_channel_name("bench_sum"),
        "return " + a.name + " + " + b.name
    );
    must(sum_err);
    auto [calculations, calculations_err] = client->arcs.calculations({sum.key});
    must(calculations_err);
    const ::arc::runtime::Config cfg{
        .retrieve_channels = [client](const std::vector<::arc::types::ChannelKey> &keys)
            -> std::pair<
                std::vector<::arc::runtime::state::ChannelDigest>,
                x::errors::Error> {
            auto [channels, err] = client->channels.retrieve(keys);
            if (err) return {{}, err};
            std::vector<::arc::runtime::state::ChannelDigest> digests;
            for (const auto &c: channels)
                digests.push_back(digest_of(c));
            return {digests, x::errors::NIL};
        },
        .report = [](const std::string &, const std::string &) {},
    };
    auto [calculator, load_err] = Calculator::load(
        calculations.calculations,
        cfg,
        {.on_error = ::arc::runtime::scheduler::noop_handler}
    );
    must(load_err);
    return {a.key, a_time.key, b.key, b_time.key, sum.key, std::move(calculator)};
}

/// @brief computes the sum of two channels on two clocks, which a join pairs by sample
/// time, on frames of range(0) samples of each channel and its index, stamped one
/// millisecond apart.
void BM_ComputeJoined(benchmark::State &state) {
    auto joined = create_joined();
    const auto n = static_cast<std::size_t>(state.range(0));
    std::vector<std::int64_t> values(n);
    for (std::size_t i = 0; i < n; i++)
        values[i] = static_cast<std::int64_t>(i);
    const x::telem::Series data(values);
    std::uint64_t alignment = 0;
    auto stamp = x::telem::Timestamp::now();
    x::telem::Frame frame(8);
    // The runtime skips data that it has read, so each frame comes after the last.
    const auto next = [&]() -> x::telem::Frame & {
        frame.clear();
        x::telem::Series time(x::telem::TIMESTAMP_T, n);
        for (std::size_t i = 0; i < n; i++) {
            time.write(stamp);
            stamp = stamp + x::telem::MILLISECOND;
        }
        time.alignment = x::telem::Alignment(alignment);
        for (const auto &[key, index]: {
                 std::pair{joined.a, joined.a_time},
                 std::pair{joined.b, joined.b_time},
             }) {
            auto d = data.shallow_copy();
            d.alignment = time.alignment;
            d.clock = index;
            auto t = time.shallow_copy();
            t.clock = index;
            frame.emplace(key, std::move(d));
            frame.emplace(index, std::move(t));
        }
        alignment += n;
        return frame;
    };
    for (int i = 0; i < 2; i++) {
        auto &check = next();
        joined.calculator.compute(check);
        if (!check.contains(joined.sum))
            throw std::runtime_error("calculator did not join the inputs");
    }
    x::bench::run_with_alloc_tracking(state, [&] {
        joined.calculator.compute(next());
        benchmark::DoNotOptimize(frame);
    });
    state.SetItemsProcessed(state.iterations() * state.range(0));
}

BENCHMARK(BM_ComputeJoined)
    ->Arg(1)
    ->Arg(40)
    ->Arg(400)
    ->ArgNames({"samples"})
    ->Unit(benchmark::kMicrosecond);
}}
