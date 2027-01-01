// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <memory>
#include <mutex>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

#include "driver/transport/connection.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"

namespace driver::transport {
Connection::Connection(Config cfg):
    cfg(std::move(cfg)), backoff(this->cfg.min_backoff) {}

Connection::~Connection() {
    if (this->reported.has_value()) this->report(Reach::RELEASED, x::errors::NIL);
}

Connection::Guard::Guard(Connection &conn, const std::uint64_t ticket): conn(conn) {
    std::unique_lock lock(conn.mu);
    conn.cv.wait(lock, [&] { return conn.serving == ticket; });
}

Connection::Guard::~Guard() {
    const bool healthy = this->reach == Reach::REACHED;
    if (this->reach.has_value()) this->conn.report(*this->reach, this->err);
    {
        std::lock_guard lock(this->conn.mu);
        if (healthy) this->conn.backoff = this->conn.cfg.min_backoff;
        this->conn.serving++;
    }
    this->conn.cv.notify_all();
}

std::pair<Transport *, x::errors::Error> Connection::Guard::transport() {
    std::lock_guard lock(this->conn.mu);
    if (this->conn.current == nullptr) {
        this->reach = Reach::UNREACHED;
        this->err = this->conn.err;
        return {nullptr, this->conn.err};
    }
    this->reach = Reach::REACHED;
    return {this->conn.current.get(), x::errors::NIL};
}

void Connection::Guard::fail(const x::errors::Error &err) {
    std::lock_guard lock(this->conn.mu);
    this->reach = Reach::UNREACHED;
    this->err = err;
    this->conn.current.reset();
    this->conn.failed(err);
}

std::uint64_t Connection::Guard::opens() const {
    std::lock_guard lock(this->conn.mu);
    return this->conn.opened;
}

Connection::Guard Connection::lock() {
    std::uint64_t ticket = 0;
    {
        std::lock_guard lock(this->mu);
        ticket = this->next_ticket++;
    }
    this->open();
    return Guard(*this, ticket);
}

void Connection::set_opener(Opener open) {
    std::lock_guard lock(this->mu);
    this->cfg.open = std::move(open);
}

bool Connection::is_open() {
    std::lock_guard lock(this->mu);
    return this->current != nullptr;
}

void Connection::open() {
    Opener open;
    {
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [this] { return !this->opening; });
        if (this->current != nullptr || this->cfg.now() < this->next_open) return;
        this->opening = true;
        open = this->cfg.open;
    }
    auto [t, err] = open();
    {
        std::lock_guard lock(this->mu);
        this->opening = false;
        if (err)
            this->failed(err);
        else {
            this->current = std::move(t);
            this->opened++;
            this->err = x::errors::NIL;
        }
    }
    this->cv.notify_all();
}

void Connection::failed(const x::errors::Error &err) {
    const auto longest = err.matches(REJECTED_ERROR) ? this->cfg.max_rejected_backoff
                                                     : this->cfg.max_backoff;
    this->err = err;
    this->next_open = this->cfg.now() + std::min(this->backoff, longest).chrono();
    this->backoff = std::min(this->backoff * 2, longest);
}

void Connection::report(const Reach reach, const x::errors::Error &err) {
    if (this->cfg.report == nullptr || this->reported == reach) return;
    this->reported = reach;
    this->cfg.report(reach, err);
}

std::chrono::steady_clock::time_point Connection::retry_at() {
    std::lock_guard lock(this->mu);
    return this->next_open;
}

std::pair<std::shared_ptr<Connection>, x::errors::Error> Connections::acquire(
    const std::string &key,
    const x::json::json &settings,
    Connection::Config cfg
) {
    std::shared_ptr<Connection> conn;
    Opener reopen;
    {
        std::lock_guard lock(this->mu);
        auto &entry = this->entries[key];
        conn = entry.conn.lock();
        if (conn != nullptr && entry.settings != settings)
            return {
                nullptr,
                x::errors::Error(
                    CONFIG_ERROR,
                    "another task has device " + key + " open with other settings"
                ),
            };
        if (conn == nullptr) {
            if (cfg.report != nullptr)
                cfg.report = [reports = entry.reports,
                              created = ++entry.reports->created,
                              report = std::move(cfg.report)](
                                 const Reach reach,
                                 const x::errors::Error &err
                             ) {
                    // A released connection can report after the next one opens.
                    std::lock_guard lock(reports->mu);
                    if (created < reports->latest) return;
                    reports->latest = created;
                    report(reach, err);
                };
            conn = std::make_shared<Connection>(std::move(cfg));
            entry.conn = conn;
            entry.settings = settings;
        } else
            reopen = std::move(cfg.open);
    }
    // This can wait for a transport to close, so it must not hold up other devices.
    if (reopen != nullptr) conn->set_opener(std::move(reopen));
    auto guard = conn->lock();
    if (auto err = guard.transport().second.skip(UNREACHABLE_ERROR))
        return {nullptr, err};
    return {std::move(conn), x::errors::NIL};
}

std::optional<x::json::json> Connections::open_settings(const std::string &key) {
    std::shared_ptr<Connection> conn;
    x::json::json settings;
    {
        std::lock_guard lock(this->mu);
        const auto it = this->entries.find(key);
        if (it == this->entries.end()) return std::nullopt;
        conn = it->second.conn.lock();
        settings = it->second.settings;
    }
    // This can wait for a transport to close, so it must not hold up other devices.
    if (conn == nullptr || !conn->is_open()) return std::nullopt;
    return settings;
}
}
