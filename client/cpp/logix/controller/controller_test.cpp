// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/logix/controller/json.gen.h"
#include "client/cpp/logix/controller/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::logix::controller {
namespace {
x::json::json valid_controller() {
    return x::json::json{
        {"key", "22222222-2222-4222-8222-222222222222"},
        {"rack", 1},
        {"name", "PLC"},
        {"address", {{"host", "plc"}}},
    };
}
}

/// @brief it should round trip a where with and, or, and not children through JSON.
TEST(Where, RoundTrips) {
    const auto where = (Where{.name = "PLC"} && Where{.rack = 1}) ||
                       !Where{.name = "spare"};
    x::json::Parser parser(where.to_json());
    const auto parsed = Where::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), where.to_json());
    const auto &ors = parsed.or_.value();
    ASSERT_EQ(ors.size(), 2U);
    ASSERT_EQ(ors.at(0).and_.value().size(), 2U);
    ASSERT_TRUE(ors.at(1).not_.has_value());
}

/// @brief it should round trip a retrieve request through JSON.
TEST(RetrieveRequest, RoundTrips) {
    const auto req = RetrieveRequest::from(
        Where{.name = "PLC"},
        RetrieveOptions{.search_term = "PL", .limit = 5, .include_status = true}
    );
    x::json::Parser parser(req.to_json());
    const auto parsed = RetrieveRequest::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), req.to_json());
    ASSERT_EQ(parsed.limit, 5U);
    ASSERT_TRUE(parsed.include_status);
}

/// @brief it should parse a controller and apply the defaults.
TEST(Controller, AppliesDefaults) {
    x::json::Parser parser(valid_controller());
    const auto controller = Controller::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(controller.address.host, "plc");
    ASSERT_FALSE(controller.address.port.has_value());
    ASSERT_EQ(controller.path, "1,0");
    ASSERT_TRUE(controller.reads.empty());
    ASSERT_TRUE(controller.writes.empty());
    ASSERT_FALSE(controller.status.has_value());
}

/// @brief it should round trip a controller with bindings through JSON.
TEST(Controller, RoundTrips) {
    x::json::Parser parser(valid_controller());
    auto controller = Controller::parse(parser);
    ASSERT_NIL(parser.error());
    controller.path = "1,3";
    controller.reads.push_back(Read{.key = "4", .tag = "Speed", .channel = 4});
    controller.writes.push_back(Write{.key = "5", .tag = "Start", .channel = 5});
    x::json::Parser round(controller.to_json());
    const auto parsed = Controller::parse(round);
    ASSERT_NIL(round.error());
    ASSERT_EQ(parsed.to_json(), controller.to_json());
    ASSERT_EQ(parsed.path, "1,3");
    ASSERT_EQ(parsed.reads.at(0).tag, "Speed");
    ASSERT_EQ(parsed.reads.at(0).channel, 4);
    ASSERT_EQ(parsed.writes.at(0).tag, "Start");
    ASSERT_EQ(parsed.writes.at(0).channel, 5);
}

/// @brief it should reject two writes that bind the same channel.
TEST(Controller, RejectsDuplicateWriteChannel) {
    x::json::Parser parser(valid_controller());
    auto controller = Controller::parse(parser);
    ASSERT_NIL(parser.error());
    controller.writes = {
        Write{.key = "5", .tag = "Start", .channel = 5},
        Write{.key = "6", .tag = "Stop", .channel = 5},
    };
    x::json::Parser round(controller.to_json());
    Controller::parse(round);
    ASSERT_EQ(round.errors->size(), 1);
    ASSERT_EQ(round.errors->at(0)["path"], "writes.1.channel");
    ASSERT_EQ(round.errors->at(0)["message"], "must be unique");
}

/// @brief it should reject a path that is not pairs of numbers.
TEST(Controller, RejectsInvalidPath) {
    auto j = valid_controller();
    j["path"] = "1";
    x::json::Parser parser(j);
    Controller::parse(parser);
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "path");
}

/// @brief it should round trip a controller with bindings through protobuf.
TEST(Controller, RoundTripsProto) {
    x::json::Parser parser(valid_controller());
    auto controller = Controller::parse(parser);
    ASSERT_NIL(parser.error());
    controller.address.port = 44819;
    controller.reads = {Read{.key = "2", .tag = "Program:Main.Speed", .channel = 2}};
    controller.writes = {Write{.key = "6", .tag = "Valves[2].Open", .channel = 6}};
    x::testutil::expect_proto_round_trip(controller);
}

/// @brief it should round trip a filter tree through protobuf.
TEST(Where, RoundTripsProto) {
    const auto where = (Where{.name = "PLC"} && Where{.rack = 1}) ||
                       !Where{.key = x::uuid::create()};
    x::testutil::expect_proto_round_trip(where);
}

/// @brief it should round trip a retrieve request with every option through protobuf.
TEST(RetrieveRequest, RoundTripsProto) {
    const auto key = x::uuid::create();
    const auto req = RetrieveRequest::from(
        Where{.key = key},
        {
            .search_term = "PLC",
            .order = Order{.field = ORDER_FIELD_NAME, .descending = true},
            .after = Cursor{.key = key, .name = "PLC"},
            .limit = 10,
            .include_status = true,
        }
    );
    x::testutil::expect_proto_round_trip(req);
}

/// @brief it should round trip a retrieve response with a status through protobuf.
TEST(RetrieveResponse, RoundTripsProto) {
    x::json::Parser parser(valid_controller());
    auto controller = Controller::parse(parser);
    ASSERT_NIL(parser.error());
    Status status;
    status.key = "status";
    status.variant = "success";
    status.message = "Connected";
    status.details = StatusDetails{
        .rack = 1,
        .controller = controller.key,
        .connected = true
    };
    controller.status = status;
    const RetrieveResponse res{.controllers = {controller}};
    x::testutil::expect_proto_round_trip(res);
}
}
