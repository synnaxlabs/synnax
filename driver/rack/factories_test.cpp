// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/os/os.h"

#include "driver/can/can.h"
#include "driver/http/scan_task.h"
#include "driver/labjack/names.h"
#include "driver/ni/names.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/rack/rack.h"
#include "driver/serial/serial.h"
#include "driver/tcp/tcp.h"
#include "driver/udp/udp.h"
#include "driver/version/version.h"
#include "driver/websocket/websocket.h"

namespace driver::rack {
namespace {
/// @brief returns a mock task context with no client and an open outbox.
std::shared_ptr<task::MockContext> mock_context() {
    return std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
}

/// @returns a factory of the integrations that cfg runs, with no client.
std::unique_ptr<task::Factory> new_factory(const Config &cfg) {
    return cfg.new_factory(nullptr, std::make_shared<x::thread::rt::Manager>());
}

/// @returns the task that factory configures from t under the command cmd, and whether
/// factory handles t.
std::pair<std::unique_ptr<task::Task>, bool> configure(
    task::Factory &factory,
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &t,
    const std::string &cmd
) {
    x::breaker::Breaker cancel;
    cancel.start();
    auto res = factory.configure_task(ctx, t, cmd, cancel);
    cancel.stop();
    return res;
}
}

/// @brief it should build a factory for each integration in the build whether or not
/// its library loads.
TEST(RackFactoriesTest, BuildsFactoriesForBuiltIntegrations) {
    const std::vector<std::pair<std::string, std::string>> scanners = {
        {ni::INTEGRATION_NAME, ni::SCAN_TASK_TYPE},
        {labjack::INTEGRATION_NAME, labjack::SCAN_TASK_TYPE},
    };
    const Config cfg{.integrations = {ni::INTEGRATION_NAME, labjack::INTEGRATION_NAME}};
    const auto factory = new_factory(cfg);
    const auto ctx = mock_context();
    const auto built = built_integrations();
    for (const auto &[integration, type]: scanners) {
        if (std::ranges::find(built, integration) == built.end()) continue;
        // An invalid config stops the configure before it loads a library or builds a
        // scanner, which needs a client.
        const auto [tsk, handled] = configure(
            *factory,
            ctx,
            synnax::task::Task{
                .rack = 1,
                .name = type,
                .type = type,
                .config = {{"rate", "fast"}}
            },
            task::NO_COMMAND
        );
        EXPECT_TRUE(handled) << type;
        EXPECT_EQ(tsk, nullptr) << type;
    }
}

#ifndef SYNNAX_NILINUXRT
/// @brief it should build LabJack into the Driver on Windows, macOS, and Linux.
TEST(RackFactoriesTest, BuildsLabJack) {
    const auto built = built_integrations();
    EXPECT_NE(std::ranges::find(built, labjack::INTEGRATION_NAME), built.end());
}
#endif

/// @brief it should build CAN into every Driver but the one for macOS, and configure
/// its read and write tasks when a config runs CAN.
TEST(RackFactoriesTest, ConfiguresCANTasks) {
    const bool supported = x::os::get() != x::os::MACOS_NAME;
    const auto built = built_integrations();
    EXPECT_EQ(std::ranges::contains(built, can::INTEGRATION_NAME), supported);
    const auto factory = new_factory({.integrations = {can::INTEGRATION_NAME}});
    const std::vector<std::pair<std::string, std::string>> tasks = {
        {can::READ_TASK_TYPE, "entries: at least one entry must be enabled"},
        {can::WRITE_TASK_TYPE, "targets: at least one target must be enabled"},
    };
    for (const auto &[type, field]: tasks) {
        const auto ctx = mock_context();
        const auto [tsk, handled] = configure(
            *factory,
            ctx,
            synnax::task::Task{.name = "t", .type = type},
            "start-cmd"
        );
        EXPECT_EQ(handled, supported) << type;
        EXPECT_EQ(tsk, nullptr) << type;
        if (!supported) continue;
        const auto statuses = ctx->snapshot();
        ASSERT_EQ(statuses.size(), 1) << type;
        EXPECT_EQ(statuses.front().variant, synnax::status::VARIANT_ERROR) << type;
        EXPECT_EQ(statuses.front().message, "Failed to configure task") << type;
        EXPECT_EQ(
            statuses.front().description,
            "device: this field is required\n" + field
        ) << type;
    }
}

/// @brief it should answer the boot start of a disabled scanner with only a disabled
/// status, so the scanner never shows as starting.
TEST(RackFactoriesTest, DisabledScannerAtBootNeverShowsAsStarting) {
    const std::vector<std::pair<std::string, std::string>> scanners = {
        {http::INTEGRATION_NAME, http::SCAN_TASK_TYPE},
        {opcua::INTEGRATION_NAME, opcua::SCAN_TASK_TYPE},
    };
    const Config cfg{.integrations = {http::INTEGRATION_NAME, opcua::INTEGRATION_NAME}};
    const auto factory = new_factory(cfg);
    for (const auto &[integration, type]: scanners) {
        const auto ctx = std::make_shared<task::MockContext>(nullptr);
        const auto [tsk, handled] = configure(
            *factory,
            ctx,
            synnax::task::Task{
                .rack = 1,
                .name = type,
                .type = type,
                .config = {{"disabled", true}}
            },
            task::NO_COMMAND
        );
        EXPECT_TRUE(handled) << type;
        ASSERT_NE(tsk, nullptr) << type;
        const auto statuses = ctx->snapshot();
        ASSERT_EQ(statuses.size(), 1) << type;
        EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_DISABLED) << type;
        EXPECT_EQ(statuses[0].message, "Scanner disabled") << type;
        EXPECT_FALSE(statuses[0].details.running) << type;
        tsk->stop(false);
    }
}

/// @brief it should fail a start of a task whose integration the configuration turns
/// off, and name the integration.
TEST(RackFactoriesTest, DisabledIntegrationNamesItself) {
    const Config cfg{.integrations = {}};
    const auto factory = new_factory(cfg);
    const auto ctx = mock_context();
    for (const auto &type: {std::string("modbus_read"), arc::TASK_TYPE}) {
        const auto [tsk, handled] = configure(
            *factory,
            ctx,
            synnax::task::Task{.name = type, .type = type},
            "start-cmd"
        );
        EXPECT_TRUE(handled) << type;
        EXPECT_EQ(tsk, nullptr) << type;
    }
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), 2);
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(statuses[0].message, "Failed to configure task");
    EXPECT_EQ(
        statuses[0].description,
        "The configuration of this Driver turns off the 'modbus' integration. Turn it "
        "on in the Driver configuration, then restart the Driver."
    );
    EXPECT_EQ(statuses[0].details.cmd, "start-cmd");
    EXPECT_EQ(
        statuses[1].description,
        "The configuration of this Driver turns off the 'arc' integration. Turn it on "
        "in the Driver configuration, then restart the Driver."
    );
}

/// @brief it should leave a task of a type that no integration knows to the task
/// manager.
TEST(RackFactoriesTest, UnknownTypeIsNotHandled) {
    const Config cfg{.integrations = {}};
    const auto factory = new_factory(cfg);
    const auto ctx = mock_context();
    const auto [tsk, handled] = configure(
        *factory,
        ctx,
        synnax::task::Task{.name = "t", .type = "nimbus_read"},
        "start-cmd"
    );
    EXPECT_FALSE(handled);
    EXPECT_EQ(tsk, nullptr);
    EXPECT_TRUE(ctx->snapshot().empty());
}

/// @brief it should refuse a task of every integration and name both versions when the
/// Core runs another minor.
TEST(RackFactoriesTest, IncompatibleCoreRefusesEveryIntegration) {
    Config cfg{.integrations = built_integrations()};
    cfg.incompatible_core_version = "99.1.0";
    const auto factory = new_factory(cfg);
    const auto ctx = mock_context();
    const auto built = built_integrations();
    for (const auto &integration: built) {
        const auto type = integration + "_read";
        const auto [tsk, handled] = configure(
            *factory,
            ctx,
            synnax::task::Task{.name = type, .type = type},
            "start-cmd"
        );
        EXPECT_TRUE(handled) << type;
        EXPECT_EQ(tsk, nullptr) << type;
    }
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), built.size());
    for (const auto &stat: statuses) {
        EXPECT_EQ(stat.variant, synnax::status::VARIANT_ERROR);
        EXPECT_EQ(stat.message, "Failed to configure task");
        EXPECT_EQ(
            stat.description,
            "Driver " + std::string(driver::version::get()) +
                " cannot work with Core 99.1.0. Install the Driver release that "
                "matches the Core, then restart the Driver."
        );
        EXPECT_EQ(stat.details.cmd, "start-cmd");
    }
}

/// @brief it should write a stopped error status for a task that it refuses at boot
/// when the Core runs another minor.
TEST(RackFactoriesTest, IncompatibleCoreStopsTasksAtBoot) {
    Config cfg{.integrations = built_integrations()};
    cfg.incompatible_core_version = "99.1.0";
    const auto factory = new_factory(cfg);
    const auto ctx = mock_context();
    const auto [tsk, handled] = configure(
        *factory,
        ctx,
        synnax::task::Task{.name = "t", .type = http::INTEGRATION_NAME + "_read"},
        task::NO_COMMAND
    );
    EXPECT_TRUE(handled);
    EXPECT_EQ(tsk, nullptr);
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_FALSE(statuses[0].details.running);
    EXPECT_EQ(
        statuses[0].description,
        "Driver " + std::string(driver::version::get()) +
            " cannot work with Core 99.1.0. Install the Driver release that matches "
            "the Core, then restart the Driver."
    );
}

/// @brief it should only log a boot refusal of a task whose integration the
/// configuration turns off.
TEST(RackFactoriesTest, DisabledIntegrationLogsAtBoot) {
    const Config cfg{.integrations = {}};
    const auto factory = new_factory(cfg);
    const auto ctx = mock_context();
    const auto [tsk, handled] = configure(
        *factory,
        ctx,
        synnax::task::Task{.name = "t", .type = http::INTEGRATION_NAME + "_read"},
        task::NO_COMMAND
    );
    EXPECT_TRUE(handled);
    EXPECT_EQ(tsk, nullptr);
    EXPECT_TRUE(ctx->snapshot().empty());
}

namespace {
/// @returns the status of a commanded configure of an empty read task of type, under a
/// config that runs integrations.
synnax::task::Status
read_status(const std::string &type, const std::vector<std::string> &integrations) {
    const Config cfg{.integrations = integrations};
    const auto factory = new_factory(cfg);
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto [tsk, handled] = configure(
        *factory,
        ctx,
        synnax::task::Task{.name = "t", .type = type},
        "start-cmd"
    );
    EXPECT_TRUE(handled);
    EXPECT_EQ(tsk, nullptr);
    const auto statuses = ctx->snapshot();
    EXPECT_EQ(statuses.size(), 1);
    return statuses.empty() ? synnax::task::Status{} : statuses.front();
}

/// @brief BUS holds the name and the read task type of each bus integration.
const std::vector<std::pair<std::string, std::string>> BUS = {
    {serial::INTEGRATION_NAME, serial::READ_TASK_TYPE},
    {tcp::INTEGRATION_NAME, tcp::READ_TASK_TYPE},
    {udp::INTEGRATION_NAME, udp::READ_TASK_TYPE},
    {websocket::INTEGRATION_NAME, websocket::READ_TASK_TYPE},
};
}

/// @brief it should configure the tasks of a bus integration that a config names.
TEST(RackFactoriesTest, ListedBusIntegrationConfiguresItsTasks) {
    for (const auto &[name, type]: BUS) {
        const auto status = read_status(type, {name});
        EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
        EXPECT_EQ(status.message, "Failed to configure task");
        EXPECT_EQ(
            status.description,
            "device: this field is required\nentries: at least one entry must be enabled"
        );
    }
}
}
