// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/control/control.h"

namespace x::control {
TEST(SubjectTest, Equality) {
    Subject a{.key = "k1", .name = "a"};
    Subject b{.key = "k1", .name = "b"};
    Subject c{.key = "k2", .name = "a"};
    ASSERT_EQ(a.key, b.key);
    ASSERT_NE(a.key, c.key);
}

/// @brief it should reject a subject with an empty name.
TEST(SubjectTest, ParseRejectsEmptyName) {
    x::json::Parser parser(std::string(R"({"key": "k", "name": ""})"));
    Subject::parse(parser);
    const auto errs = parser.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    ASSERT_EQ(errs[0]["path"], "name");
    ASSERT_EQ(errs[0]["message"], "This field is required");
}

/// @brief it should reject a subject with no name.
TEST(SubjectTest, ParseRejectsMissingName) {
    x::json::Parser parser(std::string(R"({"key": "k"})"));
    Subject::parse(parser);
    const auto errs = parser.error_json()["errors"];
    ASSERT_EQ(errs.size(), 1);
    ASSERT_EQ(errs[0]["path"], "name");
}

TEST(StateTest, Parse) {
    const std::string json =
        R"({"resource": 42, "subject": {"key": "writer-1", "name": "Writer", "person": true}, "authority": 200})";
    x::json::Parser parser(json);
    auto state = State<int>::parse(parser);
    ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
    ASSERT_EQ(state.resource, 42);
    ASSERT_EQ(state.subject.key, "writer-1");
    ASSERT_EQ(state.subject.name, "Writer");
    ASSERT_TRUE(state.subject.person);
    ASSERT_EQ(state.authority, 200);
}

TEST(TransferTest, ParseAcquire) {
    const std::string json = R"({
        "from": null,
        "to": {
            "resource": 10,
            "subject": {"key": "s1", "name": "Sub1"},
            "authority": 255
        }
    })";
    x::json::Parser parser(json);
    auto transfer = Transfer<int>::parse(parser);
    ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
    ASSERT_FALSE(transfer.from.has_value());
    ASSERT_TRUE(transfer.to.has_value());
    ASSERT_EQ(transfer.to.value().resource, 10);
    ASSERT_FALSE(transfer.to.value().subject.person);
    ASSERT_EQ(transfer.to.value().authority, 255);
}

TEST(TransferTest, ParseRelease) {
    const std::string json = R"({
        "from": {
            "resource": 10,
            "subject": {"key": "s1", "name": "Sub1"},
            "authority": 200
        },
        "to": null
    })";
    x::json::Parser parser(json);
    auto transfer = Transfer<int>::parse(parser);
    ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
    ASSERT_TRUE(transfer.from.has_value());
    ASSERT_EQ(transfer.from.value().resource, 10);
    ASSERT_FALSE(transfer.to.has_value());
}

TEST(TransferTest, ParseHandoff) {
    const std::string json = R"({
        "from": {
            "resource": 10,
            "subject": {"key": "s1", "name": "Old"},
            "authority": 200
        },
        "to": {
            "resource": 10,
            "subject": {"key": "s2", "name": "New"},
            "authority": 250
        }
    })";
    x::json::Parser parser(json);
    auto transfer = Transfer<int>::parse(parser);
    ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
    ASSERT_TRUE(transfer.from.has_value());
    ASSERT_TRUE(transfer.to.has_value());
    ASSERT_EQ(transfer.from.value().subject.key, "s1");
    ASSERT_EQ(transfer.to.value().subject.key, "s2");
}

/// @brief it should write an empty transfer as an empty object that parses back.
TEST(TransferTest, RoundTripEmpty) {
    using Resource = x::json::json::object_t;
    const Transfer<Resource> transfer;
    const auto j = transfer.to_json();
    ASSERT_EQ(j, x::json::json::object());
    x::json::Parser parser(j);
    const auto parsed = Transfer<Resource>::parse(parser);
    ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
    ASSERT_FALSE(parsed.from.has_value());
    ASSERT_FALSE(parsed.to.has_value());
}

TEST(UpdateTest, ParseMultipleTransfers) {
    const std::string json = R"({
        "transfers": [
            {
                "from": null,
                "to": {
                    "resource": 1,
                    "subject": {"key": "w1", "name": "Writer1"},
                    "authority": 200
                }
            },
            {
                "from": {
                    "resource": 2,
                    "subject": {"key": "w2", "name": "Writer2"},
                    "authority": 100
                },
                "to": null
            }
        ]
    })";
    x::json::Parser parser(json);
    auto update = Update<int>::parse(parser);
    ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
    ASSERT_EQ(update.transfers.size(), 2);
    ASSERT_FALSE(update.transfers[0].from.has_value());
    ASSERT_TRUE(update.transfers[0].to.has_value());
    ASSERT_EQ(update.transfers[0].to.value().resource, 1);
    ASSERT_TRUE(update.transfers[1].from.has_value());
    ASSERT_FALSE(update.transfers[1].to.has_value());
}

TEST(UpdateTest, ParseEmptyTransfers) {
    const std::string json = R"({"transfers": []})";
    x::json::Parser parser(json);
    auto update = Update<int>::parse(parser);
    ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
    ASSERT_TRUE(update.transfers.empty());
}
}
