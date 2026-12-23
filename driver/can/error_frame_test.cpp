// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <cstdint>
#include <cstring>
#include <optional>

#include "gtest/gtest.h"

#include "driver/can/error_frame.h"
#include "driver/can/frame.h"
#include "driver/can/port.h"

namespace driver::can {
namespace {
/// @returns what a SocketCAN error frame reports with the bits of classes, the
/// controller event, and the error counters tx and rx.
ErrorFrame parsed(
    const std::uint32_t classes,
    const std::uint8_t event = 0,
    const std::uint8_t tx = 0,
    const std::uint8_t rx = 0
) {
    std::array<std::uint8_t, CLASSIC_SIZE> bytes{};
    const std::uint32_t word = ERROR_FLAG | classes;
    std::memcpy(bytes.data(), &word, sizeof(word));
    bytes[LENGTH_OFFSET] = 8;
    bytes[DATA_OFFSET + 1] = event;
    bytes[DATA_OFFSET + 6] = tx;
    bytes[DATA_OFFSET + 7] = rx;
    return parse_error(bytes);
}
}

/// @brief it should read the state that a controller event names, for the errors that
/// the controller sends and receives.
TEST(ErrorFrame, ReadsStateOfControllerEvent) {
    EXPECT_EQ(parsed(CONTROLLER_CLASS, 0x04).state, ErrorState::WARNING);
    EXPECT_EQ(parsed(CONTROLLER_CLASS, 0x08).state, ErrorState::WARNING);
    EXPECT_EQ(parsed(CONTROLLER_CLASS, 0x10).state, ErrorState::PASSIVE);
    EXPECT_EQ(parsed(CONTROLLER_CLASS, 0x20).state, ErrorState::PASSIVE);
    EXPECT_EQ(parsed(CONTROLLER_CLASS, 0x40).state, ErrorState::ACTIVE);
}

/// @brief it should read the worse state when an event names two.
TEST(ErrorFrame, ReadsWorseStateOfEvent) {
    EXPECT_EQ(parsed(CONTROLLER_CLASS, 0x04 | 0x20).state, ErrorState::PASSIVE);
}

/// @brief it should read a controller that leaves the bus, and one that comes back.
TEST(ErrorFrame, ReadsBusOffAndRestart) {
    EXPECT_EQ(parsed(BUS_OFF_CLASS).state, ErrorState::BUS_OFF);
    EXPECT_EQ(
        parsed(BUS_OFF_CLASS | CONTROLLER_CLASS, 0x20).state,
        ErrorState::BUS_OFF
    );
    EXPECT_EQ(parsed(RESTARTED_CLASS).state, ErrorState::ACTIVE);
}

/// @brief it should read an overrun as lost frames, with no new state and no error on
/// the bus.
TEST(ErrorFrame, ReadsOverrun) {
    EXPECT_EQ(parsed(CONTROLLER_CLASS, 0x01), (ErrorFrame{.overrun = true}));
}

/// @brief it should count a protocol error, a bus error, and a missing acknowledge as
/// errors on the bus, and a lost arbitration as none.
TEST(ErrorFrame, ReadsErrorsOnBus) {
    for (const auto c: {PROTOCOL_CLASS, BUS_ERROR_CLASS, ACK_CLASS})
        EXPECT_EQ(parsed(c), (ErrorFrame{.bus_error = true}));
    EXPECT_EQ(parsed(0x00000002U), ErrorFrame{});
}

/// @brief it should read the error counters only from a frame that says it has them.
TEST(ErrorFrame, ReadsCountersOfFrameWithCounters) {
    EXPECT_EQ(
        parsed(COUNTERS_CLASS, 0, 136, 7).errors,
        (ErrorCounters{.tx = 136, .rx = 7})
    );
    EXPECT_EQ(parsed(CONTROLLER_CLASS, 0x40, 136, 7).errors, std::nullopt);
}
}
