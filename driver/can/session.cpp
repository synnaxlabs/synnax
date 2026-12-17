// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <mutex>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/json.gen.h"
#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/link.h"
#include "driver/can/session.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @returns the settings of bus that open its port.
x::json::json settings(const synnax::can::bus::Bus &bus) {
    return {
        {"adapter", synnax::can::bus::to_json(bus.adapter)},
        {"bitrate", bus.bitrate},
        {"fd", bus.fd.has_value() ? bus.fd->to_json() : x::json::json(nullptr)},
        {"listen_only", bus.listen_only},
    };
}
}

Subscription::Subscription(
    std::shared_ptr<Session> session,
    std::vector<Filter> filters,
    const std::size_t capacity
):
    session(std::move(session)), filters(std::move(filters)), capacity(capacity) {}

Subscription::~Subscription() {
    std::lock_guard lock(this->session->mu);
    std::erase(this->session->subs, this);
    this->session->changes++;
}

std::pair<Drops, x::errors::Error> Subscription::read(
    std::vector<Frame> &out,
    const x::telem::TimeSpan timeout,
    const std::size_t max
) {
    out.clear();
    auto &s = *this->session;
    std::unique_lock lock(s.mu);
    this->cv.wait_for(lock, timeout.chrono(), [this, &s] {
        return !this->queue.empty() || s.err;
    });
    const Drops drops{
        .queue = std::exchange(this->dropped, 0),
        .host = static_cast<std::size_t>(s.lost - this->lost),
    };
    this->lost = s.lost;
    if (this->queue.empty()) return {drops, s.err};
    const auto end = this->queue.begin() +
                     static_cast<std::ptrdiff_t>(std::min(max, this->queue.size()));
    out.assign(this->queue.begin(), end);
    this->queue.erase(this->queue.begin(), end);
    return {drops, x::errors::NIL};
}

Session::Session(
    Config cfg,
    synnax::can::bus::Bus bus,
    std::unique_ptr<bus::Holders::Claim> claim
):
    cfg(std::move(cfg)),
    bus(std::move(bus)),
    claim(std::move(claim)),
    backoff(this->cfg.min_backoff) {
    this->loop = std::thread(&Session::run, this);
}

Session::~Session() {
    {
        std::lock_guard lock(this->mu);
        this->stopping = true;
    }
    this->cv.notify_all();
    if (this->loop.joinable()) this->loop.join();
    if (this->port != nullptr) this->port->close();
}

std::unique_ptr<Subscription>
Session::subscribe(std::vector<Filter> filters, const std::size_t capacity) {
    std::unique_ptr<Subscription> sub(
        new Subscription(this->shared_from_this(), std::move(filters), capacity)
    );
    std::unique_lock lock(this->mu);
    sub->lost = this->lost;
    this->subs.push_back(sub.get());
    const auto change = ++this->changes;
    // A closed port takes the filters when it opens.
    this->cv.wait(lock, [this, change] {
        return this->applied >= change || !this->open;
    });
    return sub;
}

x::errors::Error Session::send(const Frame &frame, const x::telem::TimeSpan timeout) {
    std::lock_guard lock(this->send_mu);
    if (this->port != nullptr) return this->port->write(frame, timeout);
    std::lock_guard state(this->mu);
    return this->err;
}

void Session::run() {
    Batch batch;
    while (true) {
        {
            std::lock_guard lock(this->mu);
            if (this->stopping) return;
        }
        if (this->port == nullptr) {
            this->reopen();
            continue;
        }
        if (const auto err = this->apply()) {
            this->fail(err);
            continue;
        }
        const auto err = this->port->read(batch, RECEIVE_TIMEOUT);
        this->dispatch(batch);
        if (err)
            this->fail(err);
        else
            this->backoff = this->cfg.min_backoff;
    }
}

void Session::reopen() {
    if (const auto now = this->cfg.now(); now < this->next_open) {
        const auto wait = std::min<std::chrono::nanoseconds>(
            this->next_open - now,
            RECEIVE_TIMEOUT.chrono()
        );
        std::unique_lock lock(this->mu);
        this->cv.wait_for(lock, wait, [this] { return this->stopping; });
        return;
    }
    auto [p, err] = this->cfg.backend->open(this->bus);
    if (err) {
        this->failed(err);
        return;
    }
    std::vector<Filter> filters;
    std::uint64_t change = 0;
    {
        std::lock_guard lock(this->mu);
        std::tie(filters, change) = this->filters();
    }
    if (const auto set_err = p->set_filters(filters)) {
        p->close();
        this->failed(set_err);
        return;
    }
    {
        std::lock_guard lock(this->send_mu);
        this->port = std::move(p);
    }
    {
        std::lock_guard lock(this->mu);
        this->open = true;
        this->ready = true;
        this->err = x::errors::NIL;
        this->applied = change;
    }
    this->cv.notify_all();
}

x::errors::Error Session::apply() {
    std::vector<Filter> filters;
    std::uint64_t change = 0;
    {
        std::lock_guard lock(this->mu);
        if (this->applied == this->changes) return x::errors::NIL;
        std::tie(filters, change) = this->filters();
    }
    if (auto err = this->port->set_filters(filters)) return err;
    {
        std::lock_guard lock(this->mu);
        this->applied = change;
    }
    this->cv.notify_all();
    return x::errors::NIL;
}

void Session::dispatch(const Batch &batch) {
    if (batch.frames.empty() && batch.dropped == 0) return;
    std::lock_guard lock(this->mu);
    this->lost += batch.dropped;
    for (auto *sub: this->subs) {
        bool got = false;
        for (const auto &f: batch.frames) {
            if (std::ranges::none_of(sub->filters, [&f](const Filter &flt) {
                    return flt.matches(f);
                }))
                continue;
            if (sub->queue.size() >= sub->capacity) {
                sub->dropped++;
                continue;
            }
            sub->queue.push_back(f);
            got = true;
        }
        if (got) sub->cv.notify_one();
    }
}

void Session::fail(const x::errors::Error &err) {
    // A send that finds no port must find err.
    std::lock_guard lock(this->send_mu);
    this->port->close();
    this->port = nullptr;
    this->failed(err);
}

void Session::failed(const x::errors::Error &err) {
    this->next_open = this->cfg.now() + this->backoff.chrono();
    this->backoff = std::min(this->backoff * 2, this->cfg.max_backoff);
    {
        std::lock_guard lock(this->mu);
        this->err = err;
        this->open = false;
        this->ready = true;
        for (auto *sub: this->subs)
            sub->cv.notify_all();
    }
    this->cv.notify_all();
}

std::pair<std::vector<Filter>, std::uint64_t> Session::filters() const {
    std::vector<Filter> all;
    for (const auto *sub: this->subs)
        for (const auto &f: sub->filters)
            if (std::ranges::find(all, f) == all.end()) all.push_back(f);
    return {all, this->changes};
}

x::errors::Error Session::wait_ready() {
    std::unique_lock lock(this->mu);
    this->cv.wait(lock, [this] { return this->ready; });
    return this->err;
}

Sessions::Sessions(Session::Config cfg): cfg(std::move(cfg)) {}

std::pair<std::shared_ptr<Session>, x::errors::Error>
Sessions::acquire(const synnax::can::bus::Bus &bus) {
    const auto key = bus.key.to_string();
    auto wanted = settings(bus);
    std::shared_ptr<Session> session;
    {
        std::lock_guard lock(this->mu);
        auto &entry = this->entries[key];
        session = entry.session.lock();
        if (session != nullptr && entry.settings != wanted)
            return {
                nullptr,
                x::errors::Error(
                    transport::CONFIG_ERROR,
                    "Another task has the CAN bus '" + bus.name +
                        "' open with other settings. Stop the tasks on the bus, then "
                        "start them again."
                ),
            };
        if (session == nullptr) {
            const auto &name = interface_name(bus);
            auto [claim, holder] = bus::Holders::take(
                this->interfaces,
                name,
                key,
                bus.name
            );
            if (holder.has_value())
                return {
                    nullptr,
                    x::errors::Error(
                        transport::CONFIG_ERROR,
                        "The CAN bus '" + *holder + "' has interface " + name +
                            " open. Two buses cannot share one interface. Change the "
                            "interface of one of them."
                    ),
                };
            session = std::make_shared<Session>(this->cfg, bus, std::move(claim));
            entry = {.session = session, .settings = std::move(wanted)};
        }
    }
    if (const auto err = session->wait_ready().skip(transport::UNREACHABLE_ERROR))
        return {nullptr, err};
    return {std::move(session), x::errors::NIL};
}
}
