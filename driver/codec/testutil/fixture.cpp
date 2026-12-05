// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <filesystem>
#include <fstream>
#include <optional>
#include <sstream>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/enumeration/json.gen.h"
#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/json/extract.h"
#include "x/cpp/json/json.h"
#include "x/cpp/json/pointer.h"
#include "x/cpp/json/text.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/codec/binary.h"
#include "driver/codec/json.h"
#include "driver/codec/testutil/fixture.h"
#include "driver/codec/text.h"

namespace driver::codec::testutil {
namespace {
/// @brief the suffix of a Go validation error, which a C++ error keeps in its type.
constexpr std::string_view VALIDATION_SUFFIX = ": validation error";

constexpr std::string_view HEX_DIGITS = "0123456789abcdef";
}

std::optional<std::string> raw_at(const std::string &doc, const std::string &pointer) {
    x::json::Extractor e({ASSERT_NIL_P(x::json::Pointer::parse(pointer))});
    std::vector<std::optional<std::string_view>> values;
    EXPECT_NIL(e.extract(doc, values));
    const auto &value = values[0];
    if (!value.has_value()) return std::nullopt;
    return std::string(*value);
}

std::string required_at(const std::string &doc, const std::string &pointer) {
    auto raw = raw_at(doc, pointer);
    if (!raw.has_value()) ADD_FAILURE() << "no value at " << pointer;
    return std::move(raw).value_or("");
}

std::string string_at(const std::string &doc, const std::string &pointer) {
    const auto raw = raw_at(doc, pointer);
    if (!raw.has_value()) return "";
    std::string out;
    EXPECT_NIL(x::json::unquote(*raw, out));
    return out;
}

std::vector<std::uint8_t> bytes_at(const std::string &doc, const std::string &pointer) {
    std::string hex;
    EXPECT_NIL(x::json::unquote(required_at(doc, pointer), hex));
    EXPECT_EQ(hex.find_first_not_of(HEX_DIGITS), std::string::npos) << hex;
    EXPECT_EQ(hex.size() % 2, 0) << hex;
    std::vector<std::uint8_t> bytes;
    for (std::size_t i = 0; i + 1 < hex.size(); i += 2)
        bytes.push_back(
            static_cast<std::uint8_t>(
                (HEX_DIGITS.find(hex[i]) << 4) | HEX_DIGITS.find(hex[i + 1])
            )
        );
    return bytes;
}

std::string error_data(const std::string &go) {
    EXPECT_TRUE(go.ends_with(VALIDATION_SUFFIX)) << go;
    return go.substr(0, go.size() - VALIDATION_SUFFIX.size());
}

template<typename Message>
Message parse_message(const nlohmann::json &m) {
    x::json::Parser parser(m["payload"]);
    Message msg{
        .name = m["name"].get<std::string>(),
        .payload = decltype(Message::payload)::parse(parser),
    };
    // A fixture may hold a bit length, name, or delimiter that the schema refuses, to
    // test the codec's own check of it.
    for (const auto &err:
         parser.error_json().value("errors", nlohmann::json::array())) {
        const auto path = err["path"].get<std::string>();
        EXPECT_TRUE(
            path.ends_with("bit_length") || path.ends_with("name") ||
            path == "delimiter"
        ) << err.dump();
    }
    for (const auto &b: m["bindings"])
        msg.bindings.push_back({
            .field = ASSERT_NIL_P(x::uuid::UUID::parse(b["field"].get<std::string>())),
            .data_type = x::telem::DataType(b["data_type"].get<std::string>()),
        });
    return msg;
}

template JSONMessage parse_message<JSONMessage>(const nlohmann::json &m);
template TextMessage parse_message<TextMessage>(const nlohmann::json &m);
template BinaryMessage parse_message<BinaryMessage>(const nlohmann::json &m);

Enumerations enumerations_of(const std::string &doc) {
    Enumerations out;
    const auto raw = raw_at(doc, "/enumerations");
    if (!raw.has_value()) return out;
    for (const auto &e: nlohmann::json::parse(*raw)) {
        x::json::Parser parser(e);
        auto en = synnax::enumeration::Enumeration::parse(parser);
        EXPECT_TRUE(parser.ok()) << parser.error_json().dump();
        out.emplace(en.key, std::move(en));
    }
    return out;
}

std::string read_fixture(const std::filesystem::path &path) {
    std::ifstream file(path);
    std::stringstream buf;
    buf << file.rdbuf();
    return buf.str();
}

std::vector<std::filesystem::path> fixture_paths(const std::filesystem::path &dir) {
    std::vector<std::filesystem::path> paths;
    for (const auto &e: std::filesystem::directory_iterator(dir))
        if (e.path().extension() == ".json") paths.push_back(e.path());
    std::ranges::sort(paths);
    return paths;
}
}
