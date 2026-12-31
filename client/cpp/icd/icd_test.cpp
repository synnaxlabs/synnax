// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <set>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace synnax::icd {
namespace {
std::string unique(const std::string &name) {
    return name + " " + x::uuid::create().to_string();
}

ICD status_icd(const std::string &name) {
    x::json::Parser parser(
        x::json::json{
            {"key", x::uuid::create().to_string()},
            {"name", name},
            {"messages",
             {{{"key", x::uuid::create().to_string()},
               {"name", "Status"},
               {"payload",
                {{"format", "json"},
                 {"match",
                  {{"type", "string"}, {"pointer", "/kind"}, {"value", "status"}}},
                 {"fields",
                  {{{"key", x::uuid::create().to_string()},
                    {"name", "pressure"},
                    {"scale", 2},
                    {"offset", 0},
                    {"units", "psi"},
                    {"pointer", "/pressure"},
                    {"type", "float"},
                    {"default", 0}}}}}}}}},
        }
    );
    auto ic = ICD::parse(parser);
    EXPECT_NIL(parser.error());
    return ic;
}
}

/// @brief it should create an ICD and retrieve it by key with every field intact and
/// the handle that the Core made.
TEST(ICDClient, CreatesAndRetrievesByKey) {
    const auto client = new_test_client();
    auto ic = status_icd(unique("Rig"));
    auto sent = ic.to_json();
    ASSERT_NIL(client.icds.create(ic));
    ASSERT_FALSE(ic.handle.empty());
    sent["handle"] = ic.handle;
    const auto retrieved = ASSERT_NIL_P(client.icds.retrieve(ic.key));
    ASSERT_EQ(retrieved.to_json(), sent);
}

/// @brief it should refuse to create an ICD whose key exists.
TEST(ICDClient, RejectsDuplicateKeyOnCreate) {
    const auto client = new_test_client();
    auto ic = status_icd(unique("Rig"));
    ASSERT_NIL(client.icds.create(ic));
    auto duplicate = ic;
    const auto err = client.icds.create(duplicate);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    ASSERT_EQ(err.data(), "icd " + ic.key.to_string() + " already exists");
}

/// @brief it should retrieve several ICDs by key.
TEST(ICDClient, RetrievesManyByKey) {
    const auto client = new_test_client();
    auto first = status_icd(unique("First"));
    auto second = status_icd(unique("Second"));
    ASSERT_NIL(client.icds.create(first));
    ASSERT_NIL(client.icds.create(second));
    const auto icds = ASSERT_NIL_P(client.icds.retrieve({first.key, second.key}));
    std::set<std::string> names;
    for (const auto &ic: icds)
        names.insert(ic.name);
    ASSERT_EQ(names, (std::set<std::string>{first.name, second.name}));
}

/// @brief it should retrieve no ICDs for no keys.
TEST(ICDClient, RetrievesNothingForNoKeys) {
    const auto client = new_test_client();
    const auto icds = ASSERT_NIL_P(client.icds.retrieve(std::vector<Key>{}));
    ASSERT_TRUE(icds.empty());
}

/// @brief it should return NOT_FOUND for a key that no ICD has.
TEST(ICDClient, RetrieveMissingKeyNotFound) {
    const auto client = new_test_client();
    const auto key = x::uuid::create();
    const auto [_, err] = client.icds.retrieve(key);
    ASSERT_OCCURRED_AS(err, x::errors::NOT_FOUND);
    ASSERT_EQ(err.data(), "Found no ICD where key = \"" + key.to_string() + "\"");
}

/// @brief it should return each document as a person reads it, and the shapes of its
/// JSON documents.
TEST(ICDClient, ReturnsShapesOfDocuments) {
    const auto client = new_test_client();
    const std::string doc = R"({"pressure":1.5})";
    const auto res = ASSERT_NIL_P(client.icds.shapes(
        ShapesRequest{.documents = {std::vector<std::uint8_t>(doc.begin(), doc.end())}}
    ));
    ASSERT_EQ(res.samples.size(), 1);
    ASSERT_EQ(res.samples[0].format, x::payload::FORMAT_JSON);
    ASSERT_EQ(res.samples[0].payload, doc);
    ASSERT_FALSE(res.samples[0].truncated);
    ASSERT_EQ(res.shapes.size(), 1);
    ASSERT_EQ(res.shapes[0].fields.size(), 1);
    ASSERT_EQ(res.shapes[0].fields[0].pointer, "/pressure");
}

/// @brief it should reject two words with the same text.
TEST(States, RejectsDuplicateWordText) {
    x::json::Parser parser(
        x::json::json{
            {"enumeration", x::uuid::create().to_string()},
            {"words",
             {{{"text", "OPEN"}, {"entry", "a"}}, {{"text", "OPEN"}, {"entry", "b"}}}},
        }
    );
    States::parse(parser);
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "words.1.text");
    ASSERT_EQ(parser.errors->at(0)["message"], "must be unique");
}
}
