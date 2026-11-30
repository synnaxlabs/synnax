// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <optional>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/ethercat/store.h"

namespace driver::ethercat {
namespace {
SlaveResource zero_serial(const std::uint32_t product_code) {
    return {.vendor_id = 2, .product_code = product_code};
}
}

/// @brief it should keep the stored bus order when it merges a found master.
TEST(Store, MasterMergeKeepsBusOrder) {
    const std::vector order{x::uuid::create()};
    const MasterResource stored{.name = "Bus", .interface = "eth0", .slaves = order};
    const MasterResource found{.rack = 3, .interface = "eth0", .network_name = "Eth 2"};
    const auto merged = merge_identity(stored, found);
    ASSERT_EQ(merged.slaves, order);
    ASSERT_EQ(merged.name, "Bus");
    ASSERT_EQ(merged.rack, 3U);
    ASSERT_EQ(merged.network_name, "Eth 2");
}

/// @brief it should keep the stored switch time when a found slave holds none.
TEST(Store, SlaveMergeKeepsSwitchTime) {
    SlaveResource stored{.name = "Thermocouples", .serial = 7};
    stored.switched_at = x::telem::TimeStamp(10);
    const SlaveResource found{.serial = 7, .revision = 4};
    const auto merged = merge_identity(stored, found);
    ASSERT_EQ(merged.switched_at, x::telem::TimeStamp(10));
    ASSERT_EQ(merged.revision, 4U);
    ASSERT_EQ(merged.name, "Thermocouples");
}

/// @brief it should match a master by its rack and interface.
TEST(Store, MasterMatchKey) {
    const MasterStore store(nullptr);
    const MasterResource a{.rack = 1, .interface = "eth0"};
    const MasterResource b{.rack = 2, .interface = "eth0"};
    ASSERT_EQ(store.match_key(a), "1:eth0");
    ASSERT_NE(store.match_key(a), store.match_key(b));
}

/// @brief it should match a slave with a serial number by vendor, product, and serial.
TEST(Store, SlaveMatchKey) {
    const SlaveStore store(nullptr);
    SlaveResource s{.serial = 9, .vendor_id = 2, .product_code = 5};
    ASSERT_EQ(store.match_key(s), "2:5:9");
    s.serial = 0;
    s.key = x::uuid::create();
    ASSERT_EQ(store.match_key(s), s.key.to_string());
}

/// @brief it should give a slave with no serial number the key of the stored slave at
/// its bus position.
TEST(Store, AssignBusKeysReusesStoredKey) {
    auto first = zero_serial(1);
    first.key = x::uuid::create();
    auto second = zero_serial(2);
    second.key = x::uuid::create();
    const MasterResource stored{.slaves = {first.key, second.key}};
    std::vector found{zero_serial(1), zero_serial(2)};
    assign_bus_keys(found, stored, {second, first}, found);
    ASSERT_EQ(found[0].key, first.key);
    ASSERT_EQ(found[1].key, second.key);
}

/// @brief it should give a new key to a slave whose bus position holds other hardware
/// or no slave.
TEST(Store, AssignBusKeysCreatesNewKey) {
    auto stored_slave = zero_serial(1);
    stored_slave.key = x::uuid::create();
    const MasterResource stored{.slaves = {stored_slave.key}};
    std::vector found{zero_serial(2), zero_serial(1)};
    assign_bus_keys(found, stored, {stored_slave}, found);
    ASSERT_NE(found[0].key, stored_slave.key);
    ASSERT_FALSE(found[0].key.is_nil());
    ASSERT_FALSE(found[1].key.is_nil());
    ASSERT_NE(found[0].key, found[1].key);
}

/// @brief it should leave the key of a slave with a serial number unset.
TEST(Store, AssignBusKeysSkipsSerial) {
    std::vector found{SlaveResource{.serial = 4}};
    assign_bus_keys(found, MasterResource{}, {}, found);
    ASSERT_TRUE(found[0].key.is_nil());
}

/// @brief it should not give a slave with no serial number the key of a stored slave
/// with a serial number at its bus position.
TEST(Store, AssignBusKeysSkipsStoredSerial) {
    auto stored_slave = zero_serial(1);
    stored_slave.key = x::uuid::create();
    stored_slave.serial = 5;
    const MasterResource stored{.slaves = {stored_slave.key}};
    std::vector found{zero_serial(1)};
    assign_bus_keys(found, stored, {stored_slave}, found);
    ASSERT_NE(found[0].key, stored_slave.key);
}

/// @brief it should give each slave that the bus order does not cover the key of a
/// stored slave that no position claimed.
TEST(Store, AssignBusKeysFallsBackToUnclaimed) {
    auto first = zero_serial(1);
    first.key = x::uuid::create();
    auto second = zero_serial(1);
    second.key = x::uuid::create();
    std::vector found{zero_serial(1), zero_serial(1), zero_serial(1)};
    assign_bus_keys(found, MasterResource{}, {first, second}, found);
    ASSERT_EQ(found[0].key, first.key);
    ASSERT_EQ(found[1].key, second.key);
    ASSERT_NE(found[2].key, first.key);
    ASSERT_NE(found[2].key, second.key);
    ASSERT_FALSE(found[2].key.is_nil());
}

/// @brief it should leave the stored slave at a bus position to the found slave at that
/// position, even when an earlier found slave could take it.
TEST(Store, AssignBusKeysPrefersBusPosition) {
    auto first = zero_serial(1);
    first.key = x::uuid::create();
    const MasterResource stored{.slaves = {x::uuid::create(), first.key}};
    std::vector found{zero_serial(1), zero_serial(1)};
    assign_bus_keys(found, stored, {first}, found);
    ASSERT_EQ(found[1].key, first.key);
    ASSERT_NE(found[0].key, first.key);
}

/// @brief it should set only the master identity fields that changed, and never the
/// bus order that the merge keeps.
TEST(Store, MasterSetsOnlyChangedIdentityFields) {
    const MasterResource stored{
        .rack = 1,
        .interface = "eth0",
        .network_name = "Eth 1",
        .slaves = {x::uuid::create()},
    };
    const MasterResource found{.rack = 1, .interface = "eth0", .network_name = "Eth 2"};
    const auto sets = identity_sets(stored, merge_identity(stored, found));
    ASSERT_EQ(sets.size(), 1);
    ASSERT_EQ(sets[0].path, std::vector<std::string>{"network_name"});
    ASSERT_EQ(sets[0].value, "Eth 2");
}

/// @brief it should set nothing when the slave identity is unchanged.
TEST(Store, SlaveSetsNothingForUnchangedIdentity) {
    const SlaveResource stored{.serial = 7, .vendor_id = 2, .product_code = 5};
    ASSERT_TRUE(identity_sets(stored, stored).empty());
}

/// @brief it should set a null value for a slave identity field that merged lacks.
TEST(Store, SlaveSetsNullForRemovedIdentityField) {
    SlaveResource stored{.serial = 7};
    stored.switched_at = x::telem::TimeStamp(10);
    auto merged = stored;
    merged.switched_at = std::nullopt;
    const auto sets = identity_sets(stored, merged);
    ASSERT_EQ(sets.size(), 1);
    ASSERT_EQ(sets[0].path, std::vector<std::string>{"switched_at"});
    ASSERT_TRUE(sets[0].value.is_null());
}

/// @brief it should key slaves that share a serial number by bus position, and keep
/// the stored slave that held that serial number.
TEST(Store, AssignBusKeysKeysRepeatedSerials) {
    const SlaveResource repeated{.serial = 9, .vendor_id = 2, .product_code = 5};
    auto stored_slave = repeated;
    stored_slave.key = x::uuid::create();
    const MasterResource stored{.slaves = {stored_slave.key}};
    std::vector found{repeated, repeated};
    assign_bus_keys(found, stored, {stored_slave}, found);
    ASSERT_EQ(found[0].key, stored_slave.key);
    ASSERT_FALSE(found[1].key.is_nil());
    ASSERT_NE(found[1].key, stored_slave.key);
    ASSERT_EQ(found[0].serial, 0U);
    ASSERT_EQ(found[1].serial, 0U);
    const SlaveStore store(nullptr);
    ASSERT_NE(store.match_key(found[0]), store.match_key(found[1]));
}

/// @brief it should key slaves that share a serial number on two masters of one rack
/// by bus position.
TEST(Store, AssignBusKeysKeysSerialsRepeatedAcrossMasters) {
    const SlaveResource repeated{.serial = 9, .vendor_id = 2, .product_code = 5};
    std::vector first{repeated};
    std::vector second{repeated};
    const std::vector rack{repeated, repeated};
    assign_bus_keys(first, MasterResource{}, {}, rack);
    assign_bus_keys(second, MasterResource{}, {}, rack);
    ASSERT_EQ(first[0].serial, 0U);
    ASSERT_EQ(second[0].serial, 0U);
    const SlaveStore store(nullptr);
    ASSERT_NE(store.match_key(first[0]), store.match_key(second[0]));
}

/// @brief it should give a slave whose serial number no longer repeats the key of the
/// stored slave of its model with no serial number at its bus position.
TEST(Store, AssignBusKeysKeepsSlaveWhoseSerialStopsRepeating) {
    auto stored_slave = zero_serial(5);
    stored_slave.key = x::uuid::create();
    const MasterResource stored{.slaves = {stored_slave.key}};
    std::vector found{SlaveResource{.serial = 9, .vendor_id = 2, .product_code = 5}};
    assign_bus_keys(found, stored, {stored_slave}, found);
    ASSERT_EQ(found[0].key, stored_slave.key);
    ASSERT_EQ(found[0].serial, 0U);
}

/// @brief it should leave a unique serial number to match by serial when a stored
/// slave holds it.
TEST(Store, AssignBusKeysKeepsStoredSerialMatch) {
    auto at_position = zero_serial(5);
    at_position.key = x::uuid::create();
    auto by_serial = zero_serial(5);
    by_serial.key = x::uuid::create();
    by_serial.serial = 9;
    const MasterResource stored{.slaves = {at_position.key}};
    std::vector found{SlaveResource{.serial = 9, .vendor_id = 2, .product_code = 5}};
    assign_bus_keys(found, stored, {at_position, by_serial}, found);
    ASSERT_TRUE(found[0].key.is_nil());
    ASSERT_EQ(found[0].serial, 9U);
}
}
