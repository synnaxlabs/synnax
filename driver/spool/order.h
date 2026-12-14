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

#include "absl/log/log.h"

#include "x/cpp/telem/telem.h"

namespace driver::spool {
/// @brief orders the spooled frames that the Core did not take, across the forwarders
/// and the drainer of one Driver that share channels. Each segment has a mark on each
/// of its channels: the time of the next frame that its owner has not sent, and the
/// owner. A backlog writer or the drainer sends a frame on a channel only once no other
/// owner has a mark on the channel with an earlier time, so the Core gets the spooled
/// frames of each channel in time order. Live frames do not wait for marks. Since each
/// owner sends in time order and advances its marks as it sends, the owner with the
/// earliest mark can always send. Between the drainer and a forwarder, each party has
/// one key: the time of its next frame and its owner id. Each waits only for a party
/// with a strictly earlier key, so the party with the earliest key never waits. Safe
/// for concurrent use.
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
    /// @brief the channels of each owner with a writer open on the Core.
    std::unordered_map<Owner, std::vector<std::uint32_t>> open;
    /// @brief the time of the frame that each waiting owner waits to send.
    std::unordered_map<Owner, x::telem::Timestamp> waiting;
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
    /// on one of channels. The drainer waits for such a forwarder while its next frame
    /// is later, since the forwarder sends nothing before its earliest mark.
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
            auto at = this->position(owner, x::telem::Timestamp::max());
            if (const auto it = this->waiting.find(owner);
                it != this->waiting.end() && it->second < at)
                at = it->second;
            if (!first || at < *first) first = at;
        }
        return first;
    }
};
}
