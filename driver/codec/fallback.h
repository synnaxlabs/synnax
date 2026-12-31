// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <functional>
#include <optional>
#include <set>
#include <string>

#include "x/cpp/errors/errors.h"

namespace driver::codec {
/// @brief Fallback picks the message of a payload that no identifier, prefix, or match
/// rule of a decoder claims. With one message that has no rule, the payload belongs to
/// that message. With two or more, each must be the reply of a request, and the payload
/// belongs to the reply that the request waits for, or to no message.
class Fallback {
    /// @brief first is the first message with no rule.
    std::optional<std::size_t> first;
    /// @brief shared is true when two or more messages have no rule.
    bool shared = false;

public:
    /// @brief adds message i, which has no rule.
    /// @param replies the messages with no rule that a request names as its reply.
    /// @param name returns the name of a message.
    /// @param rule names the rule, such as "identifier".
    /// @returns CONFIG_ERROR when i is the second or a later message with no rule, and
    /// replies does not hold both it and the first.
    x::errors::Error
    add(std::size_t i,
        const std::set<std::size_t> &replies,
        const std::function<std::string(std::size_t)> &name,
        const std::string &rule);

    /// @returns the message of a payload that no rule claims: reply when it is not
    /// nothing, else the one message with no rule, or nothing.
    [[nodiscard]] std::optional<std::size_t>
    of(const std::optional<std::size_t> reply = std::nullopt) const {
        if (reply.has_value()) return reply;
        if (this->shared) return std::nullopt;
        return this->first;
    }
};
}
