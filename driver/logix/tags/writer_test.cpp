// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstddef>
#include <cstdint>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/logix/address/address.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/tags/writer.h"
#include "driver/logix/testutil/controller.h"

namespace driver::logix::tags {
namespace {
using testutil::Service;

/// @brief a simulated controller and the writers of its tags.
class WriterTest : public testing::Test {
protected:
    testutil::Controller controller;
    connection::Batch batch;
    connection::Groups groups;

    void SetUp() override { this->controller.start(); }

    Writer writer(const std::vector<std::string> &names) {
        std::vector<address::Address> addresses;
        addresses.reserve(names.size());
        for (const auto &name: names)
            addresses.push_back(address::parse(name).first);
        return {
            addresses,
            connection::Config{.host = "127.0.0.1", .port = this->controller.port()},
            this->batch,
            this->groups.take(1)
        };
    }

    /// @returns the number of requests that change a tag.
    [[nodiscard]] std::size_t writes() const {
        return this->controller.requests(Service::WRITE_TAG) +
               this->controller.requests(Service::WRITE_TAG_FRAGMENTED) +
               this->controller.requests(Service::READ_MODIFY_WRITE);
    }
};

/// @brief asserts that the controller or the writer refused the command with the text.
void expect_refused(const Command &command, const std::string &text) {
    EXPECT_TRUE(command.error.matches(errors::REFUSED)) << command.error;
    EXPECT_EQ(command.error.data(), text);
}
}

/// @brief it should write tags, elements, and members, each in the type of the tag.
TEST_F(WriterTest, Writes) {
    this->controller.set<float>("Rate", 0);
    this->controller.set<bool>("Run", false);
    this->controller.set("Counts", std::vector<std::int16_t>{1, 2, 3});
    this->controller.set<std::int64_t>("Program:Main.Motor.Total", 0);
    auto writer = this->writer(
        {"Rate", "Run", "Counts[2]", "Program:Main.Motor.Total"}
    );
    ASSERT_NIL(writer.open());
    std::vector<Command> commands{
        {.position = 0, .value = 2.5},
        {.position = 1, .value = std::uint8_t{1}},
        {.position = 2, .value = 30.0F},
        {.position = 3, .value = std::int64_t{-9}},
    };
    ASSERT_NIL(writer.write(commands));
    for (const auto &command: commands)
        EXPECT_NIL(command.error);
    EXPECT_EQ(this->controller.get<float>("Rate"), std::vector{2.5F});
    EXPECT_EQ(this->controller.get<bool>("Run"), std::vector{true});
    EXPECT_EQ(
        this->controller.get<std::int16_t>("Counts"),
        (std::vector<std::int16_t>{1, 2, 30})
    );
    EXPECT_EQ(
        this->controller.get<std::int64_t>("Program:Main.Motor.Total"),
        std::vector<std::int64_t>{-9}
    );
}

/// @brief it should write only the tags that have a command.
TEST_F(WriterTest, SomeCommands) {
    this->controller.set<std::int32_t>("First", 1);
    this->controller.set<std::int32_t>("Second", 2);
    auto writer = this->writer({"First", "Second"});
    ASSERT_NIL(writer.open());
    std::vector<Command> commands{{.position = 1, .value = std::int32_t{20}}};
    ASSERT_NIL(writer.write(commands));
    EXPECT_EQ(this->writes(), 1);
    EXPECT_EQ(this->controller.get<std::int32_t>("First"), std::vector{1});
    EXPECT_EQ(this->controller.get<std::int32_t>("Second"), std::vector{20});
}

/// @brief it should change one bit of an integer or of a BOOL array, and leave the
/// others to the controller.
TEST_F(WriterTest, Bits) {
    this->controller.set<std::int32_t>("Status", 0b101);
    std::vector<bool> flags(64);
    flags[32] = flags[34] = true;
    this->controller.set_bits("Flags", flags);
    auto writer = this->writer({"Status.1", "Status.0", "Flags[33]", "Flags[34]"});
    ASSERT_NIL(writer.open());
    std::vector<Command> commands{
        {.position = 0, .value = std::uint8_t{1}},
        {.position = 1, .value = std::uint8_t{0}},
        {.position = 2, .value = 1.0},
        {.position = 3, .value = 0.0},
    };
    ASSERT_NIL(writer.write(commands));
    for (const auto &command: commands)
        EXPECT_NIL(command.error);
    EXPECT_EQ(this->controller.get<std::int32_t>("Status"), std::vector{0b110});
    flags[33] = true;
    flags[34] = false;
    EXPECT_EQ(this->controller.get_bits("Flags"), flags);
    EXPECT_EQ(this->controller.requests(Service::READ_MODIFY_WRITE), 4);
    EXPECT_EQ(this->writes(), 4);
}

/// @brief it should refuse a value that the tag does not hold, and write the others.
TEST_F(WriterTest, OutOfRange) {
    this->controller.set<std::int8_t>("Small", 1);
    this->controller.set<std::int32_t>("Status", 0);
    auto writer = this->writer({"Small", "Status.3", "Status"});
    std::vector<Command> commands{
        {.position = 0, .value = 300.0},
        {.position = 1, .value = 2.0},
        {.position = 2, .value = 4.0},
    };
    ASSERT_NIL(writer.write(commands));
    expect_refused(commands[0], "300 is out of range for a SINT tag");
    expect_refused(commands[1], "2 is out of range for a BOOL tag");
    EXPECT_NIL(commands[2].error);
    EXPECT_EQ(this->controller.get<std::int8_t>("Small"), std::vector<std::int8_t>{1});
    EXPECT_EQ(this->controller.get<std::int32_t>("Status"), std::vector{4});
}

/// @brief it should refuse a command to a missing tag, and ask for it again at the next
/// command.
TEST_F(WriterTest, TagAppears) {
    auto writer = this->writer({"Late"});
    ASSERT_NIL(writer.open());
    std::vector<Command> commands{{.position = 0, .value = 3.0}};
    ASSERT_NIL(writer.write(commands));
    expect_refused(
        commands[0],
        "the controller has no tag or array element of this name"
    );
    this->controller.set<std::int32_t>("Late", 0);
    ASSERT_NIL(writer.write(commands));
    EXPECT_NIL(commands[0].error);
    EXPECT_EQ(this->controller.get<std::int32_t>("Late"), std::vector{3});
}

/// @brief it should write the first command after a download changed the type of its
/// tag.
TEST_F(WriterTest, TypeChanges) {
    this->controller.set<std::int32_t>("Value", 1);
    auto writer = this->writer({"Value"});
    std::vector<Command> commands{{.position = 0, .value = 2.5}};
    ASSERT_NIL(writer.write(commands));
    EXPECT_EQ(this->controller.get<std::int32_t>("Value"), std::vector{2});
    this->controller.set<float>("Value", 0);
    ASSERT_NIL(writer.write(commands));
    EXPECT_NIL(commands[0].error);
    EXPECT_EQ(this->controller.get<float>("Value"), std::vector{2.5F});
}

/// @brief it should refuse a command when the controller refuses the write twice.
TEST_F(WriterTest, Denied) {
    this->controller.set<std::int32_t>("Secret", 1);
    auto writer = this->writer({"Secret"});
    ASSERT_NIL(writer.open());
    this->controller.deny("Secret");
    std::vector<Command> commands{{.position = 0, .value = 2.0}};
    ASSERT_NIL(writer.write(commands));
    expect_refused(
        commands[0],
        "the controller does not allow it: check External Access in the properties of "
        "the tag"
    );
}

/// @brief it should never send a command after the write that carried it failed.
TEST_F(WriterTest, Outage) {
    this->controller.set<std::int32_t>("Count", 1);
    auto writer = this->writer({"Count"});
    ASSERT_NIL(writer.open());
    this->controller.stop();
    std::vector<Command> commands{{.position = 0, .value = 2.0}};
    ASSERT_OCCURRED_AS(writer.write(commands), errors::UNREACHABLE);
    this->controller.start();
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        writer.open(),
        std::chrono::seconds(20),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(this->writes(), 0);
    EXPECT_EQ(this->controller.get<std::int32_t>("Count"), std::vector{1});
    ASSERT_NIL(writer.write(commands));
    EXPECT_EQ(this->controller.get<std::int32_t>("Count"), std::vector{2});
}

/// @brief it should send nothing when finding the tag took longer than the timeout, and
/// send the command on the next call.
TEST_F(WriterTest, SlowToFind) {
    auto writer = this->writer({"Counts[1]"});
    ASSERT_NIL(writer.open());
    this->controller.set("Counts", std::vector<std::int32_t>{1, 2});
    this->controller.set_delay(connection::REQUEST_TIMEOUT * 3 / 5);
    std::vector<Command> commands{{.position = 0, .value = 9.0}};
    ASSERT_OCCURRED_AS(writer.write(commands), errors::UNREACHABLE);
    EXPECT_EQ(this->writes(), 0);
    this->controller.set_delay(std::chrono::milliseconds(0));
    ASSERT_NIL(writer.write(commands));
    EXPECT_EQ(
        this->controller.get<std::int32_t>("Counts"),
        (std::vector<std::int32_t>{1, 9})
    );
}
}
