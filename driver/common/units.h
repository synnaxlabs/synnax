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
#include <unordered_set>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/task/task.h"
#include "x/cpp/unit/unit.h"

namespace driver::common {
/// @returns the unit that ch has now, with the first unit it had.
inline synnax::channel::Unit unit_of(const synnax::channel::Channel &ch) {
    synnax::channel::Unit unit{.key = ch.unit_key, .text = ch.unit};
    if (!ch.units.has_value()) return unit;
    for (const auto &[key, text]: *ch.units) {
        if (text.empty()) continue;
        if (!unit.first_text.empty() && unit.first_key < key) continue;
        unit.first_key = key;
        unit.first_text = text;
    }
    return unit;
}

/// @brief returns the unit that each of channels has now. A stream that names them
/// reads the same numbers on every open, after a person changes a unit too.
inline synnax::framer::Units
units_of(const std::vector<synnax::channel::Channel> &channels) {
    synnax::framer::Units units;
    units.reserve(channels.size());
    for (const auto &ch: channels)
        units.emplace(ch.key, unit_of(ch));
    return units;
}

/// @brief names the unit of each channel of cfg to be the unit it has in channels, so
/// the writer keeps those units on every open, after a person changes a unit too. A
/// unit that cfg already names stays. A channel with no unit stays unnamed: nobody
/// knows the unit of its samples, so the Core refuses a new one while the writer has it
/// open.
/// @param cfg the writer config to name the units in.
/// @param channels the channels of the task.
inline void name_units(
    synnax::framer::WriterConfig &cfg,
    const std::vector<synnax::channel::Channel> &channels
) {
    const std::unordered_set keys(cfg.channels.begin(), cfg.channels.end());
    for (const auto &ch: channels)
        if (!ch.unit.empty() && keys.contains(ch.key))
            cfg.units.try_emplace(ch.key, unit_of(ch));
}

/// @brief names the unit that task states for each of channels, such as the scaled unit
/// of its scale. It replaces the unit that the channel has now: after an edit of a
/// scale, a restarted task works in the new unit before the next deploy moves the
/// channel, and an output takes its commands in the unit of its hardware.
inline void state_units(
    synnax::framer::Units &units,
    const std::vector<synnax::channel::Key> &channels,
    const synnax::task::Task &task
) {
    if (!task.channel_slots.has_value()) return;
    const std::unordered_set keys(channels.begin(), channels.end());
    for (const auto &slot: *task.channel_slots) {
        if (slot.unit.empty() || !slot.channel.has_value()) continue;
        if (!keys.contains(*slot.channel)) continue;
        auto &unit = units[*slot.channel];
        // Key 0 is also the first unit of a channel, so only the text is sure.
        unit.key = slot.unit_key == 0 ? x::unit::NAMED_KEY : slot.unit_key;
        unit.text = slot.unit;
    }
}

/// @returns true when samples with the unit key sample are numbers in unit. Samples
/// whose unit nobody knows pass.
inline bool
is_in(const synnax::channel::Unit &unit, const synnax::channel::UnitKey sample) {
    if (unit.text.empty() || sample == unit.key || sample == x::unit::UNKNOWN_KEY)
        return true;
    // A channel created with a unit has it as key 0.
    return sample == 0 && (unit.first_key != 0 || unit.first_text.empty() ||
                           unit.first_text == unit.text);
}
}
