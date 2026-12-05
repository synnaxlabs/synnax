// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cerrno>
#include <chrono>
#include <thread>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/scan_task.h"
#include "driver/modbus/scan_task.h"
#include "driver/modbus/testutil/server.h"
#include "driver/modbus/testutil/slave.h"
#include "driver/outbox/testutil/testutil.h"

namespace driver::modbus {
/// @brief it should successfully test connection to Modbus device.
TEST(ScanTask, testConnection) {
    x::breaker::Breaker cancel;
    auto slave = testutil::Slave(testutil::SlaveConfig{.port = 1664});
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    auto ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );

    synnax::task::Task t;
    t.key = x::uuid::create();
    t.type = "modbus_scan";

    auto dev_manager = std::make_shared<device::Manager>();

    const auto cfg = ScanTaskConfig{};
    auto scan_task = std::make_unique<common::ScanTask>(
        std::make_unique<Scanner>(ctx, t, dev_manager),
        ctx,
        t,
        x::breaker::default_config(t.name),
        cfg
    );

    auto conn_cfg = device::ConnectionConfig{"127.0.0.1", 1664};
    auto cmd_args = x::json::json{{"connection", conn_cfg.to_json()}};
    auto cmd = synnax::task::Command{
        .task = t.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "electric_boogaloo",
        .args = cmd_args
    };

    cancel.start();
    scan_task->exec(cmd, cancel);
    cancel.stop();
    ASSERT_EQ(ctx->statuses.size(), 1);
    auto first = ctx->statuses[0];
    EXPECT_EQ(first.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(first.owner, synnax::task::resource_id(t.key));
    EXPECT_EQ(first.details.cmd, cmd.key);
    EXPECT_EQ(first.message, "Connected to device");
}

namespace srv = ::synnax::modbus::server;

/// @brief it should test the stored connection of a typed server.
TEST(ScanTask, testServerConnection) {
    testutil::Slave slave(testutil::SlaveConfig{.port = 1681});
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    auto ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
    synnax::task::Task t;
    t.key = x::uuid::create();
    Scanner scanner(ctx, t, std::make_shared<device::Manager>());
    srv::RequestPolicy policy;
    policy.delay = x::telem::MILLISECOND * 300;
    synnax::task::Command cmd{
        .task = t.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "typed",
        .args = {
            {"server_connection",
             srv::to_json(
                 testutil::to_server(device::ConnectionConfig{"127.0.0.1", 1681})
             )},
            {"request_policy", policy.to_json()},
        },
    };

    ASSERT_TRUE(scanner.exec(cmd, t, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->statuses[0].message, "Connected to device");
    EXPECT_EQ(slave.requests(MODBUS_FC_READ_HOLDING_REGISTERS), 1);
}

/// @brief it should reject a typed server connection that it cannot parse.
TEST(ScanTask, testInvalidServerConnection) {
    auto ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
    synnax::task::Task t;
    t.key = x::uuid::create();
    Scanner scanner(ctx, t, std::make_shared<device::Manager>());
    synnax::task::Command cmd{
        .task = t.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "typed",
        .args = {{"server_connection", {{"transport", "udp"}}}},
    };

    ASSERT_TRUE(scanner.exec(cmd, t, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->statuses[0].message, "Failed to parse test command");
}

/// @brief it should keep no legacy devices, since it checks the servers on the rack.
TEST(ScanTask, testConfigKeepsNoDevices) {
    auto ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
    synnax::task::Task t;
    const Scanner scanner(ctx, t, std::make_shared<device::Manager>());
    const auto cfg = scanner.config();
    EXPECT_FALSE(cfg.make.has_value());
    EXPECT_EQ(cfg.log_prefix, "[modbus.scan_task]");
}

TEST(ScanTask, testExecReturnsFalseForUnknownCommand) {
    auto ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.type = "modbus_scan";
    auto dev_manager = std::make_shared<device::Manager>();

    Scanner scanner(ctx, t, dev_manager);
    synnax::task::Command cmd{.task = t.key, .type = "unknown_command"};
    bool handled = scanner.exec(cmd, t, ctx);
    EXPECT_FALSE(handled);
}

namespace {
/// @returns the connection to a unit on the local test slave. A timeout runs from the
/// send, so a slow accept counts against it. Only a silent unit should take a short
/// one.
device::ConnectionConfig local_connection(
    const int port,
    const int unit_id = MODBUS_TCP_SLAVE,
    const int timeout_ms = 10000
) {
    device::ConnectionConfig cfg{"127.0.0.1", static_cast<std::uint16_t>(port)};
    cfg.unit_id = static_cast<std::uint8_t>(unit_id);
    cfg.timeout = x::telem::MILLISECOND * timeout_ms;
    cfg.retries = 0;
    return cfg;
}

/// @returns a server on a unit of the local test slave.
srv::Server local_server(
    const int port,
    const int unit_id = MODBUS_TCP_SLAVE,
    const int timeout_ms = 10000
) {
    return testutil::to_server(local_connection(port, unit_id, timeout_ms), 0);
}

/// @returns the status of one check of a single server.
srv::Status check(Scanner &scanner, const srv::Server &server) {
    const auto statuses = scanner.check({server});
    EXPECT_EQ(statuses.size(), 1);
    return statuses.empty() ? srv::Status{} : statuses[0];
}

/// @returns a scanner of a task with no rack, for checks that need no Core.
std::unique_ptr<Scanner> local_scanner(
    const std::shared_ptr<device::Manager> &devices =
        std::make_shared<device::Manager>()
) {
    auto ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
    synnax::task::Task t;
    t.key = x::uuid::create();
    return std::make_unique<Scanner>(ctx, t, devices);
}
}

/// @brief it should report a server that answers as connected.
TEST(ScanTask, testCheckReportsConnectedServer) {
    testutil::Slave slave(testutil::SlaveConfig{.port = 1665});
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    const auto scanner = local_scanner();
    const auto server = local_server(1665);

    const auto status = check(*scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Server connected");
    EXPECT_EQ(status.name, server.name);
    EXPECT_EQ(status.owner, srv::resource_id(server.key));
    EXPECT_EQ(status.details.server, server.key);
    EXPECT_TRUE(status.details.connected);
}

/// @brief it should report a server that refuses the connection.
TEST(ScanTask, testCheckReportsUnreachableServer) {
    const auto scanner = local_scanner();
    const auto status = check(*scanner, local_server(9999));
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to reach server");
    EXPECT_FALSE(status.details.connected);
}

/// @brief it should keep the connection to a server open between scans.
TEST(ScanTask, testScanKeepsConnectionOpen) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.port = 1660;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    const auto scanner = local_scanner();
    const auto server = local_server(1660);

    for (int i = 0; i < 3; i++)
        EXPECT_EQ(check(*scanner, server).variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(slave.connections(), 1);
    EXPECT_EQ(slave.requests(MODBUS_FC_READ_HOLDING_REGISTERS), 3);
}

/// @brief it should close the connection of a server that left the rack.
TEST(ScanTask, testCheckReleasesRemovedServer) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.port = 1682;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    const auto scanner = local_scanner();
    const auto server = local_server(1682);

    check(*scanner, server);
    EXPECT_TRUE(scanner->check({}).empty());
    check(*scanner, server);
    EXPECT_EQ(slave.connections(), 2);
}

/// @brief it should skip the probe of a server that answered a task since the last
/// scan.
TEST(ScanTask, testScanSkipsProbeAfterTaskReply) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.port = 1661;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    auto devs = std::make_shared<device::Manager>();
    const auto scanner = local_scanner(devs);
    const auto server = local_server(1661, 2);
    device::ConnectionConfig task_conn{"127.0.0.1", 1661};
    task_conn.unit_id = 2;
    auto task_dev = ASSERT_NIL_P(devs->acquire(task_conn));

    check(*scanner, server);
    EXPECT_EQ(slave.requests(MODBUS_FC_READ_HOLDING_REGISTERS), 1);
    uint8_t bit = 0;
    ASSERT_NIL(task_dev->read_bits(device::Coil, 0, 1, &bit));
    EXPECT_EQ(check(*scanner, server).variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(slave.requests(MODBUS_FC_READ_HOLDING_REGISTERS), 1);
    check(*scanner, server);
    EXPECT_EQ(slave.requests(MODBUS_FC_READ_HOLDING_REGISTERS), 2);
}

/// @brief it should report a server whose unit does not answer, even though it accepts
/// the connection.
TEST(ScanTask, testScanReportsSilentUnit) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.port = 1662;
    slave_cfg.silent_units = {5};
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    const auto scanner = local_scanner();

    const auto status = check(*scanner, local_server(1662, 5, 50));
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to reach server");
    EXPECT_EQ(status.description, modbus_strerror(ETIMEDOUT));
    ASSERT_TRUE(status.details.stats.has_value());
    EXPECT_EQ(status.details.stats.value().timeouts, 1);
}

/// @brief it should report the request counters of a server in its status.
TEST(ScanTask, testScanReportsRequestStats) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.port = 1678;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    const auto scanner = local_scanner();
    const auto server = local_server(1678);

    check(*scanner, server);
    const auto status = check(*scanner, server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_TRUE(status.details.stats.has_value());
    const auto stats = status.details.stats.value();
    EXPECT_EQ(stats.requests, 2);
    EXPECT_EQ(stats.retries, 0);
    EXPECT_EQ(stats.timeouts, 0);
    EXPECT_EQ(stats.exceptions, 0);
    EXPECT_GT(stats.max_response, x::telem::TimeSpan(0));
}

class ScanTaskCore : public ::testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client;
    std::shared_ptr<task::MockContext> ctx;
    synnax::rack::Rack rack;
    synnax::task::Task task;

    void SetUp() override {
        client = std::make_shared<synnax::Synnax>(new_test_client());
        ctx = std::make_shared<task::MockContext>(
            client,
            ::driver::outbox::testutil::open(client->statuses)
        );
        rack = ASSERT_NIL_P(client->racks.create("modbus_scan_task_test_rack"));
        task = synnax::task::Task{
            .rack = rack.key,
            .name = "Modbus Scan Task Test",
            .type = "modbus_scan",
        };
    }

    /// @returns the status that the Core holds for server.
    [[nodiscard]] srv::Status stored_status(const srv::Server &server) const {
        const auto stored = ASSERT_NIL_P(
            this->client->modbus.servers.retrieve(server.key, {.include_status = true})
        );
        EXPECT_TRUE(stored.status.has_value());
        return stored.status.value_or(srv::Status{});
    }
};

/// @brief it should check each server on the rack and save its status.
TEST_F(ScanTaskCore, testScanSavesServerStatuses) {
    testutil::Slave slave(testutil::SlaveConfig{.port = 1683});
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    Scanner scanner(ctx, task, std::make_shared<device::Manager>());
    const auto live = ASSERT_NIL_P(
        testutil::create_server(*client, rack.key, local_connection(1683))
    );
    const auto down = ASSERT_NIL_P(
        testutil::create_server(*client, rack.key, local_connection(9998))
    );

    EXPECT_TRUE(ASSERT_NIL_P(scanner.scan({})).empty());
    const auto connected = stored_status(live);
    EXPECT_EQ(connected.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(connected.message, "Server connected");
    EXPECT_EQ(connected.details.rack, rack.key);
    EXPECT_EQ(connected.details.server, live.key);
    EXPECT_TRUE(connected.details.connected);
    EXPECT_TRUE(connected.details.stats.has_value());
    const auto unreachable = stored_status(down);
    EXPECT_EQ(unreachable.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(unreachable.message, "Failed to reach server");
    EXPECT_FALSE(unreachable.details.connected);
}

/// @brief it should leave the servers on other racks alone.
TEST_F(ScanTaskCore, testScanSkipsOtherRacks) {
    testutil::Slave slave(testutil::SlaveConfig{.port = 1684});
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    Scanner scanner(ctx, task, std::make_shared<device::Manager>());
    const auto other = ASSERT_NIL_P(client->racks.create("modbus_scan_other_rack"));
    const auto server = ASSERT_NIL_P(
        testutil::create_server(*client, other.key, local_connection(1684))
    );

    ASSERT_NIL_P(scanner.scan({}));
    EXPECT_EQ(stored_status(server).message, "Waiting for the Driver");
    EXPECT_EQ(slave.connections(), 0);
}

/// @brief it should test a connection while a scan waits on a silent server.
TEST(ScanTask, testConnectionDuringSlowScan) {
    testutil::SlaveConfig silent_cfg;
    silent_cfg.port = 1666;
    silent_cfg.silent_units = {5};
    testutil::Slave silent(silent_cfg);
    ASSERT_NIL(silent.start());
    x::defer::defer stop_silent([&silent] { silent.stop(); });
    testutil::Slave live(testutil::SlaveConfig{.port = 1667});
    ASSERT_NIL(live.start());
    x::defer::defer stop_live([&live] { live.stop(); });
    auto ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
    synnax::task::Task t;
    t.key = x::uuid::create();
    Scanner scanner(ctx, t, std::make_shared<device::Manager>());
    const auto slow = local_server(1666, 5, 2000);
    std::thread scanning([&] { check(scanner, slow); });
    x::defer::defer join([&scanning] { scanning.join(); });
    std::this_thread::sleep_for(std::chrono::milliseconds(200));
    synnax::task::Command cmd{
        .task = t.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "test",
        .args = {{"connection", local_connection(1667).to_json()}},
    };

    const auto start = std::chrono::steady_clock::now();
    ASSERT_TRUE(scanner.exec(cmd, t, ctx));
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(1));
    ASSERT_EQ(ctx->statuses.size(), 1);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should wait the request delay of the tested device after a task's request
/// on the shared connection.
TEST(ScanTask, testConnectionWaitsRequestDelay) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.port = 1680;
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    auto ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
    synnax::task::Task t;
    t.key = x::uuid::create();
    auto devs = std::make_shared<device::Manager>();
    Scanner scanner(ctx, t, devs);
    auto task_dev = ASSERT_NIL_P(
        devs->acquire(device::ConnectionConfig{"127.0.0.1", 1680})
    );
    synnax::task::Command cmd{
        .task = t.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "test",
        .args = {
            {"connection", local_connection(1680).to_json()},
            {"requests", {{"delay_ms", 300}}},
        },
    };

    uint8_t bit = 0;
    ASSERT_NIL(task_dev->read_bits(device::Coil, 0, 1, &bit));
    const auto start = std::chrono::steady_clock::now();
    ASSERT_TRUE(scanner.exec(cmd, t, ctx));
    EXPECT_GE(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(250));
    ASSERT_EQ(ctx->statuses.size(), 1);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should fail a connection test when the unit does not answer.
TEST(ScanTask, testConnectionFailsForSilentUnit) {
    testutil::SlaveConfig slave_cfg;
    slave_cfg.port = 1663;
    slave_cfg.silent_units = {5};
    testutil::Slave slave(slave_cfg);
    ASSERT_NIL(slave.start());
    x::defer::defer stop_slave([&slave] { slave.stop(); });
    auto ctx = std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
    synnax::task::Task t;
    t.key = x::uuid::create();
    Scanner scanner(ctx, t, std::make_shared<device::Manager>());
    synnax::task::Command cmd{
        .task = t.key,
        .type = TEST_CONNECTION_CMD_TYPE,
        .key = "test",
        .args = {{"connection", local_connection(1663, 5, 50).to_json()}},
    };

    ASSERT_TRUE(scanner.exec(cmd, t, ctx));
    ASSERT_EQ(ctx->statuses.size(), 1);
    EXPECT_EQ(ctx->statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->statuses[0].message, "Failed to connect to device");
    EXPECT_EQ(ctx->statuses[0].description, modbus_strerror(ETIMEDOUT));
}
}
