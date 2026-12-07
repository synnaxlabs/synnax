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

#include "client/cpp/serial/json.gen.h"
#include "client/cpp/serial/port/actions.gen.h"
#include "client/cpp/serial/port/json.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::serial::port {
/// @brief it should round trip a port through JSON.
TEST(Port, RoundTrips) {
    Port p;
    p.key = x::uuid::create();
    p.rack = 1;
    p.name = "GPS receiver";
    p.path = "/dev/ttyUSB0";
    p.line.baud_rate = 115200;
    p.line.parity = PARITY_EVEN_;
    p.line.stop_bits = STOP_BITS_TWO;
    x::json::Parser parser(p.to_json());
    const auto parsed = Port::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(parsed.key, p.key);
    ASSERT_EQ(parsed.path, "/dev/ttyUSB0");
    ASSERT_EQ(parsed.line.baud_rate, 115200);
    ASSERT_EQ(parsed.line.data_bits, 8);
    ASSERT_EQ(parsed.line.parity, PARITY_EVEN_);
    ASSERT_EQ(parsed.line.stop_bits, STOP_BITS_TWO);
    ASSERT_EQ(parsed.line.flow_control, FLOW_CONTROL_NONE);
}

/// @brief it should parse the legacy properties with the line settings of a port.
TEST(Properties, ReuseTheLine) {
    x::json::Parser parser(x::json::json{{"port", "COM3"}, {"parity", PARITY_ODD_}});
    const auto props = synnax::serial::Properties::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(props.port, "COM3");
    ASSERT_EQ(props.parity, PARITY_ODD_);
    ASSERT_EQ(props.baud_rate, 9600);
}

/// @brief it should round trip a set action through JSON.
TEST(Action, RoundTripsSet) {
    const Action action = set(
        SetPayload{
            .path = {"line", "baud_rate"},
            .value = 115200,
        }
    );
    x::json::Parser parser(to_json(action));
    const auto parsed = parse_action(parser);
    ASSERT_NIL(parser.error());
    ASSERT_TRUE(std::holds_alternative<SetPayload>(parsed));
    ASSERT_EQ(to_json(parsed), to_json(action));
}
}
