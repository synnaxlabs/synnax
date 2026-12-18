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
#include <cstdint>
#include <mutex>
#include <optional>
#include <unordered_map>
#include <unordered_set>
#include <vector>

#include "x/cpp/telem/telem.h"

namespace driver::spool {
/// @brief orders the spooled frames that the Core did not take, across the forwarders
/// and the drainer of one Driver that share channels. Each segment has a mark on each
/// of its channels: the time of the next frame that its owner has not sent, and the
/// owner. A backlog writer sends a frame on a channel only once no other owner has a
/// mark on the channel with an earlier time, and the drainer only once no forwarder has
/// an earlier mark, so the Core gets the spooled frames of each channel in time order.
/// Live frames do not wait for marks. Since each owner sends in time order and advances
/// its marks as it sends, the owner with the earliest mark can always send. Safe for
/// concurrent use.
class Order {
public:
    /// @brief an owner of marks. The drainer owns the marks of shared segments.
    using Owner = std::uint64_t;
    /// @brief the owner of the marks of segments that the drainer writes.
    static constexpr Owner DRAINER = 0;

private:
    struct Mark {
        /// @brief the segment of the mark.
        std::uint64_t id;
        Owner owner;
        x::telem::Timestamp time;
    };

    mutable std::mutex mu;
    /// @brief the marks of each channel, so a frame checks only its own channels.
    std::unordered_map<std::uint32_t, std::vector<Mark>> marks;
    /// @brief the channels with marks of each segment.
    std::unordered_map<std::uint64_t, std::vector<std::uint32_t>> segment_marks;
    /// @brief the time of the frame that each waiting owner waits to send.
    std::unordered_map<Owner, x::telem::Timestamp> waiting;
    /// @brief the number of marks.
    std::size_t total = 0;
    /// @brief total, which empty() reads without mu.
    std::atomic<std::size_t> count = 0;
    /// @brief the number of blocked calls.
    mutable std::atomic<std::size_t> asked = 0;
    Owner next_owner = 1;

    /// @brief updates count. Requires mu.
    void changed() { this->count.store(this->total, std::memory_order_release); }

    /// @brief removes the marks of the segment id on channels. Requires mu.
    void erase(const std::uint64_t id, const std::vector<std::uint32_t> &channels) {
        for (const auto ch: channels) {
            const auto it = this->marks.find(ch);
            if (it == this->marks.end()) continue;
            this->total -= std::erase_if(it->second, [&](const Mark &m) {
                return m.id == id;
            });
            if (it->second.empty()) this->marks.erase(it);
        }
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

    /// @returns true when each owner in blockers waits for its turn at a frame later
    /// than at. None of them can then send on the channels of owner until owner does,
    /// so owner goes first. Requires mu.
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

    /// @brief records that owner waits for its turn to send a frame at time.
    void set_waiting(const Owner owner, const x::telem::Timestamp time) {
        std::lock_guard lock(this->mu);
        this->waiting[owner] = time;
    }

    /// @brief records that owner no longer waits for its turn.
    void set_done(const Owner owner) {
        std::lock_guard lock(this->mu);
        this->waiting.erase(owner);
    }

    /// @returns the number of blocked calls, which counts the polls of a writer that
    /// waits for its turn.
    [[nodiscard]] std::size_t checks() const {
        return this->asked.load(std::memory_order_relaxed);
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
        this->marks[channel].push_back({key, owner, time});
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
                if (m.id == key && m.time < time) {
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
                    if (m.id == key) m.owner = owner;
        this->changed();
    }

    /// @brief removes the marks of the segment key.
    void remove_segment(const std::uint64_t key) {
        std::lock_guard lock(this->mu);
        if (const auto it = this->segment_marks.find(key);
            it != this->segment_marks.end()) {
            this->erase(key, it->second);
            this->segment_marks.erase(it);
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
        this->asked.fetch_add(1, std::memory_order_relaxed);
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
                else if (drainer)
                    return true;
            }
        }
        return !blockers.empty() && !this->stuck(owner, blockers, time);
    }

    /// @returns the earliest mark of the drainer on one of channels, or none.
    [[nodiscard]] std::optional<x::telem::Timestamp>
    first_drainer(const std::vector<std::uint32_t> &channels) const {
        if (this->empty()) return std::nullopt;
        std::lock_guard lock(this->mu);
        std::optional<x::telem::Timestamp> first;
        for (const auto ch: channels) {
            const auto it = this->marks.find(ch);
            if (it == this->marks.end()) continue;
            for (const auto &m: it->second)
                if (m.owner == DRAINER && (!first || m.time < *first)) first = m.time;
        }
        return first;
    }

    /// @returns the earliest time, over the forwarders that have a mark on one of
    /// channels, of the frame each one waits at, or of its earliest mark on any channel
    /// while it does not wait. The drainer waits for such a forwarder while its next
    /// frame is later, since the forwarder sends nothing before that time. A waiting
    /// forwarder counts at the frame it waits at, also when a later segment of it has
    /// earlier frames, so a forwarder that waits for the drainer never blocks it.
    [[nodiscard]] std::optional<x::telem::Timestamp>
    first_forwarder(const std::vector<std::uint32_t> &channels) const {
        if (this->empty()) return std::nullopt;
        std::lock_guard lock(this->mu);
        std::unordered_set<Owner> owners;
        for (const auto ch: channels) {
            const auto it = this->marks.find(ch);
            if (it == this->marks.end()) continue;
            for (const auto &m: it->second)
                if (m.owner != DRAINER) owners.insert(m.owner);
        }
        std::optional<x::telem::Timestamp> first;
        for (const auto owner: owners) {
            const auto it = this->waiting.find(owner);
            const auto at = it != this->waiting.end()
                              ? it->second
                              : this->position(owner, x::telem::Timestamp::max());
            if (!first || at < *first) first = at;
        }
        return first;
    }
};
}
