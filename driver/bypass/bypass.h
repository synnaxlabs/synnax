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
#include <optional>
#include <shared_mutex>
#include <unordered_map>
#include <unordered_set>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/framer/framer.h"
#include "x/cpp/telem/frame.h"

namespace driver::bypass {
/// @brief maximum number of frames buffered per subscription before the oldest frames
/// are dropped to make room for new ones.
constexpr size_t QUEUE_CAP = 2048;

/// @brief the first stretch of the bus. A stretch is the high 32 bits of an alignment.
/// The stretches below it belong to the Core: stored data has those below 2^31, and
/// data that is not stored has the rest.
constexpr std::uint32_t FIRST_STRETCH = 3U << 30;

/// @brief a local writer that publishes to the bus, and the time groups it opened
/// with.
struct Origin {
    /// @brief the id of the writer.
    std::uint64_t writer = 0;
    /// @brief the time groups of the writer, by position.
    std::vector<std::vector<synnax::channel::Key>> time_groups;
    /// @brief the position of the time group of each channel in time_groups.
    std::unordered_map<synnax::channel::Key, std::uint32_t> group_of;
    /// @brief the unit of each channel that the writer names one for, or null when it
    /// names none.
    std::shared_ptr<const synnax::framer::Units> units;

    explicit Origin(
        const std::uint64_t writer,
        std::vector<std::vector<synnax::channel::Key>> time_groups = {},
        synnax::framer::Units units = {}
    ):
        writer(writer), time_groups(std::move(time_groups)) {
        if (!units.empty())
            this->units = std::make_shared<const synnax::framer::Units>(
                std::move(units)
            );
        for (std::uint32_t g = 0; g < this->time_groups.size(); g++)
            for (const auto key: this->time_groups[g])
                this->group_of.emplace(key, g);
    }

    /// @brief sets the writer of frame and the time group of each of its series.
    void group(x::telem::Frame &frame) const {
        frame.writer = this->writer;
        frame.groups = std::make_unique<std::vector<std::uint32_t>>(
            frame.size(),
            x::telem::NO_GROUP
        );
        for (size_t i = 0; i < frame.size(); i++)
            if (const auto it = this->group_of.find(frame.channels->at(i));
                it != this->group_of.end())
                frame.groups->at(i) = it->second;
    }
};

/// @brief a frame that a subscription delivers.
struct Delivery {
    x::telem::Frame frame;
    /// @brief when the frame was published.
    std::chrono::steady_clock::time_point at;
    /// @brief the unit of each channel that the writer of the frame names one for, or
    /// null when it names none.
    std::shared_ptr<const synnax::framer::Units> units;
};

/// @brief a subscription to frames on a set of channel keys.
class Subscription {
    struct Keys {
        std::vector<synnax::channel::Key> list;
        std::unordered_set<synnax::channel::Key> set;

        explicit Keys(std::vector<synnax::channel::Key> list):
            list(std::move(list)), set(this->list.begin(), this->list.end()) {}
    };

    mutable std::mutex mu;
    std::condition_variable cv;
    std::deque<Delivery> queue;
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
        Delivery next;
        if (!this->try_pop(next)) return false;
        frame = std::move(next.frame);
        return true;
    }

    /// @brief non-blocking pop. Returns true if a frame was available.
    bool try_pop(Delivery &next) {
        std::lock_guard lock(this->mu);
        if (this->queue.empty()) return false;
        next = std::move(this->queue.front());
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

    /// @brief pushes the channels of frame that the subscription names, published at
    /// at, with the time of each group that keeps a channel and the units of its
    /// writer.
    /// @returns true if any channel matched (frame was delivered).
    bool filter_and_push(
        const x::telem::Frame &frame,
        const std::chrono::steady_clock::time_point at,
        const std::shared_ptr<const synnax::framer::Units> &units
    ) {
        const auto keys = this->current_keys();
        const bool all_match = holds_all(*keys, frame);
        auto out = all_match ? frame.shallow_copy()
                             : frame.keep([&keys](const synnax::channel::Key key) {
                                   return keys->set.contains(key);
                               });
        if (!all_match && out.empty()) return false;
        this->push(std::move(out), at, units);
        return true;
    }

    /// @brief pushes the series of frame whose channels the subscription holds, and
    /// takes frame to do so without a copy. The frame was published at at, by a writer
    /// with units.
    /// @returns true if the subscription holds any channel of frame.
    bool filter_and_push(
        x::telem::Frame &&frame,
        const std::chrono::steady_clock::time_point at,
        const std::shared_ptr<const synnax::framer::Units> &units
    ) {
        const auto keys = this->current_keys();
        const bool all_match = holds_all(*keys, frame);
        if (!all_match) {
            frame = std::move(frame).keep([&keys](const synnax::channel::Key key) {
                return keys->set.contains(key);
            });
            if (frame.empty()) return false;
        }
        this->push(std::move(frame), at, units);
        return true;
    }

    /// @brief queues a frame published at at, by a writer with units.
    void push(
        x::telem::Frame frame,
        const std::chrono::steady_clock::time_point at =
            std::chrono::steady_clock::now(),
        std::shared_ptr<const synnax::framer::Units> units = nullptr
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
        this->queue.push_back({std::move(frame), at, std::move(units)});
        this->cv.notify_one();
        if (this->on_push) this->on_push();
    }

private:
    std::shared_ptr<const Keys> current_keys() const {
        std::lock_guard lock(this->keys_mu);
        return this->keys;
    }

    /// @returns true if keys holds every channel of frame.
    static bool holds_all(const Keys &keys, const x::telem::Frame &frame) {
        for (const auto &[key, _]: frame)
            if (!keys.set.contains(key)) return false;
        return true;
    }
};

/// @brief process-wide frame router that delivers frames by channel key. Subscriptions
/// are tracked via weak_ptr so that destroying a subscription automatically expires its
/// route entries — no explicit unsubscribe required.
///
/// The Bus gives each frame one alignment, for all of its series and times. Its series
/// have clock 0, so a reader finds the time of a series by its time group. Each writer
/// that opens takes a stretch of its own, and its alignments only rise in it.
/// Alignments compare only inside one stretch, so no writer, on the bus or in the Core,
/// can make a sample of another one look old.
class Bus {
    mutable std::shared_mutex mu;
    std::vector<std::weak_ptr<Subscription>> subscribers;

    /// @brief guards writers.
    mutable std::shared_mutex stamps_mu;
    /// @brief the alignment of the next frame of each open writer, by id. It changes
    /// under a shared hold of stamps_mu.
    std::unordered_map<std::uint64_t, std::atomic<std::uint64_t>> writers;
    /// @brief the number of stretches that the bus gave.
    std::atomic<std::uint32_t> stretches{0};

public:
    /// @brief gives the writer with the id writer a stretch of its own.
    void open_writer(const std::uint64_t writer) {
        std::unique_lock lock(this->stamps_mu);
        this->writers.erase(writer);
        this->writers.try_emplace(writer, this->take_stretch());
    }

    /// @brief ends the stretch of the writer. Each later frame of the writer takes a
    /// new stretch.
    void close_writer(const std::uint64_t writer) {
        std::unique_lock lock(this->stamps_mu);
        this->writers.erase(writer);
    }

    /// @returns the number of open writers.
    [[nodiscard]] size_t open_writers() const {
        std::shared_lock lock(this->stamps_mu);
        return this->writers.size();
    }

    /// @brief publishes a frame of no writer to all subscribers with matching channel
    /// keys, in a stretch of its own.
    void publish(const x::telem::Frame &frame) {
        static const Origin none(0);
        this->publish(frame, none);
    }

    /// @brief publishes a frame of origin to all subscribers with matching channel
    /// keys. Each frame delivered holds the writer of origin and the time group of
    /// each series.
    /// @param written when the writer wrote the frame, or null for now. A reader ages
    /// the frame from it.
    void publish(
        const x::telem::Frame &frame,
        const Origin &origin,
        const std::optional<std::chrono::steady_clock::time_point> written =
            std::nullopt
    ) {
        x::telem::Frame stamped;
        // The last subscription takes the stamped frame, so a frame is copied once for
        // each subscription and not once more.
        std::shared_ptr<Subscription> held;
        bool aligned = false;
        bool has_expired = false;
        std::chrono::steady_clock::time_point at;
        const auto routed = [&frame](const bool pushed) {
            if (pushed)
                VLOG(1) << "[bus] routing frame with " << frame.size()
                        << " channels to subscription";
        };
        {
            std::shared_lock lock(this->mu);
            for (auto &weak_sub: this->subscribers) {
                auto sub = weak_sub.lock();
                if (!sub) {
                    has_expired = true;
                    continue;
                }
                if (!aligned) {
                    stamped = this->stamp(frame, origin);
                    at = written.has_value() ? *written
                                             : std::chrono::steady_clock::now();
                    aligned = true;
                }
                if (held != nullptr)
                    routed(held->filter_and_push(stamped, at, origin.units));
                held = std::move(sub);
            }
            if (held != nullptr)
                routed(held->filter_and_push(std::move(stamped), at, origin.units));
        }
        if (has_expired) this->sweep_expired();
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
    /// @returns the first alignment of a new stretch. The stretches start over after
    /// 2^30 of them.
    std::uint64_t take_stretch() {
        const auto n = this->stretches.fetch_add(1, std::memory_order_relaxed);
        return x::telem::Alignment(FIRST_STRETCH | (n & ~FIRST_STRETCH), 0).uint64();
    }

    /// @returns the alignment of the next frame of writer, whose longest series has
    /// samples samples. A frame that does not fit in the stretch starts a new one.
    std::uint64_t
    take_alignment(std::atomic<std::uint64_t> &writer, const std::uint64_t samples) {
        constexpr auto size = std::uint64_t{1} << 32;
        auto next = writer.load(std::memory_order_relaxed);
        while (true) {
            const auto fits = (next % size) + samples <= size - 1;
            const auto start = fits ? next : this->take_stretch();
            if (writer.compare_exchange_weak(
                    next,
                    start + samples,
                    std::memory_order_relaxed
                ))
                return start;
        }
    }

    /// @returns a shallow copy of frame that holds the writer of origin, the time
    /// group of each series, and one alignment with clock 0 for all series and times.
    x::telem::Frame stamp(const x::telem::Frame &frame, const Origin &origin) {
        auto out = frame.shallow_copy();
        // The writer groups a frame with times before it routes it, and each filter
        // keeps the groups in step with the channels.
        if (origin.time_groups.empty())
            out.writer = origin.writer;
        else if (out.groups == nullptr || out.writer != origin.writer)
            origin.group(out);
        std::uint64_t samples = 1;
        for (const auto &s: *out.series)
            samples = std::max<std::uint64_t>(samples, s.size());
        if (out.times != nullptr)
            for (const auto &t: *out.times)
                samples = std::max<std::uint64_t>(samples, t.series.size());
        std::uint64_t start = 0;
        {
            std::shared_lock lock(this->stamps_mu);
            const auto open = this->writers.find(origin.writer);
            start = open == this->writers.end()
                      ? this->take_stretch()
                      : this->take_alignment(open->second, samples);
        }
        const auto align = [start](x::telem::Series &series) {
            series.alignment = x::telem::Alignment(start);
            series.clock = 0;
        };
        for (auto &s: *out.series)
            align(s);
        if (origin.units != nullptr)
            for (size_t i = 0; i < out.size(); i++)
                if (const auto it = origin.units->find(out.channels->at(i));
                    it != origin.units->end())
                    out.series->at(i).unit_key = it->second.key;
        if (out.times != nullptr)
            for (auto &t: *out.times)
                align(t.series);
        return out;
    }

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
