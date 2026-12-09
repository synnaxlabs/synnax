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
#include <vector>

#include "x/cpp/telem/telem.h"

namespace driver::spool {
/// @brief orders the frames and authority changes that the Core did not take, across
/// the writers of one Driver that share channels. Each one is a mark: a channel, the
/// time of its first frame on that channel, and the owner that sends it. A writer
/// sends a frame or a change for a channel only once no other owner has a mark on the
/// channel with an earlier time, so the Core gets each channel in time order. Safe for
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
        std::uint32_t channel;
        x::telem::TimeStamp time;
    };

    mutable std::mutex mu;
    std::condition_variable cv;
    std::vector<Mark> marks;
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

    /// @brief true when an owner other than owner has a mark on channel before time.
    /// Requires mu.
    [[nodiscard]] bool earlier(
        const Owner owner,
        const std::uint32_t channel,
        const x::telem::TimeStamp time
    ) const {
        return std::ranges::any_of(this->marks, [&](const Mark &m) {
            return m.owner != owner && m.channel == channel && m.time < time;
        });
    }

public:
    /// @returns a new owner.
    Owner owner() {
        std::lock_guard lock(this->mu);
        return this->next_owner++;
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

    /// @brief gives the marks of the segment key to owner.
    void give(const std::uint64_t key, const Owner owner) {
        std::lock_guard lock(this->mu);
        for (auto &m: this->marks)
            if (m.kind == Kind::SEGMENT && m.id == key) m.owner = owner;
        this->changed();
    }

    /// @brief removes the marks of the segment key.
    void remove_segment(const std::uint64_t key) {
        this->remove_if([key](const Mark &m) {
            return m.kind == Kind::SEGMENT && m.id == key;
        });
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
    [[nodiscard]] bool blocked(
        const Owner owner,
        const std::vector<std::uint32_t> &channels,
        const x::telem::TimeStamp time
    ) const {
        if (this->empty()) return false;
        std::lock_guard lock(this->mu);
        return std::ranges::any_of(channels, [&](const std::uint32_t ch) {
            return this->earlier(owner, ch, time);
        });
    }

    /// @returns true when another owner has a mark on one of channels before the first
    /// mark of owner on that channel. A channel without a mark of owner compares with
    /// now.
    [[nodiscard]] bool blocked_open(
        const Owner owner,
        const std::vector<std::uint32_t> &channels,
        const x::telem::TimeStamp now
    ) const {
        if (this->empty()) return false;
        std::lock_guard lock(this->mu);
        return std::ranges::any_of(channels, [&](const std::uint32_t ch) {
            auto first = now;
            for (const auto &m: this->marks)
                if (m.owner == owner && m.channel == ch && m.time < first)
                    first = m.time;
            return this->earlier(owner, ch, first);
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
            std::uint64_t seen;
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
