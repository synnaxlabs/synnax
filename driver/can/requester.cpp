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
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/can/types.gen.h"

#include "driver/bus/receiver.h"
#include "driver/can/requester.h"

namespace driver::can {
std::pair<Requester, x::errors::Error> Requester::create(
    const bus::Device<synnax::can::bus::Bus> &dev,
    const std::vector<synnax::can::ReadEntry> &entries,
    transport::Clock now
) {
    Requester r;
    r.now = std::move(now);
    for (const auto &e: entries) {
        if (e.requests.empty()) {
            r.owners.resize(r.owners.size() + e.messages.size());
            continue;
        }
        Entry entry;
        std::vector<x::telem::TimeSpan> periods;
        for (const auto &request: e.requests) {
            const auto [f, err] = std::visit(
                [&dev](const synnax::can::FrameRequest &req) {
                    return request_frame(dev, req);
                },
                request
            );
            if (err) return {Requester{}, err};
            entry.frames.push_back(f);
            periods.push_back(synnax::can::base(request).rate.period());
        }
        entry.poller = bus::Poller(periods);
        r.owners.resize(r.owners.size() + e.messages.size(), r.entries.size());
        r.entries.push_back(std::move(entry));
    }
    return {std::move(r), x::errors::NIL};
}

x::telem::TimeSpan Requester::wait() const {
    auto wait = bus::READ_TIMEOUT;
    if (this->entries.empty()) return wait;
    const auto now = this->now();
    for (const auto &e: this->entries)
        wait = std::min(wait, e.poller.wait(now));
    return wait;
}

void Requester::send(Session &session) {
    if (this->entries.empty()) return;
    auto now = this->now();
    for (auto &e: this->entries) {
        const auto due = e.poller.due(now);
        if (!due.has_value()) continue;
        const auto err = session.send(e.frames[*due], bus::READ_TIMEOUT);
        now = this->now();
        if (err) {
            e.poller.skip(*due, now);
            this->failure = {
                .message = "Failed to send request",
                .description = err.data(),
            };
            break;
        }
        e.poller.sent(*due, now);
        this->failure = {};
    }
}

void Requester::received(
    const std::size_t message,
    const std::uint32_t id,
    const bool extended
) {
    if (this->entries.empty()) return;
    const auto owner = this->owners[message];
    if (!owner.has_value()) return;
    auto &e = this->entries[*owner];
    const auto waiting = e.poller.waiting();
    if (!waiting.has_value()) return;
    const auto &request = e.frames[*waiting];
    if (id != request.id || extended != request.extended) e.poller.replied();
}

void Requester::reset() {
    this->failure = {};
    for (auto &e: this->entries)
        e.poller.reset();
}
}
