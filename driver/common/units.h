// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <unordered_set>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"

namespace driver::common {
/// @returns the unit that ch has now.
inline synnax::channel::Unit unit_of(const synnax::channel::Channel &ch) {
    return {.key = ch.unit_key, .text = ch.unit};
}

/// @returns the unit that ch has now, with the first unit it had.
inline synnax::channel::Unit written_unit_of(const synnax::channel::Channel &ch) {
    auto unit = unit_of(ch);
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
            cfg.units.try_emplace(ch.key, written_unit_of(ch));
}
}
