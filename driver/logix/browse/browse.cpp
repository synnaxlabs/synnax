// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <cctype>
#include <cstddef>
#include <cstdint>
#include <iterator>
#include <string>
#include <string_view>
#include <tuple>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

#include "driver/logix/browse/browse.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/value/value.h"

namespace driver::logix::browse {
namespace {
/// @brief what the name of each tag of a program starts with.
constexpr std::string_view PROGRAM = "program:";
/// @brief starts the name of each tag and member that Rockwell's tools make themselves.
constexpr std::string_view INTERNAL = "__";
/// @brief the number that each controller gives the layout of the STRING type.
constexpr std::uint16_t STRING_LAYOUT = 0xFCE;

/// @brief starts the name of the hidden integer that holds the BOOLs of a structure.
constexpr std::string_view BOOL_HOST = "ZZZZZZZZZZ";

std::string lower(std::string s) {
    for (auto &c: s)
        c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
    return s;
}

/// @returns the length of the program and its dot at the start of a name in lowercase,
/// or 0 for the name of a controller tag.
std::size_t program_size(const std::string &name) {
    if (!name.starts_with(PROGRAM)) return 0;
    const auto dot = name.find('.');
    return dot == std::string::npos ? 0 : dot + 1;
}

/// @returns whether the user made the tag. The name of each other tag has a colon, such
/// as "Local:1:I" for the input of a module.
bool user_made(const std::string &name) {
    const auto tag = std::string_view(name).substr(program_size(lower(name)));
    return !tag.starts_with(INTERNAL) && !tag.contains(':');
}

/// @brief reads the type of a tag or a member into item.
/// @returns false for a type of the controller's own, which no user can read.
bool read_type(x::json::Parser type, Item &item) {
    const auto kind = type.field<std::string>("kind");
    if (kind == "udt") {
        item.structure = type.field<std::uint16_t>("udt_id");
        if (item.structure == STRING_LAYOUT) item.type = "STRING";
        return true;
    }
    if (kind != "atomic") return false;
    const std::array code{type.field<std::uint8_t>("code")};
    const auto [known, err] = value::parse_type(code);
    if (err) {
        item.type = type.field<std::string>("name", "");
        return true;
    }
    item.type = value::name(known);
    item.data_type = value::data_type(known);
    // The controller counts the words of a BOOL array, and a user its BOOLs.
    if (known == value::Type::DWORD && !item.dims.empty())
        item.dims.back() *= value::BITS_PER_DWORD;
    return true;
}

/// @brief ends the parse of a listing.
std::pair<Listing, x::errors::Error>
finish(const x::json::Parser &parser, std::vector<Item> items) {
    if (!parser.ok())
        return {
            Listing{},
            x::errors::Error(
                errors::REFUSED,
                "The Driver cannot read the list that the controller sent."
            )
        };
    Listing listing{.items = std::move(items)};
    listing.truncated = listing.items.size() > MAX_ITEMS;
    if (listing.truncated)
        listing.items.erase(
            std::next(listing.items.begin(), MAX_ITEMS),
            listing.items.end()
        );
    return {std::move(listing), x::errors::NIL};
}
}

x::json::json Item::to_json() const {
    x::json::json j{
        {"name", this->name},
        {"type", this->type},
        {"data_type", this->data_type.name()},
        {"dims", this->dims},
    };
    if (this->structure.has_value()) j["structure"] = *this->structure;
    return j;
}

x::json::json Listing::to_json() const {
    auto items = x::json::json::array();
    for (const auto &item: this->items)
        items.push_back(item.to_json());
    return {{"items", std::move(items)}, {"truncated", this->truncated}};
}

std::pair<Listing, x::errors::Error> parse_tags(const std::string &text) {
    const x::json::Parser parser(text);
    std::vector<Item> items;
    parser.iter("tags", [&](x::json::Parser &tag) {
        Item item{
            .name = tag.field<std::string>("name"),
            .dims = tag.field<std::vector<std::uint32_t>>("dims"),
        };
        if (user_made(item.name) && read_type(tag.child("type"), item))
            items.push_back(std::move(item));
    });
    std::ranges::sort(items, {}, [](const Item &item) {
        auto name = lower(item.name);
        const bool in_program = program_size(name) > 0;
        return std::tuple(in_program, std::move(name));
    });
    return finish(parser, std::move(items));
}

std::pair<Listing, x::errors::Error> parse_members(const std::string &text) {
    const x::json::Parser parser(text);
    std::vector<Item> items;
    parser.iter("fields", [&](x::json::Parser &member) {
        // The library sends null for a member without a name.
        Item item{.name = member.field<std::string>("name", "")};
        if (item.name.empty() || item.name.starts_with(INTERNAL) ||
            item.name.starts_with(BOOL_HOST))
            return;
        if (member.has("array")) item.dims = {member.field<std::uint32_t>("array")};
        if (read_type(member.child("type"), item)) items.push_back(std::move(item));
    });
    return finish(parser, std::move(items));
}
}
