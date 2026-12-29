// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::ni::chassis {
namespace {
/// @brief creates a cDAQ-9189 chassis with the given serial on a new rack.
Chassis create_chassis(const Synnax &client, const std::string &serial = "") {
    auto r = rack::Rack{.name = "ni_chassis_rack"};
    EXPECT_NIL(client.racks.create(r));
    auto chassis = Chassis{
        .rack = r.key,
        .name = make_unique_name("cDAQ-9189"),
        .serial = serial,
        .resource_name = x::uuid::create().to_string(),
        .model = "cDAQ-9189",
    };
    EXPECT_NIL(client.ni.chassis.create(chassis));
    return chassis;
}
}

/// @brief it should create, rename, and delete a chassis.
TEST(Client, CreatesUpdatesAndDeletes) {
    const auto client = new_test_client();
    const auto chassis = create_chassis(client);
    const auto name = make_unique_name("Bench chassis");
    ASSERT_NIL(client.ni.chassis.dispatch(
        chassis.key,
        {set(SetPayload{.path = {"name"}, .value = name})}
    ));
    const auto got = ASSERT_NIL_P(client.ni.chassis.retrieve(chassis.key));
    ASSERT_EQ(got.name, name);
    ASSERT_EQ(got.resource_name, chassis.resource_name);
    ASSERT_NIL(client.ni.chassis.del({chassis.key}));
    ASSERT_OCCURRED_AS_P(client.ni.chassis.retrieve(chassis.key), x::errors::NOT_FOUND);
}

/// @brief it should refuse a chassis whose name is taken, or number the name when the
/// options ask for a free one.
TEST(Client, CreatesWithATakenName) {
    const auto client = new_test_client();
    const auto first = create_chassis(client);
    auto again = first;
    again.key = x::uuid::UUID();
    again.resource_name = x::uuid::create().to_string();
    ASSERT_OCCURRED_AS(client.ni.chassis.create(again), x::errors::VALIDATION);
    ASSERT_NIL(client.ni.chassis.create(again, {.rename_if_taken = true}));
    ASSERT_EQ(again.name, first.name + " (1)");
    const auto got = ASSERT_NIL_P(client.ni.chassis.retrieve(again.key));
    ASSERT_EQ(got.name, again.name);
}

/// @brief it should retrieve chassis by a filter.
TEST(Client, RetrievesByFilter) {
    const auto client = new_test_client();
    const auto serial = x::uuid::create().to_string();
    const auto chassis = create_chassis(client, serial);
    const auto list = ASSERT_NIL_P(client.ni.chassis.retrieve(Where{.serial = serial}));
    ASSERT_EQ(list.size(), 1);
    ASSERT_EQ(list[0].key, chassis.key);
    const auto one = ASSERT_NIL_P(
        client.ni.chassis.retrieve(Where{.serial = serial}, x::filter::one)
    );
    ASSERT_EQ(one.key, chassis.key);
}

/// @brief it should reject a retrieve of one chassis with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.ni.chassis.retrieve(
            Where{.name = "cDAQ-9189"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}

/// @brief it should apply the actions of a dispatch to a chassis.
TEST(Client, DispatchesActions) {
    const auto client = new_test_client();
    const auto chassis = create_chassis(client);
    const auto name = make_unique_name("Bench chassis");
    ASSERT_NIL(client.ni.chassis.dispatch(
        chassis.key,
        {set(SetPayload{.path = {"name"}, .value = name})}
    ));
    const auto got = ASSERT_NIL_P(client.ni.chassis.retrieve(chassis.key));
    ASSERT_EQ(got.name, name);
    ASSERT_EQ(got.model, "cDAQ-9189");
}

/// @brief it should refuse an action with text that is not valid UTF-8.
TEST(Client, RefusesInvalidUTF8) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS(
        client.ni.chassis.dispatch(
            x::uuid::create(),
            {set(SetPayload{.path = {"name"}, .value = "\xFF"})}
        ),
        x::errors::VALIDATION
    );
}
}
