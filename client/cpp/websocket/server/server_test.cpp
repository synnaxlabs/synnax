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

#include "client/cpp/websocket/server/actions.gen.h"
#include "client/cpp/websocket/server/json.gen.h"
#include "client/cpp/websocket/server/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::websocket::server {
namespace {
Server feed_server() {
    return Server{
        .key = x::uuid::create(),
        .rack = 1,
        .name = "Telemetry feed",
        .transport = tls::PlaintextTransport{},
        .address = x::net::Address{.host = "10.0.0.5", .port = 8080},
        .path = "/stream",
        .query = {{.parameter = "topic", .value = "temps"}},
        .auth = http::auth::BearerAuth{.token = x::uuid::create()},
        .headers = {{.name = "Sec-WebSocket-Protocol", .value = "v1"}},
        .max_message_size = 1024,
    };
}
}

/// @brief it should parse a server and apply the defaults.
TEST(Server, AppliesDefaults) {
    x::json::Parser parser(
        x::json::json{
            {"key", "22222222-2222-4222-8222-222222222222"},
            {"rack", 1},
            {"name", "Feed"},
            {"address", {{"host", "feed.example.com"}}},
        }
    );
    const auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    const auto &transport = std::get<tls::TLSTransport>(server.transport);
    ASSERT_TRUE(
        std::holds_alternative<tls::SystemRootsServerTrust>(transport.server_trust)
    );
    ASSERT_FALSE(server.address.port.has_value());
    ASSERT_EQ(server.path, "");
    ASSERT_TRUE(server.query.empty());
    ASSERT_TRUE(std::holds_alternative<http::auth::NoneAuth>(server.auth));
    ASSERT_TRUE(server.headers.empty());
    ASSERT_EQ(server.max_message_size, 16777216);
    ASSERT_FALSE(server.status.has_value());
}

/// @brief it should round trip a server through JSON.
TEST(Server, RoundTrips) {
    const auto s = feed_server();
    x::json::Parser parser(s.to_json());
    const auto parsed = Server::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), s.to_json());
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
    x::testutil::expect_proto_round_trip(feed_server());
}

/// @brief it should round trip a filter tree through protobuf.
TEST(Where, RoundTripsProto) {
    const auto where = (Where{.name = "Feed"} && Where{.rack = 1}) ||
                       !Where{.key = x::uuid::create()};
    x::testutil::expect_proto_round_trip(where);
}

/// @brief it should round trip a retrieve request with every option through protobuf.
TEST(RetrieveRequest, RoundTripsProto) {
    const auto key = x::uuid::create();
    const auto req = RetrieveRequest::from(
        Where{.key = key},
        {
            .search_term = "Feed",
            .after = Cursor{.key = key},
            .limit = 10,
            .include_status = true,
        }
    );
    x::testutil::expect_proto_round_trip(req);
}

/// @brief it should round trip a retrieve response with a status through protobuf.
TEST(RetrieveResponse, RoundTripsProto) {
    auto s = feed_server();
    Status status;
    status.key = "status";
    status.variant = "success";
    status.message = "Connected";
    status.details = StatusDetails{.rack = 1, .server = s.key, .connected = true};
    s.status = status;
    const RetrieveResponse res{.servers = {s}, .seq = 7};
    x::testutil::expect_proto_round_trip(res);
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
