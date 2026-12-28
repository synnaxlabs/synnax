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
#include <map>
#include <set>
#include <utility>
#include <vector>

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

#include "driver/codec/json.h"
#include "driver/common/input.h"

namespace synnax {
class Synnax;
}

namespace driver::icd {
/// @returns the settings of a request that sends wm, a message of ic: the layout of the
/// message and the value of each open field. Null when ic does not have the message.
[[nodiscard]] x::json::json
settings_of(const synnax::icd::ICD &ic, const synnax::icd::WriteMessage &wm);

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

    /// @returns the input of each binding of entries, in binding order. Its settings
    /// hold no device and no request. Skips a binding whose channel channels does not
    /// hold.
    /// @tparam Entry holds the key of its ICD in icd, and the messages that it reads in
    /// messages.
    template<typename Entry>
    [[nodiscard]] std::vector<common::Input>
    inputs_of(const std::vector<Entry> &entries) const {
        std::vector<common::Input> out;
        out.reserve(this->channels.size());
        for (const auto &entry: entries) {
            const auto ic = std::ranges::find_if(this->icds, [&](const auto &i) {
                return entry.icd == i.key;
            });
            for (const auto &rm: entry.messages)
                for (const auto &b: rm.bindings) {
                    const auto it = this->channels.find(b.channel);
                    if (it == this->channels.end()) continue;
                    auto &input = out.emplace_back(
                        common::Input{.ch = it->second, .scale = b.scale, .raw = b.raw}
                    );
                    if (ic != this->icds.end())
                        input.settings = field_settings(*ic, rm.message, b.field);
                }
        }
        return out;
    }

private:
    /// @returns the settings of an input that reads a field of a message of ic, or null
    /// when ic does not have the message.
    static x::json::json field_settings(
        const synnax::icd::ICD &ic,
        const synnax::icd::MessageKey &message,
        const synnax::icd::FieldKey &field
    );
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
