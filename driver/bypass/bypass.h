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
#include <numeric>
#include <optional>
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

/// @brief the first stretch of the bus. A stretch is the high 32 bits of an alignment.
/// The stretches below it belong to the Core: stored data has those below 2^31, and
/// data that is not stored has the rest.
constexpr std::uint32_t FIRST_STRETCH = 3U << 30;

/// @brief the time groups of a writer, merged where they share an index channel.
struct MergedGroups {
    /// @brief the merged group of each time group, by the position of the time group.
    std::vector<std::uint32_t> of;
    /// @brief the index channels of each merged group, empty for a group with none.
    std::vector<std::vector<synnax::channel::Key>> indexes;
};

/// @brief merges the time groups that share an index channel. Merges chain: a group
/// that shares one index with a second group and another index with a third joins
/// both.
/// @param groups the time groups of a writer.
/// @param index_of returns the index channel of a key, or zero when the channel has
/// no index or the bus does not know it yet.
template<typename IndexOf>
[[nodiscard]] MergedGroups merge_groups(
    const std::vector<std::vector<synnax::channel::Key>> &groups,
    const IndexOf &index_of
) {
    const auto n = static_cast<std::uint32_t>(groups.size());
    std::vector<std::uint32_t> root(n);
    std::ranges::iota(root, std::uint32_t{0});
    const auto find = [&root](std::uint32_t g) {
        while (root[g] != g) {
            root[g] = root[root[g]];
            g = root[g];
        }
        return g;
    };
    std::unordered_map<synnax::channel::Key, std::uint32_t> first_group;
    for (std::uint32_t g = 0; g < n; g++)
        for (const auto key: groups[g]) {
            const synnax::channel::Key index = index_of(key);
            if (index == 0) continue;
            const auto [it, added] = first_group.try_emplace(index, g);
            if (added) continue;
            const auto a = find(g);
            const auto b = find(it->second);
            if (a != b) root[std::max(a, b)] = std::min(a, b);
        }
    MergedGroups merged;
    merged.of.resize(n);
    std::vector<std::uint32_t> id(n, x::telem::NO_GROUP);
    for (std::uint32_t g = 0; g < n; g++) {
        const auto r = find(g);
        if (id[r] == x::telem::NO_GROUP) {
            id[r] = static_cast<std::uint32_t>(merged.indexes.size());
            merged.indexes.emplace_back();
        }
        merged.of[g] = id[r];
    }
    for (std::uint32_t g = 0; g < n; g++)
        for (const auto key: groups[g]) {
            const synnax::channel::Key index = index_of(key);
            if (index == 0) continue;
            auto &indexes = merged.indexes[merged.of[g]];
            if (std::ranges::find(indexes, index) == indexes.end())
                indexes.push_back(index);
        }
    return merged;
}

/// @brief a local writer that publishes to the bus, and the time groups it opened
/// with.
struct Origin {
    /// @brief the id of the writer.
    std::uint64_t writer = 0;
    /// @brief the time groups of the writer, by position.
    std::vector<std::vector<synnax::channel::Key>> time_groups;
    /// @brief the position of the time group of each channel in time_groups.
    std::unordered_map<synnax::channel::Key, std::uint32_t> group_of;

    Origin(
        const std::uint64_t writer,
        std::vector<std::vector<synnax::channel::Key>> time_groups
    ):
        writer(writer), time_groups(std::move(time_groups)) {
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

    /// @brief pushes the channels of frame that the subscription names, published at
    /// at, with the time of each group that keeps a channel.
    /// @returns true if any channel matched (frame was delivered).
    bool filter_and_push(
        const x::telem::Frame &frame,
        const std::chrono::steady_clock::time_point at
    ) {
        const auto keys = this->current_keys();
        const bool all_match = holds_all(*keys, frame);
        auto out = all_match ? frame.shallow_copy()
                             : frame.keep([&keys](const synnax::channel::Key key) {
                                   return keys->set.contains(key);
                               });
        if (!all_match && out.empty()) return false;
        this->push(std::move(out), at);
        return true;
    }

    /// @brief pushes the series of frame whose channels the subscription holds, and
    /// takes frame to do so without a copy. The frame was published at at.
    /// @returns true if the subscription holds any channel of frame.
    bool filter_and_push(
        x::telem::Frame &&frame,
        const std::chrono::steady_clock::time_point at
    ) {
        const auto keys = this->current_keys();
        const bool all_match = holds_all(*keys, frame);
        if (!all_match) {
            frame = std::move(frame).keep([&keys](const synnax::channel::Key key) {
                return keys->set.contains(key);
            });
            if (frame.empty()) return false;
        }
        this->push(std::move(frame), at);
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
/// The Bus gives each frame one alignment, for all of its series and times, and each
/// series the clock of its channel, as the Core does for the frames it relays. Each
/// writer that opens takes a stretch of its own, and its alignments only rise in it.
/// Alignments compare only inside one stretch, so no writer, on the bus or in the Core,
/// can make a sample of another one look old. A bus with clocks keeps the clock of each
/// registered channel on the disk, so restore_clocks can give it while the Core is
/// unreachable.
class Bus {
    mutable std::shared_mutex mu;
    std::vector<std::weak_ptr<Subscription>> subscribers;

    /// @brief an open writer.
    struct OpenWriter {
        std::shared_ptr<const Origin> origin;
        MergedGroups merged;
        /// @brief the alignment of the next frame. It changes under a shared hold of
        /// stamps_mu.
        std::atomic<std::uint64_t> next;

        OpenWriter(
            std::shared_ptr<const Origin> origin,
            MergedGroups merged,
            const std::uint64_t next
        ):
            origin(std::move(origin)), merged(std::move(merged)), next(next) {}
    };

    /// @brief guards indexes, writers, and the merged groups of each writer.
    mutable std::shared_mutex stamps_mu;
    /// @brief the clock of each registered channel: its index, or zero with none.
    std::unordered_map<synnax::channel::Key, std::uint32_t> indexes;
    /// @brief the open writers, by id.
    std::unordered_map<std::uint64_t, OpenWriter> writers;
    /// @brief the number of stretches that the bus gave.
    std::atomic<std::uint32_t> stretches{0};
    std::shared_ptr<Clocks> clocks;
    /// @brief null when clocks is.
    std::unique_ptr<ClocksSaver> saver;

public:
    /// @param clocks keeps the clocks of the channels across restarts. Null keeps
    /// them only in memory.
    explicit Bus(std::shared_ptr<Clocks> clocks = nullptr):
        clocks(std::move(clocks)),
        saver(
            this->clocks == nullptr ? nullptr
                                    : std::make_unique<ClocksSaver>(this->clocks)
        ) {}

    /// @brief registers the clock that the bus gives each series of channels, which is
    /// the index of the channel, or zero for a channel with no index. Merges the time
    /// groups of each open writer by the indexes it now knows. The clocks reach the
    /// disk in the background, so a crash right after can lose them.
    void register_channels(const std::vector<synnax::channel::Channel> &channels) {
        {
            std::unique_lock lock(this->stamps_mu);
            for (const auto &ch: channels)
                this->indexes[ch.key] = clock_of(ch);
            this->remerge_locked();
        }
        if (this->clocks == nullptr) return;
        this->clocks->set(channels);
        this->saver->request();
    }

    /// @brief gives each of keys the clock that the clocks of the bus kept for it.
    /// A key with no kept clock keeps the clock it has.
    void restore_clocks(const std::vector<synnax::channel::Key> &keys) {
        if (this->clocks == nullptr) return;
        const auto known = this->clocks->get(keys);
        if (known.empty()) return;
        std::unique_lock lock(this->stamps_mu);
        for (const auto &[key, clock]: known)
            this->indexes[key] = clock;
        this->remerge_locked();
    }

    /// @brief gives the writer of origin a stretch of its own.
    void open_writer(const std::shared_ptr<const Origin> &origin) {
        std::unique_lock lock(this->stamps_mu);
        auto merged = this->merge_locked(origin->time_groups);
        this->writers.erase(origin->writer);
        this->writers.try_emplace(
            origin->writer,
            origin,
            std::move(merged),
            this->take_stretch()
        );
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
        static const Origin none(0, {});
        this->publish(frame, none);
    }

    /// @brief publishes a frame of origin to all subscribers with matching channel
    /// keys. Each frame delivered holds the writer of origin and the time group of
    /// each series. A merged group with a channel in frame also shows its time under
    /// each of its index channels.
    void publish(const x::telem::Frame &frame, const Origin &origin) {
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
                    at = std::chrono::steady_clock::now();
                    aligned = true;
                }
                if (held != nullptr) routed(held->filter_and_push(stamped, at));
                held = std::move(sub);
            }
            if (held != nullptr) routed(held->filter_and_push(std::move(stamped), at));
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
    std::uint64_t take_alignment(OpenWriter &writer, const std::uint64_t samples) {
        constexpr auto size = std::uint64_t{1} << 32;
        auto next = writer.next.load(std::memory_order_relaxed);
        while (true) {
            const auto fits = (next % size) + samples <= size - 1;
            const auto start = fits ? next : this->take_stretch();
            if (writer.next.compare_exchange_weak(
                    next,
                    start + samples,
                    std::memory_order_relaxed
                ))
                return start;
        }
    }

    /// @returns groups merged by the indexes that the bus knows. Requires stamps_mu.
    [[nodiscard]] MergedGroups
    merge_locked(const std::vector<std::vector<synnax::channel::Key>> &groups) const {
        return merge_groups(groups, [this](const synnax::channel::Key key) {
            return this->index_of_locked(key);
        });
    }

    /// @returns the clock of key, or zero when the bus does not know it. Requires
    /// stamps_mu.
    [[nodiscard]] std::uint32_t index_of_locked(const synnax::channel::Key key) const {
        const auto it = this->indexes.find(key);
        return it == this->indexes.end() ? 0 : it->second;
    }

    /// @brief merges the time groups of each open writer again. The writer keeps its
    /// stretch. Requires an exclusive hold of stamps_mu.
    void remerge_locked() {
        for (auto &[_, writer]: this->writers)
            writer.merged = this->merge_locked(writer.origin->time_groups);
    }

    /// @returns a shallow copy of frame that holds the writer of origin, the time
    /// group of each series, one alignment for all series and times, and the clock of
    /// each. It also holds the time of each merged group with a channel under each
    /// index of the group.
    x::telem::Frame stamp(const x::telem::Frame &frame, const Origin &origin) {
        thread_local std::vector<std::uint8_t> present;
        auto out = frame.shallow_copy(origin.time_groups.size());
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
        std::shared_lock lock(this->stamps_mu);
        const auto open = this->writers.find(origin.writer);
        const bool closed = open == this->writers.end();
        const x::telem::Alignment alignment(
            closed ? this->take_stretch() : this->take_alignment(open->second, samples)
        );
        const auto n = out.size();
        for (size_t i = 0; i < n; i++) {
            auto &s = out.series->at(i);
            s.alignment = alignment;
            s.clock = this->index_of_locked(out.channels->at(i));
        }
        if (out.times == nullptr || out.groups == nullptr) return out;
        const auto merged = closed ? this->merge_locked(origin.time_groups)
                                   : MergedGroups{};
        const auto &groups = closed ? merged : open->second.merged;
        const auto merged_of = [&groups](const std::uint32_t group) {
            return group < groups.of.size() ? groups.of[group] : x::telem::NO_GROUP;
        };
        const auto m = groups.indexes.size();
        present.assign(m, 0);
        for (size_t i = 0; i < n; i++)
            if (const auto g = merged_of(out.groups->at(i)); g != x::telem::NO_GROUP)
                present[g] = 1;
        for (auto &t: *out.times) {
            const auto g = merged_of(t.group);
            if (g == x::telem::NO_GROUP || present[g] == 0) continue;
            t.series.alignment = alignment;
            t.series.clock = groups.indexes[g].empty() ? 0 : groups.indexes[g].front();
        }
        for (size_t g = 0; g < m; g++) {
            if (present[g] == 0 || groups.indexes[g].empty()) continue;
            const auto time = std::ranges::find_if(*out.times, [&](const auto &t) {
                return merged_of(t.group) == g;
            });
            if (time == out.times->end()) continue;
            const auto time_series = time->series.shallow_copy();
            for (const auto index: groups.indexes[g]) {
                if (out.contains(index)) continue;
                auto copy = time_series.shallow_copy();
                copy.clock = index;
                out.emplace(index, std::move(copy));
            }
        }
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
