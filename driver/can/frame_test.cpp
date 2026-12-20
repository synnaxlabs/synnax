// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <span>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/bus/device.h"
#include "driver/can/frame.h"
#include "driver/can/testutil.h"
#include "driver/errors/errors.h"

namespace driver::can {
namespace {
/// @returns a binary message with the CAN identifier can.
synnax::icd::Message message(const synnax::icd::CANIdentifier &can) {
    synnax::icd::Message m;
    m.name = "cmd";
    m.payload = synnax::icd::BinaryPayload{.identifier = can};
    return m;
}

/// @returns an ICD named "valves".
synnax::icd::ICD valves() {
    synnax::icd::ICD ic;
    ic.name = "valves";
    return ic;
}

/// @returns a bus named "engine", with CAN FD when fd is true.
bus::Device<synnax::can::bus::Bus> device(const bool fd) {
    bus::Device<synnax::can::bus::Bus> dev;
    dev.name = "engine";
    if (fd) dev.props.fd = synnax::can::bus::FD{};
    return dev;
}

/// @returns the bytes that the header of a message with can gives for payload.
std::vector<std::uint8_t> header_bytes(
    const synnax::icd::CANIdentifier &can,
    const std::vector<std::uint8_t> &payload
) {
    const auto enc = ASSERT_NIL_P(header(valves(), message(can)));
    std::vector<std::uint8_t> out;
    EXPECT_NIL(enc(payload, out));
    return out;
}

/// @returns the first word of the frame in bytes.
std::uint32_t word(const std::vector<std::uint8_t> &bytes) {
    std::uint32_t w = 0;
    std::memcpy(&w, bytes.data(), sizeof(w));
    return w;
}
}

/// @brief it should parse a classic data frame.
TEST(Frame, ParsesClassicDataFrame) {
    const auto bytes = testutil::frame(0x123, {1, 2});
    const auto f = ASSERT_NIL_P(parse(bytes));
    ASSERT_EQ(f.id, 0x123U);
    ASSERT_FALSE(f.extended);
    ASSERT_FALSE(f.remote);
    ASSERT_FALSE(f.fd);
    ASSERT_EQ(
        std::vector(f.payload().begin(), f.payload().end()),
        (std::vector<std::uint8_t>{1, 2})
    );
}

/// @brief it should parse the 29-bit identifier of an extended frame.
TEST(Frame, ParsesExtendedFrame) {
    const auto bytes = testutil::frame(0x18FF50E5, {1}, true);
    const auto f = ASSERT_NIL_P(parse(bytes));
    ASSERT_EQ(f.id, 0x18FF50E5U);
    ASSERT_TRUE(f.extended);
}

/// @brief it should parse a remote frame with no payload.
TEST(Frame, ParsesRemoteFrame) {
    auto bytes = testutil::frame(0x123, {});
    bytes[LENGTH_OFFSET] = 2;
    const std::uint32_t w = 0x123 | REMOTE_FLAG;
    std::memcpy(bytes.data(), &w, sizeof(w));
    const auto f = ASSERT_NIL_P(parse(bytes));
    ASSERT_TRUE(f.remote);
    ASSERT_TRUE(f.payload().empty());
}

/// @brief it should parse the payload of a CAN FD frame.
TEST(Frame, ParsesFDFrame) {
    std::vector<std::uint8_t> bytes(FD_SIZE, 0);
    const std::uint32_t w = 0x10;
    std::memcpy(bytes.data(), &w, sizeof(w));
    bytes[LENGTH_OFFSET] = 12;
    bytes[FLAGS_OFFSET] = FD_FLAG | BITRATE_SWITCH_FLAG;
    bytes[DATA_OFFSET + 11] = 9;
    const auto f = ASSERT_NIL_P(parse(bytes));
    ASSERT_TRUE(f.fd);
    ASSERT_TRUE(f.bitrate_switched);
    ASSERT_EQ(f.payload().size(), 12U);
    ASSERT_EQ(f.data[11], 9);
}

/// @brief it should encode a frame in the bytes that parse reads back.
TEST(Frame, EncodesFrameThatParseReads) {
    Frame classic = testutil::data_frame(0x123, {1, 2});
    Frame extended = testutil::data_frame(0x18FF50E5, {3}, {}, true);
    Frame fd = testutil::data_frame(0x10, std::vector<std::uint8_t>(12, 4));
    fd.fd = true;
    fd.bitrate_switched = true;
    Frame remote = testutil::data_frame(0x7FF, {});
    remote.remote = true;
    for (const auto &f: {classic, extended, fd, remote}) {
        std::array<std::uint8_t, FD_SIZE> out{};
        const auto size = encode(f, out);
        ASSERT_EQ(size, f.fd ? FD_SIZE : CLASSIC_SIZE);
        const std::span<const std::uint8_t> bytes(out.data(), size);
        ASSERT_EQ(ASSERT_NIL_P(parse(bytes)), f);
    }
    std::array<std::uint8_t, FD_SIZE> out{};
    const auto size = encode(classic, out);
    const std::vector<std::uint8_t> bytes(out.begin(), out.begin() + size);
    ASSERT_EQ(bytes, testutil::frame(0x123, {1, 2}));
}

/// @brief it should refuse bytes that are not the size of a frame.
TEST(Frame, RefusesBytesOfOtherSize) {
    const std::vector<std::uint8_t> bytes(10, 0);
    ASSERT_OCCURRED_AS_P(parse(bytes), x::errors::VALIDATION);
}

/// @brief it should refuse a length that the frame cannot hold.
TEST(Frame, RefusesLengthOverSize) {
    auto bytes = testutil::frame(0x123, {});
    bytes[LENGTH_OFFSET] = 9;
    ASSERT_OCCURRED_AS_P(parse(bytes), x::errors::VALIDATION);
}

/// @brief it should refuse a message with no CAN identifier, and name the message and
/// its ICD.
TEST(Frame, RefusesHeaderOfMessageWithNoCANIdentifier) {
    synnax::icd::Message m;
    m.name = "cmd";
    m.payload = synnax::icd::BinaryPayload{};
    const auto err = header(valves(), m).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "message cmd of ICD valves has no CAN identifier, so a CAN task cannot match "
        "or send its frames"
    );
    m.payload = synnax::icd::TextPayload{};
    ASSERT_OCCURRED_AS_P(header(valves(), m), driver::errors::CONFIGURATION_ERROR);
}

/// @brief it should give the filter of the CAN identifier of a message.
TEST(Frame, FiltersMessageByItsCANIdentifier) {
    const synnax::icd::CANIdentifier can{.id = 0x18FF0000, .extended = true};
    const auto s = ASSERT_NIL_P(selector(valves(), message(can)));
    ASSERT_EQ(s, (Selector{.filter = filter(can), .transport = Transport::FRAME}));
}

/// @brief it should refuse the filter of a message with no CAN identifier, with the
/// text that header gives, since an empty filter would take every frame.
TEST(Frame, RefusesFilterOfMessageWithNoCANIdentifier) {
    synnax::icd::Message m;
    m.name = "cmd";
    m.payload = synnax::icd::BinaryPayload{};
    const auto [s, err] = selector(valves(), m);
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), header(valves(), m).second.data());
    ASSERT_EQ(s, Selector{});
}

/// @brief it should refuse a CAN FD message on a bus with no CAN FD, and name the
/// message, its ICD, and the bus.
TEST(Frame, RefusesFDMessageOnDeviceWithNoFD) {
    const auto err = check_fd(device(false), valves(), message({.id = 1, .fd = true}));
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "message cmd of ICD valves is a CAN FD frame, but CAN bus engine has no CAN FD"
    );
}

/// @brief it should pass a CAN FD message on a device with CAN FD, and a classic
/// message or a message with no CAN identifier on any device.
TEST(Frame, PassesMessagesThatTheDeviceCarries) {
    ASSERT_NIL(check_fd(device(true), valves(), message({.id = 1, .fd = true})));
    ASSERT_NIL(check_fd(device(false), valves(), message({.id = 1})));
    ASSERT_NIL(check_fd(device(false), valves(), synnax::icd::Message{}));
}

/// @brief it should encode a classic frame with the identifier and the payload.
TEST(Frame, EncodesClassicFrame) {
    const auto out = header_bytes({.id = 0x123}, {1, 2});
    ASSERT_EQ(out, testutil::frame(0x123, {1, 2}));
}

/// @brief it should mark the identifier of an extended frame.
TEST(Frame, EncodesExtendedFrame) {
    const auto out = header_bytes({.id = 0x18FF50E5, .extended = true}, {1});
    ASSERT_EQ(word(out), 0x18FF50E5U | EXTENDED_FLAG);
}

/// @brief it should keep only the bits of the identifier that its width holds.
TEST(Frame, MasksIdentifierToItsWidth) {
    ASSERT_EQ(word(header_bytes({.id = 0xFFFF}, {1})), STANDARD_MASK);
}

/// @brief it should pad the payload of a CAN FD frame to the next length it can hold.
TEST(Frame, EncodesFDFrameWithPaddedLength) {
    const std::vector<std::uint8_t> payload(9, 7);
    const auto out = header_bytes(
        {.id = 0x10, .fd = true, .bitrate_switched = true},
        payload
    );
    ASSERT_EQ(out.size(), FD_SIZE);
    ASSERT_EQ(out[LENGTH_OFFSET], 12);
    ASSERT_EQ(out[FLAGS_OFFSET], FD_FLAG | BITRATE_SWITCH_FLAG);
    ASSERT_EQ(out[DATA_OFFSET + 8], 7);
    ASSERT_EQ(out[DATA_OFFSET + 9], 0);
}

/// @brief it should switch the bitrate only for a CAN FD frame.
TEST(Frame, IgnoresBitrateSwitchOfClassicFrame) {
    const auto out = header_bytes({.id = 0x10, .bitrate_switched = true}, {1});
    ASSERT_EQ(out.size(), CLASSIC_SIZE);
    ASSERT_EQ(out[FLAGS_OFFSET], 0);
}

/// @brief it should append each frame after the bytes that out holds.
TEST(Frame, AppendsToOut) {
    const auto enc = ASSERT_NIL_P(header(valves(), message({.id = 1})));
    std::vector<std::uint8_t> out{9};
    ASSERT_NIL(enc(std::vector<std::uint8_t>{1}, out));
    ASSERT_EQ(out.size(), 1 + CLASSIC_SIZE);
    ASSERT_EQ(out[0], 9);
}

/// @brief it should refuse a payload larger than a classic frame holds.
TEST(Frame, RefusesPayloadOverClassicSize) {
    const auto enc = ASSERT_NIL_P(header(valves(), message({.id = 1})));
    std::vector<std::uint8_t> out;
    const auto err = enc(std::vector<std::uint8_t>(9, 0), out);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    ASSERT_EQ(
        err.data(),
        "a payload of 9 bytes does not fit in a classic CAN frame, which holds at most 8"
    );
    ASSERT_TRUE(out.empty());
}

/// @brief it should refuse a payload larger than a CAN FD frame holds.
TEST(Frame, RefusesPayloadOverFDSize) {
    const auto enc = ASSERT_NIL_P(header(valves(), message({.id = 1, .fd = true})));
    std::vector<std::uint8_t> out;
    ASSERT_OCCURRED_AS(
        enc(std::vector<std::uint8_t>(65, 0), out),
        x::errors::VALIDATION
    );
}

/// @brief it should match the exact identifier of a data frame with no mask.
TEST(Frame, FiltersExactStandardIdentifier) {
    ASSERT_EQ(
        filter({.id = 0x123}),
        (Filter{.id = 0x123, .mask = STANDARD_MASK | EXTENDED_FLAG | REMOTE_FLAG})
    );
}

/// @brief it should match the bits of the mask of an extended identifier.
TEST(Frame, FiltersMaskedExtendedIdentifier) {
    ASSERT_EQ(
        filter({.id = 0x18FF50E5, .extended = true, .mask = 0x00FFFF00}),
        (Filter{
            .id = 0x18FF50E5 | EXTENDED_FLAG,
            .mask = 0x00FFFF00 | EXTENDED_FLAG | REMOTE_FLAG,
        })
    );
}

/// @brief it should select the data frames of its identifier, and no remote frame or
/// frame of another identifier.
TEST(Frame, MatchesDataFramesOfIdentifier) {
    const auto f = filter({.id = 0x123});
    ASSERT_TRUE(f.matches(testutil::data_frame(0x123, {1})));
    ASSERT_FALSE(f.matches(testutil::data_frame(0x124, {1})));
    ASSERT_FALSE(f.matches(testutil::data_frame(0x123, {1}, {}, true)));
    auto remote = testutil::data_frame(0x123, {});
    remote.remote = true;
    ASSERT_FALSE(f.matches(remote));
}

/// @brief it should compare only the bits of its mask.
TEST(Frame, MatchesBitsOfMask) {
    const auto f = filter({.id = 0x18FF5000, .extended = true, .mask = 0x00FFFF00});
    ASSERT_TRUE(f.matches(testutil::data_frame(0x00FF50E5, {}, {}, true)));
    ASSERT_FALSE(f.matches(testutil::data_frame(0x18FF51E5, {}, {}, true)));
}

/// @brief it should match a J1939 message at any priority, and a fast packet only at
/// the priority of its identifier.
TEST(Frame, IgnoresPriorityOfJ1939Message) {
    synnax::icd::CANIdentifier can{
        .id = 0x18FECA21,
        .extended = true,
        .transport = synnax::icd::J1939Transport{},
    };
    const auto low = testutil::data_frame(0x1CFECA21, {}, {}, true);
    const auto other = testutil::data_frame(0x1CFECA22, {}, {}, true);
    ASSERT_EQ(selector(can).transport, Transport::J1939);
    ASSERT_TRUE(filter(can).matches(low));
    ASSERT_TRUE(filter(can).matches(0x00FECA21U));
    ASSERT_FALSE(filter(can).matches(other));
    ASSERT_FALSE(filter(can).matches(0x00FECA22U));
    can.transport = synnax::icd::FastPacketTransport{};
    ASSERT_EQ(selector(can).transport, Transport::FAST_PACKET);
    ASSERT_FALSE(filter(can).matches(low));
    ASSERT_TRUE(filter(can).matches(0x18FECA21U));
}

/// @brief it should refuse to put a message that can take several frames in one frame.
TEST(Frame, RefusesHeaderOfMessageOfSeveralFrames) {
    for (const synnax::icd::Transport &transport: {
             synnax::icd::Transport{synnax::icd::J1939Transport{}},
             synnax::icd::Transport{synnax::icd::FastPacketTransport{}},
         }) {
        const auto m = message(
            {.id = 0x18FECA21, .extended = true, .transport = transport}
        );
        const auto [encode, err] = header(valves(), m);
        ASSERT_EQ(encode, nullptr);
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        ASSERT_EQ(
            err.data(),
            "message " + m.name + " of ICD " + valves().name +
                " can take several frames, but a CAN write task sends only messages of "
                "one frame"
        );
    }
}

/// @brief it should give a request a frame of its kind that holds exactly its data.
TEST(Frame, GivesRequestFrameOfItsKind) {
    const auto classic = testutil::request(0x7DF, {2, 1, 12}, x::telem::Rate(1));
    ASSERT_EQ(
        ASSERT_NIL_P(request_frame(device(false), classic)),
        testutil::data_frame(0x7DF, {2, 1, 12})
    );
    auto fd = testutil::request(0x18DB33F1, testutil::bytes(64), x::telem::Rate(1));
    fd.extended = true;
    fd.fd = true;
    fd.bitrate_switched = true;
    auto expected = testutil::data_frame(0x18DB33F1, testutil::bytes(64), {}, true);
    expected.fd = true;
    expected.bitrate_switched = true;
    ASSERT_EQ(ASSERT_NIL_P(request_frame(device(true), fd)), expected);
}

/// @brief it should refuse a request of data that no frame of its kind holds, and a CAN
/// FD request on a bus with no CAN FD.
TEST(Frame, RefusesRequestThatNoFrameHolds) {
    const auto refusal =
        [](const bool bus_fd, const bool request_fd, const std::size_t n) {
            auto r = testutil::request(0x7DF, testutil::bytes(n), x::telem::Rate(1));
            r.fd = request_fd;
            const auto [_, err] = request_frame(device(bus_fd), r);
            EXPECT_TRUE(err.matches(driver::errors::CONFIGURATION_ERROR));
            return err.data();
        };
    const std::string prefix = "the request with CAN ID 0x7DF ";
    ASSERT_EQ(
        refusal(true, false, 9),
        prefix + "has 9 bytes of data, which no classic CAN frame holds"
    );
    ASSERT_EQ(
        refusal(true, true, 9),
        prefix + "has 9 bytes of data, which no CAN FD frame holds"
    );
    ASSERT_EQ(
        refusal(true, true, 65),
        prefix + "has 65 bytes of data, which no CAN FD frame holds"
    );
    ASSERT_EQ(
        refusal(false, true, 8),
        prefix + "is a CAN FD frame, but CAN bus engine has no CAN FD"
    );
}

/// @brief it should select every frame with an empty mask.
TEST(Frame, MatchesEveryFrameWithEmptyMask) {
    auto remote = testutil::data_frame(0x123, {});
    remote.remote = true;
    ASSERT_TRUE(Filter{}.matches(remote));
    ASSERT_TRUE(Filter{}.matches(testutil::data_frame(0x1, {}, {}, true)));
}
}
