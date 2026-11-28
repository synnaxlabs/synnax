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
#include <functional>
#include <map>
#include <memory>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "x/cpp/strings/strings.h"

#include "driver/common/common.h"
#include "driver/control/state.h"
#include "driver/pipeline/acquisition.h"

namespace driver::arc::blocked {
/// @brief the control state of a channel.
using State = x::control::State<synnax::channel::Key>;

/// @brief tracks the channels whose last write another writer blocked. Not safe for
/// concurrent use.
class Tracker {
    std::shared_ptr<control::States> states;
    std::function<void(const std::vector<State> &)> on_change;
    std::map<synnax::channel::Key, State> channels;

    void notify() {
        std::vector<State> blocked;
        blocked.reserve(this->channels.size());
        for (const auto &[_, state]: this->channels)
            blocked.push_back(state);
        this->on_change(blocked);
    }

public:
    /// @param states the mirror of the control state of the Core.
    /// @param on_change receives the state of each blocked channel, in key order, each
    /// time that set changes. An empty set means no channel is blocked.
    Tracker(
        std::shared_ptr<control::States> states,
        std::function<void(const std::vector<State> &)> on_change
    ):
        states(std::move(states)), on_change(std::move(on_change)) {}

    /// @brief records a write of fr by subject.
    void wrote(const x::telem::Frame &fr, const x::control::Subject &subject) {
        const auto denied = this->states->denied(fr, subject);
        if (denied.empty() && this->channels.empty()) return;
        bool changed = false;
        for (auto [key, _]: fr)
            if (std::ranges::none_of(denied, [key](const State &s) {
                    return s.resource == key;
                }))
                changed |= this->channels.erase(key) > 0;
        for (const auto &state: denied) {
            const auto it = this->channels.find(state.resource);
            if (it != this->channels.end() && it->second.subject == state.subject &&
                it->second.subject.name == state.subject.name)
                continue;
            this->channels.insert_or_assign(state.resource, state);
            changed = true;
        }
        if (changed) this->notify();
    }

    /// @brief forgets every blocked channel.
    void reset() {
        if (this->channels.empty()) return;
        this->channels.clear();
        this->notify();
    }
};

/// @brief a writer factory whose writers record each write in a Tracker.
class WriterFactory final : public pipeline::WriterFactory {
    class Writer final : public pipeline::Writer {
        std::unique_ptr<pipeline::Writer> internal;
        std::shared_ptr<Tracker> tracker;
        x::control::Subject subject;

    public:
        Writer(
            std::unique_ptr<pipeline::Writer> internal,
            std::shared_ptr<Tracker> tracker,
            x::control::Subject subject
        ):
            internal(std::move(internal)),
            tracker(std::move(tracker)),
            subject(std::move(subject)) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            if (auto err = this->internal->write(fr)) return err;
            this->tracker->wrote(fr, this->subject);
            return x::errors::NIL;
        }

        x::errors::Error rewrite(const x::telem::Frame &fr) override {
            if (auto err = this->internal->rewrite(fr)) return err;
            this->tracker->wrote(fr, this->subject);
            return x::errors::NIL;
        }

        x::errors::Error set_authority(const pipeline::Authorities &a) override {
            return this->internal->set_authority(a);
        }

        x::errors::Error close() override { return this->internal->close(); }
    };

    std::shared_ptr<pipeline::WriterFactory> internal;
    std::shared_ptr<Tracker> tracker;

public:
    WriterFactory(
        std::shared_ptr<pipeline::WriterFactory> internal,
        std::shared_ptr<Tracker> tracker
    ):
        internal(std::move(internal)), tracker(std::move(tracker)) {}

    std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error>
    open_writer(const synnax::framer::WriterConfig &config) override {
        auto [writer, err] = this->internal->open_writer(config);
        if (err) return {nullptr, err};
        return {
            std::make_unique<Writer>(std::move(writer), this->tracker, config.subject),
            x::errors::NIL,
        };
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
        it->second.push_back(names.at(state.resource));
    }
    std::vector<std::string> sentences;
    for (const auto &[subject, channels]: holders) {
        const auto holder = subject.name.empty() ? "Another writer" : subject.name;
        sentences.push_back(
            holder + " controls " + x::strings::join(channels, ", ") + "."
        );
    }
    sentences.emplace_back(
        "The task cannot write to these channels until it gets control."
    );
    return {
        .message = "Writes blocked",
        .description = x::strings::join(sentences, " "),
    };
}
}
