// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::ni::device {
namespace {
/// @brief creates a rack and a device on it with the given resource name.
std::pair<Device, rack::Rack>
create_device(const Synnax &client, const std::string &resource_name) {
    auto r = rack::Rack{.name = "ni_device_rack"};
    EXPECT_NIL(client.racks.create(r));
    auto dev = Device{
        .rack = r.key,
        .name = "NI 9205",
        .resource_name = resource_name,
        .model = "9205",
    };
    EXPECT_NIL(client.ni.devices.create(dev));
    return {dev, r};
}
}

/// @brief it should create a device and retrieve it by key.
TEST(Client, CreatesAndRetrievesByKey) {
    const auto client = new_test_client();
    const auto [dev, r] = create_device(client, x::uuid::create().to_string());
    ASSERT_FALSE(dev.key.is_nil());
    const auto got = ASSERT_NIL_P(client.ni.devices.retrieve(dev.key));
    ASSERT_EQ(got.name, "NI 9205");
    ASSERT_EQ(got.rack, r.key);
}

/// @brief it should retrieve a device by its resource name.
TEST(Client, RetrievesByResourceName) {
    const auto client = new_test_client();
    const auto resource_name = x::uuid::create().to_string();
    const auto [dev, r] = create_device(client, resource_name);
    const auto got = ASSERT_NIL_P(client.ni.devices.retrieve(
        Where{.resource_name = resource_name},
        x::filter::one
    ));
    ASSERT_EQ(got.key, dev.key);
}

/// @brief it should write the identity group and keep the name as stored.
TEST(Client, UpdatesIdentityAndKeepsName) {
    const auto client = new_test_client();
    const auto [dev, r] = create_device(client, x::uuid::create().to_string());
    IdentityUpdate identity;
    identity.rack = r.key;
    const auto serial = x::uuid::create().to_string();
    identity.serial = serial;
    identity.resource_name = dev.resource_name;
    identity.model = "9205";
    const auto got = ASSERT_NIL_P(client.ni.devices.update(dev.key, Update(identity)));
    ASSERT_EQ(got.serial, serial);
    ASSERT_EQ(got.name, "NI 9205");
}

/// @brief it should delete a device.
TEST(Client, Deletes) {
    const auto client = new_test_client();
    const auto [dev, r] = create_device(client, x::uuid::create().to_string());
    ASSERT_NIL(client.ni.devices.del({dev.key}));
    ASSERT_OCCURRED_AS_P(client.ni.devices.retrieve(dev.key), x::errors::NOT_FOUND);
}

/// @brief it should set the key of each device that a list create stores, in order.
TEST(Client, CreatesListInOrder) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "ni_device_rack"};
    ASSERT_NIL(client.racks.create(r));
    std::vector<Device> devices{
        {.rack = r.key,
         .name = "First",
         .resource_name = x::uuid::create().to_string(),
         .model = "9205"},
        {.rack = r.key,
         .name = "Second",
         .resource_name = x::uuid::create().to_string(),
         .model = "9211"},
    };
    ASSERT_NIL(client.ni.devices.create(devices));
    for (const auto &dev: devices) {
        const auto got = ASSERT_NIL_P(client.ni.devices.retrieve(dev.key));
        ASSERT_EQ(got.name, dev.name);
    }
}

/// @brief it should write the configuration group and keep the identity as stored.
TEST(Client, UpdatesConfigurationAndKeepsIdentity) {
    const auto client = new_test_client();
    const auto [dev, r] = create_device(client, x::uuid::create().to_string());
    ConfigurationUpdate configuration;
    configuration.name = "Thermocouples";
    configuration.identifier = "tc";
    const auto ch = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("ni_device_port"),
        x::telem::FLOAT64_T,
        true
    ));
    configuration.analog_input.channels[0] = ch.key;
    const auto got = ASSERT_NIL_P(
        client.ni.devices.update(dev.key, Update(configuration))
    );
    ASSERT_EQ(got.name, "Thermocouples");
    ASSERT_EQ(got.identifier, "tc");
    ASSERT_EQ(got.resource_name, dev.resource_name);
    ASSERT_EQ(got.model, "9205");
    ASSERT_EQ(got.analog_input.channels.at(0), ch.key);
}

/// @brief it should reject a retrieve of one device with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.ni.devices.retrieve(
            Where{.name = "NI 9205"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}

/// @brief it should keep edits to different fields from separate dispatches.
TEST(Client, DispatchesActions) {
    const auto client = new_test_client();
    const auto [dev, r] = create_device(client, x::uuid::create().to_string());
    ASSERT_NIL(client.ni.devices.dispatch(
        dev.key,
        {set(SetPayload{.path = {"name"}, .value = "Thermocouples"})}
    ));
    ASSERT_NIL(client.ni.devices.dispatch(
        dev.key,
        {set(SetPayload{.path = {"model"}, .value = "9205 (rev B)"})}
    ));
    const auto got = ASSERT_NIL_P(client.ni.devices.retrieve(dev.key));
    ASSERT_EQ(got.name, "Thermocouples");
    ASSERT_EQ(got.model, "9205 (rev B)");
    ASSERT_EQ(got.resource_name, dev.resource_name);
}

/// @brief it should refuse a dispatch to a device that does not exist.
TEST(Client, RejectsDispatchToMissingDevice) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS(
        client.ni.devices.dispatch(
            x::uuid::create(),
            {set(SetPayload{.path = {"name"}, .value = "Missing"})}
        ),
        x::errors::NOT_FOUND
    );
}
}
