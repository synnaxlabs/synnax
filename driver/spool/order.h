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
#include <functional>
#include <mutex>
#include <optional>
#include <unordered_map>
#include <unordered_set>
#include <vector>

#include "absl/log/log.h"

#include "x/cpp/telem/telem.h"

namespace driver::spool {
/// @brief orders the frames and authority changes that the Core did not take, across
/// the writers of one Driver that share channels. Each one is a mark: a channel, the
/// time of the next frame that its owner has not sent, and the owner. A writer sends a
/// frame or a change for a channel only once no other owner has a mark on the channel
/// with an earlier time, so the Core gets each channel in time order. Since each owner
/// sends in time order and advances its marks as it sends, the owner with the earliest
/// mark can always send. Safe for concurrent use.
class Order {
public:
    /// @brief an owner of marks. The drainer owns the marks of shared segments.
    using Owner = std::uint64_t;
    /// @brief the owner of the marks of segments that the drainer writes.
    static constexpr Owner DRAINER = 0;

private:
    /// @brief what a mark stands for.
    enum class Kind : std::uint8_t { SEGMENT, CHANGE };

    struct Mark {
        Kind kind;
        std::uint64_t id;
        Owner owner;
        std::uint32_t channel;
        x::telem::TimeStamp time;
    };

    mutable std::mutex mu;
    std::condition_variable cv;
    std::vector<Mark> marks;
    /// @brief the channels of each owner with a writer open on the Core.
    std::unordered_map<Owner, std::vector<std::uint32_t>> open;
    /// @brief the channels of each segment with marks, which a writer of the segment
    /// opens together.
    std::unordered_map<std::uint64_t, std::vector<std::uint32_t>> segment_channels;
    /// @brief the segments with drainer marks but no channels, which a query found.
    mutable std::unordered_set<std::uint64_t> unlisted_segments;
    /// @brief marks.size(), which empty() reads without mu.
    std::atomic<std::size_t> count = 0;
    Owner next_owner = 1;
    std::uint64_t next_change = 1;
    /// @brief counts the changes of marks, so a waiter sees a change it did not wait
    /// for yet.
    std::uint64_t generation = 0;

    /// @brief updates count and wakes the waiters. Requires mu.
    void changed() {
        this->generation++;
        this->count.store(this->marks.size(), std::memory_order_release);
        this->cv.notify_all();
    }

    template<typename Pred>
    void remove_if(Pred pred) {
        {
            std::lock_guard lock(this->mu);
            std::erase_if(this->marks, pred);
            this->changed();
        }
    }

    /// @brief true when another owner than owner has a writer open on channel.
    /// Requires mu.
    [[nodiscard]] bool held(const Owner owner, const std::uint32_t channel) const {
        return std::ranges::any_of(this->open, [&](const auto &entry) {
            return entry.first != owner &&
                   std::ranges::find(entry.second, channel) != entry.second.end();
        });
    }

    /// @brief true when the drainer can write the segment of m: no owner other than
    /// owner has a writer open on a channel of the segment, since the drainer opens
    /// one writer on all of them and the Core refuses it then. A segment with no
    /// channels counts as written, and is recorded in unlisted_segments. Requires mu.
    [[nodiscard]] bool drains(const Owner owner, const Mark &m) const {
        const auto it = this->segment_channels.find(m.id);
        if (it == this->segment_channels.end()) {
            if (this->unlisted_segments.insert(m.id).second)
                LOG(ERROR) << "[spool.order] segment " << m.id
                           << " has drainer marks but no channels";
            return true;
        }
        return std::ranges::none_of(it->second, [&](const std::uint32_t ch) {
            return this->held(owner, ch);
        });
    }

    /// @brief true when an owner other than owner has a mark on channel before time.
    /// A mark of the drainer counts only with drainer, and only while the drainer can
    /// write its segment. Requires mu.
    [[nodiscard]] bool earlier(
        const Owner owner,
        const std::uint32_t channel,
        const x::telem::TimeStamp time,
        const bool drainer
    ) const {
        return std::ranges::any_of(this->marks, [&](const Mark &m) {
            if (m.owner == owner || m.channel != channel || !(m.time < time))
                return false;
            return m.owner != DRAINER || (drainer && this->drains(owner, m));
        });
    }

public:
    /// @returns a new owner.
    Owner owner() {
        std::lock_guard lock(this->mu);
        return this->next_owner++;
    }

    /// @brief records that owner has a writer open on the Core for channels.
    void set_open(const Owner owner, const std::vector<std::uint32_t> &channels) {
        std::lock_guard lock(this->mu);
        this->open[owner] = channels;
        this->changed();
    }

    /// @brief records that owner has no writer open on the Core.
    void set_closed(const Owner owner) {
        std::lock_guard lock(this->mu);
        if (this->open.erase(owner) > 0) this->changed();
    }

    /// @returns true when no mark is left, so no frame waits. Cheap enough to call
    /// before every frame.
    [[nodiscard]] bool empty() const {
        return this->count.load(std::memory_order_acquire) == 0;
    }

    /// @brief marks channel in the segment key of owner at time, unless the segment
    /// already marks it.
    void mark_segment(
        const std::uint64_t key,
        const Owner owner,
        const std::uint32_t channel,
        const x::telem::TimeStamp time
    ) {
        std::lock_guard lock(this->mu);
        const bool known = std::ranges::any_of(this->marks, [&](const Mark &m) {
            return m.kind == Kind::SEGMENT && m.id == key && m.channel == channel;
        });
        if (known) return;
        this->marks.push_back({Kind::SEGMENT, key, owner, channel, time});
        this->changed();
    }

    /// @brief moves the marks of the segment key to time, the time of its next frame
    /// to send, unless they are later.
    void advance(const std::uint64_t key, const x::telem::TimeStamp time) {
        std::lock_guard lock(this->mu);
        bool moved = false;
        for (auto &m: this->marks)
            if (m.kind == Kind::SEGMENT && m.id == key && m.time < time) {
                m.time = time;
                moved = true;
            }
        if (moved) this->changed();
    }

    /// @brief gives the marks of the segment key to owner.
    void give(const std::uint64_t key, const Owner owner) {
        std::lock_guard lock(this->mu);
        for (auto &m: this->marks)
            if (m.kind == Kind::SEGMENT && m.id == key) m.owner = owner;
        this->changed();
    }

    /// @brief removes the marks of the segment key.
    void remove_segment(const std::uint64_t key) {
        std::lock_guard lock(this->mu);
        std::erase_if(this->marks, [key](const Mark &m) {
            return m.kind == Kind::SEGMENT && m.id == key;
        });
        this->segment_channels.erase(key);
        this->unlisted_segments.erase(key);
        this->changed();
    }

    /// @returns true when a query found a segment with drainer marks but no channels,
    /// which is a bug in the writer of the segment.
    [[nodiscard]] bool unlisted() const {
        std::lock_guard lock(this->mu);
        return !this->unlisted_segments.empty();
    }

    /// @brief records channels as all the channels of the segment key.
    void set_channels(const std::uint64_t key, std::vector<std::uint32_t> channels) {
        std::lock_guard lock(this->mu);
        this->segment_channels[key] = std::move(channels);
    }

    /// @brief marks an authority change of owner on channels at time.
    /// @returns the id of the change, for remove_change.
    std::uint64_t mark_change(
        const Owner owner,
        const std::vector<std::uint32_t> &channels,
        const x::telem::TimeStamp time
    ) {
        std::lock_guard lock(this->mu);
        const auto id = this->next_change++;
        for (const auto ch: channels)
            this->marks.push_back({Kind::CHANGE, id, owner, ch, time});
        this->changed();
        return id;
    }

    /// @returns the time of the change id, or zero when it has no mark.
    [[nodiscard]] x::telem::TimeStamp change_time(const std::uint64_t id) const {
        std::lock_guard lock(this->mu);
        for (const auto &m: this->marks)
            if (m.kind == Kind::CHANGE && m.id == id) return m.time;
        return x::telem::TimeStamp(0);
    }

    /// @brief removes the marks of the change id.
    void remove_change(const std::uint64_t id) {
        this->remove_if([id](const Mark &m) {
            return m.kind == Kind::CHANGE && m.id == id;
        });
    }

    /// @brief removes the change marks of owner.
    void remove_changes(const Owner owner) {
        this->remove_if([owner](const Mark &m) {
            return m.kind == Kind::CHANGE && m.owner == owner;
        });
    }

    /// @returns true when another owner has a mark on one of channels before time.
    /// @param drainer counts the marks of the drainer too.
    [[nodiscard]] bool blocked(
        const Owner owner,
        const std::vector<std::uint32_t> &channels,
        const x::telem::TimeStamp time,
        const bool drainer = true
    ) const {
        if (this->empty()) return false;
        std::lock_guard lock(this->mu);
        return std::ranges::any_of(channels, [&](const std::uint32_t ch) {
            return this->earlier(owner, ch, time, drainer);
        });
    }

    /// @returns true when another owner has a mark on one of channels before the first
    /// mark of owner on that channel. On a channel without a mark of owner, a mark of
    /// another forwarder compares with the earliest mark of owner, since owner sends
    /// nothing before it, and a mark of the drainer compares with now.
    [[nodiscard]] bool blocked_open(
        const Owner owner,
        const std::vector<std::uint32_t> &channels,
        const x::telem::TimeStamp now
    ) const {
        if (this->empty()) return false;
        std::lock_guard lock(this->mu);
        auto position = now;
        for (const auto &m: this->marks)
            if (m.owner == owner && m.time < position) position = m.time;
        return std::ranges::any_of(channels, [&](const std::uint32_t ch) {
            std::optional<x::telem::TimeStamp> first;
            for (const auto &m: this->marks)
                if (m.owner == owner && m.channel == ch && (!first || m.time < *first))
                    first = m.time;
            if (first) return this->earlier(owner, ch, *first, true);
            return std::ranges::any_of(this->marks, [&](const Mark &m) {
                if (m.owner == owner || m.channel != ch) return false;
                if (m.owner == DRAINER) return m.time < now && this->drains(owner, m);
                return m.time < position;
            });
        });
    }

    /// @brief waits while blocked returns true, or until stop returns true. Checks stop
    /// at least once per poll.
    /// @returns false when stop ended the wait.
    template<typename Blocked>
    bool wait(
        const Blocked &is_blocked,
        const std::function<bool()> &stop,
        const std::chrono::nanoseconds poll
    ) {
        // is_blocked and stop run without mu, so they may take other locks.
        while (true) {
            std::uint64_t seen = 0;
            {
                std::lock_guard lock(this->mu);
                seen = this->generation;
            }
            if (!is_blocked()) return true;
            if (stop()) return false;
            std::unique_lock lock(this->mu);
            this->cv.wait_for(lock, poll, [&] { return this->generation != seen; });
        }
    }
};
}
