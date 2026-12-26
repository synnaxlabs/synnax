// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <limits>
#include <memory>
#include <ranges>
#include <set>
#include <stdexcept>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/synnax.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/mono_clock.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/program/program.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/node/factory.h"
#include "arc/cpp/runtime/scheduler/scheduler.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/runtime/testutil/compile.h"
#include "arc/cpp/runtime/wasm/factory.h"
#include "arc/cpp/runtime/wasm/module.h"
#include "arc/cpp/stl/channels/channels.h"
#include "arc/cpp/stl/channels/state.h"
#include "arc/cpp/stl/constant/constant.h"
#include "arc/cpp/stl/control/control.h"
#include "arc/cpp/stl/error/error.h"
#include "arc/cpp/stl/math/math.h"
#include "arc/cpp/stl/selector/selector.h"
#include "arc/cpp/stl/series/series.h"
#include "arc/cpp/stl/stable/stable.h"
#include "arc/cpp/stl/stateful/stateful.h"
#include "arc/cpp/stl/strings/strings.h"
#include "arc/cpp/stl/time/time.h"
#include "arc/cpp/stl/variable/variable.h"

namespace arc::runtime::testutil {
/// @brief Harness provides a full end-to-end test harness that compiles Arc source
/// code and executes it through the scheduler with real wasm nodes.
class Harness {
    arc::program::Program program;
    std::shared_ptr<stl::channels::State> channel_state;
    std::shared_ptr<state::State> node_state;
    std::shared_ptr<wasm::Module> wasm_module;
    std::unique_ptr<scheduler::Scheduler> sched;
    std::shared_ptr<stl::time::Module> time_mod;
    x::telem::MonoClock clock;
    /// @brief the stamp the last tick ran with. drain() and flush() stamp writes
    /// from it, matching what the runtime loop does after every pass.
    x::telem::Timestamp cycle_now;
    x::telem::Alignment alignment;
    /// @brief holds writes drained by advance() until the next flush().
    x::telem::Frame pending;

public:
    Harness(
        const synnax::Synnax &client,
        const std::string &source,
        x::telem::NowFunc now = nullptr
    ):
        Harness(client, compile_text(client, source), std::move(now)) {}

    /// @brief now, when set, is the wall clock the harness stamps cycles from.
    Harness(
        const synnax::Synnax &client,
        arc::program::Program prog,
        x::telem::NowFunc now = nullptr
    ):
        program(std::move(prog)), clock(std::move(now)) {
        std::set<types::ChannelKey> reads;
        std::set<types::ChannelKey> writes;
        for (const auto &n: this->program.nodes) {
            const auto read_keys = std::views::keys(n.channels.read);
            reads.insert(read_keys.begin(), read_keys.end());
            const auto write_keys = std::views::keys(n.channels.write);
            writes.insert(write_keys.begin(), write_keys.end());
        }
        for (const auto &[key, val]: this->program.authorities.channels)
            writes.insert(key);

        auto named = reads;
        named.insert(writes.begin(), writes.end());
        auto [channels, ch_err] = client.channels.retrieve(
            std::vector(named.begin(), named.end())
        );
        if (ch_err)
            throw std::runtime_error(
                "Failed to retrieve channels: " + ch_err.message()
            );
        std::vector<state::ChannelDigest> digests;
        for (const auto &ch: channels)
            digests.push_back({ch.key, ch.data_type, ch.is_virtual, ch.name});

        auto groups = stl::channels::create_groups(
            digests,
            writes,
            state::merged_groups(this->program)
        );
        this->channel_state = std::make_shared<stl::channels::State>(digests, groups);
        auto str_st = std::make_shared<stl::strings::State>();
        auto series_st = std::make_shared<stl::series::State>();
        auto var_st = std::make_shared<stl::stateful::Variables>();
        state::Config state_cfg{
            .ir = static_cast<const ir::IR &>(this->program),
            .channels = digests,
            .groups = std::move(groups),
        };
        auto [opened_state, open_err] = state::State::open(
            state_cfg,
            this->channel_state,
            str_st,
            series_st,
            var_st,
            errors::noop_handler
        );
        if (open_err) throw std::runtime_error(open_err.message());
        this->node_state = std::move(opened_state);

        auto time_mod = std::make_shared<stl::time::Module>(
            str_st,
            this->channel_state,
            [](const std::string &, const std::string &) {}
        );
        this->time_mod = time_mod;
        const std::vector<std::shared_ptr<stl::Module>> stl_modules{
            std::make_shared<stl::channels::Module>(this->channel_state, str_st),
            std::make_shared<stl::stateful::Module>(var_st, series_st, str_st),
            std::make_shared<stl::series::Module>(series_st),
            std::make_shared<stl::strings::Module>(str_st),
            std::make_shared<stl::math::Module>(),
            time_mod,
            std::make_shared<stl::error::Module>(errors::noop_handler),
            std::make_shared<stl::constant::Module>(),
            std::make_shared<stl::control::Module>(this->node_state),
            std::make_shared<stl::stable::Module>(),
            std::make_shared<stl::selector::Module>(),
            std::make_shared<stl::variable::Module>(),
        };

        std::vector<std::shared_ptr<node::Factory>> factories;
        if (!this->program.wasm.empty()) {
            auto [mod, mod_err] = wasm::Module::open({
                .program = this->program,
                .modules = stl_modules,
                .strings = str_st,
            });
            if (mod_err)
                throw std::runtime_error(
                    "Failed to open wasm module: " + mod_err.message()
                );
            this->wasm_module = std::move(mod);
            factories.push_back(std::make_shared<wasm::Factory>(this->wasm_module));
        }
        for (const auto &m: stl_modules)
            factories.push_back(m);
        node::MultiFactory fact(factories);

        std::unordered_map<std::string, std::unique_ptr<node::Node>> nodes;
        const ir::IR &prog_ir = this->program;
        for (const auto &ir_node: this->program.nodes) {
            auto [ns, ns_err] = this->node_state->node(ir_node.key);
            if (ns_err) throw std::runtime_error(ns_err.message());
            auto [n, err] = fact.create(node::Config(prog_ir, ir_node, std::move(ns)));
            if (err)
                throw std::runtime_error(
                    "Failed to create node " + ir_node.key + ": " + err.message()
                );
            nodes[ir_node.key] = std::move(n);
        }

        this->sched = std::make_unique<scheduler::Scheduler>(prog_ir, nodes);
    }

    void tick(
        const x::telem::TimeSpan elapsed,
        const node::RunReason reason = node::RunReason::TimerTick
    ) {
        const node::Cycle cycle{
            .now = this->clock.now(),
            .elapsed = elapsed,
            .reason = reason,
        };
        this->cycle_now = cycle.now;
        this->time_mod->set_now(cycle.now);
        const auto reserved = this->sched->next(cycle);
        this->clock.advance(reserved);
        this->node_state->set_reserved(reserved);
    }

    /// @brief the stamp the last tick ran with.
    [[nodiscard]] x::telem::Timestamp now() const { return this->cycle_now; }

    void ingest(const types::ChannelKey channel_key, x::telem::Series &&data) {
        data.alignment = this->alignment;
        this->alignment += x::telem::Alignment(data.size());
        x::telem::Frame fr(1);
        fr.emplace(channel_key, std::move(data));
        this->node_state->ingest(fr);
    }

    /// @brief ingests data on key with timestamps as the time of its clock beside the
    /// channels, as the Core sends it.
    void ingest_timed(
        const types::ChannelKey key,
        x::telem::Series &&timestamps,
        x::telem::Series &&data
    ) {
        constexpr auto clock = std::numeric_limits<types::ChannelKey>::max();
        timestamps.alignment = this->alignment;
        data.alignment = this->alignment;
        timestamps.clock = clock;
        data.clock = clock;
        this->alignment += x::telem::Alignment(data.size());
        x::telem::Frame fr(1);
        fr.emplace(key, std::move(data));
        fr.emplace_time(x::telem::NO_GROUP, std::move(timestamps));
        this->node_state->ingest(fr);
    }

    /// @brief drains the cycle's writes into the pending frame, matching what the
    /// runtime loop does after every tick.
    void drain() {
        this->clock.advance(
            this->node_state->flush_into(this->pending, this->cycle_now)
        );
    }

    [[nodiscard]] x::telem::Frame flush() {
        this->drain();
        auto out = std::move(this->pending);
        this->pending = x::telem::Frame();
        return out;
    }

    [[nodiscard]] x::telem::Series
    output(const std::string &node_key, const size_t param_idx) const {
        auto [n, err] = this->node_state->node(node_key);
        if (err) throw std::runtime_error(err.message());
        return n.output(param_idx)->deep_copy();
    }

    [[nodiscard]] x::telem::Series
    output_time(const std::string &node_key, const size_t param_idx) const {
        auto [n, err] = this->node_state->node(node_key);
        if (err) throw std::runtime_error(err.message());
        return n.output_time(param_idx)->deep_copy();
    }

    /// @brief drains and returns all authority changes buffered by
    /// set_authority nodes this cycle. Tests assert on the returned vector to
    /// verify authority semantics that aren't observable via channel writes.
    [[nodiscard]] std::vector<state::AuthorityChange> flush_authority() const {
        return this->node_state->flush_authority_changes();
    }
};
}
