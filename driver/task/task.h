// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <functional>
#include <future>
#include <list>
#include <memory>
#include <mutex>
#include <optional>
#include <ranges>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/rack/rack.h"
#include "client/cpp/status/status.h"
#include "client/cpp/task/task.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/log/log.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/outage.h"
#include "driver/control/state.h"
#include "driver/outbox/outbox.h"
#include "driver/spool/spool.h"
#include "driver/task/operation.h"
#include "driver/task/status_cache.h"

namespace synnax {
class Synnax;
}

namespace driver::task {
/// @brief a warning that the rack status shows. Empty when there is none.
struct RackWarning {
    /// @brief what happened, in one short line.
    std::string message;
    /// @brief why it happened and what to do now.
    std::string description;
    /// @brief when the warning stops showing, or zero to show it until it is replaced.
    x::telem::Timestamp clears_at = x::telem::Timestamp(0);

    [[nodiscard]] bool empty() const { return this->message.empty(); }

    /// @returns the warning as it shows at now: empty once it clears.
    [[nodiscard]] RackWarning at(const x::telem::Timestamp now) const {
        if (this->clears_at != x::telem::Timestamp(0) && now >= this->clears_at)
            return {};
        return *this;
    }

    bool operator==(const RackWarning &) const = default;
};

/// @brief how long a task or the rack retries a Core error before it shows a warning.
inline constexpr x::telem::TimeSpan DEFAULT_CORE_WARNING_DELAY = 30 * x::telem::SECOND;
/// @brief the longest Core warning delay that the Driver accepts.
inline constexpr x::telem::TimeSpan MAX_CORE_WARNING_DELAY = x::telem::HOUR;
/// @brief interface for a task that can be executed by the driver. Tasks should be
/// constructed by an @see Factory.
class Task {
public:
    /// @brief the key of the task
    synnax::task::Key key;

    [[nodiscard]] virtual std::string name() const { return ""; }

    /// @brief executes the command on the task. The task is responsible for
    /// updating its state.
    /// @param cancel stops when a stop cancels a start, or when the task manager stops
    /// its tasks. A task should end a long wait when it stops. Valid only during the
    /// call.
    virtual void exec(synnax::task::Command &cmd, x::breaker::Breaker &cancel) {}

    /// @brief called once this instance is in place, before the first command. A build
    /// that fails never gets here, so a change to the stored task goes here.
    /// @param replaced whether a live instance was in its place until now. That one can
    /// have changed the stored task since the build began.
    virtual void installed(const bool replaced) {}

    /// @brief returns true if the task refuses every start. A disabled task answers a
    /// start before exec returns, so no loading status announces its auto-start.
    [[nodiscard]] virtual bool disabled() const { return false; }

    /// @brief stops the task, halting activities and freeing all resources. stop
    /// is called when the task is no longer needed, and is typically followed by a
    /// a call to the destructor.
    virtual void stop(bool will_reconfigure) = 0;

    virtual ~Task() = default;
};

/// @brief an interface for a standard context that is provided to every task in the
/// driver. This context provides access to the Synnax client and allows tasks to
/// easily update their state.
class Context {
    std::mutex rack_name_mu;
    std::string current_rack_name;

public:
    /// @brief the client used to communicate with the Synnax server.
    std::shared_ptr<synnax::Synnax> client;

    Context() = default;

    virtual ~Context() = default;

    explicit Context(std::shared_ptr<synnax::Synnax> client):
        client(std::move(client)) {}

    /// @brief returns the local telemetry bus, or nullptr if not available.
    virtual std::shared_ptr<bypass::Bus> bus() { return nullptr; }

    /// @brief returns how long a task retries a Core error before it shows a warning.
    virtual x::telem::TimeSpan core_warning_delay() {
        return DEFAULT_CORE_WARNING_DELAY;
    }

    /// @brief returns the warning that the rack status shows.
    virtual RackWarning rack_warning() { return {}; }

    /// @brief returns the shared control authority states.
    virtual std::shared_ptr<control::States> control_states() { return nullptr; }

    /// @brief returns the Driver's queue of Core calls, or null and the error that kept
    /// it from opening, whose data tells the user what to do.
    virtual std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error>
    outbox() = 0;

    /// @brief returns the budget that all tasks share for frames that wait for the
    /// Core, or nullptr if not available.
    virtual std::shared_ptr<bypass::Budget> queue_budget() { return nullptr; }

    /// @brief returns how tasks hold frames for the Core while it is slow or
    /// unreachable.
    virtual bypass::OutageConfig outage() { return {}; }

    /// @brief returns the spool that keeps the frames the Core could not take, or
    /// nullptr when the Driver has none.
    virtual std::shared_ptr<spool::Spool> spool() { return nullptr; }

    /// @brief returns the cluster, rack, and Driver version of each segment that a
    /// task starts in the spool.
    virtual spool::Header segment_header() { return {}; }

    /// @brief returns the rack key for this driver, used as the group identity for
    /// Core-side deduplication filtering.
    virtual synnax::rack::Key rack_key() { return 0; }

    /// @brief returns the current name of the driver's rack. Safe for concurrent use.
    std::string rack_name() {
        std::lock_guard lock{this->rack_name_mu};
        return this->current_rack_name;
    }

    /// @brief records a new name for the driver's rack. Safe for concurrent use.
    void set_rack_name(std::string name) {
        std::lock_guard lock{this->rack_name_mu};
        this->current_rack_name = std::move(name);
    }

    /// @brief updates the state of the task in the Synnax cluster. Never waits for the
    /// Core.
    virtual void set_status(synnax::task::Status &status) = 0;

    /// @brief reports a step of a command, such as a slow bus start.
    /// @param status a loading status with the key of the command.
    /// @param limit how long the step may run before the task manager warns.
    virtual void step(synnax::task::Status &status, x::telem::TimeSpan limit) {
        this->set_status(status);
    }

    /// @brief sends the latest status of each task and each device again, to repair
    /// statuses lost while the Driver could not reach the Core.
    /// @returns the first error of the writes. Call it again on error.
    [[nodiscard]] virtual x::errors::Error resend_statuses() = 0;

    /// @brief keeps the status as the latest status of its device, a typed resource
    /// such as a TCP server, for the next flush to write. Never waits for the Core.
    virtual void set_device_status(synnax::status::Status<x::json::json> status) = 0;

    /// @brief writes the device statuses that changed since their last write, each with
    /// the current name and rack of its device. Writes no status of a device on another
    /// rack.
    /// @returns the first error of the writes. A failed write goes out on the next
    /// flush.
    [[nodiscard]] virtual x::errors::Error flush_device_statuses() = 0;

    /// @brief returns true when a status write failed, a re-send included, and no
    /// re-send has started since.
    [[nodiscard]] virtual bool statuses_stale() = 0;

    /// @brief returns the latest status of the task that this Driver sent, or nullopt.
    [[nodiscard]] virtual std::optional<synnax::task::Status>
    latest_status(const synnax::task::Key &key) = 0;
};

/// @brief a mock context that can be used for testing tasks.
class MockContext final : public Context {
    /// @brief guards statuses and device_statuses.
    std::mutex mu;
    std::vector<synnax::status::Status<x::json::json>> device_statuses;
    std::shared_ptr<::driver::outbox::Outbox> calls;
    x::errors::Error calls_err;
    std::shared_ptr<control::States> states;
    std::vector<synnax::task::Status> statuses;

public:
    /// @brief what core_warning_delay returns.
    x::telem::TimeSpan warning_delay = DEFAULT_CORE_WARNING_DELAY;
    /// @brief runs at the start of each set_status, such as to block it like a slow
    /// Core. Set it before any status is sent.
    std::function<void()> on_set_status;

    explicit MockContext(
        const std::shared_ptr<synnax::Synnax> &client,
        std::shared_ptr<::driver::outbox::Outbox> outbox,
        std::shared_ptr<control::States> states = nullptr
    ):
        Context(client), calls(std::move(outbox)), states(std::move(states)) {}

    /// @brief creates a context whose outbox failed to open with outbox_err, so a task
    /// that queues Core calls fails to start. By default, it has no outbox.
    explicit MockContext(
        const std::shared_ptr<synnax::Synnax> &client,
        const x::errors::Error &outbox_err = x::errors::Error(
            ::driver::outbox::BASE_ERROR,
            "the mock context has no outbox"
        )
    ):
        Context(client), calls_err(outbox_err) {}

    std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error>
    outbox() override {
        return {this->calls, this->calls_err};
    }

    std::shared_ptr<control::States> control_states() override { return this->states; }

    x::telem::TimeSpan core_warning_delay() override { return this->warning_delay; }

    void set_status(synnax::task::Status &status) override {
        if (this->on_set_status) this->on_set_status();
        mu.lock();
        statuses.push_back(status);
        mu.unlock();
    }

    x::errors::Error resend_statuses() override { return x::errors::NIL; }

    void set_device_status(synnax::status::Status<x::json::json> status) override {
        std::lock_guard lock(this->mu);
        this->device_statuses.push_back(std::move(status));
    }

    x::errors::Error flush_device_statuses() override { return x::errors::NIL; }

    bool statuses_stale() override { return false; }

    std::optional<synnax::task::Status>
    latest_status(const synnax::task::Key &key) override {
        std::lock_guard lock(this->mu);
        const auto owner = synnax::task::resource_id(key);
        for (const auto &status: std::views::reverse(this->statuses))
            if (status.owner == owner) return status;
        return std::nullopt;
    }

    /// @brief returns a copy of the statuses, safe to read while tasks send more.
    std::vector<synnax::task::Status> snapshot() {
        std::lock_guard lock(this->mu);
        return this->statuses;
    }

    /// @brief returns the last status, or an empty status before the first. Safe to
    /// read while tasks send more.
    synnax::task::Status last_status() {
        std::lock_guard lock(this->mu);
        return this->statuses.empty() ? synnax::task::Status{} : this->statuses.back();
    }

    /// @brief returns a copy of the device statuses, safe to read while tasks send
    /// more.
    std::vector<synnax::status::Status<x::json::json>> device_snapshot() {
        std::lock_guard lock(this->mu);
        return this->device_statuses;
    }

    /// @brief drops every status, safe to call while tasks send more.
    void clear() {
        std::lock_guard lock(this->mu);
        this->statuses.clear();
        this->device_statuses.clear();
    }
};

/// @brief the context of the task manager. A status that answers the command of an
/// open operation goes through that operation, and so does an error with no command of
/// a task whose open operation has none.
class SynnaxContext final : public Context {
    std::shared_ptr<bypass::Bus> bypass_bus;
    std::shared_ptr<control::States> states;
    std::shared_ptr<bypass::Budget> budget;
    bypass::OutageConfig outage_cfg;
    std::shared_ptr<spool::Spool> frames;
    spool::Header segment;
    synnax::rack::Key rack;
    std::shared_ptr<StatusCache> statuses;
    std::shared_ptr<DeviceStatusCache> device_statuses;
    std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error> calls;
    x::telem::TimeSpan warning_delay;
    /// @brief guards warning.
    std::mutex warning_mu;
    RackWarning warning;
    /// @brief guards operations, silent, and cancelled.
    std::mutex operations_mu;
    /// @brief the open operations and the cancelled ones, by the key of their command.
    std::unordered_map<std::string, std::shared_ptr<Operation>> operations;
    /// @brief the open operation with no command of each task, such as a boot deploy.
    std::unordered_map<synnax::resource::ID, std::shared_ptr<Operation>> silent;
    /// @brief the last cancelled operation of each task. It stays in operations, so a
    /// late answer from its task answers nothing.
    std::unordered_map<synnax::task::Key, std::shared_ptr<Operation>> cancelled;

    /// @returns the open operation of the command that status answers, or null.
    std::shared_ptr<Operation> operation(const synnax::task::Status &status) {
        if (status.details.cmd.empty()) return nullptr;
        std::lock_guard lock{this->operations_mu};
        const auto it = this->operations.find(status.details.cmd);
        return it == this->operations.end() ? nullptr : it->second;
    }

    /// @returns the open operation with no command that status is an error of, or null.
    std::shared_ptr<Operation> failed(const synnax::task::Status &status) {
        if (!status.details.cmd.empty() || !status.owner.has_value() ||
            status.variant != synnax::status::VARIANT_ERROR)
            return nullptr;
        std::lock_guard lock{this->operations_mu};
        const auto it = this->silent.find(*status.owner);
        return it == this->silent.end() ? nullptr : it->second;
    }

    void write(synnax::task::Status &status) {
        if (status.time == 0) status.time = x::telem::Timestamp::now();
        status.details.rack = this->rack;
        this->statuses->set(status);
    }

public:
    SynnaxContext(
        const std::shared_ptr<synnax::Synnax> &client,
        std::shared_ptr<StatusCache> statuses,
        std::shared_ptr<DeviceStatusCache> device_statuses,
        std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error> outbox,
        const std::shared_ptr<bypass::Bus> &bus = nullptr,
        const std::shared_ptr<control::States> &control_states = nullptr,
        const synnax::rack::Key rack_key = 0,
        const bypass::OutageConfig &outage = {},
        const x::telem::TimeSpan core_warning_delay = DEFAULT_CORE_WARNING_DELAY,
        std::shared_ptr<spool::Spool> spool = nullptr,
        spool::Header segment_header = {}
    ):
        Context(client),
        bypass_bus(bus),
        states(control_states),
        budget(std::make_shared<bypass::Budget>(outage.queue_size)),
        outage_cfg(outage),
        frames(std::move(spool)),
        segment(std::move(segment_header)),
        rack(rack_key),
        statuses(std::move(statuses)),
        device_statuses(std::move(device_statuses)),
        calls(std::move(outbox)),
        warning_delay(core_warning_delay) {}

    std::shared_ptr<bypass::Bus> bus() override { return this->bypass_bus; }

    x::telem::TimeSpan core_warning_delay() override { return this->warning_delay; }

    RackWarning rack_warning() override {
        std::lock_guard lock{this->warning_mu};
        return this->warning.at(x::telem::Timestamp::now());
    }

    /// @brief sets the warning that the rack status shows. An empty one clears it.
    void set_rack_warning(RackWarning w) {
        std::lock_guard lock{this->warning_mu};
        this->warning = std::move(w);
    }

    std::shared_ptr<control::States> control_states() override { return this->states; }

    std::shared_ptr<bypass::Budget> queue_budget() override { return this->budget; }

    bypass::OutageConfig outage() override { return this->outage_cfg; }

    std::shared_ptr<spool::Spool> spool() override { return this->frames; }

    spool::Header segment_header() override { return this->segment; }

    synnax::rack::Key rack_key() override { return this->rack; }

    std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error>
    outbox() override {
        return this->calls;
    }

    void set_status(synnax::task::Status &status) override {
        if (const auto op = this->operation(status); op != nullptr)
            op->answer(status);
        else if (const auto silent_op = this->failed(status); silent_op != nullptr)
            silent_op->fail(status);
        else
            this->write(status);
    }

    void step(synnax::task::Status &status, const x::telem::TimeSpan limit) override {
        if (const auto op = this->operation(status); op != nullptr)
            op->step(status, limit);
        else
            this->write(status);
    }

    x::errors::Error resend_statuses() override {
        const auto err = this->statuses->resend();
        const auto device_err = this->device_statuses->resend();
        return err ? err : device_err;
    }

    void set_device_status(synnax::status::Status<x::json::json> status) override {
        this->device_statuses->set(std::move(status));
    }

    x::errors::Error flush_device_statuses() override {
        return this->device_statuses->flush();
    }

    bool statuses_stale() override { return this->statuses->stale(); }

    std::optional<synnax::task::Status>
    latest_status(const synnax::task::Key &key) override {
        return this->statuses->latest(key);
    }

    /// @brief opens an operation that runs cmd on task, which is called name. The
    /// statuses that answer cmd go through it until end. The operation must not
    /// outlive this context.
    /// @param limit how long a step with no limit of its own may run.
    std::shared_ptr<Operation> begin(
        const synnax::task::Key &task,
        const std::string &name,
        const synnax::task::Command &cmd,
        const std::string &config_hash,
        const x::telem::TimeSpan limit
    ) {
        auto op = std::make_shared<Operation>(
            [this](synnax::task::Status &status) { this->write(status); },
            task,
            name,
            cmd,
            config_hash,
            limit
        );
        std::lock_guard lock{this->operations_mu};
        if (cmd.key.empty())
            this->silent[synnax::task::resource_id(task)] = op;
        else
            this->operations[cmd.key] = op;
        return op;
    }

    /// @brief closes op. A later status for its command is written as it is, unless
    /// op was cancelled. Then the status still goes through op, so it answers nothing.
    /// deployed_hash is the config hash of the instance that runs, or empty for none.
    /// @returns the joined starts that got no final status.
    std::vector<synnax::task::Command>
    end(const std::shared_ptr<Operation> &op, const std::string &deployed_hash) {
        auto joined = op->close(deployed_hash);
        std::lock_guard lock{this->operations_mu};
        if (op->cmd.key.empty()) {
            const auto it = this->silent.find(synnax::task::resource_id(op->task));
            if (it != this->silent.end() && it->second == op) this->silent.erase(it);
            return joined;
        }
        const auto it = this->operations.find(op->cmd.key);
        if (it == this->operations.end() || it->second != op) return joined;
        if (op->token().running()) {
            this->operations.erase(it);
            return joined;
        }
        auto &last = this->cancelled[op->task];
        if (last != nullptr) {
            const auto prev = this->operations.find(last->cmd.key);
            if (prev != this->operations.end() && prev->second == last)
                this->operations.erase(prev);
        }
        last = op;
        return joined;
    }

    /// @brief forgets the last cancelled operation of task. Call it once the task is
    /// deleted.
    void forget(const synnax::task::Key &task) {
        std::lock_guard lock{this->operations_mu};
        const auto it = this->cancelled.find(task);
        if (it == this->cancelled.end()) return;
        const auto op = this->operations.find(it->second->cmd.key);
        if (op != this->operations.end() && op->second == it->second)
            this->operations.erase(op);
        this->cancelled.erase(it);
    }
};

/// @brief the cmd_key given to configure_task when no command drives the configure,
/// as at boot. Nothing is waiting on the outcome.
inline constexpr auto NO_COMMAND = "";

/// @brief the cmd_key given to configure_task when the task manager replaces the
/// instance of a stopped task on its own, as after a lost Core connection. The task
/// must not start on its own. It answers no command, so no status carries it.
inline constexpr auto REDEPLOY = "redeploy";

class Factory {
public:
    /// @brief creates the tasks this factory runs on every rack, such as a scanner.
    /// @param cancel stops when the task manager stops its workers. A factory should
    /// end a long wait when it stops.
    /// @note runs at the same time as the call of each other factory.
    /// @returns each created task with its live instance, or with null when its
    /// configure failed.
    virtual std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) {
        return {};
    }

    virtual std::string name() { return ""; }

    /// @brief builds a live instance of the task if this factory handles its type.
    /// @param cmd_key the start command driving the deploy, NO_COMMAND at boot, or
    /// REDEPLOY.
    /// @param cancel stops when a stop cancels the start, or when the task manager
    /// stops its tasks. A factory should end a long wait when it stops. Valid only
    /// during the call.
    /// @returns the instance and whether this factory handled the type.
    virtual std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) = 0;

    virtual ~Factory() = default;
};

class MultiFactory final : public Factory {
    std::vector<std::unique_ptr<Factory>> factories;

public:
    explicit MultiFactory(std::vector<std::unique_ptr<Factory>> &&factories):
        factories(std::move(factories)) {}

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) override {
        // Each factory calls the Core several times, so on a slow link the start would
        // take the sum of them one after another.
        using Tasks = std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>;
        std::vector<std::future<Tasks>> pending;
        pending.reserve(factories.size());
        for (const auto &factory: factories)
            pending.push_back(std::async(std::launch::async, [&] {
                const std::string factory_name = factory->name();
                VLOG(1) << "[" << factory_name << "] configuring initial tasks";
                auto new_tasks = factory->configure_initial_tasks(ctx, rack, cancel);
                VLOG(1) << "[" << factory_name << "] configured " << new_tasks.size()
                        << " initial tasks";
                return new_tasks;
            }));
        Tasks tasks;
        for (auto &factory_tasks: pending)
            for (auto &task: factory_tasks.get())
                tasks.emplace_back(std::move(task));
        return tasks;
    }

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) override {
        for (const auto &factory: factories) {
            auto [t, ok] = factory->configure_task(ctx, task, cmd_key, cancel);
            if (ok) return {std::move(t), true};
        }
        return {nullptr, false};
    }
};

/// @brief returns true when series, which came from a stream of the built-in channel
/// ch, has the data type of ch, and logs a warning when it has not. The data type of a
/// built-in channel never changes, so the caller skips such a series.
[[nodiscard]] bool
holds_type_of(const synnax::channel::Channel &ch, const x::telem::Series &series);

/// @brief configuration for the task manager.
struct ManagerConfig {
    /// @brief how long a step of a command may run before the task manager warns, for
    /// a step with no limit of its own.
    x::telem::TimeSpan op_timeout = 60 * x::telem::SECOND;
    /// @brief interval between checks of the step limits.
    x::telem::TimeSpan poll_interval = 1 * x::telem::SECOND;
    /// @brief max time to wait for workers during shutdown before detaching.
    x::telem::TimeSpan shutdown_timeout = 30 * x::telem::SECOND;
    /// @brief number of worker threads for task operations.
    size_t worker_count = 4;
    /// @brief how long a task or the rack retries a Core error before it shows a
    /// warning.
    x::telem::TimeSpan core_warning_delay = DEFAULT_CORE_WARNING_DELAY;

    template<typename Parser>
    void override(Parser &p) {
        this->op_timeout = x::telem::span_field(
            p,
            "op_timeout",
            this->op_timeout,
            x::telem::SECOND
        );
        this->poll_interval = x::telem::span_field(
            p,
            "poll_interval",
            this->poll_interval,
            x::telem::SECOND
        );
        this->shutdown_timeout = x::telem::span_field(
            p,
            "shutdown_timeout",
            this->shutdown_timeout,
            x::telem::SECOND
        );
        this->worker_count = std::clamp(
            p.field("worker_count", static_cast<int>(this->worker_count)),
            1,
            64
        );
        const auto core_warning_delay = x::telem::span_field(
            p,
            "core_warning_delay",
            this->core_warning_delay,
            x::telem::SECOND
        );
        if (core_warning_delay <= x::telem::TimeSpan::ZERO() ||
            core_warning_delay > MAX_CORE_WARNING_DELAY)
            p.field_err(
                "core_warning_delay",
                "must be more than 0 and at most 3600 seconds"
            );
        else
            this->core_warning_delay = core_warning_delay;
    }

    friend std::ostream &operator<<(std::ostream &os, const ManagerConfig &cfg) {
        os << "  " << x::log::SHALE() << "op timeout" << x::log::RESET() << ": "
           << cfg.op_timeout.seconds() << "s\n"
           << "  " << x::log::SHALE() << "poll interval" << x::log::RESET() << ": "
           << cfg.poll_interval.seconds() << "s\n"
           << "  " << x::log::SHALE() << "shutdown timeout" << x::log::RESET() << ": "
           << cfg.shutdown_timeout.seconds() << "s\n"
           << "  " << x::log::SHALE() << "worker count" << x::log::RESET() << ": "
           << cfg.worker_count << "\n"
           << "  " << x::log::SHALE() << "core warning delay" << x::log::RESET() << ": "
           << cfg.core_warning_delay.seconds() << "s";
        return os;
    }
};

/// @brief Manager configures, runs, and sends commands to the data acquisition and
/// control tasks.
class Manager {
public:
    /// @returns the last name of the rack that the Core sent.
    [[nodiscard]] std::string rack_name() const { return this->ctx->rack_name(); }

    /// @brief sets the warning that the rack status shows. An empty one clears it.
    void set_rack_warning(RackWarning warning) {
        this->ctx->set_rack_warning(std::move(warning));
    }

    Manager(
        synnax::rack::Rack rack,
        const std::shared_ptr<synnax::Synnax> &client,
        std::unique_ptr<Factory> factory,
        std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error> outbox,
        const ManagerConfig &cfg = {},
        const bypass::OutageConfig &outage = {},
        std::shared_ptr<spool::Spool> spool = nullptr,
        spool::Header segment_header = {}
    );

    /// @brief runs the main task manager loop, blocking until stop() is called or the
    /// connection to the Core fails. Safe to call stop() from another thread. A failed
    /// connection leaves the tasks running: call run again to reconnect, or close. It
    /// is not safe to call while a call is in progress.
    x::errors::Error run(const std::function<void()> &on_started = nullptr);

    /// @brief stops the task manager, halting all tasks and freeing resources.
    /// @param calls ends the Core calls of the client, so the tasks stop at once
    /// whatever the Core does. Null lets each call in progress finish.
    void stop(const std::shared_ptr<freighter::Canceler> &calls = nullptr);

    /// @brief tries once to write with client each task status that the Core has not
    /// taken, such as those that the canceler of stop cut. Call it once the tasks
    /// stopped.
    void finish_statuses(const synnax::status::Client &client) {
        this->statuses->finish(client);
    }

    /// @brief stops the tasks that a failed run left running. Call it on the thread of
    /// run once no run follows. Does nothing after a run that stop() ended.
    void close();

    /// @returns true while a worker that a stop detached still runs. The worker uses
    /// this Manager, so the Manager must not be freed until it returns.
    [[nodiscard]] bool detached_worker_running() const;

private:
    /// @brief the rack this manager belongs to.
    synnax::rack::Rack rack;
    /// @brief shared control authority states, fed by the manager's streamer.
    std::shared_ptr<control::States> control_states;
    /// @brief the latest status of each task on this Driver.
    std::shared_ptr<StatusCache> statuses;
    /// @brief the latest status of each device that a task on this Driver reports.
    std::shared_ptr<DeviceStatusCache> device_statuses;
    /// @brief shared context passed to all tasks.
    std::shared_ptr<SynnaxContext> ctx;
    /// @brief creates device-specific tasks.
    std::unique_ptr<Factory> factory;
    /// @brief how long a step of a command may run before the task manager warns, for
    /// a step with no limit of its own.
    x::telem::TimeSpan op_timeout;
    /// @brief interval between checks of the step limits.
    x::telem::TimeSpan poll_interval;
    /// @brief max time to wait for workers during shutdown before detaching.
    x::telem::TimeSpan shutdown_timeout;
    /// @brief number of worker threads for task operations.
    size_t worker_count;

    /// @brief an operation to be executed by a worker.
    struct Op {
        /// @brief types of operations that can be queued. RELEASE frees the live
        /// instance without a terminal status: a successor on another rack owns
        /// status reporting. A DEPLOY carrying the task body trusts it (boot);
        /// one without fetches the stored task on the worker, keeping the
        /// streamer loop off the network.
        enum class Type { DEPLOY, COMMAND, SHUTDOWN, REMOVE, RELEASE };
        Type type{};
        synnax::task::Key task_key;
        synnax::task::Task task;
        synnax::task::Command cmd;
        /// @brief the running start that this stop cancelled, or null.
        std::shared_ptr<Operation> cancelled;
    };

    /// @brief per-task state tracked by the manager. Exists exactly while the row is
    /// on this rack or this driver holds a live instance.
    struct Entry {
        /// @brief guards row and deployed_hash. Always taken after Manager::mu.
        std::mutex mu;
        /// @brief the last row seen for this task. Set events omit config, so a
        /// deploy must fetch the row instead of using this one.
        synnax::task::Task row;
        /// @brief the config hash instance was built from. Empty when instance is
        /// null.
        std::string deployed_hash;
        /// @brief the live instance, null when nothing is deployed. Guarded by
        /// processing: only the claiming worker touches it.
        std::unique_ptr<Task> instance;
        /// @brief true while a worker is processing an operation for this task.
        std::atomic<bool> processing{false};
        /// @brief the operation the claiming worker runs, null when idle. Guarded by
        /// Manager::mu.
        std::shared_ptr<Operation> op;
        /// @brief true while op is a boot deploy, which may start the task. Guarded
        /// by Manager::mu.
        bool booting = false;

        [[nodiscard]] bool relevant(const synnax::rack::Key rack) {
            std::lock_guard lock{this->mu};
            return this->row.rack == rack || this->instance != nullptr;
        }
    };

    /// @brief maps task keys to their state. Uses shared_ptr for stable references.
    std::unordered_map<synnax::task::Key, std::shared_ptr<Entry>> entries;
    /// @brief pending operations to be processed by workers.
    std::list<Op> op_queue;
    /// @brief notified when ops are queued or workers should wake.
    std::condition_variable cv;
    /// @brief a worker thread and its completion flag.
    struct Worker {
        std::thread thread;
        std::shared_ptr<std::atomic<bool>> done;
    };
    /// @brief worker threads that execute operations.
    std::vector<Worker> workers;
    /// @brief thread that checks the step limits of running operations.
    std::thread monitor_thread;
    /// @brief guards detached.
    mutable std::mutex detached_mu;
    /// @brief the completion flag of each worker that stop_workers detached.
    std::vector<std::shared_ptr<std::atomic<bool>>> detached;
    /// @brief controls worker and monitor thread lifecycle.
    x::breaker::Breaker breaker{x::breaker::Config{.name = "task.manager"}};
    /// @brief the number of runs started, which names the current run.
    std::atomic<uint64_t> runs{0};
    /// @brief the first run that served, 0 before it. A run up to it deploys the tasks
    /// that the previous Driver left.
    std::atomic<uint64_t> boot_run{0};

    /// @brief protects entries, op_queue, and streamer.
    std::mutex mu;
    /// @brief receives task set/delete/cmd events from the cluster.
    std::unique_ptr<synnax::framer::Streamer> streamer;
    /// @brief signals early shutdown before streamer is opened.
    std::atomic<bool> exit_early{false};
    /// @brief notified by stop, under mu, to end a wait between runs.
    std::condition_variable stopped;
    /// @brief set by the streamer when the Driver missed task changes. Read and written
    /// only on the thread that runs the streamer.
    bool missed = false;
    /// @brief true while the monitor loop's read of the control state runs.
    std::shared_ptr<std::atomic<bool>>
        control_reading = std::make_shared<std::atomic<bool>>(false);

    /// @brief channels used to receive task events.
    struct {
        synnax::channel::Channel task_set;
        synnax::channel::Channel task_delete;
        synnax::channel::Channel task_cmd;
        synnax::channel::Channel control_state;
        synnax::channel::Channel rack_set;
    } channels;
    /// @brief applies a series that the streamer read from one of channels.
    void process_series(synnax::channel::Key key, const x::telem::Series &series);

    /// @brief configures the tasks and applies the events of the Core until the
    /// streamer stops.
    x::errors::Error serve(const std::function<void()> &on_started);
    /// @brief opens the streamer for the task set, delete, and command channels, the
    /// control state channel, and the rack set channel.
    x::errors::Error open_streamer();
    /// @brief closes the streamer and clears it.
    x::errors::Error close_streamer();
    /// @brief reads the control state. A failed read ends a hold with the last mirror
    /// and leaves the read to the monitor loop, which tries again each poll.
    void read_control_states_or_retry();
    /// @brief loads and queues all existing tasks from the cluster.
    x::errors::Error configure_initial_tasks();
    /// @brief removes the tasks the Core no longer has and deploys each task it has.
    /// With known_kept set, a task that already has an entry only gets its row
    /// updated, so its instance runs on, as it does after a set event.
    x::errors::Error sync_tasks(bool known_kept);
    /// @brief cancels the running start of each task. Callers must hold mu.
    void cancel_starts();
    /// @brief stops all running tasks and cancels their running starts. Each task gets
    /// a worker of its own, so none waits for the stop of another.
    void stop_all_tasks();
    /// @brief re-reads this rack's name so a rename made before the streamer opened
    /// is not lost. Best-effort: a failed read is logged and keeps the boot name.
    void retrieve_rack_name();
    void process_rack_set(const x::telem::Series &series);
    /// @brief refreshes the local row for each changed task. Never deploys or stops;
    /// a rack move is acted on by the next start command.
    void process_task_set(const x::telem::Series &series);
    /// @brief handles task deletion events.
    void process_task_delete(const x::telem::Series &series);
    /// @brief handles task command events.
    void process_task_cmd(const x::telem::Series &series);
    /// @brief runs a start command, redeploying first when the config has changed.
    void process_start(const synnax::task::Command &cmd);
    /// @brief cancels the running start of the task and answers its queued starts,
    /// then runs the stop. Writes statuses, so call it without mu.
    void process_stop(const synnax::task::Command &cmd);
    /// @brief returns the entry for key, creating it if absent. Callers must hold mu.
    std::shared_ptr<Entry> entry_for(const synnax::task::Key &key);
    /// @brief drops the entry for key, unless the entry is still relevant or claimed by
    /// a worker. even_if_processing is for a worker's own entry. Callers must hold mu.
    /// @returns true when the entry was dropped.
    bool remove(const synnax::task::Key &key, bool even_if_processing = false);
    /// @brief removes the entry for key like remove, then drops the statuses of the
    /// task when the entry went. Takes mu, and waits for a status write of the task.
    void discard(
        const synnax::task::Key &key,
        Departure why,
        bool even_if_processing = false
    );
    /// @brief starts the worker pool and monitor thread.
    void start_workers();
    /// @brief adds one worker to the pool.
    void add_worker();
    /// @brief stops workers and waits for them to finish.
    void stop_workers();
    /// @brief main loop for worker threads - pops and executes operations until close.
    void worker_loop();
    /// @brief warns about steps that run past their limits.
    void monitor_loop();
    /// @brief executes a single operation on an entry.
    void
    execute_op(const Op &op, const std::shared_ptr<Entry> &entry, Operation &operation);
    /// @brief configures tsk, and configures it again, up to three times in all, while
    /// a save of a record that its hash covers, such as an ICD, moves the stored hash
    /// during the configure. Refuses a pinned start instead. When the hash moves, the
    /// starts that joined operation run again as their own commands, and a task that
    /// the save moved to another rack is released with a warning, along with its live
    /// instance. A failed read fails the deploy. tsk ends as the revision last
    /// configured.
    /// @param cmd_key the cmd_key given to the factory.
    /// @returns the configured task, or nullptr, and whether a factory handles tsk.
    std::pair<std::unique_ptr<Task>, bool> configure(
        synnax::task::Task &tsk,
        const Op &op,
        const std::string &cmd_key,
        const std::shared_ptr<Entry> &entry,
        Operation &operation
    );
    /// @brief clears the deployed hash so the next start rebuilds.
    static void clear_deploy(const std::shared_ptr<Entry> &entry);
    /// @brief tells the sender of a start command that the start began, so it waits
    /// for the result instead of taking the Driver as down. Does nothing for any other
    /// command.
    void announce_start(const synnax::task::Key &key, Operation &operation);
    /// @brief replaces a status that a previous Driver run or a run before a Core
    /// outage left stored: "Starting task" with a failed start, a stop step with a
    /// stopped task, and a running task with a stopped one. A task that the Core marked
    /// as stopped responding counts as running. Replaces only a status for this rack,
    /// does nothing once this Driver wrote a status for the task, and never starts the
    /// task. Call it after a boot deploy that configured the task, unless the deploy
    /// was cancelled. deployed_hash is the config hash of the instance that the deploy
    /// built, or empty for none.
    void replace_interrupted_status(
        const synnax::task::Task &tsk,
        const std::string &deployed_hash
    );
    /// @brief answers a pinned start whose config changed after the sender saw it.
    void refuse_pinned_start(const synnax::task::Task &tsk, Operation &operation);
    /// @brief answers a stop that cancelled the start of a task, which left no live
    /// instance.
    void answer_cancelled_start(const synnax::task::Key &key, Operation &operation);
    /// @brief answers a command for a task with no live instance with an error, so its
    /// sender does not wait out a timeout.
    void refuse_command(const synnax::task::Key &key, Operation &operation);
};
}
