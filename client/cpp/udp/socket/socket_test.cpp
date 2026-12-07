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

#include "client/cpp/udp/socket/actions.gen.h"
#include "client/cpp/udp/socket/json.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::udp::socket {
/// @brief it should round trip a socket through JSON.
TEST(Socket, RoundTrips) {
    Socket s;
    s.key = x::uuid::create();
    s.rack = 1;
    s.name = "Telemetry downlink";
    s.local = x::net::BindAddress{.port = 5020};
    s.remote = x::net::Endpoint{.host = "10.0.0.5", .port = 6000};
    x::json::Parser parser(s.to_json());
    const auto parsed = Socket::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.key, s.key);
    ASSERT_FALSE(parsed.local.host.has_value());
    ASSERT_EQ(parsed.local.port, std::optional<std::uint16_t>{5020});
    ASSERT_TRUE(parsed.remote.has_value());
    ASSERT_EQ(parsed.remote.value().host, "10.0.0.5");
    ASSERT_EQ(parsed.remote.value().port, 6000);
}

/// @brief it should round trip a set action through JSON.
TEST(Action, RoundTripsSet) {
    const Action action = set(
        SetPayload{
            .path = {"remote", "port"},
            .value = 7000,
        }
    );
    x::json::Parser parser(to_json(action));
    const auto parsed = parse_action(parser);
    ASSERT_NIL(parser.error());
    ASSERT_TRUE(std::holds_alternative<SetPayload>(parsed));
    ASSERT_EQ(to_json(parsed), to_json(action));
}
}
