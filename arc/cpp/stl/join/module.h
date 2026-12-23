// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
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

/// @brief the primary param of a join node with no primary.
constexpr std::int64_t NO_PRIMARY = -1;

/// @brief returns the integer value of the named param, or nullopt when it has
/// none.
inline std::optional<std::int64_t>
int_param(const types::Params &params, const std::string &name) {
    for (const auto &p: params) {
        if (p.name != name) continue;
        const auto v = types::to_sample_value(p.value, p.type);
        if (!v.has_value()) return std::nullopt;
        return x::telem::cast<std::int64_t>(*v);
    }
    return std::nullopt;
}

/// @brief reports whether node, a join node, has no primary.
inline bool is_automatic(const ir::Node &node) {
    return int_param(node.inputs, "primary") == NO_PRIMARY;
}

/// @brief the time between two looks at a read of stored samples that a join waits for.
constexpr std::int64_t POLL_INTERVAL = 10'000'000;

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
    /// @brief true when a read that failed can work later.
    bool retry = false;
};

/// @brief an input to load, and the stamp that its read stops before: its first live
/// one, or the maximum when it has none.
struct Load {
    size_t input = 0;
    x::telem::Timestamp before = x::telem::TIMESTAMP_MAX;
};

/// @brief configures the joins that a Module creates.
struct ModuleConfig {
    /// @brief starts a read of the newest count stored samples at or before at and each
    /// later one, of those that the read of the input does not stop before, for each of
    /// loads, and returns the result. A join calls it once, with the first stamp of its
    /// primary and a count of 1, for each other input that has a clock and no live
    /// sample at or before that stamp. A join with no primary calls it with the first
    /// stamp of any input, for each input that has a clock, with a count of LOOK_BACK.
    /// It checks the result at each later pass and never blocks. While an input of the
    /// read has no live sample, the stamps wait for the result, up to MOST samples of
    /// each input. A retry_interval after a failure with retry, it calls it again for
    /// the inputs that failed so and still have no live sample. Optional.
    std::function<std::future<std::vector<
        Stored>>(const std::vector<Load> &loads, x::telem::Timestamp at, size_t count)>
        load;
    /// @brief the time from a read that failed with retry to the next one.
    x::telem::TimeSpan retry_interval{0};
    /// @brief receives each input whose read failed, when the join sees the result,
    /// and whether the join reads it again. The input holds no stored sample until
    /// then. Optional.
    std::function<void(size_t input, const x::errors::Error &err, bool retry)> failed;
    /// @brief receives the inputs that had no sample at or before a primary stamp,
    /// after each pass of a join that found one. A join gives none while its read of
    /// stored samples is pending. While runs of joined samples wait for their passes,
    /// it receives each input once. It must not block. Optional.
    std::function<void(std::span<const size_t>)> missing;
    /// @brief the clock of the outputs of a join with no primary. Such a join needs it.
    std::uint32_t clock = 0;
    /// @brief returns the time in nanoseconds, which times the arrival of samples for
    /// a join with no primary, and each new read. Optional: with none, it is the steady
    /// clock of the system.
    std::function<std::int64_t()> now;
    /// @brief receives, after each pass, the time of now at which the join has work to
    /// do with no further sample, or none: an output to make, or a read that it waits
    /// for. The caller then computes with an empty frame at that time. Optional.
    std::function<void(std::optional<std::int64_t>)> wake;
};

/// @brief a node that pushes each input's new samples to a Join, passes them, and
/// emits one run of joined samples per pass, with the stamps and alignment of the run,
/// and the clock of the primary or, with no primary, its own. While runs remain, it
/// wakes itself. While a later cycle of the step can give more input, it only pushes,
/// so that each input has all of its samples before any stamp passes.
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
    /// @brief true for each input that pairs by arrival, whose stamps open no read.
    std::vector<bool> arrival;
    size_t primary;
    /// @brief the inputs that the node has yet to load, and the read of their stored
    /// samples.
    std::vector<size_t> loads;
    std::future<std::vector<Stored>> pending;
    /// @brief the time of now of the next read, once one failed.
    std::int64_t retry_at = 0;
    /// @brief true for each input that had a live sample.
    std::vector<bool> live;
    /// @brief the first stamp of each input, up to the first of the primary, or of any
    /// input with no primary, which sets opened.
    std::vector<std::optional<x::telem::Timestamp>> firsts;
    bool opened = false;
    /// @brief the stamp that the join opened at.
    x::telem::Timestamp opened_at{0};
    /// @brief the clock of the primary's last push, or the join's own.
    std::uint32_t clock = 0;
    /// @brief the time that the join reads as now. It stays the same through a step, so
    /// that the series of one frame are one arrival.
    std::shared_ptr<std::int64_t> step_now;
    /// @brief whether the last cycle left more input to a later one of its step.
    bool more = false;

    /// @brief returns the stamp that the join opens at, once it has one.
    [[nodiscard]] std::optional<x::telem::Timestamp> opens_at() const {
        if (this->primary != AUTOMATIC) return this->firsts[this->primary];
        std::optional<x::telem::Timestamp> at;
        for (const auto &first: this->firsts)
            if (first.has_value() && (!at.has_value() || *first < *at)) at = first;
        return at;
    }

    /// @brief starts the read of stored samples once the join opens.
    void open() {
        if (this->opened) return;
        const auto at = this->opens_at();
        if (!at.has_value()) return;
        this->opened = true;
        this->opened_at = *at;
        // With no primary, each input needs its older samples too, for its rate.
        if (this->primary != AUTOMATIC)
            std::erase_if(this->loads, [&](const size_t i) {
                return this->firsts[i].has_value() && *this->firsts[i] <= *at;
            });
        this->read();
    }

    /// @brief starts a read of the inputs in loads.
    void read() {
        if (!this->cfg.load || this->loads.empty()) return;
        std::vector<Load> wanted;
        wanted.reserve(this->loads.size());
        for (const auto i: this->loads)
            wanted.push_back(
                {.input = i,
                 .before = this->firsts[i].value_or(x::telem::TIMESTAMP_MAX)}
            );
        this->pending = this->cfg.load(
            wanted,
            this->opened_at,
            this->primary == AUTOMATIC ? LOOK_BACK : 1
        );
    }

    /// @brief starts a new read of the inputs whose last one failed, once it is time.
    void retry() {
        if (!this->opened || this->pending.valid() || this->loads.empty()) return;
        std::erase_if(this->loads, [&](const size_t i) { return this->live[i]; });
        if (this->loads.empty() || this->cfg.now() < this->retry_at) return;
        this->read();
    }

    /// @brief gives the join the stored samples of each input in loads, once the read
    /// lands.
    void poll(runtime::node::Context &ctx) {
        if (!this->pending.valid() || this->pending.wait_for(std::chrono::seconds(0)) !=
                                          std::future_status::ready)
            return;
        this->loads.clear();
        for (const auto &s: this->pending.get()) {
            if (s.err) {
                const auto again = s.retry && !this->live[s.input];
                if (again) this->loads.push_back(s.input);
                if (this->cfg.failed) this->cfg.failed(s.input, s.err, again);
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
        this->retry_at = this->cfg.now() + this->cfg.retry_interval.nanoseconds();
    }

    /// @brief reports whether the stamps wait for the pending read. An input of it with
    /// no live sample has no sample at all, so no stamp can have an output yet.
    [[nodiscard]] bool waits() const {
        return this->pending.valid() &&
               std::ranges::any_of(this->loads, [&](const size_t i) {
                   return !this->live[i];
               });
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

    /// @brief sets each output to the samples of its input in run, with the stamps and
    /// alignment of run and the clock of the node.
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
        std::vector<bool> arrival,
        const size_t primary,
        std::vector<size_t> loads,
        std::shared_ptr<std::int64_t> step_now
    ):
        state(std::move(state)),
        cfg(std::move(cfg)),
        join(std::move(join)),
        inputs(std::move(inputs)),
        types(std::move(types)),
        arrival(std::move(arrival)),
        primary(primary),
        loads(std::move(loads)),
        live(this->inputs.size(), false),
        firsts(this->inputs.size()),
        clock(primary == AUTOMATIC ? this->cfg.clock : 0),
        step_now(std::move(step_now)) {}

    x::errors::Error next(runtime::node::Context &ctx) override {
        if (!this->more) *this->step_now = this->cfg.now();
        this->more = ctx.cycle.more;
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
            this->live[i] = true;
            if (i == this->primary) this->clock = data->clock;
            if (!this->opened && !this->arrival[i] && !this->firsts[i].has_value())
                this->firsts[i] = time->at<x::telem::Timestamp>(0);
        }
        if (this->more) {
            ctx.mark_self_changed();
            return x::errors::NIL;
        }
        this->open();
        this->retry();
        this->poll(ctx);
        if (this->next_run == this->out.count) {
            this->out.reset();
            this->next_run = 0;
            this->reported = 0;
        }
        const auto waits = this->waits();
        this->join->next(
            waits ? this->join->excess() : std::numeric_limits<std::int64_t>::max(),
            this->out
        );
        this->report();
        if (this->next_run < this->out.count)
            this->emit(ctx, this->out.runs[this->next_run++]);
        if (this->next_run < this->out.count) {
            ctx.mark_self_changed();
            ctx.set_deadline(ctx.cycle.elapsed, x::telem::TimeSpan::max());
        }
        const auto wake = waits ? this->cfg.now() + POLL_INTERVAL : this->join->wake();
        // The next compute then runs the node, also with an empty frame.
        if (wake.has_value() || this->pending.valid() || !this->loads.empty())
            ctx.mark_self_changed();
        if (this->cfg.wake) this->cfg.wake(wake);
        return x::errors::NIL;
    }

    [[nodiscard]] bool is_output_truthy(const size_t output_idx) const override {
        return this->state.is_output_truthy(output_idx);
    }

    [[nodiscard]] bool has_truthy_sample(const size_t output_idx) const override {
        return this->state.has_truthy_sample(output_idx);
    }
};

/// @brief creates the join nodes of a calculation. Build one for each runtime, so each
/// open of the runtime starts fresh joins.
class Module : public stl::Module {
    ModuleConfig cfg;

public:
    explicit Module(ModuleConfig config): cfg(std::move(config)) {
        if (!this->cfg.now) this->cfg.now = steady_now;
    }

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
        if (!primary_value.has_value() || *primary_value < NO_PRIMARY)
            return {
                nullptr,
                x::errors::Error(
                    x::errors::VALIDATION,
                    "the join has no valid primary input"
                )
            };
        const auto primary = *primary_value == NO_PRIMARY
                               ? AUTOMATIC
                               : static_cast<size_t>(*primary_value);
        if (primary == AUTOMATIC && this->cfg.clock == 0)
            return {
                nullptr,
                x::errors::Error(
                    x::errors::VALIDATION,
                    "a join with no primary needs a clock for its outputs"
                )
            };
        auto step_now = std::make_shared<std::int64_t>(this->cfg.now());
        Config join_cfg{
            .inputs = {},
            .primary = primary,
            .now = [step_now] { return *step_now; },
        };
        std::vector<size_t> inputs(count);
        std::vector<x::telem::DataType> types(count);
        std::vector<bool> arrivals(count);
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
            arrivals[i] = arrival_timed;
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
                std::move(arrivals),
                primary,
                std::move(loads),
                std::move(step_now)
            ),
            x::errors::NIL
        };
    }

    /// @brief returns the time of the steady clock of the system, in nanoseconds.
    static std::int64_t steady_now() {
        return std::chrono::duration_cast<std::chrono::nanoseconds>(
                   std::chrono::steady_clock::now().time_since_epoch()
        )
            .count();
    }
};

}
