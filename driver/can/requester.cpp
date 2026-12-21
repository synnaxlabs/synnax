// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <optional>
#include <tuple>
#include <utility>
#include <vector>

#include "driver/bus/receiver.h"
#include "driver/can/requester.h"
#include "driver/errors/errors.h"

namespace driver::can {
std::pair<Requester, x::errors::Error> Requester::create(
    const bus::Device<synnax::can::bus::Bus> &dev,
    const std::vector<synnax::bus::ReadEntry> &entries,
    const std::vector<synnax::icd::ICD> &icds,
    const codec::Enumerations &enumerations,
    transport::Clock now
) {
    Requester r;
    r.now = std::move(now);
    // reads holds the ICD and the message of each message that the task reads, by
    // position, as the reader of the task counts them.
    std::vector<std::pair<synnax::icd::Key, synnax::icd::MessageKey>> reads;
    for (const auto &e: entries)
        for (const auto &rm: e.messages)
            reads.emplace_back(e.icd, rm.message);
    for (const auto &e: entries) {
        if (e.requests.empty() && !e.start_request.has_value()) continue;
        const auto ic = std::ranges::find(icds, e.icd, &synnax::icd::ICD::key);
        if (ic == icds.end())
            return {
                Requester{},
                x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    "ICD " + e.icd.to_string() + " does not exist"
                ),
            };
        // outgoing returns the Outgoing of wm and its message, after one encode checks
        // that the frame of the message holds it.
        const auto outgoing = [&](const synnax::icd::WriteMessage &wm)
            -> std::tuple<Outgoing, const synnax::icd::Message *, x::errors::Error> {
            auto [request, err] = icd::Request::create(wm, *ic, enumerations);
            if (err) return {Outgoing{}, nullptr, err};
            const auto &msg = *std::ranges::find(
                ic->messages,
                wm.message,
                &synnax::icd::Message::key
            );
            if (const auto fd_err = check_fd(dev, *ic, msg))
                return {Outgoing{}, nullptr, fd_err};
            auto [frame, frame_err] = carrier(*ic, msg);
            if (frame_err) return {Outgoing{}, nullptr, frame_err};
            Outgoing out{.request = std::move(request), .frame = frame};
            if (const auto encode_err = out.request.encode(r.payload))
                return {Outgoing{}, nullptr, encode_err};
            if (const auto fill_err = fill(frame, r.payload))
                return {
                    Outgoing{},
                    nullptr,
                    x::errors::Error(
                        driver::errors::CONFIGURATION_ERROR,
                        "message " + msg.name + " of ICD " + ic->name + ": " +
                            fill_err.data()
                    ),
                };
            return {std::move(out), &msg, x::errors::NIL};
        };
        if (const auto &wm = e.start_request; wm.has_value()) {
            auto [start, msg, err] = outgoing(*wm);
            if (err) return {Requester{}, err};
            r.starts.push_back(std::move(start));
        }
        if (e.requests.empty()) continue;
        Entry entry;
        for (const auto &rq: e.requests) {
            auto [out, msg, err] = outgoing(rq.message);
            if (err) return {Requester{}, err};
            Request req{
                .outgoing = std::move(out),
                .replies = std::vector<bool>(reads.size(), false),
            };
            for (std::size_t p = 0; p < reads.size(); p++)
                req.replies[p] = reads[p].first == e.icd &&
                                 std::ranges::contains(msg->replies, reads[p].second);
            entry.requests.push_back(std::move(req));
            entry.timings.push_back({
                .period = rq.rate.period(),
                .reply_time = msg->reply_time.value_or(bus::REPLY_TIME),
            });
        }
        entry.poller = bus::Poller(entry.timings);
        r.entries.push_back(std::move(entry));
    }
    return {std::move(r), x::errors::NIL};
}

x::telem::TimeSpan Requester::wait() const {
    if (this->started < this->starts.size())
        return this->failure.empty() ? x::telem::TimeSpan::ZERO() : bus::READ_TIMEOUT;
    auto wait = bus::READ_TIMEOUT;
    if (this->entries.empty()) return wait;
    const auto now = this->now();
    for (const auto &e: this->entries)
        wait = std::min(wait, e.poller.wait(now));
    return wait;
}

bool Requester::send(Session &session, Outgoing &out) {
    auto err = out.request.encode(this->payload);
    if (!err) err = fill(out.frame, this->payload);
    if (!err) err = session.send(out.frame, bus::READ_TIMEOUT);
    if (err) {
        this->failure = {
            .message = "Failed to send request",
            .description = err.data()
        };
        return false;
    }
    this->failure = {};
    return true;
}

void Requester::send(Session &session) {
    for (; this->started < this->starts.size(); this->started++)
        if (!this->send(session, this->starts[this->started])) return;
    for (auto &e: this->entries) {
        const auto due = e.poller.due(this->now());
        if (!due.has_value()) continue;
        const bool ok = this->send(session, e.requests[*due].outgoing);
        e.poller.sent(*due, this->now());
        if (ok) continue;
        // A request that did not go out has no reply to wait for.
        e.poller.replied();
        return;
    }
}

void Requester::received(
    const std::size_t message,
    const std::uint32_t id,
    const bool extended
) {
    for (auto &e: this->entries) {
        const auto waiting = e.poller.waiting();
        if (!waiting.has_value()) continue;
        const auto &rq = e.requests[*waiting];
        if (!rq.replies[message]) continue;
        if (id == rq.outgoing.frame.id && extended == rq.outgoing.frame.extended)
            continue;
        e.poller.replied();
    }
}

void Requester::reset() {
    this->started = 0;
    this->failure = {};
    for (auto &e: this->entries)
        e.poller = bus::Poller(e.timings);
}
}
