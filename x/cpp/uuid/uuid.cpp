// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstring>
#include <random>
#include <string_view>

#include "x/cpp/uuid/uuid.h"

namespace x::uuid {
namespace {
constexpr std::string_view HEX = "0123456789abcdef";

/// @brief returns true when a dash comes before byte i in the text form.
constexpr bool dash_before(const std::size_t i) {
    return i == 4 || i == 6 || i == 8 || i == 10;
}

int hex_value(const char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    return -1;
}

std::pair<UUID, errors::Error> invalid(const std::string &str) {
    return {UUID{}, errors::Error{INVALID, "invalid UUID: " + str}};
}
}

UUID::UUID(const std::array<std::uint8_t, 16> &bytes): bytes(bytes) {}

std::pair<UUID, errors::Error> UUID::parse(const std::string &str) {
    if (str.empty()) return {UUID{}, errors::Error{INVALID, "empty string"}};
    std::string_view s = str;
    if (s.front() == '{') {
        if (s.size() < 2 || s.back() != '}') return invalid(str);
        s = s.substr(1, s.size() - 2);
    }
    const bool dashes = s.size() == 36;
    if (!dashes && s.size() != 32) return invalid(str);
    std::array<std::uint8_t, 16> bytes{};
    std::size_t pos = 0;
    for (std::size_t i = 0; i < bytes.size(); ++i) {
        if (dashes && dash_before(i)) {
            if (s[pos] != '-') return invalid(str);
            ++pos;
        }
        const int hi = hex_value(s[pos]);
        const int lo = hex_value(s[pos + 1]);
        if (hi < 0 || lo < 0) return invalid(str);
        bytes[i] = static_cast<std::uint8_t>((hi << 4) | lo);
        pos += 2;
    }
    return {UUID{bytes}, errors::NIL};
}

UUID UUID::parse(json::Parser parser) {
    const auto str = parser.field<std::string>();
    if (str.empty()) return UUID{};
    auto [uuid, err] = parse(str);
    if (err) {
        parser.field_err("", err);
        return UUID{};
    }
    return uuid;
}

bool UUID::is_nil() const {
    return std::ranges::all_of(this->bytes, [](const std::uint8_t b) {
        return b == 0;
    });
}

std::string UUID::to_string() const {
    std::string out;
    out.reserve(36);
    for (std::size_t i = 0; i < this->bytes.size(); ++i) {
        if (dash_before(i)) out.push_back('-');
        out.push_back(HEX[this->bytes[i] >> 4]);
        out.push_back(HEX[this->bytes[i] & 0x0f]);
    }
    return out;
}

json::json UUID::to_json() const {
    return this->to_string();
}

const std::uint8_t *UUID::data() const {
    return this->bytes.data();
}

std::ostream &operator<<(std::ostream &os, const UUID &uuid) {
    os << uuid.to_string();
    return os;
}

UUID create() {
    thread_local std::mt19937_64 engine = [] {
        std::random_device rd;
        std::seed_seq seed{rd(), rd(), rd(), rd(), rd(), rd(), rd(), rd()};
        return std::mt19937_64(seed);
    }();
    const std::array<std::uint64_t, 2> words{engine(), engine()};
    std::array<std::uint8_t, 16> bytes{};
    std::memcpy(bytes.data(), words.data(), bytes.size());
    bytes[6] = static_cast<std::uint8_t>((bytes[6] & 0x0f) | 0x40);
    bytes[8] = static_cast<std::uint8_t>((bytes[8] & 0x3f) | 0x80);
    return UUID{bytes};
}

}

size_t std::hash<x::uuid::UUID>::operator()(const x::uuid::UUID &uuid) const noexcept {
    std::array<std::uint64_t, 2> words{};
    std::memcpy(words.data(), uuid.data(), x::uuid::UUID::size());
    return static_cast<size_t>(words[0] ^ (words[1] * 0x9e3779b97f4a7c15ULL));
}
