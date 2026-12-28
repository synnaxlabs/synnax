// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <variant>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::can::bus {
namespace {
Bus new_bus(const rack::Key rack) {
    return Bus{
        .rack = rack,
        .name = make_unique_name("Engine bus"),
        .adapter = SocketcanAdapter{.interface = "can0"},
        .bitrate = 250000,
        .fd = FD{.data_bitrate = 5000000},
    };
}
}

/// @brief it should return NOT_FOUND for a key that no bus has.
TEST(Client, RetrieveMissing) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.can.buses.retrieve(x::uuid::create()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should create a bus that a retrieve by key and by rack then return.
TEST(Client, CreatesBus) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "can_bus_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto b = new_bus(r.key);
    ASSERT_NIL(client.can.buses.create(b));
    ASSERT_FALSE(b.key.is_nil());
    const auto got = ASSERT_NIL_P(client.can.buses.retrieve(b.key));
    ASSERT_EQ(got.name, b.name);
    ASSERT_EQ(std::get<SocketcanAdapter>(got.adapter).interface, "can0");
    ASSERT_EQ(got.bitrate, 250000);
    ASSERT_TRUE(got.fd.has_value());
    ASSERT_EQ(got.fd.value_or(FD{}).data_bitrate, 5000000);
    const auto on_rack = ASSERT_NIL_P(client.can.buses.retrieve(Where{.rack = r.key}));
    ASSERT_EQ(on_rack.size(), 1);
    ASSERT_EQ(on_rack[0].key, b.key);
}

/// @brief it should refuse a bus that has no interface.
TEST(Client, RejectsInvalidBus) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "can_bus_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto b = new_bus(r.key);
    b.adapter = SocketcanAdapter{};
    ASSERT_OCCURRED_AS(client.can.buses.create(b), x::errors::VALIDATION);
}

/// @brief it should reject a retrieve of one bus with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.can.buses.retrieve(
            Where{.name = "Engine bus"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}
}
