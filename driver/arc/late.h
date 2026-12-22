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
/// @brief counts the samples of a task with one outcome that the Core did not stream
/// for their time, from the start of the task to its stop. Safe for concurrent use.
class Counter {
    /// @brief the outcome of the samples that it counts.
    synnax::framer::LateOutcome outcome;
    /// @brief false when the task stores no data.
    bool data_saving;
    /// @brief the name of each channel that the task writes.
    std::unordered_map<synnax::channel::Key, std::string> names;
    std::function<void(common::Warning)> on_change;
    /// @brief guards samples, and orders the calls to on_change.
    std::mutex mu;
    /// @brief the late samples of each channel since the start.
    std::map<synnax::channel::Key, std::int64_t> samples;

    [[nodiscard]] std::string name(const synnax::channel::Key key) const {
        const auto name = this->names.find(key);
        return name == this->names.end() ? std::to_string(key) : name->second;
    }

    /// @brief returns the warning after newest. Requires mu.
    [[nodiscard]] common::Warning
    warning(const synnax::framer::LateSamples &newest) const {
        std::vector<std::string> late;
        late.reserve(this->samples.size());
        for (const auto &[key, count]: this->samples)
            late.push_back(this->name(key) + " (" + std::to_string(count) + ")");
        const auto counts = x::strings::join(late, ", ");
        if (this->outcome == synnax::framer::LateOutcome::Old)
            return {
                .message = this->data_saving ? "Old commands stored, not sent on"
                                             : "Old commands not sent on",
                .description =
                    (this->data_saving
                         ? "The Core stored old commands to these channels since the "
                           "start, but did not send them on: "
                         : "The Core did not store or send on old commands to these "
                           "channels since the start: ") +
                    counts +
                    ". Each one was more than 1 s older than a command from another "
                    "source. The last one has the time " +
                    newest.stamp.iso8601() + " on the clock `" +
                    this->name(newest.clock) + "`, " +
                    (newest.last - newest.stamp).to_string() +
                    " before the other command (" + newest.last.iso8601() +
                    "). If it was not old, that clock is behind: check the clocks of the "
                    "Driver and its devices. Hardware on the same Driver as the "
                    "automation can have acted on them already. The automation still "
                    "runs.",
            };
        return {
            .message = "Core left out samples",
            .description = "The Core left out samples of these channels since the "
                           "start: " +
                           counts +
                           ". A sample must have a later time than the one stored "
                           "before it. The last one left out has the time " +
                           newest.stamp.iso8601() + ", and the stored one " +
                           newest.last.iso8601() + ". The automation still runs.",
        };
    }

public:
    /// @param outcome the outcome of the samples to count.
    /// @param data_saving false when the task stores no data.
    /// @param names the name of each channel that the task writes.
    /// @param on_change receives the warning each time that it counts samples, and an
    /// empty one on reset. It runs under a lock that orders the calls, so it must not
    /// block.
    Counter(
        const synnax::framer::LateOutcome outcome,
        const bool data_saving,
        std::unordered_map<synnax::channel::Key, std::string> names,
        std::function<void(common::Warning)> on_change
    ):
        outcome(outcome),
        data_saving(data_saving),
        names(std::move(names)),
        on_change(std::move(on_change)) {}

    /// @brief counts the samples of late when they have the outcome of the counter. An
    /// entry with no data channel counts for its clock.
    /// @returns true when it counted them.
    bool add(const synnax::framer::LateSamples &late) {
        if (late.outcome != this->outcome) return false;
        std::lock_guard lock(this->mu);
        if (late.keys.empty()) this->samples[late.clock] += late.samples;
        for (const auto key: late.keys)
            this->samples[key] += late.samples;
        this->on_change(this->warning(late));
        return true;
    }

    /// @brief forgets the samples counted so far, and clears the warning.
    void reset() {
        std::lock_guard lock(this->mu);
        if (this->samples.empty()) return;
        this->samples.clear();
        this->on_change({});
    }
};
}
