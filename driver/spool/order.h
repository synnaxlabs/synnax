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
/// mark can always send. Between the drainer and a forwarder, each party has one key:
/// the time of its next frame and its owner id. Each waits only for a party with a
/// strictly earlier key, so the party with the earliest key never waits. Safe for
/// concurrent use.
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
        x::telem::Timestamp time;
    };

    mutable std::mutex mu;
    std::condition_variable cv;
    /// @brief the marks of each channel, so a frame checks only its own channels.
    std::unordered_map<std::uint32_t, std::vector<Mark>> marks;
    /// @brief the channels with marks of each segment.
    std::unordered_map<std::uint64_t, std::vector<std::uint32_t>> segment_marks;
    /// @brief the channels of each change.
    std::unordered_map<std::uint64_t, std::vector<std::uint32_t>> change_marks;
    /// @brief the channels of each owner with a writer open on the Core.
    std::unordered_map<Owner, std::vector<std::uint32_t>> open;
    /// @brief the time of the op that each waiting owner waits to send.
    std::unordered_map<Owner, x::telem::Timestamp> waiting;
    /// @brief the channels of each owner that waits to open a writer.
    std::unordered_map<Owner, std::vector<std::uint32_t>> waiting_channels;
    /// @brief the channels of each segment with marks, which a writer of the segment
    /// opens together.
    std::unordered_map<std::uint64_t, std::vector<std::uint32_t>> segment_channels;
    /// @brief the segments with drainer marks but no channels, which a query found.
    mutable std::unordered_set<std::uint64_t> unlisted_segments;
    /// @brief the number of marks.
    std::size_t total = 0;
    /// @brief total, which empty() reads without mu.
    std::atomic<std::size_t> count = 0;
    Owner next_owner = 1;
    std::uint64_t next_change = 1;
    /// @brief counts the changes of marks, so a waiter sees a change it did not wait
    /// for yet.
    std::uint64_t generation = 0;

    /// @brief updates count and wakes the waiters. Requires mu.
    void changed() {
        this->generation++;
        this->count.store(this->total, std::memory_order_release);
        this->cv.notify_all();
    }

    /// @brief removes the marks of kind and id on channels. Requires mu.
    void erase(
        const Kind kind,
        const std::uint64_t id,
        const std::vector<std::uint32_t> &channels
    ) {
        for (const auto ch: channels) {
            const auto it = this->marks.find(ch);
            if (it == this->marks.end()) continue;
            this->total -= std::erase_if(it->second, [&](const Mark &m) {
                return m.kind == kind && m.id == id;
            });
            if (it->second.empty()) this->marks.erase(it);
        }
    }

    /// @returns true when f returns true for a mark on channel. Requires mu.
    template<typename F>
    [[nodiscard]] bool any_mark(const std::uint32_t channel, F f) const {
        const auto it = this->marks.find(channel);
        return it != this->marks.end() && std::ranges::any_of(it->second, f);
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

    /// @returns the earliest mark of owner on channel, if any. Requires mu.
    [[nodiscard]] std::optional<x::telem::Timestamp>
    first(const Owner owner, const std::uint32_t channel) const {
        std::optional<x::telem::Timestamp> first;
        const auto it = this->marks.find(channel);
        if (it == this->marks.end()) return first;
        for (const auto &m: it->second)
            if (m.owner == owner && (!first || m.time < *first)) first = m.time;
        return first;
    }

    /// @returns the earliest mark of owner, or now when it has none earlier. Requires
    /// mu.
    [[nodiscard]] x::telem::Timestamp
    position(const Owner owner, const x::telem::Timestamp now) const {
        auto position = now;
        for (const auto &[ch, list]: this->marks)
            for (const auto &m: list)
                if (m.owner == owner && m.time < position) position = m.time;
        return position;
    }

    /// @returns true when each owner in blockers waits for its turn at an op later than
    /// at. None of them can then send on the channels of owner until owner does, so
    /// owner goes first. Requires mu.
    [[nodiscard]] bool stuck(
        const Owner owner,
        const std::unordered_set<Owner> &blockers,
        const x::telem::Timestamp at
    ) const {
        return std::ranges::all_of(blockers, [&](const Owner blocker) {
            const auto it = this->waiting.find(blocker);
            return it != this->waiting.end() &&
                   (at < it->second || (it->second == at && owner < blocker));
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

    /// @brief records that owner waits for its turn to send an op at time.
    void set_waiting(const Owner owner, const x::telem::Timestamp time) {
        std::lock_guard lock(this->mu);
        this->waiting[owner] = time;
        this->changed();
    }

    /// @brief records that owner waits for its turn to open a writer on channels,
    /// before its earliest mark.
    void set_waiting_open(
        const Owner owner,
        const x::telem::Timestamp now,
        std::vector<std::uint32_t> channels = {}
    ) {
        std::lock_guard lock(this->mu);
        this->waiting[owner] = this->position(owner, now);
        this->waiting_channels[owner] = std::move(channels);
        this->changed();
    }

    /// @brief records that owner no longer waits for its turn.
    void set_done(const Owner owner) {
        std::lock_guard lock(this->mu);
        this->waiting_channels.erase(owner);
        if (this->waiting.erase(owner) > 0) this->changed();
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
        const x::telem::Timestamp time
    ) {
        std::lock_guard lock(this->mu);
        auto &channels = this->segment_marks[key];
        if (std::ranges::find(channels, channel) != channels.end()) return;
        channels.push_back(channel);
        this->marks[channel].push_back({Kind::SEGMENT, key, owner, time});
        this->total++;
        this->changed();
    }

    /// @brief moves the marks of the segment key to time, the time of its next frame
    /// to send, unless they are later.
    void advance(const std::uint64_t key, const x::telem::Timestamp time) {
        std::lock_guard lock(this->mu);
        const auto it = this->segment_marks.find(key);
        if (it == this->segment_marks.end()) return;
        bool moved = false;
        for (const auto ch: it->second)
            for (auto &m: this->marks[ch])
                if (m.kind == Kind::SEGMENT && m.id == key && m.time < time) {
                    m.time = time;
                    moved = true;
                }
        if (moved) this->changed();
    }

    /// @brief gives the marks of the segment key to owner.
    void give(const std::uint64_t key, const Owner owner) {
        std::lock_guard lock(this->mu);
        if (const auto it = this->segment_marks.find(key);
            it != this->segment_marks.end())
            for (const auto ch: it->second)
                for (auto &m: this->marks[ch])
                    if (m.kind == Kind::SEGMENT && m.id == key) m.owner = owner;
        this->changed();
    }

    /// @brief removes the marks of the segment key.
    void remove_segment(const std::uint64_t key) {
        std::lock_guard lock(this->mu);
        if (const auto it = this->segment_marks.find(key);
            it != this->segment_marks.end()) {
            this->erase(Kind::SEGMENT, key, it->second);
            this->segment_marks.erase(it);
        }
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
        const x::telem::Timestamp time
    ) {
        std::lock_guard lock(this->mu);
        const auto id = this->next_change++;
        for (const auto ch: channels)
            this->marks[ch].push_back({Kind::CHANGE, id, owner, time});
        this->total += channels.size();
        this->change_marks[id] = channels;
        this->changed();
        return id;
    }

    /// @returns the time of the change id, or zero when it has no mark.
    [[nodiscard]] x::telem::Timestamp change_time(const std::uint64_t id) const {
        std::lock_guard lock(this->mu);
        const auto it = this->change_marks.find(id);
        if (it == this->change_marks.end()) return x::telem::Timestamp(0);
        for (const auto ch: it->second) {
            const auto list = this->marks.find(ch);
            if (list == this->marks.end()) continue;
            for (const auto &m: list->second)
                if (m.kind == Kind::CHANGE && m.id == id) return m.time;
        }
        return x::telem::Timestamp(0);
    }

    /// @brief removes the marks of the change id.
    void remove_change(const std::uint64_t id) {
        std::lock_guard lock(this->mu);
        const auto it = this->change_marks.find(id);
        if (it != this->change_marks.end()) {
            this->erase(Kind::CHANGE, id, it->second);
            this->change_marks.erase(it);
        }
        this->changed();
    }

    /// @brief removes the change marks of owner.
    void remove_changes(const Owner owner) {
        std::lock_guard lock(this->mu);
        std::unordered_set<std::uint64_t> ids;
        for (const auto &[ch, list]: this->marks)
            for (const auto &m: list)
                if (m.kind == Kind::CHANGE && m.owner == owner) ids.insert(m.id);
        for (const auto id: ids) {
            const auto it = this->change_marks.find(id);
            if (it == this->change_marks.end()) continue;
            this->erase(Kind::CHANGE, id, it->second);
            this->change_marks.erase(it);
        }
        this->changed();
    }

    /// @returns true when another owner has a mark on one of channels before time.
    /// When only marks of forwarders block owner, and each of those forwarders waits
    /// for its turn at an op later than time, owner is not blocked, so crossed marks
    /// on shared channels cannot stop all of them.
    /// @param drainer counts the marks of the drainer too.
    [[nodiscard]] bool blocked(
        const Owner owner,
        const std::vector<std::uint32_t> &channels,
        const x::telem::Timestamp time,
        const bool drainer = true
    ) const {
        if (this->empty()) return false;
        std::lock_guard lock(this->mu);
        std::unordered_set<Owner> blockers;
        for (const auto ch: channels) {
            const auto it = this->marks.find(ch);
            if (it == this->marks.end()) continue;
            for (const auto &m: it->second) {
                if (m.owner == owner || !(m.time < time)) continue;
                if (m.owner != DRAINER)
                    blockers.insert(m.owner);
                else if (drainer && this->drains(owner, m))
                    return true;
            }
        }
        return !blockers.empty() && !this->stuck(owner, blockers, time);
    }

    /// @returns the earliest mark, on any channel, of the forwarders that have a mark
    /// on one of channels or wait to open a writer on one of them. The drainer waits
    /// for such a forwarder while its next frame is later, since the forwarder sends
    /// nothing before its earliest mark.
    [[nodiscard]] std::optional<x::telem::Timestamp>
    first_forwarder(const std::vector<std::uint32_t> &channels) const {
        if (this->empty()) return std::nullopt;
        std::lock_guard lock(this->mu);
        const auto shares = [&](const std::vector<std::uint32_t> &other) {
            return std::ranges::any_of(channels, [&](const std::uint32_t ch) {
                return std::ranges::find(other, ch) != other.end();
            });
        };
        std::unordered_set<Owner> owners;
        for (const auto ch: channels) {
            const auto it = this->marks.find(ch);
            if (it == this->marks.end()) continue;
            for (const auto &m: it->second)
                if (m.owner != DRAINER) owners.insert(m.owner);
        }
        for (const auto &[owner, other]: this->waiting_channels)
            if (shares(other)) owners.insert(owner);
        std::optional<x::telem::Timestamp> first;
        for (const auto owner: owners) {
            auto at = this->position(owner, x::telem::Timestamp::max());
            if (const auto it = this->waiting.find(owner);
                it != this->waiting.end() && it->second < at)
                at = it->second;
            if (!first || at < *first) first = at;
        }
        return first;
    }

    /// @returns true when another owner has a mark on one of channels before the first
    /// mark of owner on that channel. On a channel without a mark of owner, a mark of
    /// another forwarder compares with the earliest mark of owner, since owner sends
    /// nothing before it. A mark of the drainer compares with the earliest mark of
    /// owner, or now, and goes first at the same time, so the drainer and owner never
    /// wait for each other. When only marks of forwarders block owner, and each of
    /// those forwarders waits for its turn at an op later than the earliest mark of
    /// owner, owner is not blocked, so crossed marks on shared channels cannot stop all
    /// of them.
    [[nodiscard]] bool blocked_open(
        const Owner owner,
        const std::vector<std::uint32_t> &channels,
        const x::telem::Timestamp now
    ) const {
        if (this->empty()) return false;
        std::lock_guard lock(this->mu);
        const auto position = this->position(owner, now);
        std::unordered_set<Owner> blockers;
        for (const auto ch: channels) {
            const auto own = this->first(owner, ch);
            const bool drainer = this->any_mark(ch, [&](const Mark &m) {
                return m.owner == DRAINER && !(position < m.time) &&
                       this->drains(owner, m);
            });
            if (drainer) return true;
            const auto it = this->marks.find(ch);
            if (it == this->marks.end()) continue;
            for (const auto &m: it->second)
                if (m.owner != owner && m.owner != DRAINER &&
                    m.time < (own ? *own : position))
                    blockers.insert(m.owner);
        }
        return !blockers.empty() && !this->stuck(owner, blockers, position);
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
