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

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/can/can.h"
#include "driver/can/port.h"
#include "driver/can/scan_task.h"
#include "driver/can/testutil.h"
#include "driver/task/task.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @returns a SocketCAN interface named name.
Interface socketcan(
    const std::string &name,
    std::optional<std::string> product = std::nullopt,
    std::optional<std::string> serial = std::nullopt
) {
    return Interface{
        .adapter = synnax::can::bus::SocketcanAdapter{.interface = name},
        .product = std::move(product),
        .serial = std::move(serial),
    };
}

struct Fixture {
    std::shared_ptr<testutil::Backend> backend = std::make_shared<testutil::Backend>();
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        nullptr
    );
    synnax::task::Task task{
        .key = x::uuid::create(),
        .name = SCAN_TASK_NAME,
        .type = SCAN_TASK_TYPE,
        .config_hash = "hash",
    };
    ScanTask scan{this->ctx, this->task, this->backend};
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

/// @brief it should answer a list interfaces command with the interfaces that the
/// backend finds, in its order.
TEST(ScanTask, ListsInterfaces) {
    Fixture f;
    f.backend->set_listing({
        .interfaces = {socketcan("can0", "PCAN-USB FD", "0042"), socketcan("vcan0")},
    });
    const auto status = f.exec(LIST_INTERFACES_CMD_TYPE);
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_EQ(status.message, "Listed CAN interfaces");
    ASSERT_EQ(status.name, SCAN_TASK_NAME);
    ASSERT_EQ(status.owner, synnax::task::resource_id(f.task.key));
    ASSERT_TRUE(status.details.running);
    ASSERT_EQ(status.details.cmd, "cmd");
    ASSERT_EQ(status.details.config_hash, "hash");
    ASSERT_EQ(x::json::json(status.details.data.value()), x::json::json::parse(R"({
            "interfaces": [
                {
                    "adapter": {"backend": "socketcan", "interface": "can0"},
                    "product": "PCAN-USB FD",
                    "serial": "0042"
                },
                {"adapter": {"backend": "socketcan", "interface": "vcan0"}}
            ],
            "failures": []
        })"));
}

/// @brief it should answer with an empty list when the backend finds no interface.
TEST(ScanTask, ListsNoInterfaces) {
    Fixture f;
    const auto status = f.exec(LIST_INTERFACES_CMD_TYPE);
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_EQ(
        x::json::json(status.details.data.value()),
        x::json::json::parse(R"({"interfaces": [], "failures": []})")
    );
}

/// @brief it should answer with the interfaces of one backend and the failures of the
/// others, as a warning.
TEST(ScanTask, ListsInterfacesBesideFailures) {
    Fixture f;
    f.backend->set_listing({
        .interfaces = {socketcan("can0")},
        .failures = {
            {
                .backend = synnax::can::bus::BACKEND_KVASER,
                .error = x::errors::Error(
                    transport::CRITICAL_ERROR,
                    "CANlib is missing."
                ),
            },
            {
                .backend = synnax::can::bus::BACKEND_GS_USB,
                .error = x::errors::Error(
                    transport::UNREACHABLE_ERROR,
                    "An adapter has no driver."
                ),
            },
        },
    });
    const auto status = f.exec(LIST_INTERFACES_CMD_TYPE);
    ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    ASSERT_EQ(status.message, "Failed to list all CAN interfaces");
    ASSERT_EQ(status.description, "CANlib is missing.\nAn adapter has no driver.");
    ASSERT_TRUE(status.details.running);
    ASSERT_EQ(status.details.cmd, "cmd");
    ASSERT_EQ(x::json::json(status.details.data.value()), x::json::json::parse(R"({
            "interfaces": [
                {"adapter": {"backend": "socketcan", "interface": "can0"}}
            ],
            "failures": [
                {"backend": "kvaser", "message": "CANlib is missing."},
                {"backend": "gs_usb", "message": "An adapter has no driver."}
            ]
        })"));
}

/// @brief it should reject a command that it does not accept.
TEST(ScanTask, UnknownCommand) {
    Fixture f;
    const auto status = f.exec("scan");
    ASSERT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    ASSERT_EQ(status.message, "Failed to execute command");
    ASSERT_EQ(status.description, "The task does not accept the 'scan' command.");
    ASSERT_EQ(status.details.cmd, "cmd");
}

/// @brief it should configure scan tasks, and leave the tasks of other integrations.
TEST(Factory, ConfiguresScanTask) {
    const auto factory = create_factory(std::make_shared<testutil::Backend>());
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
    auto [other, other_handled] = factory->configure_task(
        ctx,
        synnax::task::Task{.key = x::uuid::create(), .type = "opc_scan"},
        "",
        breaker
    );
    ASSERT_FALSE(other_handled);
    ASSERT_EQ(other, nullptr);
}
}
