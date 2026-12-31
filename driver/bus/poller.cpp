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
#include <optional>
#include <vector>

#include "x/cpp/telem/telem.h"

#include "driver/bus/poller.h"

namespace driver::bus {
Poller::Poller(const std::vector<Timing> &timings) {
    this->requests.reserve(timings.size());
    for (const auto &timing: timings)
        this->requests.push_back({.timing = timing, .next = {}});
}

std::optional<std::size_t>
Poller::due(const std::chrono::steady_clock::time_point now) const {
    if (this->reply.has_value() && now < this->reply->deadline) return std::nullopt;
    const auto next = std::ranges::min_element(this->requests, {}, &Request::next);
    if (next == this->requests.end() || now < next->next) return std::nullopt;
    return static_cast<std::size_t>(next - this->requests.begin());
}

void Poller::sent(
    const std::size_t request,
    const std::chrono::steady_clock::time_point now
) {
    auto &r = this->requests[request];
    const auto period = r.timing.period.chrono();
    r.next += period;
    if (r.next <= now) r.next = now + period;
    this->reply = Reply{
        .request = request,
        .deadline = now + r.timing.reply_time.chrono(),
    };
}

std::optional<std::size_t> Poller::waiting() const {
    if (!this->reply.has_value()) return std::nullopt;
    return this->reply->request;
}

void Poller::replied() {
    this->reply.reset();
}

x::telem::TimeSpan Poller::wait(const std::chrono::steady_clock::time_point now) const {
    if (this->requests.empty()) return x::telem::TimeSpan::max();
    auto ready = std::ranges::min_element(this->requests, {}, &Request::next)->next;
    if (this->reply.has_value()) ready = std::max(ready, this->reply->deadline);
    return x::telem::TimeSpan(std::max(ready, now) - now);
}
}
