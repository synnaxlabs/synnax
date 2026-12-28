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
        .name = make_unique_name("NI 9205"),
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
    ASSERT_EQ(got.name, dev.name);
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
         .name = make_unique_name("First"),
         .resource_name = x::uuid::create().to_string(),
         .model = "9205"},
        {.rack = r.key,
         .name = make_unique_name("Second"),
         .resource_name = x::uuid::create().to_string(),
         .model = "9211"},
    };
    ASSERT_NIL(client.ni.devices.create(devices));
    for (const auto &dev: devices) {
        const auto got = ASSERT_NIL_P(client.ni.devices.retrieve(dev.key));
        ASSERT_EQ(got.name, dev.name);
    }
}

/// @brief it should refuse a device whose name is taken, or number the name when the
/// options ask for a free one.
TEST(Client, CreatesWithATakenName) {
    const auto client = new_test_client();
    const auto [first, r] = create_device(client, x::uuid::create().to_string());
    auto again = first;
    again.key = x::uuid::UUID();
    again.resource_name = x::uuid::create().to_string();
    ASSERT_OCCURRED_AS(client.ni.devices.create(again), x::errors::VALIDATION);
    ASSERT_NIL(client.ni.devices.create(again, {.rename_if_taken = true}));
    ASSERT_EQ(again.name, first.name + " (1)");
    const auto got = ASSERT_NIL_P(client.ni.devices.retrieve(again.key));
    ASSERT_EQ(got.name, again.name);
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
    const auto name = make_unique_name("Thermocouples");
    ASSERT_NIL(client.ni.devices.dispatch(
        dev.key,
        {set(SetPayload{.path = {"name"}, .value = name})}
    ));
    ASSERT_NIL(client.ni.devices.dispatch(
        dev.key,
        {set(SetPayload{.path = {"model"}, .value = "9205 (rev B)"})}
    ));
    const auto got = ASSERT_NIL_P(client.ni.devices.retrieve(dev.key));
    ASSERT_EQ(got.name, name);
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

/// @brief it should refuse an action with text that is not valid UTF-8.
TEST(Client, RefusesInvalidUTF8) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS(
        client.ni.devices.dispatch(
            x::uuid::create(),
            {set(SetPayload{.path = {"name"}, .value = "\xFF"})}
        ),
        x::errors::VALIDATION
    );
}
}
