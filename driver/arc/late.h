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
#include <array>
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
/// @brief counts the samples of a task that the Core did not both store and stream, for
/// their time, from the start of the task to its stop. One warning holds every outcome,
/// so that none hides another. Safe for concurrent use.
class Counter {
    using Outcome = synnax::framer::LateOutcome;

    /// @brief the outcomes in the order of the warning. Commands that did not act come
    /// first.
    static constexpr std::array OUTCOMES{
        Outcome::Old,
        Outcome::LeftOut,
        Outcome::DataOnClock,
        Outcome::FutureStored,
        Outcome::NotCommand,
    };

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
    /// @brief guards counts, and orders the calls to on_change.
    std::mutex mu;
    /// @brief the late samples with each outcome since the start.
    std::map<Outcome, Counts> counts;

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

    [[nodiscard]] std::string describe_old(const Counts &old) const {
        const auto &newest = old.newest;
        return (this->data_saving
                    ? "The Core stored old commands to these channels since the start, "
                      "but did not send them on: "
                    : "The Core did not store or send on old commands to these channels "
                      "since the start: ") +
               this->describe(old) +
               ". Each one was more than 1 s older than a command from another source. "
               "The last one has the time " +
               newest.stamp.iso8601() + " on the clock `" + this->name(newest.clock) +
               "`, " + (newest.last - newest.stamp).to_string() +
               " before the other command (" + newest.last.iso8601() +
               "). If it was not old, that clock is behind: check the clocks of the "
               "Driver and its devices. Hardware on the same Driver as the automation "
               "can have acted on them already. ";
    }

    [[nodiscard]] std::string describe_left_out(const Counts &left_out) const {
        const auto &newest = left_out.newest;
        return "The Core left out samples of these channels since the start: " +
               this->describe(left_out) +
               ". A sample must have a later time than the one stored before it. The "
               "last one left out has the time " +
               newest.stamp.iso8601() + ", and the stored one " +
               newest.last.iso8601() + ". ";
    }

    /// @brief describes samples that the Core sent live and did not store because of
    /// cause.
    [[nodiscard]] std::string
    describe_not_stored(const Counts &not_stored, const std::string &cause) const {
        return "The Core sent these samples live, but they are not in the history: " +
               this->describe(not_stored) + ". " + cause + " ";
    }

    [[nodiscard]] std::string explain(const Outcome outcome, const Counts &late) const {
        switch (outcome) {
            case Outcome::Old:
                return this->describe_old(late);
            case Outcome::LeftOut:
                return this->describe_left_out(late);
            case Outcome::DataOnClock:
                return this->describe_not_stored(
                    late,
                    "Their index also times data, and Synnax never changes the time of "
                    "data. Give each command channel an index of its own."
                );
            case Outcome::FutureStored:
                return this->describe_not_stored(
                    late,
                    "A sample from the future (" + late.newest.last.iso8601() +
                        ") is stored on the channel already. Check the clocks of the "
                        "Driver and its devices."
                );
            case Outcome::NotCommand:
                return this->describe_not_stored(
                    late,
                    "The Core does not know this channel as a command, so it did not "
                    "change the time. To store late samples, command it from a "
                    "schematic or a hardware write task, then restart the automation."
                );
        }
        return "";
    }

    [[nodiscard]] std::string title(const Outcome outcome) const {
        if (outcome == Outcome::LeftOut) return "Core left out samples";
        if (outcome != Outcome::Old) return "Samples not in the history";
        return this->data_saving ? "Old commands stored, not sent on"
                                 : "Old commands not sent on";
    }

    /// @brief returns the warning for the samples since the start. Requires mu, and a
    /// late sample.
    [[nodiscard]] common::Warning warning() const {
        common::Warning warning;
        for (const auto outcome: OUTCOMES) {
            const auto late = this->counts.find(outcome);
            if (late == this->counts.end()) continue;
            if (warning.message.empty()) warning.message = this->title(outcome);
            warning.description += this->explain(outcome, late->second);
        }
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
        if (std::ranges::find(OUTCOMES, late.outcome) == OUTCOMES.end()) return false;
        std::lock_guard lock(this->mu);
        auto &[samples, newest] = this->counts[late.outcome];
        if (late.keys.empty()) samples[late.clock] += late.samples;
        for (const auto key: late.keys)
            samples[key] += late.samples;
        newest = late;
        this->on_change(this->warning());
        return true;
    }

    /// @brief forgets the samples counted so far, and clears the warning.
    void clear() {
        std::lock_guard lock(this->mu);
        if (this->counts.empty()) return;
        this->counts.clear();
        this->on_change({});
    }
};
}
