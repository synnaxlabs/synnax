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
#include <cstdint>
#include <deque>
#include <functional>
#include <memory>
#include <mutex>
#include <shared_mutex>
#include <unordered_map>
#include <unordered_set>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/channel/types.gen.h"
#include "x/cpp/telem/frame.h"

#include "driver/bypass/clocks.h"

namespace driver::bypass {
/// @brief maximum number of frames buffered per subscription before the oldest frames
/// are dropped to make room for new ones.
constexpr size_t QUEUE_CAP = 2048;

/// @brief a subscription to frames on a set of channel keys.
class Subscription {
    struct Keys {
        std::vector<synnax::channel::Key> list;
        std::unordered_set<synnax::channel::Key> set;

        explicit Keys(std::vector<synnax::channel::Key> list):
            list(std::move(list)), set(this->list.begin(), this->list.end()) {}
    };

    /// @brief a queued frame and when it was published.
    struct Entry {
        x::telem::Frame frame;
        std::chrono::steady_clock::time_point at;
    };

    mutable std::mutex mu;
    std::condition_variable cv;
    std::deque<Entry> queue;
    /// Guards only the keys pointer, so a publisher never waits on the queue to filter.
    mutable std::mutex keys_mu;
    std::shared_ptr<const Keys> keys;
    std::atomic<bool> closed{false};
    std::function<void()> on_push;
    size_t cap;

public:
    explicit Subscription(
        std::vector<synnax::channel::Key> keys,
        size_t cap = QUEUE_CAP
    ):
        keys(std::make_shared<const Keys>(std::move(keys))), cap(cap) {}

    Subscription(const Subscription &) = delete;
    Subscription &operator=(const Subscription &) = delete;

    /// @brief non-blocking pop. Returns true if a frame was available.
    bool try_pop(x::telem::Frame &frame) {
        std::chrono::steady_clock::time_point at;
        return this->try_pop(frame, at);
    }

    /// @brief non-blocking pop that also sets at to when the frame was published.
    bool try_pop(x::telem::Frame &frame, std::chrono::steady_clock::time_point &at) {
        std::lock_guard lock(this->mu);
        if (this->queue.empty()) return false;
        frame = std::move(this->queue.front().frame);
        at = this->queue.front().at;
        this->queue.pop_front();
        return true;
    }

    /// @brief blocking pop. Returns false if closed with no remaining frames.
    bool pop(x::telem::Frame &frame) {
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [this] {
            return !this->queue.empty() || this->closed.load();
        });
        if (this->queue.empty()) return false;
        frame = std::move(this->queue.front().frame);
        this->queue.pop_front();
        return true;
    }

    void close() {
        {
            std::lock_guard lock(this->mu);
            this->closed.store(true);
        }
        this->cv.notify_all();
    }

    std::vector<synnax::channel::Key> subscribed_keys() const {
        return this->current_keys()->list;
    }

    /// @brief replaces the channels of the subscription. A frame published after the
    /// call is filtered by the new channels, with no gap for a channel in both sets.
    void set_keys(std::vector<synnax::channel::Key> keys) {
        auto next = std::make_shared<const Keys>(std::move(keys));
        std::lock_guard lock(this->keys_mu);
        this->keys = std::move(next);
    }

    /// @brief returns true if the queue has no pending frames.
    bool empty() const {
        std::lock_guard lock(this->mu);
        return this->queue.empty();
    }

    void set_on_push(std::function<void()> fn) {
        std::lock_guard lock(this->mu);
        this->on_push = std::move(fn);
    }

    /// @brief filters, applies alignment and clock, and pushes a frame published at at.
    /// Returns true if any channel matched (frame was delivered).
    bool filter_and_push(
        const x::telem::Frame &frame,
        const std::vector<x::telem::Alignment> &alignments,
        const std::vector<std::uint32_t> &clocks,
        const std::chrono::steady_clock::time_point at
    ) {
        const auto keys = this->current_keys();
        bool all_match = true;
        for (const auto &[key, _]: frame) {
            if (!keys->set.contains(key)) {
                all_match = false;
                break;
            }
        }
        if (all_match) {
            auto copy = frame.shallow_copy();
            for (size_t i = 0; i < copy.size(); i++) {
                copy.series->at(i).alignment = alignments[i];
                copy.series->at(i).clock = clocks[i];
            }
            this->push(std::move(copy), at);
            return true;
        }
        x::telem::Frame filtered;
        bool any_match = false;
        for (size_t i = 0; i < frame.size(); i++) {
            auto key = frame.channels->at(i);
            if (keys->set.contains(key)) {
                auto s = frame.series->at(i).shallow_copy();
                s.alignment = alignments[i];
                s.clock = clocks[i];
                filtered.emplace(key, std::move(s));
                any_match = true;
            }
        }
        if (!any_match) return false;
        this->push(std::move(filtered), at);
        return true;
    }

    /// @brief queues a frame published at at.
    void push(
        x::telem::Frame frame,
        const std::chrono::steady_clock::time_point at =
            std::chrono::steady_clock::now()
    ) {
        std::lock_guard lock(this->mu);
        while (this->queue.size() >= this->cap) {
            const auto &oldest = this->queue.front().frame;
            LOG_FIRST_N(WARNING, 10)
                << "[bus] subscription to " << this->current_keys()->list.size()
                << " channels is full at " << this->cap
                << " frames: dropped oldest frame with " << oldest.size()
                << " channels, first channel "
                << (oldest.empty() ? 0 : oldest.channels->front());
            this->queue.pop_front();
        }
        this->queue.push_back({std::move(frame), at});
        this->cv.notify_one();
        if (this->on_push) this->on_push();
    }

private:
    std::shared_ptr<const Keys> current_keys() const {
        std::lock_guard lock(this->keys_mu);
        return this->keys;
    }
};

/// @brief process-wide frame router that delivers frames by channel key. Subscriptions
/// are tracked via weak_ptr so that destroying a subscription automatically expires its
/// route entries — no explicit unsubscribe required.
///
/// The Bus assigns monotonically increasing alignment to each series before delivery,
/// fulfilling the role that Cesium plays on the server path, and the clock of each
/// series' channel, the role of the Core's writer. Channels must be registered via
/// register_channels before publishing. Registration locks; the publish hot path uses
/// only atomic fetch_add. A bus with clocks keeps the clock of each registered channel
/// on the disk, so restore_clocks can give it while the Core is unreachable. When
/// externally-aligned frames (e.g. from Cesium) are observed, callers must invoke
/// advance_alignments to keep the counters ahead of externally-assigned values.
class Bus {
    mutable std::shared_mutex mu;
    std::vector<std::weak_ptr<Subscription>> subscribers;

    /// @brief the next alignment and the clock that the bus gives a channel's series.
    struct Stamp {
        std::atomic<std::uint64_t> alignment{0};
        std::uint32_t clock = 0;
    };

    mutable std::shared_mutex stamps_mu;
    std::unordered_map<synnax::channel::Key, std::unique_ptr<Stamp>> stamps;
    std::shared_ptr<Clocks> clocks;

public:
    /// @param clocks keeps the clocks of the channels across restarts. Null keeps
    /// them only in memory.
    explicit Bus(std::shared_ptr<Clocks> clocks = nullptr): clocks(std::move(clocks)) {}

    /// @brief registers channels before their frames publish: an alignment counter for
    /// each, and the clock that the bus gives each of its series, which is the index of
    /// the channel, or zero for a channel with no index.
    void register_channels(const std::vector<synnax::channel::Channel> &channels) {
        {
            std::unique_lock lock(this->stamps_mu);
            for (const auto &ch: channels) {
                auto &stamp = this->stamps[ch.key];
                if (stamp == nullptr) stamp = std::make_unique<Stamp>();
                stamp->clock = clock_of(ch);
            }
        }
        if (this->clocks == nullptr) return;
        if (const auto err = this->clocks->set(channels))
            LOG(WARNING) << "[bus] failed to save the clocks of " << channels.size()
                         << " channels: " << err;
    }

    /// @brief gives each of keys the clock that the clocks of the bus kept for it.
    /// A key with no kept clock keeps the clock it has.
    void restore_clocks(const std::vector<synnax::channel::Key> &keys) {
        if (this->clocks == nullptr) return;
        const auto known = this->clocks->get(keys);
        if (known.empty()) return;
        std::unique_lock lock(this->stamps_mu);
        for (const auto &[key, clock]: known) {
            auto &stamp = this->stamps[key];
            if (stamp == nullptr) stamp = std::make_unique<Stamp>();
            stamp->clock = clock;
        }
    }

    /// @brief registers an alignment counter for each key that has none, with clock
    /// zero until register_channels gives its clock.
    void register_keys(const std::vector<synnax::channel::Key> &keys) {
        std::unique_lock lock(this->stamps_mu);
        for (const auto key: keys) {
            auto &stamp = this->stamps[key];
            if (stamp == nullptr) stamp = std::make_unique<Stamp>();
        }
    }

    /// @brief publishes a frame to all subscribers with matching channel keys.
    /// Alignment is computed lazily (only if a subscriber matches) and applied during
    /// the per-subscriber copy that filter_and_push already performs.
    void publish(const x::telem::Frame &frame) {
        thread_local std::vector<x::telem::Alignment> alignments;
        thread_local std::vector<std::uint32_t> clocks;
        bool aligned = false;
        bool has_expired = false;
        std::chrono::steady_clock::time_point at;
        {
            std::shared_lock lock(this->mu);
            for (auto &weak_sub: this->subscribers) {
                auto sub = weak_sub.lock();
                if (!sub) {
                    has_expired = true;
                    continue;
                }
                if (!aligned) {
                    std::shared_lock stamps_lock(this->stamps_mu);
                    alignments.resize(frame.size());
                    clocks.resize(frame.size());
                    for (size_t i = 0; i < frame.size(); i++) {
                        const auto it = this->stamps.find(frame.channels->at(i));
                        if (it == this->stamps.end()) {
                            alignments[i] = x::telem::Alignment(0);
                            clocks[i] = 0;
                            continue;
                        }
                        auto &stamp = *it->second;
                        const auto samples = frame.series->at(i).size();
                        alignments[i] = x::telem::Alignment(stamp.alignment.fetch_add(
                            samples > 0 ? samples : 1,
                            std::memory_order_relaxed
                        ));
                        clocks[i] = stamp.clock;
                    }
                    at = std::chrono::steady_clock::now();
                    aligned = true;
                }
                if (sub->filter_and_push(frame, alignments, clocks, at)) {
                    VLOG(1) << "[bus] routing frame with " << frame.size()
                            << " channels to subscription";
                }
            }
        }
        if (has_expired) this->sweep_expired();
    }

    /// @brief advances alignment counters so they are at least as high as
    /// the alignments carried by the given frame. This ensures that
    /// subsequent bus-assigned alignments will be monotonically past any
    /// externally-assigned (e.g. Cesium) alignments observed by the caller.
    void advance_alignments(const x::telem::Frame &frame) {
        std::shared_lock lock(this->stamps_mu);
        for (size_t i = 0; i < frame.size(); i++) {
            const auto it = this->stamps.find(frame.channels->at(i));
            if (it == this->stamps.end()) continue;
            auto &counter = it->second->alignment;
            const auto &s = frame.series->at(i);
            const auto target = s.alignment.uint64() + (!s.empty() ? s.size() : 1);
            auto current = counter.load(std::memory_order_relaxed);
            while (current < target) {
                if (counter.compare_exchange_weak(
                        current,
                        target,
                        std::memory_order_relaxed
                    ))
                    break;
            }
        }
    }

    /// @brief creates a subscription for the given channel keys.
    std::shared_ptr<Subscription>
    subscribe(const std::vector<synnax::channel::Key> &keys) {
        auto sub = std::make_shared<Subscription>(keys);
        std::unique_lock lock(this->mu);
        this->subscribers.push_back(sub);
        VLOG(1) << "[bus] new subscription for " << keys.size() << " channels";
        return sub;
    }

    /// @brief eagerly removes a subscription from the routing table.
    void unsubscribe(const Subscription &sub) {
        std::unique_lock lock(this->mu);
        std::erase_if(this->subscribers, [&sub](const std::weak_ptr<Subscription> &w) {
            auto locked = w.lock();
            return !locked || locked.get() == &sub;
        });
    }

private:
    void sweep_expired() {
        std::unique_lock lock(this->mu);
        this->subscribers.erase(
            std::ranges::remove_if(
                this->subscribers,
                [](const std::weak_ptr<Subscription> &w) { return w.expired(); }
            ).begin(),
            this->subscribers.end()
        );
    }
};
}
