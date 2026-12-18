// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <exception>
#include <memory>
#include <mutex>
#include <optional>
#include <ranges>
#include <set>
#include <string>
#include <thread>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <variant>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/arc/arc.h"
#include "client/cpp/arc/task/json.gen.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/json.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/json/json.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/uuid/uuid.h"

#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/loop/loop.h"
#include "arc/cpp/runtime/runtime.h"
#include "arc/cpp/runtime/state/state.h"
#include "driver/arc/blocked.h"
#include "driver/arc/calculator.h"
#include "driver/arc/late.h"
#include "driver/arc/program/program.h"
#include "driver/arc/ranges/ranges.h"
#include "driver/arc/status/status.h"
#include "driver/arc/units.h"
#include "driver/bypass/pipeline/factory.h"
#include "driver/common/common.h"
#include "driver/common/last_stored.h"
#include "driver/common/status.h"
#include "driver/common/units.h"
#include "driver/control/state.h"
#include "driver/errors/errors.h"
#include "driver/pipeline/acquisition.h"
#include "driver/pipeline/control.h"
#include "driver/task/task.h"

namespace driver::arc {
/// @brief the separator between the keys of a scope path in a status message.
inline const std::string PATH_SEPARATOR = " › ";

/// @brief returns the status message and description that show the active top-level
/// scopes of a program.
inline std::pair<std::string, std::string>
scope_text(const synnax::arc::task::StatusData &data) {
    if (data.scopes.empty())
        return {"Idle", "No sequence or stage runs. A trigger can start one."};
    std::vector<std::string> paths;
    paths.reserve(data.scopes.size());
    for (const auto &sc: data.scopes)
        paths.push_back(x::strings::join(sc.path, PATH_SEPARATOR));
    return {"Running " + x::strings::join(paths, ", "), ""};
}

/// @brief the description of the status that an exit call writes.
inline const std::string EXIT_DESCRIPTION = "The program stopped the task.";

/// @brief the variant, message, and description of the status that e asks for.
struct ExitStatus {
    std::string variant;
    std::string message;
    std::string description;
};

/// @brief returns the final task status that e asks for. An empty field takes its
/// default, and an unknown variant becomes an error.
inline ExitStatus exit_status(const program::Exit &e) {
    ExitStatus s{
        .variant = e.variant,
        .message = e.message.empty() ? "Stopped task" : e.message,
        .description = EXIT_DESCRIPTION,
    };
    if (s.variant.empty()) {
        s.variant = synnax::status::VARIANT_SUCCESS;
        return s;
    }
    for (const auto *v:
         {synnax::status::VARIANT_SUCCESS,
          synnax::status::VARIANT_INFO,
          synnax::status::VARIANT_WARNING,
          synnax::status::VARIANT_ERROR,
          synnax::status::VARIANT_LOADING,
          synnax::status::VARIANT_DISABLED})
        if (s.variant == v) return s;
    s.description = "The program stopped the task with the unknown variant \"" +
                    s.variant + "\".";
    s.variant = synnax::status::VARIANT_ERROR;
    return s;
}

/// @brief returns the digest of ch that an Arc runtime loads.
inline ::arc::stl::channels::Digest digest_of(const synnax::channel::Channel &ch) {
    return {
        .key = ch.key,
        .data_type = ch.data_type,
        .is_virtual = ch.is_virtual,
        .name = ch.name,
        .unit = ch.unit_key,
        .units = ch.units.value_or(
            std::unordered_map<synnax::channel::UnitKey, std::string>{}
        ),
    };
}

/// @brief the compiled program of an automation and the calculations it reads.
struct Compiled {
    ::arc::program::Program program;
    /// @brief the unit that the program takes each of its channels in.
    UnitUses units;
    /// @brief the calculated channels that the program reads, dependencies first.
    std::vector<synnax::arc::Calculation> calculations;
};

/// @brief retrieves and compiles the automation with the given key, and the calculated
/// channels that its program reads.
inline std::pair<Compiled, x::errors::Error>
retrieve_automation(const synnax::Synnax &client, const x::uuid::UUID &key) {
    auto [arc_data, err] = client.arcs.retrieve(
        key,
        synnax::arc::RetrieveOptions{.include_program = true}
    );
    if (err) return {{}, err};
    auto *automation = std::get_if<synnax::arc::AutomationArc>(&arc_data);
    if (automation == nullptr)
        return {
            {},
            x::errors::Error(
                x::errors::VALIDATION,
                "Modules cannot be deployed independently. Import \"" +
                    synnax::arc::base(arc_data).name + "\" from an automation instead."
            )
        };
    if (!automation->program.has_value())
        return {
            {},
            x::errors::Error(x::errors::INTERNAL, "The Arc program is not compiled.")
        };
    std::set<synnax::channel::Key> reads;
    for (const auto &n: automation->program->nodes) {
        const auto keys = std::views::keys(n.channels.read);
        reads.insert(keys.begin(), keys.end());
    }
    auto [calcs, calcs_err] = client.arcs.calculations({reads.begin(), reads.end()});
    if (calcs_err) return {{}, calcs_err};
    return {
        Compiled{
            .program = std::move(*automation->program),
            .units = std::move(automation->program_units),
            .calculations = std::move(calcs.calculations),
        },
        x::errors::NIL,
    };
}

/// @brief configuration for an arc runtime task.
struct TaskConfig : ::synnax::task::PersistConfig {
    x::uuid::UUID arc_key;
    ::arc::program::Program program;
    /// @brief the unit that the program takes each of its channels in.
    UnitUses units;
    /// @brief the calculated channels that the program reads, dependencies first.
    std::vector<synnax::arc::Calculation> calculations;
    ::arc::runtime::loop::Config loop;
    /// @brief loop iterations and function calls that the program can run in one
    /// cycle. Not read from the task's JSON config.
    std::int64_t loop_budget = ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET;
    /// @brief bytes of guest memory that each node's batch call can take. Not read from
    /// the task's JSON config.
    std::uint32_t batch_capacity = ::arc::runtime::wasm::DEFAULT_BATCH_CAPACITY;
    /// @brief how long to wait after a calculated channel changes before loading the
    /// calculations again. A Driver setting, not read from the task's JSON config.
    x::telem::TimeSpan reload_delay = 100 * x::telem::MILLISECOND;

    TaskConfig(TaskConfig &&other) noexcept:
        ::synnax::task::PersistConfig(std::move(other)),
        arc_key(other.arc_key),
        program(std::move(other.program)),
        units(std::move(other.units)),
        calculations(std::move(other.calculations)),
        loop(other.loop),
        loop_budget(other.loop_budget),
        batch_capacity(other.batch_capacity),
        reload_delay(other.reload_delay) {}

    TaskConfig(const TaskConfig &) = delete;
    const TaskConfig &operator=(const TaskConfig &) = delete;

    explicit TaskConfig(x::json::Parser &parser):
        ::synnax::task::PersistConfig(::synnax::task::PersistConfig::parse(parser)),
        arc_key(parser.field<x::uuid::UUID>("arc_key")),
        loop(parser) {}

    static std::pair<TaskConfig, x::errors::Error>
    parse(const std::shared_ptr<synnax::Synnax> &client, x::json::Parser &parser) {
        auto cfg = TaskConfig(parser);
        if (!parser.ok()) return {std::move(cfg), parser.error()};
        auto [compiled, err] = retrieve_automation(*client, cfg.arc_key);
        if (err) return {std::move(cfg), err};
        cfg.program = std::move(compiled.program);
        cfg.units = std::move(compiled.units);
        cfg.calculations = std::move(compiled.calculations);
        return {std::move(cfg), x::errors::NIL};
    }
};

/// @brief arc runtime task that manages both read and write pipelines.
class Task final : public task::Task {
    /// @brief guards state, opening, and pending_starts, which the command, pipeline,
    /// runtime, and outbox threads all touch. Declared first, so it outlives the
    /// threads that report to it.
    std::mutex state_mu;
    common::StatusHandler state;
    /// @brief allocates the RT core of each run. Null for a loop that runs unpinned.
    std::shared_ptr<x::thread::rt::Manager> rt_manager;
    x::thread::rt::Config rt_config;
    /// @brief the RT core of the run. The loop holds the handle from load, and the task
    /// fills it at each start and releases it at each stop, so a task built beside a
    /// running one takes no core.
    std::shared_ptr<x::thread::rt::Handle> rt_handle;
    /// @brief computes calculated channels, on the control thread and on timer_thread.
    Calculator calculator;
    /// @brief guards calculator while the control pipeline runs, wakes_at, and
    /// timer_closed. Only timer_thread competes with the control thread for it.
    std::mutex compute_mu;
    /// @brief the time of Calculator::now at which a calculation has an output to make
    /// with no further sample, or none.
    std::optional<std::int64_t> wakes_at;
    /// @brief true once the task closes, which ends timer_thread.
    bool timer_closed = false;
    /// @brief wakes timer_thread when wakes_at changes or the task closes.
    std::condition_variable timer_cv;
    /// @brief computes at wakes_at. It starts with the first wakes_at.
    std::thread timer_thread;
    /// @brief guards reloaded and retired.
    std::mutex reload_mu;
    /// @brief a calculator to swap in before the next compute.
    std::unique_ptr<Calculator> reloaded;
    /// @brief true while reloaded holds a calculator. Lets the control thread skip
    /// reload_mu on each frame.
    std::atomic<bool> has_reloaded = false;
    /// @brief the calculator that a swap replaced, which the reload thread destroys
    /// so that the control thread does not.
    std::unique_ptr<Calculator> retired;
    /// @brief true from a start until the runtime starts, or until the start fails or
    /// a stop ends it.
    bool opening = false;
    /// @brief the calls of halt() in progress. The pipeline thread and a stop command
    /// can halt at once. The runtime must not start during one. Requires state_mu.
    std::size_t halts = 0;
    /// @brief true if the writer failed to open for the last start. Requires state_mu.
    bool start_failed = false;
    /// @brief wakes the control thread when opening or halts changes.
    std::condition_variable opening_cv;
    /// @brief the start commands to answer once the runtime starts.
    std::vector<std::string> pending_starts;
    /// @brief the active top-level scopes of the program, or nullopt before its first
    /// cycle in this run. Requires state_mu.
    std::optional<synnax::arc::task::StatusData> scopes;
    /// @brief guards pending_answer, pending_scopes, pending_blocked, and
    /// status_closed.
    std::mutex status_mu;
    /// @brief wakes status_thread when a status waits or the task closes.
    std::condition_variable status_cv;
    /// @brief true from a start of the runtime until status_thread answers the pending
    /// starts.
    bool pending_answer = false;
    /// @brief the latest scopes that the runtime reported, until status_thread takes
    /// them.
    std::optional<synnax::arc::task::StatusData> pending_scopes;
    /// @brief the latest warning for blocked writes, until status_thread takes it.
    std::optional<common::Warning> pending_blocked;
    /// @brief true once the task closes, which ends status_thread.
    bool status_closed = false;
    /// @brief answers the starts, and shows the scopes and blocked writes that other
    /// threads report, so those threads never wait on a status write.
    std::thread status_thread;
    /// @brief serializes start and stop commands with the stop of an exit call.
    std::mutex lifecycle_mu;
    /// @brief the exit that the program of the current run asks for. Only the runtime
    /// thread touches it while the runtime runs.
    std::shared_ptr<program::ExitState>
        exit_state = std::make_shared<program::ExitState>();
    /// @brief true from an exit call, or from a failure of the acquisition pipeline,
    /// until its stop ends or a stop command cancels it. Only the owner of the pending
    /// stop runs halt() for it. Requires state_mu.
    bool exiting = false;
    /// @brief true once the source reads every output of a closed runtime. Requires
    /// state_mu.
    bool drained = false;
    /// @brief wakes exit_thread when exiting or drained changes.
    std::condition_variable exit_cv;
    /// @brief stops the task for an exit call, since the runtime thread cannot stop
    /// itself.
    std::thread exit_thread;
    /// @brief the task is ending, so a late report must not reach the runtime.
    bool closed = false;
    // Declared after state, so the status module stops its reports before state ends.
    std::shared_ptr<::arc::runtime::Runtime> runtime;
    /// @brief counts the samples that the Core does not stream for their time. Null
    /// when the program writes no channel. Declared before acquisition, whose thread
    /// uses it.
    std::unique_ptr<late::Counter> late;
    std::unique_ptr<pipeline::Acquisition> acquisition;
    /// @brief the write channels that other writers control, or null when the Driver
    /// has no control state.
    std::unique_ptr<blocked::Tracker> blocked;
    std::unique_ptr<pipeline::Control> control;
    /// @brief the keys of the channels that carry the changes that can change the
    /// calculations.
    struct Signals {
        synnax::channel::Channel channel_set;
        synnax::channel::Channel channel_delete;
        synnax::channel::Channel calculation_set;
    };
    class Reloader;
    /// @brief loads the calculations again when they change.
    std::unique_ptr<Reloader> reloader;
    /// @brief streams the channel and calculation changes that ask the reloader for a
    /// reload.
    std::unique_ptr<pipeline::Control> watch;

    /// @brief sends a warning while the runtime runs. Drops a report that comes after a
    /// stop, such as a late outbox result, so it does not replace the stopped status.
    void
    warn_while_running(const std::string &message, const std::string &description) {
        std::lock_guard lock(this->state_mu);
        if (!this->closed && this->runtime->running())
            this->state.send_warning(message, description);
    }

    /// @brief swaps in the reloaded calculator, if there is one. A restore can take it
    /// back after has_reloaded was read, so this checks again under reload_mu.
    void swap_reloaded() {
        std::lock_guard lock(this->reload_mu);
        if (this->reloaded == nullptr) return;
        std::swap(this->calculator, *this->reloaded);
        this->retired = std::move(this->reloaded);
        this->has_reloaded.store(false, std::memory_order_release);
    }

    /// @brief computes the calculations of frame and gives frame to the runtime.
    /// Requires compute_mu.
    x::errors::Error compute(x::telem::Frame frame) {
        if (this->has_reloaded.load(std::memory_order_acquire)) this->swap_reloaded();
        this->calculator.compute(frame);
        if (const auto at = this->calculator.wakes_at(); at != this->wakes_at) {
            this->wakes_at = at;
            if (!this->timer_thread.joinable())
                this->timer_thread = std::thread([this] { this->run_timer(); });
            this->timer_cv.notify_one();
        }
        if (frame.empty() && !frame.has_times()) return x::errors::NIL;
        const auto err = this->runtime->write(std::move(frame));
        // A runtime that stopped itself already reported why, so the frame drops.
        if (err.matches(::arc::runtime::errors::CLOSED)) return x::errors::NIL;
        return err;
    }

    /// @brief computes with an empty frame at each wakes_at until the task closes.
    void run_timer() {
        std::unique_lock lock(this->compute_mu);
        while (!this->timer_closed) {
            if (!this->wakes_at.has_value()) {
                this->timer_cv.wait(lock);
                continue;
            }
            const auto left = *this->wakes_at - Calculator::now();
            if (left > 0) {
                this->timer_cv.wait_for(lock, std::chrono::nanoseconds(left));
                continue;
            }
            // The compute sets the next one.
            this->wakes_at.reset();
            try {
                if (const auto err = this->compute(x::telem::Frame()))
                    LOG(ERROR) << "[arc] failed to write a calculation: " << err;
            } catch (const std::exception &e) {
                LOG(ERROR) << "[arc] failed to compute a calculation: " << e.what();
                this->warn_while_running("Failed to compute a calculation", e.what());
            }
        }
    }

    /// @brief answers every pending start with the current status. Requires state_mu.
    void answer_pending_starts() {
        for (const auto &key: this->pending_starts)
            this->state.send_start(key);
        this->pending_starts.clear();
    }

    /// @brief answers the pending starts of a runtime that started. Does nothing while
    /// a start waits for its runtime, or during a halt. Requires state_mu.
    void answer_started() {
        if (!this->opening && this->halts == 0) this->answer_pending_starts();
    }

    /// @brief shows the active scopes in the status of a task that runs, once its
    /// starts are answered. Requires state_mu.
    void send_scopes() {
        if (!this->scopes.has_value() || !this->pending_starts.empty()) return;
        const auto [message, description] = scope_text(*this->scopes);
        this->state.send_running(
            message,
            description,
            this->scopes->to_json().get<x::json::json::object_t>()
        );
    }

    /// @brief hands the active paths of the program to status_thread. Runs on the
    /// runtime thread, and never blocks on a status write.
    void set_scopes(const std::vector<::arc::runtime::scheduler::Path> &paths) {
        synnax::arc::task::StatusData data;
        for (const auto &p: paths)
            data.scopes.push_back({.path = p});
        {
            std::lock_guard lock(this->status_mu);
            this->pending_scopes = std::move(data);
        }
        this->status_cv.notify_one();
    }

    /// @brief hands the warning for blocked writes to status_thread. Never blocks on a
    /// status write.
    void set_blocked(common::Warning warning) {
        {
            std::lock_guard lock(this->status_mu);
            this->pending_blocked = std::move(warning);
        }
        this->status_cv.notify_one();
    }

    /// @brief shows each pending status until the task closes.
    void run_status() {
        std::unique_lock lock(this->status_mu);
        while (true) {
            this->status_cv.wait(lock, [this] {
                return this->status_closed || this->pending_answer ||
                       this->pending_scopes.has_value() ||
                       this->pending_blocked.has_value();
            });
            if (this->status_closed) return;
            const auto answer = std::exchange(this->pending_answer, false);
            auto data = std::exchange(this->pending_scopes, std::nullopt);
            auto blocked = std::exchange(this->pending_blocked, std::nullopt);
            lock.unlock();
            if (answer) {
                std::lock_guard state_lock(this->state_mu);
                // A stop and a new start can come before this answer.
                this->answer_started();
                this->send_scopes();
            }
            if (blocked.has_value())
                this->state.set_background_warning(
                    common::Background::CoreWait,
                    *blocked
                );
            if (data.has_value()) {
                std::lock_guard state_lock(this->state_mu);
                this->scopes = std::move(*data);
                this->send_scopes();
            }
            lock.lock();
        }
    }

    /// @brief source that reads output data from the arc runtime.
    class Source final : public pipeline::Source {
        Task &task;

    public:
        explicit Source(Task &task): task(task) {}

        x::errors::Error read(
            x::breaker::Breaker &breaker,
            x::telem::Frame &fr,
            pipeline::Authorities &authorities
        ) override {
            ::arc::runtime::Output out;
            if (!this->task.runtime->read(out)) {
                {
                    std::lock_guard lock(this->task.state_mu);
                    this->task.drained = true;
                }
                this->task.exit_cv.notify_all();
                return errors::NOMINAL_SHUTDOWN_ERROR;
            }
            fr = std::move(out.frame);
            // A cycle can mix changes with and without a channel, so a change without
            // one sets each write channel, and every authority has a key.
            for (const auto &c: out.authority_changes) {
                if (c.channel_key.has_value()) {
                    authorities.keys.push_back(*c.channel_key);
                    authorities.authorities.push_back(c.authority);
                    continue;
                }
                for (const auto key: this->task.runtime->write_channels) {
                    authorities.keys.push_back(key);
                    authorities.authorities.push_back(c.authority);
                }
            }
            if (this->task.blocked != nullptr && !authorities.empty() &&
                !authorities.validate())
                this->task.blocked->set_authorities(authorities);
            return x::errors::NIL;
        }

        x::telem::Frame reuse(x::telem::Frame used) override {
            if (used.series != nullptr) this->task.runtime->reuse(std::move(used));
            return {};
        }

        void writer_opened() override {
            {
                std::lock_guard lock(this->task.state_mu);
                if (this->task.halts > 0) return;
                if (this->task.blocked != nullptr) this->task.blocked->start();
            }
            this->task.start_runtime();
        }

        // An Arc runs through an outage, so it also starts in one.
        void waiting_for_core(const x::errors::Error &) override {
            this->task.start_runtime();
        }

        void stopped_with_err(const x::errors::Error &err) override {
            bool exiting = false;
            bool opening = false;
            {
                std::lock_guard lock(this->task.state_mu);
                opening = this->task.opening;
                if (opening) {
                    this->task.state.error(err, "Failed to start task");
                    this->task.start_failed = true;
                } else {
                    this->task.state.error(err, "Failed to run Arc program");
                    this->task.drained = true;
                    exiting = std::exchange(this->task.exiting, true);
                }
            }
            if (opening) {
                // The halt answers the pending starts with err.
                this->task.halt();
                return;
            }
            // The source writes no more outputs, so a pending exit stops the task and
            // reports err. This thread cannot take lifecycle_mu, so it must not halt
            // beside the exit.
            if (exiting) {
                this->task.exit_cv.notify_all();
                return;
            }
            this->task.stop("", true);
        }
    };

    /// @brief sink that receives input data from Synnax.
    class Sink final : public pipeline::Sink {
        Task &task;

    public:
        explicit Sink(Task &task): task(task) {}

        x::errors::Error write(x::telem::Frame &frame) override {
            if (frame.empty() && !frame.has_times()) return x::errors::NIL;
            std::lock_guard lock(this->task.compute_mu);
            return this->task.compute(std::move(frame));
        }

        // The start status and the runtime wait for the streamer. A client can then
        // send commands at once, and the program reads its own first writes. The wait
        // for the writer leaves the first frames in the streamer until the runtime can
        // take them.
        void opened() override {
            this->task.open_writer();
            {
                std::unique_lock lock(this->task.state_mu);
                this->task.opening_cv.wait(lock, [this] {
                    return !this->task.opening || this->task.halts > 0;
                });
            }
            if (this->task.reloader) this->task.reloader->retry();
        }

        void stopped_with_err(const x::errors::Error &err) override {
            std::lock_guard lock(this->task.state_mu);
            const std::string message = "Failed to stream commands to the Arc program";
            if (!this->task.opening) {
                this->task.state.send_error(err, message);
                return;
            }
            this->task.state.error(err, message);
            this->task.opening = false;
            this->task.answer_pending_starts();
        }
    };

    /// @brief loads the calculations again on its own thread, so the control thread
    /// never waits on the Core. Requests that come within the reload delay of each
    /// other load once.
    class Reloader {
        Task &task;
        std::shared_ptr<synnax::Synnax> client;
        x::uuid::UUID arc_key;
        ::arc::runtime::Config cfg;
        Calculator::Hooks hooks;
        /// @brief the unit that the Arc takes each of its channels in.
        UnitUses units;
        x::telem::TimeSpan delay;
        /// @brief guards watched, failed, requested, running, and thread.
        mutable std::mutex mu;
        std::condition_variable cv;
        /// @brief the channels whose change or delete reloads the calculations. It
        /// only grows, so that a calculation the Core leaves out stays watched.
        std::set<::arc::types::ChannelKey> watched;
        /// @brief true if the last reload failed on a transient error, so that the next
        /// open of the control pipeline retries it.
        bool failed = false;
        bool requested = false;
        /// @brief true once a reload found a deleted calculated channel that the Arc
        /// reads, until a reload finds them all. Used only on the reload thread.
        bool deferred = false;
        bool running = false;
        std::thread thread;
        /// @brief the calculations last loaded.
        x::json::json loaded;
        /// @brief each calculated channel last loaded and the channels it reads.
        std::vector<
            std::pair<::arc::types::ChannelKey, std::set<::arc::types::ChannelKey>>>
            dependencies;
        /// @brief the channels that the control pipeline streams.
        std::vector<::arc::types::ChannelKey> streamed;

        void run() {
            std::unique_lock lock(this->mu);
            while (true) {
                this->cv.wait(lock, [this] {
                    return this->requested || !this->running;
                });
                if (!this->running) return;
                this->cv.wait_for(lock, this->delay.chrono(), [this] {
                    return !this->running;
                });
                if (!this->running) return;
                this->requested = false;
                lock.unlock();
                const auto err = this->reload();
                if (err) {
                    std::lock_guard state_lock(this->task.state_mu);
                    this->task.state.send_warning(
                        "Failed to reload calculations",
                        "The Arc keeps its previous calculations. " + err.data()
                    );
                }
                lock.lock();
                this->failed = false;
                if (err) {
                    const auto kind = synnax::errors::classify(err);
                    this->failed = kind == synnax::errors::Kind::TRANSIENT ||
                                   kind == synnax::errors::Kind::INTERRUPTED;
                }
            }
        }

        /// @returns an error if the channel key, which the running Arc reads, was
        /// deleted. The Core compiles the Arc before its calculations, so a delete
        /// between the two, or a new channel with the same name, can leave the
        /// calculation out of a program that still compiles.
        [[nodiscard]] x::errors::Error
        check_read(const ::arc::types::ChannelKey key) const {
            const auto err = this->client->channels.retrieve(key).second;
            if (err.matches(x::errors::NOT_FOUND))
                return x::errors::Error(
                    x::errors::VALIDATION,
                    "The Arc reads a deleted channel. Deploy the Arc again."
                );
            return err;
        }

        /// @returns an error if the Arc, or a calculation in next, still needs a
        /// calculation that the Core left out, as the Core keeps computing its last
        /// good version. A calculation whose channel, or a channel it reads, was
        /// deleted can go, unless the Arc reads its deleted channel.
        [[nodiscard]] x::errors::Error check_dropped(const Calculator &next) const {
            const auto &arc_reads = this->task.runtime->read_channels;
            const std::set arc_reads_set(arc_reads.begin(), arc_reads.end());
            std::set needed(arc_reads.begin(), arc_reads.end());
            std::set<::arc::types::ChannelKey> kept;
            for (const auto &[key, reads]: next.dependencies()) {
                kept.insert(key);
                needed.insert(reads.begin(), reads.end());
            }
            std::set<::arc::types::ChannelKey> gone;
            for (const auto &[key, reads]: this->dependencies) {
                if (kept.contains(key)) continue;
                const auto drop = [&]() -> x::errors::Error {
                    if (arc_reads_set.contains(key))
                        if (const auto read_err = this->check_read(key))
                            return read_err;
                    gone.insert(key);
                    return x::errors::NIL;
                };
                if (std::ranges::any_of(reads, [&](const auto k) {
                        return gone.contains(k);
                    })) {
                    if (const auto drop_err = drop()) return drop_err;
                    continue;
                }
                std::vector keys(reads.begin(), reads.end());
                keys.push_back(key);
                const auto [channels, err] = this->client->channels.retrieve(keys);
                if (err.matches(x::errors::NOT_FOUND)) {
                    if (const auto drop_err = drop()) return drop_err;
                    continue;
                }
                if (err) return err;
                if (needed.contains(key))
                    return x::errors::Error(
                        x::errors::VALIDATION,
                        "The Core cannot compute " + channels.back().name +
                            ". Fix its expression."
                    );
            }
            return x::errors::NIL;
        }

        /// @brief takes back the calculator that reload handed over, and puts back the
        /// calculator for the channels that the control pipeline still streams:
        /// previous, the one that reload replaced before the control thread took it,
        /// or else the one that the control thread replaced.
        void restore(std::unique_ptr<Calculator> previous) {
            std::unique_ptr<Calculator> dropped;
            std::lock_guard lock(this->task.reload_mu);
            const auto taken = !this->task.has_reloaded.load(std::memory_order_acquire);
            if (previous != nullptr) {
                dropped = taken ? std::move(this->task.retired)
                                : std::move(this->task.reloaded);
                this->task.reloaded = std::move(previous);
            } else if (taken)
                this->task.reloaded = std::move(this->task.retired);
            else
                dropped = std::move(this->task.reloaded);
            this->task.has_reloaded.store(
                this->task.reloaded != nullptr,
                std::memory_order_release
            );
        }

        /// @returns a NOT_FOUND error if a calculated channel that the Arc reads was
        /// deleted.
        [[nodiscard]] x::errors::Error check_reads() const {
            std::vector<synnax::channel::Key> keys;
            for (const auto key: this->task.runtime->read_channels)
                if (std::ranges::any_of(this->dependencies, [&](const auto &dep) {
                        return dep.first == key;
                    }))
                    keys.push_back(key);
            if (keys.empty()) return x::errors::NIL;
            return this->client->channels.retrieve(keys).second;
        }

        x::errors::Error reload() {
            auto [compiled, err] = retrieve_automation(*this->client, this->arc_key);
            if (err) return err;
            auto loaded = x::json::to_array(compiled.calculations);
            if (loaded == this->loaded) return x::errors::NIL;
            const auto reads_err = this->check_reads();
            if (!reads_err.matches(x::errors::NOT_FOUND))
                this->deferred = false;
            else if (!this->deferred) {
                // The Core compiled the Arc before the delete of a channel that it
                // reads, so its calculations leave that channel out. The next reload
                // finds the Core's answer once it settles.
                this->deferred = true;
                std::lock_guard lock(this->mu);
                this->requested = true;
                return x::errors::NIL;
            }
            if (reads_err) return reads_err;
            auto [calc, load_err] = Calculator::load(
                compiled.calculations,
                this->cfg,
                this->hooks,
                this->units
            );
            if (load_err) return load_err;
            if (const auto drop_err = this->check_dropped(calc)) return drop_err;
            auto streamed = calc.streamed(this->task.runtime->read_channels);
            auto dependencies = calc.dependencies();
            const auto channels = calc.channels();
            // A channel that the Arc streams already keeps the unit that it has.
            std::vector<::arc::types::ChannelKey> added;
            std::ranges::set_difference(
                streamed,
                this->streamed,
                std::back_inserter(added)
            );
            synnax::framer::Units units;
            if (!added.empty()) {
                auto [added_channels, units_err] = this->client->channels.retrieve(
                    added
                );
                if (units_err) return units_err;
                use_units(
                    added_channels,
                    streamed_units(added_channels, this->units, compiled.calculations)
                );
                units = common::units_of(added_channels);
            }
            // The calculator goes out before the channels change, so that a frame of
            // the new channels never reaches the old calculator.
            std::unique_ptr<Calculator> retired;
            std::unique_ptr<Calculator> unused;
            {
                std::lock_guard lock(this->task.reload_mu);
                retired = std::move(this->task.retired);
                unused = std::move(this->task.reloaded);
                this->task.reloaded = std::make_unique<Calculator>(std::move(calc));
                this->task.has_reloaded.store(true, std::memory_order_release);
            }
            if (streamed != this->streamed) {
                if (const auto set_err = this->task.control
                                             ->set_channels(streamed, units)) {
                    this->restore(std::move(unused));
                    return set_err;
                }
                this->streamed = std::move(streamed);
            }
            this->loaded = std::move(loaded);
            this->dependencies = std::move(dependencies);
            std::lock_guard lock(this->mu);
            this->watched.insert(channels.begin(), channels.end());
            return x::errors::NIL;
        }

    public:
        Reloader(
            Task &task,
            std::shared_ptr<synnax::Synnax> client,
            const x::uuid::UUID &arc_key,
            ::arc::runtime::Config cfg,
            Calculator::Hooks hooks,
            const x::telem::TimeSpan delay,
            const std::vector<synnax::arc::Calculation> &calculations,
            UnitUses units
        ):
            task(task),
            client(std::move(client)),
            arc_key(arc_key),
            cfg(std::move(cfg)),
            hooks(std::move(hooks)),
            units(std::move(units)),
            delay(delay),
            watched(task.calculator.channels()),
            loaded(x::json::to_array(calculations)),
            dependencies(task.calculator.dependencies()),
            streamed(task.calculator.streamed(task.runtime->read_channels)) {
            this->watched.insert(
                task.runtime->read_channels.begin(),
                task.runtime->read_channels.end()
            );
        }

        /// @brief starts the reload thread. Does nothing if it runs.
        void start() {
            std::lock_guard lock(this->mu);
            if (this->running) return;
            this->running = true;
            this->requested = false;
            this->thread = std::thread(&Reloader::run, this);
        }

        /// @brief stops the reload thread and waits for a reload in progress. Safe to
        /// call from any thread but the reload thread.
        void stop() {
            std::thread done;
            {
                std::lock_guard lock(this->mu);
                this->running = false;
                done = std::move(this->thread);
            }
            this->cv.notify_all();
            if (done.joinable()) done.join();
        }

        /// @brief asks for a reload after the delay if the last reload failed.
        void retry() {
            {
                std::lock_guard lock(this->mu);
                if (!this->failed) return;
                this->requested = true;
            }
            this->cv.notify_all();
        }

        /// @brief asks for a reload after the delay.
        void request() {
            {
                std::lock_guard lock(this->mu);
                this->requested = true;
            }
            this->cv.notify_all();
        }

        /// @brief returns true if frame, from the channels of signals, changes a
        /// watched channel, or the calculation of one.
        [[nodiscard]] bool
        changes(const x::telem::Frame &frame, const Signals &signals) const {
            std::lock_guard lock(this->mu);
            const auto sets_watched = [this](
                                          const x::telem::Series &series,
                                          const std::string &field
                                      ) {
                for (const auto &v: series.json_values())
                    if (this->watched.contains(v.at(field).get<synnax::channel::Key>()))
                        return true;
                return false;
            };
            for (const auto [key, series]: frame) {
                const auto carries = [&](const synnax::channel::Channel &ch) {
                    return key == ch.key && task::holds_type_of(ch, series);
                };
                if (carries(signals.channel_delete)) {
                    for (const auto k: series.values<synnax::channel::Key>())
                        if (this->watched.contains(k)) return true;
                } else if (carries(signals.channel_set)) {
                    if (sets_watched(series, "key")) return true;
                } else if (
                    carries(signals.calculation_set) && sets_watched(series, "output")
                )
                    return true;
            }
            return false;
        }
    };

    /// @brief sink that asks for a reload of the calculations when a channel they use
    /// or the calculation of one changes, and each time its streamer opens, so that
    /// edits made during an outage apply.
    class Watch final : public pipeline::Sink {
        Task &task;
        Signals signals;

    public:
        Watch(Task &task, Signals signals): task(task), signals(std::move(signals)) {}

        x::errors::Error write(x::telem::Frame &frame) override {
            if (this->task.reloader->changes(frame, this->signals))
                this->task.reloader->request();
            return x::errors::NIL;
        }

        void opened() override { this->task.reloader->request(); }

        void stopped_with_err(const x::errors::Error &err) override {
            std::lock_guard lock(this->task.state_mu);
            this->task.state.send_warning(
                "Failed to watch calculations",
                "The Arc keeps its previous calculations. " + err.data()
            );
        }
    };

    Task(
        const synnax::task::Task &task_meta,
        const std::shared_ptr<task::Context> &ctx
    ):
        state(ctx, task_meta) {}

    /// @brief starts the stop that an exit call asked for. Runs on the runtime thread
    /// after each cycle, and returns true when the runtime must end.
    bool exited() {
        const auto &e = this->exit_state->requested();
        if (!e.has_value()) return false;
        std::lock_guard lock(this->state_mu);
        // A failed acquisition pipeline already stops the task.
        if (this->exiting) return true;
        this->exiting = true;
        if (!this->acquisition) this->drained = true;
        this->exit_thread = std::thread([this, e = *e] { this->exit(e); });
        return true;
    }

    /// @brief waits for the source to write the last outputs of the runtime, then
    /// stops the task and writes the status that e asks for. Does nothing when a stop
    /// command comes first.
    void exit(const program::Exit &e) {
        {
            std::unique_lock lock(this->state_mu);
            this->exit_cv.wait(lock, [this] {
                return this->drained || !this->exiting;
            });
            if (!this->exiting) return;
        }
        std::lock_guard lifecycle_lock(this->lifecycle_mu);
        {
            std::lock_guard lock(this->state_mu);
            if (!this->exiting) return;
        }
        this->halt();
        std::lock_guard lock(this->state_mu);
        this->exiting = false;
        const auto [variant, message, description] = exit_status(e);
        this->state.send_stopped(variant, message, description);
    }

    /// @brief joins the exit thread of a stopped runtime. It does not hold
    /// lifecycle_mu while it joins, since the exit thread can wait for that lock.
    void join_exit() {
        std::thread past;
        {
            std::lock_guard lock(this->lifecycle_mu);
            // A runtime runs until a stop, so a running one has no exit thread to join.
            if (!this->runtime->running()) past = std::move(this->exit_thread);
        }
        if (past.joinable()) past.join();
    }

    /// @brief starts the pipeline that writes the outputs of the runtime, which starts
    /// the runtime once the first open of its writer settles. Starts the runtime at
    /// once when the program writes no channel. Does nothing unless a start waits.
    void open_writer() {
        {
            std::lock_guard lock(this->state_mu);
            if (!this->opening || this->halts > 0) return;
        }
        if (this->acquisition)
            this->acquisition->start();
        else
            this->start_runtime();
    }

    /// @brief starts the runtime and has status_thread answer the pending starts, so
    /// the first outputs do not wait for a status write. Does nothing unless a start
    /// waits, so a later open of the writer cannot start a stopped runtime.
    void start_runtime() {
        {
            // A halt counts itself under this lock before it closes the outputs, so
            // the runtime cannot open them again behind it.
            std::lock_guard lock(this->state_mu);
            if (!this->opening || this->halts > 0) return;
            if (this->rt_manager != nullptr)
                *this->rt_handle = this->rt_manager->allocate(this->rt_config);
            // The runtime can warn before status_thread answers the starts.
            this->state.set_running();
            this->runtime->start();
            this->opening = false;
        }
        this->opening_cv.notify_all();
        {
            std::lock_guard lock(this->status_mu);
            this->pending_answer = true;
        }
        this->status_cv.notify_one();
    }

    /// @brief stops the pipelines and the runtime, and clears the state of the run.
    bool halt() {
        {
            std::lock_guard lock(this->state_mu);
            // An exit, an error, or a stop can come before status_thread answers.
            this->answer_started();
            this->halts++;
        }
        // The stop of the control pipeline joins the thread that waits on this.
        this->opening_cv.notify_all();
        if (this->watch) {
            this->watch->stop();
            this->reloader->stop();
        }
        // The writer releases control as it stops, and a stopped task must not warn.
        if (this->blocked != nullptr) this->blocked->stop();
        auto control_stopped = true;
        if (this->control) control_stopped = this->control->stop();
        {
            // The timer has nothing to compute until the next start.
            std::lock_guard lock(this->compute_mu);
            this->wakes_at.reset();
        }
        this->runtime->close_outputs();
        auto acq_stopped = true;
        if (this->acquisition) acq_stopped = this->acquisition->stop();
        if (this->late != nullptr) this->late->clear();
        const auto runtime_stopped = this->runtime->stop();
        if (this->rt_handle != nullptr) this->rt_handle->release();
        std::lock_guard lock(this->state_mu);
        // A start that nothing answered still needs its reply.
        for (const auto &key: this->pending_starts)
            if (this->start_failed)
                this->state.send_start(key);
            else
                this->state.ack(key, false);
        this->pending_starts.clear();
        this->opening = false;
        this->halts--;
        {
            std::lock_guard status_lock(this->status_mu);
            this->pending_scopes.reset();
        }
        this->scopes.reset();
        this->state.set_data(std::nullopt);
        return control_stopped && acq_stopped && runtime_stopped;
    }

public:
    static std::pair<std::unique_ptr<Task>, x::errors::Error> create(
        const synnax::task::Task &task_meta,
        const std::shared_ptr<task::Context> &ctx,
        const TaskConfig &cfg,
        const std::pair<std::shared_ptr<status::Keys>, x::errors::Error> &keys,
        std::shared_ptr<pipeline::WriterFactory> writer_factory = nullptr,
        std::shared_ptr<pipeline::StreamerFactory> streamer_factory = nullptr,
        const std::shared_ptr<x::thread::rt::Manager> &rt_manager = nullptr,
        std::shared_ptr<pipeline::StreamerFactory> watch_factory = nullptr
    ) {
        auto [outbox, outbox_err] = ctx->outbox();
        // Only a task without an outbox or keys compiles the module to read its
        // imports, and it compiles it once.
        if (outbox_err || keys.second) {
            const auto imports = status::wasm_imports(cfg.program);
            const bool sets = status::sets_statuses(cfg.program, imports);
            if (outbox_err && (sets || ranges::uses_ranges(cfg.program, imports)))
                return {nullptr, outbox_err};
            if (sets && keys.second) return {nullptr, keys.second};
        }
        auto task = std::unique_ptr<Task>(new Task(task_meta, ctx));

        if (rt_manager != nullptr) {
            task->rt_manager = rt_manager;
            task->rt_config.enabled = true;
            task->rt_config.priority = ::arc::runtime::loop::DEFAULT_RT_PRIORITY;
            task->rt_handle = std::make_shared<x::thread::rt::Handle>(
                x::thread::rt::CPU_AFFINITY_NONE,
                task->rt_config,
                nullptr
            );
        }

        ::arc::runtime::Config runtime_cfg{
            .program = cfg.program,
            .breaker = x::breaker::default_config("arc_runtime"),
            .retrieve_channels = [client = ctx->client](
                                     const std::vector<::arc::types::ChannelKey> &keys
                                 )
                -> std::
                    pair<std::vector<::arc::stl::channels::Digest>, x::errors::Error> {
                        auto [channels, err] = client->channels.retrieve(keys);
                        if (err) return {{}, err};
                        std::vector<::arc::stl::channels::Digest> digests;
                        for (const auto &ch: channels)
                            digests.push_back(digest_of(ch));
                        return {digests, x::errors::NIL};
                    },
            .loop = cfg.loop,
            .factories =
                {
                    std::make_shared<::driver::arc::status::Module>(
                        outbox,
                        keys.first,
                        [task_ptr = task.get()](
                            const std::string &message,
                            const std::string &description
                        ) { task_ptr->warn_while_running(message, description); }
                    ),
                    std::make_shared<::driver::arc::program::Module>(task->exit_state),
                    std::make_shared<::driver::arc::ranges::Module>(
                        outbox,
                        [task_ptr = task.get()](
                            const std::string &message,
                            const std::string &description
                        ) { task_ptr->warn_while_running(message, description); }
                    ),
                },
            .rt_handle = task->rt_handle,
            .report =
                [task_ptr = task.get()](
                    const std::string &message,
                    const std::string &description
                ) {
                    std::lock_guard lock(task_ptr->state_mu);
                    task_ptr->state.send_warning(message, description);
                },
            .loop_budget = cfg.loop_budget,
            .on_scopes = [task_ptr = task.get()](
                             const std::vector<::arc::runtime::scheduler::Path> &paths
                         ) { task_ptr->set_scopes(paths); },
            .batch_capacity = cfg.batch_capacity,
            .exited = [task_ptr = task.get()] { return task_ptr->exited(); },
        };

        const auto fail = [task_ptr = task.get()](const x::errors::Error &err) {
            const auto *message = err.matches(::arc::runtime::errors::LOOP_BUDGET)
                                    ? "Program ran too long"
                                    : "Failed to run Arc program";
            {
                std::lock_guard lock(task_ptr->state_mu);
                task_ptr->state.send_error(err, message);
            }
            task_ptr->runtime->close_outputs();
        };
        // Each calculation takes its channels in units of its own.
        const auto calculator_cfg = runtime_cfg;
        runtime_cfg.retrieve_channels = with_units(
            std::move(runtime_cfg.retrieve_channels),
            cfg.units
        );
        auto [rt, err] = ::arc::runtime::load(
            runtime_cfg,
            fail,
            [task_ptr = task.get(),
             fail](const ::arc::ir::Node &node, const x::errors::Error &err) {
                const auto description = "The " + node.type +
                                         " node failed: " + err.data();
                if (err.matches(::arc::runtime::errors::LOOP_BUDGET)) {
                    fail(x::errors::Error(err, description));
                    return;
                }
                std::lock_guard lock(task_ptr->state_mu);
                if (const auto message = ::arc::runtime::errors::warning_message(err)) {
                    task_ptr->state.send_warning(*message, err.data());
                    return;
                }
                task_ptr->state.send_warning("Node failed", description);
            }
        );
        if (err) return {nullptr, err};

        task->runtime = std::move(rt);
        const auto on_calc_error = [task_ptr = task.get()](
                                       const ::arc::ir::Node &node,
                                       const x::errors::Error &err
                                   ) {
            std::lock_guard lock(task_ptr->state_mu);
            task_ptr->state.send_warning(
                "Failed to run calculation",
                "The " + node.type + " node failed: " + err.data()
            );
        };
        const Calculator::Hooks calc_hooks{
            .on_error = on_calc_error,
            .read =
                [client = ctx->client](
                    const ::arc::stl::channels::Digest &ch,
                    const x::telem::Timestamp at,
                    const x::telem::Timestamp before,
                    const size_t count
                ) {
                    return common::samples_from(
                        client->telem,
                        ch.key,
                        ch.data_type,
                        at,
                        before,
                        count,
                        {{ch.key, {.key = ch.unit, .text = ch.unit_text(ch.unit)}}}
                    );
                },
            .warn =
                [task_ptr = task.get()](const common::Warning &warning) {
                    std::lock_guard lock(task_ptr->state_mu);
                    task_ptr->state.send_warning(warning.message, warning.description);
                },
            .missing =
                [task_ptr = task.get()](const common::Warning &warning) {
                    task_ptr->state.set_background_warning(
                        common::Background::MissingInput,
                        warning
                    );
                },
        };
        auto [calculator, calc_err] = Calculator::load(
            cfg.calculations,
            calculator_cfg,
            calc_hooks,
            cfg.units
        );
        if (calc_err) return {nullptr, calc_err};
        task->calculator = std::move(calculator);
        task->status_thread = std::thread([task_ptr = task.get()] {
            task_ptr->run_status();
        });

        if (!writer_factory)
            writer_factory = bypass::pipeline::create_writer_factory(
                ctx,
                task_meta.key,
                [task_ptr = task.get()](
                    const std::string &message,
                    const std::string &description
                ) {
                    task_ptr->state.set_background_warning(
                        common::Background::Forwarder,
                        {message, description}
                    );
                }
            );
        if (!streamer_factory)
            streamer_factory = bypass::pipeline::create_streamer_factory(
                ctx,
                task_meta.name
            );
        const x::control::WriterSubject subject{
            .name = task_meta.name,
            .source = control::task_source(task_meta.key),
        };
        if (!task->runtime->write_channels.empty()) {
            auto initial_authorities = ::arc::runtime::build_authorities(
                cfg.program.authorities,
                task->runtime->write_channels
            );
            auto [channels, ch_err] = ctx->client->channels.retrieve(
                task->runtime->write_channels
            );
            if (ch_err) return {nullptr, ch_err};
            std::unordered_map<synnax::channel::Key, std::string> names;
            for (const auto &ch: channels)
                names[ch.key] = ch.name;
            task->late = std::make_unique<late::Counter>(
                !cfg.data_saving_disabled,
                names,
                [task_ptr = task.get()](const common::Warning &warning) {
                    task_ptr->state.set_background_warning(
                        common::Background::LateSamples,
                        warning
                    );
                }
            );
            if (const auto states = ctx->control_states(); states != nullptr) {
                std::unordered_set<synnax::channel::Key> shared;
                for (const auto &ch: channels)
                    if (control::shares_control(ch)) shared.insert(ch.key);
                task->blocked = std::make_unique<blocked::Tracker>(
                    states,
                    control::local_subject(subject),
                    task->runtime->write_channels,
                    initial_authorities,
                    std::move(shared),
                    [task_ptr = task.get(),
                     names = std::move(names)](const std::vector<blocked::State> &b) {
                        task_ptr->set_blocked(blocked::warning(b, names));
                    }
                );
            }
            auto source = std::make_unique<Source>(*task);
            synnax::framer::WriterConfig writer_cfg{
                .channels = task->runtime->write_channels,
                .authorities = std::move(initial_authorities),
                .subject = subject,
                .mode = common::data_saving_writer_mode(cfg.data_saving_disabled),
                .time_groups = task->runtime->time_groups,
                .data_types = task->runtime->data_types,
                .on_late = [task_ptr = task.get(), name = task_meta.name](
                               const synnax::framer::LateSamples &l
                           ) {
                    if (task_ptr->late->add(l)) return;
                    LOG_EVERY_N_SEC(WARNING, 60)
                        << "[arc] " << name
                        << " has late samples with the unknown outcome "
                        << static_cast<std::int32_t>(l.outcome);
                },
            };
            use_units(channels, cfg.units);
            name_units(writer_cfg, channels, cfg.units);
            task->acquisition = std::make_unique<pipeline::Acquisition>(
                writer_factory,
                std::move(writer_cfg),
                std::move(source),
                x::breaker::default_config("arc_acquisition"),
                "arc_acquisition",
                /* err_on_unauthorized */ false
            );
        }
        if (!task->runtime->read_channels.empty()) {
            auto sink = std::make_unique<Sink>(*task);
            auto streamed = task->calculator.streamed(task->runtime->read_channels);
            auto [channels, ch_err] = ctx->client->channels.retrieve(streamed);
            if (ch_err) return {nullptr, ch_err};
            use_units(channels, streamed_units(channels, cfg.units, cfg.calculations));
            task->control = std::make_unique<pipeline::Control>(
                streamer_factory,
                synnax::framer::StreamerConfig{
                    .channels = std::move(streamed),
                    .units = common::units_of(channels),
                },
                std::move(sink),
                x::breaker::default_config("arc_control"),
                "arc_control"
            );
        }
        if (task->control && !cfg.calculations.empty()) {
            auto [channels, channels_err] = ctx->client->channels.retrieve(
                std::vector{
                    synnax::channel::SET_CHANNEL,
                    synnax::channel::DELETE_CHANNEL,
                    synnax::arc::CALCULATION_SET_CHANNEL,
                }
            );
            if (channels_err) return {nullptr, channels_err};
            Signals signals;
            for (const auto &ch: channels)
                if (ch.name == synnax::channel::SET_CHANNEL)
                    signals.channel_set = ch;
                else if (ch.name == synnax::channel::DELETE_CHANNEL)
                    signals.channel_delete = ch;
                else if (ch.name == synnax::arc::CALCULATION_SET_CHANNEL)
                    signals.calculation_set = ch;
            if (!watch_factory)
                watch_factory = std::make_shared<pipeline::SynnaxStreamerFactory>(
                    ctx->client
                );
            auto calc_cfg = calculator_cfg;
            calc_cfg.program = {};
            task->reloader = std::make_unique<Reloader>(
                *task,
                ctx->client,
                cfg.arc_key,
                std::move(calc_cfg),
                calc_hooks,
                cfg.reload_delay,
                cfg.calculations,
                cfg.units
            );
            task->watch = std::make_unique<pipeline::Control>(
                std::move(watch_factory),
                synnax::framer::StreamerConfig{
                    .channels =
                        {
                            signals.channel_set.key,
                            signals.channel_delete.key,
                            signals.calculation_set.key,
                        }
                },
                std::make_unique<Watch>(*task, signals),
                x::breaker::default_config("arc_watch"),
                "arc_watch"
            );
        }

        return {std::move(task), x::errors::NIL};
    }

    /// @brief starts the task. A task whose runtime is already running is not
    /// restarted: the command is answered with the current status.
    bool start(const std::string &cmd_key) {
        {
            std::lock_guard lock(this->state_mu);
            // A halt on the pipeline thread answers the starts that come during it.
            if (this->opening || this->halts > 0 || !this->pending_starts.empty()) {
                this->pending_starts.push_back(cmd_key);
                return false;
            }
            if (this->runtime->running()) {
                this->state.ack(cmd_key, true);
                return false;
            }
            // The error of a past run must not fail this one.
            this->state.reset();
            this->scopes.reset();
            this->drained = false;
            this->start_failed = false;
            this->opening = true;
            this->pending_starts = {cmd_key};
        }
        this->exit_state->clear();
        if (this->control) {
            // The control pipeline is stopped, so only the timer can compute. A
            // restored calculator has computed before, so it resets too.
            std::unique_lock compute_lock(this->compute_mu);
            this->wakes_at.reset();
            this->swap_reloaded();
            if (const auto err = this->calculator.reset()) {
                std::lock_guard lock(this->state_mu);
                this->state.error(err, "Failed to load calculations");
                this->opening = false;
                this->answer_pending_starts();
                return false;
            }
            compute_lock.unlock();
            if (this->control->start()) {
                if (this->watch) {
                    this->reloader->start();
                    this->watch->start();
                }
                return true;
            }
            // The pipeline of a start that failed can still be on its way out.
            std::lock_guard lock(this->state_mu);
            for (const auto &key: this->pending_starts)
                this->state.ack(key, false);
            this->pending_starts.clear();
            this->opening = false;
            return false;
        }
        this->open_writer();
        return true;
    }

    /// @brief stops the task and cancels a pending exit call, whose status then gives
    /// way to this one.
    bool stop(const std::string &cmd_key, const bool propagate_state) {
        const auto stopped = this->halt();
        {
            std::lock_guard lock(this->state_mu);
            // The runtime has stopped, so no later cycle can ask for an exit again.
            this->exiting = false;
            if (propagate_state) this->state.send_stop(cmd_key);
        }
        this->exit_cv.notify_all();
        return stopped;
    }

    void exec(synnax::task::Command &cmd, x::breaker::Breaker &) override {
        if (cmd.type == synnax::task::START_CMD_TYPE) {
            this->join_exit();
            std::lock_guard lock(this->lifecycle_mu);
            this->start(cmd.key);
        } else if (cmd.type == synnax::task::STOP_CMD_TYPE) {
            std::lock_guard lock(this->lifecycle_mu);
            this->stop(cmd.key, true);
        } else
            LOG(WARNING) << "[arc] unknown command type: " << cmd.type;
    }

    void stop(const bool will_reconfigure) override {
        std::lock_guard lock(this->lifecycle_mu);
        if (will_reconfigure) this->state.close();
        this->stop("", !will_reconfigure);
    }

    [[nodiscard]] std::string name() const override { return "Arc Runtime Task"; }

    /// @brief keeps a late status report from reaching the runtime while it ends, and
    /// stops the scopes and exit threads.
    ~Task() override {
        // A control change calls into the task through the tracker.
        if (this->blocked != nullptr) this->blocked->close();
        {
            std::lock_guard lock(this->state_mu);
            this->closed = true;
        }
        {
            std::lock_guard lock(this->status_mu);
            this->status_closed = true;
        }
        this->status_cv.notify_one();
        if (this->status_thread.joinable()) this->status_thread.join();
        {
            std::lock_guard lock(this->compute_mu);
            this->timer_closed = true;
        }
        this->timer_cv.notify_one();
        if (this->timer_thread.joinable()) this->timer_thread.join();
        {
            std::lock_guard lock(this->state_mu);
            this->exiting = false;
        }
        this->exit_cv.notify_all();
        if (this->exit_thread.joinable()) this->exit_thread.join();
    }
};
}
