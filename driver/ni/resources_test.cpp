// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <optional>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/ni/chassis/chassis.h"
#include "client/cpp/ni/device/device.h"
#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/ni/resources.h"
#include "driver/ni/store.h"

namespace driver::ni {
namespace {
/// @brief a store that fails its rack retrieve while fail is set, and refuses each
/// create as invalid while refuse is set.
template<typename D>
class TestStore final : public common::Store<D> {
    Store<D> store;

public:
    bool fail = false;
    bool refuse = false;

    explicit TestStore(std::shared_ptr<synnax::Synnax> client):
        store(std::move(client)) {}

    [[nodiscard]] std::string match_key(const D &r) const override {
        return this->store.match_key(r);
    }

    [[nodiscard]] D merge_identity(D stored, const D &found) const override {
        return this->store.merge_identity(std::move(stored), found);
    }

    std::pair<std::vector<D>, x::errors::Error>
    retrieve(const synnax::rack::Key rack) override {
        if (this->fail)
            return {{}, x::errors::Error("unreachable", "Core unreachable")};
        return this->store.retrieve(rack);
    }

    std::pair<std::optional<D>, x::errors::Error> find(const D &found) override {
        return this->store.find(found);
    }

    x::errors::Error create(std::vector<D> &r) override {
        if (this->refuse) return x::errors::Error(x::errors::VALIDATION, "invalid");
        return this->store.create(r);
    }

    x::errors::Error update_identity(const D &stored, const D &merged) override {
        return this->store.update_identity(stored, merged);
    }

    x::errors::Error set_statuses(const std::vector<D> &r) override {
        return this->store.set_statuses(r);
    }
};

using TestChassisStore = TestStore<synnax::ni::chassis::Chassis>;
using TestDeviceStore = TestStore<synnax::ni::device::Device>;

/// @brief returns a series of the UUIDs.
x::telem::Series uuid_series(const std::vector<x::uuid::UUID> &keys) {
    x::telem::Series s(x::telem::UUID_T, keys.size());
    for (const auto &key: keys)
        s.write(key.data(), 1);
    return s;
}

/// @brief returns hardware that a scan found, keyed as the scanner keys it.
Device scanned(const synnax::rack::Key rack, const bool simulated) {
    Device dev;
    dev.rack = rack;
    dev.is_simulated = simulated;
    dev.resource_name = x::uuid::create().to_string();
    dev.key = simulated ? dev.resource_name : x::uuid::create().to_string();
    dev.model = "9205";
    dev.name = "NI 9205";
    dev.alias = "Dev" + dev.resource_name.substr(0, 4);
    return dev;
}

std::unique_ptr<Resources> create_resources(
    const std::shared_ptr<synnax::Synnax> &client,
    synnax::rack::Key rack
) {
    return std::make_unique<Resources>(
        std::make_unique<ChassisStore>(client),
        std::make_unique<DeviceStore>(client),
        rack
    );
}

/// @returns a scanned chassis on rack and a module linked to it.
std::pair<Device, Device> linked(const synnax::rack::Key rack) {
    auto chassis = scanned(rack, false);
    chassis.is_chassis = true;
    chassis.provides_link_name = "link";
    auto module = scanned(rack, false);
    module.connects_to_link_name = "link";
    return {chassis, module};
}
}

class ResourcesTest : public ::testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    synnax::rack::Rack rack{.name = "ni_resources_rack"};

    void SetUp() override { ASSERT_NIL(this->client->racks.create(this->rack)); }

    /// @returns the stored chassis of serial.
    [[nodiscard]] synnax::ni::chassis::Chassis
    stored_chassis(const std::string &serial) const {
        return ASSERT_NIL_P(this->client->ni.chassis.retrieve(
            synnax::ni::chassis::Where{.serial = serial},
            x::filter::one
        ));
    }

    /// @returns the stored device of serial.
    [[nodiscard]] synnax::ni::device::Device
    stored_device(const std::string &serial) const {
        return ASSERT_NIL_P(this->client->ni.devices.retrieve(
            synnax::ni::device::Where{.serial = serial},
            x::filter::one
        ));
    }
};

/// @brief it should split chassis from devices and put each module under its chassis.
TEST(FoundDevices, PutsModulesUnderTheirChassis) {
    const auto [chassis, module] = linked(1);
    const auto standalone = scanned(1, true);
    const std::vector scan{chassis, module, standalone};
    const auto chassis_key = x::uuid::create();
    ASSERT_EQ(found_chassis(scan).size(), 1);
    ASSERT_EQ(found_chassis(scan).at(0).serial, chassis.key);
    const auto devices = found_devices(
        scan,
        [&](const std::string &,
            const std::string &match) -> std::optional<synnax::ni::chassis::Key> {
            if (match == chassis.key) return chassis_key;
            return std::nullopt;
        }
    );
    ASSERT_EQ(devices.size(), 2);
    ASSERT_EQ(devices.at(0).chassis, chassis_key);
    ASSERT_EQ(devices.at(0).serial, module.key);
    ASSERT_FALSE(devices.at(1).chassis.has_value());
    ASSERT_FALSE(devices.at(1).serial.has_value());
    ASSERT_EQ(devices.at(1).resource_name, standalone.resource_name);
    ASSERT_EQ(devices.at(0).alias, module.alias);
}

/// @brief it should store a scanned chassis and its module under it.
TEST_F(ResourcesTest, StoresChassisAndModule) {
    auto [chassis, module] = linked(rack.key);
    module.hardware = synnax::ni::device::Hardware{.terminals = {"PFI0"}};
    const auto resources = create_resources(client, rack.key);
    ASSERT_NIL(resources->sync({chassis, module}));
    const auto stored_chassis = this->stored_chassis(chassis.key);
    const auto stored_module = this->stored_device(module.key);
    ASSERT_EQ(stored_module.chassis, stored_chassis.key);
    ASSERT_EQ(resources->stored_hardware(module).value().terminals.at(0), "PFI0");
}

/// @brief it should store the new alias of a device renamed in NI MAX on the next sync.
TEST_F(ResourcesTest, StoresRenamedAlias) {
    auto dev = scanned(rack.key, false);
    const auto resources = create_resources(client, rack.key);
    ASSERT_NIL(resources->sync({dev}));
    dev.alias = "Renamed" + dev.resource_name.substr(0, 4);
    ASSERT_NIL(resources->sync({dev}));
    const auto stored = this->stored_device(dev.key);
    ASSERT_EQ(stored.alias, dev.alias);
}

/// @brief it should store the alias of a chassis, and its new alias after a rename in
/// NI MAX.
TEST_F(ResourcesTest, StoresChassisAlias) {
    auto chassis = scanned(rack.key, false);
    chassis.is_chassis = true;
    const auto resources = create_resources(client, rack.key);
    ASSERT_NIL(resources->sync({chassis}));
    ASSERT_EQ(this->stored_chassis(chassis.key).alias, chassis.alias);
    chassis.alias = "Renamed" + chassis.resource_name.substr(0, 4);
    ASSERT_NIL(resources->sync({chassis}));
    ASSERT_EQ(this->stored_chassis(chassis.key).alias, chassis.alias);
}

/// @brief it should track a device that a set signal carries.
TEST_F(ResourcesTest, TracksSetSignal) {
    const auto dev = scanned(rack.key, true);
    const auto resources = create_resources(client, rack.key);
    ASSERT_NIL(resources->sync({dev}));
    auto stored = ASSERT_NIL_P(client->ni.devices.retrieve(
        synnax::ni::device::Where{.resource_name = dev.resource_name},
        x::filter::one
    ));
    stored.hardware = synnax::ni::device::Hardware{.terminals = {"PFI1"}};
    synnax::channel::Channel set_ch;
    set_ch.handle = synnax::ni::device::SET_CHANNEL;
    resources->on_signal(set_ch, x::telem::Series(stored.to_json().dump()));
    ASSERT_EQ(resources->stored_hardware(dev).value().terminals.at(0), "PFI1");
}

/// @brief it should refuse a channel that is not an NI signal.
TEST_F(ResourcesTest, RefusesUnknownSignal) {
    const auto resources = create_resources(client, rack.key);
    synnax::channel::Channel ch;
    ch.handle = "sy_device_set";
    ASSERT_THROW(
        resources->on_signal(ch, x::telem::Series(std::string("{}"))),
        std::invalid_argument
    );
}

/// @brief it should keep the chassis of stored modules when the chassis sync fails.
TEST_F(ResourcesTest, KeepsModuleChassisWhenChassisSyncFails) {
    auto [chassis, module] = linked(rack.key);
    ASSERT_NIL(create_resources(client, rack.key)->sync({chassis, module}));
    auto failing = std::make_unique<TestChassisStore>(client);
    failing->fail = true;
    Resources restarted(
        std::move(failing),
        std::make_unique<DeviceStore>(client),
        rack.key
    );
    ASSERT_OCCURRED_AS(
        restarted.sync({chassis, module}),
        x::errors::Error("unreachable", "")
    );
    const auto stored_chassis = this->stored_chassis(chassis.key);
    const auto stored_module = this->stored_device(module.key);
    ASSERT_EQ(stored_module.chassis, stored_chassis.key);
}

/// @brief it should stop tracking a device that a delete signal names.
TEST_F(ResourcesTest, DropsDeletedDevice) {
    auto dev = scanned(rack.key, true);
    dev.hardware = synnax::ni::device::Hardware{.terminals = {"PFI0"}};
    const auto resources = create_resources(client, rack.key);
    ASSERT_NIL(resources->sync({dev}));
    ASSERT_TRUE(resources->stored_hardware(dev).has_value());
    const auto stored = ASSERT_NIL_P(client->ni.devices.retrieve(
        synnax::ni::device::Where{.resource_name = dev.resource_name},
        x::filter::one
    ));
    synnax::channel::Channel delete_ch;
    delete_ch.handle = synnax::ni::device::DELETE_CHANNEL;
    resources->on_signal(delete_ch, uuid_series({stored.key}));
    ASSERT_FALSE(resources->stored_hardware(dev).has_value());
}

/// @brief it should skip a set signal sample that does not parse.
TEST_F(ResourcesTest, SkipsUnparsableSetSignal) {
    const auto resources = create_resources(client, rack.key);
    for (const auto &name:
         {synnax::ni::device::SET_CHANNEL, synnax::ni::chassis::SET_CHANNEL}) {
        synnax::channel::Channel ch;
        ch.handle = name;
        ASSERT_NO_THROW(resources->on_signal(ch, x::telem::Series(std::string("{}"))));
    }
}

/// @brief it should keep the chassis of a module when another rack holds the chassis.
TEST_F(ResourcesTest, KeepsModuleChassisWhileAnotherRackHoldsIt) {
    synnax::rack::Rack other{.name = "ni_resources_other_rack"};
    ASSERT_NIL(client->racks.create(other));
    auto [chassis, module] = linked(rack.key);
    const auto resources = create_resources(client, rack.key);
    ASSERT_NIL(resources->sync({chassis, module}));
    const auto stored_chassis = this->stored_chassis(chassis.key);
    ASSERT_NIL(client->ni.chassis.dispatch(
        stored_chassis.key,
        {synnax::ni::chassis::set({.path = {"rack"}, .value = other.key})}
    ));
    ASSERT_NIL(resources->sync({chassis, module}));
    const auto stored_module = this->stored_device(module.key);
    ASSERT_EQ(stored_module.chassis, stored_chassis.key);
}

/// @brief it should name both a chassis and a device that the Core refused.
TEST_F(ResourcesTest, NamesARefusedChassisAndDevice) {
    auto chassis = scanned(rack.key, false);
    chassis.is_chassis = true;
    const auto dev = scanned(rack.key, false);
    auto chassis_store = std::make_unique<TestChassisStore>(client);
    chassis_store->refuse = true;
    auto devices = std::make_unique<TestDeviceStore>(client);
    devices->refuse = true;
    Resources resources(std::move(chassis_store), std::move(devices), rack.key);
    const auto err = resources.sync({chassis, dev});
    ASSERT_OCCURRED_AS(err, common::REFUSED_ERROR);
    EXPECT_NE(err.data().find(chassis.key), std::string::npos) << err.data();
    EXPECT_NE(err.data().find(dev.key), std::string::npos) << err.data();
}

/// @brief it should store the modules of a chassis that the Core refused.
TEST_F(ResourcesTest, StoresModulesOfRefusedChassis) {
    auto [chassis, module] = linked(rack.key);
    auto refusing = std::make_unique<TestChassisStore>(client);
    refusing->refuse = true;
    Resources resources(
        std::move(refusing),
        std::make_unique<DeviceStore>(client),
        rack.key
    );
    ASSERT_OCCURRED_AS(resources.sync({chassis, module}), common::REFUSED_ERROR);
    const auto stored_module = this->stored_device(module.key);
    ASSERT_FALSE(stored_module.chassis.has_value());
}
}
