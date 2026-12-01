// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/sync.h"
#include "driver/ethercat/store.h"

namespace driver::ethercat {
namespace {
/// @brief a Core client, a fresh rack on it, and a serial number that no other test
/// slave has.
struct Env {
    std::shared_ptr<synnax::Synnax> client;
    synnax::rack::Rack rack;
    std::uint32_t serial;
};

Env create_env() {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::rack::Rack rack{.name = "ethercat_store_rack"};
    EXPECT_NIL(client->racks.create(rack));
    // A Core never reuses a rack key, so the key of the fresh rack is a unique serial.
    const auto serial = rack.key;
    return {std::move(client), std::move(rack), serial};
}

MasterResource found_master(const synnax::rack::Key rack) {
    return {.rack = rack, .name = "EtherCAT eth0", .interface = "eth0"};
}

SlaveResource found_slave(
    const MasterResource &m,
    const std::uint32_t serial,
    const std::uint32_t product_code = 0x0C1E3052
) {
    return {
        .rack = m.rack,
        .name = "EL3102",
        .serial = serial,
        .vendor_id = 2,
        .product_code = product_code,
        .master = m.key,
    };
}

/// @brief syncs the master that a scan finds on the rack and returns it as stored.
MasterResource sync_master(const Env &env, common::Sync<MasterResource> &sync) {
    EXPECT_NIL(sync.sync({found_master(env.rack.key)}));
    return ASSERT_NIL_P(env.client->ethercat.masters.retrieve(
        synnax::ethercat::master::Where{.rack = env.rack.key},
        x::filter::one,
        {.include_status = true}
    ));
}
}

/// @brief it should create the master that a scan finds, with a present status.
TEST(Sync, CreatesFoundMaster) {
    auto env = create_env();
    common::Sync<MasterResource> sync(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    const auto got = sync_master(env, sync);
    ASSERT_EQ(got.interface, "eth0");
    ASSERT_EQ(got.status.value().message, "Device present");
    ASSERT_EQ(got.status.value().details.master, got.key);
}

/// @brief it should write a changed network name and keep the name that a user wrote.
TEST(Sync, KeepsMasterConfigurationOnRescan) {
    auto env = create_env();
    common::Sync<MasterResource> sync(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    const auto stored = sync_master(env, sync);
    ASSERT_NIL(env.client->ethercat.masters.dispatch(
        stored.key,
        {synnax::ethercat::master::set({.path = {"name"}, .value = "Bench bus"})}
    ));
    auto found = found_master(env.rack.key);
    found.network_name = "Ethernet 2";
    ASSERT_NIL(sync.sync({found}));
    const auto got = ASSERT_NIL_P(env.client->ethercat.masters.retrieve(stored.key));
    ASSERT_EQ(got.network_name, "Ethernet 2");
    ASSERT_EQ(got.name, "Bench bus");
}

/// @brief it should create the slaves that a scan finds, and keep the configuration
/// that a user wrote on a rescan.
TEST(Sync, CreatesAndKeepsSlaves) {
    auto env = create_env();
    common::Sync<MasterResource> masters(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    common::Sync<SlaveResource> slaves(
        std::make_unique<SlaveStore>(env.client),
        env.rack.key,
        ""
    );
    const auto m = sync_master(env, masters);
    auto found = found_slave(m, env.serial);
    ASSERT_NIL(slaves.sync({found}));
    const auto stored = ASSERT_NIL_P(env.client->ethercat.slaves.retrieve(
        synnax::ethercat::slave::Where{.serial = env.serial},
        x::filter::one,
        {.include_status = true}
    ));
    ASSERT_EQ(stored.master, m.key);
    ASSERT_EQ(stored.status.value().details.slave, stored.key);
    ASSERT_NIL(env.client->ethercat.slaves.dispatch(
        stored.key,
        {synnax::ethercat::slave::set({.path = {"name"}, .value = "Thermocouples"})}
    ));
    found.revision = 3;
    ASSERT_NIL(slaves.sync({found}));
    const auto got = ASSERT_NIL_P(env.client->ethercat.slaves.retrieve(stored.key));
    ASSERT_EQ(got.revision, 3U);
    ASSERT_EQ(got.name, "Thermocouples");
}

/// @brief it should write the bus order, and match a slave with no serial number by
/// its position in that order on a rescan.
TEST(Sync, MatchesZeroSerialSlaveByBusOrder) {
    auto env = create_env();
    common::Sync<MasterResource> masters(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    common::Sync<SlaveResource> slaves(
        std::make_unique<SlaveStore>(env.client),
        env.rack.key,
        ""
    );
    const MasterStore store(env.client);
    auto m = sync_master(env, masters);
    std::vector found{found_slave(m, 0, 1), found_slave(m, 0, 2)};
    assign_bus_keys(found, m, {}, found);
    ASSERT_NIL(slaves.sync(found));
    ASSERT_NIL(store.write_bus_order(m.key, {found[0].key, found[1].key}));
    m = ASSERT_NIL_P(env.client->ethercat.masters.retrieve(m.key));
    ASSERT_EQ(m.slaves.size(), 2U);
    const auto stored = ASSERT_NIL_P(env.client->ethercat.slaves.retrieve(
        synnax::ethercat::slave::Where{.master = m.key}
    ));
    std::vector rescan{found_slave(m, 0, 1), found_slave(m, 0, 2)};
    assign_bus_keys(rescan, m, stored, rescan);
    ASSERT_EQ(rescan[0].key, m.slaves[0]);
    ASSERT_EQ(rescan[1].key, m.slaves[1]);
    ASSERT_NIL(slaves.sync(rescan));
    const auto after = ASSERT_NIL_P(env.client->ethercat.slaves.retrieve(
        synnax::ethercat::slave::Where{.master = m.key}
    ));
    ASSERT_EQ(after.size(), 2U);
}

/// @brief it should mark a slave that a scan no longer finds as disconnected.
TEST(Sync, MarksMissingSlave) {
    auto env = create_env();
    common::Sync<MasterResource> masters(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    common::Sync<SlaveResource> slaves(
        std::make_unique<SlaveStore>(env.client),
        env.rack.key,
        ""
    );
    const auto m = sync_master(env, masters);
    ASSERT_NIL(slaves.sync({found_slave(m, env.serial)}));
    ASSERT_NIL(slaves.sync({}));
    const auto got = ASSERT_NIL_P(env.client->ethercat.slaves.retrieve(
        synnax::ethercat::slave::Where{.serial = env.serial},
        x::filter::one,
        {.include_status = true}
    ));
    ASSERT_EQ(got.status.value().message, "Device disconnected");
}

/// @brief it should keep the bus order when a rescan writes the identity of a master.
TEST(Sync, KeepsBusOrderOnMasterRescan) {
    auto env = create_env();
    common::Sync<MasterResource> sync(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    const MasterStore store(env.client);
    const auto stored = sync_master(env, sync);
    const std::vector order{x::uuid::create(), x::uuid::create()};
    ASSERT_NIL(store.write_bus_order(stored.key, order));
    auto found = found_master(env.rack.key);
    found.network_name = "Ethernet 3";
    ASSERT_NIL(sync.sync({found}));
    const auto got = ASSERT_NIL_P(env.client->ethercat.masters.retrieve(stored.key));
    ASSERT_EQ(got.network_name, "Ethernet 3");
    ASSERT_EQ(got.slaves, order);
}

/// @brief it should store a slave of its own when another rack holds a slave with the
/// same serial number, as on hardware with a fixed serial number.
TEST(Sync, StoresSameSerialSlaveOnEachRack) {
    auto env = create_env();
    synnax::rack::Rack other{.name = "ethercat_store_other_rack"};
    ASSERT_NIL(env.client->racks.create(other));
    common::Sync<MasterResource> masters(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    common::Sync<SlaveResource> slaves(
        std::make_unique<SlaveStore>(env.client),
        env.rack.key,
        "",
        x::telem::TimeSpan(0)
    );
    const auto m = sync_master(env, masters);
    auto elsewhere = found_slave(m, env.serial);
    elsewhere.rack = other.key;
    ASSERT_NIL(env.client->ethercat.slaves.create(elsewhere));
    ASSERT_NIL(slaves.sync({found_slave(m, env.serial)}));
    const auto here = ASSERT_NIL_P(env.client->ethercat.slaves.retrieve(
        synnax::ethercat::slave::Where{.serial = env.serial, .rack = env.rack.key},
        x::filter::one,
        {.include_status = true}
    ));
    ASSERT_NE(here.key, elsewhere.key);
    ASSERT_EQ(here.status.value().message, "Device present");
    const auto got = ASSERT_NIL_P(env.client->ethercat.slaves.retrieve(elsewhere.key));
    ASSERT_EQ(got.rack, other.key);
}

/// @brief it should find no slave with the serial number of a slave on another rack.
TEST(Sync, FindsSlaveOnlyOnScanRack) {
    auto env = create_env();
    synnax::rack::Rack other{.name = "ethercat_store_other_rack"};
    ASSERT_NIL(env.client->racks.create(other));
    common::Sync<MasterResource> masters(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    const auto m = sync_master(env, masters);
    auto elsewhere = found_slave(m, env.serial);
    elsewhere.rack = other.key;
    ASSERT_NIL(env.client->ethercat.slaves.create(elsewhere));
    SlaveStore store(env.client);
    const auto got = ASSERT_NIL_P(store.find(found_slave(m, env.serial)));
    ASSERT_FALSE(got.has_value());
}

/// @brief it should store each of two slaves on one bus that share a serial number.
TEST(Sync, KeepsSlavesWithRepeatedSerial) {
    auto env = create_env();
    common::Sync<MasterResource> masters(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    common::Sync<SlaveResource> slaves(
        std::make_unique<SlaveStore>(env.client),
        env.rack.key,
        ""
    );
    const auto m = sync_master(env, masters);
    std::vector found{found_slave(m, env.serial), found_slave(m, env.serial)};
    assign_bus_keys(found, m, {}, found);
    ASSERT_NIL(slaves.sync(found));
    const auto stored = ASSERT_NIL_P(env.client->ethercat.slaves.retrieve(
        synnax::ethercat::slave::Where{.master = m.key}
    ));
    ASSERT_EQ(stored.size(), 2U);
    for (const auto &s: stored)
        ASSERT_EQ(s.serial, env.serial);
}

/// @brief it should keep the stored PDOs and set a warning when a rescan finds PDOs
/// that leave out an entry that a binding addresses.
TEST(Sync, KeepsBoundPDOsOnRescan) {
    auto env = create_env();
    common::Sync<MasterResource> masters(
        std::make_unique<MasterStore>(env.client),
        env.rack.key,
        ""
    );
    common::Sync<SlaveResource> slaves(
        std::make_unique<SlaveStore>(env.client),
        env.rack.key,
        ""
    );
    const auto m = sync_master(env, masters);
    const synnax::ethercat::slave::InputEntry bound{
        synnax::ethercat::slave::PDOEntry{
            .name = "Value",
            .index = 0x6000,
            .sub_index = 1,
            .bit_length = 16,
            .data_type = x::telem::UINT16_T,
        },
        0x1A00,
    };
    synnax::channel::Channel ch{
        .name = make_unique_channel_name("ethercat_store_bound"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(env.client->channels.create(ch));
    auto created = found_slave(m, env.serial);
    created.pdos.inputs = {bound};
    created.read_bindings = {{.index = 0x6000, .sub_index = 1, .channel = ch.key}};
    ASSERT_NIL(env.client->ethercat.slaves.create(created));
    const auto stored = ASSERT_NIL_P(env.client->ethercat.slaves.retrieve(
        synnax::ethercat::slave::Where{.master = m.key}
    ));
    std::vector found{found_slave(m, env.serial)};
    found[0].revision = 2;
    assign_bus_keys(found, m, stored, found);
    keep_bound_pdos(found, stored);
    ASSERT_NIL(slaves.sync(found));
    const auto got = ASSERT_NIL_P(
        env.client->ethercat.slaves.retrieve(created.key, {.include_status = true})
    );
    ASSERT_EQ(got.revision, 2U);
    ASSERT_EQ(got.pdos.inputs.size(), 1U);
    ASSERT_EQ(got.read_bindings.size(), 1U);
    ASSERT_EQ(got.status.value().variant, synnax::status::VARIANT_WARNING);
    ASSERT_EQ(got.status.value().message, "PDO map changed");
}
}
