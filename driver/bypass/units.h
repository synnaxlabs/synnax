// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <optional>
#include <unordered_map>
#include <utility>

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/unit/unit.h"

namespace driver::bypass {
/// @brief gives the frames of the bus to one reader in the units that the reader reads.
/// The Core does the same for the frames that pass through it. Not safe for concurrent
/// use.
class UnitReader {
    /// @brief how the samples of one unit of a channel reach the reader.
    struct Step {
        /// @brief the unit that the samples are in.
        synnax::channel::Unit from;
        /// @brief true when the samples are in the unit of the reader after conversion.
        bool reaches = false;
        /// @brief true when the writer names no unit for a channel that had one, and
        /// the reader reads in a unit.
        bool none = false;
        /// @brief the conversion, or std::nullopt when the numbers stay the same.
        std::optional<x::unit::Conversion> conversion;
    };

    /// @brief the unit that the reader reads each channel in.
    synnax::framer::Units units;
    /// @brief the last step of each channel. A channel changes its unit seldom.
    std::unordered_map<synnax::channel::Key, Step> steps;

    static Step
    step(const synnax::channel::Unit &from, const synnax::channel::Unit &to) {
        Step out{.from = from};
        if (from.text.empty() || to.text.empty()) {
            out.none = from.key != 0 && from.text.empty() && !to.text.empty();
            return out;
        }
        if (from.text == to.text) {
            out.reaches = true;
            return out;
        }
        const auto *source = x::unit::find(from.text);
        const auto *target = x::unit::find(to.text);
        if (source == nullptr || target == nullptr) return out;
        out.conversion = x::unit::Conversion::between(*source, *target);
        out.reaches = out.conversion.has_value();
        return out;
    }

    /// @brief gives a reader from before its channel had a unit the first unit of the
    /// channel, which says what the numbers of the reader already were.
    static void
    settle(synnax::channel::Unit &reader, const synnax::channel::Unit &written) {
        if (reader.key != 0 || !reader.text.empty()) return;
        if (written.first_text.empty()) return;
        reader.key = written.first_key;
        reader.text = written.first_text;
    }

public:
    explicit UnitReader(synnax::framer::Units units): units(std::move(units)) {}

    /// @brief converts each series of frame that its writer wrote in another unit than
    /// the reader reads, into a new buffer, since the readers of the bus share one. A
    /// reader from before the channel had a unit reads in the first unit of the
    /// channel. Samples that do not convert stay as they are, with the key of their own
    /// unit. So do samples of a channel that lost its unit, or that the writer does not
    /// name, but with UNKNOWN_KEY, since the reader can have loaded the channel before
    /// that.
    /// @param written the units that the writer of frame names.
    void convert(x::telem::Frame &frame, const synnax::framer::Units &written) {
        if (this->units.empty()) return;
        for (std::size_t i = 0; i < frame.size(); i++) {
            const auto channel = frame.channels->at(i);
            const auto to = this->units.find(channel);
            if (to == this->units.end()) continue;
            auto &series = frame.series->at(i);
            if (!x::unit::measures(series.data_type())) {
                series.unit_key = to->second.key;
                continue;
            }
            const auto from = written.find(channel);
            if (from == written.end()) {
                if (!to->second.text.empty()) series.unit_key = x::unit::UNKNOWN_KEY;
                continue;
            }
            settle(to->second, from->second);
            if (from->second.key == to->second.key &&
                (!to->second.named() || from->second.text == to->second.text))
                continue;
            auto known = this->steps.find(channel);
            if (known == this->steps.end() || known->second.from != from->second)
                known = this->steps
                            .insert_or_assign(channel, step(from->second, to->second))
                            .first;
            const auto &next = known->second;
            if (next.none) series.unit_key = x::unit::UNKNOWN_KEY;
            if (!next.reaches) continue;
            if (next.conversion.has_value()) series = next.conversion->series(series);
            series.unit_key = to->second.key;
        }
    }
};
}
