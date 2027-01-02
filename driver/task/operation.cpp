// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <utility>

#include "absl/log/log.h"

#include "driver/task/operation.h"

namespace driver::task {
Operation::Operation(
    Writer write,
    synnax::task::Key task,
    std::string name,
    synnax::task::Command cmd,
    std::string config_hash,
    const x::telem::TimeSpan limit
):
    cmd(std::move(cmd)),
    task(task),
    write(std::move(write)),
    name(std::move(name)),
    config_hash(std::move(config_hash)),
    step_started(x::telem::Timestamp::now()),
    limit(limit) {
    this->breaker.start();
}

Operation::~Operation() {
    this->breaker.stop();
}

void Operation::set_task(const std::string &name, const std::string &config_hash) {
    std::lock_guard lock{this->mu};
    this->name = name;
    this->config_hash = config_hash;
}

std::vector<synnax::task::Command>
Operation::change_config(const std::string &name, const std::string &config_hash) {
    std::lock_guard lock{this->mu};
    this->name = name;
    this->config_hash = config_hash;
    this->unanswered.clear();
    return std::exchange(this->joined, {});
}

std::pair<std::string, std::string> Operation::task_info() {
    std::lock_guard lock{this->mu};
    return {this->name, this->config_hash};
}

bool Operation::cancel(const synnax::task::Command &stop) {
    {
        std::lock_guard lock{this->mu};
        if (this->finished || this->closed) return false;
        this->stopped = true;
        if (!stop.key.empty()) this->stopping = stop;
        LOG(INFO) << "[task.operation] stop cancelling " << this->cmd << " on task "
                  << this->name;
    }
    this->breaker.stop();
    return true;
}

bool Operation::cancel(const std::string &cause) {
    {
        std::lock_guard lock{this->mu};
        if (this->finished || this->closed) return false;
        this->cause = cause;
        LOG(INFO) << "[task.operation] cancelling " << this->cmd << " on task "
                  << this->name << ": " << cause;
    }
    this->breaker.stop();
    return true;
}

bool Operation::join(
    const synnax::task::Command &start,
    const std::string &config_hash
) {
    std::lock_guard lock{this->mu};
    if (this->closed || this->finished || !this->breaker.running() ||
        this->cmd.type != synnax::task::START_CMD_TYPE || !this->current.has_value() ||
        this->config_hash.empty() || this->config_hash != config_hash)
        return false;
    this->joined.push_back(start);
    this->unanswered.push_back(start.key);
    return true;
}

std::vector<std::string> Operation::keys() const {
    std::vector<std::string> keys{this->cmd.key};
    for (const auto &start: this->joined)
        keys.push_back(start.key);
    return keys;
}

void Operation::send(
    synnax::task::Status status,
    const std::vector<std::string> &keys
) {
    for (const auto &key: keys) {
        status.details.cmd = key;
        this->write(status);
    }
}

void Operation::begin_step(const synnax::task::Status &status) {
    this->current = status;
    this->step_started = x::telem::Timestamp::now();
    this->warned = false;
}

void Operation::step(synnax::task::Status status, const x::telem::TimeSpan limit) {
    std::lock_guard write_lock{this->write_mu};
    std::vector<std::string> keys;
    {
        std::lock_guard lock{this->mu};
        if (this->finished) {
            LOG(ERROR) << "[task.operation] dropped step '" << status.message
                       << "' sent after the final status of " << this->cmd;
            return;
        }
        this->begin_step(status);
        this->limit = limit;
        this->unanswered.clear();
        keys = this->keys();
    }
    this->send(std::move(status), keys);
}

void Operation::answer(synnax::task::Status status) {
    std::lock_guard write_lock{this->write_mu};
    std::vector<std::string> keys;
    {
        std::lock_guard lock{this->mu};
        if (this->finished)
            keys = {""};
        else {
            if (status.variant == synnax::status::VARIANT_LOADING)
                this->begin_step(status);
            else {
                this->finished = true;
                if (status.variant == synnax::status::VARIANT_ERROR)
                    this->error = status;
            }
            this->unanswered.clear();
            keys = this->keys();
        }
    }
    this->send(std::move(status), keys);
}

void Operation::fail(synnax::task::Status status) {
    std::lock_guard write_lock{this->write_mu};
    {
        std::lock_guard lock{this->mu};
        this->error = status;
    }
    this->write(status);
}

std::optional<synnax::task::Status> Operation::failure() {
    std::lock_guard lock{this->mu};
    return this->error;
}

void Operation::check(const x::telem::Timestamp now) {
    std::lock_guard write_lock{this->write_mu};
    std::vector<std::pair<synnax::task::Status, std::vector<std::string>>> out;
    {
        std::lock_guard lock{this->mu};
        if (this->closed || this->finished || this->error.has_value()) return;
        if (this->current.has_value() && !this->unanswered.empty())
            out.emplace_back(*this->current, std::exchange(this->unanswered, {}));
        if (this->stopping.has_value()) {
            synnax::task::Status status;
            status.owner = synnax::task::resource_id(this->task);
            status.name = this->name;
            status.variant = synnax::status::VARIANT_LOADING;
            status.message = STOPPING_MESSAGE;
            status.description = "Cancelling the start.";
            status.details.config_hash = this->config_hash;
            out.emplace_back(std::move(status), std::vector{this->stopping->key});
            this->stopping.reset();
        }
        if (!this->warned && now - this->step_started > this->limit) {
            this->warned = true;
            if (!this->current.has_value())
                LOG(WARNING) << "[task.operation] " << this->cmd << " on task "
                             << this->name << " has run past its limit of "
                             << this->limit;
            else {
                LOG(WARNING) << "[task.operation] step '" << this->current->message
                             << "' of " << this->cmd << " on task " << this->name
                             << " has run past its limit of " << this->limit;
                auto status = *this->current;
                status.description = "Still working after " + this->limit.to_string() +
                                     ".";
                out.emplace_back(std::move(status), this->keys());
            }
        }
    }
    for (auto &[status, keys]: out) {
        status.time = now;
        this->send(std::move(status), keys);
    }
}

std::vector<synnax::task::Command> Operation::close(const std::string &deployed_hash) {
    std::lock_guard write_lock{this->write_mu};
    synnax::task::Status status;
    std::vector<std::string> keys;
    {
        std::lock_guard lock{this->mu};
        this->closed = true;
        if (this->finished) return {};
        if (this->breaker.running()) return std::exchange(this->joined, {});
        if (this->cmd.type != synnax::task::START_CMD_TYPE) {
            this->stop_answered = this->stopped && !this->error.has_value();
            return {};
        }
        this->finished = true;
        keys = this->keys();
        status.owner = synnax::task::resource_id(this->task);
        status.name = this->name;
        status.details.running = false;
        status.details.config_hash = deployed_hash;
        if (this->stopped) {
            this->stop_answered = true;
            status.variant = synnax::status::VARIANT_SUCCESS;
            status.message = "Stopped task";
            status.description = "A stop ended the start before it finished.";
        } else {
            status.variant = synnax::status::VARIANT_ERROR;
            status.message = "Failed to start task";
            status.description = this->cause +
                                 " while the task was starting. Start the task again.";
        }
    }
    this->send(std::move(status), keys);
    return {};
}

bool Operation::ended_by_stop() {
    std::lock_guard lock{this->mu};
    return this->stop_answered;
}
}
