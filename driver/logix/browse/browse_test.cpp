// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstdint>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/logix/browse/browse.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/testutil/controller.h"

namespace driver::logix::browse {
namespace {
using testutil::STRUCTURE_SYMBOL;
using testutil::Symbol;
using testutil::SYSTEM_SYMBOL;

constexpr std::uint16_t BOOL = 0xC1;
constexpr std::uint16_t DINT = 0xC4;
constexpr std::uint16_t REAL = 0xCA;
constexpr std::uint16_t LTIME = 0xD7;
constexpr std::uint16_t DWORD = 0xD3;

/// @brief a simulated controller, and a client with one connection to it.
class BrowseTest : public testing::Test {
protected:
    testutil::Controller controller;
    connection::Batch batch;
    connection::Groups groups;

    void SetUp() override { this->controller.start(); }

    [[nodiscard]] connection::Client client() {
        return {
            connection::Config{.host = "127.0.0.1", .port = this->controller.port()},
            this->batch,
            this->groups.take(1)
        };
    }

    /// @returns the tags of the controller, as the library lists them.
    std::pair<Listing, x::errors::Error> tags() {
        auto client = this->client();
        const auto handle = client.open_tags();
        EXPECT_NIL(client.wait());
        EXPECT_NIL(handle->error());
        return parse_tags(handle->text());
    }

    /// @returns the members of a structure, as the library lists them.
    std::pair<Listing, x::errors::Error> members(const std::uint16_t structure) {
        auto client = this->client();
        const auto handle = client.open_members(structure);
        EXPECT_NIL(client.wait());
        EXPECT_NIL(handle->error());
        return parse_members(handle->text());
    }
};

std::vector<std::string> names(const Listing &listing) {
    std::vector<std::string> names;
    names.reserve(listing.items.size());
    for (const auto &item: listing.items)
        names.push_back(item.name);
    return names;
}
}

/// @brief it should list the type and the dimensions of each tag, with the BOOLs of a
/// BOOL array and not its words.
TEST_F(BrowseTest, Tags) {
    this->controller.list(
        "",
        {
            {"Count", DINT},
            {"Flags", DWORD, {2}},
            {"Grid", REAL, {2, 3, 4}},
            {"Motor", STRUCTURE_SYMBOL | 0x123},
            {"Motors", STRUCTURE_SYMBOL | 0x123, {8}},
            {"Note", STRUCTURE_SYMBOL | 0xFCE},
            {"Ready", BOOL},
            {"Uptime", LTIME},
        }
    );
    const auto listing = ASSERT_NIL_P(this->tags());
    const std::vector<Item> expected{
        {.name = "Count", .type = "DINT", .data_type = x::telem::INT32_T},
        {
            .name = "Flags",
            .type = "BOOL",
            .data_type = x::telem::BOOLEAN_T,
            .dims = {64},
        },
        {
            .name = "Grid",
            .type = "REAL",
            .data_type = x::telem::FLOAT32_T,
            .dims = {2, 3, 4},
        },
        {.name = "Motor", .structure = 0x123},
        {.name = "Motors", .structure = 0x123, .dims = {8}},
        {.name = "Note", .type = "STRING", .structure = 0xFCE},
        {.name = "Ready", .type = "BOOL", .data_type = x::telem::BOOLEAN_T},
        {.name = "Uptime", .type = "LTIME"},
    };
    EXPECT_EQ(listing.items, expected);
    EXPECT_FALSE(listing.truncated);
}

/// @brief it should list the tags of the controller and then those of each program, by
/// name without case.
TEST_F(BrowseTest, Programs) {
    this->controller.list(
        "",
        {
            {"Program:Main", SYSTEM_SYMBOL | 0x68},
            {"zone", DINT},
            {"Program:Cooling", SYSTEM_SYMBOL | 0x68},
            {"Alarm", DINT},
        }
    );
    this->controller.list("Program:Main", {{"Step", DINT}, {"Rate", REAL}});
    this->controller.list("Program:Cooling", {{"Flow", REAL}});
    const std::vector<std::string> expected{
        "Alarm",
        "zone",
        "Program:Cooling.Flow",
        "Program:Main.Rate",
        "Program:Main.Step",
    };
    EXPECT_EQ(names(ASSERT_NIL_P(this->tags())), expected);
}

/// @brief it should list the tags of I/O modules, but not the ones that the controller
/// and Rockwell's tools make for themselves.
TEST_F(BrowseTest, HidesInternalTags) {
    this->controller.list(
        "",
        {
            {"Program:Main", SYSTEM_SYMBOL | 0x68},
            {"Task:MainTask", SYSTEM_SYMBOL | 0x70},
            {"Map:Local", SYSTEM_SYMBOL | 0x69},
            {"Local:1:I", STRUCTURE_SYMBOL | 0x456},
            {"__DEFVAL_00000123", STRUCTURE_SYMBOL | 0x123},
            {"Hidden", SYSTEM_SYMBOL | DINT},
            {"Rate", REAL},
        }
    );
    this->controller.list(
        "Program:Main",
        {{"__temp", DINT},
         {"Routine:MainRoutine", SYSTEM_SYMBOL | 0x6D},
         {"Step", DINT}}
    );
    const std::vector<std::string> expected{"Local:1:I", "Rate", "Program:Main.Step"};
    EXPECT_EQ(names(ASSERT_NIL_P(this->tags())), expected);
}

/// @brief it should list every tag of a controller that needs many replies, and stop at
/// the limit of a listing.
TEST_F(BrowseTest, ManyTags) {
    std::vector<Symbol> symbols;
    symbols.reserve(MAX_ITEMS + 1);
    for (std::size_t i = 0; i < MAX_ITEMS; i++)
        symbols.push_back({std::to_string(100000 + i), DINT});
    this->controller.list("", symbols);
    auto listing = ASSERT_NIL_P(this->tags());
    EXPECT_EQ(listing.items.size(), MAX_ITEMS);
    EXPECT_FALSE(listing.truncated);

    symbols.push_back({"0", DINT});
    this->controller.list("", symbols);
    listing = ASSERT_NIL_P(this->tags());
    EXPECT_EQ(listing.items.size(), MAX_ITEMS);
    EXPECT_EQ(listing.items.front().name, "0");
    EXPECT_TRUE(listing.truncated);
}

/// @brief it should list the members of a structure in their order, without the ones
/// that Rockwell's tools hide.
TEST_F(BrowseTest, Members) {
    this->controller.set_layout(
        0x123,
        "MotorData",
        {
            {"Speed", REAL},
            {"ZZZZZZZZZZMotorData1", 0xC2},
            {"Running", BOOL},
            {"__internal", DINT},
            {"Axis", STRUCTURE_SYMBOL | 0x124},
            {"Faults", DWORD, {1}},
            {"Bearings", REAL, {4}},
        }
    );
    const auto listing = ASSERT_NIL_P(this->members(0x123));
    const std::vector<Item> expected{
        {.name = "Speed", .type = "REAL", .data_type = x::telem::FLOAT32_T},
        {.name = "Running", .type = "BOOL", .data_type = x::telem::BOOLEAN_T},
        {.name = "Axis", .structure = 0x124},
        {
            .name = "Faults",
            .type = "BOOL",
            .data_type = x::telem::BOOLEAN_T,
            .dims = {32},
        },
        {
            .name = "Bearings",
            .type = "REAL",
            .data_type = x::telem::FLOAT32_T,
            .dims = {4},
        },
    };
    EXPECT_EQ(listing.items, expected);
}

/// @brief it should list every member of a structure that needs many replies.
TEST_F(BrowseTest, ManyMembers) {
    std::vector<Symbol> members;
    std::vector<std::string> expected;
    for (int i = 0; i < 400; i++) {
        expected.push_back("Member_" + std::to_string(i));
        members.push_back({expected.back(), DINT});
    }
    this->controller.set_layout(7, "Large", members);
    EXPECT_EQ(names(ASSERT_NIL_P(this->members(7))), expected);
}

/// @brief it should list nothing for a controller without tags.
TEST_F(BrowseTest, Empty) {
    this->controller.list("", {});
    EXPECT_TRUE(ASSERT_NIL_P(this->tags()).items.empty());
}

/// @brief it should refuse text that is not a list.
TEST(Browse, BadText) {
    for (const std::string text: {"", "{}", R"({"tags": 1, "fields": 1})"}) {
        ASSERT_OCCURRED_AS_P(parse_tags(text), errors::REFUSED);
        ASSERT_OCCURRED_AS_P(parse_members(text), errors::REFUSED);
    }
}

/// @brief it should give a structure its number, and other tags none.
TEST(Item, ToJSON) {
    const x::json::json structure{
        {"name", "Motor"},
        {"type", ""},
        {"data_type", ""},
        {"dims", {8}},
        {"structure", 291},
    };
    EXPECT_EQ(
        (Item{.name = "Motor", .structure = 291, .dims = {8}}).to_json(),
        structure
    );
    const x::json::json tag{
        {"name", "Rate"},
        {"type", "REAL"},
        {"data_type", "float32"},
        {"dims", x::json::json::array()},
    };
    EXPECT_EQ(
        (Item{.name = "Rate", .type = "REAL", .data_type = x::telem::FLOAT32_T})
            .to_json(),
        tag
    );
}
}
