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

/// @brief the time groups of a writer, merged where they share an index channel.
struct MergedGroups {
    /// @brief the merged group of each time group, by the position of the time group.
    std::vector<std::uint32_t> of;
    /// @brief the index channels of each merged group, empty for a group with none.
    std::vector<std::vector<synnax::channel::Key>> indexes;

    bool operator==(const MergedGroups &) const = default;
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
    /// at, with the time of each group that keeps a channel. When alignments is not
    /// empty, it gives the series at i of frame alignments[i] and clocks[i]. When
    /// writer is not zero, it sets the writer of the frame.
    /// @returns true if any channel matched (frame was delivered).
    bool filter_and_push(
        const x::telem::Frame &frame,
        const std::chrono::steady_clock::time_point at,
        const std::vector<x::telem::Alignment> &alignments = {},
        const std::vector<std::uint32_t> &clocks = {},
        const std::uint64_t writer = 0
    ) {
        const auto keys = this->current_keys();
        const bool all_match = holds_all(*keys, frame);
        auto out = all_match ? frame.shallow_copy()
                             : frame.keep([&keys](const synnax::channel::Key key) {
                                   return keys->set.contains(key);
                               });
        if (!all_match && out.empty()) return false;
        if (!alignments.empty()) {
            size_t j = 0;
            for (size_t i = 0; i < frame.size(); i++) {
                if (!all_match && !keys->set.contains(frame.channels->at(i))) continue;
                auto &s = out.series->at(j++);
                s.alignment = alignments[i];
                s.clock = clocks[i];
            }
        }
        if (writer != 0) out.writer = writer;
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
/// The Bus assigns monotonically increasing alignment to each series before delivery,
/// fulfilling the role that Cesium plays on the server path, and the clock of each
/// series' channel, the role of the Core's writer. Channels must be registered via
/// register_channels before publishing. A series with no time group takes the next
/// alignment of its channel. The series of one time group of a writer, and the time of
/// the group, take one alignment from the counter of the group, which starts past the
/// alignment of each channel of the group. A bus with clocks keeps the clock of each
/// registered channel on the disk, so restore_clocks can give it while the Core is
/// unreachable. When externally-aligned frames (e.g. from Cesium) are observed, callers
/// must invoke advance_alignments to keep the counters ahead of externally-assigned
/// values.
class Bus {
    mutable std::shared_mutex mu;
    std::vector<std::weak_ptr<Subscription>> subscribers;

    /// @brief the next alignment and the clock that the bus gives a channel's series.
    struct Stamp {
        std::atomic<std::uint64_t> alignment{0};
        std::uint32_t clock = 0;
    };

    /// @brief the next alignment of each merged time group of an open writer.
    struct Counters {
        std::shared_ptr<const Origin> origin;
        MergedGroups merged;
        /// @brief the next alignment of each merged group.
        std::vector<std::uint64_t> next;
    };

    mutable std::shared_mutex stamps_mu;
    std::unordered_map<synnax::channel::Key, std::unique_ptr<Stamp>> stamps;
    /// @brief the counters of each open writer that has time groups, by its id.
    std::unordered_map<std::uint64_t, Counters> writers;
    std::shared_ptr<Clocks> clocks;

public:
    /// @param clocks keeps the clocks of the channels across restarts. Null keeps
    /// them only in memory.
    explicit Bus(std::shared_ptr<Clocks> clocks = nullptr): clocks(std::move(clocks)) {}

    /// @brief registers channels before their frames publish: an alignment counter for
    /// each, and the clock that the bus gives each of its series, which is the index of
    /// the channel, or zero for a channel with no index. Merges the time groups of each
    /// open writer by the indexes it now knows.
    void register_channels(const std::vector<synnax::channel::Channel> &channels) {
        {
            std::unique_lock lock(this->stamps_mu);
            for (const auto &ch: channels) {
                auto &stamp = this->stamps[ch.key];
                if (stamp == nullptr) stamp = std::make_unique<Stamp>();
                stamp->clock = clock_of(ch);
            }
            this->remerge_locked();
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
        this->remerge_locked();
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

    /// @brief makes a counter for each merged time group of origin. Until the bus
    /// knows the indexes of its channels, each time group has its own counter.
    void open_writer(const std::shared_ptr<const Origin> &origin) {
        if (origin->time_groups.empty()) return;
        std::unique_lock lock(this->stamps_mu);
        auto merged = this->merge_locked(origin->time_groups);
        std::vector<std::uint64_t> next(merged.indexes.size(), 0);
        this->writers.insert_or_assign(
            origin->writer,
            Counters{
                .origin = origin,
                .merged = std::move(merged),
                .next = std::move(next),
            }
        );
    }

    /// @brief removes the counters of the writer. Its later frames take their
    /// alignment from the channels of each group.
    void close_writer(const std::uint64_t writer) {
        std::unique_lock lock(this->stamps_mu);
        this->writers.erase(writer);
    }

    /// @returns the number of writers that hold counters.
    [[nodiscard]] size_t counted_writers() const {
        std::shared_lock lock(this->stamps_mu);
        return this->writers.size();
    }

    /// @brief publishes a frame to all subscribers with matching channel keys.
    /// Alignment is computed lazily (only if a subscriber matches) and applied during
    /// the per-subscriber copy that filter_and_push already performs.
    void publish(const x::telem::Frame &frame) { this->deliver(frame, nullptr); }

    /// @brief publishes a frame of origin to all subscribers with matching channel
    /// keys. Each frame delivered holds the writer of origin and the time group of
    /// each series. A merged group with a channel in frame also shows its time under
    /// each of its index channels.
    void publish(const x::telem::Frame &frame, const Origin &origin) {
        this->deliver(frame, &origin);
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
            const auto &s = frame.series->at(i);
            raise(
                it->second->alignment,
                s.alignment.uint64() + (!s.empty() ? s.size() : 1)
            );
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
    /// @brief raises counter to at least target.
    static void raise(std::atomic<std::uint64_t> &counter, const std::uint64_t target) {
        auto current = counter.load(std::memory_order_relaxed);
        while (current < target)
            if (counter
                    .compare_exchange_weak(current, target, std::memory_order_relaxed))
                break;
    }

    /// @returns groups merged by the indexes that the bus knows. Requires stamps_mu.
    [[nodiscard]] MergedGroups
    merge_locked(const std::vector<std::vector<synnax::channel::Key>> &groups) const {
        return merge_groups(groups, [this](const synnax::channel::Key key) {
            const auto it = this->stamps.find(key);
            return it == this->stamps.end() ? 0 : it->second->clock;
        });
    }

    /// @brief merges the time groups of each open writer again. A merged group starts
    /// past the counter of each group it joins. Requires an exclusive hold of
    /// stamps_mu.
    void remerge_locked() {
        for (auto &[_, counters]: this->writers) {
            auto merged = this->merge_locked(counters.origin->time_groups);
            if (merged == counters.merged) continue;
            std::vector<std::uint64_t> next(merged.indexes.size(), 0);
            for (size_t g = 0; g < merged.of.size(); g++)
                next[merged.of[g]] = std::max(
                    next[merged.of[g]],
                    counters.next[counters.merged.of[g]]
                );
            counters.merged = std::move(merged);
            counters.next = std::move(next);
        }
    }

    /// @brief publishes frame from origin, or from no writer when origin is null.
    void deliver(const x::telem::Frame &frame, const Origin *origin) {
        thread_local std::vector<x::telem::Alignment> alignments;
        thread_local std::vector<std::uint32_t> clocks;
        const bool grouped = origin != nullptr && !origin->time_groups.empty();
        const std::uint64_t writer = origin != nullptr ? origin->writer : 0;
        x::telem::Frame stamped;
        // The last subscription takes the stamped frame, so a grouped frame is copied
        // once for each subscription and not once more.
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
                    if (grouped)
                        stamped = this->stamp(frame, *origin);
                    else
                        this->stamp_keys(frame, alignments, clocks);
                    at = std::chrono::steady_clock::now();
                    aligned = true;
                }
                if (!grouped) {
                    routed(sub->filter_and_push(frame, at, alignments, clocks, writer));
                    continue;
                }
                if (held != nullptr) routed(held->filter_and_push(stamped, at));
                held = std::move(sub);
            }
            if (held != nullptr) routed(held->filter_and_push(std::move(stamped), at));
        }
        if (has_expired) this->sweep_expired();
    }

    /// @brief fills alignments and clocks with the next alignment and the clock of
    /// the channel of each series of frame.
    void stamp_keys(
        const x::telem::Frame &frame,
        std::vector<x::telem::Alignment> &alignments,
        std::vector<std::uint32_t> &clocks
    ) {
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
    }

    /// @returns a shallow copy of frame that holds the writer of origin, the time
    /// group of each series, and the alignment and clock of each series and time.
    /// It also holds the time of each merged group with a channel under each index
    /// of the group. A writer that closed makes no counter: its groups start past
    /// the alignments of their channels.
    x::telem::Frame stamp(const x::telem::Frame &frame, const Origin &origin) {
        thread_local std::vector<std::uint64_t> starts;
        thread_local std::vector<std::uint64_t> steps;
        thread_local std::vector<std::uint8_t> present;
        thread_local std::vector<Stamp *> found;
        auto out = frame.shallow_copy(origin.time_groups.size());
        // The writer groups a frame with times before it routes it, and each filter
        // keeps the groups in step with the channels.
        if (out.groups == nullptr || out.writer != origin.writer) origin.group(out);
        const auto n = out.size();
        std::unique_lock lock(this->stamps_mu);
        Counters *counters = nullptr;
        MergedGroups closed;
        const MergedGroups *merged = &closed;
        if (const auto it = this->writers.find(origin.writer);
            it != this->writers.end()) {
            counters = &it->second;
            merged = &counters->merged;
        } else
            closed = this->merge_locked(origin.time_groups);
        const auto merged_of = [merged](const std::uint32_t group) {
            return group < merged->of.size() ? merged->of[group] : x::telem::NO_GROUP;
        };
        const auto m = merged->indexes.size();
        starts.assign(m, 0);
        steps.assign(m, 0);
        present.assign(m, 0);
        found.assign(n, nullptr);
        for (size_t i = 0; i < n; i++) {
            if (const auto it = this->stamps.find(out.channels->at(i));
                it != this->stamps.end())
                found[i] = it->second.get();
            const auto g = merged_of(out.groups->at(i));
            if (g == x::telem::NO_GROUP) continue;
            present[g] = 1;
            steps[g] = std::max<std::uint64_t>(steps[g], out.series->at(i).size());
            if (found[i] != nullptr)
                starts[g] = std::max(
                    starts[g],
                    found[i]->alignment.load(std::memory_order_relaxed)
                );
        }
        if (out.times != nullptr)
            for (const auto &t: *out.times)
                if (const auto g = merged_of(t.group); g != x::telem::NO_GROUP)
                    steps[g] = std::max<std::uint64_t>(steps[g], t.series.size());
        for (size_t g = 0; g < m; g++) {
            if (present[g] == 0) continue;
            for (const auto index: merged->indexes[g])
                if (const auto it = this->stamps.find(index); it != this->stamps.end())
                    starts[g] = std::max(
                        starts[g],
                        it->second->alignment.load(std::memory_order_relaxed)
                    );
            steps[g] = std::max<std::uint64_t>(steps[g], 1);
            if (counters == nullptr) continue;
            starts[g] = std::max(starts[g], counters->next[g]);
            counters->next[g] = starts[g] + steps[g];
        }
        for (size_t i = 0; i < n; i++) {
            auto &s = out.series->at(i);
            const auto g = merged_of(out.groups->at(i));
            if (found[i] == nullptr) {
                s.alignment = x::telem::Alignment(
                    g == x::telem::NO_GROUP ? 0 : starts[g]
                );
                s.clock = 0;
                continue;
            }
            auto &stamp = *found[i];
            s.clock = stamp.clock;
            if (g == x::telem::NO_GROUP) {
                s.alignment = x::telem::Alignment(stamp.alignment.fetch_add(
                    !s.empty() ? s.size() : 1,
                    std::memory_order_relaxed
                ));
                continue;
            }
            s.alignment = x::telem::Alignment(starts[g]);
            raise(stamp.alignment, starts[g] + steps[g]);
        }
        if (out.times == nullptr) return out;
        for (auto &t: *out.times) {
            const auto g = merged_of(t.group);
            if (g == x::telem::NO_GROUP || present[g] == 0) continue;
            t.series.alignment = x::telem::Alignment(starts[g]);
            t.series.clock = merged->indexes[g].empty() ? 0
                                                        : merged->indexes[g].front();
        }
        for (size_t g = 0; g < m; g++) {
            if (present[g] == 0 || merged->indexes[g].empty()) continue;
            const auto time = std::ranges::find_if(*out.times, [&](const auto &t) {
                return merged_of(t.group) == g;
            });
            if (time == out.times->end()) continue;
            const auto time_series = time->series.shallow_copy();
            for (const auto index: merged->indexes[g]) {
                if (const auto it = this->stamps.find(index); it != this->stamps.end())
                    raise(it->second->alignment, starts[g] + steps[g]);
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
