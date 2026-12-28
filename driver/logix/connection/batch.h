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
#include <condition_variable>
#include <cstddef>
#include <mutex>

namespace driver::logix::connection {
/// @brief how a wait for a Batch ended.
enum class Wait {
    /// @brief no request of the batch is in flight.
    DONE,
    /// @brief no reply arrived for the timeout. Requests are still in flight.
    TIMED_OUT,
    /// @brief interrupt() ended the wait. Requests may still be in flight.
    INTERRUPTED,
};

/// @brief counts the requests in flight of one task, so that the task waits once for
/// many replies. Safe for concurrent use.
class Batch {
    using Clock = std::chrono::steady_clock;

    std::mutex mu;
    std::condition_variable changed;
    std::size_t in_flight = 0;
    /// @brief when the last request started or ended.
    Clock::time_point progress;
    bool interrupted = false;

public:
    /// @brief counts a request that is about to start.
    void add();

    /// @brief counts the end of a request.
    void done();

    /// @brief waits until no request is in flight. A slow controller that keeps
    /// answering does not time out, however many requests it has left.
    /// @param timeout the longest time without a reply.
    [[nodiscard]] Wait wait(std::chrono::milliseconds timeout);

    /// @brief ends the current wait and each later one, until resume().
    void interrupt();

    /// @brief lets wait() wait again after interrupt().
    void resume();
};
}
