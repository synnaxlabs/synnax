// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <cstddef>
#include <cstdint>
#include <vector>

#include "gtest/gtest.h"

#include "driver/can/error_frame.h"
#include "driver/can/frame.h"
#include "driver/can/gs_usb/protocol.h"
#include "driver/can/gs_usb/testutil.h"
#include "driver/can/port.h"
#include "driver/can/testutil.h"

namespace driver::can::gs_usb {
namespace {
using testutil::Bytes;
using testutil::received;
using testutil::words;

/// @returns the transfer in bytes, which is whole.
Transfer parsed(const Bytes &bytes) {
    const auto t = parse_transfer(bytes);
    EXPECT_TRUE(t.has_value());
    return t.value_or(Transfer{});
}

/// @returns the transfer of an error frame with the classes of word.
Bytes error_transfer(const std::uint32_t word, const Bytes &data) {
    return received(word | ERROR_FLAG, data);
}
}

/// @brief it should count the channels from the number of the last one.
TEST(ProtocolTest, ParsesNumberOfChannels) {
    std::array<std::uint8_t, CONFIG_SIZE> bytes{};
    EXPECT_EQ(parse_channels(bytes), 1U);
    bytes[3] = 1;
    EXPECT_EQ(parse_channels(bytes), 2U);
    bytes[3] = 0xFF;
    EXPECT_EQ(parse_channels(bytes), 256U);
}

/// @brief it should read the limits of a classic channel, and use them for both phases.
TEST(ProtocolTest, ParsesLimits) {
    auto bytes = words({0x13, 48'000'000, 1, 16, 2, 8, 4, 3, 1024, 5});
    bytes.resize(FD_LIMITS_SIZE);
    const auto limits = parse_limits(std::span(bytes).first<FD_LIMITS_SIZE>());
    EXPECT_TRUE(limits.has(FEATURE_LISTEN_ONLY));
    EXPECT_TRUE(limits.has(FEATURE_TIMESTAMPS));
    EXPECT_FALSE(limits.has(FEATURE_FD));
    for (const auto &phase: {limits.nominal, limits.data}) {
        EXPECT_EQ(phase.clock, 48'000'000U);
        EXPECT_EQ(phase.before_min, 1U);
        EXPECT_EQ(phase.before_max, 16U);
        EXPECT_EQ(phase.after_min, 2U);
        EXPECT_EQ(phase.after_max, 8U);
        EXPECT_EQ(phase.jump_max, 4U);
        EXPECT_EQ(phase.prescaler_min, 3U);
        EXPECT_EQ(phase.prescaler_max, 1024U);
        EXPECT_EQ(phase.prescaler_step, 5U);
    }
}

/// @brief it should read the limits of each phase of a CAN FD channel.
TEST(ProtocolTest, ParsesLimitsOfBothPhases) {
    const auto bytes = words(
        {0x500, 80'000'000, 2, 256, 2, 128, 127, 1, 512, 1, 1, 32, 1, 16, 15, 1, 32, 1}
    );
    const auto limits = parse_limits(std::span(bytes).first<FD_LIMITS_SIZE>());
    EXPECT_TRUE(limits.has(FEATURE_FD));
    EXPECT_EQ(limits.nominal.before_max, 256U);
    EXPECT_EQ(limits.nominal.jump_max, 127U);
    EXPECT_EQ(limits.data.clock, 80'000'000U);
    EXPECT_EQ(limits.data.before_max, 32U);
    EXPECT_EQ(limits.data.jump_max, 15U);
    EXPECT_EQ(limits.data.prescaler_max, 32U);
}

/// @brief it should split the quanta before the sample point over the two segments that
/// the adapter adds up.
TEST(ProtocolTest, EncodesTiming) {
    EXPECT_EQ(
        encode_timing({.prescaler = 6, .before = 13, .after = 2, .jump = 1}),
        (Bytes{6, 0, 0, 0, 7, 0, 0, 0, 2, 0, 0, 0, 1, 0, 0, 0, 6, 0, 0, 0})
    );
    EXPECT_EQ(
        encode_timing({.prescaler = 300, .before = 1, .after = 1, .jump = 1}),
        (Bytes{0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 0x2C, 1, 0, 0})
    );
}

/// @brief it should encode the start and the stop of a channel.
TEST(ProtocolTest, EncodesMode) {
    EXPECT_EQ(encode_start(FEATURE_FD | 1), (Bytes{1, 0, 0, 0, 1, 1, 0, 0}));
    EXPECT_EQ(encode_reset(), Bytes(8, 0));
}

/// @brief it should read each state of a controller with its counters, and tell one
/// that is stopped.
TEST(ProtocolTest, ParsesState) {
    const auto state = [](const std::uint32_t number) {
        const auto bytes = words({number, 135, 248});
        return parse_state(std::span(bytes).first<STATE_SIZE>());
    };
    EXPECT_EQ(state(0).error, ErrorState::ACTIVE);
    EXPECT_EQ(state(1).error, ErrorState::WARNING);
    EXPECT_EQ(state(2).error, ErrorState::PASSIVE);
    EXPECT_EQ(state(3).error, ErrorState::BUS_OFF);
    EXPECT_EQ(state(4).error, std::nullopt);
    EXPECT_EQ(state(5).error, std::nullopt);
    EXPECT_EQ(state(2).counters, (ErrorCounters{.tx = 248, .rx = 135}));
}

/// @brief it should read a received frame with a 29-bit identifier and no time.
TEST(ProtocolTest, ParsesReceivedFrame) {
    const auto t = parsed({0xFF, 0xFF, 0xFF, 0xFF, 0x00, 0xF1, 0xFE, 0x98, 3, 1,
                           0,    0,    7,    8,    9,    0,    0,    0,    0, 0});
    EXPECT_EQ(t.channel, 1);
    EXPECT_EQ(t.echo, std::nullopt);
    EXPECT_EQ(t.at, std::nullopt);
    EXPECT_FALSE(t.overrun);
    EXPECT_FALSE(t.error.has_value());
    EXPECT_EQ(t.frame, can::testutil::data_frame(0x18FEF100, {7, 8, 9}, {}, true));
}

/// @brief it should read the time after the room for the longest payload.
TEST(ProtocolTest, ParsesTimeOfFrame) {
    auto bytes = received(0x123, {1, 2, 3, 4, 5, 6, 7, 8});
    bytes.insert(bytes.end(), {0x78, 0x56, 0x34, 0xF2});
    const auto t = parsed(bytes);
    EXPECT_EQ(t.at, 0xF2345678U);
    EXPECT_EQ(t.frame.length, 8);
    EXPECT_EQ(t.frame.data[7], 8);
}

/// @brief it should read a remote frame with no payload, and a classic frame whose
/// length code is over 8 as 8 bytes.
TEST(ProtocolTest, ParsesUnusualClassicFrames) {
    auto remote = received(0x123 | REMOTE_FLAG, {});
    remote[8] = 4;
    const auto r = parsed(remote).frame;
    EXPECT_TRUE(r.remote);
    EXPECT_EQ(r.length, 0);
    auto longer = received(0x123, {1, 2, 3, 4, 5, 6, 7, 8});
    longer[8] = 15;
    EXPECT_EQ(parsed(longer).frame.length, 8);
}

/// @brief it should read each length that only a CAN FD frame has.
TEST(ProtocolTest, ParsesFDFrame) {
    const auto payload = can::testutil::bytes(MAX_FD_LENGTH);
    const std::vector<std::size_t> lengths{12, 16, 20, 24, 32, 48, 64};
    for (std::size_t i = 0; i < lengths.size(); i++) {
        auto bytes = words({0xFFFFFFFF, 0x200});
        const auto code = static_cast<std::uint8_t>(9 + i);
        bytes.insert(bytes.end(), {code, 0, 2 | 4, 0});
        bytes.insert(bytes.end(), payload.begin(), payload.end());
        const auto f = parsed(bytes).frame;
        EXPECT_TRUE(f.fd);
        EXPECT_TRUE(f.bitrate_switched);
        ASSERT_EQ(f.length, lengths[i]);
        EXPECT_TRUE(
            std::ranges::equal(f.payload(), std::span(payload).first(f.length))
        );
        bytes.insert(bytes.end(), {1, 0, 0, 0});
        bytes[10] = 2;
        const auto timed = parsed(bytes);
        EXPECT_EQ(timed.at, 1U);
        EXPECT_FALSE(timed.frame.bitrate_switched);
    }
}

/// @brief it should read the echo of a frame with or without its payload.
TEST(ProtocolTest, ParsesEcho) {
    auto bytes = received(0x123, {1, 2});
    std::fill_n(bytes.begin(), 4, 0);
    bytes[0] = 9;
    EXPECT_EQ(parsed(bytes).echo, 9U);
    bytes.resize(12);
    EXPECT_EQ(parsed(bytes).echo, 9U);
}

/// @brief it should give nothing for a transfer that is too short for its header or its
/// payload.
TEST(ProtocolTest, RefusesShortTransfers) {
    const auto whole = received(0x123, {1, 2, 3, 4, 5, 6, 7, 8});
    for (const std::size_t size: {0U, 1U, 11U, 12U, 19U})
        EXPECT_FALSE(parse_transfer(std::span(whole).first(size)).has_value()) << size;
    EXPECT_TRUE(parse_transfer(whole).has_value());
    auto fd = whole;
    fd[8] = 9;
    fd[10] = 2;
    EXPECT_FALSE(parse_transfer(fd).has_value());
}

/// @brief it should tell that the adapter lost frames.
TEST(ProtocolTest, ParsesOverrun) {
    EXPECT_TRUE(parsed(received(0x123, {1}, 0, 1)).overrun);
}

/// @brief it should read the states and the counters of an error frame.
TEST(ProtocolTest, ParsesErrorFrame) {
    const auto passive = parsed(
        error_transfer(CONTROLLER_CLASS | COUNTERS_CLASS, {0, 0x20, 0, 0, 0, 0, 128, 3})
    );
    EXPECT_EQ(
        passive.error,
        (ErrorFrame{
            .state = ErrorState::PASSIVE,
            .errors = ErrorCounters{.tx = 128, .rx = 3},
        })
    );
    const auto off = parsed(error_transfer(BUS_OFF_CLASS, Bytes(8, 0)));
    EXPECT_EQ(off.error, (ErrorFrame{.state = ErrorState::BUS_OFF}));
    const auto ack = parsed(error_transfer(ACK_CLASS, Bytes(8, 0)));
    EXPECT_EQ(ack.error, (ErrorFrame{.bus_error = true}));
}

/// @brief it should read a controller event with no state as error active, as the
/// firmware through 2.0 reports it, and leave the state of an overrun alone.
TEST(ProtocolTest, ReadsEmptyControllerEventAsActive) {
    const auto active = parsed(error_transfer(CONTROLLER_CLASS, Bytes(8, 0)));
    EXPECT_EQ(active.error, (ErrorFrame{.state = ErrorState::ACTIVE}));
    const auto lost = parsed(
        error_transfer(CONTROLLER_CLASS, {0, 1, 0, 0, 0, 0, 0, 0})
    );
    EXPECT_EQ(lost.error, (ErrorFrame{.overrun = true}));
}

/// @brief it should encode a classic frame with room for 8 bytes.
TEST(ProtocolTest, EncodesClassicFrame) {
    Bytes out{1, 2, 3};
    encode_transfer(
        can::testutil::data_frame(0x18FEF100, {7, 8, 9}, {}, true),
        1,
        0x2A,
        out
    );
    EXPECT_EQ(out, (Bytes{0x2A, 0, 0, 0, 0x00, 0xF1, 0xFE, 0x98, 3, 1,
                          0,    0, 7, 8, 9,    0,    0,    0,    0, 0}));
}

/// @brief it should encode a CAN FD frame with room for 64 bytes and the code of its
/// length.
TEST(ProtocolTest, EncodesFDFrame) {
    Bytes out;
    auto frame = can::testutil::data_frame(0x200, can::testutil::bytes(MAX_FD_LENGTH));
    frame.fd = true;
    encode_transfer(frame, 0, 1, out);
    ASSERT_EQ(out.size(), 76U);
    EXPECT_EQ(out[8], 15);
    EXPECT_EQ(out[10], 2);
    EXPECT_TRUE(std::ranges::equal(std::span(out).subspan(12), frame.payload()));
    frame.bitrate_switched = true;
    for (const auto &[length, code]: std::vector<std::pair<std::uint8_t, int>>{
             {8, 8},
             {12, 9},
             {48, 14},
         }) {
        frame.length = length;
        encode_transfer(frame, 0, 1, out);
        EXPECT_EQ(out[8], code);
        EXPECT_EQ(out[10], 6);
    }
}
}
