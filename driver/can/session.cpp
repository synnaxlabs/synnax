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
#include <iterator>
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

#include "driver/can/adapter.h"
#include "driver/can/frame.h"
#include "driver/can/joiner.h"
#include "driver/can/port.h"
#include "driver/can/session.h"
#include "driver/can/status.h"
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
    std::vector<Selector> selectors,
    const std::size_t capacity
):
    held(std::move(session)), selectors(std::move(selectors)), capacity(capacity) {
    for (const auto &s: this->selectors) {
        if (s.transport != Transport::FAST_PACKET) this->filters.push_back(s.filter);
        if (s.transport != Transport::FRAME) this->joins.push_back(s);
    }
}

Subscription::~Subscription() {
    std::lock_guard lock(this->held->mu);
    std::erase(this->held->subs, this);
    this->held->changes++;
}

std::pair<Drops, x::errors::Error> Subscription::read(
    std::vector<Message> &out,
    const x::telem::TimeSpan timeout,
    const std::size_t max
) {
    out.clear();
    auto &s = *this->held;
    std::unique_lock lock(s.mu);
    this->cv.wait_for(lock, timeout.chrono(), [this, &s] {
        return !this->queue.empty() || s.err;
    });
    const Drops drops{
        .queue = std::exchange(this->dropped, 0),
        .host = static_cast<std::size_t>(s.lost - this->lost),
        .transfers = std::exchange(this->broken, 0),
    };
    this->lost = s.lost;
    if (this->queue.empty()) return {drops, s.err};
    const auto end = this->queue.begin() +
                     static_cast<std::ptrdiff_t>(std::min(max, this->queue.size()));
    out.assign(
        std::make_move_iterator(this->queue.begin()),
        std::make_move_iterator(end)
    );
    this->queue.erase(this->queue.begin(), end);
    return {drops, x::errors::NIL};
}

Session &Subscription::session() const {
    return *this->held;
}

Session::Session(
    Config cfg,
    synnax::can::bus::Bus bus,
    std::unique_ptr<common::Holders::Claim> claim,
    Report report
):
    cfg(std::move(cfg)),
    bus(std::move(bus)),
    claim(std::move(claim)),
    backoff(this->cfg.min_backoff),
    reporter(std::move(report), this->cfg.now) {}

void Session::start() {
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
    this->describe(closed_status(this->bus));
    this->reporter.update(this->status);
}

std::unique_ptr<Subscription>
Session::subscribe(std::vector<Selector> selectors, const std::size_t capacity) {
    std::unique_ptr<Subscription> sub(
        new Subscription(this->shared_from_this(), std::move(selectors), capacity)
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
    {
        std::lock_guard state(this->mu);
        if (this->port == nullptr || this->err) return this->err;
    }
    return this->port->write(frame, timeout);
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
        if (const auto err = this->restart()) {
            this->fail(err);
            continue;
        }
        const auto err = this->port->read(batch, RECEIVE_TIMEOUT);
        this->align(batch);
        this->dispatch(batch);
        this->observe(batch);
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
    std::vector<Selector> selectors;
    std::uint64_t change = 0;
    {
        std::lock_guard lock(this->mu);
        std::tie(selectors, change) = this->selectors();
    }
    auto [p, err] = this->cfg.backend->open(this->bus, port_filters(selectors));
    if (err) {
        this->fail(err);
        return;
    }
    this->state.reset();
    this->source.reset();
    this->clock.reset();
    this->joiner.clear();
    this->joiner.select(selectors);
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
    std::vector<Selector> selectors;
    std::uint64_t change = 0;
    {
        std::lock_guard lock(this->mu);
        if (this->applied == this->changes) return x::errors::NIL;
        std::tie(selectors, change) = this->selectors();
    }
    if (auto err = this->port->set_filters(port_filters(selectors))) return err;
    this->joiner.select(selectors);
    {
        std::lock_guard lock(this->mu);
        this->applied = change;
    }
    this->cv.notify_all();
    return x::errors::NIL;
}

x::errors::Error Session::restart() {
    const auto now = this->cfg.now();
    if (this->state != ErrorState::BUS_OFF || now < this->next_restart)
        return x::errors::NIL;
    const auto err = this->port->restart();
    if (err.matches(MISSING_ERROR)) return err;
    this->last_restart = now;
    this->restart_wait = std::min(this->restart_wait * 2, this->cfg.max_restart);
    this->next_restart = now + this->restart_wait.chrono();
    // A restart starts the clock of some adapters again.
    if (!err) this->clock.reset();
    if (err.data() == this->restart_err.data()) return x::errors::NIL;
    this->restart_err = err;
    this->refresh(ErrorState::BUS_OFF);
    return x::errors::NIL;
}

void Session::align(Batch &batch) {
    for (auto &f: batch.frames)
        if (f.adapter_time.has_value())
            f.time = this->clock.align(*f.adapter_time, f.time);
}

void Session::dispatch(const Batch &batch) {
    static const std::vector<Ended> NONE;
    const auto &ended = this->joiner.idle()
                          ? NONE
                          : this->joiner.join(batch.frames, this->cfg.now());
    if (batch.frames.empty() && batch.dropped == 0 && ended.empty()) return;
    std::lock_guard lock(this->mu);
    this->lost += batch.dropped;
    for (auto *sub: this->subs) {
        bool got = false;
        const auto push = [sub, &got](const auto &message) {
            if (sub->queue.size() >= sub->capacity) {
                sub->dropped++;
                return;
            }
            sub->queue.emplace_back(message);
            got = true;
        };
        auto end = sub->joins.empty() ? ended.end() : ended.begin();
        // Gives the transfers that ended at the frame with index at.
        const auto finish = [sub, &ended, &end, &push](const std::size_t at) {
            for (; end != ended.end() && end->at == at; ++end) {
                if (std::ranges::none_of(sub->joins, [&end](const Selector &s) {
                        return s.transport == end->transport &&
                               s.filter.matches(end->message.id);
                    }))
                    continue;
                if (end->lost())
                    sub->broken++;
                else
                    push(end->message);
            }
        };
        for (std::size_t at = 0; at < batch.frames.size(); at++) {
            const auto &f = batch.frames[at];
            if (selects(sub->filters, f)) push(f);
            if (end != ended.end()) finish(at);
        }
        finish(batch.frames.size());
        if (got) sub->cv.notify_one();
    }
}

void Session::observe(const Batch &batch) {
    auto source = this->source;
    if (std::ranges::any_of(batch.frames, [](const Frame &f) {
            return f.adapter_time.has_value();
        }))
        source = TimeSource::ADAPTER;
    else if (!batch.frames.empty() && !source.has_value())
        source = TimeSource::HOST;
    const auto &health = batch.health;
    if (this->state != health.state || this->source != source) {
        const bool left = health.state == ErrorState::BUS_OFF &&
                          this->state != ErrorState::BUS_OFF;
        this->state = health.state;
        this->source = source;
        if (left) {
            const auto now = this->cfg.now();
            // A controller that leaves the bus soon after a restart did not recover.
            if (!this->last_restart.has_value() ||
                now - *this->last_restart >= this->cfg.max_restart.chrono())
                this->restart_wait = this->cfg.min_restart;
            this->next_restart = now + this->restart_wait.chrono();
            this->restart_err = x::errors::NIL;
            this->joiner.clear();
        }
        this->refresh(health.state);
    }
    auto &details = this->status.details;
    details.tx_errors.reset();
    details.rx_errors.reset();
    if (const auto &errors = health.errors; errors.has_value()) {
        details.tx_errors = errors->tx;
        details.rx_errors = errors->rx;
    }
    details.bus_load = health.bus_load;
    details.error_frames += batch.error_frames;
    details.dropped += batch.dropped;
    details.overruns += batch.overruns;
    this->reporter.update(this->status);
}

void Session::refresh(const ErrorState state) {
    this->describe(open_status(this->bus, state, this->source, this->restart_err));
    std::lock_guard lock(this->mu);
    this->err = state == ErrorState::BUS_OFF ? bus_off(this->bus, this->restart_err)
                                             : x::errors::NIL;
    if (!this->err) return;
    for (auto *sub: this->subs)
        sub->cv.notify_all();
}

void Session::describe(synnax::can::bus::Status next) {
    next.details.error_frames = this->status.details.error_frames;
    next.details.dropped = this->status.details.dropped;
    next.details.overruns = this->status.details.overruns;
    this->status = std::move(next);
}

void Session::fail(const x::errors::Error &err) {
    {
        // A send that finds no port must find err.
        std::lock_guard send_lock(this->send_mu);
        if (this->port != nullptr) this->port->close();
        this->port = nullptr;
        // Set before the readers learn of err, so that the wait starts at the failure.
        this->next_open = this->cfg.now() + this->backoff.chrono();
        this->backoff = std::min(this->backoff * 2, this->cfg.max_backoff);
        std::lock_guard lock(this->mu);
        this->err = err;
        this->open = false;
        this->ready = true;
        for (auto *sub: this->subs)
            sub->cv.notify_all();
    }
    this->cv.notify_all();
    Listing found;
    if (err.matches(MISSING_ERROR)) found = this->cfg.backend->list();
    this->describe(failed_status(this->bus, err, found));
    this->reporter.update(this->status);
}

std::pair<std::vector<Selector>, std::uint64_t> Session::selectors() const {
    std::vector<Selector> all;
    for (const auto *sub: this->subs)
        for (const auto &s: sub->selectors)
            if (std::ranges::find(all, s) == all.end()) all.push_back(s);
    return {all, this->changes};
}

x::errors::Error Session::wait_ready() {
    std::unique_lock lock(this->mu);
    this->cv.wait(lock, [this] { return this->ready; });
    return this->err;
}

Sessions::Sessions(Session::Config cfg): cfg(std::move(cfg)) {}

std::pair<std::unique_ptr<common::Holders::Claim>, x::errors::Error>
Sessions::claim(const synnax::can::bus::Bus &bus) {
    const auto name = describe(bus.adapter);
    auto [claim, holder] = common::Holders::take(
        this->interfaces,
        name,
        bus.key.to_string(),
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
    return {std::move(claim), x::errors::NIL};
}

std::tuple<std::shared_ptr<Session>, bool, x::errors::Error>
Sessions::find(const synnax::can::bus::Bus &bus, const Report &report) {
    const auto key = bus.key.to_string();
    auto wanted = settings(bus);
    std::lock_guard lock(this->mu);
    auto &entry = this->entries[key];
    auto session = entry.session.lock();
    if (session != nullptr) {
        if (entry.settings == wanted)
            return {std::move(session), false, x::errors::NIL};
        return {
            nullptr,
            false,
            x::errors::Error(
                transport::CONFIG_ERROR,
                "Another task has the CAN bus '" + bus.name +
                    "' open with other settings. Stop the tasks on the bus, then "
                    "start them again."
            ),
        };
    }
    auto [claim, claim_err] = this->claim(bus);
    if (claim_err) return {nullptr, false, claim_err};
    session = std::make_shared<Session>(
        this->cfg,
        bus,
        std::move(claim),
        [reports = entry.reports,
         created = ++entry.reports->created,
         report](const synnax::can::bus::Status &status) {
            // A released session can report after the next one opens.
            std::lock_guard order(reports->mu);
            if (created < reports->latest) return;
            reports->latest = created;
            report(status);
        }
    );
    entry.session = session;
    entry.settings = std::move(wanted);
    return {std::move(session), true, x::errors::NIL};
}

x::errors::Error Sessions::verify(const synnax::can::bus::Bus &bus) {
    // The claim ends at once, so it never refuses a task that starts on another bus.
    if (auto err = this->claim(bus).second) return err;
    return this->cfg.backend->verify(bus);
}

x::errors::Error Sessions::ready(Session &session, const bool created) {
    if (created) session.start();
    return session.wait_ready().skip(transport::UNREACHABLE_ERROR);
}

std::pair<std::shared_ptr<Session>, x::errors::Error>
Sessions::acquire(const synnax::can::bus::Bus &bus, const Report &report) {
    auto [session, created, err] = this->find(bus, report);
    if (err) return {nullptr, err};
    if (const auto ready_err = ready(*session, created)) return {nullptr, ready_err};
    return {std::move(session), x::errors::NIL};
}

std::pair<std::unique_ptr<Subscription>, x::errors::Error> Sessions::subscribe(
    const synnax::can::bus::Bus &bus,
    const Report &report,
    std::vector<Selector> selectors,
    const std::size_t capacity
) {
    auto [session, created, err] = this->find(bus, report);
    if (err) return {nullptr, err};
    auto sub = session->subscribe(std::move(selectors), capacity);
    if (const auto ready_err = ready(*session, created)) return {nullptr, ready_err};
    return {std::move(sub), x::errors::NIL};
}
}
