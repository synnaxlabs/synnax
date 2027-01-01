// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "client/cpp/arc/types.gen.h"
#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/unit/unit.h"

#include "arc/cpp/runtime/runtime.h"
#include "arc/cpp/stl/channels/state.h"
#include "arc/cpp/types/types.h"
#include "driver/common/units.h"

namespace driver::arc {
/// @brief the unit that a program takes each of its channels in.
using UnitUses = std::vector<synnax::channel::UnitUse>;

/// @brief returns retrieve with each digest in the unit that uses names for its
/// channel. A channel that uses does not name keeps the unit that it has now.
inline decltype(::arc::runtime::Config::retrieve_channels) with_units(
    decltype(::arc::runtime::Config::retrieve_channels) retrieve,
    const UnitUses &uses
) {
    std::unordered_map<::arc::types::ChannelKey, synnax::channel::UnitKey> units;
    for (const auto &use: uses)
        units.emplace(use.channel, use.unit);
    return [retrieve = std::move(retrieve), units = std::move(units)](
               const std::vector<::arc::types::ChannelKey> &keys
           ) -> std::pair<std::vector<::arc::stl::channels::Digest>, x::errors::Error> {
        auto [digests, err] = retrieve(keys);
        if (err) return {{}, err};
        for (auto &d: digests)
            if (const auto it = units.find(d.key); it != units.end())
                d.use_unit(it->second);
        return {std::move(digests), x::errors::NIL};
    };
}

/// @brief gives each of channels the first unit that uses names for it. A channel that
/// uses does not name keeps the unit that it has now.
inline void
use_units(std::vector<synnax::channel::Channel> &channels, const UnitUses &uses) {
    std::unordered_map<synnax::channel::Key, synnax::channel::UnitKey> units;
    for (const auto &use: uses)
        units.emplace(use.channel, use.unit);
    for (auto &ch: channels) {
        const auto it = units.find(ch.key);
        if (it == units.end()) continue;
        ch.unit_key = it->second;
        ch.unit.clear();
        if (!ch.units.has_value()) continue;
        if (const auto text = ch.units->find(ch.unit_key); text != ch.units->end())
            ch.unit = text->second;
    }
}

/// @brief names the unit that a program writes each of channels in, so its writer keeps
/// that unit on every open.
/// @param cfg the writer config to name the units in.
/// @param channels the channels of the writer, in the units of uses.
/// @param uses the units of the program. One of them can have lost its text since, and
/// the samples then have no unit, and not the one that the channel has now.
inline void name_units(
    synnax::framer::WriterConfig &cfg,
    const std::vector<synnax::channel::Channel> &channels,
    const UnitUses &uses
) {
    const std::unordered_set keys(cfg.channels.begin(), cfg.channels.end());
    std::unordered_set<synnax::channel::Key> used;
    for (const auto &use: uses)
        if (keys.contains(use.channel)) used.insert(use.channel);
    for (const auto &ch: channels) {
        if (!used.contains(ch.key)) continue;
        const auto unit = common::written_unit_of(ch);
        // The entry of key 0 stays when it loses its text. A channel that never had one
        // is not named, so that the Core refuses a first unit while the writer is open.
        const bool lost = !unit.first_text.empty() && ch.units.has_value() &&
                          ch.units->contains(0);
        if (unit.key != 0 || lost) cfg.units.try_emplace(ch.key, unit);
    }
    common::name_units(cfg, channels);
}

/// @brief returns the units in which to stream channels for an automation that takes
/// its channels in the units of uses, and for the calculations that it reads. Each
/// program converts from the one unit that a channel streams in. Whole numbers stream
/// in the unit that they have now, since one that goes to another unit and back can
/// come out one too low.
inline UnitUses streamed_units(
    const std::vector<synnax::channel::Channel> &channels,
    const UnitUses &uses,
    const std::vector<synnax::arc::Calculation> &calculations
) {
    UnitUses streamed;
    for (const auto &ch: channels)
        if (!ch.unit.empty() && x::unit::measures(ch.data_type) &&
            ch.data_type != x::telem::FLOAT32_T && ch.data_type != x::telem::FLOAT64_T)
            streamed.push_back({.channel = ch.key, .unit = ch.unit_key});
    streamed.insert(streamed.end(), uses.begin(), uses.end());
    for (const auto &c: calculations)
        streamed.insert(streamed.end(), c.program_units.begin(), c.program_units.end());
    return streamed;
}
}
