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
#include <functional>
#include <memory>
#include <mutex>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "x/cpp/strings/strings.h"

#include "driver/common/common.h"
#include "driver/control/state.h"

namespace driver::arc::blocked {
/// @brief the control state of a channel.
using State = x::control::State<synnax::channel::Key>;

/// @brief tracks the channels of a writer that other writers control, from the mirror
/// of the control state of the Core. Safe for concurrent use.
class Tracker {
    std::shared_ptr<control::States> states;
    x::control::Subject subject;
    std::vector<synnax::channel::Key> channels;
    std::function<void(const std::vector<State> &)> on_change;
    /// @brief guards running and blocked, and orders the calls to on_change.
    std::mutex mu;
    bool running = false;
    std::vector<State> blocked;
    uint64_t listener;
    std::atomic<bool> closed = false;

    /// @brief calls on_change with next when it differs from blocked. Requires mu.
    void update(std::vector<State> next) {
        const auto same = [](const State &a, const State &b) {
            return a.resource == b.resource && a.authority == b.authority &&
                   a.subject == b.subject && a.subject.name == b.subject.name;
        };
        if (std::ranges::equal(next, this->blocked, same)) return;
        this->blocked = std::move(next);
        this->on_change(this->blocked);
    }

    /// @brief checks each channel against the mirror. Requires mu.
    void refresh_locked() {
        if (!this->running) return;
        std::vector<State> next;
        for (const auto key: this->channels)
            if (const auto holder = this->states->holder(key);
                holder.has_value() && holder->subject != this->subject)
                next.push_back(*holder);
        this->update(std::move(next));
    }

    void refresh() {
        std::lock_guard lock(this->mu);
        this->refresh_locked();
    }

public:
    /// @param states the mirror of the control state of the Core.
    /// @param subject the writer whose channels the tracker checks.
    /// @param channels the channels of the writer.
    /// @param on_change receives the state of each channel that another writer
    /// controls, in the order of channels, each time that set changes. An empty set
    /// means no channel is blocked. It runs under a lock that orders the calls, on the
    /// thread of the mirror change or of start and stop, so it must not block.
    Tracker(
        std::shared_ptr<control::States> states,
        x::control::Subject subject,
        std::vector<synnax::channel::Key> channels,
        std::function<void(const std::vector<State> &)> on_change
    ):
        states(std::move(states)),
        subject(std::move(subject)),
        channels(std::move(channels)),
        on_change(std::move(on_change)),
        listener(this->states->watch([this] { this->refresh(); })) {}

    ~Tracker() { this->close(); }

    Tracker(const Tracker &) = delete;
    Tracker &operator=(const Tracker &) = delete;

    /// @brief checks the channels now and on each change of the mirror. Call it when
    /// the writer opens, since the Core gives the writer control at open.
    void start() {
        std::lock_guard lock(this->mu);
        this->running = true;
        this->refresh_locked();
    }

    /// @brief stops checking the channels, and reports an empty set if any channel was
    /// blocked.
    void stop() {
        std::lock_guard lock(this->mu);
        this->running = false;
        this->update({});
    }

    /// @brief stops watching the mirror, and waits for a check in progress.
    void close() {
        if (this->closed.exchange(true)) return;
        this->states->unwatch(this->listener);
    }
};

/// @brief returns the warning for channels that other writers control, or an empty
/// warning when blocked is empty. names holds the name of each blocked channel.
inline common::Warning warning(
    const std::vector<State> &blocked,
    const std::unordered_map<synnax::channel::Key, std::string> &names
) {
    if (blocked.empty()) return {};
    std::vector<std::pair<x::control::Subject, std::vector<std::string>>> holders;
    for (const auto &state: blocked) {
        auto it = std::ranges::find_if(holders, [&state](const auto &h) {
            return h.first == state.subject;
        });
        if (it == holders.end())
            it = holders.insert(holders.end(), {state.subject, {}});
        it->second.push_back(
            names.at(state.resource) + "[" + std::to_string(state.authority) + "]"
        );
    }
    std::vector<std::string> sentences;
    for (const auto &[subject, channels]: holders) {
        const auto holder = subject.name.empty() ? "Another writer" : subject.name;
        sentences.push_back(
            holder + " controls " + x::strings::join(channels, ", ") + "."
        );
    }
    sentences.emplace_back(
        "Release these channels or raise the authority of the task."
    );
    return {
        .message = "Writes blocked",
        .description = x::strings::join(sentences, " "),
    };
}
}
