// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/status/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/serial/list.h"
#include "driver/serial/scan_task.h"
#include "driver/serial/serial.h"
#include "driver/task/task.h"
#include "driver/transport/errors.h"

namespace driver::serial {
namespace {
/// @brief Fixture is a scan task on a host with the ports found, or whose listing
/// fails with err.
struct Fixture {
    std::vector<Entry> found;
    x::errors::Error err = x::errors::NIL;
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        nullptr
    );
    synnax::task::Task task{
        .key = x::uuid::create(),
        .name = SCAN_TASK_NAME,
        .type = SCAN_TASK_TYPE,
        .config_hash = "hash",
    };
    ScanTask scan{
        this->ctx,
        this->task,
        [this] { return std::pair{this->found, this->err}; },
    };
    x::breaker::Breaker breaker;

    synnax::task::Status exec(const std::string &type) {
        synnax::task::Command cmd{
            .task = this->task.key,
            .type = type,
            .key = "cmd",
        };
        this->scan.exec(cmd, this->breaker);
        return this->ctx->statuses.back();
    }
};
}

/// @brief it should answer a list ports command with the ports that the host has, in
/// the order of the lister.
TEST(SerialScanTask, ListsPorts) {
    Fixture f;
    f.found = {
        {.path = "/dev/ttyS0"},
        {.path = "/dev/ttyUSB0", .description = "FT232R USB UART"},
    };
    const auto status = f.exec(LIST_PORTS_CMD_TYPE);
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_EQ(status.message, "Listed serial ports");
    ASSERT_EQ(status.name, SCAN_TASK_NAME);
    ASSERT_EQ(status.owner, synnax::task::resource_id(f.task.key));
    ASSERT_TRUE(status.details.running);
    ASSERT_EQ(status.details.cmd, "cmd");
    ASSERT_EQ(status.details.config_hash, "hash");
    ASSERT_EQ(x::json::json(status.details.data.value()), x::json::json::parse(R"({
            "ports": [
                {"path": "/dev/ttyS0"},
                {"path": "/dev/ttyUSB0", "description": "FT232R USB UART"}
            ]
        })"));
}

/// @brief it should list the ports of the host again on each command, so a port that
/// the user plugs in shows.
TEST(SerialScanTask, ListsAgainOnEachCommand) {
    Fixture f;
    ASSERT_EQ(
        x::json::json(f.exec(LIST_PORTS_CMD_TYPE).details.data.value()),
        x::json::json::parse(R"({"ports": []})")
    );
    f.found = {{.path = "COM3"}};
    ASSERT_EQ(
        x::json::json(f.exec(LIST_PORTS_CMD_TYPE).details.data.value()),
        x::json::json::parse(R"({"ports": [{"path": "COM3"}]})")
    );
}

/// @brief it should answer with the reason when the host cannot list its ports.
TEST(SerialScanTask, ReportsListError) {
    Fixture f;
    f.err = x::errors::Error(
        transport::UNREACHABLE_ERROR,
        "failed to list serial ports: Permission denied"
    );
    const auto status = f.exec(LIST_PORTS_CMD_TYPE);
    ASSERT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    ASSERT_EQ(status.message, "Failed to list serial ports");
    ASSERT_EQ(status.description, "failed to list serial ports: Permission denied");
    ASSERT_EQ(status.details.cmd, "cmd");
    ASSERT_FALSE(status.details.data.has_value());
}

/// @brief it should reject a command that it does not accept.
TEST(SerialScanTask, UnknownCommand) {
    Fixture f;
    const auto status = f.exec("scan");
    ASSERT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    ASSERT_EQ(status.message, "Failed to execute command");
    ASSERT_EQ(status.description, "The task does not accept the 'scan' command.");
    ASSERT_EQ(status.details.cmd, "cmd");
}

/// @brief it should answer a list ports command from the ports of this host.
TEST(SerialFactory, ConfiguresScanTaskThatListsHostPorts) {
    const auto factory = create_factory();
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    x::breaker::Breaker breaker;
    auto [scan, handled] = factory->configure_task(
        ctx,
        synnax::task::Task{
            .key = x::uuid::create(),
            .name = SCAN_TASK_NAME,
            .type = SCAN_TASK_TYPE,
        },
        "",
        breaker
    );
    ASSERT_TRUE(handled);
    ASSERT_NE(scan, nullptr);
    ASSERT_EQ(scan->name(), SCAN_TASK_NAME);
    synnax::task::Command cmd{.type = LIST_PORTS_CMD_TYPE, .key = "cmd"};
    scan->exec(cmd, breaker);
    ASSERT_EQ(ctx->statuses.size(), 1);
    const auto &status = ctx->statuses.back();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    ASSERT_TRUE(x::json::json(status.details.data.value()).at("ports").is_array());
}
}
