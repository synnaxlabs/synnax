// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <map>
#include <set>
#include <utility>
#include <vector>

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/codec/json.h"
#include "driver/common/input.h"

namespace synnax {
class Synnax;
}

namespace driver::icd {
/// @brief Resources holds the ICDs, channels, and enumerations that the messages of a
/// task use.
struct Resources {
    /// @brief icds holds each ICD that exists, in no set order.
    std::vector<synnax::icd::ICD> icds;
    /// @brief channels holds each channel that exists, by key.
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;
    /// @brief enumerations holds each enumeration that a field of icds links and that
    /// exists, by key.
    codec::Enumerations enumerations;

    /// @returns the channel of each key in keys, in key order. A key that channels
    /// does not hold gives a channel with only that key.
    [[nodiscard]] std::vector<synnax::channel::Channel>
    channels_of(const std::set<synnax::channel::Key> &keys) const {
        std::vector<synnax::channel::Channel> out;
        out.reserve(keys.size());
        for (const auto key: keys) {
            const auto it = this->channels.find(key);
            out.push_back(
                it != this->channels.end() ? it->second
                                           : synnax::channel::Channel{.key = key}
            );
        }
        return out;
    }

    /// @returns the channel, the scale, and the raw readings of each binding of
    /// entries, in binding order. Skips a binding whose channel channels does not hold.
    /// @tparam Entry holds the messages that it reads in messages.
    template<typename Entry>
    [[nodiscard]] std::vector<common::Input>
    inputs_of(const std::vector<Entry> &entries) const {
        std::vector<common::Input> out;
        out.reserve(this->channels.size());
        for (const auto &entry: entries)
            for (const auto &rm: entry.messages)
                for (const auto &b: rm.bindings)
                    if (const auto it = this->channels.find(b.channel);
                        it != this->channels.end())
                        out.push_back(
                            {.ch = it->second, .scale = b.scale, .raw = b.raw}
                        );
        return out;
    }
};

/// @brief retrieves the ICDs and channels with the given keys, and the enumerations
/// that the fields of the ICDs link. It skips a key with no ICD, channel, or
/// enumeration, so that the caller can name the one it lacks.
/// @param client the client to retrieve with.
/// @param icds the keys of the ICDs to retrieve.
/// @param channels the keys of the channels to retrieve.
/// @returns the error of a failed retrieve.
[[nodiscard]] std::pair<Resources, x::errors::Error> retrieve(
    const synnax::Synnax &client,
    const std::set<synnax::icd::Key> &icds,
    const std::set<synnax::channel::Key> &channels
);
}
