// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <filesystem>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest-spi.h"
#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"

#include "driver/codec/binary.h"
#include "driver/codec/framing/framing.h"
#include "driver/codec/json.h"
#include "driver/codec/testutil/fixture.h"
#include "driver/codec/text.h"

namespace driver::codec {
namespace {
/// @brief the Core's check fixtures. Each holds one ICD, and an invalid one says
/// whether the parse, the framer, or a codec rejects it too.
const std::filesystem::path FIXTURES = "core/pkg/service/icd/testdata/fixtures";

/// @brief returns the data type of a channel that takes a field of kind unscaled.
x::telem::DataType data_type_of(const std::string &kind) {
    if (kind == "float") return x::telem::FLOAT64_T;
    if (kind == "integer") return x::telem::INT64_T;
    if (kind == "unsigned") return x::telem::UINT64_T;
    if (kind == "boolean") return x::telem::BOOLEAN_T;
    if (kind == "string") return x::telem::STRING_T;
    if (kind == "timestamp") return x::telem::TIMESTAMP_T;
    if (kind == "json") return x::telem::JSON_T;
    if (kind == "uuid") return x::telem::UUID_T;
    if (kind == "bytes") return x::telem::BYTES_T;
    ADD_FAILURE() << "unknown field kind " << kind;
    return x::telem::DataType();
}

/// @brief returns m with each field bound as the Go check test binds it: to the data
/// type of its kind, or to float64 when it scales or is text. It also returns the path
/// in the fixture of each value that does not parse. path is the path of m.
template<typename Message>
std::pair<Message, std::vector<std::string>>
bind_fields(nlohmann::json m, const std::string &path) {
    const auto &payload = m["payload"];
    auto bindings = nlohmann::json::array();
    for (const auto &f: payload["fields"]) {
        const bool scaled = f.value("scale", 1.0) != 1 || f.value("offset", 0.0) != 0;
        auto dt = x::telem::FLOAT64_T;
        if (!scaled && payload["format"] != "text")
            dt = data_type_of(f.value("kind", f.value("type", "")));
        bindings.push_back({{"field", f["key"]}, {"data_type", dt.name()}});
    }
    m["bindings"] = bindings;
    return testutil::parse_message<Message>(m, path);
}

/// @brief returns true when a message of format does not parse, or the decoder of all
/// of them does not build. It fails the test when a message does not parse at a path
/// that is not in problems.
template<typename Decoder, typename Message>
bool rejects(
    const nlohmann::json &messages,
    const std::string &format,
    const std::vector<std::string> &problems
) {
    std::vector<Message> bound;
    bool refused = false;
    for (std::size_t i = 0; i < messages.size(); i++) {
        const auto &m = messages[i];
        if (m["payload"]["format"] != format) continue;
        auto [message, errors] = bind_fields<Message>(
            m,
            "messages." + std::to_string(i)
        );
        if (testutil::parse_rejects(errors, problems))
            refused = true;
        else
            bound.push_back(std::move(message));
    }
    if (refused) return true;
    if (bound.empty()) return false;
    return static_cast<bool>(Decoder::create(bound).second);
}

/// @brief reports whether the framer of icd rejects its framing.
bool framing_rejects(const nlohmann::json &icd) {
    const auto f = icd.value("framing", nlohmann::json());
    if (f.is_null()) return false;
    x::json::Parser parser(f);
    const auto framing = synnax::icd::parse_framing(parser);
    EXPECT_TRUE(parser.ok()) << parser.error_json().dump();
    return static_cast<bool>(framing::create(framing).second);
}

/// @brief reports whether a message of the ICD of doc does not parse, or the framer or
/// a codec of the Driver rejects the ICD. It fails the test when a message does not
/// parse at a path that the problems of doc do not name.
bool codec_rejects(const nlohmann::json &doc) {
    std::vector<std::string> problems;
    for (const auto &p: doc.value("problems", nlohmann::json::array()))
        problems.push_back(p.at("path").get<std::string>());
    const auto &icd = doc["icd"];
    const auto &messages = icd["messages"];
    const bool binary = rejects<Binary, BinaryMessage>(messages, "binary", problems);
    const bool json = rejects<JSON, JSONMessage>(messages, "json", problems);
    const bool text = rejects<Text, TextMessage>(messages, "text", problems);
    return framing_rejects(icd) || binary || json || text;
}
}

/// @brief it should build the framer and codecs of every valid check fixture of the
/// Core.
TEST(CheckFixtures, ValidBuildTheCodecs) {
    const auto paths = testutil::fixture_paths(FIXTURES / "valid");
    ASSERT_FALSE(paths.empty());
    for (const auto &path: paths) {
        SCOPED_TRACE(path.filename().string());
        const auto doc = nlohmann::json::parse(testutil::read_fixture(path));
        EXPECT_FALSE(codec_rejects(doc));
    }
}

/// @brief it should reject an invalid check fixture of the Core in the framer or a
/// codec exactly when the fixture says so.
TEST(CheckFixtures, InvalidRejectAsTheySay) {
    const auto paths = testutil::fixture_paths(FIXTURES / "invalid");
    ASSERT_FALSE(paths.empty());
    for (const auto &path: paths) {
        SCOPED_TRACE(path.filename().string());
        const auto doc = nlohmann::json::parse(testutil::read_fixture(path));
        EXPECT_EQ(codec_rejects(doc), doc.at("codec_rejects").get<bool>());
    }
}

/// @brief it should fail a fixture whose message does not parse at a path that its
/// problems do not name, as a typo in the fixture does.
TEST(CheckFixtures, FailAParseErrorThatTheProblemsDoNotName) {
    auto doc = nlohmann::json::parse(
        testutil::read_fixture(FIXTURES / "invalid" / "binary_bit_length_zero.json")
    );
    doc["icd"]["messages"][0]["payload"]["fields"][0]["start_bit"] = "zero";
    EXPECT_NONFATAL_FAILURE(
        codec_rejects(doc),
        "does not parse at messages.0.payload.fields.0.start_bit"
    );
}
}
