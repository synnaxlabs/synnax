// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <include/gtest/gtest.h>

#include "client/cpp/task/json.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::task {
/// @brief it should parse the generated StartConfig with auto_start present.
TEST(StartConfig, testParseWithAutoStart) {
    const auto json = nlohmann::json{{"auto_start", true}};
    auto parser = x::json::Parser(json);
    const auto config = StartConfig::parse(parser);

    EXPECT_TRUE(config.auto_start);
}

/// @brief it should use default values when StartConfig fields are missing.
TEST(StartConfig, testParseWithDefaults) {
    const auto json = nlohmann::json{};
    auto parser = x::json::Parser(json);
    const auto config = StartConfig::parse(parser);

    EXPECT_FALSE(config.auto_start);
}

/// @brief it should parse the generated PersistConfig with both fields present.
TEST(PersistConfig, testParseWithBothFields) {
    const auto json = nlohmann::json{
        {"data_saving_disabled", true},
        {"auto_start", true}
    };
    auto parser = x::json::Parser(json);
    const auto config = PersistConfig::parse(parser);

    EXPECT_TRUE(config.data_saving_disabled);
    EXPECT_TRUE(config.auto_start);
}

/// @brief it should use default values when PersistConfig fields are missing.
TEST(PersistConfig, testParseWithDefaults) {
    const auto json = nlohmann::json{};
    auto parser = x::json::Parser(json);
    const auto config = PersistConfig::parse(parser);

    EXPECT_FALSE(config.data_saving_disabled);
    EXPECT_FALSE(config.auto_start);
}

/// @brief it should parse with only data_saving_disabled present.
TEST(PersistConfig, testParseWithDataSavingDisabledOnly) {
    const auto json = nlohmann::json{{"data_saving_disabled", true}};
    auto parser = x::json::Parser(json);
    const auto config = PersistConfig::parse(parser);

    EXPECT_TRUE(config.data_saving_disabled);
    EXPECT_FALSE(config.auto_start);
}

/// @brief it should mint a record key for a config that carries none, so a config
/// written by the Driver still parses.
TEST(StartConfig, testParseWithoutKey) {
    const auto json = nlohmann::json{{"auto_start", true}};
    auto parser = x::json::Parser(json);
    const auto config = StartConfig::parse(parser);

    ASSERT_NIL(parser.error());
    EXPECT_FALSE(config.key.is_nil());
}

/// @brief it should parse with only auto_start present.
TEST(PersistConfig, testParseWithAutoStartOnly) {
    const auto json = nlohmann::json{{"auto_start", true}};
    auto parser = x::json::Parser(json);
    const auto config = PersistConfig::parse(parser);

    EXPECT_FALSE(config.data_saving_disabled);
    EXPECT_TRUE(config.auto_start);
}

/// @brief it should parse a task with no rack as a draft.
TEST(Task, testParseWithoutRack) {
    auto parser = x::json::Parser(
        nlohmann::json{
            {"name", "Draft"},
            {"type", "ni_analog_read"},
            {"config", nlohmann::json::object()},
        }
    );
    const auto t = Task::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_FALSE(t.rack.has_value());
}

/// @brief it should reject a task on rack 0.
TEST(Task, testParseRejectsRackZero) {
    auto parser = x::json::Parser(
        nlohmann::json{
            {"name", "Task"},
            {"type", "ni_analog_read"},
            {"config", nlohmann::json::object()},
            {"rack", 0},
        }
    );
    Task::parse(parser);
    EXPECT_TRUE(parser.field_has_err("rack"));
    EXPECT_EQ(parser.errors->size(), 1);
}

/// @brief it should reject the status details of a task on rack 0.
TEST(StatusDetails, testParseRejectsRackZero) {
    auto parser = x::json::Parser(nlohmann::json{{"running", false}, {"rack", 0}});
    StatusDetails::parse(parser);
    EXPECT_TRUE(parser.field_has_err("rack"));
}
}
