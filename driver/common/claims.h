// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <format>
#include <string>
#include <unordered_map>

#include "client/cpp/channel/channel.h"
#include "x/cpp/json/json.h"

namespace driver::common {
/// @brief tracks the channels that the entries of a task use, so that no two entries
/// share one.
class ChannelClaims {
    /// @brief the name of the entry that holds each channel.
    std::unordered_map<synnax::channel::Key, std::string> owners;

public:
    /// @brief claims a channel for an entry, accumulating a field error that names the
    /// channel and both entries when another entry holds it.
    /// @param channels the client that retrieves the name of a channel to refuse.
    /// @param parser the parser to add the error to.
    /// @param path the path of the field that binds the channel.
    /// @param key the channel to claim.
    /// @param entry the name of the entry, such as "AIN0".
    /// @returns false when another entry holds the channel.
    bool claim(
        const synnax::channel::Client &channels,
        const x::json::Parser &parser,
        const std::string &path,
        const synnax::channel::Key key,
        const std::string &entry
    ) {
        const auto [owner, claimed] = this->owners.try_emplace(key, entry);
        if (claimed) return true;
        const auto [ch, err] = channels.retrieve(key);
        const auto entries = owner->second == entry
                               ? "Two entries for " + entry
                               : owner->second + " and " + entry + " both";
        parser.field_err(
            path,
            std::format(
                "{} use {}. Give each its own channel, or switch one off, then deploy "
                "the task.",
                entries,
                err ? "one channel" : "channel " + synnax::channel::display_name(ch)
            )
        );
        return false;
    }
};
}
