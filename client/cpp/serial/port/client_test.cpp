// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::serial::port {
namespace {
Port new_port(const rack::Key rack) {
    return Port{
        .rack = rack,
        .name = make_unique_name("GPS receiver"),
        .path = "/dev/ttyUSB0",
        .line = Line{.baud_rate = 115200, .parity = PARITY_EVEN_},
    };
}
}

/// @brief it should return NOT_FOUND for a key that no port has.
TEST(Client, RetrieveMissing) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.serial.ports.retrieve(x::uuid::create()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should create a port that a retrieve by key and by rack then return.
TEST(Client, CreatesPort) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "serial_port_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto p = new_port(r.key);
    ASSERT_NIL(client.serial.ports.create(p));
    ASSERT_FALSE(p.key.is_nil());
    const auto got = ASSERT_NIL_P(client.serial.ports.retrieve(p.key));
    ASSERT_EQ(got.name, p.name);
    ASSERT_EQ(got.path, "/dev/ttyUSB0");
    ASSERT_EQ(got.line.baud_rate, 115200);
    ASSERT_EQ(got.line.parity, PARITY_EVEN_);
    const auto on_rack = ASSERT_NIL_P(
        client.serial.ports.retrieve(Where{.rack = r.key})
    );
    ASSERT_EQ(on_rack.size(), 1);
    ASSERT_EQ(on_rack[0].key, p.key);
}

/// @brief it should refuse a port that has no path.
TEST(Client, RejectsInvalidPort) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "serial_port_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto p = new_port(r.key);
    p.path = "";
    ASSERT_OCCURRED_AS(client.serial.ports.create(p), x::errors::VALIDATION);
}

/// @brief it should reject a retrieve of one port with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.serial.ports.retrieve(
            Where{.name = "GPS receiver"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}
}
