// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <condition_variable>
#include <cstddef>
#include <deque>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "absl/log/log.h"
#include "absl/time/clock.h"
#include "absl/time/time.h"

#include "client/cpp/channel/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/mono_clock.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/common.h"

namespace driver::common {
/// @brief limits the lines that a task logs in one second, and counts the lines it
/// skips. Not thread-safe.
class LineLimit {
    /// @brief the start of the current window.
    x::telem::Timestamp window_start{0};
    /// @brief the lines logged in the current window.
    std::size_t in_window = 0;
    /// @brief the lines skipped since the last logged line.
    std::size_t skipped = 0;

public:
    /// @brief the most lines in one second.
    static constexpr std::size_t MAX_LINES_PER_SECOND = 10;

    /// @brief takes a line at the time now.
    /// @returns the number of lines skipped since the last line, or nullopt when the
    /// limit skips this line.
    std::optional<std::size_t> take(const x::telem::Timestamp now) {
        // A wall clock that steps back starts a new window.
        if (now < this->window_start || now - this->window_start >= x::telem::SECOND) {
            this->window_start = now;
            this->in_window = 0;
        }
        if (this->in_window >= MAX_LINES_PER_SECOND) {
            this->skipped++;
            return std::nullopt;
        }
        this->in_window++;
        return std::exchange(this->skipped, 0);
    }

    /// @brief takes back the count of the last skipped line, before the caller takes
    /// the same line again.
    void retry() {
        if (this->skipped > 0) this->skipped--;
    }

    /// @brief counts lines that the caller took but did not log.
    void add_skipped(const std::size_t lines) { this->skipped += lines; }

    /// @returns the end of a line that says how many lines were skipped before it, or
    /// nothing when none were.
    [[nodiscard]] static std::string note(const std::size_t skipped) {
        if (skipped == 0) return "";
        return " (" + std::to_string(skipped) + " lines skipped)";
    }
};

/// @brief logs one line for each command that a write task sends, and for the answer
/// of the device. A rate limit keeps a fast writer from flooding the log, and a thread
/// of its own writes the lines, so a slow log never blocks a write. Thread-safe.
class CommandLog {
    /// @brief the name and key of the task, which start each line.
    std::string task;
    /// @brief the name of each command channel that has one.
    std::unordered_map<synnax::channel::Key, std::string> names;
    x::telem::NowFunc now;
    std::mutex mu;
    LineLimit limit;
    /// @brief a line that waits for the thread of the log, with the time of its log
    /// call, which the log shows in place of the time of the write.
    struct Line {
        absl::Time time;
        std::string text;
    };
    std::mutex pending_mu;
    std::condition_variable pending_cv;
    /// @brief the lines that wait for the thread of the log.
    std::deque<Line> pending;
    bool closing = false;
    /// @brief writes the pending lines. Declared last, so it starts after the members
    /// it reads.
    std::thread writer;

    /// @brief writes each pending line until the log closes and no line is left.
    void run() {
        std::unique_lock lock(this->pending_mu);
        while (true) {
            this->pending_cv.wait(lock, [this] {
                return this->closing || !this->pending.empty();
            });
            if (this->pending.empty()) return;
            const auto line = std::move(this->pending.front());
            this->pending.pop_front();
            lock.unlock();
            LOG(INFO).WithTimestamp(line.time) << line.text;
            lock.lock();
        }
    }

    /// @brief appends the commands of s to line, at most MAX_VALUES of them.
    static void append_values(std::string &line, const x::telem::Series &s) {
        const auto size = s.size();
        if (size == 1) {
            line += x::telem::to_string(s.at(-1));
            return;
        }
        line += '[';
        for (std::size_t i = 0; i < size && i < MAX_VALUES; i++) {
            if (i > 0) line += ", ";
            line += x::telem::to_string(s.at(static_cast<int>(i)));
        }
        if (size > MAX_VALUES) line += ", ...";
        line += ']';
    }

public:
    /// @brief the most lines that one task logs in one second.
    static constexpr std::size_t MAX_LINES_PER_SECOND = LineLimit::MAX_LINES_PER_SECOND;
    /// @brief the most commands of one channel that a line shows.
    static constexpr std::size_t MAX_VALUES = 8;
    /// @brief the most lines that wait for the thread of the log. A line past it is
    /// skipped.
    static constexpr std::size_t MAX_PENDING = 10 * MAX_LINES_PER_SECOND;

    /// @param task the name and key of the task, which start each line.
    /// @param names the name of each command channel. A line shows the key of a
    /// channel with no name.
    /// @param now the clock of the rate limit.
    CommandLog(
        std::string task,
        std::unordered_map<synnax::channel::Key, std::string> names,
        x::telem::NowFunc now = x::telem::Timestamp::now
    ):
        task(std::move(task)),
        names(std::move(names)),
        now(std::move(now)),
        writer([this] { this->run(); }) {}

    CommandLog(const CommandLog &) = delete;
    CommandLog &operator=(const CommandLog &) = delete;

    /// @brief writes the pending lines, then stops the thread of the log.
    ~CommandLog() {
        {
            std::lock_guard lock(this->pending_mu);
            this->closing = true;
        }
        this->pending_cv.notify_one();
        this->writer.join();
    }

    /// @brief takes a line from the rate limit. Call it before building the line, so
    /// that a skipped line costs almost nothing.
    /// @returns the number of lines skipped since the last line, or nullopt when the
    /// rate limit skips this line.
    std::optional<std::size_t> take() {
        const auto t = this->now();
        std::lock_guard lock(this->mu);
        return this->limit.take(t);
    }

    /// @returns the commands in frame, each after the name of its channel.
    [[nodiscard]] std::string describe(const x::telem::Frame &frame) const {
        std::string text;
        for (const auto &[key, s]: frame) {
            if (!text.empty()) text += ", ";
            const auto it = this->names.find(key);
            text += it != this->names.end() ? it->second
                                            : "channel " + std::to_string(key);
            text += '=';
            append_values(text, s);
        }
        return text;
    }

    /// @returns the line for one write: the commands that describe() returned, whether
    /// the write sent them, the result of the write, and each answer of the device.
    [[nodiscard]] static std::string write_line(
        const std::string &commands,
        const bool sent,
        const x::errors::Error &err,
        const Warning &warning,
        const std::vector<std::string> &answers
    ) {
        auto line = (sent ? "sent " : "did not send ") + commands;
        if (err)
            line += ": failed: " + err.message();
        else if (!warning.empty())
            line += ": " + warning.message + ": " + warning.description;
        else
            line += ": ok";
        if (!answers.empty())
            line += "; device answered: " + x::strings::join(answers, "; ");
        return line;
    }

    /// @brief logs line as a line of the task, with the number of lines skipped
    /// before it, as take() returned it. Returns before the log writes the line, and
    /// the line shows the time of this call. A line that still waits when the process
    /// dies without closing the log is lost.
    void log(const std::string &line, const std::size_t skipped) {
        const auto time = absl::Now();
        auto text = this->task + ": " + line + LineLimit::note(skipped);
        {
            std::lock_guard lock(this->pending_mu);
            if (this->pending.size() < MAX_PENDING) {
                this->pending.push_back({.time = time, .text = std::move(text)});
                this->pending_cv.notify_one();
                return;
            }
        }
        std::lock_guard lock(this->mu);
        this->limit.add_skipped(skipped + 1);
    }

    /// @brief logs line when the rate limit allows it.
    void log(const std::string &line) {
        if (const auto skipped = this->take()) this->log(line, *skipped);
    }
};
}
