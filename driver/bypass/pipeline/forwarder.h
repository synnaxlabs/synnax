// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdlib>
#include <deque>
#include <functional>
#include <iterator>
#include <limits>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <utility>
#include <variant>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/thread/thread.h"

#include "driver/bypass/outage.h"
#include "driver/pipeline/acquisition.h"

#ifdef BENCH_PAD
#define BENCH_ALIGN alignas(64)
#else
#define BENCH_ALIGN
#endif
namespace driver::bypass::pipeline {
inline int64_t bench_env(const char *name, const int64_t fallback) {
    const char *v = std::getenv(name);
    return v == nullptr ? fallback : std::atoll(v);
}
/// @brief writes that waited for the queue to drain, for the e2e bench only.
inline std::atomic<size_t> bench_waits = 0;
/// @brief the longest time a write spent in each wait, in nanoseconds.
inline std::atomic<int64_t> bench_max_pace{0}, bench_max_budget{0}, bench_max_lock{0};
inline void
bench_max(std::atomic<int64_t> &m, const std::chrono::steady_clock::time_point s) {
    const auto d = (std::chrono::steady_clock::now() - s).count();
    auto cur = m.load(std::memory_order_relaxed);
    while (d > cur && !m.compare_exchange_weak(cur, d)) {}
}
/// @brief an estimate of the bookkeeping bytes that one heap allocation costs.
constexpr size_t ALLOCATION_OVERHEAD = 32;
/// @brief the bytes a queued frame holds in addition to its series.
constexpr size_t FRAME_OVERHEAD = sizeof(x::telem::Frame) +
                                  sizeof(std::vector<synnax::channel::Key>) +
                                  sizeof(std::vector<x::telem::Series>) +
                                  4 * ALLOCATION_OVERHEAD;
/// @brief the bytes a queued series holds in addition to its samples.
constexpr size_t SERIES_OVERHEAD = sizeof(x::telem::Series) +
                                   sizeof(synnax::channel::Key) +
                                   2 * ALLOCATION_OVERHEAD;
/// @brief the bytes a queued authority change holds in addition to its keys and
/// authorities.
constexpr size_t AUTHORITIES_OVERHEAD = sizeof(::driver::pipeline::Authorities) +
                                        2 * ALLOCATION_OVERHEAD;

/// @returns bytes as a whole number of the largest unit that holds it, such as
/// "128 KB".
inline std::string format_size(const size_t bytes) {
    constexpr size_t KB = 1024;
    if (bytes >= KB * KB * KB) return std::to_string(bytes / (KB * KB * KB)) + " GB";
    if (bytes >= KB * KB) return std::to_string(bytes / (KB * KB)) + " MB";
    if (bytes >= KB) return std::to_string(bytes / KB) + " KB";
    return std::to_string(bytes) + " B";
}

/// @brief shows a warning on a task status, or stops showing it when message is empty.
using Warn = std::function<
    void(const std::string &message, const std::string &description)>;

/// @brief counts the frames that a Forwarder dropped, by cause.
struct Drops {
    /// @brief frames dropped because the queue budget was full while the Core was
    /// unreachable.
    size_t full = 0;
    /// @brief frames still queued when the task stopped.
    size_t stopped = 0;
    /// @brief frames still queued when a Core error stopped the forwarder.
    size_t failed = 0;

    /// @returns the frames dropped for any cause.
    [[nodiscard]] size_t total() const {
        return this->full + this->stopped + this->failed;
    }
};

/// @brief configures a Forwarder.
struct ForwarderConfig {
    /// @brief the bytes that queued frames and authority changes hold, overhead
    /// included. Forwarders that share it share one cap. A write past it waits for
    /// space while the Core writer is open. Otherwise it drops its frame, the newest
    /// one, and counts it.
    std::shared_ptr<Budget> budget = std::make_shared<Budget>(
        OutageConfig{}.queue_size
    );
    /// @brief the shortest time between two reports of a new drop count. While it backs
    /// off from a transient Core error, the forwarder also reports at this interval.
    x::telem::TimeSpan drop_report_interval = OutageConfig{}.drop_report_interval;
    /// @brief the longest time that close() sends queued ops to the Core. It drops and
    /// counts what is left after it, and ends a write or close that blocks on the Core.
    x::telem::TimeSpan drain_timeout = OutageConfig{}.drain_timeout;
    /// @brief warns while the queue lags, as report() says. Once a frame drops, it
    /// reports the drop count instead, and leaves the final count when the forwarder
    /// closes. Called from the forwarder thread only.
    Warn warn;
    /// @brief the backoff from a transient Core error. The forwarder retries with no
    /// limit, so only the intervals apply.
    x::breaker::Config breaker{
        .base_interval = OutageConfig{}.reopen_interval,
        .scale = 1.1f,
        .max_interval = OutageConfig{}.max_reopen_interval,
    };
    /// @brief how long the forwarder reopens a Core writer that the Core refuses
    /// because another writer holds its control subject, from the first refusal. Past
    /// it, the refusal stops the forwarder.
    x::telem::TimeSpan subject_wait = ::driver::pipeline::SUBJECT_WAIT;
};

/// @brief delivers a task's frames and authority changes to the Core in order, on its
/// own thread. While the Core writer is open, a task waits on the Core as it would on
/// a direct Core writer: when the queue is full, and when the Core would take longer
/// than LATE to send what the queue holds. A task does not wait on a Core that takes
/// no op for STALL. It opens and reopens the Core
/// writer after a transient Core error, and for up to ForwarderConfig::subject_wait
/// while the Core refuses it for its control subject. Any other Core error stops it,
/// drops and counts what it holds, and its next write returns that error. All methods
/// are safe to call from one task thread.
class Forwarder {
    using Op = std::variant<x::telem::Frame, ::driver::pipeline::Authorities>;

    /// @brief the most bytes of sent frames that wait for the task thread to reuse.
    static constexpr size_t MAX_SPENT_BYTES = size_t{512} * 1024;
    /// @brief how long the forwarder thread polls for an op before it sleeps. It polls
    /// only while ops come closer together than this.
    static constexpr std::chrono::nanoseconds SPIN = std::chrono::microseconds(50);
    /// @brief the longest time the Core may take to send what the queue holds before a
    /// write waits.
    static inline const std::chrono::nanoseconds LATE = std::chrono::microseconds(
        bench_env("SYNNAX_BYPASS_LATE_US", 5000)
    );
    /// @brief how long the Core takes no op before it counts as stalled, so writes
    /// stop waiting for it.
    static inline const std::chrono::nanoseconds
        STALL_FLOOR = std::chrono::microseconds(
            bench_env("SYNNAX_BYPASS_STALL_US", 50000)
        );
    static inline const int64_t STALL_COST_MULT = bench_env(
        "SYNNAX_BYPASS_STALL_COST_MULT",
        0
    );
    /// 0: a stall ends at the next finished op. 1: it ends once recent_cost is under
    /// the stall bound.
    static inline const int64_t STALL_END = bench_env("SYNNAX_BYPASS_STALL_END", 0);
    /// 1: a write waits at most the stall bound in all, then unpaces the queue.
    static inline const int64_t WAIT_CAP = bench_env("SYNNAX_BYPASS_WAIT_CAP", 0);
    /// the most queued frames that one Core write carries.
    static inline const int64_t BATCH = bench_env("SYNNAX_BYPASS_BATCH", 1);
    static constexpr size_t MAX_MERGED_BYTES = 1 << 20;
    x::telem::Frame merged;

    /// @brief writes the run of frames at the front of batch in one Core write, and
    /// sets n to the number of ops it sent.
    x::errors::Error apply_run(::driver::pipeline::Writer &writer, size_t &n) {
        n = 1;
        if (BATCH <= 1 ||
            !std::holds_alternative<x::telem::Frame>(this->batch.front().op))
            return this->apply(writer, this->batch.front().op);
        size_t bytes = this->batch.front().bytes;
        while (n < this->batch.size() && n < static_cast<size_t>(BATCH) &&
               std::holds_alternative<x::telem::Frame>(this->batch[n].op) &&
               bytes + this->batch[n].bytes <= MAX_MERGED_BYTES) {
            bytes += this->batch[n].bytes;
            n++;
        }
        if (n == 1) return this->apply(writer, this->batch.front().op);
        if (this->merged.channels == nullptr) this->merged = x::telem::Frame(0);
        this->merged.clear();
        for (size_t i = 0; i < n; i++) {
            auto &fr = std::get<x::telem::Frame>(this->batch[i].op);
            for (size_t j = 0; j < fr.size(); j++)
                this->merged.emplace(fr.channels->at(j), std::move(fr.series->at(j)));
        }
        const auto err = writer.write(this->merged);
        size_t at = 0;
        for (size_t i = 0; i < n; i++) {
            auto &fr = std::get<x::telem::Frame>(this->batch[i].op);
            for (size_t j = 0; j < fr.size(); j++)
                fr.series->at(j) = std::move(this->merged.series->at(at++));
        }
        this->merged.clear();
        if (err) n = 0;
        return err;
    }
    static inline const bool STALL_BACKLOG = bench_env(
                                                 "SYNNAX_BYPASS_STALL_BACKLOG",
                                                 0
                                             ) != 0;
    static inline const int64_t RESUME_DIV = bench_env("SYNNAX_BYPASS_RESUME_DIV", 2);
    static inline const int64_t LATE_OPS = bench_env("SYNNAX_BYPASS_LATE_OPS", 0);
    static inline const std::chrono::nanoseconds PACE_SPIN = std::chrono::microseconds(
        bench_env("SYNNAX_BYPASS_PACE_SPIN_US", 0)
    );
    static constexpr int64_t resume() { return -1; }
    [[nodiscard]] std::chrono::nanoseconds stall() const {
        return std::max(
            STALL_FLOOR,
            std::chrono::nanoseconds(
                STALL_COST_MULT * this->op_cost.load(std::memory_order_relaxed)
            )
        );
    }
    /// @brief how long a task shows that it lags after a write waits for the queue to
    /// drain.
    static constexpr std::chrono::nanoseconds PACED_LAG = std::chrono::seconds(1);
    /// @brief the description of a lag from a write that waits for the queue to drain.
    static constexpr auto PACED_DESCRIPTION =
        "The Core takes frames more slowly than this task writes them, so the task "
        "waits for the Core.";

    struct Entry {
        Op op;
        size_t bytes;
    };

    std::shared_ptr<::driver::pipeline::WriterFactory> server;
    synnax::framer::WriterConfig config;
    const std::shared_ptr<Budget> budget;
    const std::chrono::nanoseconds drop_report_interval;
    const std::chrono::nanoseconds drain_timeout;
    const Warn warn;
    /// @brief the description of the warning that the queue lags.
    const std::string lag_description;
    const x::breaker::Config backoff;
    const x::telem::TimeSpan subject_wait;

    // Only the forwarder thread touches these.
    size_t failures = 0;
    ::driver::pipeline::SubjectRefusals refusals;
    bool lagging = false;
    std::string shown_message;
    std::string shown_description;
    std::chrono::steady_clock::time_point drops_shown_at;

    /// @brief the entries that the forwarder thread took from the queue and sends.
    std::deque<Entry> batch;
    /// @brief the frames of batch that went to the Core, for recycle.
    std::vector<Entry> sent;
    /// @brief cleared frames that went to the Core, which writes reuse. Only the task
    /// thread touches it.
    std::vector<x::telem::Frame> reusable;

    BENCH_ALIGN std::mutex mu;
    std::condition_variable cv;
    std::deque<Entry> queue;
    /// @brief frames that went to the Core, which the task thread reuses. The task
    /// thread then allocates and frees its frames, and it alone counts the references
    /// to the series buffers it shares with its caller.
    std::vector<Entry> spent;
    /// @brief the bytes that spent holds, at most MAX_SPENT_BYTES.
    size_t spent_bytes = 0;
    /// @brief the bytes that queue and batch hold, which budget also counts. Changed
    /// only under mu, except that the forwarder thread subtracts each op it sends.
    BENCH_ALIGN std::atomic<size_t> queue_bytes = 0;
    /// @brief the ops that queue and batch hold, which change with queue_bytes.
    std::atomic<size_t> queue_ops = 0;
    /// @brief the ops at the front of the queue that came while the Core was
    /// unreachable. Their bytes stay stranded in the budget until they are sent, and
    /// writes do not wait for them to drain.
    std::atomic<size_t> backlog_ops = 0;
    /// @brief the bytes of the backlog ops.
    std::atomic<size_t> backlog_bytes = 0;
    /// @brief the ops at the front of the queue that writes do not wait for: the
    /// backlog, and the ops that queue behind it while it drains.
    std::atomic<size_t> unpaced_ops = 0;
    /// @brief the ops at the front of the queue that queued while the Core stalled.
    std::atomic<size_t> stalled_ops = 0;
    /// @brief true from a stall until the Core finishes its next op. Ops that queue
    /// while it is true join the stalled ops.
    std::atomic<bool> stall_open = false;
    /// @brief a fast moving average of the time the Core takes per op, stalls included.
    std::atomic<int64_t> recent_cost{0};
    /// @brief true once a write waits for space in the budget, until report() reads it.
    std::atomic<bool> waited = false;
    /// @brief true while the forwarder thread waits for an op.
    bool idle = false;
    /// @brief the open Core writer, which close() cancels at the drain deadline.
    ::driver::pipeline::Writer *current = nullptr;
    /// @brief ends the Core open in progress, which close() cancels at the drain
    /// deadline. Null between opens.
    std::shared_ptr<freighter::Canceler> opening;
    /// @brief true once the forwarder thread ends.
    bool done = false;
    std::condition_variable done_cv;
    /// @brief true while a Core writer is open, so a write to a full queue waits.
    /// Changed only under mu. While it is false, the budget counts the bytes of the
    /// queue as stranded.
    std::atomic<bool> reachable = false;
    /// @brief true once interrupt() ends the writes that wait for space.
    std::atomic<bool> interrupted = false;
    /// @brief true while a write waits for the queue to drain below LATE.
    BENCH_ALIGN std::atomic<bool> pacing = false;
    /// @brief the steady clock time at which a write last waited for the queue to
    /// drain, in nanoseconds.
    std::atomic<int64_t> paced_at{std::numeric_limits<int64_t>::min() / 2};
    /// @brief signals a write that waits for the queue to drain. Used with mu.
    std::condition_variable paced;
    /// @brief the steady clock time of the last op the Core took, in nanoseconds.
    BENCH_ALIGN std::atomic<int64_t> progressed{0};
    /// @brief the steady clock time at which the op in flight started, in nanoseconds,
    /// or 0 when none is in flight.
    std::atomic<int64_t> sending_since{0};
    /// @brief the average time the Core takes to send one op, in nanoseconds.
    std::atomic<int64_t> op_cost{0};
    /// @brief how many ops op_cost averages over, about, so one slow op moves it
    /// little.
    static constexpr int64_t COST_WEIGHT = 64;
    /// @brief the time between the last two ops that entered the queue, in nanoseconds.
    BENCH_ALIGN std::atomic<int64_t> gap{std::numeric_limits<int64_t>::max()};
    /// @brief when the last op entered the queue. Changed only under mu.
    std::chrono::steady_clock::time_point last_queued;
    Drops drops;
    /// @brief drops.total(), which report() reads without mu.
    std::atomic<size_t> dropped_total = 0;
    /// @brief the frames this forwarder dropped at the cap, for its log.
    size_t cap_drops = 0;
    bool closing = false;
    /// @brief the steady clock time at which close() stops sending, in nanoseconds.
    std::atomic<int64_t> close_deadline{std::numeric_limits<int64_t>::max()};
    x::errors::Error err = x::errors::NIL;
    bool settled = false;
    std::condition_variable settled_cv;
    /// @brief ends the first open, which opened() waits on. Null after it.
    std::shared_ptr<freighter::Canceler> open_canceler;
    std::thread thread;

    /// @brief ends the wait in opened() with the result of the first open.
    void settle() {
        {
            std::lock_guard lock(this->mu);
            if (this->settled) return;
            this->settled = true;
        }
        this->settled_cv.notify_all();
    }

    static size_t frame_bytes(const x::telem::Frame &fr) {
        size_t size = FRAME_OVERHEAD;
        for (const auto &s: *fr.series)
            size += SERIES_OVERHEAD + s.byte_size();
        return size;
    }

    static size_t authorities_bytes(const ::driver::pipeline::Authorities &auth) {
        return AUTHORITIES_OVERHEAD + auth.keys.size() * sizeof(synnax::channel::Key) +
               auth.authorities.size() * sizeof(x::control::Authority);
    }

    /// @brief queues entry, whose bytes the budget holds. Requires mu. Returns true
    /// when the forwarder thread waits for an op and must wake for it.
    bool push_locked(Entry entry) {
        const auto now = std::chrono::steady_clock::now();
        this->gap.store((now - this->last_queued).count(), std::memory_order_relaxed);
        this->last_queued = now;
        if (!this->reachable) {
            this->budget->strand(entry.bytes);
            this->backlog_ops.fetch_add(1, std::memory_order_relaxed);
            this->backlog_bytes.fetch_add(entry.bytes, std::memory_order_relaxed);
        }
        const bool stalled = this->stall_open.load(std::memory_order_relaxed);
        if (stalled) this->stalled_ops.fetch_add(1, std::memory_order_relaxed);
        if (!this->reachable || this->backlog_ops.load(std::memory_order_relaxed) > 0 ||
            stalled)
            this->unpaced_ops.fetch_add(1, std::memory_order_relaxed);
        this->queue_bytes.fetch_add(entry.bytes, std::memory_order_relaxed);
        this->queue_ops.fetch_add(1, std::memory_order_relaxed);
        this->queue.push_back(std::move(entry));
        return this->idle;
    }

    [[nodiscard]] std::chrono::steady_clock::time_point deadline() const {
        return std::chrono::steady_clock::time_point(
            std::chrono::duration_cast<std::chrono::steady_clock::duration>(
                std::chrono::nanoseconds(
                    this->close_deadline.load(std::memory_order_relaxed)
                )
            )
        );
    }

    [[nodiscard]] bool expired() const {
#ifdef BENCH_LEAN
        if (this->close_deadline.load(std::memory_order_relaxed) ==
            std::numeric_limits<int64_t>::max())
            return false;
#endif
        return std::chrono::steady_clock::now() >= this->deadline();
    }

    void show(const std::string &message, const std::string &description) {
        if (message == this->shown_message && description == this->shown_description)
            return;
        this->shown_message = message;
        this->shown_description = description;
        this->warn(message, description);
    }

    void show_drops(const Drops &dropped) {
        this->drops_shown_at = std::chrono::steady_clock::now();
        std::string description;
        const auto add = [&description](const size_t count, const std::string &cause) {
            if (count == 0) return;
            if (!description.empty()) description += ' ';
            description += "Dropped " + std::to_string(count) +
                           (count == 1 ? " frame" : " frames") + " because " + cause +
                           ".";
        };
        add(dropped.full, "the Driver's queue for the Core was full");
        add(dropped.stopped, "the task stopped before delivery to the Core");
        add(dropped.failed, "a Core error stopped delivery");
        this->show("Dropped frames", description);
    }

    /// @brief shows on the task status whether the queue lags or drops frames. The
    /// queue lags once the budget is half full and either the queue holds a quarter of
    /// the used bytes or a write waited for space. It lags until it empties or the
    /// budget drains below a quarter. A task that keeps up while other tasks fill the
    /// budget does not lag.
    void report() {
        if (!this->warn) return;
        const auto bytes = this->budget->used();
        const auto queued = this->queue_bytes.load(std::memory_order_relaxed);
        // A pace lags only while the queue holds ops, so it clears once the queue
        // empties.
        const auto paced = queued > 0 &&
                           std::chrono::steady_clock::now().time_since_epoch().count() -
                                   this->paced_at.load(std::memory_order_relaxed) <
                               PACED_LAG.count();
        if (!paced && (queued == 0 || bytes * 4 < this->budget->size()))
            this->lagging = false;
        else if (
            paced || (bytes * 2 >= this->budget->size() &&
                      (queued * 4 >= bytes || this->waited.exchange(false)))
        )
            this->lagging = true;
        if (this->dropped_total.load(std::memory_order_relaxed) > 0) {
            if (this->shown_message != "Dropped frames" ||
                std::chrono::steady_clock::now() - this->drops_shown_at >=
                    this->drop_report_interval)
                this->show_drops(this->dropped());
            return;
        }
        if (!this->lagging) {
            this->show("", "");
            return;
        }
        this->show(
            "Falling behind the Core",
            paced ? PACED_DESCRIPTION : this->lag_description
        );
    }

    /// @brief leaves the final drop count on the task status, which shows it in the
    /// stop status, or clears the warning when no frame dropped.
    void report_closed() {
        if (!this->warn) return;
        const auto dropped = this->dropped();
        if (dropped.total() == 0)
            this->show("", "");
        else
            this->show_drops(dropped);
    }

    /// @brief waits for ops and moves all of them into batch, so the forwarder thread
    /// sends them without the lock. Ops that come during a send go in the next batch.
    /// Returns false once closing leaves none, or once the drain timeout passes.
    bool take() {
        if (this->gap.load(std::memory_order_relaxed) < SPIN.count()) {
            const auto until = std::chrono::steady_clock::now() + SPIN;
            while (this->queue_bytes.load(std::memory_order_relaxed) == 0 &&
                   std::chrono::steady_clock::now() < until)
                std::this_thread::yield();
        }
        std::unique_lock lock(this->mu);
        if (this->queue.empty() && !this->closing) {
            if (this->pacing) this->paced.notify_all();
            this->idle = true;
            this->cv.wait(lock, [this] {
                return this->closing || !this->queue.empty();
            });
            this->idle = false;
        }
        if (this->queue.empty() || this->expired()) return false;
        this->batch.swap(this->queue);
        return true;
    }

    /// @brief puts the ops of batch that were not sent back at the front of the queue.
    void unsent() {
        if (this->batch.empty()) return;
        std::lock_guard lock(this->mu);
        this->queue.insert(
            this->queue.begin(),
            std::make_move_iterator(this->batch.begin()),
            std::make_move_iterator(this->batch.end())
        );
        this->batch.clear();
    }

    /// @brief marks the queue as backlog once the Core is lost, which strands its
    /// bytes in the budget and wakes a write that waits. Requires mu.
    void set_reachable(const bool value) {
        this->reachable = value;
        if (value) return;
        const auto bytes = this->queue_bytes.load();
        this->budget->strand(bytes - this->backlog_bytes.load());
        this->backlog_bytes = bytes;
        this->backlog_ops = this->queue_ops.load();
        this->unpaced_ops = this->queue_ops.load();
        this->paced.notify_all();
        this->budget->wake();
    }

    /// @brief drops every waiting frame and counts it under cause.
    void drop_queue(size_t Drops::*cause) {
        std::lock_guard lock(this->mu);
        for (const auto &entry: this->queue)
            if (std::holds_alternative<x::telem::Frame>(entry.op))
                ++(this->drops.*cause);
        this->dropped_total = this->drops.total();
        this->queue.clear();
        const auto bytes = this->queue_bytes.exchange(0);
        this->queue_ops = 0;
        this->backlog_ops = 0;
        this->unpaced_ops = 0;
        this->stalled_ops = 0;
        this->stall_open = false;
        this->budget->unstrand(this->backlog_bytes.exchange(0));
        this->budget->release(bytes);
    }

    /// @brief waits out the backoff after a transient Core error, and reports the queue
    /// while it waits. Returns false once close() begins, so a stop never waits it out.
    bool back_off(const x::errors::Error &err) {
        this->failures++;
        const auto interval = this->backoff.interval(this->failures);
        LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name << " retry "
                     << this->failures << " in " << interval.seconds() << " s: " << err;
        const auto until = std::chrono::steady_clock::now() + interval.chrono();
        while (true) {
            {
                std::unique_lock lock(this->mu);
                const auto wake = std::min(
                    until,
                    std::chrono::steady_clock::now() + this->drop_report_interval
                );
                if (this->cv.wait_until(lock, wake, [this] { return this->closing; }))
                    return false;
            }
            if (std::chrono::steady_clock::now() >= until) return true;
            this->report();
        }
    }

    /// @brief backs off after a transient Core error, or a refusal for the control
    /// subject within subject_wait. Any other Core error stops the forwarder. Returns
    /// false when the forwarder must stop.
    bool wait(const x::errors::Error &err) {
        if (this->expired()) {
            this->drop_queue(&Drops::stopped);
            this->settle();
            return false;
        }
        if (this->refusals.record(err)) this->failures = 0;
        const bool refused = err.matches(x::errors::SUBJECT_TAKEN) &&
                             this->refusals.within(this->subject_wait);
        if (refused ||
            synnax::errors::classify(err) == synnax::errors::Kind::TRANSIENT) {
            this->settle();
            if (this->back_off(err)) return true;
            this->drop_queue(&Drops::stopped);
            return false;
        }
        LOG(ERROR) << "[bypass.forwarder] " << this->config.subject.name
                   << " stopped: " << err;
        {
            std::lock_guard lock(this->mu);
            this->err = err;
        }
        this->drop_queue(&Drops::failed);
        this->settle();
        return false;
    }

    /// @brief applies op to writer, and keeps the authorities that a reopened writer
    /// needs.
    x::errors::Error apply(::driver::pipeline::Writer &writer, const Op &op) {
        if (const auto *fr = std::get_if<x::telem::Frame>(&op))
            return writer.write(*fr);
        const auto &auth = std::get<::driver::pipeline::Authorities>(op);
        if (const auto err = writer.set_authority(auth)) return err;
        auth.apply(this->config);
        return x::errors::NIL;
    }

    /// @brief sends batch to writer, and gives back the bytes of each op it sends.
    x::errors::Error send(::driver::pipeline::Writer &writer) {
#ifdef BENCH_LEAN
        size_t unreleased = 0;
        x::defer::defer flush([&] {
            if (unreleased > 0) this->budget->release(unreleased);
        });
        auto next_start = std::chrono::steady_clock::now();
#endif
        while (!this->batch.empty() && !this->expired()) {
#ifdef BENCH_LEAN
            const auto start = next_start;
#else
            const auto start = std::chrono::steady_clock::now();
#endif
            this->sending_since.store(
                start.time_since_epoch().count(),
                std::memory_order_relaxed
            );
            size_t run = 1;
            const auto err = this->apply_run(writer, run);
            this->sending_since.store(0, std::memory_order_relaxed);
            if (err) return err;
            const auto end = std::chrono::steady_clock::now();
#ifdef BENCH_LEAN
            next_start = end;
#endif
            this->progressed.store(
                end.time_since_epoch().count(),
                std::memory_order_relaxed
            );
            const auto cost = this->op_cost.load(std::memory_order_relaxed);
            const auto took = (end - start).count() / static_cast<int64_t>(run);
            const auto recent = this->recent_cost.load(std::memory_order_relaxed);
            const auto next = recent == 0 ? took : recent + (took - recent) / 4;
            this->recent_cost.store(next, std::memory_order_relaxed);
            if (STALL_END == 0 || next < this->stall().count())
                this->stall_open.store(false, std::memory_order_relaxed);
            if (cost == 0 || took < this->stall().count())
                this->op_cost.store(
                    cost == 0 ? took : cost + (took - cost) / COST_WEIGHT,
                    std::memory_order_relaxed
                );
            for (size_t r = 0; r < run; r++) {
                auto &entry = this->batch.front();
                this->queue_bytes.fetch_sub(entry.bytes, std::memory_order_relaxed);
                this->queue_ops.fetch_sub(1, std::memory_order_relaxed);
                if (this->unpaced_ops.load(std::memory_order_relaxed) > 0)
                    this->unpaced_ops.fetch_sub(1, std::memory_order_relaxed);
                if (this->stalled_ops.load(std::memory_order_relaxed) > 0)
                    this->stalled_ops.fetch_sub(1, std::memory_order_relaxed);
                if (this->backlog_ops.load(std::memory_order_relaxed) > 0) {
                    this->backlog_ops.fetch_sub(1, std::memory_order_relaxed);
                    this->backlog_bytes.fetch_sub(
                        entry.bytes,
                        std::memory_order_relaxed
                    );
                    this->budget->unstrand(entry.bytes);
                }
                if (this->pacing.load(std::memory_order_relaxed) &&
                    !this->late(resume())) {
                    { std::lock_guard lock(this->mu); }
                    this->paced.notify_all();
                }
#ifdef BENCH_LEAN
                unreleased += entry.bytes;
                if (this->budget->waiting() ||
                    this->pacing.load(std::memory_order_relaxed)) {
                    this->budget->release(unreleased);
                    unreleased = 0;
                }
#else
                this->budget->release(entry.bytes);
#endif
                if (std::holds_alternative<x::telem::Frame>(entry.op))
                    this->sent.push_back(std::move(entry));
                this->batch.pop_front();
            }
            this->report();
        }
        return x::errors::NIL;
    }

    /// @brief returns true when the Core would take longer than LATE to send the ops
    /// that the queue holds past its unpaced ops. Before the Core sends its first op,
    /// the time the op in flight has taken stands in for the average.
    [[nodiscard]] bool late(const int64_t resuming = 0) const {
        auto cost = this->op_cost.load(std::memory_order_relaxed);
        if (const auto since = this->sending_since.load(std::memory_order_relaxed);
            cost == 0 && since != 0)
            cost = std::chrono::steady_clock::now().time_since_epoch().count() - since;
        const auto ops = static_cast<int64_t>(
            this->queue_ops.load(std::memory_order_relaxed) -
            this->unpaced_ops.load(std::memory_order_relaxed)
        );
        const int64_t div = resuming < 0 ? RESUME_DIV : 1;
        if (LATE_OPS > 0) return ops > LATE_OPS / div;
        return ops * cost > LATE.count() / div;
    }

    /// @brief waits while the queue is late, as a write to a direct Core writer waits
    /// for the Core. It does not wait once the Core takes no op for STALL, loses the
    /// writer, or interrupt() runs.
    void wait_for_pace() {
        if (!this->late()) return;
        if (PACE_SPIN.count() > 0) {
            const auto until = std::chrono::steady_clock::now() + PACE_SPIN;
            while (this->late(resume()) && std::chrono::steady_clock::now() < until)
                std::this_thread::yield();
            if (!this->late(resume())) return;
        }
        std::unique_lock lock(this->mu);
        this->pacing = true;
        x::defer::defer done([this] { this->pacing = false; });
        bool counted = false;
        const auto began = std::chrono::steady_clock::now();
        while (this->late(resume()) && this->reachable && !this->interrupted &&
               !this->closing && !this->err) {
            if (WAIT_CAP && std::chrono::steady_clock::now() - began >= this->stall()) {
                this->unpaced_ops = this->queue_ops.load();
                return;
            }
            const auto last = std::chrono::steady_clock::time_point(
                std::chrono::steady_clock::duration(
                    this->progressed.load(std::memory_order_relaxed)
                )
            );
            const auto stall = this->stall();
            if (std::chrono::steady_clock::now() - last >= stall) {
                if (STALL_BACKLOG && this->stalled_ops.load() == 0) {
                    this->unpaced_ops = this->queue_ops.load();
                    this->stalled_ops = this->queue_ops.load();
                    this->stall_open = true;
                }
                return;
            }
            if (!counted) {
                counted = true;
                bench_waits.fetch_add(1, std::memory_order_relaxed);
            }
            this->paced_at.store(
                std::chrono::steady_clock::now().time_since_epoch().count(),
                std::memory_order_relaxed
            );
            auto until = last + stall;
            if (WAIT_CAP) until = std::min(until, began + stall);
            this->paced.wait_until(lock, until);
        }
    }

    /// @brief moves sent frames into spent while it holds at most MAX_SPENT_BYTES, and
    /// destroys the rest.
    void recycle() {
        if (this->sent.empty()) return;
        {
            std::lock_guard lock(this->mu);
            for (auto &entry: this->sent) {
                if (this->spent_bytes + entry.bytes > MAX_SPENT_BYTES) break;
                this->spent_bytes += entry.bytes;
                this->spent.push_back(std::move(entry));
            }
        }
        this->sent.clear();
    }

    /// @returns a cleared frame that went to the Core, or an empty frame when none is
    /// left.
    x::telem::Frame reuse() {
        if (this->reusable.empty()) {
            {
                std::lock_guard lock(this->mu);
                for (auto &entry: this->spent)
                    this->reusable.push_back(
                        std::move(std::get<x::telem::Frame>(entry.op))
                    );
                this->spent.clear();
                this->spent_bytes = 0;
            }
            for (const auto &fr: this->reusable)
                fr.clear();
        }
        if (this->reusable.empty()) return {};
        auto fr = std::move(this->reusable.back());
        this->reusable.pop_back();
        return fr;
    }

    /// @brief queues fr as write(x::telem::Frame &) does, but leaves fr empty once it
    /// takes it.
    x::errors::Error queue_frame(x::telem::Frame &fr) {
        const auto t_pace = std::chrono::steady_clock::now();
        this->wait_for_pace();
        bench_max(bench_max_pace, t_pace);
        const auto bytes = frame_bytes(fr);
        const auto fits = [&] {
            if (bytes > this->budget->size() &&
                this->queue_bytes.load(std::memory_order_relaxed) == 0)
                return this->budget->reserve(bytes, true);
            if (this->reachable) return this->budget->reserve_live(bytes);
            return this->budget->reserve(bytes);
        };
        bool reserved = fits();
        if (!reserved && this->reachable) {
            const auto need = bytes > this->budget->size() ? 0 : bytes;
            this->waited = true;
            const auto t_budget = std::chrono::steady_clock::now();
            this->budget->wait(need, [&] {
                reserved = fits();
                return reserved || !this->reachable || this->interrupted;
            });
            bench_max(bench_max_budget, t_budget);
            if (!reserved && this->interrupted && this->reachable)
                reserved = this->budget->reserve(bytes, true);
        }
        bool wake = false;
        size_t logged_drops = 0;
        {
            const auto t_lock = std::chrono::steady_clock::now();
            std::lock_guard lock(this->mu);
            bench_max(bench_max_lock, t_lock);
            if (this->err) {
                if (reserved) this->budget->release(bytes);
                return this->err;
            }
            if (reserved)
                wake = this->push_locked({.op = std::move(fr), .bytes = bytes});
            else {
                this->drops.full++;
                this->dropped_total = this->drops.total();
                if (++this->cap_drops % 1000 == 1) logged_drops = this->cap_drops;
            }
        }
        if (wake) this->cv.notify_one();
        if (logged_drops > 0)
            LOG(WARNING) << "[bypass.forwarder] " << this->config.subject.name
                         << " dropped " << logged_drops
                         << " frames: the Driver's queue for the Core is full";
        return x::errors::NIL;
    }

    void run() {
        x::thread::set_name("fwd:" + this->config.subject.name);
        x::defer::defer settle([this] {
            this->settle();
            this->report_closed();
            {
                std::lock_guard lock(this->mu);
                this->done = true;
            }
            this->done_cv.notify_all();
        });
        while (true) {
            this->report();
            auto canceler = std::exchange(this->open_canceler, nullptr);
            if (canceler == nullptr) canceler = std::make_shared<freighter::Canceler>();
            {
                std::lock_guard lock(this->mu);
                if (this->closing && this->expired()) canceler->cancel();
                this->opening = canceler;
            }
            auto [writer, open_err] = this->server->open_writer(this->config, canceler);
            {
                std::lock_guard lock(this->mu);
                this->opening = nullptr;
            }
            if (open_err) {
                if (this->wait(open_err)) continue;
                return;
            }
            {
                std::lock_guard lock(this->mu);
                this->current = writer.get();
                this->set_reachable(true);
            }
            this->settle();
            this->failures = 0;
            this->refusals.record(x::errors::NIL);
            x::errors::Error op_err;
            while (!op_err && this->take()) {
                op_err = this->send(*writer);
                this->unsent();
                this->recycle();
            }
            {
                std::lock_guard lock(this->mu);
                this->set_reachable(false);
            }
            const auto close_err = writer->close();
            {
                std::lock_guard lock(this->mu);
                this->current = nullptr;
            }
            const auto err = close_err ? close_err : op_err;
            if (!err) {
                this->drop_queue(&Drops::stopped);
                return;
            }
            if (!this->wait(err)) return;
        }
    }

public:
    Forwarder(
        std::shared_ptr<::driver::pipeline::WriterFactory> server,
        synnax::framer::WriterConfig config,
        const ForwarderConfig &cfg = {},
        std::shared_ptr<freighter::Canceler> open_canceler = nullptr
    ):
        server(std::move(server)),
        config(std::move(config)),
        budget(cfg.budget),
        drop_report_interval(cfg.drop_report_interval.chrono()),
        drain_timeout(cfg.drain_timeout.chrono()),
        warn(cfg.warn),
        lag_description(
            "More than " + format_size(this->budget->size() / 2) +
            " of frames from this Driver wait for the Core. Tasks wait when they "
            "fill the " +
            format_size(this->budget->size()) + " queue that all tasks share."
        ),
        backoff(cfg.breaker),
        subject_wait(cfg.subject_wait),
        open_canceler(std::move(open_canceler)) {
        this->thread = std::thread([this] { this->run(); });
    }

    Forwarder(const Forwarder &) = delete;
    Forwarder &operator=(const Forwarder &) = delete;

    ~Forwarder() { static_cast<void>(this->close()); }

    /// @brief waits for the first open of the Core writer.
    /// @returns the error that stopped the forwarder before its first open, or NIL once
    /// a writer opens or the first open fails with a transient error. It never waits
    /// through retries.
    x::errors::Error opened() {
        std::unique_lock lock(this->mu);
        this->settled_cv.wait(lock, [this] { return this->settled; });
        return this->err;
    }

    /// @brief queues fr for the Core. When it keeps fr, it gives fr the cleared vectors
    /// of a frame that went to the Core, if it has one, so the caller can refill them
    /// with no allocation. When the budget is full, it waits for space while a Core
    /// writer is open, and drops and counts fr while none is. interrupt() ends the
    /// wait, and fr then goes into the queue past the budget. A frame larger than the
    /// whole budget goes through when the queue of this forwarder is empty.
    /// @returns the Core error that stopped the forwarder, if any. fr is unchanged
    /// then.
    x::errors::Error write(x::telem::Frame &fr) {
        if (auto err = this->queue_frame(fr)) return err;
        if (fr.channels == nullptr) fr = this->reuse();
        return x::errors::NIL;
    }

    /// @brief ends a write that waits for space, and keeps later writes from waiting.
    /// Safe to call from any thread.
    void interrupt() {
        this->interrupted = true;
        this->budget->wake();
        { std::lock_guard lock(this->mu); }
        this->paced.notify_all();
    }

    /// @brief queues a copy of fr for the Core, as write(x::telem::Frame &) does. The
    /// copy shares the series buffers of fr.
    x::errors::Error write(const x::telem::Frame &fr) {
        auto copy = this->reuse();
        if (copy.channels == nullptr || copy.series == nullptr ||
            fr.channels == nullptr || fr.series == nullptr)
            copy = fr.shallow_copy();
        else {
            *copy.channels = *fr.channels;
            for (const auto &s: *fr.series)
                copy.series->push_back(s.shallow_copy());
        }
        return this->queue_frame(copy);
    }

    /// @brief queues fr for the Core, as write(x::telem::Frame &) does.
    x::errors::Error write(x::telem::Frame &&fr) {
        auto owned = std::move(fr);
        return this->queue_frame(owned);
    }

    /// @brief queues authorities for the Core, in order with the frames. It never drops
    /// them, but they count toward the budget.
    /// @returns the Core error that stopped the forwarder, if any.
    x::errors::Error set_authority(const ::driver::pipeline::Authorities &authorities) {
        Entry entry{.op = authorities, .bytes = authorities_bytes(authorities)};
        bool wake = false;
        {
            std::lock_guard lock(this->mu);
            if (this->err) return this->err;
            this->budget->reserve(entry.bytes, true);
            wake = this->push_locked(std::move(entry));
        }
        if (wake) this->cv.notify_one();
        return x::errors::NIL;
    }

    /// @brief sends what the queue holds while the Core is reachable, for at most
    /// ForwarderConfig::drain_timeout, then closes the Core writer. Drops and counts
    /// what is left, and all of the queue while it backs off from a transient error.
    /// @returns the Core error that stopped the forwarder, if any.
    x::errors::Error close() {
        {
            std::unique_lock lock(this->mu);
            if (!this->closing) {
                this->closing = true;
                const auto deadline = std::chrono::steady_clock::now() +
                                      this->drain_timeout;
                this->close_deadline.store(
                    std::chrono::duration_cast<std::chrono::nanoseconds>(
                        deadline.time_since_epoch()
                    )
                        .count(),
                    std::memory_order_relaxed
                );
            }
            this->cv.notify_one();
            if (!this->done_cv.wait_until(lock, this->deadline(), [this] {
                    return this->done;
                })) {
                if (this->current != nullptr) this->current->cancel();
                if (this->opening != nullptr) this->opening->cancel();
            }
        }
        if (this->thread.joinable()) this->thread.join();
        std::lock_guard lock(this->mu);
        return this->err;
    }

    /// @brief the frames dropped.
    [[nodiscard]] Drops dropped() {
        std::lock_guard lock(this->mu);
        return this->drops;
    }
};
}
