// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/net/json.gen.h"
#include "x/cpp/net/proto.gen.h"
#include "x/cpp/net/types.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace x::net {
/// @brief it should parse an address with a host and a port.
TEST(Address, ParsesHostAndPort) {
    x::json::Parser parser(x::json::json{{"host", "10.0.0.1"}, {"port", 502}});
    const auto addr = Address::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(addr.host, "10.0.0.1");
    EXPECT_EQ(addr.port, 502);
    EXPECT_EQ(addr.to_json(), (x::json::json{{"host", "10.0.0.1"}, {"port", 502}}));
}

/// @brief it should leave an absent port empty and omit it from the JSON.
TEST(Address, ParsesMissingPort) {
    x::json::Parser parser(x::json::json{{"host", "localhost"}});
    const auto addr = Address::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_FALSE(addr.port.has_value());
    EXPECT_EQ(addr.to_json(), (x::json::json{{"host", "localhost"}}));
}

/// @brief it should refuse an address with no host.
TEST(Address, RefusesMissingHost) {
    x::json::Parser parser(x::json::json{{"port", 502}});
    Address::parse(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
}

/// @brief it should accept a hostname, an IPv4 address, and a scoped IPv6 address.
TEST(Address, AcceptsHostForms) {
    for (const std::string host: {"kafka.example.com", "10.0.0.1", "fe80::1%eth0"}) {
        SCOPED_TRACE(host);
        x::json::Parser parser(x::json::json{{"host", host}});
        Address::parse(parser);
        ASSERT_NIL(parser.error());
    }
}

/// @brief it should refuse a host with a scheme, a port, or brackets.
TEST(Address, RefusesMalformedHost) {
    for (const std::string host: {"http://plc", "plc:502", "[::1]", ""}) {
        SCOPED_TRACE(host);
        x::json::Parser parser(x::json::json{{"host", host}});
        Address::parse(parser);
        ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
    }
}

/// @brief it should parse an endpoint with a host and a port.
TEST(Endpoint, ParsesHostAndPort) {
    x::json::Parser parser(x::json::json{{"host", "fe80::1%eth0"}, {"port", 502}});
    const auto endpoint = Endpoint::parse(parser);
    ASSERT_NIL(parser.error());
    EXPECT_EQ(endpoint.host, "fe80::1%eth0");
    EXPECT_EQ(endpoint.port, 502);
    EXPECT_EQ(endpoint.to_json(), parser.get_json());
}

/// @brief it should refuse an endpoint with no port or a malformed host.
TEST(Endpoint, RefusesInvalid) {
    for (const auto &j: {
             x::json::json{{"host", "plc"}},
             x::json::json{{"host", "plc:502"}, {"port", 502}},
             x::json::json{{"host", "[::1]"}, {"port", 502}},
         }) {
        SCOPED_TRACE(j.dump());
        x::json::Parser parser(j);
        Endpoint::parse(parser);
        ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
    }
}

/// @brief it should decode the port of an endpoint from protobuf.
TEST(Endpoint, DecodesPortFromProto) {
    ::x::net::pb::Endpoint pb;
    pb.set_host("plc");
    pb.set_port(502);
    const auto endpoint = ASSERT_NIL_P(Endpoint::from_proto(pb));
    EXPECT_EQ(endpoint.port, 502);
}

/// @brief it should refuse a protobuf port that does not fit in 16 bits.
TEST(Endpoint, RefusesOutOfRangePortFromProto) {
    ::x::net::pb::Endpoint pb;
    pb.set_host("plc");
    pb.set_port(70000);
    ASSERT_OCCURRED_AS_P(Endpoint::from_proto(pb), x::errors::DECODE);
}

/// @brief it should accept an absent host and an IP literal host.
TEST(BindAddress, AcceptsAbsentOrIPHost) {
    for (const auto &j: {
             x::json::json::object(),
             x::json::json{{"host", "::"}},
             x::json::json{{"host", "10.0.0.1"}, {"port", 5000}},
         }) {
        SCOPED_TRACE(j.dump());
        x::json::Parser parser(j);
        const auto bind = BindAddress::parse(parser);
        ASSERT_NIL(parser.error());
        EXPECT_EQ(bind.to_json(), j);
    }
}

/// @brief it should refuse a bind host that is a hostname or has brackets.
TEST(BindAddress, RefusesHostname) {
    for (const std::string host: {"localhost", "[::1]", "10.0.0.256"}) {
        SCOPED_TRACE(host);
        x::json::Parser parser(x::json::json{{"host", host}});
        BindAddress::parse(parser);
        ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
    }
}
}
