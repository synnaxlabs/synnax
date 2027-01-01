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

#include "client/cpp/serial/port/json.gen.h"
#include "client/cpp/serial/port/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

#include "driver/bus/testutil/testutil.h"
#include "driver/serial/list.h"
#include "driver/serial/serial.h"
#include "driver/task/task.h"
#include "driver/transport/errors.h"

namespace driver::serial {
namespace {
/// @brief Fixture lists the ports of a host with the ports found, or whose listing
/// fails with err.
struct Fixture {
    std::vector<Entry> found;
    x::errors::Error err = x::errors::NIL;
    std::unique_ptr<task::Factory> factory = create_factory([this] {
        return std::pair{this->found, this->err};
    });

    /// @returns the reply to a list ports command.
    [[nodiscard]] synnax::task::Status list() const {
        return bus::testutil::exec_scan(
            *this->factory,
            SCAN_TASK_TYPE,
            synnax::task::Command{.type = LIST_PORTS_CMD_TYPE}
        );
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
    const auto status = f.list();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_EQ(status.message, "Listed serial ports");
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
        x::json::json(f.list().details.data.value()),
        x::json::json::parse(R"({"ports": []})")
    );
    f.found = {{.path = "COM3"}};
    ASSERT_EQ(
        x::json::json(f.list().details.data.value()),
        x::json::json::parse(R"({"ports": [{"path": "COM3"}]})")
    );
}

/// @brief it should answer with the reason when the host cannot list its ports.
TEST(SerialScanTask, ReportsListError) {
    Fixture f;
    f.err = x::errors::Error(
        transport::UNREACHABLE_ERROR,
        "failed to read /sys: Permission denied"
    );
    const auto status = f.list();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    ASSERT_EQ(status.message, "Failed to list serial ports");
    ASSERT_EQ(status.description, "failed to read /sys: Permission denied");
    ASSERT_FALSE(status.details.data.has_value());
}

/// @brief it should answer a list ports command from the ports of this host.
TEST(SerialScanTask, ListsPortsOfHost) {
    const auto status = bus::testutil::exec_scan(
        *create_factory(),
        SCAN_TASK_TYPE,
        synnax::task::Command{.type = LIST_PORTS_CMD_TYPE}
    );
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    ASSERT_TRUE(x::json::json(status.details.data.value()).at("ports").is_array());
}

/// @brief it should answer a connection test with the error of the open.
TEST(SerialScanTask, TestsConnection) {
    const synnax::serial::port::Port port{
        .rack = 1,
        .name = "scale",
        .path = "/dev/does-not-exist",
    };
    bus::testutil::expect_failed(
        bus::testutil::test_connection(
            *create_factory(),
            SCAN_TASK_TYPE,
            port.to_json()
        ),
        "failed to open serial port /dev/does-not-exist: "
    );
}
}
