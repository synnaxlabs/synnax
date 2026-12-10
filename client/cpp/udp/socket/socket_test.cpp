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
#include "client/cpp/udp/socket/proto.gen.h"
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

/// @returns a socket bound to a host and port, with a remote and a status.
Socket full_socket() {
    Socket s;
    s.key = x::uuid::create();
    s.rack = 1;
    s.name = "Telemetry downlink";
    s.local = x::net::BindAddress{.host = "0.0.0.0", .port = 5020};
    s.remote = x::net::Endpoint{.host = "10.0.0.5", .port = 6000};
    Status status;
    status.key = "status";
    status.variant = "success";
    status.message = "Bound";
    status.details = StatusDetails{.rack = 1, .socket = s.key};
    s.status = status;
    return s;
}

/// @brief it should round trip a socket with a host, port, remote, and status through
/// protobuf.
TEST(Socket, RoundTripsProto) {
    const auto s = full_socket();
    const auto pb = ASSERT_NIL_P(s.to_proto());
    const auto parsed = ASSERT_NIL_P(Socket::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), s.to_json());
}

/// @brief it should round trip a socket with no local host, port, remote, or status
/// through protobuf.
TEST(Socket, RoundTripsBareProto) {
    Socket s;
    s.key = x::uuid::create();
    s.rack = 1;
    s.name = "Listener";
    const auto pb = ASSERT_NIL_P(s.to_proto());
    const auto parsed = ASSERT_NIL_P(Socket::from_proto(pb));
    ASSERT_FALSE(parsed.local.host.has_value());
    ASSERT_FALSE(parsed.local.port.has_value());
    ASSERT_FALSE(parsed.remote.has_value());
    ASSERT_FALSE(parsed.status.has_value());
    ASSERT_EQ(parsed.to_json(), s.to_json());
}

/// @brief it should round trip a filter tree through protobuf.
TEST(Where, RoundTripsProto) {
    const auto where = (Where{.name = "Downlink"} && Where{.rack = 1}) ||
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
            .search_term = "Downlink",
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
    const RetrieveResponse res{.sockets = {full_socket()}, .seq = 7};
    const auto pb = ASSERT_NIL_P(res.to_proto());
    const auto parsed = ASSERT_NIL_P(RetrieveResponse::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), res.to_json());
}

/// @brief it should round trip status details through protobuf.
TEST(StatusDetails, RoundTripsProto) {
    const StatusDetails details{.rack = 1, .socket = x::uuid::create()};
    const auto pb = ASSERT_NIL_P(details.to_proto());
    const auto parsed = ASSERT_NIL_P(StatusDetails::from_proto(pb));
    ASSERT_EQ(parsed.rack, details.rack);
    ASSERT_EQ(parsed.socket, details.socket);
}
}
