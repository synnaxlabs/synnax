// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <mutex>
#include <stdexcept>
#include <string>
#include <unordered_set>
#include <utility>
#include <vector>

#include "x/cpp/json/json.h"

#include "driver/modbus/device/server.h"
#include "driver/modbus/scan_task.h"

namespace driver::modbus {
namespace srv = ::synnax::modbus::server;

namespace {
/// @returns whether two serial settings open separate connections: by another path to
/// the port, or with other line settings.
bool separate_connections(const device::Serial &a, const device::Serial &b) {
    return device::port_name(a.port) != device::port_name(b.port) ||
           a.line() != b.line();
}
}

ScanCommandArgs::ScanCommandArgs(x::json::Parser &parser) {
    if (!parser.has("server_connection")) {
        this->connection = device::ConnectionConfig(parser.child("connection"));
        this->requests = device::RequestConfig(parser.optional_child("requests"));
        return;
    }
    const auto conn = srv::parse_connection(parser.child("server_connection"));
    const auto policy = srv::RequestPolicy::parse(
        parser.optional_child("request_policy")
    );
    if (!parser.ok()) return;
    try {
        this->connection = device::from_server(conn);
    } catch (const std::out_of_range &) {
        parser.field_err("server_connection.parity", "must be none, even, or odd");
    }
    this->requests = device::from_server(policy);
}

Scanner::Scanner(
    std::shared_ptr<task::Context> ctx,
    synnax::task::Task task,
    std::shared_ptr<device::Manager> devices
):
    ctx(std::move(ctx)), task(std::move(task)), devices(std::move(devices)) {}

common::ScannerConfig Scanner::config() const {
    return common::ScannerConfig{.log_prefix = SCAN_LOG_PREFIX};
}

std::pair<std::vector<synnax::device::Device>, x::errors::Error>
Scanner::scan(const common::ScannerContext &) {
    auto [servers, err] = this->ctx->client->modbus.servers.retrieve(
        srv::Where{.rack = this->task.rack}
    );
    if (err) return {{}, err};
    auto statuses = this->check(servers);
    if (const auto set_err = this->set_statuses(statuses))
        LOG(ERROR) << SCAN_LOG_PREFIX << "failed to propagate statuses: " << set_err;
    return {{}, x::errors::NIL};
}

std::vector<srv::Status> Scanner::check(const std::vector<srv::Server> &servers) {
    std::unordered_set<std::string> keys;
    std::vector<srv::Status> statuses;
    statuses.reserve(servers.size());
    for (const auto &server: servers) {
        keys.insert(server.key.to_string());
        this->check_health(
            server,
            statuses.emplace_back(
                srv::Status{
                    .name = server.name,
                    .details = {.rack = server.rack, .server = server.key},
                    .owner = srv::resource_id(server.key),
                }
            )
        );
    }
    std::lock_guard lock(this->mu);
    std::erase_if(this->checks, [&](const auto &entry) {
        return !keys.contains(entry.first);
    });
    return statuses;
}

bool Scanner::exec(
    synnax::task::Command &cmd,
    const synnax::task::Task &,
    const std::shared_ptr<task::Context> &
) {
    if (cmd.type == TEST_CONNECTION_CMD_TYPE) {
        this->test_connection(cmd);
        return true;
    }
    return false;
}

void Scanner::release_stale(
    std::unique_lock<std::mutex> &lock,
    const device::ConnectionConfig &cfg
) {
    if (cfg.transport != device::Transport::RTU) return;
    const auto endpoint = cfg.endpoint();
    this->probed.wait(lock, [&] { return !this->probing.contains(endpoint); });
    std::erase_if(this->checks, [&](const auto &entry) {
        const auto &held = entry.second.dev->config();
        return held.endpoint() == endpoint &&
               separate_connections(held.serial, cfg.serial);
    });
}

x::errors::Error Scanner::set_statuses(std::vector<srv::Status> &statuses) const {
    if (statuses.empty()) return x::errors::NIL;
    // A probe can take a full timeout, so a server may move or go away first.
    auto [current, err] = this->ctx->client->modbus.servers.retrieve(
        srv::Where{.rack = this->task.rack}
    );
    if (err) return err;
    std::unordered_map<std::string, const srv::Server *> by_key;
    for (const auto &server: current)
        by_key[server.key.to_string()] = &server;
    std::erase_if(statuses, [&by_key](srv::Status &status) {
        const auto it = by_key.find(status.details.server.to_string());
        if (it == by_key.end()) return true;
        status.name = it->second->name;
        return false;
    });
    if (statuses.empty()) return x::errors::NIL;
    return this->ctx->client->statuses.set(statuses);
}

void Scanner::check_health(const srv::Server &server, srv::Status &status) {
    const auto key = server.key.to_string();
    const auto props = device::from_server(server);
    std::unique_lock lock(this->mu);
    // The server's old check would hold its port through the old path or line
    // settings.
    if (const auto held = this->checks.find(key); held != this->checks.end()) {
        const auto &old = held->second.dev->config().serial;
        if (separate_connections(old, props.connection.serial))
            this->checks.erase(held);
    }
    auto [d, err] = this->devices->acquire(props.connection, props.requests);
    if (err)
        this->checks.erase(key);
    else {
        const auto prev = this->checks.find(key);
        const bool replied = prev != this->checks.end() &&
                             d->last_reply() >= prev->second.time;
        if (!replied) {
            const auto endpoint = props.connection.endpoint();
            this->probing.insert(endpoint);
            lock.unlock();
            err = d->probe();
            lock.lock();
            this->probing.erase(endpoint);
            this->probed.notify_all();
        }
        this->checks[key] = Check{
            .dev = d,
            .time = device::Connection::Clock::now(),
        };
        const auto stats = d->stats();
        status.details.stats = srv::Stats{
            .requests = stats.requests,
            .retries = stats.retries,
            .timeouts = stats.timeouts,
            .exceptions = stats.exceptions,
            .last_response = stats.last_response,
            .max_response = stats.max_response,
        };
    }
    // A connection test that releases the check must also release the connection.
    d.reset();
    lock.unlock();
    status.time = x::telem::Timestamp::now();
    status.details.connected = !err;
    if (err) {
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = "Failed to reach server";
        status.description = err.data();
        return;
    }
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Server connected";
}

void Scanner::test_connection(const synnax::task::Command &cmd) {
    x::json::Parser parser(cmd.args);
    const ScanCommandArgs args(parser);
    synnax::task::Status status{
        .name = this->task.name,
        .variant = synnax::status::VARIANT_ERROR,
        .details =
            synnax::task::StatusDetails{
                .running = true,
                .cmd = cmd.key,
                .config_hash = task.config_hash,
            },
        .owner = synnax::task::resource_id(this->task.key),
    };
    if (!parser.ok()) {
        status.message = "Failed to parse test command";
        status.description = common::config_err_description(parser.error());
        status.details.data = parser.error_json();
        ctx->set_status(status);
        return;
    }
    auto [dev, err] = [&] {
        std::unique_lock lock(this->mu);
        this->release_stale(lock, args.connection);
        return this->devices->acquire(args.connection, args.requests);
    }();
    if (!err) err = dev->probe();
    if (err) {
        status.message = "Failed to connect to device";
        status.description = err.data();
        ctx->set_status(status);
        return;
    }
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Connected to device";
    ctx->set_status(status);
}
}
