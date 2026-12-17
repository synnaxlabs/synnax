// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <map>
#include <memory>
#include <mutex>
#include <set>
#include <string>
#include <thread>
#include <tuple>
#include <utility>
#include <variant>
#include <vector>

#include "driver/bus/tasks.h"
#include "driver/icd/retrieve.h"
#include "driver/transport/errors.h"

namespace driver::bus {
namespace {
/// @returns the channel of each key in commands, or a channel with only its key when
/// channels does not hold it.
std::vector<synnax::channel::Channel> command_channels(
    const std::set<synnax::channel::Key> &commands,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels
) {
    std::vector<synnax::channel::Channel> out;
    out.reserve(commands.size());
    for (const auto key: commands) {
        const auto it = channels.find(key);
        out.push_back(
            it != channels.end() ? it->second : synnax::channel::Channel{.key = key}
        );
    }
    return out;
}
}

Sink::Sink(
    Acquire acquire,
    Sender sender,
    const std::vector<synnax::channel::Channel> &commands
):
    common::Sink(commands), acquire(std::move(acquire)), sender(std::move(sender)) {}

x::errors::Error Sink::start(const std::string &, x::breaker::Breaker &) {
    auto [conn, err] = this->acquire();
    if (err) return err;
    this->conn = std::move(conn);
    this->sender.reset();
    {
        std::lock_guard lock(this->held_mu);
        this->held = {};
    }
    if (!this->sender.periodic()) return x::errors::NIL;
    this->running = true;
    this->sends = std::thread(&Sink::run, this);
    return x::errors::NIL;
}

x::errors::Error Sink::stop() {
    {
        std::lock_guard lock(this->mu);
        this->running = false;
    }
    this->cv.notify_all();
    if (this->sends.joinable()) this->sends.join();
    this->conn = nullptr;
    return x::errors::NIL;
}

x::errors::Error Sink::write(x::telem::Frame &frame) {
    std::lock_guard lock(this->mu);
    auto guard = this->conn->lock();
    const auto t = guard.transport();
    auto [warning, err] = this->sender.write(t, frame);
    if (!t.second && transport::closes(err)) guard.fail(err);
    this->warn(std::move(warning));
    return err;
}

common::Warning Sink::held_warning() {
    std::lock_guard lock(this->held_mu);
    return this->held;
}

void Sink::run() {
    std::unique_lock lock(this->mu);
    while (this->running) {
        const auto wait = this->send();
        this->cv.wait_for(lock, wait.chrono(), [this] { return !this->running; });
    }
}

x::telem::TimeSpan Sink::send() {
    auto guard = this->conn->lock();
    auto [t, err] = guard.transport();
    x::telem::TimeSpan wait;
    if (err)
        // A closed transport sends nothing until the connection may open it again.
        wait = x::telem::TimeSpan(
            this->conn->retry_at() - std::chrono::steady_clock::now()
        );
    else {
        std::tie(wait, err) = this->sender.send(*t);
        if (transport::closes(err)) guard.fail(err);
    }
    common::Warning warning;
    if (err) warning = {.message = "Failed to send message", .description = err.data()};
    {
        std::lock_guard lock(this->held_mu);
        if (warning == this->held) return wait;
        this->held = std::move(warning);
    }
    this->warning_changed();
    return wait;
}

std::pair<common::ConfigureResult, x::errors::Error> configure_targets(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const synnax::task::StartConfig &cfg,
    const std::vector<synnax::bus::WriteTarget> &targets,
    Acquire acquire,
    const bool datagram,
    const Header &header
) {
    std::set<synnax::icd::Key> icds;
    std::set<synnax::channel::Key> commands;
    for (const auto &target: targets) {
        icds.insert(target.icd);
        for (const auto &b: target.message.bindings)
            if (const auto *cb = std::get_if<synnax::icd::ChannelWriteBinding>(&b);
                cb != nullptr)
                commands.insert(cb->channel);
    }
    auto [resources, retrieve_err] = icd::retrieve(*ctx->client, icds, commands);
    if (retrieve_err) return {common::ConfigureResult{}, retrieve_err};
    auto [sender, sender_err] = Sender::create(
        targets,
        resources.icds,
        resources.channels,
        resources.enumerations,
        datagram,
        std::chrono::steady_clock::now,
        header
    );
    if (sender_err) return {common::ConfigureResult{}, sender_err};
    return {
        common::ConfigureResult{
            .task = std::make_unique<common::WriteTask>(
                task,
                ctx,
                common::unlimited_retry_config(task.name),
                std::make_unique<Sink>(
                    std::move(acquire),
                    std::move(sender),
                    command_channels(commands, resources.channels)
                )
            ),
            .auto_start = cfg.auto_start,
        },
        x::errors::NIL,
    };
}
}
