// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <optional>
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
        {"ports", {{"model", MODEL_T_7}}},
    };
}
}

/// @brief it should parse the ports that the model names and apply the defaults.
TEST(Device, ParsesThePortsOfTheModel) {
    x::json::Parser parser(valid_device());
    const auto d = Device::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(d.model, MODEL_T_7);
    ASSERT_TRUE(std::holds_alternative<T7Ports>(d.ports));
    ASSERT_FALSE(std::get<T7Ports>(d.ports).mux80_attached);
    ASSERT_EQ(d.serial, 470010001);
    ASSERT_EQ(d.connection, CONNECTION_USB);
    ASSERT_EQ(d.identifier, "");
    ASSERT_FALSE(d.read_index.has_value());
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

/// @brief it should round trip a device through JSON.
TEST(Device, RoundTrips) {
    Device d;
    d.key = x::uuid::create();
    d.rack = 1;
    d.name = "T4-0002";
    d.serial = 440010002;
    d.connection = CONNECTION_ETHERNET;
    d.identifier = "lj";
    d.model = MODEL_T_4;
    T4Ports ports;
    ports.analog_input = {{"AIN11", 3}};
    ports.digital_output = {
        {"DIO4", channel::CommandStatePair{.command = 4, .state = 5}}
    };
    d.ports = ports;
    x::json::Parser parser(d.to_json());
    const auto parsed = Device::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.key, d.key);
    ASSERT_EQ(parsed.model, MODEL_T_4);
    ASSERT_TRUE(std::holds_alternative<T4Ports>(parsed.ports));
    const auto &got = std::get<T4Ports>(parsed.ports);
    ASSERT_EQ(got.analog_input.at("AIN11"), 3);
    ASSERT_EQ(got.digital_output.at("DIO4").command, 4);
    ASSERT_EQ(
        got.digital_output.at("DIO4").state,
        std::optional<synnax::channel::Key>{5}
    );
    ASSERT_EQ(parsed.connection, CONNECTION_ETHERNET);
    ASSERT_EQ(parsed.identifier, "lj");
}

/// @brief returns a T7 with a channel on each kind of port.
Device t7_with_ports() {
    T7Ports ports;
    ports.mux80_attached = true;
    ports.analog_input = {{"AIN48", 1}};
    ports.analog_output = {
        {"DAC0", channel::CommandStatePair{.command = 2, .state = 3}}
    };
    ports.digital_input = {{"DIO0", 4}};
    ports.digital_output = {{"DIO1", channel::CommandStatePair{.command = 5}}};
    return Device{
        .key = x::uuid::create(),
        .rack = 1,
        .name = "T7",
        .serial = 470010001,
        .connection = CONNECTION_USB,
        .model = MODEL_T_7,
        .ports = ports,
    };
}

/// @brief it should keep the port maps of a device through protobuf.
TEST(Device, RoundTripsThroughProto) {
    const auto dev = t7_with_ports();
    const auto pb = ASSERT_NIL_P(dev.to_proto());
    const auto got = ASSERT_NIL_P(Device::from_proto(pb));
    ASSERT_EQ(got.to_json(), dev.to_json());
}

/// @brief it should refuse a protobuf port that the model does not have.
TEST(Device, RefusesUnknownPortFromProto) {
    auto pb = ASSERT_NIL_P(t7_with_ports().to_proto());
    (*pb.mutable_ports()->mutable_t7()->mutable_digital_input())["DIO99"] = 4;
    ASSERT_OCCURRED_AS_P(Device::from_proto(pb), x::errors::VALIDATION);
}

/// @brief it should round trip a set action through JSON.
TEST(Action, RoundTripsSet) {
    const Action action = set(
        SetPayload{
            .path = {"ports", "mux80_attached"},
            .value = true,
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
    x::json::Parser parser(where.to_json());
    const auto parsed = Where::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.to_json(), where.to_json());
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
