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
#include <cstddef>
#include <functional>
#include <memory>
#include <set>
#include <span>
#include <unordered_map>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "x/cpp/control/control.h"
#include "x/cpp/queue/spsc.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/mono_clock.h"
#include "x/cpp/thread/thread.h"

#include "arc/cpp/program/program.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/loop/loop.h"
#include "arc/cpp/runtime/node/factory.h"
#include "arc/cpp/runtime/scheduler/scheduler.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/runtime/wasm/factory.h"
#include "arc/cpp/runtime/wasm/module.h"
#include "arc/cpp/stl/channels/channels.h"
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

namespace arc::runtime {

constexpr x::control::Authority DEFAULT_AUTHORITY = x::control::AUTHORITY_ABSOLUTE;
/// @brief combines data frames and authority changes into a single output
/// so that authority-only changes (with no channel writes) are not starved.
struct Output {
    x::telem::Frame frame;
    std::vector<state::AuthorityChange> authority_changes;
};

struct Config {
    program::Program program;
    x::breaker::Config breaker;
    std::function<std::pair<std::vector<stl::channels::Digest>, x::errors::Error>(
        const std::vector<types::ChannelKey> &
    )>
        retrieve_channels;
    size_t input_queue_capacity = 256;
    size_t output_queue_capacity = 1024;
    /// @brief Loop configuration. Fields with default values are auto-selected.
    loop::Config loop;
    /// @brief Additional node factories provided by the caller (e.g. the Driver's
    /// status module).
    /// This allows external code to register custom node types without the
    /// runtime needing a dedicated config field for each one.
    std::vector<std::shared_ptr<node::Factory>> factories;
    /// @brief Optional RT handle from the Manager. When set, the loop uses this
    /// handle's allocated core instead of auto-selecting one.
    std::shared_ptr<x::thread::rt::Handle> rt_handle;
    /// @brief the wall clock the runtime stamps its cycles from. Defaults to
    /// Timestamp::now when null.
    x::telem::NowFunc now;
    /// @brief receives the warnings that the time module's `format` raises, and one for
    /// each channel whose samples lose their fraction because its data type changed
    /// after the compile. Required.
    stl::time::Reporter report;
    /// @brief loop iterations and function calls that the program can run in one
    /// cycle. A cycle that runs more stops the runtime with errors::LOOP_BUDGET.
    std::int64_t loop_budget = wasm::DEFAULT_LOOP_BUDGET;
    /// @brief receives the active paths of the program at the end of its first cycle,
    /// and at the end of each cycle that changes them. Runs on the runtime thread.
    /// Optional.
    scheduler::ScopeHandler on_scopes;
    /// @brief bytes of guest memory that each node's batch call can take. A longer
    /// series runs in slices that fit.
    std::uint32_t batch_capacity = wasm::DEFAULT_BATCH_CAPACITY;
    /// @brief returns true when the cycle that just ran asked to stop the task. The
    /// runtime calls it on its thread after it pushes the outputs of each cycle, and
    /// on true closes its queues and ends without a wait for stop. Optional.
    std::function<bool()> exited;
    /// @brief makes avg, min, and max reduce by sample time, as a calculation does. See
    /// stl::math::Module.
    bool sample_time = false;
    /// @brief marks a program whose nodes take inputs that a join pairs by sample
    /// time. See wasm::ModuleConfig::inputs_joined.
    bool inputs_joined = false;
};

/// @brief callback invoked when a fatal error occurs in the runtime.
using ErrorHandler = std::function<void(const x::errors::Error &)>;

/// @brief the message of a warning of a skip.
constexpr auto SKIPPED_SAMPLES = "Skipped samples of a channel";

/// @brief returns the description of a warning that reader did not use the samples of
/// skip.
inline std::string
skipped_samples(const std::string &reader, const stl::channels::Skip &skip) {
    const auto key = std::to_string(skip.key);
    const auto name = skip.name.empty() ? "channel " + key : skip.name;
    return reader + " may have left out some samples of " + name +
           (skip.name.empty() ? "" : " (" + key + ")") +
           ", because their times did not arrive. The stored data is complete. Check "
           "the writer that gives the times of " +
           name + ".";
}

/// @brief the message of a warning that a unit conversion stopped at the bounds of its
/// type.
constexpr auto UNIT_OVERFLOW = "A value does not fit in its unit";

/// @brief returns the description of a warning that a unit conversion of reader stopped
/// at the bounds of its type. It holds no value, so it does not change in each cycle.
inline std::string unit_overflow(const std::string &reader) {
    return "A unit conversion in " + reader +
           " gave a value past the limit of its type, so it used the limit. Use a "
           "wider type, such as i64, or a larger unit.";
}

/// @brief returns the description of a warning that reader did not use the samples of
/// mix.
inline std::string
mixed_samples(const std::string &reader, const stl::channels::Mix &mix) {
    return reader + " left out samples of the " + mix.channel +
           ", because they are in " +
           (mix.from.empty() ? "a unit that" : mix.from + ", which") +
           " does not convert to " + mix.to +
           ". The stored data is complete. Check the unit of the writer that sends "
           "them.";
}

class Runtime {
    x::breaker::Breaker breaker;
    std::thread run_thread;
    std::shared_ptr<wasm::Module> mod;
    std::shared_ptr<state::State> state;
    std::shared_ptr<stl::channels::State> channels;
    std::unique_ptr<scheduler::Scheduler> scheduler;
    std::unique_ptr<loop::Loop> loop;
    /// @brief receives each cycle's stamp so the `now` WASM binding, which guest
    /// code calls without a node Context, returns the same value as everything else.
    std::shared_ptr<stl::time::Module> time_module;
    /// @brief stamps every cycle. It is the runtime's only clock: nodes and host
    /// functions read the stamp it produces instead of sampling their own.
    x::telem::MonoClock clock;
    x::queue::SPSC<x::telem::Frame> inputs;
    x::queue::SPSC<Output> outputs;
    /// @brief the used frames of outputs, which run_thread fills again.
    x::queue::SPSC<x::telem::Frame> used;
    /// @brief measures the elapsed time since run() started.
    x::telem::Stopwatch stopwatch;
    errors::Handler error_handler;
    stl::time::Reporter report;
    std::function<bool()> exited;

    /// @brief moves what the cycle at now wrote into out.
    /// @returns the highest timestamp it synthesized, or zero when it synthesized none.
    x::telem::Timestamp flush(x::telem::Frame &out, const x::telem::Timestamp now) {
        const auto highest = this->channels->flush_writes(out, now);
        this->state->clear_transients();
        return highest;
    }

    /// @brief warns of each channel whose samples now lose their fraction.
    void report_truncations() {
        for (const auto &t: this->channels->take_truncations())
            this->report(
                "Channel data type changed",
                "The " + t.channel + " now holds " + t.from.name() +
                    " samples, but the automation reads them as " + t.to.name() +
                    " and drops their fractions. Deploy the automation to read the "
                    "new type."
            );
    }

    /// @brief warns of each channel whose samples now do not convert to its unit.
    void report_mixes() {
        for (const auto &mix: this->channels->take_mixes())
            this->report(SKIPPED_SAMPLES, mixed_samples("The automation", mix));
    }

    /// @brief warns of each channel whose samples now lost their times.
    void report_skips() {
        for (const auto &skip: this->channels->take_skips())
            this->report(SKIPPED_SAMPLES, skipped_samples("The automation", skip));
    }

    /// @brief warns one time that a unit conversion stopped at the bounds of its type.
    void report_unit_overflow() {
        if (!this->state->take_unit_overflow()) return;
        this->report(UNIT_OVERFLOW, unit_overflow("the automation"));
    }

public:
    std::vector<types::ChannelKey> read_channels;
    std::vector<types::ChannelKey> write_channels;
    /// @brief the channels of each stored output group, in group order. The writer of
    /// the outputs declares them as its time groups.
    std::vector<std::vector<types::ChannelKey>> time_groups;
    /// @brief the type of each output, as the program was compiled for it. The writer
    /// of the outputs names these types.
    std::unordered_map<types::ChannelKey, x::telem::DataType> data_types;
    Runtime(
        const Config &cfg,
        std::shared_ptr<wasm::Module> mod,
        std::shared_ptr<state::State> state,
        std::shared_ptr<stl::channels::State> channels,
        std::unique_ptr<scheduler::Scheduler> scheduler,
        std::unique_ptr<loop::Loop> loop,
        std::shared_ptr<stl::time::Module> time_module,
        const std::vector<types::ChannelKey> &read_channels,
        std::vector<types::ChannelKey> write_channels,
        errors::Handler error_handler = errors::noop_handler
    ):
        breaker(cfg.breaker),
        mod(std::move(mod)),
        state(std::move(state)),
        channels(std::move(channels)),
        scheduler(std::move(scheduler)),
        loop(std::move(loop)),
        time_module(std::move(time_module)),
        clock(cfg.now),
        inputs(x::queue::SPSC<x::telem::Frame>(cfg.input_queue_capacity)),
        outputs(x::queue::SPSC<Output>(cfg.output_queue_capacity)),
        used(x::queue::SPSC<x::telem::Frame>(cfg.output_queue_capacity)),
        error_handler(std::move(error_handler)),
        report(cfg.report),
        exited(cfg.exited),
        read_channels(read_channels),
        write_channels(std::move(write_channels)) {}

    void run() {
        this->stopwatch.reset();
        x::thread::set_name("runtime");
        if (auto err = this->loop->start(); err) {
            LOG(ERROR) << "[arc.runtime] failed to start loop: " << err.message();
            this->error_handler(err);
            return;
        }
        if (!this->loop->watch(this->inputs.notifier())) {
            LOG(ERROR) << "[arc.runtime] failed to watch input notifier";
            this->error_handler(
                x::errors::Error(
                    x::errors::INTERNAL,
                    "The runtime failed to watch for input data."
                )
            );
            return;
        }
        auto timeout = x::telem::TimeSpan(0);
        node::Deadline deadline;
        // The first cycle runs at once as a timer tick, so that timers set their first
        // deadlines without a wait for input.
        bool started = false;
        while (this->breaker.running()) {
            auto wake_reason = loop::WakeReason::Timer;
            // Input that arrived after the last pop sent no signal, so it runs now.
            if (started && !this->inputs.prepare_wait())
                wake_reason = loop::WakeReason::Input;
            else if (started)
                wake_reason = this->loop->wait(this->breaker, timeout, deadline.span);
            started = true;
            const bool is_timer =
                (wake_reason == loop::WakeReason::Timer ||
                 wake_reason == loop::WakeReason::Timeout);
            x::telem::Frame frame;
            bool first = true;
            while (this->inputs.try_pop(frame) || first) {
                const auto elapsed = this->stopwatch.elapsed();
                // A due timer fires on any cycle, so steady input cannot starve it.
                const bool timer_tick = (first && is_timer) || elapsed >= deadline.at;
                first = false;
                this->channels->ingest(frame);
                this->channels->join_series();
                this->report_truncations();
                this->report_mixes();
                const node::Cycle cycle{
                    .now = this->clock.now(),
                    .elapsed = elapsed,
                    .reason = timer_tick ? node::RunReason::TimerTick
                                         : node::RunReason::ChannelInput
                };
                this->time_module->set_now(cycle.now);
                if (this->mod != nullptr) this->mod->reset_loop_budget();
                const auto reserved = this->scheduler->next(cycle);
                this->clock.advance(reserved);
                this->channels->set_reserved(reserved);
                // The node that ran out reported the error, so the runtime only stops.
                if (this->mod != nullptr && this->mod->loop_budget_used()) {
                    this->inputs.close();
                    return;
                }
                deadline = this->scheduler->next_deadline();
                Output out;
                if (this->used.try_pop(out.frame)) out.frame.clear();
                out.authority_changes = this->state->flush_authority_changes();
                this->channels->clear_reads(cycle.now);
                this->clock.advance(this->flush(out.frame, cycle.now));
                this->report_skips();
                this->report_unit_overflow();
                if ((!out.frame.empty() || !out.authority_changes.empty()) &&
                    (!this->outputs.push(std::move(out)))) {
                    if (this->outputs.closed()) break;
                    this->error_handler(
                        x::errors::Error(
                            errors::QUEUE_FULL_OUTPUT,
                            "The output queue is full, so the program dropped "
                            "output data."
                        )
                    );
                }
                // A consumer drains the closed outputs before it sees the close.
                if (this->exited && this->exited()) {
                    this->inputs.close();
                    this->outputs.close();
                    return;
                }
            }
            // The timeout counts from now, so that the work of the cycle does not delay
            // the wake.
            if (deadline.at == x::telem::TimeSpan::max())
                timeout = x::telem::TimeSpan(0);
            else
                timeout = std::max(
                    deadline.at - this->stopwatch.elapsed(),
                    x::telem::TimeSpan(1)
                );
        }
    }

    bool start() {
        if (this->breaker.running()) return false;
        this->inputs.reset();
        this->outputs.reset();
        this->mod->resume();
        this->breaker.start();
        this->run_thread = std::thread([this]() { this->run(); });
        return true;
    }

    /// @brief returns true from a start until the stop that follows it.
    [[nodiscard]] bool running() const { return this->breaker.running(); }

    /// @brief closes the output queue, unblocking any pending read() calls.
    /// Call this before stopping consumers of the output queue.
    void close_outputs() { this->outputs.close(); }

    bool stop() {
        if (!this->breaker.stop()) return false;
        this->mod->interrupt();
        this->loop->wake();
        this->run_thread.join();
        this->inputs.close();
        this->outputs.close();
        this->used.reset();
        (*this->channels).reset();
        this->state->reset();
        (*this->scheduler).reset();
        return true;
    }

    x::errors::Error write(x::telem::Frame frame) {
        if (this->inputs.closed())
            return x::errors::Error(errors::CLOSED, "The runtime is closed.");
        if (!this->inputs.push(std::move(frame))) {
            const auto err = x::errors::Error(
                errors::QUEUE_FULL_INPUT,
                "The input queue is full, so the program dropped input data."
            );
            this->error_handler(err);
            return err;
        }
        return x::errors::NIL;
    }

    bool read(Output &out) { return this->outputs.pop(out); }

    /// @brief gives back the frame of an output that the caller is done with. The
    /// runtime thread then frees or fills it, so the allocator lock of its memory stays
    /// on that thread. A normal thread that holds that lock can delay a real-time
    /// runtime. Call it only from the thread that calls read. When too many frames
    /// wait, it frees frame on the calling thread.
    void reuse(x::telem::Frame frame) { this->used.push(std::move(frame)); }

    /// @brief finds the times that the newest series of the channels can use. See
    /// stl::channels::State::use_times. Call it only on a runtime that is not started.
    [[nodiscard]] bool use_times(
        const std::vector<x::telem::GroupTime> &times,
        const std::span<const std::size_t> by_clock,
        std::vector<std::size_t> &used
    ) const {
        return this->channels->use_times(times, by_clock, used);
    }

    /// @brief returns and clears the channels whose samples lost their times, at most
    /// one for each channel until a stop. Call it only on a runtime that is not
    /// started.
    [[nodiscard]] std::vector<stl::channels::Skip> take_skips() {
        return this->channels->take_skips();
    }

    /// @brief returns and clears the channels whose samples do not convert to the unit
    /// that the program reads, at most one for each unit until a stop. Call it only on
    /// a runtime that is not started.
    [[nodiscard]] std::vector<stl::channels::Mix> take_mixes() {
        return this->channels->take_mixes();
    }

    /// @brief returns true one time after a unit conversion of the program stopped at
    /// the bounds of its type. Call it only on a runtime that is not started.
    [[nodiscard]] bool take_unit_overflow() {
        return this->state->take_unit_overflow();
    }

    /// @brief keeps the times of frame for samples that come later, with no cycle. Call
    /// it only on a runtime that is not started.
    void hold(const x::telem::Frame &frame) { this->channels->hold(frame); }

    /// @brief runs the program on frame on the caller's thread, one cycle after
    /// another until each series of frame had its cycle and a cycle writes nothing.
    /// Call it only on a runtime that is not started. A node error goes to the node
    /// error handler. A loop budget overrun ends the computation and discards what it
    /// wrote, and the next call runs again.
    /// @param frame the input. Its series move into the runtime.
    /// @returns the frame that the program wrote.
    x::telem::Frame compute(const x::telem::Frame &frame) {
        this->channels->ingest(frame);
        this->mod->resume();
        x::telem::Frame out;
        // A cycle takes one series of each input, and one that writes nothing can still
        // have taken samples that wait for another input.
        const auto least = this->channels->most_added();
        for (std::uint64_t cycles = 1;; cycles++) {
            const node::Cycle cycle{
                .now = this->clock.now(),
                .elapsed = this->stopwatch.elapsed(),
                .reason = node::RunReason::ChannelInput,
                .first = cycles == 1,
                .more = cycles < least,
            };
            this->time_module->set_now(cycle.now);
            this->mod->reset_loop_budget();
            this->clock.advance(this->scheduler->next(cycle));
            if (this->mod->loop_budget_used()) {
                x::telem::Frame discarded;
                this->channels->clear_reads(cycle.now);
                this->flush(discarded, cycle.now);
                return {};
            }
            const auto size = out.size();
            this->clock.advance(this->flush(out, cycle.now));
            if (out.size() == size && cycles >= least) {
                this->channels->clear_reads(cycle.now);
                return out;
            }
        }
    }
};

/// @brief Builds a per-channel authority vector from the static Authorities
/// in the IR. Maps channel keys to authority values and returns authorities
/// aligned with write_keys.
inline std::vector<x::control::Authority> build_authorities(
    const ir::Authorities &auth,
    const std::vector<types::ChannelKey> &write_keys
) {
    if (!auth.default_.has_value() && auth.channels.empty()) return {};
    std::vector<x::control::Authority> authorities(write_keys.size());
    for (size_t i = 0; i < write_keys.size(); i++)
        authorities[i] = auth.default_.has_value() ? *auth.default_ : DEFAULT_AUTHORITY;
    for (const auto &[key, value]: auth.channels) {
        for (size_t i = 0; i < write_keys.size(); i++) {
            if (write_keys[i] == key) {
                authorities[i] = value;
                break;
            }
        }
    }
    return authorities;
}

/// @brief builds a runtime for cfg.program. node_error_handler receives the errors that
/// nodes raise, along with the node. error_handler receives every other error.
inline std::pair<std::shared_ptr<Runtime>, x::errors::Error> load(
    const Config &cfg,
    errors::Handler error_handler = errors::noop_handler,
    scheduler::ErrorHandler node_error_handler = scheduler::noop_handler
) {
    if (!cfg.report)
        return {
            nullptr,
            x::errors::Error(x::errors::VALIDATION, "The runtime needs a reporter.")
        };
    if (auto err = scheduler::validate(cfg.program.root); err) return {nullptr, err};
    std::set<types::ChannelKey> reads;
    std::set<types::ChannelKey> writes;
    for (const auto &n: cfg.program.nodes) {
        const auto read_keys = std::views::keys(n.channels.read);
        reads.insert(read_keys.begin(), read_keys.end());
        const auto write_keys = std::views::keys(n.channels.write);
        writes.insert(write_keys.begin(), write_keys.end());
    }
    for (const auto &[key, val]: cfg.program.authorities.channels)
        writes.insert(key);

    // A program can read a channel that it writes, and it needs one digest of it.
    auto named = reads;
    named.insert(writes.begin(), writes.end());
    auto [digests, state_err] = cfg.retrieve_channels({named.begin(), named.end()});
    if (state_err) return {nullptr, state_err};
    std::unordered_map<types::ChannelKey, x::telem::DataType> data_types;
    for (const auto &d: digests)
        if (writes.contains(d.key)) data_types.emplace(d.key, d.data_type);

    auto groups = stl::channels::create_groups(
        digests,
        writes,
        stl::channels::merged_groups(cfg.program)
    );
    auto channel_st = std::make_shared<stl::channels::State>(digests, groups);
    auto str_st = std::make_shared<stl::strings::State>();
    auto series_st = std::make_shared<stl::series::State>();

    auto var_st = std::make_shared<stl::stateful::Variables>();

    auto [state, open_err] = state::State::open(cfg.program, str_st, series_st, var_st);
    if (open_err) return {nullptr, open_err};

    auto time_module = std::make_shared<stl::time::Module>(
        str_st,
        channel_st,
        cfg.report
    );
    std::vector<std::shared_ptr<stl::Module>> stl_modules = {
        std::make_shared<stl::channels::Module>(channel_st, str_st),
        std::make_shared<stl::stateful::Module>(var_st, series_st, str_st),
        std::make_shared<stl::series::Module>(series_st, str_st),
        std::make_shared<stl::strings::Module>(str_st),
        std::make_shared<stl::math::Module>(cfg.sample_time),
        time_module,
        std::make_shared<stl::error::Module>(error_handler),
        std::make_shared<stl::constant::Module>(),
        std::make_shared<stl::control::Module>(state),
        std::make_shared<stl::stable::Module>(),
        std::make_shared<stl::selector::Module>(),
        std::make_shared<stl::variable::Module>(),
    };

    // External factories that are also stl::Modules get bind_to here;
    // StateConsumer opt-ins receive str_state first.
    for (const auto &f: cfg.factories) {
        if (auto m = std::dynamic_pointer_cast<stl::Module>(f)) {
            if (auto sc = std::dynamic_pointer_cast<stl::strings::StateConsumer>(m))
                sc->set_str_state(str_st);
            stl_modules.push_back(m);
        }
    }

    wasm::ModuleConfig module_cfg{
        .program = cfg.program,
        .modules = stl_modules,
        .strings = str_st,
        .series = series_st,
        .channels = channel_st,
        .loop_budget = cfg.loop_budget,
        .batch_capacity = cfg.batch_capacity,
        .inputs_joined = cfg.inputs_joined,
    };
    auto [mod, mod_err] = wasm::Module::open(module_cfg);
    if (mod_err) return {nullptr, mod_err};

    std::vector<std::shared_ptr<node::Factory>> factories;
    factories.push_back(std::make_shared<wasm::Factory>(mod));
    for (auto &m: stl_modules)
        factories.push_back(m);
    for (const auto &f: cfg.factories)
        factories.push_back(f);
    node::MultiFactory fact(factories);

    std::unordered_map<std::string, std::unique_ptr<node::Node>> nodes;
    const ir::IR &prog = cfg.program;
    for (const auto &mod_node: cfg.program.nodes) {
        auto [node_state, node_state_err] = state->node(mod_node.key);
        if (node_state_err) return {nullptr, node_state_err};
        auto [node, err] = fact.create(
            node::Config(prog, mod_node, std::move(node_state))
        );
        if (err) return {nullptr, err};
        nodes[mod_node.key] = std::move(node);
    }
    const auto loop_cfg = cfg.loop.apply_defaults(time_module->shortest_span());
    auto sched = std::make_unique<scheduler::Scheduler>(
        cfg.program,
        nodes,
        std::move(node_error_handler),
        cfg.on_scopes
    );
    auto loop = loop::create(loop_cfg, cfg.rt_handle);
    auto rt = std::make_shared<Runtime>(
        cfg,
        std::move(mod),
        state,
        channel_st,
        std::move(sched),
        std::move(loop),
        time_module,
        std::vector(reads.begin(), reads.end()),
        std::vector(writes.begin(), writes.end()),
        std::move(error_handler)
    );
    rt->time_groups = std::move(groups);
    rt->data_types = std::move(data_types);
    return {rt, x::errors::NIL};
}
}
