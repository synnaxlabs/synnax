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
#include "client/cpp/tcp/server/proto.gen.h"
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

/// @brief it should round trip a server through protobuf.
TEST(Server, RoundTripsProto) {
    Server s;
    s.key = x::uuid::create();
    s.rack = 1;
    s.name = "Telemetry feed";
    s.address = x::net::Endpoint{.host = "10.0.0.5", .port = 5020};
    const auto pb = ASSERT_NIL_P(s.to_proto());
    const auto parsed = ASSERT_NIL_P(Server::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), s.to_json());
}

/// @brief it should round trip a filter tree through protobuf.
TEST(Where, RoundTripsProto) {
    const auto where = (Where{.name = "Scale"} && Where{.rack = 1}) ||
                       !Where{.key = x::uuid::create()};
    const auto pb = ASSERT_NIL_P(where.to_proto());
    const auto parsed = ASSERT_NIL_P(Where::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), where.to_json());
}

/// @brief it should round trip a retrieve request with every option through protobuf.
TEST(RetrieveRequest, RoundTripsProto) {
    const auto key = x::uuid::create();
    const auto req = RetrieveRequest::from(
        Where{.key = key},
        {
            .search_term = "Scale",
            .after = Cursor{.key = key},
            .limit = 10,
            .include_status = true,
        }
    );
    const auto pb = ASSERT_NIL_P(req.to_proto());
    const auto parsed = ASSERT_NIL_P(RetrieveRequest::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), req.to_json());
}

/// @brief it should round trip a retrieve response with a status through protobuf.
TEST(RetrieveResponse, RoundTripsProto) {
    Server s;
    s.key = x::uuid::create();
    s.rack = 1;
    s.name = "Telemetry feed";
    s.address = x::net::Endpoint{.host = "10.0.0.5", .port = 5020};
    Status status;
    status.key = "status";
    status.variant = "success";
    status.message = "Connected";
    status.details = StatusDetails{.rack = 1, .server = s.key};
    s.status = status;
    const RetrieveResponse res{.servers = {s}, .seq = 7};
    const auto pb = ASSERT_NIL_P(res.to_proto());
    const auto parsed = ASSERT_NIL_P(RetrieveResponse::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), res.to_json());
}

/// @brief it should round trip a connected status through JSON and protobuf.
TEST(StatusDetails, RoundTripsConnected) {
    const StatusDetails details{
        .rack = 1,
        .server = x::uuid::create(),
        .connected = true
    };
    x::json::Parser parser(details.to_json());
    const auto parsed = StatusDetails::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_TRUE(parsed.connected);
    const auto pb = ASSERT_NIL_P(details.to_proto());
    ASSERT_TRUE(pb.connected());
    const auto from_pb = ASSERT_NIL_P(StatusDetails::from_proto(pb));
    ASSERT_TRUE(from_pb.connected);
}

/// @brief it should parse status details with no connected field as disconnected.
TEST(StatusDetails, DefaultsToDisconnected) {
    const auto server = x::uuid::create();
    x::json::Parser parser(x::json::json{{"rack", 1}, {"server", server.to_string()}});
    const auto parsed = StatusDetails::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_FALSE(parsed.connected);
    ASSERT_EQ(parsed.server, server);
}
}
