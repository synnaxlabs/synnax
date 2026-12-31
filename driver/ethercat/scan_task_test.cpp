// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <map>
#include <random>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/ethercat/engine/pool.h"
#include "driver/ethercat/errors/errors.h"
#include "driver/ethercat/ethercat.h"
#include "driver/ethercat/scan_task.h"
#include "driver/ethercat/slaves.h"
#include "driver/ethercat/store.h"
#include "driver/ethercat/testutil/master.h"
#include "driver/outbox/testutil/testutil.h"

namespace driver::ethercat {
namespace {
using SlaveStatus = synnax::ethercat::slave::Status;

/// @brief a loader for a network with no saved slave settings.
const engine::SlaveConfigs NO_SLAVE_CONFIGS = [](const std::string &,
                                                 const std::string &) {
    return std::pair{std::vector<engine::SavedSlave>{}, x::errors::NIL};
};

/// @brief returns a pool with one network, iface, on master.
std::shared_ptr<engine::Pool>
pool_of(const std::string &iface, const std::shared_ptr<testutil::Master> &master) {
    auto manager = std::make_unique<testutil::Manager>();
    manager->configure(iface, master);
    return std::make_shared<engine::Pool>(std::move(manager), NO_SLAVE_CONFIGS);
}

/// @brief a filter switch that the tests do not use.
const DisableFilter NO_FILTER = [](const std::vector<std::string> &) {
    ADD_FAILURE() << "the test turned off the filter";
    return x::errors::NIL;
};
}

class EtherCATScanTest : public ::testing::Test {
protected:
    /// @brief the cancel token given to configure_task and exec.
    x::breaker::Breaker cancel;

    void SetUp() override {
        this->cancel.start();
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->rack = ASSERT_NIL_P(this->client->racks.create("test_rack"));
        this->ctx = std::make_shared<task::MockContext>(
            this->client,
            ::driver::outbox::testutil::open(this->client->statuses)
        );
    }

    std::shared_ptr<synnax::Synnax> client;
    std::shared_ptr<task::MockContext> ctx;
    synnax::rack::Rack rack;

    [[nodiscard]] synnax::task::Task scan_task() const {
        return synnax::task::Task{
            .rack = this->rack.key,
            .name = "EtherCAT Scanner",
            .type = SCAN_TASK_TYPE,
            .internal = true
        };
    }

    /// @brief returns the slaves of the rack, with their statuses.
    [[nodiscard]] std::vector<SlaveResource> slaves() const {
        return ASSERT_NIL_P(this->client->ethercat.slaves.retrieve(
            synnax::ethercat::slave::Where{.rack = this->rack.key},
            {.include_status = true}
        ));
    }

    /// @brief returns the master of the rack on interface.
    [[nodiscard]] MasterResource
    master_on(const std::string &interface = "eth0") const {
        return ASSERT_NIL_P(this->client->ethercat.masters.retrieve(
            synnax::ethercat::master::Where{
                .interface = interface,
                .rack = this->rack.key,
            },
            x::filter::one,
            {.include_status = true}
        ));
    }

    /// @brief returns the slave at position on the bus of interface, with its status.
    [[nodiscard]] SlaveResource
    slave_at(const uint16_t position, const std::string &interface = "eth0") const {
        const auto m = this->master_on(interface);
        EXPECT_GE(m.slaves.size(), position);
        return ASSERT_NIL_P(this->client->ethercat.slaves.retrieve(
            synnax::ethercat::slave::Where{.key = m.slaves.at(position - 1)},
            x::filter::one,
            {.include_status = true}
        ));
    }

    /// @brief returns the master of the rack on interface, and creates it when the Core
    /// holds none.
    [[nodiscard]] MasterResource stored_master(const std::string &interface) const {
        const auto masters = ASSERT_NIL_P(this->client->ethercat.masters.retrieve(
            synnax::ethercat::master::Where{
                .interface = interface,
                .rack = this->rack.key,
            }
        ));
        if (!masters.empty()) return masters.at(0);
        MasterResource m{
            .rack = this->rack.key,
            .name = make_unique_name(interface),
            .interface = interface,
        };
        EXPECT_NIL(this->client->ethercat.masters.create(m));
        return m;
    }

    /// @brief stores the slave that props describe at its position on the bus of its
    /// network, and returns it.
    SlaveResource store(const slave::Properties &props) const {
        const auto m = this->stored_master(props.network);
        auto s = ASSERT_NIL_P(from_properties(props));
        s.rack = this->rack.key;
        s.master = m.key;
        s.name = make_unique_name(s.name);
        EXPECT_NIL(this->client->ethercat.slaves.create(s));
        auto order = m.slaves;
        while (order.size() < props.position)
            order.push_back(x::uuid::create());
        order.at(props.position - 1) = s.key;
        EXPECT_NIL(MasterStore(this->client).write_bus_order(m.key, order));
        return s;
    }

    /// @brief sets the field at path of the slave with key to value.
    void
    set(const synnax::ethercat::slave::Key &key,
        const std::string &path,
        const x::json::json &value) const {
        ASSERT_NIL(this->client->ethercat.slaves.dispatch(
            key,
            {synnax::ethercat::slave::set({.path = {path}, .value = value})}
        ));
    }

    void TearDown() override { this->cancel.stop(); }
};

class EtherCATScanStatusTest : public EtherCATScanTest {
protected:
    const pdo::Entry entry{1, 0x6000, 1, 16, true, x::telem::INT16_T};
    std::shared_ptr<testutil::Master> master;
    std::shared_ptr<engine::Pool> pool;
    std::unique_ptr<Scanner> scanner;

    void SetUp() override {
        EtherCATScanTest::SetUp();
        this->master = std::make_shared<testutil::Master>();
        this->master->add_slave(
            slave::Properties{
                .network = "eth0",
                .position = 1,
                .vendor_id = 0x1,
                .product_code = 0x2,
                .serial = 12345,
                .name = " Test Module ",
                .input_pdos = {
                    {.pdo_index = 0x1A00,
                     .index = 0x6000,
                     .sub_index = 1,
                     .bit_length = 16,
                     .is_input = true,
                     .data_type = x::telem::INT16_T}
                },
            }
        );
        this->pool = pool_of("eth0", this->master);
        this->scanner = std::make_unique<Scanner>(
            this->ctx,
            this->scan_task(),
            ScanTaskConfig{},
            this->pool,
            NO_FILTER
        );
    }

    /// @brief scans once and returns the status of the only slave.
    [[nodiscard]] SlaveStatus scan_status(const std::size_t count = 1) const {
        EXPECT_NIL(this->scanner->scan(common::ScannerContext{.count = count}));
        const auto got = this->slaves();
        EXPECT_EQ(got.size(), 1);
        return got.at(0).status.value();
    }

    /// @brief opens a reader of entry at 100 Hz that starts engine.
    std::pair<std::unique_ptr<engine::Engine::Reader>, x::errors::Error>
    open_reader(engine::Engine &engine) {
        return engine.open_reader(
            {this->entry},
            x::telem::Rate(100),
            1,
            engine.begin_start(this->cancel)
        );
    }
};

/// @brief it should report a test command that has no interface.
TEST_F(EtherCATScanTest, TestInterfaceCommandWithInvalidArgs) {
    const auto task = this->scan_task();
    ScanTaskConfig cfg;
    Scanner scanner(ctx, task, cfg, nullptr, NO_FILTER);

    synnax::task::Command cmd;
    cmd.type = TEST_INTERFACE_CMD_TYPE;
    cmd.args = x::json::json::object_t{};
    cmd.key = '1';

    bool handled = scanner.exec(cmd, task, ctx);
    EXPECT_TRUE(handled);
    ASSERT_FALSE(ctx->statuses.empty());
    EXPECT_EQ(ctx->statuses.back().message, "Failed to parse test command");
    EXPECT_EQ(ctx->statuses.back().description, "interface: This field is required");
}

/// @brief it should leave a command it does not know to another handler.
TEST_F(EtherCATScanTest, UnknownCommandNotHandled) {
    const auto task = this->scan_task();
    ScanTaskConfig cfg;
    Scanner scanner(ctx, task, cfg, nullptr, NO_FILTER);

    synnax::task::Command cmd;
    cmd.type = "unknown_command";
    cmd.args = x::json::json::object_t{};

    bool handled = scanner.exec(cmd, task, ctx);
    EXPECT_FALSE(handled);
}

/// @brief it should report how many slaves a test command finds, and call the network
/// by the name of its master.
TEST_F(EtherCATScanTest, TestInterfaceCommandWithMultipleSlaves) {
    auto mock_master = std::make_shared<testutil::Master>();
    mock_master->set_name("Ethernet 2");
    mock_master->add_slave(
        slave::Properties{
            .position = 1,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = 11111,
            .name = "Module 1",
        }
    );
    mock_master->add_slave(
        slave::Properties{
            .position = 2,
            .vendor_id = 0x1,
            .product_code = 0x3,
            .serial = 22222,
            .name = "Module 2",
        }
    );
    mock_master->add_slave(
        slave::Properties{
            .position = 3,
            .vendor_id = 0x1,
            .product_code = 0x4,
            .serial = 33333,
            .name = "Module 3",
        }
    );

    auto pool = pool_of("enp3s0", mock_master);

    const auto task = this->scan_task();
    ScanTaskConfig cfg;
    Scanner scanner(this->ctx, task, cfg, pool, NO_FILTER);

    synnax::task::Command cmd;
    cmd.type = TEST_INTERFACE_CMD_TYPE;
    cmd.args = {{"interface", "enp3s0"}};
    cmd.key = '2';

    bool handled = scanner.exec(cmd, task, this->ctx);
    EXPECT_TRUE(handled);
    ASSERT_FALSE(this->ctx->statuses.empty());
    EXPECT_EQ(this->ctx->statuses.back().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->ctx->statuses.back().message, "Found 3 modules on Ethernet 2");
}

/// @brief it should return a permission error from a scan, so the error reaches the
/// status of the scan task.
TEST_F(EtherCATScanTest, ScanReturnsPermissionDenied) {
    auto mock_master = std::make_shared<testutil::Master>();
    mock_master->inject_scan_error(
        x::errors::Error(errors::PERMISSION_DENIED, "permission denied opening eth0")
    );
    auto pool = pool_of("eth0", mock_master);
    const auto task = this->scan_task();
    Scanner scanner(this->ctx, task, ScanTaskConfig{}, pool, NO_FILTER);
    ASSERT_OCCURRED_AS(scanner.scan({}), errors::PERMISSION_DENIED);
}

/// @brief it should report an interface that fails to open.
TEST_F(EtherCATScanTest, TestInterfaceCommandInitError) {
    auto mock_master = std::make_shared<testutil::Master>();
    mock_master->inject_scan_error(
        x::errors::Error(errors::MASTER_INIT_ERROR, "no interface")
    );

    auto pool = pool_of("eth0", mock_master);

    const auto task = this->scan_task();
    ScanTaskConfig cfg;
    Scanner scanner(this->ctx, task, cfg, pool, NO_FILTER);

    synnax::task::Command cmd;
    cmd.type = TEST_INTERFACE_CMD_TYPE;
    cmd.args = {{"interface", "eth0"}};
    cmd.key = '3';

    bool handled = scanner.exec(cmd, task, this->ctx);
    EXPECT_TRUE(handled);
    ASSERT_FALSE(this->ctx->statuses.empty());
    EXPECT_EQ(this->ctx->statuses.back().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(this->ctx->statuses.back().message, "Failed to probe interface");
    EXPECT_EQ(this->ctx->statuses.back().description, "No interface.");
}

/// @brief a scanner over a mock bus on eth0, for scan specs.
class EtherCATScanProbeTest : public EtherCATScanTest {
protected:
    std::shared_ptr<testutil::Master> master;
    std::unique_ptr<Scanner> scanner;
    std::size_t scans = 0;

    void SetUp() override {
        EtherCATScanTest::SetUp();
        this->master = std::make_shared<testutil::Master>();
        this->scanner = std::make_unique<Scanner>(
            this->ctx,
            this->scan_task(),
            ScanTaskConfig{},
            pool_of("eth0", this->master),
            NO_FILTER
        );
    }

    void scan() { ASSERT_NIL(this->scanner->scan({.count = this->scans++})); }
};

/// @brief it should probe an interface with no slaves only on every sixth scan.
TEST_F(EtherCATScanProbeTest, ProbesAnInterfaceWithNoSlavesEverySixthScan) {
    this->master->inject_scan_error(
        x::errors::Error(errors::NO_SLAVES_FOUND, "no EtherCAT modules found on eth0")
    );
    for (int i = 0; i < 7; ++i)
        this->scan();
    EXPECT_EQ(this->master->call_count("scan"), 2);
}

namespace {
/// @brief a slave on eth0 that no test bus holds.
const slave::Properties SAVED_ON_ETH0{
    .network = "eth0",
    .position = 1,
    .vendor_id = 0x9,
    .product_code = 0x9,
    .name = "Saved",
};
}

/// @brief it should scan an interface that holds configured slaves and has no slaves
/// on each scan, report it, and save its slaves on the first scan that finds them.
TEST_F(EtherCATScanProbeTest, ScansAnEmptyInterfaceWithConfiguredDevicesOnEachScan) {
    this->set(this->store(SAVED_ON_ETH0).key, "identifier", "saved");
    this->master->set_name("Ethernet");
    this->master->inject_scan_error(
        x::errors::Error(errors::NO_SLAVES_FOUND, "no EtherCAT modules found on eth0")
    );
    for (std::size_t i = 0; i < 7; ++i) {
        const auto err = this->scanner->scan({.count = i});
        ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
        EXPECT_EQ(
            err.data(),
            "No module answered on Ethernet. Check the cable and the power of the "
            "first module."
        );
    }
    EXPECT_EQ(this->master->call_count("scan"), 7);
    EXPECT_EQ(this->slaves().size(), 1);
    this->master->inject_scan_error(x::errors::NIL);
    this->master->add_slave(
        slave::Properties{.position = 1, .vendor_id = 0x1, .product_code = 0x2}
    );
    ASSERT_NIL(this->scanner->scan({.count = 7}));
    EXPECT_EQ(this->slave_at(1).vendor_id, 0x1);
}

/// @brief it should probe an empty interface every sixth scan when it holds only
/// slaves that a scan found.
TEST_F(EtherCATScanProbeTest, ProbesAnEmptyInterfaceWithUnconfiguredDevices) {
    this->store(SAVED_ON_ETH0);
    this->master->inject_scan_error(
        x::errors::Error(errors::NO_SLAVES_FOUND, "no EtherCAT modules found on eth0")
    );
    for (std::size_t i = 0; i < 7; ++i)
        ASSERT_NIL(this->scanner->scan({.count = i}));
    EXPECT_EQ(this->master->call_count("scan"), 2);
}

/// @brief it should scan an interface with configured slaves whose replies a filter
/// blocks on each scan, and report the filter and its interface.
TEST_F(EtherCATScanProbeTest, ScansABlockedInterfaceWithConfiguredDevicesOnEachScan) {
    this->set(this->store(SAVED_ON_ETH0).key, "identifier", "saved");
    const auto blocked = x::errors::Error(
        errors::REPLIES_BLOCKED,
        "No EtherCAT modules found on Ethernet. The DewesoftX \"EthercatDAQ Filter\" "
        "is on this adapter."
    );
    this->master->inject_scan_error(blocked);
    for (std::size_t i = 0; i < 7; ++i) {
        const auto err = this->scanner->scan({.count = i});
        ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
        EXPECT_EQ(err.data(), blocked.data());
    }
    EXPECT_EQ(this->master->call_count("scan"), 7);
    EXPECT_EQ(
        this->scanner->status_data(),
        (x::json::json::object_t{{"filtered", x::json::json::array({"eth0"})}})
    );
}

/// @brief it should show the text of the master when the network port of an interface
/// with configured slaves has no link.
TEST_F(EtherCATScanProbeTest, ShowsWhyAnInterfaceWithConfiguredDevicesHasNoLink) {
    this->set(this->store(SAVED_ON_ETH0).key, "identifier", "saved");
    const auto no_link = x::errors::Error(
        errors::NO_LINK,
        "No EtherCAT modules found on igh:0. Its network port has no link."
    );
    this->master->inject_scan_error(no_link);
    const auto err = this->scanner->scan({.count = 0});
    ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
    EXPECT_EQ(err.data(), no_link.data());
}

/// @brief it should report an interface whose replies a filter blocks on each scan, and
/// still probe it only on every sixth scan.
TEST_F(EtherCATScanProbeTest, ReportsAnInterfaceWhoseRepliesAreBlockedOnEachScan) {
    const auto blocked = x::errors::Error(
        errors::REPLIES_BLOCKED,
        "No EtherCAT modules found on Ethernet 2. The DewesoftX \"EthercatDAQ Filter\" "
        "is on this adapter."
    );
    this->master->inject_scan_error(blocked);
    for (std::size_t i = 0; i < 7; ++i) {
        const auto err = this->scanner->scan({.count = i});
        ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
        EXPECT_EQ(err.data(), blocked.data());
    }
    EXPECT_EQ(this->master->call_count("scan"), 2);
    this->master->inject_scan_error(x::errors::NIL);
    for (std::size_t i = 7; i < 12; ++i)
        ASSERT_OCCURRED_AS(
            this->scanner->scan({.count = i}),
            common::PARTIAL_SCAN_ERROR
        );
    ASSERT_NIL(this->scanner->scan({.count = 12}));
}

/// @brief scans an adapter with a filter and a slave that the Core holds from it, and
/// an adapter with one slave.
class EtherCATScanFilterTest : public EtherCATScanTest {
protected:
    const x::errors::Error blocked = x::errors::Error(
        errors::REPLIES_BLOCKED,
        "No EtherCAT modules found on Ethernet. The DewesoftX \"EthercatDAQ Filter\" "
        "is on this adapter."
    );
    std::unique_ptr<Scanner> scanner;
    /// @brief the master of the adapter with the filter.
    std::shared_ptr<testutil::Master> filtered = std::make_shared<testutil::Master>();
    /// @brief the master of the adapter with one slave.
    std::shared_ptr<testutil::Master> bus = std::make_shared<testutil::Master>();
    /// @brief a slave that the Core holds from the adapter with the filter.
    SlaveResource saved;

    void SetUp() override {
        EtherCATScanTest::SetUp();
        this->saved = this->store(
            slave::Properties{
                .network = "eth0",
                .position = 1,
                .vendor_id = 0x9,
                .name = "Saved",
            }
        );
        this->filtered->inject_scan_error(this->blocked);
        this->bus->add_slave(
            slave::Properties{
                .position = 1,
                .vendor_id = 0x2,
                .serial = 1,
                .name = "EL3102"
            }
        );
        auto manager = std::make_unique<testutil::Manager>();
        manager->configure("eth0", this->filtered);
        manager->configure("eth1", this->bus);
        this->scanner = std::make_unique<Scanner>(
            this->ctx,
            this->scan_task(),
            ScanTaskConfig{},
            std::make_shared<engine::Pool>(std::move(manager), NO_SLAVE_CONFIGS),
            [this](const std::vector<std::string> &interfaces) {
                this->disabled.push_back(interfaces);
                return this->disable_err;
            }
        );
    }

    /// @brief the interfaces of each call to turn off the filter.
    std::vector<std::vector<std::string>> disabled;
    /// @brief the error that turning off the filter returns.
    x::errors::Error disable_err = x::errors::NIL;

    /// @brief deletes the slave that the Core holds from the adapter with the filter.
    void delete_saved() const {
        ASSERT_NIL(this->client->ethercat.slaves.del({this->saved.key}));
    }

    /// @brief runs the command that turns off the filter, and returns its status.
    [[nodiscard]] synnax::task::Status disable_filter() const {
        synnax::task::Command cmd;
        cmd.type = DISABLE_DEWESOFT_FILTER_CMD_TYPE;
        cmd.key = "1";
        EXPECT_TRUE(this->scanner->exec(cmd, synnax::task::Task{}, this->ctx));
        return this->ctx->statuses.back();
    }
};

/// @brief it should send the interfaces whose replies the filter blocks as status data,
/// and no data once it reports none.
TEST_F(EtherCATScanFilterTest, SendsTheFilteredInterfacesAsStatusData) {
    ASSERT_OCCURRED_AS(this->scanner->scan({}), common::PARTIAL_SCAN_ERROR);
    EXPECT_EQ(
        this->scanner->status_data(),
        (x::json::json::object_t{{"filtered", x::json::json::array({"eth0"})}})
    );
    this->delete_saved();
    ASSERT_NIL(this->scanner->scan({}));
    EXPECT_EQ(this->scanner->status_data(), std::nullopt);
}

/// @brief it should report no filtered interface once a scan lacks the permission to
/// open an adapter.
TEST_F(EtherCATScanFilterTest, ReportsNoFilterWhenAScanLacksPermission) {
    ASSERT_OCCURRED_AS(this->scanner->scan({}), common::PARTIAL_SCAN_ERROR);
    ASSERT_NE(this->scanner->status_data(), std::nullopt);
    this->filtered->inject_scan_error(
        x::errors::Error(errors::PERMISSION_DENIED, "permission denied opening eth0")
    );
    // The scanner probes an adapter with no slaves again on the sixth scan.
    ASSERT_OCCURRED_AS(this->scanner->scan({.count = 6}), errors::PERMISSION_DENIED);
    EXPECT_EQ(this->scanner->status_data(), std::nullopt);
}

/// @brief it should turn off the filter on the interfaces that the last scan reported.
TEST_F(EtherCATScanFilterTest, TurnsOffTheFilterOnTheReportedInterfaces) {
    ASSERT_OCCURRED_AS(this->scanner->scan({}), common::PARTIAL_SCAN_ERROR);
    const auto status = this->disable_filter();
    ASSERT_EQ(this->disabled.size(), 1);
    EXPECT_EQ(this->disabled[0], std::vector<std::string>{"eth0"});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Started to turn off the DewesoftX filter");
    EXPECT_EQ(
        status.description,
        "If Windows asks for administrator access on the computer that runs the "
        "Driver, click Yes. Synnax looks for modules on the adapter again within a few "
        "scans."
    );
    EXPECT_EQ(status.details.cmd, "1");
}

/// @brief it should report no filter on the interfaces it started to turn off until
/// their next probe, a full interval later.
TEST_F(EtherCATScanFilterTest, ReportsNoFilterUntilTheProbeAfterATurnOff) {
    ASSERT_OCCURRED_AS(this->scanner->scan({}), common::PARTIAL_SCAN_ERROR);
    ASSERT_EQ(this->disable_filter().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->disable_filter().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(this->disabled.size(), 1);
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    ASSERT_NIL(this->scanner->scan({.count = 6}));
    EXPECT_EQ(this->scanner->status_data(), std::nullopt);
    ASSERT_OCCURRED_AS(this->scanner->scan({.count = 7}), common::PARTIAL_SCAN_ERROR);
    EXPECT_NE(this->scanner->status_data(), std::nullopt);
}

/// @brief it should report no filter on an interface that a command started to turn off
/// during the scan.
TEST_F(EtherCATScanFilterTest, ReportsNoFilterTurnedOffDuringAScan) {
    ASSERT_OCCURRED_AS(this->scanner->scan({}), common::PARTIAL_SCAN_ERROR);
    this->bus->on_scan([this] {
        EXPECT_EQ(this->disable_filter().variant, synnax::status::VARIANT_SUCCESS);
    });
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_EQ(this->scanner->status_data(), std::nullopt);
}

/// @brief it should report why the filter is still on.
TEST_F(EtherCATScanFilterTest, ReportsWhyTheFilterIsStillOn) {
    this->disable_err = x::errors::Error(
        errors::FILTER_ERROR,
        "Windows could not start PowerShell (error 5)."
    );
    ASSERT_OCCURRED_AS(this->scanner->scan({}), common::PARTIAL_SCAN_ERROR);
    const auto status = this->disable_filter();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to turn off the DewesoftX filter");
    EXPECT_EQ(status.description, this->disable_err.data());
    EXPECT_EQ(status.details.data, this->scanner->status_data());
    EXPECT_NE(status.details.data, std::nullopt);
}

/// @brief it should change nothing when the last scan reported no filter.
TEST_F(EtherCATScanFilterTest, ChangesNothingWhenTheScanReportedNoFilter) {
    this->delete_saved();
    ASSERT_NIL(this->scanner->scan({}));
    const auto status = this->disable_filter();
    EXPECT_TRUE(this->disabled.empty());
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.description, "The DewesoftX filter blocks no adapter.");
}

/// @brief it should not report the filter of an adapter with no slaves while another
/// adapter shows slaves.
TEST_F(EtherCATScanFilterTest, IgnoresTheFilterOfAnAdapterWithNoDevices) {
    this->delete_saved();
    ASSERT_NIL(this->scanner->scan({}));
    EXPECT_EQ(this->master_on("eth1").slaves.size(), 1);
}

/// @brief it should report the filter of an adapter that the Core holds slaves from,
/// and save the slaves of the other adapter.
TEST_F(EtherCATScanFilterTest, ReportsTheFilterOfAnAdapterThatHadDevices) {
    const auto err = this->scanner->scan({});
    ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
    EXPECT_EQ(err.data(), this->blocked.data());
    EXPECT_EQ(this->master_on("eth1").slaves.size(), 1);
}

/// @brief it should return a partial scan error for an interface it cannot open, then
/// scan the interface again when it opens.
TEST_F(EtherCATScanProbeTest, ReturnsAnInterfaceItCannotScanAsAPartialScan) {
    this->master->inject_scan_error(
        x::errors::Error(errors::MASTER_INIT_ERROR, "cannot open eth0")
    );
    const auto err = this->scanner->scan({});
    ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
    EXPECT_EQ(err.data(), "Cannot open eth0.");
    EXPECT_TRUE(this->slaves().empty());
    this->master->inject_scan_error(x::errors::NIL);
    ASSERT_NIL(this->scanner->scan({.count = 1}));
}

/// @brief it should fail to configure the scan task and report an error status when the
/// packet capture library is missing.
TEST_F(EtherCATScanTest, ScanTaskFailsToConfigureWithoutAPacketCaptureLibrary) {
    Factory factory(std::unique_ptr<master::Manager>{}, this->client, this->rack.key);
    const auto task = this->scan_task();
    const auto [configured, handled] = factory.configure_task(
        this->ctx,
        task,
        driver::task::NO_COMMAND,
        this->cancel
    );
    EXPECT_TRUE(handled);
    EXPECT_EQ(configured, nullptr);
    ASSERT_EQ(this->ctx->statuses.size(), 1);
    EXPECT_EQ(this->ctx->statuses.back().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(this->ctx->statuses.back().message, "Failed to configure task");
    EXPECT_EQ(
        this->ctx->statuses.back().description,
        "Npcap (packet capture for EtherCAT) library is not installed. Download here: "
        "https://npcap.com/#download. Restart Driver after installation."
    );
}

/// @brief it should save the master of each bus with the name of its network that the
/// user knows.
TEST_F(EtherCATScanStatusTest, NamesTheMasterAfterItsNetwork) {
    const auto network = make_unique_name("Ethernet");
    this->master->set_name(network + " ");
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto m = this->master_on();
    EXPECT_EQ(m.name, network);
    EXPECT_EQ(m.network_name, network + " ");
    EXPECT_EQ(this->slave_at(1).master, m.key);
}

/// @brief it should show the discovery result in the status of a slave while the bus is
/// stopped.
TEST_F(EtherCATScanStatusTest, SlaveOnStoppedBusShowsDiscovery) {
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Discovered (1 inputs, 0 outputs)");
}

/// @brief it should save the identity and PDO entries of a new slave.
TEST_F(EtherCATScanStatusTest, SavesTheIdentityOfANewSlave) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto s = this->slave_at(1);
    // The Core numbers the name when another slave has it.
    EXPECT_TRUE(s.name.starts_with("Test Module"));
    EXPECT_EQ(s.serial, 12345U);
    EXPECT_EQ(s.vendor_id, 0x1U);
    EXPECT_EQ(s.product_code, 0x2U);
    ASSERT_EQ(s.pdos.inputs.size(), 1);
    EXPECT_EQ(s.pdos.inputs[0].index, 0x6000);
    EXPECT_EQ(s.pdos.inputs[0].pdo_index, 0x1A00);
}

/// @brief it should keep the key of a slave on a rescan.
TEST_F(EtherCATScanStatusTest, KeepsTheKeyOfASlaveOnARescan) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto key = this->slave_at(1).key;
    ASSERT_NIL(this->scanner->scan({.count = 2}));
    EXPECT_EQ(this->slave_at(1).key, key);
    EXPECT_EQ(this->slaves().size(), 1);
}

namespace {
/// @brief the properties of a slave on network with the given identity.
slave::Properties identity(
    const uint16_t position,
    const uint32_t product_code,
    const uint32_t serial,
    const std::string &network = "eth0"
) {
    return {
        .network = network,
        .position = position,
        .vendor_id = 0x1,
        .product_code = product_code,
        .serial = serial,
        .name = "Slave",
    };
}
}

/// @brief it should keep the slave of a slave with its serial number after the slave
/// moves to another position.
TEST_F(EtherCATScanStatusTest, KeepsTheSlaveThatMoved) {
    const auto stored = this->store(identity(4, 0x2, 12345));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_EQ(this->slave_at(1).key, stored.key);
    EXPECT_EQ(this->master_on().slaves.size(), 1);
}

/// @brief it should keep the slave of a slave with no serial number at its position.
TEST_F(EtherCATScanStatusTest, KeepsTheSlaveWithNoSerialAtItsPosition) {
    this->master->replace_slave(1, identity(1, 0x2, 0));
    const auto stored = this->store(identity(1, 0x2, 0));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_EQ(this->slave_at(1).key, stored.key);
}

/// @brief it should give the serial number to a slave saved without one at the
/// position of a slave of the same model.
TEST_F(EtherCATScanStatusTest, GivesTheSerialToASlaveSavedWithoutOne) {
    const auto stored = this->store(identity(1, 0x2, 0));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto s = this->slave_at(1);
    EXPECT_EQ(s.key, stored.key);
    EXPECT_EQ(s.serial, 12345U);
}

/// @brief it should give a new slave to a slave at the position of a saved slave of
/// another model.
TEST_F(EtherCATScanStatusTest, KeepsASlaveOfAnotherModelAtThePosition) {
    const auto stored = this->store(identity(1, 0x3, 0));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_NE(this->slave_at(1).key, stored.key);
    EXPECT_EQ(this->slaves().size(), 2);
}

/// @brief it should give a new slave to a slave at the position of a saved slave of
/// another unit of its model.
TEST_F(EtherCATScanStatusTest, KeepsTheSlaveOfAnotherUnitAtThePosition) {
    const auto stored = this->store(identity(1, 0x2, 777));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_NE(this->slave_at(1).key, stored.key);
    EXPECT_EQ(this->slaves().size(), 2);
}

/// @brief it should give a slave with no serial number a new key when a slave that
/// moved holds the key of its position.
TEST_F(EtherCATScanStatusTest, GivesANewKeyWhenAMovedSlaveHoldsTheKey) {
    this->master->replace_slave(1, identity(1, 0x2, 0));
    this->master->add_slave(identity(2, 0x2, 777));
    const auto stored = this->store(identity(1, 0x2, 777));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_NE(this->slave_at(1).key, stored.key);
    EXPECT_EQ(this->slave_at(2).key, stored.key);
}

/// @brief it should keep the slave of a slave with no serial number that moved when no
/// slave holds the position of the stored one.
TEST_F(EtherCATScanStatusTest, KeepsTheSlaveWithNoSerialThatMoved) {
    this->master->replace_slave(1, identity(1, 0x2, 0));
    const auto stored = this->store(identity(4, 0x2, 0));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_EQ(this->slave_at(1).key, stored.key);
}

/// @brief it should give a new slave to a slave with no serial number at the position
/// of a saved slave on another network.
TEST_F(EtherCATScanStatusTest, GivesANewSlaveToASlaveWithNoSerialOnAnotherNetwork) {
    this->master->replace_slave(1, identity(1, 0x2, 0));
    const auto stored = this->store(identity(1, 0x2, 0, "eth1"));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_NE(this->slave_at(1).key, stored.key);
}

/// @brief it should move a slave from the master with no network, which the Core makes
/// for an old device with none, to the network that has its serial number.
TEST_F(EtherCATScanStatusTest, MovesASlaveWithNoNetworkToItsNetwork) {
    const auto stored = this->store(identity(1, 0x2, 12345, "none"));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto moved = this->slave_at(1);
    EXPECT_EQ(moved.key, stored.key);
    EXPECT_EQ(moved.master, this->master_on().key);
    EXPECT_EQ(this->slaves().size(), 1);
}

/// @brief it should leave the master with no network and its slave in place, with no
/// error in any scan.
TEST_F(EtherCATScanStatusTest, LeavesTheMasterWithNoNetwork) {
    const auto stored = this->store(identity(1, 0x2, 0, "none"));
    for (size_t i = 0; i < 13; ++i)
        ASSERT_NIL(this->scanner->scan({.count = i}));
    const auto left = this->slave_at(1, "none");
    EXPECT_EQ(left.key, stored.key);
    EXPECT_EQ(left.master, stored.master);
    EXPECT_EQ(this->slaves().size(), 2);
}

/// @brief it should give the slave of a serial number to one slave when slaves on two
/// networks have the serial number.
TEST_F(EtherCATScanTest, GivesASlaveToOneSlaveAcrossNetworks) {
    auto manager = std::make_unique<testutil::Manager>();
    for (const auto *network: {"eth0", "eth1"}) {
        auto master = std::make_shared<testutil::Master>();
        master->add_slave(identity(1, 0x2, 777, network));
        manager->configure(network, master);
    }
    const auto pool = std::make_shared<engine::Pool>(
        std::move(manager),
        NO_SLAVE_CONFIGS
    );
    Scanner scanner(this->ctx, this->scan_task(), ScanTaskConfig{}, pool, NO_FILTER);
    const auto stored = this->store(identity(1, 0x2, 777));
    ASSERT_NIL(scanner.scan({.count = 1}));
    EXPECT_EQ(this->slave_at(1, "eth0").key, stored.key);
    EXPECT_NE(this->slave_at(1, "eth1").key, stored.key);
    EXPECT_EQ(this->slaves().size(), 2);
}

/// @brief it should save the slaves of the other masters when the Core refuses a
/// master, and report the refusal.
TEST_F(EtherCATScanTest, SavesTheSlavesBesideARefusedMaster) {
    auto manager = std::make_unique<testutil::Manager>();
    for (const auto *network: {"eth0", "bad interface"}) {
        auto master = std::make_shared<testutil::Master>();
        master->add_slave(identity(1, 0x2, 777, network));
        manager->configure(network, master);
    }
    const auto pool = std::make_shared<engine::Pool>(
        std::move(manager),
        NO_SLAVE_CONFIGS
    );
    Scanner scanner(this->ctx, this->scan_task(), ScanTaskConfig{}, pool, NO_FILTER);
    const auto err = scanner.scan({.count = 1});
    ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
    EXPECT_NE(
        err.data().find("(" + std::to_string(this->rack.key) + ":bad interface)"),
        std::string::npos
    ) << err.data();
    EXPECT_EQ(this->slave_at(1).serial, 777U);
    EXPECT_EQ(this->slaves().size(), 1);
}

/// @brief it should save the other slaves of a bus when the Core refuses a slave, and
/// report the refusal.
TEST_F(EtherCATScanStatusTest, SavesTheSlavesBesideARefusedSlave) {
    auto refused = identity(2, 0x2, 777);
    // The Core takes input PDOs from 0x1A00 to 0x1BFF only.
    refused.input_pdos = {
        {.pdo_index = 0x1000,
         .index = 0x6000,
         .sub_index = 1,
         .bit_length = 16,
         .is_input = true,
         .data_type = x::telem::INT16_T}
    };
    this->master->add_slave(refused);
    this->master->add_slave(identity(3, 0x2, 6789));
    const auto err = this->scanner->scan({.count = 1});
    ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
    EXPECT_NE(
        err.data().find("The Core refused to create Slave (1:2:777): "),
        std::string::npos
    ) << err.data();
    EXPECT_EQ(this->slaves().size(), 2);
}

/// @brief it should save no new slave for a slave whose serial number read fails,
/// discover the slaves again every sixth scan, and report the slave once two
/// rediscoveries in a row fail to read it.
TEST_F(EtherCATScanStatusTest, SkipsAndReportsASlaveWhoseSerialReadFails) {
    this->master->fail_serial_read(1, "failed to read 0x1018:04: no response");
    this->store(identity(2, 0x2, 777));
    for (size_t i = 0; i < 13; ++i) {
        const auto err = this->scanner->scan({.count = i});
        EXPECT_EQ(this->slaves().size(), 1);
        if (i < 12) {
            ASSERT_NIL(err);
            continue;
        }
        ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
        EXPECT_EQ(
            err.data(),
            "Module 1 on eth0 gave no serial number (failed to read 0x1018:04: no "
            "response). Restart its power."
        );
    }
    EXPECT_EQ(this->master->call_count("deactivate"), 2);
}

/// @brief it should keep the stored slave and serial number at the position of a
/// slave whose serial number read fails.
TEST_F(EtherCATScanStatusTest, KeepsTheSlaveWhoseSerialReadFails) {
    this->master->fail_serial_read(1, "failed to read 0x1018:04: no response");
    const auto stored = this->store(identity(1, 0x2, 777));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto s = this->slave_at(1);
    EXPECT_EQ(s.key, stored.key);
    EXPECT_EQ(s.serial, 777U);
    EXPECT_EQ(this->slaves().size(), 1);
}

/// @brief it should give the stored slave only to the slave that reads its serial
/// number, when a slave of its model with an unread serial number takes its position.
TEST_F(EtherCATScanStatusTest, GivesTheStoredSlaveToTheSlaveThatReadsItsSerial) {
    this->master->replace_slave(1, identity(1, 0x2, 0));
    this->master->set_starting(1, true);
    this->master->add_slave(identity(2, 0x2, 777));
    const auto stored = this->store(identity(1, 0x2, 777));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto order = this->master_on().slaves;
    ASSERT_EQ(order.size(), 2);
    EXPECT_NE(order.at(0), stored.key);
    EXPECT_EQ(order.at(1), stored.key);
    EXPECT_EQ(this->slave_at(2).serial, 777U);
}

/// @brief it should keep the stored slaves at their positions when a slave with an
/// unread serial number and a slave that reads the serial number share a fixed serial
/// number.
TEST_F(EtherCATScanStatusTest, KeepsTheSlavesOfAFixedSerialAtTheirPositions) {
    this->master->replace_slave(1, identity(1, 0x2, 0));
    this->master->set_starting(1, true);
    this->master->add_slave(identity(2, 0x2, 777));
    const auto first = this->store(identity(1, 0x2, 777));
    const auto second = this->store(identity(2, 0x2, 777));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto order = this->master_on().slaves;
    ASSERT_EQ(order.size(), 2);
    EXPECT_EQ(order.at(0), first.key);
    EXPECT_EQ(order.at(1), second.key);
}

/// @brief it should keep the stored slaves at their positions when the master cleared
/// the repeated serial number of the second slave, and the first slave has an unread
/// serial number.
TEST_F(EtherCATScanStatusTest, KeepsTheSlavesOfAClearedSerialAtTheirPositions) {
    this->master->replace_slave(1, identity(1, 0x2, 0));
    this->master->set_starting(1, true);
    this->master->add_slave(identity(2, 0x2, 777));
    const auto first = this->store(identity(1, 0x2, 777));
    const auto second = this->store(identity(2, 0x2, 0));
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto order = this->master_on().slaves;
    ASSERT_EQ(order.size(), 2);
    EXPECT_EQ(order.at(0), first.key);
    EXPECT_EQ(order.at(1), second.key);
    EXPECT_EQ(this->slave_at(2).serial, 0U);
    this->master->replace_slave(1, identity(1, 0x2, 777));
    this->master->replace_slave(2, identity(2, 0x2, 0));
    this->master->set_starting(1, false);
    this->master->deactivate();
    ASSERT_NIL(this->scanner->scan({.count = 2}));
    const auto read = this->master_on().slaves;
    ASSERT_EQ(read.size(), 2);
    EXPECT_EQ(read.at(0), first.key);
    EXPECT_EQ(read.at(1), second.key);
    EXPECT_EQ(this->slave_at(1).serial, 777U);
    EXPECT_EQ(this->slave_at(2).serial, 0U);
}

/// @brief it should keep the stored fields of a slave below PRE-OP, show that it is
/// starting up, and read it at the next rediscovery.
TEST_F(EtherCATScanStatusTest, ShowsASlaveBelowPreOpAsStartingUp) {
    this->master->set_starting(1, true);
    const auto stored = this->store(identity(1, 0x2, 12345));
    for (size_t i = 0; i < 6; ++i) {
        ASSERT_NIL(this->scanner->scan({.count = i}));
        const auto s = this->slave_at(1);
        EXPECT_EQ(s.key, stored.key);
        EXPECT_EQ(s.pdos.to_json(), stored.pdos.to_json());
        const auto status = s.status.value();
        EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
        EXPECT_EQ(status.message, "Starting up");
        EXPECT_EQ(
            status.description,
            "The module was not ready when the Driver scanned the network. The Driver "
            "reads it again on a later scan. If the module stays in this status, "
            "restart its power."
        );
    }
    this->master->set_starting(1, false);
    ASSERT_NIL(this->scanner->scan({.count = 6}));
    const auto read = this->slave_at(1);
    EXPECT_EQ(read.key, stored.key);
    EXPECT_EQ(read.status.value().message, "Discovered (1 inputs, 0 outputs)");
}

/// @brief it should save no new slave for a slave below PRE-OP, and keep its place in
/// the bus order.
TEST_F(EtherCATScanStatusTest, SkipsANewSlaveBelowPreOp) {
    this->master->set_starting(1, true);
    ASSERT_NIL(this->scanner->scan({.count = 0}));
    EXPECT_TRUE(this->slaves().empty());
    EXPECT_EQ(this->master_on().slaves.size(), 1);
}

/// @brief it should show a failed PDO discovery as a warning that says the Driver tries
/// again.
TEST_F(EtherCATScanStatusTest, FailedPDODiscoveryShowsAWarning) {
    this->master->fail_pdo_discovery(1, "no PDO objects found in object dictionary");
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to discover PDOs");
    EXPECT_EQ(
        status.description,
        "No PDO objects found in object dictionary. Channels can use only the entries "
        "a scan discovers. The Driver tries again while no task uses the port."
    );
}

namespace {
/// @brief an input entry of object 0x6000 at sub_index.
pdo::Properties input(const uint8_t sub_index) {
    return {
        .pdo_index = 0x1A00,
        .index = 0x6000,
        .sub_index = sub_index,
        .bit_length = 16,
        .is_input = true,
        .data_type = x::telem::INT16_T,
    };
}

/// @brief the slave of EtherCATScanStatusTest with inputs and the settings of a card
/// that holds mode value. Each entry of only_read alone reads input 0x6000:1, and the
/// card then has a switch to Synnax.
slave::Properties card(
    std::vector<pdo::Properties> inputs,
    const int value,
    const std::vector<std::string> &only_read = {}
) {
    auto props = identity(1, 0x2, 12345);
    props.input_pdos = std::move(inputs);
    x::json::json channels = x::json::json::array();
    for (const auto &reader: only_read)
        channels.push_back({
            {"entries",
             {{{"index", 0x6000}, {"sub_index", 1}, {"only_read_by", reader}}}},
            {"settings", x::json::json::array()},
            {"requires", x::json::json::array()},
        });
    auto change = x::json::json::array();
    if (!only_read.empty())
        change.push_back({
            {"index", 0x8020},
            {"sub_index", 9},
            {"data_type", "uint16"},
            {"value", 0},
        });
    props.settings = x::json::json{
        {"device", x::json::json::array()},
        {"channels", channels},
        {"mode",
         {{"index", 0x8020},
          {"sub_index", 9},
          {"value", value},
          {"shared", false},
          {"switch", change}}},
    };
    return props;
}
}

/// @brief it should keep the stored PDOs of a slave whose PDO read is not complete, and
/// count them in the status.
TEST_F(EtherCATScanStatusTest, KeepsTheStoredPDOsOfAnIncompleteRead) {
    const auto stored = this->store(card({input(1), input(2)}, 1));
    this->master->replace_slave(1, card({input(1)}, 1));
    this->master->fall_back_pdo_discovery(
        1,
        "failed to read the PDO layout: no answer, so the Driver uses the PDOs in its "
        "SII"
    );
    ASSERT_NIL(this->scanner->scan({.count = 0}));
    const auto s = this->slave_at(1);
    EXPECT_EQ(s.pdos.to_json(), stored.pdos.to_json());
    const auto status = s.status.value();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Discovered (2 inputs, 0 outputs)");
    EXPECT_EQ(
        status.description,
        "Failed to read the PDO layout: no answer, so the Driver uses the PDOs in its "
        "SII. PDO order may be unreliable. Verify data correctness after "
        "configuration. The device keeps the PDOs of an earlier scan in place of the "
        "PDOs of this scan."
    );
}

/// @brief it should keep the stored settings of a slave whose settings read fails, and
/// give the status of the stored mode.
TEST_F(EtherCATScanStatusTest, GivesTheStatusOfTheStoredSettingsAfterAFailedRead) {
    const auto stored = this->store(card({input(1)}, 1, {"DewesoftX"}));
    auto scanned = card({input(1)}, 1);
    scanned.settings.reset();
    this->master->replace_slave(1, scanned);
    this->master->fail_settings_read(1, "failed to read 0x8020:09: no response");
    ASSERT_NIL(this->scanner->scan({.count = 0}));
    const auto s = this->slave_at(1);
    EXPECT_EQ(s.settings.value().to_json(), stored.settings.value().to_json());
    EXPECT_EQ(s.status.value().message, "Set up for DewesoftX");
}

/// @brief it should keep the stored PDOs of a slave whose stored settings hold no mode.
TEST_F(EtherCATScanStatusTest, KeepsTheStoredPDOsOfASlaveWithNoStoredMode) {
    auto props = card({input(1), input(2)}, 1);
    props.settings.reset();
    const auto stored = this->store(props);
    this->master->replace_slave(1, card({input(1)}, 1));
    this->master->fall_back_pdo_discovery(1, "failed to read the PDO layout");
    ASSERT_NIL(this->scanner->scan({.count = 0}));
    EXPECT_EQ(this->slave_at(1).pdos.to_json(), stored.pdos.to_json());
}

/// @brief it should replace the stored PDOs with an incomplete read of a slave that
/// holds another mode.
TEST_F(EtherCATScanStatusTest, ReplacesTheStoredReadOfASlaveInAnotherMode) {
    this->store(card({input(1), input(2)}, 1));
    this->master->replace_slave(1, card({input(1)}, 2));
    this->master->fall_back_pdo_discovery(1, "failed to read the PDO layout");
    ASSERT_NIL(this->scanner->scan({.count = 0}));
    EXPECT_EQ(this->slave_at(1).pdos.inputs.size(), 1);
}

/// @brief it should show the PDOs of a fallback discovery with its error as a warning.
TEST_F(EtherCATScanStatusTest, FallbackPDODiscoveryShowsItsPDOsAsAWarning) {
    this->master->fall_back_pdo_discovery(
        1,
        "failed to read the PDO layout: no answer, so the Driver uses the PDOs in its "
        "SII"
    );
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Discovered (1 inputs, 0 outputs)");
    EXPECT_EQ(
        status.description,
        "Failed to read the PDO layout: no answer, so the Driver uses the PDOs in its "
        "SII. PDO order may be unreliable. Verify data correctness after configuration."
    );
}

/// @brief it should discover the slaves again every sixth scan while a slave has a
/// failed PDO discovery.
TEST_F(EtherCATScanStatusTest, FailedPDODiscoveryRediscoversEverySixthScan) {
    this->master->fail_pdo_discovery(1, "no PDO objects found in object dictionary");
    for (size_t i = 0; i < 13; ++i)
        ASSERT_NIL(this->scanner->scan({.count = i}));
    EXPECT_EQ(this->master->call_count("deactivate"), 2);
}

/// @brief it should save no slave for a slave with no vendor and product, discover the
/// slaves again every sixth scan, and report the slave once two rediscoveries in a row
/// find no identity.
TEST_F(EtherCATScanStatusTest, SkipsASlaveWithNoIdentity) {
    this->master->add_slave(slave::Properties{.network = "eth0", .position = 2});
    for (size_t i = 0; i < 19; ++i) {
        const auto err = this->scanner->scan({.count = i});
        const auto got = this->slaves();
        ASSERT_EQ(got.size(), 1);
        EXPECT_EQ(got.at(0).serial, 12345U);
        if (i < 12) {
            ASSERT_NIL(err);
            continue;
        }
        ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
        EXPECT_EQ(err.data(), "Module 2 on eth0 gives no identity. Restart its power.");
    }
    EXPECT_EQ(this->master->call_count("deactivate"), 3);
}

/// @brief it should write the bus order of the slaves around a slave with no identity.
TEST_F(EtherCATScanStatusTest, OrdersTheSlavesAroundASlaveWithNoIdentity) {
    this->master->add_slave(slave::Properties{.network = "eth0", .position = 2});
    this->master->add_slave(
        slave::Properties{
            .network = "eth0",
            .position = 3,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = 6789,
            .name = "Added Module",
        }
    );
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_EQ(this->master_on().slaves.size(), 3);
    EXPECT_EQ(this->slave_at(1).serial, 12345U);
    EXPECT_EQ(this->slave_at(3).serial, 6789U);
}

/// @brief it should not report a slave that first has no identity at a rediscovery,
/// while it reports a slave that had none at the rediscovery before.
TEST_F(EtherCATScanStatusTest, ReportsOnlyASlaveWithNoIdentityAtTwoRediscoveries) {
    this->master->add_slave(slave::Properties{.network = "eth0", .position = 2});
    for (size_t i = 0; i < 12; ++i)
        ASSERT_NIL(this->scanner->scan({.count = i}));
    this->master->add_slave(slave::Properties{.network = "eth0", .position = 3});
    for (size_t i = 12; i < 18; ++i) {
        const auto err = this->scanner->scan({.count = i});
        ASSERT_OCCURRED_AS(err, common::PARTIAL_SCAN_ERROR);
        EXPECT_EQ(err.data(), "Module 2 on eth0 gives no identity. Restart its power.");
    }
}

/// @brief it should stop reporting a slave with no identity once a rediscovery finds
/// its identity.
TEST_F(EtherCATScanStatusTest, StopsReportingASlaveOnceItHasAnIdentity) {
    this->master->add_slave(slave::Properties{.network = "eth0", .position = 2});
    for (size_t i = 0; i < 12; ++i)
        ASSERT_NIL(this->scanner->scan({.count = i}));
    ASSERT_OCCURRED_AS(this->scanner->scan({.count = 12}), common::PARTIAL_SCAN_ERROR);
    EXPECT_EQ(this->master_on().slaves.size(), 2);
    this->master->replace_slave(
        2,
        slave::Properties{
            .network = "eth0",
            .position = 2,
            .vendor_id = 0x1,
            .product_code = 0x3,
            .serial = 999,
            .name = "Restarted Module",
        }
    );
    ASSERT_NIL(this->scanner->scan({.count = 18}));
    EXPECT_EQ(this->slaves().size(), 2);
    EXPECT_TRUE(this->slave_at(2).name.starts_with("Restarted Module"));
}

/// @brief it should show a failed settings read as a warning that says the Driver tries
/// again.
TEST_F(EtherCATScanStatusTest, FailedSettingsReadShowsAWarning) {
    this->master->fail_settings_read(
        1,
        "failed to read 0x8050:03: Object does not exist in the object dictionary"
    );
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Discovered (1 inputs, 0 outputs)");
    EXPECT_EQ(
        status.description,
        "Failed to read the settings: failed to read 0x8050:03: Object does not exist "
        "in the object dictionary. The Driver tries again while no task uses the port."
    );
}

/// @brief it should not add a second period to a failed settings read whose error ends
/// with one.
TEST_F(EtherCATScanStatusTest, FailedSettingsReadKeepsOnePeriod) {
    this->master->fail_settings_read(
        1,
        "0x8050:00 counts 0 options. The count must be from 1 to 255."
    );
    EXPECT_EQ(
        this->scan_status().description,
        "Failed to read the settings: 0x8050:00 counts 0 options. The count must be "
        "from 1 to 255. The Driver tries again while no task uses the port."
    );
}

/// @brief it should show settings that do not parse as a failed settings read, and
/// save no settings.
TEST_F(EtherCATScanStatusTest, ShowsInvalidSettingsAsAFailedRead) {
    auto props = card({input(1)}, 1);
    props.settings.value()["mode"].erase("index");
    this->master->replace_slave(1, props);
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        status.description,
        "Failed to read the settings: mode.index: This field is required. The Driver "
        "tries again while no task uses the port."
    );
    EXPECT_FALSE(this->slave_at(1).settings.has_value());
}

/// @brief it should discover the slaves again every sixth scan while a slave has a
/// failed settings read.
TEST_F(EtherCATScanStatusTest, FailedSettingsReadRediscoversEverySixthScan) {
    this->master->fail_settings_read(
        1,
        "failed to read 0x8050:03: Object does not exist in the object dictionary"
    );
    for (size_t i = 0; i < 13; ++i)
        ASSERT_NIL(this->scanner->scan({.count = i}));
    EXPECT_EQ(this->master->call_count("deactivate"), 2);
}

/// @brief it should not discover the slaves again for a disabled slave whose PDO
/// discovery failed.
TEST_F(EtherCATScanStatusTest, DisabledSlaveIsNotRediscovered) {
    this->master->fail_pdo_discovery(1, "no PDO objects found in object dictionary");
    ASSERT_NIL(this->scanner->scan({.count = 0}));
    this->set(this->slave_at(1).key, "disabled", true);
    for (size_t i = 1; i < 13; ++i)
        ASSERT_NIL(this->scanner->scan({.count = i}));
    EXPECT_EQ(this->master->call_count("deactivate"), 0);
}

/// @brief it should keep the chosen mode of a slave when a scan finds the slave again.
TEST_F(EtherCATScanStatusTest, KeepsTheChosenModeOnARescan) {
    ASSERT_NIL(this->scanner->scan({.count = 0}));
    const auto key = this->slave_at(1).key;
    const synnax::ethercat::slave::OpModeChoice choice{
        .index = 1,
        .assign_activate = 0x0700,
    };
    this->set(key, "op_mode", choice.to_json());
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_EQ(this->slave_at(1).op_mode.value().to_json(), choice.to_json());
}

/// @brief it should store the settings that a scan reads in place of the stored ones.
TEST_F(EtherCATScanStatusTest, StoresTheSettingsThatAScanReads) {
    const x::json::json settings{
        {"device", x::json::json::array()},
        {"channels", x::json::json::array()},
    };
    this->master->add_slave(
        slave::Properties{
            .network = "eth0",
            .position = 2,
            .vendor_id = 0x1,
            .product_code = 0x3,
            .serial = 6789,
            .name = "6xSTG",
            .settings = settings,
        }
    );
    ASSERT_NIL(this->scanner->scan({.count = 0}));
    const auto stg = this->slave_at(2);
    ASSERT_TRUE(stg.settings.has_value());
    EXPECT_TRUE(stg.settings.value().channels.empty());
    EXPECT_FALSE(this->slave_at(1).settings.has_value());
    this->set(
        stg.key,
        "settings",
        {{"device", x::json::json::array()},
         {"channels",
          {{{"entries", x::json::json::array()},
            {"settings", x::json::json::array()},
            {"requires", x::json::json::array()}}}}}
    );
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_TRUE(this->slave_at(2).settings.value().channels.empty());
    EXPECT_FALSE(this->slave_at(1).settings.has_value());
}

namespace {
/// @brief the settings of a card whose mode needs sync mode 0x0300.
const x::json::json UNLISTED_MODE{
    {"device", x::json::json::array()},
    {"channels", x::json::json::array()},
    {"mode",
     {{"index", 0x8020},
      {"sub_index", 9},
      {"value", 0},
      {"shared", false},
      {"switch", x::json::json::array()},
      {"unlisted_assign_activate", 0x0300}}},
};
}

/// @brief it should warn of a mode whose sync mode the module does not list, until the
/// user chooses a sync mode.
TEST_F(EtherCATScanStatusTest, WarnsOfASyncModeThatTheModuleDoesNotList) {
    this->master->replace_slave(
        1,
        slave::Properties{
            .network = "eth0",
            .position = 1,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = 12345,
            .name = "6xSTG",
            .op_modes = {{.name = "SM", .assign_activate = 0}},
            .settings = UNLISTED_MODE,
        }
    );
    const auto status = this->scan_status(0);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        status.description,
        "The mode of the module needs the sync mode with assign activate value 0x0300, "
        "but the module does not list it. The Driver uses another sync mode, and the "
        "module can refuse to start. Choose a sync mode for the device."
    );
    this->set(
        this->slave_at(1).key,
        "op_mode",
        synnax::ethercat::slave::OpModeChoice{}.to_json()
    );
    EXPECT_EQ(this->scan_status(1).variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should not ask for a sync mode when the module lists none.
TEST_F(EtherCATScanStatusTest, WarnsOfASyncModeWhenTheModuleListsNone) {
    this->master->replace_slave(
        1,
        slave::Properties{
            .network = "eth0",
            .position = 1,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = 12345,
            .name = "6xSTG",
            .settings = UNLISTED_MODE,
        }
    );
    const auto status = this->scan_status(0);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        status.description,
        "The mode of the module needs the sync mode with assign activate value 0x0300, "
        "but the module lists no sync modes. The Driver uses SM sync, and the module "
        "can refuse to start."
    );
}

/// @brief it should keep the stored settings of a slave when a rescan fails to read
/// them.
TEST_F(EtherCATScanStatusTest, KeepsTheStoredSettingsWhenTheirReadFails) {
    this->master->fail_settings_read(
        1,
        "failed to read 0x8050:03: Object does not exist in the object dictionary"
    );
    ASSERT_NIL(this->scanner->scan({.count = 0}));
    const auto key = this->slave_at(1).key;
    EXPECT_FALSE(this->slave_at(1).settings.has_value());
    const x::json::json settings{
        {"device", x::json::json::array()},
        {"channels", x::json::json::array()},
    };
    this->set(key, "settings", settings);
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_TRUE(this->slave_at(1).settings.has_value());
}

/// @brief it should not discover the slaves again while every slave has its PDOs.
TEST_F(EtherCATScanStatusTest, DiscoveredSlavesAreNotRediscovered) {
    for (size_t i = 0; i < 13; ++i)
        ASSERT_NIL(this->scanner->scan({.count = i}));
    EXPECT_EQ(this->master->call_count("deactivate"), 0);
}

/// @brief it should show a slave in OP on a running bus as operational.
TEST_F(EtherCATScanStatusTest, SlaveInOpShowsOperational) {
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const auto reader = ASSERT_NIL_P(this->open_reader(*engine));
    ASSERT_EVENTUALLY_EQ(engine->health().size(), 1);
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Operational");
}

/// @brief it should show a faulted slave as an error and put its AL status in the
/// description.
TEST_F(EtherCATScanStatusTest, FaultedSlaveShowsItsALStatus) {
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const auto reader = ASSERT_NIL_P(this->open_reader(*engine));
    this->master->set_slave_transition_failure(1, slave::State::OP);
    this->master->fault_slave(1, slave::State::SAFE_OP, "Sync manager watchdog");
    ASSERT_EVENTUALLY_TRUE(!engine->health().empty() && engine->health()[0].faulted);
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Device reports an error");
    EXPECT_EQ(status.description, "Sync manager watchdog. The device is in SAFE-OP.");
    this->master->clear_transition_failures();
    ASSERT_EVENTUALLY_TRUE(
        !engine->health().empty() && engine->health()[0].operational()
    );
    EXPECT_EQ(this->scan_status().message, "Operational");
}

/// @brief it should tell the user where to find the error code of a faulted slave when
/// the master reads no AL status code.
TEST_F(EtherCATScanStatusTest, FaultedSlaveWithoutALStatusPointsToTheKernelLog) {
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const auto reader = ASSERT_NIL_P(this->open_reader(*engine));
    this->master->set_slave_transition_failure(1, slave::State::OP);
    this->master->fault_slave(1, slave::State::SAFE_OP, "");
    ASSERT_EVENTUALLY_TRUE(!engine->health().empty() && engine->health()[0].faulted);
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Device reports an error");
    EXPECT_EQ(
        status.description,
        "The device gives no error code. With IgH, the kernel log (dmesg) shows it. "
        "The device is in SAFE-OP."
    );
}

/// @brief it should show the startup parameter that a slave rejected as a sentence.
TEST_F(EtherCATScanStatusTest, SlaveThatRejectsAStartupParameterShowsItAsASentence) {
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const auto reader = ASSERT_NIL_P(this->open_reader(*engine));
    this->master->set_slave_state(1, slave::State::PRE_OP);
    this->master->fail_startup(
        1,
        "rejected startup parameter 0x8000:15 (Filter): Value of parameter written "
        "too high"
    );
    ASSERT_EVENTUALLY_TRUE(
        !engine->health().empty() && !engine->health()[0].startup_error.empty()
    );
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Device reports an error");
    EXPECT_EQ(
        status.description,
        "Rejected startup parameter 0x8000:15 (Filter): Value of parameter written too "
        "high. The device is in PRE-OP."
    );
}

/// @brief it should show a slave whose distributed clock the master could not restore
/// as an error that tells why.
TEST_F(EtherCATScanStatusTest, SlaveWithAFailedClockRestoreShowsWhy) {
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const auto reader = ASSERT_NIL_P(this->open_reader(*engine));
    this->master->set_slave_state(1, slave::State::PRE_OP);
    this->master->fail_dc_restore(1, "no module latched its receive time");
    ASSERT_EVENTUALLY_TRUE(
        !engine->health().empty() && !engine->health()[0].dc_restore_error.empty()
    );
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to restore the distributed clock");
    EXPECT_EQ(
        status.description,
        "The device lost its clock settings, and the Driver could not set them again: "
        "no module latched its receive time. The Driver keeps the device out of OP and "
        "tries again. If the error stays, check the power and cabling of the device."
    );
}

/// @brief it should show a lost slave as not responding.
TEST_F(EtherCATScanStatusTest, LostSlaveShowsNotResponding) {
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const auto reader = ASSERT_NIL_P(this->open_reader(*engine));
    this->master->set_slave_lost(1, true);
    ASSERT_EVENTUALLY_TRUE(!engine->health().empty() && engine->health()[0].lost);
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Not responding");
    EXPECT_EQ(status.description, "Check the power and cabling of the device.");
}

/// @brief it should show a slave that the bus started without as an error that tells
/// why.
TEST_F(EtherCATScanStatusTest, LeftOutSlaveShowsFailedToStart) {
    this->master->add_slave(
        slave::Properties{
            .position = 2,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = 54321,
            .name = "Left Out Module",
        }
    );
    this->master->refuse(2, {.reason = "refused SAFE-OP: Inconsistent settings"});
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const auto reader = ASSERT_NIL_P(this->open_reader(*engine));
    ASSERT_EVENTUALLY_EQ(engine->health().size(), 2);
    ASSERT_NIL(this->scanner->scan(common::ScannerContext{.count = 1}));
    const auto got = this->slaves();
    const auto s = std::ranges::find(got, 54321U, &SlaveResource::serial);
    ASSERT_NE(s, got.end());
    const auto status = s->status.value();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to start");
    EXPECT_EQ(
        status.description,
        "It refused SAFE-OP: Inconsistent settings. The other devices on the network "
        "started without it. The Driver tries it again the next time the network "
        "starts."
    );
}

/// @brief it should end the status of a left-out slave that reports "Invalid DC SYNC
/// configuration" with the DC sync advice.
TEST_F(EtherCATScanStatusTest, LeftOutSlaveShowsTheDCSyncAdvice) {
    this->master->add_slave(
        slave::Properties{
            .position = 2,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = 54321,
            .name = "Left Out Module",
        }
    );
    this->master->refuse(
        2,
        {.reason = "refused SAFE-OP: Invalid DC SYNC configuration",
         .advice = slave::DC_SYNC_ADVICE}
    );
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const auto reader = ASSERT_NIL_P(this->open_reader(*engine));
    ASSERT_EVENTUALLY_EQ(engine->health().size(), 2);
    ASSERT_NIL(this->scanner->scan(common::ScannerContext{.count = 1}));
    const auto got = this->slaves();
    const auto s = std::ranges::find(got, 54321U, &SlaveResource::serial);
    ASSERT_NE(s, got.end());
    const auto status = s->status.value();
    EXPECT_EQ(
        status.description,
        "It refused SAFE-OP: Invalid DC SYNC configuration. The other devices on the "
        "network started without it. The Driver tries it again the next time the "
        "network starts. " +
            std::string(slave::DC_SYNC_ADVICE)
    );
}

/// @brief it should show a slave that left OP as a warning while the Driver returns it
/// to OP.
TEST_F(EtherCATScanStatusTest, SlaveLeavingOpShowsAWarning) {
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const auto reader = ASSERT_NIL_P(this->open_reader(*engine));
    this->master->set_slave_transition_failure(1, slave::State::OP);
    this->master->set_slave_state(1, slave::State::PRE_OP);
    ASSERT_EVENTUALLY_TRUE(
        !engine->health().empty() && engine->health()[0].state == slave::State::PRE_OP
    );
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Not operational");
    EXPECT_EQ(
        status.description,
        "The device is in PRE-OP. The Driver is returning it to OP."
    );
}

/// @brief it should show a slave that the user disabled as disabled.
TEST_F(EtherCATScanStatusTest, ShowsADisabledSlave) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    this->set(this->slave_at(1).key, "disabled", true);
    const auto status = this->scan_status(2);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device disabled");
}

/// @brief a scanner over a mock bus with one slave, for signal specs.
class EtherCATScanSignalTest : public EtherCATScanStatusTest {
protected:
    /// @brief sends the set signal of s to the scanner.
    void signal_set(const SlaveResource &s) const {
        this->scanner->on_signal(
            synnax::channel::Channel{.handle = synnax::ethercat::slave::SET_CHANNEL},
            x::telem::Series(s.to_json().dump())
        );
    }

    /// @brief deletes the slave with key from the Core, and sends the delete signal to
    /// the scanner.
    void del(const synnax::ethercat::slave::Key &key) const {
        ASSERT_NIL(this->client->ethercat.slaves.del({key}));
        x::telem::Series series(x::telem::UUID_T, 1);
        series.write(key.data(), 1);
        this->scanner->on_signal(
            synnax::channel::Channel{.handle = synnax::ethercat::slave::DELETE_CHANNEL},
            series
        );
    }

    /// @brief returns the status of the slave with key in the Core.
    [[nodiscard]] SlaveStatus status(const synnax::ethercat::slave::Key &key) const {
        return ASSERT_NIL_P(
            this->client->statuses
                .retrieve_by_owner<synnax::ethercat::slave::StatusDetails>(
                    synnax::ethercat::slave::resource_id(key)
                )
        );
    }
};

/// @brief it should report a slave that a user disables.
TEST_F(EtherCATScanSignalTest, ReportsASlaveThatAUserDisables) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    auto s = this->slave_at(1);
    s.disabled = true;
    this->signal_set(s);
    const auto status = this->status(s.key);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device disabled");
    EXPECT_EQ(status.details.slave, s.key);
    EXPECT_TRUE(status.details.connected);
}

/// @brief it should mark a slave that a scan finds as connected.
TEST_F(EtherCATScanSignalTest, MarksAFoundSlaveConnected) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_TRUE(this->status(this->slave_at(1).key).details.connected);
}

/// @brief it should report a disabled slave that a user enables.
TEST_F(EtherCATScanSignalTest, ReportsASlaveThatAUserEnables) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    this->set(this->slave_at(1).key, "disabled", true);
    ASSERT_NIL(this->scanner->scan({.count = 2}));
    auto s = this->slave_at(1);
    s.disabled = false;
    this->signal_set(s);
    const auto status = this->status(s.key);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Device enabled");
}

/// @brief it should keep the disabled status of a slave that a user disables while a
/// scan discovers the bus.
TEST_F(EtherCATScanSignalTest, KeepsTheStatusOfASlaveDisabledDuringAScan) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    auto s = this->slave_at(1);
    s.disabled = true;
    this->master->on_scan([this, s] {
        this->set(s.key, "disabled", true);
        this->signal_set(s);
        this->master->on_scan(nullptr);
    });
    ASSERT_NIL(this->scanner->scan({.count = 2}));
    const auto status = this->status(s.key);
    EXPECT_EQ(status.message, "Device disabled");
    EXPECT_TRUE(status.details.connected);
}

/// @brief it should write no status for a slave of another rack that a user disables.
TEST_F(EtherCATScanSignalTest, IgnoresASlaveOfAnotherRack) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    auto s = this->slave_at(1);
    s.rack = ASSERT_NIL_P(this->client->racks.create("other_rack")).key;
    s.disabled = true;
    this->signal_set(s);
    EXPECT_EQ(this->status(s.key).message, "Discovered (1 inputs, 0 outputs)");
}

/// @brief it should not create again under its key a slave that a user deletes while
/// a scan discovers the bus.
TEST_F(EtherCATScanSignalTest, GivesANewKeyToASlaveDeletedDuringAScan) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto key = this->slave_at(1).key;
    this->master->on_scan([this, key] {
        this->del(key);
        this->master->on_scan(nullptr);
    });
    ASSERT_NIL(this->scanner->scan({.count = 2}));
    EXPECT_TRUE(this->slaves().empty());
    ASSERT_NIL(this->scanner->scan({.count = 3}));
    EXPECT_NE(this->slave_at(1).key, key);
}

/// @brief it should keep the status of an enabled slave that a user edits.
TEST_F(EtherCATScanSignalTest, KeepsTheStatusOfAnEditedSlave) {
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    auto s = this->slave_at(1);
    s.name = "Renamed";
    this->signal_set(s);
    EXPECT_EQ(this->status(s.key).message, "Discovered (1 inputs, 0 outputs)");
}

/// @brief it should throw on a signal from a channel that it does not watch.
TEST_F(EtherCATScanSignalTest, ThrowsOnAnUnknownSignalChannel) {
    EXPECT_THROW(
        this->scanner->on_signal(
            synnax::channel::Channel{.handle = "sy_ni_device_set"},
            x::telem::Series(std::string("{}"))
        ),
        std::invalid_argument
    );
}

/// @brief a scanner of eth0 with a slave whose input 0x6000:1 might be one that only
/// DewesoftX reads.
class EtherCATScanModeTest : public EtherCATScanTest {
protected:
    const std::vector<slave::StartupParameter> standalone{
        {.index = 0x8020, .sub_index = 9, .data_type = x::telem::UINT16_T, .value = 0},
        {.index = 0x8020, .sub_index = 2, .data_type = x::telem::UINT16_T, .value = 2},
    };
    slave::Properties props;
    std::shared_ptr<testutil::Master> master;
    std::shared_ptr<engine::Pool> pool;
    std::unique_ptr<Scanner> scanner;
    std::mt19937 rng = random_generator("EtherCATScanModeTest");

    /// @brief puts the slave on eth0, on bus 1 of a slave with two buses. Only
    /// DewesoftX reads the entry at only_read_index, and shared says whether DewesoftX
    /// also sets up the slave.
    void start(const bool shared, const uint16_t only_read_index = 0x6000) {
        auto change = x::json::json::array();
        if (shared)
            for (const auto &param: this->standalone)
                change.push_back({
                    {"index", param.index},
                    {"sub_index", param.sub_index},
                    {"data_type", "uint16"},
                    {"value", param.value},
                });
        this->props = slave::Properties{
            .network = "eth0",
            .position = 1,
            .vendor_id = 0x1,
            .product_code = 0x2,
            .serial = std::uniform_int_distribution<uint32_t>(1)(this->rng),
            .name = "Test Module",
            .input_pdos =
                {{.pdo_index = 0x1A00,
                  .index = 0x6000,
                  .sub_index = 1,
                  .bit_length = 32,
                  .is_input = true,
                  .data_type = x::telem::UINT32_T}},
            .settings = x::json::json{
                {"device", x::json::json::array()},
                {"channels",
                 {{{"entries",
                    {{{"index", only_read_index},
                      {"sub_index", 1},
                      {"only_read_by", "DewesoftX"}}}},
                   {"settings", x::json::json::array()},
                   {"requires", x::json::json::array()}}}},
                {"mode",
                 {{"index", this->standalone[0].index},
                  {"sub_index", this->standalone[0].sub_index},
                  {"value", shared ? 1 : 0},
                  {"shared", shared},
                  {"bus", 1},
                  {"switch", change}}},
            },
        };
        if (shared) this->props.settings.value()["mode"]["shared_with"] = "DewesoftX";
        this->serve();
    }

    /// @brief merges fields into the mode of the slave and serves it again.
    void set_mode(const x::json::json &fields) {
        this->props.settings.value()["mode"].merge_patch(fields);
        this->serve();
    }

    /// @brief serves props on eth0 to a new scanner.
    void serve() {
        this->master = std::make_shared<testutil::Master>();
        this->master->add_slave(this->props);
        this->pool = pool_of("eth0", this->master);
        this->scanner = std::make_unique<Scanner>(
            this->ctx,
            this->scan_task(),
            ScanTaskConfig{},
            this->pool,
            NO_FILTER
        );
    }

    /// @brief scans once and returns the status of the slave at position 1.
    [[nodiscard]] SlaveStatus scan_status() const {
        EXPECT_NIL(this->scanner->scan(common::ScannerContext{.count = 1}));
        return this->slave_at(1).status.value();
    }

    /// @brief returns the stored slave of the module, and stores it at position 1 when
    /// the Core holds none.
    [[nodiscard]] SlaveResource stored() const {
        const auto got = this->slaves();
        const auto it = std::ranges::find(
            got,
            this->props.serial,
            &SlaveResource::serial
        );
        if (it != got.end()) return *it;
        return this->store(this->props);
    }

    /// @brief stores the slave of the module with a switch at time, and scans once.
    /// Returns the status of the slave.
    [[nodiscard]] SlaveStatus scan_switched_at(const int64_t time) const {
        this->set(this->stored().key, "switched_at", time);
        return this->scan_status();
    }

    /// @brief stores the slave of the module and sends the set_standalone command for
    /// it. Returns the status that the command sets.
    synnax::task::Status set_standalone() {
        synnax::task::Command cmd;
        cmd.type = SET_STANDALONE_CMD_TYPE;
        cmd.args = {{"device", this->stored().key.to_string()}};
        cmd.key = "1";
        auto task = this->scan_task();
        EXPECT_TRUE(this->scanner->exec(cmd, task, this->ctx));
        EXPECT_FALSE(this->ctx->statuses.empty());
        return this->ctx->statuses.back();
    }
};

/// @brief it should warn about a slave that sends data that only DewesoftX reads, and
/// advise the switch.
TEST_F(EtherCATScanModeTest, WarnsAboutASlaveSetUpForAnotherProgram) {
    this->start(true);
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Set up for DewesoftX");
    EXPECT_EQ(
        status.description,
        "Synnax cannot read its data. In Configure, switch the device to Synnax."
    );
}

/// @brief it should offer only the switch for a slave with one bus that sends data that
/// only DewesoftX reads.
TEST_F(EtherCATScanModeTest, OffersOnlyTheSwitchForASingleBusSlave) {
    this->start(true, 0x6041);
    this->set_mode(
        {{"bus", nullptr}, {"shared_with", nullptr}, {"only_read_by", "DewesoftX"}}
    );
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Set up for DewesoftX");
    EXPECT_EQ(
        status.description,
        "Synnax cannot read its data. In Configure, switch the device to Synnax."
    );
}

/// @brief it should not warn about a slave in dual mode on bus 1 that sends no data
/// that only DewesoftX reads.
TEST_F(EtherCATScanModeTest, ShowsDiscoveryOfADualSlaveOnBus1) {
    this->start(true, 0x6041);
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Discovered (1 inputs, 0 outputs)");
}

/// @brief it should ask for bus 1 when a slave that runs Synnax only is on bus 2.
TEST_F(EtherCATScanModeTest, AsksForBus1ForAStandaloneSlaveOnBus2) {
    this->start(false, 0x6041);
    this->set_mode({{"bus", 2}});
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Connected to EtherCAT bus 2 IN");
    EXPECT_EQ(
        status.description,
        "In Synnax only mode, the device uses EtherCAT bus 1 IN. Connect Synnax to bus "
        "1 IN."
    );
}

/// @brief it should ask for a power restart of a slave that holds Synnax only but still
/// sends data that only DewesoftX reads.
TEST_F(EtherCATScanModeTest, AsksForAPowerRestartOfASwitchedSlave) {
    this->start(false);
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Waiting for a power restart");
    EXPECT_EQ(status.description, "Restart the power of the device.");
}

/// @brief returns the slave in Synnax mode with a catalog that marks no entry, as an
/// unmarked slave reads after a switch.
[[nodiscard]] slave::Properties unmarked_in_synnax_mode(slave::Properties props) {
    props.settings.value()["channels"] = x::json::json::array();
    props.settings.value()["mode"]["switch"] = x::json::json::array();
    props.settings.value()["mode"]["value"] = 0;
    return props;
}

/// @brief it should ask for a power restart of a slave with an unmarked catalog until
/// the slave restarts after its switch.
TEST_F(EtherCATScanModeTest, AsksForARestartOfAnUnmarkedSlaveUntilItRestarts) {
    this->start(true);
    this->master->replace_after_write(1, unmarked_in_synnax_mode(this->props));
    ASSERT_EQ(this->set_standalone().variant, synnax::status::VARIANT_SUCCESS);
    const auto held = this->scan_status();
    EXPECT_EQ(held.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(held.message, "Waiting for a power restart");
    EXPECT_EQ(
        held.description,
        "Synnax cannot tell if the switch took effect until the device restarts. "
        "Restart the power of the device."
    );
    EXPECT_EQ(this->scan_status().message, held.message);
    this->master->restart_slave(1);
    EXPECT_EQ(this->scan_status().variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should not ask for a power restart of an unmarked slave when its master
/// cannot see a restart.
TEST_F(EtherCATScanModeTest, DoesNotAskForARestartWhenTheMasterSeesNoRestart) {
    this->start(true);
    this->master->hide_restarts();
    this->master->replace_after_write(1, unmarked_in_synnax_mode(this->props));
    ASSERT_EQ(this->set_standalone().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(this->scan_status().variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should ask for bus 1 before the power restart of a switched slave on bus
/// 2.
TEST_F(EtherCATScanModeTest, AsksForBus1BeforeThePowerRestartOnBus2) {
    this->start(false);
    this->set_mode({{"bus", 2}});
    const auto status = this->scan_status();
    EXPECT_EQ(status.message, "Waiting for a power restart");
    EXPECT_EQ(
        status.description,
        "Connect Synnax to EtherCAT bus 1 IN, then restart the power of the device."
    );
}

/// @brief it should not advise a switch for a slave whose mode the scan did not read.
TEST_F(EtherCATScanModeTest, AdvisesNoSwitchWithoutAMode) {
    this->start(true);
    this->props.settings.value().erase("mode");
    this->serve();
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Set up for DewesoftX");
    EXPECT_EQ(status.description, "Synnax cannot read its data.");
}

/// @brief it should not warn about a slave in dual mode on bus 2, the bus that
/// DewesoftX does not use.
TEST_F(EtherCATScanModeTest, ShowsDiscoveryOfADualSlaveOnBus2) {
    this->start(true, 0x6041);
    this->set_mode({{"bus", 2}});
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Discovered (1 inputs, 0 outputs)");
}

/// @brief it should show the live health of a running slave over its setup warning.
TEST_F(EtherCATScanModeTest, ShowsTheLiveHealthOverTheSetupWarning) {
    this->start(true);
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const pdo::Entry entry{1, 0x6000, 1, 32, true, x::telem::UINT32_T};
    const auto reader = ASSERT_NIL_P(engine->open_reader(
        {entry},
        x::telem::Rate(100),
        1,
        engine->begin_start(this->cancel)
    ));
    ASSERT_EVENTUALLY_TRUE(
        !engine->health().empty() && engine->health()[0].operational()
    );
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Operational");
}

/// @brief it should add a failed settings read to the setup warning.
TEST_F(EtherCATScanModeTest, AddsAFailedSettingsReadToTheSetupWarning) {
    this->start(true);
    this->props.settings.value().erase("mode");
    this->serve();
    this->master->fail_settings_read(
        1,
        "failed to read 0x8020:09: Object does not exist in the object dictionary"
    );
    const auto status = this->scan_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Set up for DewesoftX");
    EXPECT_EQ(
        status.description,
        "Synnax cannot read its data. Failed to read the settings: "
        "failed to read 0x8020:09: Object does not exist in the object dictionary. The "
        "Driver tries again while no task uses the port."
    );
}

/// @brief it should write the switch that the scan read to the slave on a stopped bus.
TEST_F(EtherCATScanModeTest, SetStandaloneWritesTheSwitchToTheSlave) {
    this->start(true);
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Switched " + this->stored().name + " to Synnax only");
    EXPECT_EQ(
        status.description,
        "Restart the power of the device in slot 1 to finish."
    );
    EXPECT_EQ(
        this->master->written(),
        (std::vector<std::pair<uint16_t, std::vector<slave::StartupParameter>>>{
            {1, this->standalone},
        })
    );
}

/// @brief it should write the time of a switch to the slave at each scan.
TEST_F(EtherCATScanModeTest, ScansWriteTheSwitchTime) {
    this->start(true);
    const auto before = x::telem::Timestamp::now();
    ASSERT_EQ(this->set_standalone().variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto at = this->slave_at(1).switched_at.value();
    EXPECT_GE(at, before);
    EXPECT_LE(at, x::telem::Timestamp::now());
}

/// @brief it should write the switch time of a module whose serial number needs more
/// than 32 bits, such as the 8-byte serial number of an IOLITE module.
TEST_F(EtherCATScanModeTest, ScansWriteTheSwitchTimeOfAWideSerial) {
    this->start(true);
    this->props.serial = 0x1'0000'0001;
    this->serve();
    ASSERT_EQ(this->set_standalone().variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    EXPECT_TRUE(this->slave_at(1).switched_at.has_value());
}

/// @brief it should give no switch time to the slave of a module that replaces a
/// switched module.
TEST_F(EtherCATScanModeTest, ScansLeaveOutTheSwitchTimeOfAReplacedModule) {
    this->start(true);
    const auto switched = this->stored();
    ASSERT_EQ(this->set_standalone().variant, synnax::status::VARIANT_SUCCESS);
    auto replacement = this->props;
    replacement.serial = this->props.serial + 1;
    this->master->replace_slave(1, replacement);
    this->master->deactivate();
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto s = this->slave_at(1);
    EXPECT_NE(s.key, switched.key);
    EXPECT_FALSE(s.switched_at.has_value());
}

/// @brief it should give no switch time to the slave of a module with no serial number
/// once the slave holds a module in another slot.
TEST_F(EtherCATScanModeTest, ScansLeaveOutTheSwitchTimeOfAReplacedModuleWithNoSerial) {
    this->start(true);
    this->props.serial = 0;
    this->props.product_code = std::uniform_int_distribution<uint32_t>(3)(this->rng);
    this->serve();
    const auto switched = this->stored();
    ASSERT_EQ(this->set_standalone().variant, synnax::status::VARIANT_SUCCESS);
    auto replacement = this->props;
    replacement.position = 2;
    this->master->remove_slave(1);
    this->master->add_slave(replacement);
    this->master->deactivate();
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto s = this->slave_at(1);
    EXPECT_EQ(s.key, switched.key);
    EXPECT_FALSE(s.switched_at.has_value());
}

/// @brief it should keep the switch time that a scan wrote on the next scan.
TEST_F(EtherCATScanModeTest, KeepsTheSwitchTimeOnARescan) {
    this->start(true);
    ASSERT_EQ(this->set_standalone().variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_NIL(this->scanner->scan({.count = 1}));
    const auto first = this->slave_at(1).switched_at.value();
    ASSERT_NIL(this->scanner->scan({.count = 2}));
    EXPECT_EQ(this->slave_at(1).switched_at.value(), first);
}

/// @brief it should warn about a slave that left Synnax mode after a switch, and give
/// the time of the switch.
TEST_F(EtherCATScanModeTest, WarnsAboutASlaveThatLeftSynnaxModeAfterASwitch) {
    this->start(true);
    const auto status = this->scan_switched_at(1'763'070'000'000'000'000);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Set up for DewesoftX again");
    EXPECT_EQ(
        status.description,
        "The device was switched to Synnax at 2025-11-13 21:40 UTC, and then went "
        "back to DewesoftX mode. Switch it to Synnax again in Configure."
    );
}

/// @brief it should warn about a switched slave that holds a mode that its catalog
/// does not list.
TEST_F(EtherCATScanModeTest, WarnsAboutASwitchedSlaveInAnUnlistedMode) {
    this->start(false, 0x6041);
    this->set_mode({
        {"switch",
         {{{"index", 0x8020},
           {"sub_index", 9},
           {"data_type", "uint16"},
           {"value", 0}}}},
        {"unlisted", true},
    });
    const auto status = this->scan_switched_at(1'763'070'000'000'000'000);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Left Synnax mode");
    EXPECT_EQ(
        status.description,
        "The device was switched to Synnax at 2025-11-13 21:40 UTC, and then went to "
        "a mode that its catalog does not list. Switch it to Synnax again in Configure."
    );
}

/// @brief it should warn about a switched slave that holds another mode that its
/// catalog lists, with no program that sets it up.
TEST_F(EtherCATScanModeTest, WarnsAboutASwitchedSlaveInAnotherListedMode) {
    this->start(false, 0x6041);
    this->set_mode(
        {{"switch",
          {{{"index", 0x8020},
            {"sub_index", 9},
            {"data_type", "uint16"},
            {"value", 0}}}}}
    );
    const auto status = this->scan_switched_at(1'763'070'000'000'000'000);
    EXPECT_EQ(status.message, "Left Synnax mode");
    EXPECT_EQ(
        status.description,
        "The device was switched to Synnax at 2025-11-13 21:40 UTC, and then went to "
        "another mode. Switch it to Synnax again in Configure."
    );
}

/// @brief it should not warn about a switched slave that is still in Synnax mode.
TEST_F(EtherCATScanModeTest, DoesNotWarnAboutASwitchedSlaveInSynnaxMode) {
    this->start(false, 0x6041);
    const auto status = this->scan_switched_at(1'763'070'000'000'000'000);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should write nothing to a slave that already runs Synnax only.
TEST_F(EtherCATScanModeTest, SetStandaloneWritesNothingToAStandaloneSlave) {
    this->start(false, 0x6041);
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.description, "The device in slot 1 already runs Synnax only.");
    EXPECT_TRUE(this->master->written().empty());
}

/// @brief it should ask for no power restart when the slave maps only entries that
/// Synnax reads after the switch.
TEST_F(EtherCATScanModeTest, SetStandaloneAsksForNoRestartWhenTheEntriesChange) {
    this->start(true);
    auto switched = this->props;
    switched.input_pdos[0].index = 0x6001;
    this->master->replace_after_write(1, switched);
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Switched " + this->stored().name + " to Synnax only");
    EXPECT_EQ(status.description, "The device in slot 1 runs Synnax only now.");
}

/// @brief it should report a switch that the slave refused to save.
TEST_F(EtherCATScanModeTest, SetStandaloneReportsASwitchThatTheSlaveDidNotSave) {
    this->start(true);
    this->master->fail_write(
        0x8020,
        2,
        x::errors::Error(errors::STARTUP_PARAMETER_REJECTED, "rejected 0x8020:02")
    );
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        status.message,
        "Switched " + this->stored().name + " to Synnax until a power restart"
    );
    EXPECT_EQ(
        status.description,
        "The device in slot 1 did not save the switch, so it goes back to its saved "
        "mode when its power restarts. Rejected 0x8020:02."
    );
}

/// @brief it should report a switch whose save got no response as not confirmed, not
/// as refused.
TEST_F(EtherCATScanModeTest, SetStandaloneReportsASaveWithNoResponseAsNotConfirmed) {
    this->start(true);
    this->master->fail_write(
        0x8020,
        2,
        x::errors::Error(
            errors::STARTUP_PARAMETER_ERROR,
            "failed to write 0x8020:02: no response"
        )
    );
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        status.message,
        "Switched " + this->stored().name + " to Synnax with no confirmed save"
    );
    EXPECT_EQ(
        status.description,
        "The device in slot 1 did not confirm the save of the switch, so it can go "
        "back to its saved mode when its power restarts. Failed to write 0x8020:02: "
        "no response."
    );
}

/// @brief it should ask for a power restart, not report an unsaved switch, when the
/// scan after a switch that the slave took fails.
TEST_F(EtherCATScanModeTest, SetStandaloneAsksForARestartAfterAFailedScan) {
    this->start(true);
    this->master->fail_scan_after_write(
        x::errors::Error(errors::NO_SLAVES_FOUND, "no modules")
    );
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(
        status.description,
        "Restart the power of the device in slot 1 to finish."
    );
}

/// @brief it should ask for a power restart when the scan after the switch cannot read
/// the settings of the slave.
TEST_F(EtherCATScanModeTest, SetStandaloneAsksForARestartAfterAFailedSettingsRead) {
    this->start(true);
    auto switched = this->props;
    switched.input_pdos[0].index = 0x6001;
    switched.settings.reset();
    this->master->replace_after_write(1, switched);
    this->master->fail_settings_read(1, "failed to read 0x8020:09: no response");
    const auto status = this->set_standalone();
    EXPECT_EQ(
        status.description,
        "Restart the power of the device in slot 1 to finish."
    );
}

/// @brief it should ask for a power restart when the catalog of the slave marks no
/// entry, so the scan cannot show that the switch took effect.
TEST_F(EtherCATScanModeTest, SetStandaloneAsksForARestartWhenNoEntryIsMarked) {
    this->start(true);
    auto switched = this->props;
    switched.settings.value()["channels"] = x::json::json::array();
    this->master->replace_after_write(1, switched);
    const auto status = this->set_standalone();
    EXPECT_EQ(
        status.description,
        "Restart the power of the device in slot 1 to finish."
    );
}

/// @brief it should fail a switch when the slave holds another mode after writes that
/// it answered.
TEST_F(EtherCATScanModeTest, SetStandaloneReportsAModeThatTheSlaveKeeps) {
    this->start(true);
    this->master->set_object(1, 0x8020, 9, 1);
    this->master->ignore_write(0x8020, 9);
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to switch the device");
    EXPECT_EQ(status.description, "The device holds mode 1 after the switch.");
}

/// @brief it should fail a switch when the read of the mode after it fails.
TEST_F(EtherCATScanModeTest, SetStandaloneReportsAFailedReadOfTheMode) {
    this->start(true);
    this->master->ignore_write(0x8020, 9);
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to switch the device");
    EXPECT_EQ(
        status.description,
        "Failed to read 0x8020:09: Object does not exist in the object dictionary."
    );
}

/// @brief it should report a failed switch when the slave does not take the mode.
TEST_F(EtherCATScanModeTest, SetStandaloneReportsAModeThatTheSlaveDidNotTake) {
    this->start(true);
    this->master->fail_write(
        0x8020,
        9,
        x::errors::Error(errors::STARTUP_PARAMETER_ERROR, "rejected 0x8020:09")
    );
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to switch the device");
    EXPECT_EQ(status.description, "Rejected 0x8020:09.");
}

/// @brief it should refuse to switch a slave while a task runs its bus.
TEST_F(EtherCATScanModeTest, SetStandaloneRefusesWhileATaskRunsTheBus) {
    this->start(true);
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const pdo::Entry entry{1, 0x6000, 1, 32, true, x::telem::UINT32_T};
    const auto reader = ASSERT_NIL_P(engine->open_reader(
        {entry},
        x::telem::Rate(100),
        1,
        engine->begin_start(this->cancel)
    ));
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to switch the device");
    EXPECT_EQ(
        status.description,
        "A task uses eth0. Stop the tasks that use it first."
    );
    EXPECT_TRUE(this->master->written().empty());
}

/// @brief it should refuse at once to switch a slave while a task starts its bus.
TEST_F(EtherCATScanModeTest, SetStandaloneRefusesWhileATaskStartsTheBus) {
    this->start(true);
    this->master->hold_activate();
    const auto engine = ASSERT_NIL_P(this->pool->acquire("eth0"));
    const pdo::Entry entry{1, 0x6000, 1, 32, true, x::telem::UINT32_T};
    std::thread opener([this, &engine, &entry] {
        auto [reader, err] = engine->open_reader(
            {entry},
            x::telem::Rate(100),
            1,
            engine->begin_start(this->cancel)
        );
    });
    this->master->wait_until_activating();
    const auto status = this->set_standalone();
    this->master->release_activate();
    opener.join();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to switch the device");
    EXPECT_EQ(
        status.description,
        "A task is starting on eth0. Try again when the start ends, or stop the task."
    );
    EXPECT_TRUE(this->master->written().empty());
}

/// @brief it should report a set_standalone command that names no device.
TEST_F(EtherCATScanModeTest, SetStandaloneReportsAMissingDevice) {
    this->start(true);
    synnax::task::Command cmd;
    cmd.type = SET_STANDALONE_CMD_TYPE;
    cmd.args = x::json::json::object_t{};
    auto task = this->scan_task();
    EXPECT_TRUE(this->scanner->exec(cmd, task, this->ctx));
    ASSERT_FALSE(this->ctx->statuses.empty());
    EXPECT_EQ(this->ctx->statuses.back().message, "Failed to switch the device");
    EXPECT_EQ(
        this->ctx->statuses.back().description,
        "Device: This field is required."
    );
}

/// @brief it should refuse to switch a device that is not on its network, and call the
/// network by the name of its master.
TEST_F(EtherCATScanModeTest, SetStandaloneRefusesADeviceOffTheNetwork) {
    this->start(true);
    this->master->set_name("Ethernet 2");
    this->props.serial++;
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to switch the device");
    EXPECT_EQ(
        status.description,
        "Module " + this->stored().name +
            " is not on Ethernet 2. Check its power and cabling."
    );
    EXPECT_TRUE(this->master->written().empty());
}

/// @brief it should refuse to switch a slave whose settings hold no mode.
TEST_F(EtherCATScanModeTest, SetStandaloneRefusesASlaveWithNoMode) {
    this->start(true);
    this->props.settings.value().erase("mode");
    this->serve();
    const auto status = this->set_standalone();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to switch the device");
    EXPECT_EQ(status.description, "Synnax does not know how to switch this device.");
    EXPECT_TRUE(this->master->written().empty());
}
}
