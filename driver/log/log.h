// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <deque>
#include <functional>
#include <mutex>
#include <thread>
#include <vector>

#include "absl/log/log_entry.h"
#include "absl/log/log_sink.h"

#include "client/cpp/installation/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

namespace driver::log {
/// @brief the log entries of a Driver, oldest first.
using Entries = std::vector<synnax::installation::LogEntry>;

/// @brief the most bytes of log lines that a buffer holds. That is about 1000 lines, as
/// many as the Core keeps.
constexpr std::size_t DEFAULT_BUFFER_SIZE = std::size_t{256} * 1024;

/// @brief keeps the newest log lines of this process in memory until a Sender takes
/// them, from construction to destruction. A full buffer drops its oldest lines and
/// counts them, so a log line never waits for the Core. Safe for concurrent use.
class Buffer final : public absl::LogSink {
    const std::size_t max_size;
    std::mutex mu;
    std::deque<synnax::installation::LogEntry> entries;
    std::size_t size = 0;
    /// @brief how many lines the buffer dropped since the last take.
    std::uint64_t dropped = 0;

public:
    explicit Buffer(std::size_t max_size = DEFAULT_BUFFER_SIZE);
    ~Buffer() override;

    Buffer(const Buffer &) = delete;
    Buffer &operator=(const Buffer &) = delete;

    void Send(const absl::LogEntry &entry) override;

    /// @brief removes the lines from the buffer and returns them. When the buffer
    /// dropped lines, a warning that says how many comes first.
    [[nodiscard]] Entries take();
};

/// @brief sends entries to the Core.
using Write = std::function<x::errors::Error(const Entries &entries)>;

/// @brief the time between two sends of a Sender that the Core answers.
const x::telem::TimeSpan DEFAULT_INTERVAL = x::telem::SECOND;

/// @brief sends the lines of a buffer to the Core from a thread of its own. It sends
/// lines that failed to reach the Core again, before newer ones, so the Core can get a
/// line twice when its answer is lost.
class Sender {
    Buffer &buffer;
    const Write write;
    const x::telem::TimeSpan interval;
    x::breaker::Breaker breaker;
    std::thread thread;

    void run();

public:
    /// @brief starts the sender.
    /// @param buffer holds the lines to send, and must outlive the sender.
    Sender(Buffer &buffer, Write write, x::telem::TimeSpan interval = DEFAULT_INTERVAL);
    ~Sender();

    Sender(const Sender &) = delete;
    Sender &operator=(const Sender &) = delete;

    /// @brief stops the sender, and waits for its last send. It sends the lines that
    /// are left once, unless the last send failed. Idempotent.
    void stop();
};
}
