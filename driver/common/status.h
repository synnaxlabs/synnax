// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <array>
#include <chrono>
#include <condition_variable>
#include <deque>
#include <mutex>
#include <optional>
#include <thread>

#include "absl/log/log.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/strings/strings.h"

#include "driver/common/common.h"
#include "driver/task/task.h"

namespace driver::common {
inline const std::string SCAN_CMD_TYPE = "scan";

/// @brief the field errors of a parser validation error.
struct FieldErrors {
    /// @brief the status data that holds the errors, as
    /// {"errors": [{"path", "message"}]}.
    x::json::json::object_t data;
    /// @brief each error on its own line, as "path: message".
    std::string description;
};

/// @brief returns the field errors of a parser validation error, or nothing for any
/// other error.
inline std::optional<FieldErrors> field_errors(const x::errors::Error &err) {
    if (!err.matches(x::errors::VALIDATION)) return std::nullopt;
    // Task destructors send statuses through here, so no JSON error may escape. A
    // malformed shape is plain error text.
    try {
        auto parsed = x::json::json::parse(err.data(), nullptr, false);
        if (!parsed.is_object() || !parsed.contains("errors") ||
            !parsed["errors"].is_array())
            return std::nullopt;
        std::vector<std::string> lines;
        for (const auto &field: parsed["errors"])
            lines.push_back(
                field.value("path", "") + ": " + field.value("message", "")
            );
        return FieldErrors{
            .data = parsed.get<x::json::json::object_t>(),
            .description = x::strings::join(lines, "\n"),
        };
    } catch (const x::json::json::exception &) { return std::nullopt; }
}

/// @brief returns the text of a configuration error, with each field error of a parser
/// validation error on its own line as "path: message".
inline std::string config_err_description(const x::errors::Error &err) {
    const auto fields = field_errors(err);
    return fields.has_value() ? fields->description : err.data();
}

/// @returns an error status of task for the reply to cmd, which the caller fills in.
inline synnax::task::Status
command_status(const synnax::task::Task &task, const synnax::task::Command &cmd) {
    return {
        .name = task.name,
        .variant = synnax::status::VARIANT_ERROR,
        .details =
            synnax::task::StatusDetails{
                .running = true,
                .cmd = cmd.key,
                .config_hash = task.config_hash,
            },
        .owner = synnax::task::resource_id(task.key),
    };
}

/// @brief a source of a background warning on a task status. A source earlier in this
/// order shows over a later one.
enum class Background {
    /// @brief the task waits for the Core to answer.
    CoreWait,
    /// @brief the queue of frames for the Core lags or drops frames.
    Forwarder,
    /// @brief an input of a calculation has no value yet.
    MissingInput,
    /// @brief the Core left out samples of the task, or did not send on old commands,
    /// since its start.
    LateSamples,
    /// @brief a deploy removed the tare of a channel.
    Tare,
    /// @brief a channel does not hold its values exactly.
    Scaling,
};

/// @brief the number of Background sources.
constexpr size_t BACKGROUND_SOURCES = 6;

/// @brief a utility structure for managing the state of tasks. A status that answers no
/// command is sent at most once per window, and only when it changes. Safe to call from
/// any thread.
struct StatusHandler {
    /// @brief the task context used to communicate state changes back to Synnax.
    const std::shared_ptr<driver::task::Context> ctx;
    /// @brief the raw synnax task.
    const synnax::task::Task task;

    StatusHandler(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const x::telem::TimeSpan window = x::telem::SECOND
    ):
        ctx(ctx),
        task(task),
        window(window.chrono()),
        sent_at(std::chrono::steady_clock::now() - this->window) {
        this->status.name = task.name;
        this->status.owner = synnax::task::resource_id(task.key);
        // The revision this instance was built from. A difference against the stored
        // hash is what the Console renders as drift.
        this->status.details.config_hash = task.config_hash;
        this->status.variant = synnax::status::VARIANT_SUCCESS;
        this->status.message = "Task configured";
    }

    /// @brief sends the command answers that wait for a write, then returns.
    ~StatusHandler() {
        this->stop_flusher();
        if (this->flusher.joinable()) this->flusher.join();
    }

    StatusHandler(const StatusHandler &) = delete;
    StatusHandler &operator=(const StatusHandler &) = delete;

    /// @brief drops a pending status and the command answers that wait for a write,
    /// and sends no more statuses that answer no command. Call it when a stop without a
    /// stop status starts. Such a task is being deleted, moved, or rebuilt, so it must
    /// write nothing more while its stop waits on hardware.
    void close() {
        {
            std::lock_guard lock(this->mu);
            this->answers.clear();
        }
        this->stop_flusher();
    }

    /// @brief resets the state handler to its initial state, with no background
    /// warning.
    void reset() {
        std::lock_guard lock(this->mu);
        this->reset_locked();
    }

    /// @brief registers err in the task state, with message saying what failed. A nil
    /// err is ignored and returns false. Otherwise, err overrides any accumulated error
    /// and the call returns true.
    bool error(const x::errors::Error &err, const std::string &message) {
        std::lock_guard lock(this->mu);
        return this->error_locked(err, message);
    }

    /// @brief registers err like error(), then sends it right away.
    void send_error(const x::errors::Error &err, const std::string &message) {
        std::unique_lock lock(this->mu);
        if (!this->error_locked(err, message)) return;
        this->status.details.running = false;
        this->set_err_text(message, err);
        this->maybe_set_status(lock);
    }

    /// @brief sends a warning to the task. If the task is in error state, the error is
    /// communicated instead.
    void send_warning(const std::string &message, const std::string &description) {
        std::unique_lock lock(this->mu);
        if (!this->accumulated_err) {
            this->status.variant = synnax::status::VARIANT_WARNING;
            this->set_text(message, description);
        } else
            this->set_err_text(this->accumulated_msg, this->accumulated_err);
        this->maybe_set_status(lock);
    }

    /// @brief sets the background warning of source, which shows while the task runs
    /// with no warning or error of its own. Each source holds its own warning, and the
    /// first source in Background order with one shows. An empty warning clears the
    /// warning of source. A warning or error of the task hides it, and clear_warning
    /// does not clear it. send_stop adds the description of each to the stop status and
    /// clears them. The flusher thread sends the change, so the caller never writes to
    /// the Core or waits for a write.
    void set_background_warning(const Background source, const Warning &warning) {
        std::lock_guard lock(this->mu);
        auto &slot = this->background[static_cast<size_t>(source)];
        if (this->closed || slot == warning) return;
        slot = warning;
        if (this->last.has_value()) this->defer(this->shown(*this->last));
    }

    /// @brief sets a fact about a task that runs well, which shows as the description
    /// of its status while the task has no other description, warning, or error. A note
    /// never changes the variant. An empty note, a stop, and reset clear it. The
    /// flusher thread sends the change, so the caller never writes to the Core.
    void set_note(const std::string &note) {
        std::lock_guard lock(this->mu);
        if (this->closed || this->note == note) return;
        this->note = note;
        if (this->last.has_value()) this->defer(this->shown(*this->last));
    }

    /// @brief sends the text and data of a task that runs with no error, at most once
    /// per window. A task that does not run, or that has an error, sends nothing and
    /// keeps its data. An active warning keeps its text and takes only the data. The
    /// flusher thread sends the status, so the caller never writes to the Core.
    void send_running(
        const std::string &message,
        const std::string &description,
        x::json::json::object_t data
    ) {
        std::lock_guard lock(this->mu);
        if (this->accumulated_err || !this->status.details.running) return;
        this->status.details.data = std::move(data);
        if (this->status.variant == synnax::status::VARIANT_SUCCESS)
            this->set_text(message, description);
        if (this->closed) return;
        this->last = this->status;
        this->defer(this->shown(this->status));
    }

    /// @brief sets the task-specific data of the statuses sent after it, until an error
    /// clears it. It sends nothing by itself.
    void set_data(std::optional<x::json::json::object_t> data) {
        std::lock_guard lock(this->mu);
        this->status.details.data = std::move(data);
    }

    void clear_warning() {
        std::unique_lock lock(this->mu);
        if (this->status.variant != synnax::status::VARIANT_WARNING) return;
        this->status.variant = synnax::status::VARIANT_SUCCESS;
        this->set_text("Task running");
        this->maybe_set_status(lock);
    }

    /// @brief marks the task as running and sends nothing. Call it before the task runs
    /// when send_start comes later, so that a warning between the two shows a running
    /// task.
    void set_running() {
        std::lock_guard lock(this->mu);
        this->status.details.running = true;
    }

    /// @brief sends a start message to the task state, using the provided command key
    /// as part of the state. If an error has been accumulated, then the error will be
    /// sent as part of the state. If the error is nil, then the task will be marked as
    /// running, and a warning sent since the last reset keeps its text. Skips the
    /// window because the Console waits for command acknowledgments keyed by cmd. A
    /// start that failed with x::errors::CANCELLED sends nothing and clears the error,
    /// since its operation answers it as stopped.
    void send_start(const std::string &cmd_key) {
        std::unique_lock lock(this->mu);
        // A start ended by its cancel is answered as stopped, and its error must not
        // answer the stop that follows.
        if (this->accumulated_err.matches(x::errors::CANCELLED)) {
            this->reset_locked();
            return;
        }
        this->status.details.cmd = cmd_key;
        if (!this->accumulated_err) {
            this->status.details.running = true;
            if (this->status.variant != synnax::status::VARIANT_WARNING)
                this->set_text("Started task");
        } else {
            this->status.variant = synnax::status::VARIANT_ERROR;
            this->status.details.running = false;
            this->set_err_text(this->accumulated_msg, this->accumulated_err);
        }
        this->set_status(lock);
    }

    /// @brief sends a stop message to the task state, using the provided command key as
    /// part of the state. If an error has been accumulated, then the error will be sent
    /// as part of the state. Regardless of the error state, the task will be marked as
    /// not running. Adds the description of each background warning, and clears them.
    /// Skips the window because the Console waits for command acknowledgments keyed by
    /// cmd.
    void send_stop(const std::string &cmd_key) {
        std::unique_lock lock(this->mu);
        this->status.details.cmd = cmd_key;
        this->status.details.running = false;
        if (this->accumulated_err) {
            this->status.variant = synnax::status::VARIANT_ERROR;
            this->set_err_text(this->accumulated_msg, this->accumulated_err);
        } else {
            this->status.variant = synnax::status::VARIANT_SUCCESS;
            this->set_text("Stopped task");
        }
        for (auto &warning: this->background) {
            if (warning.empty()) continue;
            auto &description = this->status.description;
            description += (description.empty() ? "" : " ") + warning.description;
            warning = {};
        }
        this->note.clear();
        this->set_status(lock);
    }

    /// @brief sends the final status of a task that stopped on its own, marked as not
    /// running. An accumulated error of the run is sent instead of the given status.
    /// Skips the window, since no later status of the run replaces it.
    void send_stopped(
        const std::string &variant,
        const std::string &message,
        const std::string &description
    ) {
        std::unique_lock lock(this->mu);
        this->status.details.running = false;
        if (this->accumulated_err) {
            this->status.variant = synnax::status::VARIANT_ERROR;
            this->set_err_text(this->accumulated_msg, this->accumulated_err);
        } else {
            this->status.variant = variant;
            this->set_text(message, description);
        }
        this->set_status(lock);
    }

    /// @brief answers cmd_key by re-sending the current status unchanged, for a command
    /// that needs no work. Skips the window because the Console waits for command
    /// acknowledgments keyed by cmd.
    void ack(const std::string &cmd_key, const bool running) {
        std::unique_lock lock(this->mu);
        this->status.details.running = running;
        this->status.details.cmd = cmd_key;
        this->set_status(lock);
    }

    /// @brief answers cmd_key for a command that neither starts nor stops the task:
    /// with the current status, or with err and message, which says what failed. The
    /// task keeps its state, so its own status shows again right after an error. Sends
    /// nothing once the handler is closed.
    void answer(
        const std::string &cmd_key,
        const x::errors::Error &err,
        const std::string &message
    ) {
        std::unique_lock lock(this->mu);
        if (this->closed) return;
        auto out = this->status;
        out.details.cmd = cmd_key;
        if (err) {
            out.variant = synnax::status::VARIANT_ERROR;
            set_err_text(out, message, err);
        }
        this->reply(lock, std::move(out));
    }

private:
    /// @brief orders writes to ctx. Held during a write, so a write that blocks on the
    /// Core never holds mu. A thread that holds mu only tries to lock it.
    std::mutex write_mu;
    /// @brief guards every field below except window and cv.
    std::mutex mu;
    /// @brief the wrapped raw task state that will be sent back to Synnax.
    synnax::task::Status status;
    /// @brief the accumulated error in the task state.
    x::errors::Error accumulated_err = x::errors::NIL;
    /// @brief what failed when accumulated_err occurred, sent as the status message.
    std::string accumulated_msg;
    /// @brief the shortest time between two statuses that answer no command.
    const std::chrono::nanoseconds window;
    /// @brief wakes the flusher when a status starts to wait or the handler closes.
    std::condition_variable cv;
    /// @brief command answers that wait for a write in progress. The flusher sends them
    /// in order, before pending and outside the window.
    std::deque<synnax::task::Status> answers;
    /// @brief the latest status that waits for the window to end.
    std::optional<synnax::task::Status> pending;
    /// @brief the last status written to ctx.
    synnax::task::Status sent;
    /// @brief when the current window started.
    std::chrono::steady_clock::time_point sent_at;
    /// @brief true once close is called.
    bool closed = false;
    /// @brief the background warning of each source, indexed by Background.
    std::array<Warning, BACKGROUND_SOURCES> background;
    /// @brief the note that shows while the task runs well. Empty when there is none.
    std::string note;
    /// @brief the last status the task sent, before background is applied.
    std::optional<synnax::task::Status> last;
    /// @brief sends the pending status when its window ends. Started on first use.
    std::thread flusher;

    /// @brief drops a pending status and ends the flusher once no answer waits.
    void stop_flusher() {
        {
            std::lock_guard lock(this->mu);
            this->closed = true;
            this->pending.reset();
        }
        this->cv.notify_one();
    }

    /// @brief implements reset. Requires mu.
    void reset_locked() {
        // An error clears the data, so its field errors leave with it.
        if (this->accumulated_err) this->status.details.data.reset();
        this->status.variant = synnax::status::VARIANT_SUCCESS;
        this->accumulated_err = x::errors::NIL;
        this->accumulated_msg.clear();
        this->background = {};
        this->note.clear();
    }

    /// @brief implements error. Requires mu.
    bool error_locked(const x::errors::Error &err, const std::string &message) {
        if (!err) return false;
        this->status.variant = synnax::status::VARIANT_ERROR;
        this->accumulated_err = err;
        this->accumulated_msg = message;
        return true;
    }

    /// @brief sets the status text. Every transition sets both fields, so a stale
    /// description never outlives the message it explained. Requires mu.
    void set_text(const std::string &message, const std::string &description = "") {
        this->status.message = message;
        this->status.description = description;
    }

    /// @brief sets the status text for err, and replaces the data with its field
    /// errors. Requires mu.
    void set_err_text(const std::string &message, const x::errors::Error &err) {
        set_err_text(this->status, message, err);
    }

    static void set_err_text(
        synnax::task::Status &status,
        const std::string &message,
        const x::errors::Error &err
    ) {
        auto fields = field_errors(err);
        status.message = message;
        status.description = fields.has_value() ? fields->description : err.data();
        status.details.data = fields.has_value()
                                ? std::optional(std::move(fields->data))
                                : std::nullopt;
    }

    [[nodiscard]] static bool
    same(const synnax::task::Status &a, const synnax::task::Status &b) {
        return a.variant == b.variant && a.message == b.message &&
               a.description == b.description &&
               a.details.running == b.details.running &&
               a.details.data == b.details.data;
    }

    /// @brief returns status with background and the note applied. Requires mu.
    [[nodiscard]] synnax::task::Status shown(synnax::task::Status status) const {
        if (!status.details.running ||
            status.variant != synnax::status::VARIANT_SUCCESS)
            return status;
        for (const auto &warning: this->background) {
            if (warning.empty()) continue;
            status.variant = synnax::status::VARIANT_WARNING;
            status.message = warning.message;
            status.description = warning.description;
            return status;
        }
        if (status.description.empty()) status.description = this->note;
        return status;
    }

    /// @brief hands status to the flusher, unless it equals the last one sent.
    /// Requires mu.
    void defer(synnax::task::Status status) {
        if (same(status, this->sent)) {
            this->pending.reset();
            return;
        }
        this->pending = std::move(status);
        this->wake_flusher();
    }

    /// @brief starts the flusher on first use and wakes it. Requires mu.
    void wake_flusher() {
        if (!this->flusher.joinable())
            this->flusher = std::thread([this] { this->flush(); });
        this->cv.notify_one();
    }

    /// @brief records status as the last one sent, and returns it stamped with the
    /// time. The caller then writes it to ctx under write_mu. Requires mu. A windowed
    /// send starts its window after the stamp, so two windowed stamps are a full window
    /// apart. Command answers start no window.
    synnax::task::Status take(synnax::task::Status status) {
        status.time = x::telem::Timestamp::now();
        this->sent = status;
        return status;
    }

    /// @brief sends the current status as the answer to its command key. Requires lock
    /// to hold mu, and releases it.
    void set_status(std::unique_lock<std::mutex> &lock) {
        auto out = this->status;
        // The key answers one command. Later unsolicited updates reuse this status
        // object and must not claim it.
        this->status.details.cmd = driver::task::NO_COMMAND;
        this->reply(lock, std::move(out));
    }

    /// @brief sends out outside the window, because the Console waits for command
    /// acknowledgments. The status of the task shows again after it, so out replaces a
    /// pending one. While another write is in progress, the flusher sends out after
    /// that write. Never waits for a write. Requires lock to hold mu, and releases it.
    void reply(std::unique_lock<std::mutex> &lock, synnax::task::Status out) {
        std::unique_lock write_lock(this->write_mu, std::try_to_lock);
        this->pending.reset();
        out = this->take(std::move(out));
        const bool queued = !write_lock.owns_lock() || !this->answers.empty();
        if (queued) {
            this->answers.push_back(out);
            this->wake_flusher();
        }
        // A command answer never shows background, so show it again after.
        if (!this->closed) this->defer(this->shown(this->status));
        this->last = this->status;
        lock.unlock();
        if (!queued) this->ctx->set_status(out);
    }

    /// @brief sends the current status, at most once per window. A status inside the
    /// window, or while another write is in progress, waits for the flusher, and only
    /// the latest one is sent. A status equal to the last one sent is not sent again.
    /// Never waits for a write. Requires lock to hold mu, and can release it.
    void maybe_set_status(std::unique_lock<std::mutex> &lock) {
        if (this->closed) return;
        this->last = this->status;
        auto status = this->shown(this->status);
        const auto now = std::chrono::steady_clock::now();
        // A write in progress can block on the Core, so the flusher sends this later.
        std::unique_lock write_lock(this->write_mu, std::try_to_lock);
        if (!write_lock.owns_lock() || !this->answers.empty() ||
            same(status, this->sent) || now - this->sent_at < this->window) {
            this->defer(std::move(status));
            return;
        }
        this->pending.reset();
        auto out = this->take(std::move(status));
        this->sent_at = std::chrono::steady_clock::now();
        lock.unlock();
        this->ctx->set_status(out);
    }

    /// @brief sends each command answer that waits, and each pending status when its
    /// window ends, until the handler closes and no answer waits.
    void flush() {
        std::unique_lock lock(this->mu);
        while (!this->closed || !this->answers.empty()) {
            if (this->answers.empty()) {
                if (!this->pending.has_value()) {
                    this->cv.wait(lock);
                    continue;
                }
                // Another thread can start a new window while the flusher waits.
                const auto deadline = this->sent_at + this->window;
                if (std::chrono::steady_clock::now() < deadline) {
                    this->cv.wait_until(lock, deadline);
                    continue;
                }
            }
            // write_mu comes before mu, and another writer can take the pending status
            // or start a window while mu is released.
            lock.unlock();
            {
                std::lock_guard write_lock(this->write_mu);
                lock.lock();
                synnax::task::Status status;
                if (!this->answers.empty()) {
                    status = std::move(this->answers.front());
                    this->answers.pop_front();
                    // The answer waited for the write before it.
                    status.time = x::telem::Timestamp::now();
                } else if (
                    !this->closed && this->pending.has_value() &&
                    std::chrono::steady_clock::now() >= this->sent_at + this->window
                ) {
                    status = this->take(std::move(*this->pending));
                    this->pending.reset();
                    this->sent_at = std::chrono::steady_clock::now();
                } else
                    continue;
                lock.unlock();
                this->ctx->set_status(status);
            }
            lock.lock();
        }
    }
};

/// @brief a utility function that appropriately handles configuration errors and
/// communicates them back to Synnax in the standard format. cmd_key is the start
/// command driving the deploy, NO_COMMAND at boot, or REDEPLOY. A failed configure
/// writes an error status, except at boot for a task that another rack runs. A failed
/// configure of a running task keeps the running state and config hash of its latest
/// status, since the live instance runs on. A successful configure writes no status:
/// the start that follows it answers the command. Only a configure with no command
/// auto-starts the task: a start command starts it with its own key, and a redeploy
/// leaves it stopped. An auto-start first writes a loading status, which the task
/// replaces when it answers the start. A disabled task gets no loading status: it
/// answers the start at once. cancel is passed to the auto-start. A configure that
/// fails with x::errors::CANCELLED writes no status, so the start is answered as
/// stopped.
inline std::pair<std::unique_ptr<task::Task>, bool> handle_config_err(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    std::pair<common::ConfigureResult, x::errors::Error> res,
    const std::string &cmd_key,
    x::breaker::Breaker &cancel
) {
    const bool commanded = cmd_key != driver::task::NO_COMMAND;
    if (res.second.matches(x::errors::CANCELLED))
        return {std::move(res.first.task), true};
    if (res.second) {
        synnax::task::Status status;
        status.owner = synnax::task::resource_id(task.key);
        status.name = task.name;
        // Unless an instance runs on, the status carries no config hash.
        status.details.running = false;
        status.variant = synnax::status::VARIANT_ERROR;
        status.message = "Failed to configure task";
        auto fields = field_errors(res.second);
        status.description = fields.has_value() ? fields->description
                                                : res.second.data();
        if (const auto live = ctx->latest_status(task.key);
            live.has_value() && live->details.running) {
            status.details = live->details;
            status.message = "Failed to deploy changes";
            status.description = "The task still runs its last deployed config. " +
                                 status.description;
        }
        status.details.data = fields.has_value()
                                ? std::optional(std::move(fields->data))
                                : std::nullopt;
        // Ack the start so a waiting caller resolves with the failure, not a timeout. A
        // redeploy answers no command, so its status shows as the state of the task.
        const bool redeploy = cmd_key == driver::task::REDEPLOY;
        status.details.cmd = redeploy ? driver::task::NO_COMMAND : cmd_key;
        // A task moved here runs on its old Driver until a start arrives.
        const bool moved = task.status.has_value() && task.status->details.running &&
                           task.status->details.rack != task.rack;
        if (!commanded && moved)
            LOG(WARNING) << "[driver] failed to configure task " << task.name << ": "
                         << res.second;
        else
            ctx->set_status(status);
        return {std::move(res.first.task), true};
    }
    if (!commanded && res.first.auto_start) {
        // A task may answer the start later, from its own thread. Until then, this
        // status replaces the one stored by the last run.
        if (!res.first.task->disabled()) {
            synnax::task::Status starting;
            starting.owner = synnax::task::resource_id(task.key);
            starting.name = task.name;
            starting.variant = synnax::status::VARIANT_LOADING;
            starting.message = "Starting task";
            starting.details.config_hash = task.config_hash;
            ctx->set_status(starting);
        }
        synnax::task::Command start_cmd{
            .task = task.key,
            .type = synnax::task::START_CMD_TYPE,
        };
        res.first.task->exec(start_cmd, cancel);
    }
    return {std::move(res.first.task), true};
}
}
