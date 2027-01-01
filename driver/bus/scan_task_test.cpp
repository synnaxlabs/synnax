// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <optional>
#include <string>
#include <utility>

#include "gtest/gtest.h"

#include "client/cpp/secret/secret.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/tcp/server/json.gen.h"
#include "client/cpp/tcp/server/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/scan_task.h"
#include "driver/secret/secret.h"
#include "driver/task/task.h"

namespace driver::bus {
namespace {
using synnax::tcp::server::Server;
using Grant = std::optional<synnax::secret::Grant>;

/// @brief Fixture runs commands on a scan task with scan.
struct Fixture {
    Scan scan{.type = "tcp_scan", .name = "TCP Scanner"};
    synnax::task::Task task{
        .key = x::uuid::create(),
        .name = "TCP Scanner",
        .type = "tcp_scan",
        .config_hash = "hash",
    };

    /// @returns the reply to a command of type with args.
    synnax::task::Status
    exec(const std::string &type, const x::json::json::object_t &args = {}) {
        const auto ctx = std::make_shared<task::MockContext>(nullptr);
        x::breaker::Breaker cancel;
        synnax::task::Command cmd{
            .task = this->task.key,
            .type = type,
            .key = "cmd",
            .args = args,
        };
        ScanTask(ctx, this->task, this->scan).exec(cmd, cancel);
        EXPECT_EQ(ctx->snapshot().size(), 1);
        return ctx->last_status();
    }

    /// @returns the reply to a test of server, whose test gives err.
    synnax::task::Status
    test(const x::json::json &server, const x::errors::Error &err) {
        this->scan.commands[TEST_CONNECTION_CMD_TYPE] = test_connection<Server>(
            [err](const Server &, const Grant &) { return err; }
        );
        return this->exec(TEST_CONNECTION_CMD_TYPE, {{"device", server}});
    }
};

/// @returns the JSON of a TCP server named oven.
x::json::json oven() {
    return Server{
        .rack = 1,
        .name = "oven",
        .address = {.host = "127.0.0.1", .port = 502},
    }
        .to_json();
}
}

/// @brief it should answer a command with the reply that the command fills in, about
/// the task and the command.
TEST(BusScanTask, AnswersWithReplyOfCommand) {
    Fixture f;
    f.scan.commands["list"] = [](const synnax::task::Command &cmd,
                                 const Grant &grant,
                                 synnax::task::Status &reply) {
        EXPECT_FALSE(grant.has_value());
        reply.variant = synnax::status::VARIANT_SUCCESS;
        reply.message = "Listed " + cmd.args.at("what").get<std::string>();
    };
    const auto reply = f.exec("list", {{"what", "ports"}});
    EXPECT_EQ(reply.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(reply.message, "Listed ports");
    EXPECT_EQ(reply.name, "TCP Scanner");
    EXPECT_EQ(reply.owner, synnax::task::resource_id(f.task.key));
    EXPECT_TRUE(reply.details.running);
    EXPECT_EQ(reply.details.cmd, "cmd");
    EXPECT_EQ(reply.details.config_hash, "hash");
}

/// @brief it should refuse a command that the scan does not have.
TEST(BusScanTask, RefusesUnknownCommand) {
    const auto reply = Fixture().exec("scan");
    EXPECT_EQ(reply.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(reply.message, "Failed to execute command");
    EXPECT_EQ(reply.description, "The task does not accept the 'scan' command.");
    EXPECT_EQ(reply.details.cmd, "cmd");
}

/// @brief it should run no command whose grant it cannot spend.
TEST(BusScanTask, RefusesInvalidGrant) {
    Fixture f;
    f.scan.reader = std::make_shared<secret::Reader>(nullptr, secret::Config{});
    f.scan.commands["test"] =
        [](const synnax::task::Command &, const Grant &, synnax::task::Status &) {
            ADD_FAILURE() << "the command ran";
        };
    const auto reply = f.exec("test", {{"grant", 12}});
    EXPECT_EQ(reply.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(reply.message, "Failed to spend grant");
    EXPECT_EQ(reply.description, "The grant argument must be the key of a grant.");
}

/// @brief it should give a connection test the device of the command, and say that it
/// passed.
TEST(TestConnection, PassesDeviceToTest) {
    Fixture f;
    std::string tested;
    f.scan.commands[TEST_CONNECTION_CMD_TYPE] = test_connection<Server>(
        [&tested](const Server &server, const Grant &) {
            tested = server.name;
            return x::errors::NIL;
        }
    );
    const auto reply = f.exec(TEST_CONNECTION_CMD_TYPE, {{"device", oven()}});
    EXPECT_EQ(tested, "oven");
    EXPECT_EQ(reply.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(reply.message, "Connection test passed");
    EXPECT_TRUE(reply.description.empty());
}

/// @brief it should describe the error of a failed test in a sentence.
TEST(TestConnection, DescribesErrorOfTest) {
    const auto reply = Fixture().test(
        oven(),
        x::errors::Error(x::errors::VALIDATION, "the host is empty")
    );
    EXPECT_EQ(reply.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(reply.message, "Connection test failed");
    EXPECT_EQ(reply.description, "the host is empty.");
}

/// @brief it should name the field of the device that it cannot read.
TEST(TestConnection, NamesInvalidField) {
    auto server = oven();
    server.erase("name");
    const auto reply = Fixture().test(server, x::errors::NIL);
    EXPECT_EQ(reply.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(reply.message, "Failed to parse test command");
    EXPECT_EQ(reply.description, "device.name: This field is required");
}
}
