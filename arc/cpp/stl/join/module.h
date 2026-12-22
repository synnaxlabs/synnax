// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstring>
#include <functional>
#include <future>
#include <limits>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/runtime/node/factory.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/join/join.h"
#include "arc/cpp/stl/stl.h"
#include "arc/cpp/types/types.h"

namespace arc::stl::join {

/// @brief the node type of a join. It holds U+0000, which no channel name or Arc
/// identifier holds, so the symbol of a join never shadows a channel.
constexpr std::string_view TYPE{"\0join", 5};

/// @brief the stored samples of one input of a join.
struct Stored {
    /// @brief a stretch of samples and their stamps.
    struct Part {
        x::telem::Series data;
        x::telem::Series time;
    };
    /// @brief the index of the input in the join.
    size_t input = 0;
    /// @brief the samples in the order of their stamps, none when the read found none
    /// or failed.
    std::vector<Part> parts;
    /// @brief why the read failed, or nil.
    x::errors::Error err;
};

/// @brief an input to load, and the stamp that its read stops before: its first live
/// one, or the maximum when it has none.
struct Load {
    size_t input = 0;
    x::telem::Timestamp before = x::telem::TIMESTAMP_MAX;
};

/// @brief configures the joins that a Module creates.
struct ModuleConfig {
    /// @brief starts a read of the newest stored sample at or before at and each later
    /// one that the read of the input does not stop before, for each of loads, and
    /// returns the result. A join calls it once, with the first stamp of its primary,
    /// for each other input that has a clock and no live sample at or before that
    /// stamp. It checks the result at each later pass with no wait. Optional.
    std::function<std::future<
        std::vector<Stored>>(const std::vector<Load> &loads, x::telem::Timestamp at)>
        load;
    /// @brief receives each input whose read failed, when the join sees the result.
    /// The input holds no stored sample. Optional.
    std::function<void(size_t input, const x::errors::Error &err)> failed;
    /// @brief receives the inputs that had no sample at or before a primary stamp,
    /// after each pass of a join that found one. A join gives none while its read of
    /// stored samples is pending. While runs of joined samples wait for their passes,
    /// it receives each input once. It must not block. Optional.
    std::function<void(std::span<const size_t>)> missing;
};

/// @brief a node that pushes each input's new samples to a Join, passes them, and
/// emits one run of joined samples per pass, with the primary's stamps, alignment, and
/// clock. While runs remain, it wakes itself.
class Node : public runtime::node::Node {
    runtime::state::Node state;
    ModuleConfig cfg;
    std::unique_ptr<Join> join;
    Output out;
    /// @brief the index of the run of out that the node emits next, and the entries of
    /// out.missing that the missing hook has had.
    size_t next_run = 0;
    size_t reported = 0;
    /// @brief the position of each input of the join among the node's inputs.
    std::vector<size_t> inputs;
    /// @brief the data type of each input of the join, which its output has too.
    std::vector<x::telem::DataType> types;
    size_t primary;
    /// @brief the inputs that the node can load, and the read of their stored samples.
    std::vector<size_t> loads;
    std::future<std::vector<Stored>> pending;
    /// @brief the first stamp of each input, up to the first of the primary, which sets
    /// opened.
    std::vector<std::optional<x::telem::Timestamp>> firsts;
    bool opened = false;
    /// @brief the clock of the primary's last push.
    std::uint32_t clock = 0;

    /// @brief starts the read of stored samples once the primary has a first stamp.
    void open() {
        const auto at = this->firsts[this->primary];
        if (this->opened || !at.has_value()) return;
        this->opened = true;
        std::vector<Load> wanted;
        for (const auto i: this->loads) {
            const auto before = this->firsts[i].value_or(x::telem::TIMESTAMP_MAX);
            if (before > *at) wanted.push_back({.input = i, .before = before});
        }
        if (this->cfg.load && !wanted.empty())
            this->pending = this->cfg.load(wanted, *at);
    }

    /// @brief gives the join the stored samples of each input in loads, once the read
    /// lands.
    void poll(runtime::node::Context &ctx) {
        if (!this->pending.valid() || this->pending.wait_for(std::chrono::seconds(0)) !=
                                          std::future_status::ready)
            return;
        for (const auto &s: this->pending.get()) {
            if (s.err) {
                if (this->cfg.failed) this->cfg.failed(s.input, s.err);
                continue;
            }
            for (const auto &part: s.parts) {
                // The store gives the channel's type, and an Arc reads some, such as
                // JSON, as strings.
                auto [data, err] = x::telem::convert(part.data, this->types[s.input]);
                if (!err) err = this->join->load(s.input, data, part.time);
                if (err) {
                    ctx.report_error(err);
                    break;
                }
            }
        }
    }

    /// @brief gives the missing hook each input that the last next found missing and
    /// the hook has not had. It drops the ones found while the read is pending, as the
    /// read can still give them a sample.
    void report() {
        auto &missing = this->out.missing;
        if (this->pending.valid()) {
            missing.resize(this->reported);
            return;
        }
        if (this->cfg.missing && missing.size() > this->reported)
            this->cfg.missing(std::span(missing).subspan(this->reported));
        this->reported = missing.size();
    }

    /// @brief sets each output to the samples of its input in run, with the primary's
    /// stamps, alignment, and clock.
    void emit(runtime::node::Context &ctx, const Run &run) {
        const auto n = run.stamps.size();
        for (size_t i = 0; i < this->types.size(); i++) {
            const auto &type = this->types[i];
            const auto &bytes = run.values[i];
            auto &o = this->state.output(i);
            if (type.is_variable())
                o = x::mem::make_local_shared<x::telem::Series>(
                    x::telem::Series::from_bytes(
                        type,
                        bytes.size(),
                        std::span(
                            reinterpret_cast<const std::uint8_t *>(bytes.data()),
                            bytes.size()
                        )
                    )
                );
            else {
                if (o == nullptr || o->data_type() != type)
                    o = x::mem::make_local_shared<x::telem::Series>(type, n);
                o->resize(n);
                std::memcpy(o->data(), bytes.data(), bytes.size());
            }
            o->alignment = run.alignment;
            o->time_range = run.time_range;
            o->clock = this->clock;
            auto &t = this->state.output_time(i);
            if (t == nullptr || t->data_type() != x::telem::TIMESTAMP_T)
                t = x::mem::make_local_shared<x::telem::Series>(
                    x::telem::TIMESTAMP_T,
                    n
                );
            t->resize(n);
            std::memcpy(t->data(), run.stamps.data(), n * sizeof(std::int64_t));
            t->alignment = run.alignment;
            t->time_range = run.time_range;
            t->clock = this->clock;
            this->state.emit(ctx.mark_changed, i);
        }
    }

public:
    Node(
        runtime::state::Node &&state,
        ModuleConfig cfg,
        std::unique_ptr<Join> join,
        std::vector<size_t> inputs,
        std::vector<x::telem::DataType> types,
        const size_t primary,
        std::vector<size_t> loads
    ):
        state(std::move(state)),
        cfg(std::move(cfg)),
        join(std::move(join)),
        inputs(std::move(inputs)),
        types(std::move(types)),
        primary(primary),
        loads(std::move(loads)),
        firsts(this->inputs.size()) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        for (size_t i = 0; i < this->inputs.size(); i++) {
            const auto idx = this->inputs[i];
            auto [data, ok] = this->state.consume_input(idx);
            if (!ok) continue;
            const auto &time = this->state.input_time(idx);
            if (time == nullptr) {
                ctx.report_error(
                    x::errors::Error(
                        x::errors::VALIDATION,
                        "input " + std::to_string(i) + " of the join has no time"
                    )
                );
                continue;
            }
            if (const auto err = this->join->push(i, *data, *time)) {
                ctx.report_error(err);
                continue;
            }
            if (time->empty()) continue;
            if (i == this->primary) this->clock = data->clock;
            if (!this->opened && !this->firsts[i].has_value())
                this->firsts[i] = time->at<x::telem::Timestamp>(0);
        }
        this->open();
        this->poll(ctx);
        if (this->next_run == this->out.count) {
            this->out.reset();
            this->next_run = 0;
            this->reported = 0;
        }
        this->join->next(std::numeric_limits<std::int64_t>::max(), this->out);
        this->report();
        if (this->next_run < this->out.count)
            this->emit(ctx, this->out.runs[this->next_run++]);
        if (this->next_run < this->out.count) {
            ctx.mark_self_changed();
            ctx.set_deadline(ctx.cycle.elapsed, x::telem::TimeSpan::max());
        }
        return x::errors::NIL;
    }

    [[nodiscard]] bool is_output_truthy(const size_t output_idx) const override {
        return this->state.is_output_truthy(output_idx);
    }
};

/// @brief creates the join nodes of a calculation. Build one for each runtime, so each
/// open of the runtime starts fresh joins.
class Module : public stl::Module {
    ModuleConfig cfg;

public:
    explicit Module(ModuleConfig cfg): cfg(std::move(cfg)) {}

    [[nodiscard]] bool handles(const std::string &node_type) const override {
        return node_type == TYPE;
    }

    /// @brief returns a join node for a node of TYPE, NOT_FOUND for another type, or a
    /// validation error when the join refuses the node's inputs.
    std::pair<std::unique_ptr<runtime::node::Node>, x::errors::Error>
    create(runtime::node::Config &&cfg) override {
        if (!this->handles(cfg.node.type)) return {nullptr, x::errors::NOT_FOUND};
        const auto count = cfg.node.outputs.size();
        const auto primary_value = int_param(cfg.node.inputs, "primary");
        if (!primary_value.has_value() || *primary_value < 0)
            return {
                nullptr,
                x::errors::Error(
                    x::errors::VALIDATION,
                    "the join has no valid primary input"
                )
            };
        const auto primary = static_cast<size_t>(*primary_value);
        Config join_cfg{.inputs = {}, .primary = primary};
        std::vector<size_t> inputs(count);
        std::vector<x::telem::DataType> types(count);
        std::vector<size_t> loads;
        for (size_t i = 0; i < count; i++) {
            const auto name = "in_" + std::to_string(i);
            auto [idx, err] = cfg.node.resolve_input(name);
            if (err) return {nullptr, err};
            const auto data_type = cfg.node.inputs[idx].type.telem();
            if (!data_type.has_value())
                return {
                    nullptr,
                    x::errors::Error(
                        x::errors::VALIDATION,
                        "input " + std::to_string(i) + " has no data type"
                    )
                };
            const auto arrival = int_param(
                cfg.node.inputs,
                "arrival_" + std::to_string(i)
            );
            const bool arrival_timed = arrival.has_value() && *arrival != 0;
            join_cfg.inputs.push_back(
                {.data_type = *data_type, .arrival_timed = arrival_timed}
            );
            inputs[i] = idx;
            types[i] = *data_type;
            if (this->cfg.load && i != primary && !arrival_timed) loads.push_back(i);
        }
        auto [j, err] = Join::create(std::move(join_cfg));
        if (err) return {nullptr, err};
        return {
            std::make_unique<Node>(
                std::move(cfg.state),
                this->cfg,
                std::move(j),
                std::move(inputs),
                std::move(types),
                primary,
                std::move(loads)
            ),
            x::errors::NIL
        };
    }

private:
    /// @brief returns the integer value of the named param, or nullopt when it has
    /// none.
    static std::optional<std::int64_t>
    int_param(const types::Params &params, const std::string &name) {
        for (const auto &p: params) {
            if (p.name != name) continue;
            const auto v = types::to_sample_value(p.value, p.type);
            if (!v.has_value()) return std::nullopt;
            return x::telem::cast<std::int64_t>(*v);
        }
        return std::nullopt;
    }
};

}
