// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <charconv>
#include <cstddef>
#include <cstdint>
#include <limits>
#include <optional>
#include <string>
#include <string_view>
#include <system_error>
#include <utility>

#include "x/cpp/errors/errors.h"

#include "driver/logix/address/address.h"

namespace driver::logix::address {
namespace {
/// @brief the most dimensions of an array on a controller.
constexpr int MAX_DIMENSIONS = 3;
/// @brief the number of the last bit of a LINT.
constexpr std::uint32_t MAX_BIT = 63;

bool is_digit(const char c) {
    return c >= '0' && c <= '9';
}

bool starts_name(const char c) {
    return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_';
}

bool in_name(const char c) {
    return starts_name(c) || is_digit(c) || c == ':';
}

std::pair<Address, x::errors::Error> fail(const std::string &problem) {
    return {Address{}, x::errors::Error(x::errors::VALIDATION, problem)};
}

/// @returns text as a whole number from 0 to max, or nothing.
std::optional<std::uint32_t>
number(const std::string_view text, const std::uint32_t max) {
    std::uint32_t value = 0;
    const auto *const end = text.data() + text.size();
    const auto [parsed, ec] = std::from_chars(text.data(), end, value);
    if (ec != std::errc{} || parsed != end || value > max) return std::nullopt;
    return value;
}

/// @brief one part of an address between dots.
struct Segment {
    /// @brief the last number of the index, if the segment has one.
    std::optional<std::uint32_t> element;
    /// @brief the size of the text before that number, or of the whole segment.
    std::size_t base = 0;
    /// @brief what is wrong with the segment, or empty.
    std::string problem;
};

Segment parse_segment(const std::string_view text) {
    const auto quoted = "\"" + std::string(text) + "\"";
    if (text.empty()) return {.problem = "has an empty part: remove the extra period"};
    const auto open = text.find('[');
    const auto name = text.substr(0, open);
    if (name.empty() || !starts_name(name.front()) ||
        !std::ranges::all_of(name, in_name))
        return {
            .problem = quoted + " is not a tag name: use letters, digits, and "
                                "underscores, and start with a letter or underscore"
        };
    if (open == std::string_view::npos) return {.base = text.size()};
    if (text.back() != ']') return {.problem = quoted + " needs a ] at its end"};
    auto index = text.substr(open + 1, text.size() - open - 2);
    Segment out;
    for (int dimension = 1;; dimension++) {
        const auto comma = index.find(',');
        out.element = number(
            index.substr(0, comma),
            std::numeric_limits<std::int32_t>::max()
        );
        if (!out.element.has_value())
            return {
                .problem = quoted + " has a bad index: use whole numbers, such as [4] "
                                    "or [1,2]"
            };
        if (dimension > MAX_DIMENSIONS)
            return {.problem = quoted + " has more than 3 numbers in its index"};
        if (comma == std::string_view::npos) break;
        index.remove_prefix(comma + 1);
    }
    out.base = text.size() - 1 - index.size();
    return out;
}
}

std::string Address::at(const std::uint32_t i) const {
    if (!this->element.has_value()) return this->base;
    return this->base + std::to_string(i) + "]";
}

std::string Address::key() const {
    auto key = this->base;
    for (char &c: key)
        if (c >= 'A' && c <= 'Z') c = static_cast<char>(c - 'A' + 'a');
    return key;
}

std::pair<Address, x::errors::Error> parse(const std::string &text) {
    if (text.empty()) return fail("a tag name is required");
    Address address;
    std::size_t start = 0;
    while (true) {
        const auto dot = text.find('.', start);
        const auto end = std::min(dot, text.size());
        const auto part = std::string_view(text).substr(start, end - start);
        const bool last = dot == std::string::npos;
        if (last && start > 0 && !part.empty() && std::ranges::all_of(part, is_digit)) {
            const auto bit = number(part, MAX_BIT);
            if (!bit.has_value())
                return fail(
                    "bit " + std::string(part) +
                    " does not exist: a tag has at most "
                    "64 bits, numbered from 0"
                );
            address.bit = static_cast<std::uint8_t>(*bit);
            return {address, x::errors::NIL};
        }
        const auto segment = parse_segment(part);
        if (!segment.problem.empty()) return fail(segment.problem);
        address.base = text.substr(0, start + segment.base);
        address.element = segment.element;
        if (last) return {address, x::errors::NIL};
        start = dot + 1;
    }
}
}
