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

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/sync.h"
#include "driver/ni/store.h"

namespace driver::ni {
namespace {
/// @brief a Core client and a fresh rack on it.
struct Env {
    std::shared_ptr<synnax::Synnax> client;
    synnax::rack::Rack rack;
};

Env create_env() {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::rack::Rack rack{.name = "ni_store_rack"};
    EXPECT_NIL(client->racks.create(rack));
    return {std::move(client), std::move(rack)};
}

/// @brief returns the device that a scan finds on the rack.
synnax::ni::device::Device found_device(
    const synnax::rack::Key rack,
    const std::optional<std::string> &serial,
    const std::string &resource_name = x::uuid::create().to_string()
) {
    return {
        .rack = rack,
        .name = "NI 9205",
        .serial = serial,
        .resource_name = resource_name,
        .model = "NI 9205",
    };
}
}

/// @brief it should create the device that a scan finds, with a present status.
TEST(DeviceStore, CreatesFoundDevice) {
    auto [client, rack] = create_env();
    common::Sync<synnax::ni::device::Device> sync(
        std::make_unique<DeviceStore>(client),
        rack.key,
        ""
    );
    const auto serial = x::uuid::create().to_string();
    ASSERT_NIL(sync.sync({found_device(rack.key, serial)}));
    const auto got = ASSERT_NIL_P(client->ni.devices.retrieve(
        synnax::ni::device::Where{.serial = serial},
        x::filter::one,
        {.include_status = true}
    ));
    ASSERT_EQ(got.rack, rack.key);
    ASSERT_EQ(got.status.value().message, "Device present");
    ASSERT_EQ(got.status.value().details.device, got.key);
    ASSERT_TRUE(got.status.value().details.connected);
}

/// @brief it should write the identity group and keep the configuration that a user
/// wrote.
TEST(DeviceStore, KeepsConfigurationOnRescan) {
    auto [client, rack] = create_env();
    common::Sync<synnax::ni::device::Device> sync(
        std::make_unique<DeviceStore>(client),
        rack.key,
        ""
    );
    const auto serial = x::uuid::create().to_string();
    auto found = found_device(rack.key, serial);
    ASSERT_NIL(sync.sync({found}));
    const auto stored = ASSERT_NIL_P(client->ni.devices.retrieve(
        synnax::ni::device::Where{.serial = serial},
        x::filter::one
    ));
    ASSERT_NIL(client->ni.devices.dispatch(
        stored.key,
        {synnax::ni::device::set({.path = {"name"}, .value = "Thermocouples"}),
         synnax::ni::device::set({.path = {"identifier"}, .value = "tc"})}
    ));
    found.model = "NI 9205 (rev B)";
    ASSERT_NIL(sync.sync({found}));
    const auto got = ASSERT_NIL_P(client->ni.devices.retrieve(stored.key));
    ASSERT_EQ(got.model, "NI 9205 (rev B)");
    ASSERT_EQ(got.name, "Thermocouples");
    ASSERT_EQ(got.identifier, "tc");
}

/// @brief it should mark a device that a scan no longer finds as disconnected.
TEST(DeviceStore, MarksMissingDevice) {
    auto [client, rack] = create_env();
    common::Sync<synnax::ni::device::Device> sync(
        std::make_unique<DeviceStore>(client),
        rack.key,
        ""
    );
    const auto serial = x::uuid::create().to_string();
    ASSERT_NIL(sync.sync({found_device(rack.key, serial)}));
    ASSERT_NIL(sync.sync({}));
    const auto got = ASSERT_NIL_P(client->ni.devices.retrieve(
        synnax::ni::device::Where{.serial = serial},
        x::filter::one,
        {.include_status = true}
    ));
    ASSERT_EQ(got.status.value().message, "Device disconnected");
    ASSERT_FALSE(got.status.value().details.connected);
}

/// @brief it should find simulated hardware, which has no serial number, by its
/// resource name.
TEST(DeviceStore, FindsByResourceName) {
    auto [client, rack] = create_env();
    auto dev = found_device(rack.key, std::nullopt);
    ASSERT_NIL(client->ni.devices.create(dev));
    DeviceStore store(client);
    ASSERT_EQ(store.match_key(dev), dev.resource_name);
    const auto got = ASSERT_NIL_P(store.find(dev));
    ASSERT_EQ(got.value().key, dev.key);
}

/// @brief it should prefer the row on the rack of the scan when two rows hold the same
/// simulated hardware.
TEST(DeviceStore, PrefersRowOnScanRack) {
    auto [client, rack] = create_env();
    synnax::rack::Rack other{.name = "ni_store_other_rack"};
    ASSERT_NIL(client->racks.create(other));
    const auto resource_name = x::uuid::create().to_string();
    auto elsewhere = found_device(other.key, std::nullopt, resource_name);
    ASSERT_NIL(client->ni.devices.create(elsewhere));
    auto here = found_device(rack.key, std::nullopt, resource_name);
    ASSERT_NIL(client->ni.devices.create(here));
    DeviceStore store(client);
    const auto got = ASSERT_NIL_P(
        store.find(found_device(rack.key, std::nullopt, resource_name))
    );
    ASSERT_EQ(got.value().key, here.key);
}

/// @brief it should refuse a second device with a serial that another device holds.
TEST(DeviceStore, RefusesDuplicateSerial) {
    auto [client, rack] = create_env();
    const auto serial = x::uuid::create().to_string();
    auto first = found_device(rack.key, serial);
    ASSERT_NIL(client->ni.devices.create(first));
    auto second = found_device(rack.key, serial);
    ASSERT_OCCURRED_AS(client->ni.devices.create(second), x::errors::QUERY);
}

/// @brief it should find no device when none matches.
TEST(DeviceStore, FindsNoDevice) {
    auto [client, rack] = create_env();
    DeviceStore store(client);
    const auto got = ASSERT_NIL_P(
        store.find(found_device(rack.key, x::uuid::create().to_string()))
    );
    ASSERT_FALSE(got.has_value());
}

/// @brief it should keep the stored hardware when the scan did not read it.
TEST(DeviceStore, KeepsHardwareTheScanDidNotRead) {
    synnax::ni::device::Device stored{.identifier = "tc"};
    stored.hardware = synnax::ni::device::Hardware{.terminals = {"PFI0"}};
    const synnax::ni::device::Device found{.serial = "01A", .model = "NI 9205"};
    const auto merged = merge_identity(stored, found);
    ASSERT_EQ(merged.hardware.value().terminals.at(0), "PFI0");
    ASSERT_EQ(merged.serial, "01A");
    ASSERT_EQ(merged.identifier, "tc");
}

/// @brief it should set only the identity fields that differ from the stored ones.
TEST(DeviceStore, SetsOnlyChangedIdentityFields) {
    const synnax::ni::device::Device stored{
        .serial = "01A",
        .resource_name = "Dev1",
        .model = "NI 9205",
        .identifier = "tc",
    };
    auto merged = stored;
    merged.model = "NI 9205 (rev B)";
    merged.identifier = "other";
    const auto sets = identity_sets(stored, merged);
    ASSERT_EQ(sets.size(), 1);
    ASSERT_EQ(sets[0].path, std::vector<std::string>{"model"});
    ASSERT_EQ(sets[0].value, "NI 9205 (rev B)");
}

/// @brief it should set nothing when the identity is unchanged.
TEST(DeviceStore, SetsNothingForUnchangedIdentity) {
    const synnax::ni::device::Device stored{.serial = "01A", .model = "NI 9205"};
    ASSERT_TRUE(identity_sets(stored, stored).empty());
}

/// @brief it should set a null value for an identity field that the merged device
/// lacks.
TEST(DeviceStore, SetsNullForRemovedIdentityField) {
    synnax::ni::device::Device stored{.serial = "01A"};
    stored.chassis = x::uuid::create();
    auto merged = stored;
    merged.chassis = std::nullopt;
    const auto sets = identity_sets(stored, merged);
    ASSERT_EQ(sets.size(), 1);
    ASSERT_EQ(sets[0].path, std::vector<std::string>{"chassis"});
    ASSERT_TRUE(sets[0].value.is_null());
}

/// @brief it should create the chassis that a scan finds, with a present status.
TEST(ChassisStore, CreatesFoundChassis) {
    auto [client, rack] = create_env();
    common::Sync<synnax::ni::chassis::Chassis> sync(
        std::make_unique<ChassisStore>(client),
        rack.key,
        ""
    );
    const auto serial = x::uuid::create().to_string();
    ASSERT_NIL(sync.sync({{
        .rack = rack.key,
        .name = "NI cDAQ-9189",
        .serial = serial,
        .resource_name = x::uuid::create().to_string(),
        .model = "cDAQ-9189",
    }}));
    const auto got = ASSERT_NIL_P(client->ni.chassis.retrieve(
        synnax::ni::chassis::Where{.serial = serial},
        x::filter::one,
        {.include_status = true}
    ));
    ASSERT_EQ(got.name, "NI cDAQ-9189");
    ASSERT_EQ(got.status.value().details.chassis, got.key);
}

/// @brief it should mark a device that a client created and a scan does not find as
/// disconnected.
TEST(DeviceStore, MarksMissingDeviceThatAClientCreated) {
    auto [client, rack] = create_env();
    auto dev = found_device(rack.key, x::uuid::create().to_string());
    ASSERT_NIL(client->ni.devices.create(dev));
    common::Sync<synnax::ni::device::Device> sync(
        std::make_unique<DeviceStore>(client),
        rack.key,
        ""
    );
    ASSERT_NIL(sync.sync({}));
    const auto got = ASSERT_NIL_P(
        client->ni.devices.retrieve(dev.key, {.include_status = true})
    );
    ASSERT_EQ(got.status.value().message, "Device disconnected");
}

namespace {
synnax::ni::chassis::Chassis
found_chassis(const synnax::rack::Key rack, const std::string &serial) {
    return {
        .rack = rack,
        .name = "NI cDAQ-9189",
        .serial = serial,
        .resource_name = x::uuid::create().to_string(),
        .model = "cDAQ-9189",
    };
}
}

/// @brief it should write the identity group of a chassis and keep the name that a
/// user wrote.
TEST(ChassisStore, KeepsConfigurationOnRescan) {
    auto [client, rack] = create_env();
    common::Sync<synnax::ni::chassis::Chassis> sync(
        std::make_unique<ChassisStore>(client),
        rack.key,
        ""
    );
    const auto serial = x::uuid::create().to_string();
    auto found = found_chassis(rack.key, serial);
    ASSERT_NIL(sync.sync({found}));
    const auto stored = ASSERT_NIL_P(client->ni.chassis.retrieve(
        synnax::ni::chassis::Where{.serial = serial},
        x::filter::one
    ));
    ASSERT_NIL(client->ni.chassis.dispatch(
        stored.key,
        {synnax::ni::chassis::set({.path = {"name"}, .value = "Bench chassis"})}
    ));
    found.model = "cDAQ-9189 (rev B)";
    ASSERT_NIL(sync.sync({found}));
    const auto got = ASSERT_NIL_P(client->ni.chassis.retrieve(stored.key));
    ASSERT_EQ(got.model, "cDAQ-9189 (rev B)");
    ASSERT_EQ(got.name, "Bench chassis");
}

/// @brief it should mark a chassis that a scan no longer finds as disconnected.
TEST(ChassisStore, MarksMissingChassis) {
    auto [client, rack] = create_env();
    common::Sync<synnax::ni::chassis::Chassis> sync(
        std::make_unique<ChassisStore>(client),
        rack.key,
        ""
    );
    const auto serial = x::uuid::create().to_string();
    ASSERT_NIL(sync.sync({found_chassis(rack.key, serial)}));
    ASSERT_NIL(sync.sync({}));
    const auto got = ASSERT_NIL_P(client->ni.chassis.retrieve(
        synnax::ni::chassis::Where{.serial = serial},
        x::filter::one,
        {.include_status = true}
    ));
    ASSERT_EQ(got.status.value().message, "Device disconnected");
}
}
