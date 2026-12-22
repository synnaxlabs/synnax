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
/// @brief names the data type of each channel of cfg to be the type it has in
/// channels, so the writer keeps those types on every open, after a channel edit too.
/// A type that cfg already names stays, and an index takes its own type.
/// @param cfg the writer config to name the types in.
/// @param channels the channels of the task, in the types that the task reads them.
inline void name_data_types(
    synnax::framer::WriterConfig &cfg,
    const std::vector<synnax::channel::Channel> &channels
) {
    const std::unordered_set keys(cfg.channels.begin(), cfg.channels.end());
    for (const auto &ch: channels)
        if (!ch.is_index && keys.contains(ch.key))
            cfg.data_types.try_emplace(ch.key, ch.data_type);
}
}
