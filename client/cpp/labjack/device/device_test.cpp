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

#include "client/cpp/labjack/device/actions.gen.h"
#include "client/cpp/labjack/device/json.gen.h"
#include "client/cpp/labjack/device/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::labjack::device {
namespace {
x::json::json valid_device() {
    return x::json::json{
        {"key", "22222222-2222-4222-8222-222222222222"},
        {"rack", 1},
        {"name", "T7-0001"},
        {"serial", 470010001},
        {"connection", CONNECTION_USB},
        {"model", MODEL_T_7},
    };
}
}

/// @brief it should parse a device and apply the defaults.
TEST(Device, ParsesWithDefaults) {
    x::json::Parser parser(valid_device());
    const auto d = Device::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(d.model, MODEL_T_7);
    ASSERT_EQ(d.serial, 470010001);
    ASSERT_EQ(d.connection, CONNECTION_USB);
    ASSERT_EQ(d.identifier, "");
    ASSERT_FALSE(d.status.has_value());
}

/// @brief it should reject a device without a serial number.
TEST(Device, RequiresSerial) {
    auto j = valid_device();
    j.erase("serial");
    x::json::Parser parser(j);
    Device::parse(parser);
    ASSERT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "serial");
}

/// @brief it should round trip a device through JSON and protobuf.
TEST(Device, RoundTrips) {
    Device d;
    d.key = x::uuid::create();
    d.rack = 1;
    d.name = "T4-0002";
    d.serial = 440010002;
    d.connection = CONNECTION_ETHERNET;
    d.identifier = "lj";
    d.model = MODEL_T_4;
    const auto parsed = x::testutil::expect_json_round_trip(d);
    ASSERT_EQ(parsed.key, d.key);
    ASSERT_EQ(parsed.model, MODEL_T_4);
    ASSERT_EQ(parsed.connection, CONNECTION_ETHERNET);
    ASSERT_EQ(parsed.identifier, "lj");
    x::testutil::expect_proto_round_trip(d);
}

/// @brief it should round trip a set action through JSON.
TEST(Action, RoundTripsSet) {
    const Action action = set(
        SetPayload{
            .path = {"identifier"},
            .value = "lj2",
        }
    );
    x::json::Parser parser(to_json(action));
    const auto parsed = parse_action(parser);
    ASSERT_NIL(parser.error());
    ASSERT_TRUE(std::holds_alternative<SetPayload>(parsed));
    ASSERT_EQ(to_json(parsed), to_json(action));
}

/// @brief it should round trip a where through JSON.
TEST(Where, RoundTrips) {
    const Where where = Where{.name = "T7 bench"} && !Where{.serial = 470010001};
    const auto parsed = x::testutil::expect_json_round_trip(where);
    ASSERT_EQ(parsed.and_.value().size(), 2);
}

/// @brief it should join two wheres with or.
TEST(Where, JoinsWithOr) {
    const Where where = Where{.model = MODEL_T_4} || Where{.model = MODEL_T_8};
    ASSERT_TRUE(where.or_.has_value());
    ASSERT_EQ(where.or_.value().size(), 2);
    ASSERT_FALSE(where.and_.has_value());
}
}
