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

namespace driver::bypass::pipeline {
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
    /// @brief called from the forwarder thread once the Core writer opens with the
    /// newest authorities: at the open, or once it sends the authority changes queued
    /// before the open.
    std::function<void()> on_open;
    /// @brief called from the forwarder thread each time a Core writer fails to open,
    /// and each time an open one closes, fails, or loses its stream.
    std::function<void()> on_close;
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
    /// @brief the least time the Core takes no op before writes stop waiting for it,
    /// once it has sent an op. The bound is longer for a Core slower than an eighth of
    /// it per op.
    x::telem::TimeSpan stall_floor = 2 * x::telem::MILLISECOND;
    /// @brief how long a task shows that it lags after a write waits for the queue to
    /// drain.
    x::telem::TimeSpan paced_lag = x::telem::SECOND;
    /// @brief true when a write does not wait for the Core to take the ops before it.
    /// Benchmarks set it to time a write without the round trip to the forwarder
    /// thread.
    bool unpaced = false;
    /// @brief the clock that times each op the Core takes, the stall bound, and the
    /// waits of paced writes.
    std::function<std::chrono::steady_clock::time_point()>
        clock = std::chrono::steady_clock::now;
};

/// @brief delivers a task's frames and authority changes to the Core in order, on its
/// own thread. While the Core writer is open, a task waits on the Core as it would on
/// a direct Core writer: when the queue is full, and while the Core has paced ops to
/// send. It waits for paced ops at most stall(), and not at all on a Core that takes
/// no op for stall(). It opens and reopens the Core writer after a transient Core
/// error, also when the stream of an idle writer fails, and for up to
/// ForwarderConfig::subject_wait while the Core refuses it for its control subject. Any
/// other Core error stops it, drops and counts what it holds, and its next write
/// returns that error. All methods are safe to call from one task thread.
class Forwarder {
    using Op = std::variant<x::telem::Frame, ::driver::pipeline::Authorities>;

    /// @brief the most bytes of sent frames that wait for the task thread to reuse.
    static constexpr size_t MAX_SPENT_BYTES = size_t{512} * 1024;
    /// @brief how long the forwarder thread polls for an op before it sleeps. It polls
    /// only while ops come closer together than this.
    static constexpr std::chrono::nanoseconds SPIN = std::chrono::microseconds(50);
    /// @brief what stall() returns before the Core sends its first op, which can take
    /// much longer than the ops after it.
    static constexpr std::chrono::nanoseconds FIRST_STALL = std::chrono::milliseconds(
        50
    );
    /// @brief how many times the average op cost stall() returns, when that is more
    /// than stall_floor.
    static constexpr int64_t STALL_COSTS = 8;
    /// @brief how many ops in a row must take stall() or longer before the Core
    /// counts as slower, not stalled.
    static constexpr int64_t SLOW_RUN = 3;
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
    const std::function<void()> on_open;
    const std::function<void()> on_close;
    const x::breaker::Config backoff;
    const x::telem::TimeSpan subject_wait;
    const std::chrono::nanoseconds stall_floor;
    const std::chrono::nanoseconds paced_lag;
    const bool unpaced;
    const std::function<std::chrono::steady_clock::time_point()> clock;

    // Only the forwarder thread touches these.
    size_t failures = 0;
    ::driver::pipeline::SubjectRefusals refusals;
    bool lagging = false;
    std::string shown_message;
    std::string shown_description;
    std::chrono::steady_clock::time_point drops_shown_at;

    /// @brief the entries that the forwarder thread took from the queue and sends.
    std::deque<Entry> batch;
    /// @brief the frames of batch that went to the Core, which take() moves to spent.
    std::vector<Entry> sent;
    /// @brief cleared frames that went to the Core, which writes reuse. Only the task
    /// thread touches it.
    std::vector<x::telem::Frame> reusable;

    std::mutex mu;
    std::condition_variable cv;
    std::deque<Entry> queue;
    /// @brief frames that went to the Core, which the task thread reuses. The task
    /// thread then allocates and frees its frames, and it alone counts the references
    /// to the series buffers it shares with its caller.
    std::vector<Entry> spent;
    /// @brief the bytes that spent holds, at most MAX_SPENT_BYTES.
    size_t spent_bytes = 0;
    /// @brief true while spent holds frames, so a write skips mu when it holds none.
    std::atomic<bool> has_spent = false;
    /// @brief the bytes that queue and batch hold, which budget also counts. Changed
    /// only under mu, except that the forwarder thread subtracts each op it sends.
    std::atomic<size_t> queue_bytes = 0;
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
    /// @brief true while a write waits for the queue to drain.
    std::atomic<bool> pacing = false;
    /// @brief the steady clock time at which a write last waited for the queue to
    /// drain, in nanoseconds.
    std::atomic<int64_t> paced_at{std::numeric_limits<int64_t>::min() / 2};
    /// @brief signals a write that waits for the queue to drain. Used with mu.
    std::condition_variable paced;
    /// @brief the steady clock time of the last op the Core took, in nanoseconds.
    std::atomic<int64_t> progressed{0};
    /// @brief the average time the Core takes to send one op, in nanoseconds.
    std::atomic<int64_t> op_cost{0};
    /// @brief true until the forwarder thread sends the first op of a Core writer,
    /// which does not count toward op_cost. Only the forwarder thread touches it.
    bool first_op = true;
    /// @brief the ops in a row that took stall() or longer. Only the forwarder thread
    /// touches it.
    int64_t slow_ops = 0;
    /// @brief how many ops op_cost averages over, about, so one slow op moves it
    /// little.
    static constexpr int64_t COST_WEIGHT = 64;
    /// @brief the time between the last two ops that entered the queue, in nanoseconds.
    std::atomic<int64_t> gap{std::numeric_limits<int64_t>::max()};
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
    /// @brief set once the stream of the open Core writer ends.
    bool lost = false;
    /// @brief set by retry() to end a backoff early.
    bool retrying = false;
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
        if (!this->reachable || this->backlog_ops.load(std::memory_order_relaxed) > 0)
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
        // A pace lags only while the queue holds ops or a write waits, so it clears
        // once the queue empties.
        const auto paced = (queued > 0 ||
                            this->pacing.load(std::memory_order_relaxed)) &&
                           this->clock().time_since_epoch().count() -
                                   this->paced_at.load(std::memory_order_relaxed) <
                               this->paced_lag.count();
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
    /// Returns false once the Core writer's stream ends, once closing leaves no op, or
    /// once the drain timeout passes.
    bool take() {
        if (this->gap.load(std::memory_order_relaxed) < SPIN.count()) {
            const auto until = std::chrono::steady_clock::now() + SPIN;
            while (this->queue_bytes.load(std::memory_order_relaxed) == 0 &&
                   std::chrono::steady_clock::now() < until)
                std::this_thread::yield();
        }
        bool taken = false;
        {
            std::unique_lock lock(this->mu);
            for (auto &entry: this->sent) {
                if (this->spent_bytes + entry.bytes > MAX_SPENT_BYTES) break;
                this->spent_bytes += entry.bytes;
                this->spent.push_back(std::move(entry));
            }
            if (!this->spent.empty())
                this->has_spent.store(true, std::memory_order_relaxed);
            if (this->queue.empty() && !this->closing && !this->lost) {
                if (this->pacing) this->paced.notify_all();
                this->idle = true;
                this->cv.wait(lock, [this] {
                    return this->closing || this->lost || !this->queue.empty();
                });
                this->idle = false;
            }
            if (!this->lost && !this->queue.empty() && !this->expired()) {
                this->batch.swap(this->queue);
                taken = true;
            }
        }
        this->sent.clear();
        return taken;
    }

    /// @returns the authority changes in the queue.
    size_t queued_authorities() {
        std::lock_guard lock(this->mu);
        return static_cast<size_t>(
            std::ranges::count_if(this->queue, [](const Entry &entry) {
                return std::holds_alternative<::driver::pipeline::Authorities>(
                    entry.op
                );
            })
        );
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
    /// bytes in the budget and wakes a write that waits. Once a Core writer opens, the
    /// stall clock starts from the open. Requires mu.
    void set_reachable(const bool value) {
        this->reachable = value;
        if (value) {
            this->progressed.store(
                this->clock().time_since_epoch().count(),
                std::memory_order_relaxed
            );
            return;
        }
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
        this->budget->unstrand(this->backlog_bytes.exchange(0));
        this->budget->release(bytes);
    }

    /// @brief waits out the backoff after a transient Core error, or until retry(), and
    /// reports the queue while it waits. Returns false once close() begins, so a stop
    /// never waits it out.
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
                this->cv.wait_until(lock, wake, [this] {
                    return this->closing || this->retrying;
                });
                if (this->closing) return false;
                if (this->retrying) {
                    this->retrying = false;
                    return true;
                }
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
    /// Reports the open once it sends the last of the stale authority changes.
    x::errors::Error send(::driver::pipeline::Writer &writer, size_t &stale) {
        while (!this->batch.empty() && !this->expired()) {
            const auto &op = this->batch.front().op;
            const auto start = this->clock();
            const auto err = this->apply(writer, op);
            if (err) return err;
            const auto end = this->clock();
            this->progressed.store(
                end.time_since_epoch().count(),
                std::memory_order_relaxed
            );
            const auto cost = this->op_cost.load(std::memory_order_relaxed);
            const auto took = (end - start).count();
            // A stalled op stays out of the average, so the stall bound does not grow
            // with each stall. A run of SLOW_RUN stalled ops is a slower Core, and the
            // last of them replaces the average.
            const bool slow = cost != 0 && took >= this->stall().count();
            this->slow_ops = slow ? this->slow_ops + 1 : 0;
            if (this->first_op)
                this->first_op = false;
            else if (!slow)
                this->op_cost.store(
                    cost == 0 ? took : cost + (took - cost) / COST_WEIGHT,
                    std::memory_order_relaxed
                );
            else if (this->slow_ops >= SLOW_RUN)
                this->op_cost.store(took, std::memory_order_relaxed);
            if (stale > 0 &&
                std::holds_alternative<::driver::pipeline::Authorities>(op)) {
                stale--;
                if (stale == 0 && this->on_open) this->on_open();
            }
            auto &entry = this->batch.front();
            this->queue_bytes.fetch_sub(entry.bytes, std::memory_order_relaxed);
            this->queue_ops.fetch_sub(1, std::memory_order_relaxed);
            if (this->unpaced_ops.load(std::memory_order_relaxed) > 0)
                this->unpaced_ops.fetch_sub(1, std::memory_order_relaxed);
            if (this->backlog_ops.load(std::memory_order_relaxed) > 0) {
                this->backlog_ops.fetch_sub(1, std::memory_order_relaxed);
                this->backlog_bytes.fetch_sub(entry.bytes, std::memory_order_relaxed);
                this->budget->unstrand(entry.bytes);
            }
            if (this->pacing.load(std::memory_order_relaxed) && !this->late()) {
                { std::lock_guard lock(this->mu); }
                this->paced.notify_all();
            }
            this->budget->release(entry.bytes);
            if (std::holds_alternative<x::telem::Frame>(entry.op))
                this->sent.push_back(std::move(entry));
            this->batch.pop_front();
            this->report();
        }
        return x::errors::NIL;
    }

    /// @brief returns how long the Core takes no op, or a write waits, before the
    /// Core counts as stalled.
    [[nodiscard]] std::chrono::nanoseconds stall() const {
        const auto cost = this->op_cost.load(std::memory_order_relaxed);
        if (cost == 0) return std::max(FIRST_STALL, this->stall_floor);
        return std::max(
            this->stall_floor,
            std::chrono::nanoseconds(STALL_COSTS * cost)
        );
    }

    /// @brief returns true when the Core has taken no op for stall().
    [[nodiscard]] bool stalled() const {
        return this->clock().time_since_epoch().count() -
                   this->progressed.load(std::memory_order_relaxed) >=
               this->stall().count();
    }

    /// @brief returns true when the queue holds ops past its unpaced ops.
    [[nodiscard]] bool late() const {
        return this->queue_ops.load(std::memory_order_relaxed) >
               this->unpaced_ops.load(std::memory_order_relaxed);
    }

    /// @brief waits while the queue is late, as a write to a direct Core writer waits
    /// for the Core. It polls for SPIN before it sleeps. It does not wait once the Core
    /// takes no op for stall(), loses the writer, or interrupt() runs. After stall() in
    /// all, it stops waiting and unpaces the queue, so no later write waits on it.
    void wait_for_pace() {
        if (this->unpaced || !this->late() || this->stalled()) return;
        const auto began = this->clock();
        const auto spun = std::chrono::steady_clock::now();
        while (this->late() && std::chrono::steady_clock::now() - spun < SPIN)
            std::this_thread::yield();
        if (!this->late()) return;
        std::unique_lock lock(this->mu);
        this->pacing = true;
        x::defer::defer done([this] { this->pacing = false; });
        while (this->late() && this->reachable && !this->interrupted &&
               !this->closing && !this->err) {
            const auto now = this->clock();
            const auto stall = this->stall();
            if (now - began >= stall) {
                this->unpaced_ops = this->queue_ops.load();
                return;
            }
            const auto last = std::chrono::steady_clock::time_point(
                std::chrono::steady_clock::duration(
                    this->progressed.load(std::memory_order_relaxed)
                )
            );
            if (now - last >= stall) return;
            this->paced_at.store(
                now.time_since_epoch().count(),
                std::memory_order_relaxed
            );
            this->paced.wait_for(lock, std::min(last, began) + stall - now);
        }
    }

    /// @returns a cleared frame that went to the Core, or an empty frame when none is
    /// left.
    x::telem::Frame reuse() {
        if (this->reusable.empty()) {
            if (!this->has_spent.load(std::memory_order_relaxed)) return {};
            {
                std::lock_guard lock(this->mu);
                for (auto &entry: this->spent)
                    this->reusable.push_back(
                        std::move(std::get<x::telem::Frame>(entry.op))
                    );
                this->spent.clear();
                this->spent_bytes = 0;
                this->has_spent.store(false, std::memory_order_relaxed);
            }
        }
        if (this->reusable.empty()) return {};
        auto fr = std::move(this->reusable.back());
        this->reusable.pop_back();
        fr.clear();
        return fr;
    }

    /// @brief queues fr as write(x::telem::Frame &) does, but leaves fr empty once it
    /// takes it.
    x::errors::Error queue_frame(x::telem::Frame &fr) {
        this->wait_for_pace();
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
            this->budget->wait(need, [&] {
                reserved = fits();
                return reserved || !this->reachable || this->interrupted;
            });
            if (!reserved && this->interrupted && this->reachable)
                reserved = this->budget->reserve(bytes, true);
        }
        bool wake = false;
        size_t logged_drops = 0;
        {
            std::lock_guard lock(this->mu);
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
                if (this->on_close) this->on_close();
                if (this->wait(open_err)) continue;
                return;
            }
            {
                std::lock_guard lock(this->mu);
                this->current = writer.get();
                this->retrying = false;
                this->set_reachable(true);
            }
            // The writer opens with the authorities sent so far, so it is current only
            // once it sends the changes queued before the open.
            size_t stale = this->queued_authorities();
            if (stale == 0 && this->on_open) this->on_open();
            this->first_op = true;
            this->slow_ops = 0;
            this->settle();
            this->failures = 0;
            this->refusals.record(x::errors::NIL);
            std::thread watcher([this, w = writer.get()] {
                if (!w->wait()) return;
                {
                    std::lock_guard lock(this->mu);
                    this->lost = true;
                }
                this->cv.notify_one();
            });
            x::errors::Error op_err;
            while (!op_err && this->take()) {
                op_err = this->send(*writer, stale);
                this->unsent();
            }
            bool lost = false;
            {
                std::lock_guard lock(this->mu);
                lost = this->lost;
                this->set_reachable(false);
            }
            const auto close_err = writer->close();
            {
                std::lock_guard lock(this->mu);
                this->current = nullptr;
            }
            watcher.join();
            if (this->on_close) this->on_close();
            {
                std::lock_guard lock(this->mu);
                this->lost = false;
            }
            auto err = close_err ? close_err : op_err;
            // The Core ends a writer's stream with an error unless the writer closes.
            if (!err && lost) err = synnax::framer::WRITER_CLOSED;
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
        on_open(cfg.on_open),
        on_close(cfg.on_close),
        backoff(cfg.breaker),
        subject_wait(cfg.subject_wait),
        stall_floor(cfg.stall_floor.chrono()),
        paced_lag(cfg.paced_lag.chrono()),
        unpaced(cfg.unpaced),
        clock(cfg.clock),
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

    /// @brief ends the current backoff from a transient Core error, or the next one, so
    /// the forwarder opens the Core writer again at once. Does nothing while a Core
    /// writer is open.
    /// @returns false when the forwarder stopped, so it will not open again.
    bool retry() {
        {
            std::lock_guard lock(this->mu);
            if (this->err || this->done) return false;
            if (this->current != nullptr) return true;
            this->retrying = true;
        }
        this->cv.notify_one();
        return true;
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
