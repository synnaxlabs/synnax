// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <memory>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/logix/connection/connection.h"
#include "driver/logix/scan_task.h"
#include "driver/logix/testutil/controller.h"
#include "driver/logix/testutil/record.h"
#include "driver/outbox/testutil/testutil.h"

namespace driver::logix {
namespace ctl = ::synnax::logix::controller;

/// @brief a simulated controller, and a scanner without a Core.
class LogixScanTest : public testing::Test {
protected:
    testutil::Controller controller;
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
    synnax::task::Task task{.key = x::uuid::create(), .name = "Allen-Bradley Scanner"};
    Scanner scanner{this->ctx, this->task, std::make_shared<connection::Groups>()};

    void SetUp() override { this->controller.start(); }

    /// @returns a record of a controller on this computer.
    static ctl::Controller local(const std::uint16_t port) {
        ctl::Controller record;
        record.key = x::uuid::create();
        record.rack = 12;
        record.name = "simulated";
        record.address = {.host = "127.0.0.1", .port = port};
        return record;
    }

    /// @returns the answer to a connection test with args.
    synnax::task::Status test_connection(const x::json::json &args) {
        return this->exec(TEST_CONNECTION_CMD_TYPE, args);
    }

    /// @returns the answer to a command.
    synnax::task::Status exec(const std::string &type, const x::json::json &args) {
        synnax::task::Command cmd{
            .task = this->task.key,
            .type = type,
            .key = "test",
            .args = args,
        };
        EXPECT_TRUE(this->scanner.exec(cmd, this->task, this->ctx));
        const auto statuses = this->ctx->snapshot();
        EXPECT_EQ(statuses.size(), 1);
        return statuses.empty() ? synnax::task::Status{} : statuses.back();
    }

    /// @returns the arguments of a connection test of the simulated controller.
    [[nodiscard]] x::json::json args(const std::string &path = "1,0") const {
        return {
            {"address", {{"host", "127.0.0.1"}, {"port", this->controller.port()}}},
            {"path", path},
        };
    }
};

/// @brief it should report a controller that answers, on one connection that stays
/// open.
TEST_F(LogixScanTest, Connected) {
    const auto record = local(this->controller.port());
    for (int i = 0; i < 3; i++) {
        const auto statuses = this->scanner.check({record});
        ASSERT_EQ(statuses.size(), 1);
        EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_SUCCESS);
        EXPECT_EQ(statuses[0].name, "simulated");
        EXPECT_EQ(statuses[0].message, "Controller connected");
        EXPECT_EQ(statuses[0].details.rack, 12);
        EXPECT_EQ(statuses[0].details.controller, record.key);
        EXPECT_TRUE(statuses[0].details.connected);
        EXPECT_EQ(statuses[0].owner, ctl::resource_id(record.key));
    }
    EXPECT_EQ(this->controller.accepted(), 1);
}

/// @brief it should report a controller that is off without hiding one that answers,
/// and report it as connected once it is on.
TEST_F(LogixScanTest, Off) {
    testutil::Controller off;
    off.start();
    const std::vector records{local(off.port()), local(this->controller.port())};
    off.stop();
    auto statuses = this->scanner.check(records);
    ASSERT_EQ(statuses.size(), 2);
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(statuses[0].message, "Failed to reach controller");
    EXPECT_EQ(
        statuses[0].description,
        "No answer from 127.0.0.1:" + std::to_string(off.port()) +
            ". Check that the controller is on, that the Driver can reach it, and that "
            "it has a free connection."
    );
    EXPECT_FALSE(statuses[0].details.connected);
    EXPECT_TRUE(statuses[1].details.connected);
    off.start();
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        this->scanner.check(records)[0].details.connected,
        std::chrono::seconds(20),
        std::chrono::milliseconds(10)
    );
}

/// @brief it should report a path that leads to no controller.
TEST_F(LogixScanTest, BadPath) {
    auto record = local(this->controller.port());
    record.path = "1,7";
    const auto statuses = this->scanner.check({record});
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].message, "Failed to reach controller");
    EXPECT_TRUE(statuses[0].description.contains("no controller at path 1,7"));
}

/// @brief it should report an address that the Driver cannot use.
TEST_F(LogixScanTest, BadHost) {
    auto record = local(this->controller.port());
    record.address.host = "::1";
    const auto statuses = this->scanner.check({record});
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_FALSE(statuses[0].details.connected);
    EXPECT_EQ(statuses[0].description, "\"::1\" is not a host name or an IPv4 address");
}

/// @brief it should close the connection to a controller that left the rack.
TEST_F(LogixScanTest, Removed) {
    static_cast<void>(this->scanner.check({local(this->controller.port())}));
    EXPECT_EQ(this->controller.connections(), 1);
    EXPECT_TRUE(this->scanner.check({}).empty());
    ASSERT_EVENTUALLY_EQ(this->controller.connections(), 0);
}

/// @brief it should answer a connection test with the product of the controller, and
/// close its connection.
TEST_F(LogixScanTest, TestConnection) {
    const auto status = this->test_connection(this->args());
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Connected to device");
    EXPECT_EQ(status.description, "1756-L83E/B, revision 33.011.");
    EXPECT_EQ(status.details.cmd, "test");
    ASSERT_EVENTUALLY_EQ(this->controller.connections(), 0);
}

/// @brief it should fail a connection test with the reason.
TEST_F(LogixScanTest, TestConnectionFails) {
    const auto status = this->test_connection(this->args("1,7"));
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to connect to device");
    EXPECT_TRUE(status.description.contains("no controller at path 1,7"));
}

/// @brief it should fail a connection test without an address.
TEST_F(LogixScanTest, TestConnectionInvalid) {
    const auto status = this->test_connection({{"path", "1,0"}});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to parse test command");
}

/// @brief it should answer a browse with the tags of the controller, and close its
/// connection.
TEST_F(LogixScanTest, BrowseTags) {
    this->controller.list("", {{"Rate", 0xCA}});
    const auto status = this->exec(BROWSE_CMD_TYPE, this->args());
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Browsed tags");
    EXPECT_EQ(status.details.cmd, "test");
    const x::json::json expected{
        {"items",
         {{
             {"name", "Rate"},
             {"type", "REAL"},
             {"data_type", "float32"},
             {"dims", x::json::json::array()},
         }}},
        {"truncated", false},
    };
    EXPECT_EQ(x::json::json(status.details.data.value()), expected);
    ASSERT_EVENTUALLY_EQ(this->controller.connections(), 0);
}

/// @brief it should answer a browse of a structure with its members, and say so when
/// the controller no longer has the structure.
TEST_F(LogixScanTest, BrowseMembers) {
    this->controller.set_layout(291, "MotorData", {{"Speed", 0xCA}});
    auto args = this->args();
    args["structure"] = 291;
    auto status = this->exec(BROWSE_CMD_TYPE, args);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.details.data.value().at("items")[0]["name"], "Speed");

    args["structure"] = 292;
    this->ctx->clear();
    status = this->exec(BROWSE_CMD_TYPE, args);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to browse tags");
    EXPECT_EQ(
        status.description,
        "The controller no longer has this structure. Browse again."
    );
}

/// @brief it should not wait for a whole listing when the controller is off.
TEST_F(LogixScanTest, BrowseOff) {
    const auto args = this->args();
    this->controller.stop();
    const auto start = std::chrono::steady_clock::now();
    const auto status = this->exec(BROWSE_CMD_TYPE, args);
    EXPECT_LT(std::chrono::steady_clock::now() - start, BROWSE_TIMEOUT / 2);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to browse tags");
    EXPECT_TRUE(status.description.contains("No answer from 127.0.0.1"));
}

/// @brief it should not say that a controller is off when only its list takes too long.
TEST_F(LogixScanTest, BrowseSlow) {
    this->controller.set_delay(std::chrono::milliseconds(100));
    Scanner impatient{
        this->ctx,
        this->task,
        std::make_shared<connection::Groups>(),
        std::chrono::milliseconds(20)
    };
    synnax::task::Command cmd{
        .task = this->task.key,
        .type = BROWSE_CMD_TYPE,
        .key = "test",
        .args = this->args(),
    };
    ASSERT_TRUE(impatient.exec(cmd, this->task, this->ctx));
    const auto statuses = this->ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(statuses[0].message, "Failed to browse tags");
    EXPECT_EQ(
        statuses[0].description,
        "The controller answered, but it did not send the whole list in time. Browse "
        "again when the controller is less busy."
    );
}

/// @brief it should fail a browse without an address.
TEST_F(LogixScanTest, BrowseInvalid) {
    const auto status = this->exec(BROWSE_CMD_TYPE, {{"path", "1,0"}});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to parse browse command");
}

/// @brief it should leave a command that it does not know to the scan task.
TEST_F(LogixScanTest, UnknownCommand) {
    synnax::task::Command cmd{.task = this->task.key, .type = "unknown"};
    EXPECT_FALSE(this->scanner.exec(cmd, this->task, this->ctx));
}

/// @brief it should save the status of each controller on its rack, and of no other.
TEST_F(LogixScanTest, SavesStatuses) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(testutil::create_rack(*client, "logix_scan_rack"));
    const auto other_rack = ASSERT_NIL_P(
        testutil::create_rack(*client, "logix_scan_other")
    );
    const auto record = ASSERT_NIL_P(
        testutil::create_record(*client, rack.key, this->controller)
    );
    const auto other = ASSERT_NIL_P(
        testutil::create_record(*client, other_rack.key, this->controller)
    );
    const auto core_ctx = std::make_shared<task::MockContext>(
        client,
        ::driver::outbox::testutil::open(client->statuses)
    );
    this->task.rack = rack.key;
    Scanner live(core_ctx, this->task, std::make_shared<connection::Groups>());
    ASSERT_NIL(live.scan({}));
    const auto retrieve = [&](const ctl::Key &key) {
        return client->logix.controllers.retrieve(key, {.include_status = true});
    };
    const auto scanned = ASSERT_NIL_P(retrieve(record.key));
    EXPECT_EQ(scanned.status.value().message, "Controller connected");
    const auto skipped = ASSERT_NIL_P(retrieve(other.key));
    EXPECT_EQ(skipped.status.value().message, "Waiting for the Driver");
}
}
