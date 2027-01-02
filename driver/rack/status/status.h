// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <utility>

#include "absl/log/log.h"

#include "client/cpp/connection/checker.h"
#include "client/cpp/status/status.h"
#include "client/cpp/synnax.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/loop/loop.h"
#include "x/cpp/strings/strings.h"

#include "driver/common/factory.h"
#include "driver/pipeline/base.h"
#include "driver/rack/gate/gate.h"
#include "driver/task/task.h"

namespace driver::rack::status {
const std::string INTEGRATION_NAME = "rack_status";
const std::string LEGACY_HEARTBEAT_TYPE = "heartbeat";
const std::string TASK_NAME = "Rack Status";
const std::string TASK_TYPE = "rack_status";
const auto EMISSION_RATE = x::telem::HERTZ * 1;
/// @brief a gap between good heartbeats after which the Core may have marked the tasks
/// of the rack as stopped.
const auto LATE_GAP = EMISSION_RATE.period() * 3;

/// @brief the variant, message, and description that each heartbeat reports.
struct Health {
    /// @brief the status variant, such as success or error.
    std::string variant = ::synnax::status::VARIANT_SUCCESS;
    /// @brief what the heartbeat reports, in one short line.
    std::string message = "Driver is running";
    /// @brief why, and what to do now. Empty when the Driver is healthy.
    std::string description;
};

const std::string CLOCK_TROUBLESHOOTING_URL = "https://docs.synnaxlabs.com/reference/"
                                              "enterprise/troubleshooting"
                                              "#clock-out-of-sync-with-the-core";

/// @brief returns warning as a health when health is a success, and health otherwise.
inline Health with_warning(const Health &health, const task::RackWarning &warning) {
    if (health.variant != ::synnax::status::VARIANT_SUCCESS || warning.empty())
        return health;
    return Health{
        .variant = ::synnax::status::VARIANT_WARNING,
        .message = warning.message,
        .description = warning.description,
    };
}

/// @brief returns a warning when the clock skew in conn exceeds its threshold, and
/// health otherwise. A health that is not a success takes precedence.
inline Health
with_clock_skew(const Health &health, const synnax::connection::State &conn) {
    if (health.variant != ::synnax::status::VARIANT_SUCCESS ||
        !conn.clock_skew_exceeded)
        return health;
    const auto *const direction = conn.clock_skew > x::telem::TimeSpan::ZERO()
                                    ? "ahead of"
                                    : "behind";
    return Health{
        .variant = ::synnax::status::VARIANT_WARNING,
        .message = "Clock out of sync with the Core",
        .description = "The clock of this host is " +
                       conn.clock_skew.abs().to_string() + " " + direction +
                       " the Core, more than the " +
                       conn.clock_skew_threshold.to_string() +
                       " limit. Synchronize both clocks with NTP. See " +
                       CLOCK_TROUBLESHOOTING_URL + ".",
    };
}

/// @brief a health that another thread raises and clears. Safe for concurrent use.
class Alert {
    mutable std::mutex mu;
    std::optional<Health> health;

public:
    /// @brief makes the heartbeat report health.
    void raise(Health health) {
        std::lock_guard lock(this->mu);
        this->health = std::move(health);
    }

    /// @brief makes the heartbeat report its own health again.
    void clear() {
        std::lock_guard lock(this->mu);
        this->health.reset();
    }

    /// @returns the raised health, or std::nullopt when none is raised.
    [[nodiscard]] std::optional<Health> get() const {
        std::lock_guard lock(this->mu);
        return this->health;
    }
};

/// @brief returns the health that the first raised alert of alerts raised when health
/// is a success, and health otherwise.
inline Health
with_alerts(const Health &health, const std::vector<std::shared_ptr<Alert>> &alerts) {
    if (health.variant != ::synnax::status::VARIANT_SUCCESS) return health;
    for (const auto &alert: alerts)
        if (auto raised = alert->get()) return *raised;
    return health;
}

/// @brief returns the health that the first raised notice of notices raised when health
/// is a success. That health, or an error health, gets the description of each other
/// raised notice, so it cannot hide them. Other healths are returned unchanged.
inline Health
with_notices(const Health &health, const std::vector<std::shared_ptr<Alert>> &notices) {
    if (health.variant != ::synnax::status::VARIANT_SUCCESS &&
        health.variant != ::synnax::status::VARIANT_ERROR)
        return health;
    auto out = health;
    for (const auto &notice: notices) {
        const auto raised = notice->get();
        if (!raised) continue;
        if (out.variant == ::synnax::status::VARIANT_SUCCESS)
            out = *raised;
        else
            out.description += " " + raised->description;
    }
    return out;
}

/// @brief what the heartbeat needs while the rack holds the Core calls of its tasks.
struct Hold {
    /// @brief writes the rack status, and no gate holds it. Null writes with the client
    /// of the task context.
    std::shared_ptr<synnax::Synnax> client;
    /// @brief holds the Core calls of tasks. While it is closed, the heartbeat writes
    /// only the rack status.
    std::shared_ptr<gate::Gate> gate = std::make_shared<gate::Gate>();
    /// @brief the health that the heartbeat reports over every other health.
    std::shared_ptr<Alert> update = std::make_shared<Alert>();
};

class Source final : public driver::pipeline::Base {
    /// @brief the key of the rack the heartbeat is for.
    const synnax::rack::Key rack_key;
    const synnax::task::Task task;
    /// @brief the loop used to control the emission rate of the heartbeat.
    x::loop::Timer loop;
    std::shared_ptr<task::Context> ctx;
    const Health health;
    std::vector<std::shared_ptr<Alert>> alerts;
    std::vector<std::shared_ptr<Alert>> notices;
    Hold hold;

public:
    Source(
        const synnax::rack::Rack &rack,
        synnax::task::Task task,
        const std::shared_ptr<task::Context> &ctx,
        Health health,
        std::vector<std::shared_ptr<Alert>> alerts,
        std::vector<std::shared_ptr<Alert>> notices,
        Hold hold,
        const x::loop::HostClock &clock
    ):
        Base(
            x::breaker::Config{
                .name = TASK_NAME,
                .base_interval = 1 * x::telem::SECOND,
                .max_retries = x::breaker::RETRY_INFINITELY,
                .scale = 1.05f,
                .max_interval = 5 * x::telem::SECOND,
            },
            TASK_NAME
        ),
        rack_key(rack.key),
        task(std::move(task)),
        loop(clock.timer(EMISSION_RATE.period())),
        ctx(ctx),
        health(std::move(health)),
        alerts(std::move(alerts)),
        notices(std::move(notices)),
        hold(std::move(hold)) {
        if (this->hold.client == nullptr) this->hold.client = ctx->client;
    }

    /// @brief sets the started status, then starts the heartbeat. It is the latest
    /// status of the task when this returns, so the task manager never keeps a status
    /// that the last run left.
    bool start() override {
        auto stat = this->task_status("Started", true);
        this->ctx->set_status(stat);
        return Base::start();
    }

    void run() override {
        bool resend_pending = false;
        size_t failures = 0;
        x::breaker::SparseLog sparse_log;
        auto last_beat = x::telem::Timestamp::now();
        // The first heartbeat waits for nothing. The task manager opens its command
        // stream before it builds any task, so the Driver already takes commands.
        for (; this->breaker.running(); this->loop.wait(this->breaker)) {
            const auto health = with_notices(
                this->hold.update->get().value_or(with_clock_skew(
                    with_warning(
                        with_alerts(this->health, this->alerts),
                        this->ctx->rack_warning()
                    ),
                    this->ctx->client->connectivity->state()
                )),
                this->notices
            );
            synnax::rack::Status status{
                .name = this->ctx->rack_name(),
                .variant = health.variant,
                .message = health.message,
                .description = x::strings::start_sentence(health.description),
                .time = x::telem::Timestamp::now(),
                .details = synnax::rack::StatusDetails{.running = true},
                .owner = synnax::rack::resource_id(this->rack_key),
            };
            if (const auto err = this->hold.client->statuses.set(status); err) {
                // The Driver stops, and the stop of this task comes next.
                if (err.matches(x::errors::CANCELLED)) continue;
                if (sparse_log.should_log(++failures, err.type()))
                    LOG(ERROR) << "[rack_status] error updating status, failure "
                               << failures << " in a row: " << err;
                // Task status writes also fail while the Core is out of reach.
                resend_pending = true;
                continue;
            }
            failures = 0;
            if (this->hold.gate->closed()) {
                resend_pending = true;
                continue;
            }
            VLOG(1) << "[rack_status] successfully set status for rack "
                    << this->rack_key;
            // A sleep or a slow write leaves a gap without a failed write.
            const auto now = x::telem::Timestamp::now();
            if (now - last_beat > LATE_GAP) resend_pending = true;
            last_beat = now;
            // A re-send also writes the device statuses that changed.
            if (!resend_pending && !this->ctx->statuses_stale()) {
                if (const auto flush_err = this->ctx->flush_device_statuses())
                    LOG(ERROR) << "[rack_status] failed to write device statuses: "
                               << flush_err;
                continue;
            }
            if (const auto resend_err = this->ctx->resend_statuses()) {
                LOG(ERROR) << "[rack_status] failed to send statuses again: "
                           << resend_err;
                continue;
            }
            resend_pending = false;
        }
        auto stat = this->task_status("Stopped", false);
        this->ctx->set_status(stat);
    };

    void stopped_with_err(const x::errors::Error &err) override {
        synnax::task::Status stat{
            .name = this->task.name,
            .variant = ::synnax::status::VARIANT_ERROR,
            .message = "Failed to report Driver status",
            .description = err.data(),
            .time = x::telem::Timestamp::now(),
            .details =
                synnax::task::StatusDetails{
                    .running = false,
                    .config_hash = this->task.config_hash,
                },
            .owner = synnax::task::resource_id(this->task.key),
        };
        this->ctx->set_status(stat);
    }

private:
    [[nodiscard]] synnax::task::Status
    task_status(const std::string &message, const bool running) const {
        return synnax::task::Status{
            .name = this->task.name,
            .variant = ::synnax::status::VARIANT_SUCCESS,
            .message = message,
            .time = x::telem::Timestamp::now(),
            .details =
                synnax::task::StatusDetails{
                    .running = running,
                    .config_hash = this->task.config_hash,
                },
            .owner = synnax::task::resource_id(this->task.key),
        };
    }
};

/// @brief a task that periodically
/// to indicate that the Driver is still alive.
class Task final : public driver::task::Task {
    Source pipe;

public:
    Task(
        const synnax::rack::Rack &rack,
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx,
        Health health = {},
        std::vector<std::shared_ptr<Alert>> alerts = {},
        std::vector<std::shared_ptr<Alert>> notices = {},
        Hold hold = {},
        const x::loop::HostClock &clock = {}
    ):
        pipe(
            rack,
            task,
            ctx,
            std::move(health),
            std::move(alerts),
            std::move(notices),
            std::move(hold),
            clock
        ) {
        this->pipe.start();
    }

    /// @brief implements driver::task::Task.
    std::string name() const override { return TASK_NAME; }

    /// @brief stop the heartbeat process
    void stop(bool will_reconfigure) override { this->pipe.stop(); }

    /// @brief configures the heartbeat task.
    static std::unique_ptr<task::Task> configure(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        Health health = {},
        std::vector<std::shared_ptr<Alert>> alerts = {},
        std::vector<std::shared_ptr<Alert>> notices = {},
        Hold hold = {}
    ) {
        if (!task.rack.has_value()) {
            synnax::task::Status stat{
                .name = TASK_NAME,
                .variant = ::synnax::status::VARIANT_ERROR,
                .message = "Status task is not on a rack",
                .owner = synnax::task::resource_id(task.key),
            };
            ctx->set_status(stat);
            return nullptr;
        }
        auto [rack, rack_err] = ctx->client->racks.retrieve(*task.rack);
        if (rack_err) {
            synnax::task::Status stat{
                .name = TASK_NAME,
                .variant = ::synnax::status::VARIANT_ERROR,
                .message = "Failed to retrieve rack for status task",
                .description = rack_err.data(),
                .owner = synnax::task::resource_id(task.key),
            };
            ctx->set_status(stat);
            return nullptr;
        }
        return std::make_unique<Task>(
            rack,
            task,
            ctx,
            std::move(health),
            std::move(alerts),
            std::move(notices),
            std::move(hold)
        );
    }
};

struct Factory final : task::Factory {
    /// @brief what the heartbeat of each configured task reports.
    const Health health;
    /// @brief the healths that the heartbeat reports over a health that is a success,
    /// the first raised one first.
    const std::vector<std::shared_ptr<Alert>> alerts;
    /// @brief the healths that the heartbeat reports only when nothing else, the clock
    /// skew included, makes it report another health. An error adds their descriptions.
    const std::vector<std::shared_ptr<Alert>> notices;
    /// @brief what the heartbeat needs while the rack holds the Core calls of tasks.
    const Hold hold;

    explicit Factory(
        Health health = {},
        std::vector<std::shared_ptr<Alert>> alerts = {},
        std::vector<std::shared_ptr<Alert>> notices = {},
        Hold hold = {}
    ):
        health(std::move(health)),
        alerts(std::move(alerts)),
        notices(std::move(notices)),
        hold(std::move(hold)) {}

    std::pair<std::unique_ptr<task::Task>, bool> configure_task(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) override {
        if (task.type == TASK_TYPE)
            return {
                Task::configure(
                    ctx,
                    task,
                    this->health,
                    this->alerts,
                    this->notices,
                    this->hold
                ),
                true
            };
        return {nullptr, false};
    }

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<task::Task>>>
    configure_initial_tasks(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) override {
        common::delete_legacy_task_by_type(
            rack,
            LEGACY_HEARTBEAT_TYPE,
            INTEGRATION_NAME
        );
        return common::configure_initial_factory_tasks(
            this,
            ctx,
            rack,
            TASK_NAME,
            TASK_TYPE,
            INTEGRATION_NAME,
            cancel
        );
    }

    std::string name() override { return INTEGRATION_NAME; }
};
}
