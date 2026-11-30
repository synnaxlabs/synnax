// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/ethercat/master/json.gen.h"
#include "client/cpp/ethercat/master/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::ethercat::master {
namespace {
x::json::json valid_master() {
    return x::json::json{
        {"key", "22222222-2222-4222-8222-222222222222"},
        {"rack", 1},
        {"name", "EtherCAT eth0"},
        {"interface", "eth0"},
    };
}
}

/// @brief it should parse a master with an empty bus by default.
TEST(Master, Parses) {
    x::json::Parser parser(valid_master());
    const auto parsed = Master::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.interface, "eth0");
    ASSERT_TRUE(parsed.slaves.empty());
    ASSERT_EQ(parsed.network_name, "");
    ASSERT_FALSE(parsed.status.has_value());
}

/// @brief it should reject a master without an interface.
TEST(Master, RequiresInterface) {
    auto j = valid_master();
    j.erase("interface");
    x::json::Parser parser(j);
    Master::parse(parser);
    ASSERT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "interface");
}

/// @brief it should round trip a master and its bus order through JSON.
TEST(Master, RoundTrips) {
    Master m;
    m.key = x::uuid::create();
    m.rack = 1;
    m.name = "EtherCAT eth1";
    m.interface = "eth1";
    m.network_name = "Ethernet 2";
    m.slaves = {x::uuid::create(), x::uuid::create()};
    x::json::Parser parser(m.to_json());
    const auto parsed = Master::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.key, m.key);
    ASSERT_EQ(parsed.slaves, m.slaves);
    ASSERT_EQ(parsed.network_name, "Ethernet 2");
}

/// @brief it should round trip a where tree through JSON.
TEST(Where, RoundTrips) {
    const auto key = x::uuid::create();
    Where where{.key = key, .interface = "eth0"};
    x::json::Parser parser(where.to_json());
    const auto parsed = Where::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), where.to_json());
}

/// @brief it should round trip a retrieve request through JSON.
TEST(RetrieveRequest, RoundTrips) {
    const auto req = RetrieveRequest::from(
        Where{.name = "Bus"},
        RetrieveOptions{.search_term = "bus", .limit = 5, .include_status = true}
    );
    x::json::Parser parser(req.to_json());
    const auto parsed = RetrieveRequest::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), req.to_json());
    ASSERT_EQ(parsed.limit, 5U);
    ASSERT_TRUE(parsed.include_status);
}

/// @brief it should round trip a master, its bus order, and its status through
/// protobuf.
TEST(Master, RoundTripsThroughProto) {
    Master m;
    m.key = x::uuid::create();
    m.rack = 1;
    m.name = "Bus";
    m.interface = "eth0";
    m.slaves = {x::uuid::create(), x::uuid::create()};
    m.status = Status{
        .key = "status",
        .variant = ::synnax::status::VARIANT_WARNING,
        .message = "Status unknown",
        .details = StatusDetails{.rack = 1, .master = m.key},
    };
    const auto pb = ASSERT_NIL_P(m.to_proto());
    const auto parsed = ASSERT_NIL_P(Master::from_proto(pb));
    ASSERT_EQ(parsed.key, m.key);
    ASSERT_EQ(parsed.slaves, m.slaves);
    ASSERT_TRUE(parsed.status.has_value());
    const auto status = parsed.status.value_or(Status{});
    ASSERT_EQ(status.message, "Status unknown");
    ASSERT_EQ(status.details.master, m.key);
}

/// @brief it should round trip a where tree with and, or, and not children through
/// protobuf.
TEST(Where, RoundTripsThroughProto) {
    Where where;
    where.and_ = std::vector{Where{.interface = "eth0"}};
    where.or_ = std::vector{Where{.name = "Bus"}};
    where.not_ = Where{.interface = "eth1"};
    const auto pb = ASSERT_NIL_P(where.to_proto());
    const auto parsed = ASSERT_NIL_P(Where::from_proto(pb));
    ASSERT_EQ(parsed.to_json(), where.to_json());
}
}
