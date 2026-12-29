// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/ni/device/json.gen.h"
#include "client/cpp/ni/device/proto.gen.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::ni::device {
/// @brief it should round trip a device through protobuf.
TEST(Device, RoundTripsProto) {
    Device dev{
        .key = x::uuid::create(),
        .rack = 65537,
        .name = "Module",
        .serial = "01A",
        .resource_name = "{GUID}",
        .model = "NI 9205",
        .chassis = x::uuid::create(),
        .identifier = "mod1",
    };
    dev.hardware = Hardware{
        .analog_inputs = {AnalogInputPort{
            .port = 1,
            .terminal_configs = {TERMINAL_CONFIG_RSE, TERMINAL_CONFIG_DIFF},
            .default_terminal_config = TERMINAL_CONFIG_DIFF,
            .types = {"ai_voltage"},
            .negative = 9,
        }},
        .analog_outputs = {AnalogOutputPort{
            .port = 0,
            .terminal_configs = {TERMINAL_CONFIG_RSE},
            .types = {"ao_voltage"},
        }},
        .counter_inputs = {CounterPort{.port = 0, .types = {"ci_frequency"}}},
        .counter_outputs = {CounterPort{.port = 1}},
        .digital_ports = {DigitalPort{.port = 0, .lines = 8, .input = true}},
        .terminals = {"PFI0"},
        .ai_min_rate = x::telem::Rate(1.0),
        .ai_max_single_channel_rate = x::telem::Rate(250000.0),
        .ai_max_multi_channel_rate = x::telem::Rate(250000.0),
        .ao_max_rate = x::telem::Rate(1000.0),
        .ai_voltage_ranges = {x::spatial::ClosedBounds{.lower = -10, .upper = 10}},
        .ai_current_ranges = {x::spatial::ClosedBounds{.lower = -0.02, .upper = 0.02}},
        .ao_voltage_ranges = {x::spatial::ClosedBounds{.lower = -10, .upper = 10}},
    };
    x::testutil::expect_proto_round_trip(dev);
}

/// @brief it should reject an unknown terminal configuration.
TEST(AnalogInputPort, RejectsUnknownTerminalConfigToProto) {
    const AnalogInputPort port{.port = 0, .default_terminal_config = "Bogus"};
    ASSERT_OCCURRED_AS_P(
        port.to_proto(),
        x::errors::Error("unrecognized TerminalConfig value: Bogus")
    );
}

/// @brief it should reject a line number that does not fit in a byte.
TEST(DigitalInputChannels, RejectsOutOfRangeLineFromProto) {
    ::service::ni_device::pb::DigitalInputChannels pb;
    (*pb.mutable_lines())[256] = 1;
    ASSERT_OCCURRED_AS_P(DigitalInputChannels::from_proto(pb), x::errors::DECODE);
}
}
