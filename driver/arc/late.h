// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <functional>
#include <map>
#include <mutex>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/framer/framer.h"
#include "x/cpp/strings/strings.h"

#include "driver/common/common.h"

namespace driver::arc::late {
/// @brief counts the samples of a task that the Core did not stream for their time,
/// from the start of the task to its stop. One warning holds both outcomes, so that
/// neither hides the other. Safe for concurrent use.
class Counter {
    /// @brief the late samples with one outcome.
    struct Counts {
        /// @brief the late samples of each channel since the start.
        std::map<synnax::channel::Key, std::int64_t> samples;
        /// @brief the last write that had late samples.
        synnax::framer::LateSamples newest;
    };

    /// @brief false when the task stores no data.
    bool data_saving;
    /// @brief the name of each channel that the task writes.
    std::unordered_map<synnax::channel::Key, std::string> names;
    std::function<void(common::Warning)> on_change;
    /// @brief guards left_out and old, and orders the calls to on_change.
    std::mutex mu;
    /// @brief the samples that the Core did not store.
    Counts left_out;
    /// @brief the old commands that the Core did not send on.
    Counts old;

    [[nodiscard]] std::string name(const synnax::channel::Key key) const {
        const auto name = this->names.find(key);
        return name == this->names.end() ? std::to_string(key) : name->second;
    }

    /// @brief returns the name of each channel of counts with its count.
    [[nodiscard]] std::string describe(const Counts &counts) const {
        std::vector<std::string> late;
        late.reserve(counts.samples.size());
        for (const auto &[key, count]: counts.samples)
            late.push_back(this->name(key) + " (" + std::to_string(count) + ")");
        return x::strings::join(late, ", ");
    }

    /// @brief describes the old commands. Requires mu.
    [[nodiscard]] std::string describe_old() const {
        const auto &newest = this->old.newest;
        return (this->data_saving
                    ? "The Core stored old commands to these channels since the start, "
                      "but did not send them on: "
                    : "The Core did not store or send on old commands to these channels "
                      "since the start: ") +
               this->describe(this->old) +
               ". Each one was more than 1 s older than a command from another source. "
               "The last one has the time " +
               newest.stamp.iso8601() + " on the clock `" + this->name(newest.clock) +
               "`, " + (newest.last - newest.stamp).to_string() +
               " before the other command (" + newest.last.iso8601() +
               "). If it was not old, that clock is behind: check the clocks of the "
               "Driver and its devices. Hardware on the same Driver as the automation "
               "can have acted on them already. ";
    }

    /// @brief describes the samples that the Core left out. Requires mu.
    [[nodiscard]] std::string describe_left_out() const {
        const auto &newest = this->left_out.newest;
        return "The Core left out samples of these channels since the start: " +
               this->describe(this->left_out) +
               ". A sample must have a later time than the one stored before it. The "
               "last one left out has the time " +
               newest.stamp.iso8601() + ", and the stored one " +
               newest.last.iso8601() + ". ";
    }

    /// @brief returns the warning for the samples since the start. The old commands
    /// come first, since hardware can have acted on them. Requires mu, and a late
    /// sample.
    [[nodiscard]] common::Warning warning() const {
        common::Warning warning{.message = "Core left out samples"};
        if (!this->old.samples.empty()) {
            warning.message = this->data_saving ? "Old commands stored, not sent on"
                                                : "Old commands not sent on";
            warning.description = this->describe_old();
        }
        if (!this->left_out.samples.empty())
            warning.description += this->describe_left_out();
        warning.description += "The automation still runs.";
        return warning;
    }

public:
    /// @param data_saving false when the task stores no data.
    /// @param names the name of each channel that the task writes.
    /// @param on_change receives the warning each time that it counts samples, and an
    /// empty one on clear. It runs under a lock that orders the calls, so it must not
    /// block.
    Counter(
        const bool data_saving,
        std::unordered_map<synnax::channel::Key, std::string> names,
        std::function<void(common::Warning)> on_change
    ):
        data_saving(data_saving),
        names(std::move(names)),
        on_change(std::move(on_change)) {}

    /// @brief counts the samples of late. An entry with no data channel counts for its
    /// clock.
    /// @returns false when it does not know the outcome of late, and then counts none.
    bool add(const synnax::framer::LateSamples &late) {
        Counts *counts = nullptr;
        if (late.outcome == synnax::framer::LateOutcome::LeftOut)
            counts = &this->left_out;
        else if (late.outcome == synnax::framer::LateOutcome::Old)
            counts = &this->old;
        else
            return false;
        std::lock_guard lock(this->mu);
        if (late.keys.empty()) counts->samples[late.clock] += late.samples;
        for (const auto key: late.keys)
            counts->samples[key] += late.samples;
        counts->newest = late;
        this->on_change(this->warning());
        return true;
    }

    /// @brief forgets the samples counted so far, and clears the warning.
    void clear() {
        std::lock_guard lock(this->mu);
        if (this->left_out.samples.empty() && this->old.samples.empty()) return;
        this->left_out = {};
        this->old = {};
        this->on_change({});
    }
};
}
