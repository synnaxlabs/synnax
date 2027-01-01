// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstddef>
#include <optional>
#include <vector>

#include "x/cpp/telem/telem.h"

namespace driver::bus {
/// @brief REPLY_TIME is the reply time of a request whose message states none.
inline constexpr x::telem::TimeSpan REPLY_TIME = 100 * x::telem::MILLISECOND;

/// @brief Poller is the schedule of the requests that take turns on one line. Each
/// request is due at once and then once per period. One request at a time waits for its
/// reply, so replies do not collide: the next one is due after the reply arrives, or
/// after the reply time of the request that waits. It sends nothing itself. It is not
/// safe for concurrent use.
class Poller {
public:
    /// @brief Timing is when a request goes out, and how long the next one waits for
    /// its reply.
    struct Timing {
        /// @brief period is the time between two sends of the request.
        x::telem::TimeSpan period;
        /// @brief reply_time is the longest that the device takes to answer the
        /// request.
        x::telem::TimeSpan reply_time = REPLY_TIME;
    };

private:
    struct Request {
        Timing timing;
        /// @brief next is the time at which the request goes out next.
        std::chrono::steady_clock::time_point next;
    };

    struct Reply {
        /// @brief request is the index of the request that the reply answers.
        std::size_t request;
        /// @brief deadline is the time after which the next request stops waiting.
        std::chrono::steady_clock::time_point deadline;
    };

    std::vector<Request> requests;
    /// @brief reply holds back the next request, and is empty when no reply is due.
    std::optional<Reply> reply;

public:
    /// @brief creates a Poller with no requests.
    Poller() = default;

    /// @param timings the timing of each request, in the order that requests due at one
    /// time go out.
    explicit Poller(const std::vector<Timing> &timings);

    /// @returns the index in timings of the request that has been due the longest at
    /// now, or nothing when none is due or the last one still waits for its reply.
    [[nodiscard]] std::optional<std::size_t>
    due(std::chrono::steady_clock::time_point now) const;

    /// @brief records that request went out at now. After a stall, a request goes out
    /// once, not once for each period it missed.
    void sent(std::size_t request, std::chrono::steady_clock::time_point now);

    /// @returns the request that went out last, until replied ends its wait.
    [[nodiscard]] std::optional<std::size_t> waiting() const;

    /// @brief ends the wait for the reply to the last request.
    void replied();

    /// @returns the time from now until a request is due, or zero when one is due. It
    /// counts on no reply before the reply time. TimeSpan::max() with no requests.
    [[nodiscard]] x::telem::TimeSpan
    wait(std::chrono::steady_clock::time_point now) const;
};
}
