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
#include <cstdint>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"

namespace driver::logix::browse {
/// @brief the most items that one listing holds, so that it fits in a status.
constexpr std::size_t MAX_ITEMS = 10000;

/// @brief a tag, or a member of a structure.
struct Item {
    /// @brief the name of a tag, with its program, such as "Program:Main.Rate", or the
    /// name of a member alone.
    std::string name;
    /// @brief the type of one element, as Rockwell's tools name it, such as "DINT".
    /// Empty for a structure, unless it is a "STRING".
    std::string type;
    /// @brief the data type of a channel that holds one element. Empty for a structure
    /// and for a type that Synnax does not read.
    x::telem::DataType data_type;
    /// @brief the number of the layout of a structure. connection::Client::open_members
    /// takes it.
    std::optional<std::uint16_t> structure;
    /// @brief the size of each dimension of an array, or empty for one element.
    std::vector<std::uint32_t> dims;

    [[nodiscard]] x::json::json to_json() const;

    bool operator==(const Item &) const = default;
};

/// @brief what a controller holds at one level.
struct Listing {
    std::vector<Item> items;
    /// @brief whether the listing stops at MAX_ITEMS.
    bool truncated = false;

    [[nodiscard]] x::json::json to_json() const;
};

/// @brief reads the data of a handle from connection::Client::open_tags. Lists the tags
/// of I/O modules, such as "Local:1:I", with the tags that the user created. Leaves out
/// system tags and names that start with "__".
/// @returns the tags of the controller and then those of its programs, each by name, or
/// errors::REFUSED when text is not a list of tags.
[[nodiscard]] std::pair<Listing, x::errors::Error> parse_tags(const std::string &text);

/// @brief reads the data of a handle from connection::Client::open_members. Leaves out
/// the members that Rockwell's tools hide.
/// @returns the members in their order in the structure, or errors::REFUSED when text
/// is not the layout of a structure.
[[nodiscard]] std::pair<Listing, x::errors::Error>
parse_members(const std::string &text);
}
