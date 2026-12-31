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
#include <optional>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"

namespace driver::logix::address {
/// @brief names a tag, a member of a structure, an element of an array, or one bit of
/// an integer, as Rockwell's tools write it: "Program:Main.Motors[2].Status.4".
struct Address {
    /// @brief the text before the last number of the final index, such as "Grid[1," for
    /// "Grid[1,2].4". Without a final index, the text before the bit.
    std::string base;
    /// @brief the last number of the final index, such as 2 for "Grid[1,2].4".
    std::optional<std::uint32_t> element;
    /// @brief the bit number, such as 4 for "Grid[1,2].4".
    std::optional<std::uint8_t> bit;

    /// @returns the name of the element at i in the same array, without a bit.
    [[nodiscard]] std::string at(std::uint32_t i) const;

    /// @returns base in lowercase. Two addresses with the same key name the same tag or
    /// elements of the same array, because a controller compares names without case.
    [[nodiscard]] std::string key() const;

    bool operator==(const Address &) const = default;
};

/// @brief reads the text that a user typed for a tag.
/// @returns a validation error that says what is wrong with the text.
[[nodiscard]] std::pair<Address, x::errors::Error> parse(const std::string &text);
}
