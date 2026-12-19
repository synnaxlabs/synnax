// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <limits>
#include <mutex>
#include <ostream>
#include <set>
#include <string>

#include "x/cpp/log/log.h"
#include "x/cpp/telem/telem.h"

namespace driver::bypass {
/// @brief how the Driver holds frames for the Core while the Core is slow or
/// unreachable.
struct OutageConfig {
    /// @brief the bytes that frames waiting for the Core may hold, for all tasks of the
    /// Driver together. When it is full, new frames go to the spool. Without a spool,
    /// a write waits while the Core is reachable, and drops its frame while the Core is
    /// not. While the spool refuses frames, a write also waits while the Core is
    /// reachable. A write also waits, for a few ms at most, while the Core still sends
    /// the frames queued since it was last reached. A write to a reachable Core does
    /// not count the frames that wait out an outage, so those can hold this size again.
    size_t queue_size = size_t{256} * 1024 * 1024;
    /// @brief the longest time that a stopping task sends the frames that wait for the
    /// Core. It drops the rest.
    x::telem::TimeSpan drain_timeout = 5 * x::telem::SECOND;
    /// @brief the shortest time between two task status reports of a new drop count.
    x::telem::TimeSpan drop_report_interval = 5 * x::telem::SECOND;
    /// @brief the wait before a task first tries again to reach an unreachable Core.
    /// Each later wait is 1.1 times longer.
    x::telem::TimeSpan reopen_interval = x::telem::SECOND;
    /// @brief the longest wait between two tries to reach an unreachable Core.
    x::telem::TimeSpan max_reopen_interval = x::telem::MINUTE;
    /// @brief the bytes of frames that each task holds in memory on their way to the
    /// spool while the queue is full. Past it, the task waits for the disk.
    size_t spill_size = size_t{64} * 1024 * 1024;

    /// @brief reads the fields that p sets. An interval is a number of seconds or text
    /// such as "500ms". Binds a field error to a size or interval of 0 or less, to a
    /// negative drain timeout, and to an interval out of range, and keeps the value
    /// before it.
    template<typename Parser>
    void override(Parser &p) {
        const auto bytes = [&p](const std::string &name, size_t &value) {
            const auto v = p.field(name, value);
            if (v == 0) {
                p.field_err(name, "must be greater than 0");
                return;
            }
            value = v;
        };
        bytes("queue_size", this->queue_size);
        bytes("spill_size", this->spill_size);
        const auto span = [&p](
                              const std::string &name,
                              x::telem::TimeSpan &value,
                              const bool zero_allowed
                          ) {
            const auto s = x::telem::span_field(p, name, value, x::telem::SECOND);
            if (s.nanoseconds() < 0 || (s.nanoseconds() == 0 && !zero_allowed)) {
                p.field_err(
                    name,
                    zero_allowed ? "must not be negative" : "must be greater than 0"
                );
                return;
            }
            value = s;
        };
        span("drain_timeout", this->drain_timeout, true);
        span("drop_report_interval", this->drop_report_interval, false);
        span("reopen_interval", this->reopen_interval, false);
        span("max_reopen_interval", this->max_reopen_interval, false);
    }

    friend std::ostream &operator<<(std::ostream &os, const OutageConfig &cfg) {
        const auto field = [&os](const std::string &name) -> std::ostream & {
            return os << "  " << x::log::SHALE() << name << x::log::RESET() << ": ";
        };
        field("queue size") << cfg.queue_size / (size_t{1024} * 1024) << " MB\n";
        field("drain timeout") << cfg.drain_timeout.seconds() << "s\n";
        field("drop report interval") << cfg.drop_report_interval.seconds() << "s\n";
        field("reopen interval") << cfg.reopen_interval.seconds() << "s\n";
        field("max reopen interval") << cfg.max_reopen_interval.seconds() << "s\n";
        field("spill size") << cfg.spill_size / (size_t{1024} * 1024) << " MB";
        return os;
    }
};

/// @brief a count of bytes that many queues share, up to a fixed size. Some of the
/// bytes can be stranded: held by a queue that waits out a Core outage. Safe for
/// concurrent use. Only wait and wake take a lock.
class Budget {
    const size_t cap;
    std::atomic<size_t> held = 0;
    std::atomic<size_t> stranded = 0;
    std::atomic<size_t> sent = 0;
    std::atomic<size_t> waiters = 0;
    /// @brief the smallest bytes that a caller of wait needs. Changed only under mu.
    std::atomic<size_t> smallest = std::numeric_limits<size_t>::max();
    std::mutex mu;
    std::condition_variable cv;
    std::multiset<size_t> needs;

public:
    explicit Budget(const size_t size): cap(size) {}

    Budget(const Budget &) = delete;
    Budget &operator=(const Budget &) = delete;

    /// @brief takes bytes from the budget.
    /// @param force takes them even when they do not fit.
    /// @returns false, and takes nothing, when the bytes do not fit.
    bool reserve(const size_t bytes, const bool force = false) {
        if (force) {
            this->held.fetch_add(bytes, std::memory_order_relaxed);
            return true;
        }
        auto current = this->held.load();
        do {
            if (current + bytes > this->cap) return false;
        } while (!this->held.compare_exchange_weak(current, current + bytes));
        return true;
    }

    /// @brief takes bytes from the budget when they fit beside the bytes that are not
    /// stranded.
    /// @returns false, and takes nothing, when the bytes do not fit.
    bool reserve_live(const size_t bytes) {
        auto current = this->held.load();
        do {
            const auto strand = this->stranded.load();
            const auto live = current > strand ? current - strand : 0;
            if (live + bytes > this->cap) return false;
        } while (!this->held.compare_exchange_weak(current, current + bytes));
        return true;
    }

    /// @brief marks held bytes as stranded, and wakes the callers of wait.
    void strand(const size_t bytes) {
        this->stranded.fetch_add(bytes);
        if (this->waiters.load() > 0) this->wake();
    }

    /// @brief marks stranded bytes as held by a live queue again.
    void unstrand(const size_t bytes) { this->stranded.fetch_sub(bytes); }

    /// @brief gives back bytes that reserve took. Wakes the callers of wait once the
    /// smallest bytes that one of them needs fit beside the bytes that are not
    /// stranded.
    void release(const size_t bytes) {
        const auto current = this->held.fetch_sub(bytes) - bytes;
        if (this->waiters.load() == 0) return;
        const auto strand = this->stranded.load();
        const auto live = current > strand ? current - strand : 0;
        const auto need = this->smallest.load();
        if (need <= this->cap && live + need <= this->cap) this->wake();
    }

    /// @brief blocks until done returns true. It checks done again after each wake,
    /// and after each release that frees need bytes beside the bytes that are not
    /// stranded. A need of 0 checks done after every release.
    template<typename Done>
    void wait(const size_t need, Done done) {
        std::unique_lock lock(this->mu);
        const auto it = this->needs.insert(need);
        this->smallest = *this->needs.begin();
        this->waiters.fetch_add(1);
        this->cv.wait(lock, done);
        this->waiters.fetch_sub(1);
        this->needs.erase(it);
        this->smallest = this->needs.empty() ? std::numeric_limits<size_t>::max()
                                             : *this->needs.begin();
    }

    /// @brief makes the callers of wait check done again. Call it after a change that
    /// done reads, other than a release.
    void wake() {
        { std::lock_guard lock(this->mu); }
        this->cv.notify_all();
    }

    /// @brief counts bytes that a queue sent to the Core and holds outside the budget
    /// until the Core confirms them.
    void hold_sent(const size_t bytes) {
        this->sent.fetch_add(bytes, std::memory_order_relaxed);
    }

    /// @brief stops counting bytes that hold_sent counted.
    void release_sent(const size_t bytes) {
        this->sent.fetch_sub(bytes, std::memory_order_relaxed);
    }

    /// @returns the bytes that hold_sent counts for all queues.
    [[nodiscard]] size_t held_sent() const {
        return this->sent.load(std::memory_order_relaxed);
    }

    /// @returns the bytes that all reservations hold.
    [[nodiscard]] size_t used() const {
        return this->held.load(std::memory_order_relaxed);
    }

    /// @returns the callers that block in wait.
    [[nodiscard]] size_t waiting() const { return this->waiters.load(); }

    /// @returns the bytes that the budget holds at most, except for forced
    /// reservations.
    [[nodiscard]] size_t size() const { return this->cap; }
};
}
