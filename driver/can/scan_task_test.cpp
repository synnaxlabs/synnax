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

#include "client/cpp/can/bus/json.gen.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

#include "driver/bus/testutil/testutil.h"
#include "driver/can/adapter.h"
#include "driver/can/can.h"
#include "driver/can/port.h"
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

/// @brief Fixture runs the commands of the CAN scan task on a fake backend.
struct Fixture {
    std::shared_ptr<testutil::Backend> backend = std::make_shared<testutil::Backend>();
    std::unique_ptr<task::Factory> factory = create_factory(this->backend);

    /// @returns the reply to a list interfaces command.
    [[nodiscard]] synnax::task::Status list() const {
        return bus::testutil::exec_scan(
            *this->factory,
            SCAN_TASK_TYPE,
            synnax::task::Command{.type = LIST_INTERFACES_CMD_TYPE}
        );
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
    const auto status = f.list();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_EQ(status.message, "Listed CAN interfaces");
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
    const auto status = f.list();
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
    const auto status = f.list();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    ASSERT_EQ(status.message, "Failed to list all CAN interfaces");
    ASSERT_EQ(status.description, "CANlib is missing.\nAn adapter has no driver.");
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

/// @brief it should answer a connection test with what the backend finds, and never
/// open the interface.
TEST(ScanTask, TestsInterfaceWithoutOpen) {
    const Fixture f;
    const synnax::can::bus::Bus bus{
        .rack = 1,
        .name = "engine",
        .adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"},
    };
    const auto test = [&f, &bus] {
        return bus::testutil::test_connection(
            *f.factory,
            SCAN_TASK_TYPE,
            bus.to_json()
        );
    };
    bus::testutil::expect_passed(test());
    f.backend->fail_verify(x::errors::Error(MISSING_ERROR, "The host has no can0."));
    bus::testutil::expect_failed(test(), "The host has no can0.");
    EXPECT_EQ(f.backend->opens(), 0U);
}
}
