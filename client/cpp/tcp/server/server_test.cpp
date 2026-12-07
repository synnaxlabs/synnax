// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <optional>
#include <variant>

#include "gtest/gtest.h"

#include "client/cpp/tcp/server/actions.gen.h"
#include "client/cpp/tcp/server/json.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::tcp::server {
/// @brief it should round trip a server through JSON.
TEST(Server, RoundTrips) {
    Server s;
    s.key = x::uuid::create();
    s.rack = 1;
    s.name = "Telemetry feed";
    s.address = x::net::Endpoint{.host = "10.0.0.5", .port = 5020};
    x::json::Parser parser(s.to_json());
    const auto parsed = Server::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.key, s.key);
    ASSERT_EQ(parsed.name, "Telemetry feed");
    ASSERT_EQ(parsed.address.host, "10.0.0.5");
    ASSERT_EQ(parsed.address.port, 5020);
    ASSERT_FALSE(parsed.status.has_value());
}

/// @brief it should round trip a set action through JSON.
TEST(Action, RoundTripsSet) {
    const Action action = set(
        SetPayload{
            .path = {"address", "port"},
            .value = 6000,
        }
    );
    x::json::Parser parser(to_json(action));
    const auto parsed = parse_action(parser);
    ASSERT_NIL(parser.error());
    ASSERT_TRUE(std::holds_alternative<SetPayload>(parsed));
    ASSERT_EQ(to_json(parsed), to_json(action));
}
}
