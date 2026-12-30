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
#include <cstddef>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/framer/framer.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"

#include "driver/common/data_types.h"
#include "driver/common/input.h"
#include "driver/common/units.h"

namespace driver::common {
/// @brief adds the channels that save readings to cfg. Each joins the time group of the
/// input that it saves the readings of.
/// @param cfg the writer config, which already names the channel of each input.
/// @param inputs the inputs of the task.
inline void
add_raw_channels(synnax::framer::WriterConfig &cfg, const std::vector<Input> &inputs) {
    for (const auto &in: inputs) {
        if (!in.raw_ch.has_value()) continue;
        const auto &raw = *in.raw_ch;
        cfg.channels.push_back(raw.key);
        name_data_types(cfg, {raw});
        name_units(cfg, {raw});
        if (raw.is_virtual) continue;
        for (auto &group: cfg.time_groups)
            if (std::ranges::find(group, in.ch.key) != group.end()) {
                group.push_back(raw.key);
                break;
            }
    }
}

/// @brief copies readings into the channels that save them.
class RawCopier {
    /// @brief holds the channel that saves the readings of an input, by the key of the
    /// channel of the input.
    std::unordered_map<synnax::channel::Key, synnax::channel::Channel> channels;

    /// @brief returns a copy of readings in the data type dt, which bind_raw_channels
    /// checked against them.
    static x::telem::Series
    copy_as(const x::telem::Series &readings, const x::telem::DataType &dt) {
        if (readings.data_type() == dt) return readings.deep_copy();
        if (readings.data_type() == x::telem::FLOAT64_T)
            return x::telem::saturate(readings, dt).first;
        return x::telem::convert(readings, dt).first;
    }

public:
    /// @param inputs the inputs of a task. The copier skips an input that does not save
    /// its readings.
    explicit RawCopier(const std::vector<Input> &inputs) {
        for (const auto &in: inputs)
            if (in.raw_ch.has_value()) this->channels.emplace(in.ch.key, *in.raw_ch);
    }

    /// @brief adds to fr a copy of each series of readings that a channel saves. Call
    /// it before anything changes the readings.
    void copy(x::telem::Frame &fr) const {
        if (this->channels.empty()) return;
        const auto n = fr.size();
        for (std::size_t i = 0; i < n; i++) {
            const auto raw = this->channels.find(fr.channels->at(i));
            if (raw == this->channels.end()) continue;
            fr.emplace(
                raw->second.key,
                copy_as(fr.series->at(i), raw->second.data_type)
            );
        }
    }
};
}
