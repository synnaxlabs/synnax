// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/icd/types.gen.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/frame.h"
#include "driver/can/joiner.h"
#include "driver/can/port.h"
#include "driver/can/testutil.h"

namespace driver::can {
namespace {
using testutil::ALL;
using testutil::bytes;

/// @brief FAULTS is a PDU2 group, and FAULTS_ID its identifier from source 0x21.
constexpr std::uint32_t FAULTS = 0xFECA;
constexpr std::uint32_t FAULTS_ID = 0x00FECA21;
/// @brief MEMORY is a PDU1 group.
constexpr std::uint32_t MEMORY = 0xD700;
/// @brief POSITION is the identifier of an NMEA 2000 fast packet group.
constexpr std::uint32_t POSITION = 0x0DF80521;

/// @returns the selector of the J1939 messages of the group pgn from every source, to
/// every destination.
Selector group(const std::uint32_t pgn) {
    return selector(
        synnax::icd::CANIdentifier{
            .id = pgn << 8,
            .extended = true,
            .mask = (pgn >> 8 & 0xFFU) < 240 ? 0x03FF0000U : 0x03FFFF00U,
            .transport = synnax::icd::J1939Transport{},
        }
    );
}

/// @returns the selector of the fast packets with the group of id, from every source.
Selector packets(const std::uint32_t id) {
    return selector(
        synnax::icd::CANIdentifier{
            .id = id,
            .extended = true,
            .mask = 0x03FFFF00,
            .transport = synnax::icd::FastPacketTransport{},
        }
    );
}

/// @brief appends more to frames.
void append(std::vector<Frame> &frames, const std::vector<Frame> &more) {
    frames.insert(frames.end(), more.begin(), more.end());
}

/// @returns frames one from a, then one from b, until both end.
std::vector<Frame>
interleave(const std::vector<Frame> &a, const std::vector<Frame> &b) {
    std::vector<Frame> out;
    for (std::size_t i = 0; i < std::max(a.size(), b.size()); i++) {
        if (i < a.size()) out.push_back(a[i]);
        if (i < b.size()) out.push_back(b[i]);
    }
    return out;
}

/// @returns the answer of receiver to sender that asks for count frames of the group
/// pgn from number on.
Frame clear_to_send(
    const std::uint8_t receiver,
    const std::uint8_t sender,
    const std::uint8_t count,
    const std::uint8_t number,
    const std::uint32_t pgn
) {
    return testutil::control(receiver, sender, {17, count, number, 0xFF, 0xFF}, pgn);
}

/// @returns the frame from source to destination that ends a connection in the group
/// pgn before its message is whole.
Frame abort(
    const std::uint8_t source,
    const std::uint8_t destination,
    const std::uint32_t pgn
) {
    return testutil::control(source, destination, {255, 3, 0xFF, 0xFF, 0xFF}, pgn);
}

/// @brief JoinerTest joins the messages of FAULTS, MEMORY, and POSITION, at a time that
/// the spec moves.
class JoinerTest : public ::testing::Test {
protected:
    Joiner joiner;
    std::chrono::steady_clock::time_point now;

    void SetUp() override {
        this->joiner.select({group(FAULTS), group(MEMORY), packets(POSITION)});
    }

    std::vector<Ended> join(const std::vector<Frame> &frames) {
        return this->joiner.join(frames, this->now);
    }

    void advance(const x::telem::TimeSpan span) { this->now += span.chrono(); }
};

/// @brief checks that e is the message of id with data.
void expect_joined(
    const Ended &e,
    const std::uint32_t id,
    const std::vector<std::uint8_t> &data
) {
    ASSERT_FALSE(e.lost());
    EXPECT_EQ(e.message.id, id);
    EXPECT_EQ(*e.message.data, data);
}
}

/// @brief it should join the largest broadcast into one message with the identifier of
/// its group, the priority 0, and the time of its last frame.
TEST_F(JoinerTest, JoinsLargestBroadcast) {
    const auto data = bytes(MAX_J1939_LENGTH);
    auto frames = testutil::transfer(0x21, ALL, FAULTS, data);
    ASSERT_EQ(frames.size(), 256U);
    for (std::size_t i = 0; i < frames.size(); i++)
        frames[i].time = x::telem::Timestamp(static_cast<std::int64_t>(i));
    const auto ended = this->join(frames);
    ASSERT_EQ(ended.size(), 1U);
    expect_joined(ended[0], FAULTS_ID, data);
    EXPECT_EQ(ended[0].transport, Transport::J1939);
    EXPECT_EQ(ended[0].message.time, x::telem::Timestamp(255));
    EXPECT_EQ(ended[0].at, 255U);
    EXPECT_EQ(this->joiner.size(), 0U);
}

/// @brief it should join the largest fast packet into one message with its identifier
/// and the time of its last frame.
TEST_F(JoinerTest, JoinsLargestFastPacket) {
    const auto data = bytes(MAX_FAST_PACKET_LENGTH);
    auto frames = testutil::fast_packet(POSITION, 5, data);
    ASSERT_EQ(frames.size(), 32U);
    frames.back().time = x::telem::Timestamp(9);
    const auto ended = this->join(frames);
    ASSERT_EQ(ended.size(), 1U);
    expect_joined(ended[0], POSITION, data);
    EXPECT_EQ(ended[0].transport, Transport::FAST_PACKET);
    EXPECT_EQ(ended[0].message.time, x::telem::Timestamp(9));
}

/// @brief it should join a fast packet that fits its first frame.
TEST_F(JoinerTest, JoinsFastPacketOfOneFrame) {
    const auto ended = this->join(testutil::fast_packet(POSITION, 0, bytes(6)));
    ASSERT_EQ(ended.size(), 1U);
    expect_joined(ended[0], POSITION, bytes(6));
}

/// @brief it should join a connection between two other nodes, and ignore the frames of
/// the receiver. The identifier of a PDU1 group holds the destination.
TEST_F(JoinerTest, JoinsConnectionBetweenOtherNodes) {
    const auto data = bytes(20);
    const auto sent = testutil::transfer(0x21, 0x40, MEMORY, data);
    const auto ended = this->join(
        {sent[0],
         clear_to_send(0x40, 0x21, 2, 1, MEMORY),
         sent[1],
         sent[2],
         clear_to_send(0x40, 0x21, 1, 3, MEMORY),
         sent[3],
         testutil::control(0x40, 0x21, {19, 20, 0, 3, 0xFF}, MEMORY)}
    );
    ASSERT_EQ(ended.size(), 1U);
    expect_joined(ended[0], 0x00D74021, data);
    EXPECT_EQ(ended[0].at, 5U);
}

/// @brief it should join the messages of two senders whose frames alternate, and of two
/// fast packets of one sender with two sequence numbers.
TEST_F(JoinerTest, JoinsInterleavedTransfers) {
    const auto a = bytes(30);
    const std::vector<std::uint8_t> b(30, 0xB0);
    auto ended = this->join(interleave(
        testutil::transfer(0x21, ALL, FAULTS, a),
        testutil::transfer(0x22, ALL, FAULTS, b)
    ));
    ASSERT_EQ(ended.size(), 2U);
    expect_joined(ended[0], FAULTS_ID, a);
    expect_joined(ended[1], FAULTS_ID + 1, b);
    ended = this->join(interleave(
        testutil::fast_packet(POSITION, 1, a),
        testutil::fast_packet(POSITION, 2, b)
    ));
    ASSERT_EQ(ended.size(), 2U);
    expect_joined(ended[0], POSITION, a);
    expect_joined(ended[1], POSITION, b);
}

/// @brief it should join a broadcast and a connection from one sender whose frames
/// alternate.
TEST_F(JoinerTest, JoinsBroadcastAndConnectionOfOneSender) {
    const auto a = bytes(30);
    const std::vector<std::uint8_t> b(30, 0xB0);
    const auto ended = this->join(interleave(
        testutil::transfer(0x21, ALL, FAULTS, a),
        testutil::transfer(0x21, 0x40, MEMORY, b)
    ));
    ASSERT_EQ(ended.size(), 2U);
    expect_joined(ended[0], FAULTS_ID, a);
    expect_joined(ended[1], 0x00D74021, b);
}

/// @brief it should lose a broadcast and a fast packet once when a frame is lost, and
/// join the next ones.
TEST_F(JoinerTest, LosesMessageWithLostFrame) {
    for (const auto &frames: {
             testutil::transfer(0x21, ALL, FAULTS, bytes(40)),
             testutil::fast_packet(POSITION, 3, bytes(40)),
         }) {
        auto gap = frames;
        gap.erase(gap.begin() + 2);
        auto ended = this->join(gap);
        ASSERT_EQ(ended.size(), 1U);
        EXPECT_TRUE(ended[0].lost());
        EXPECT_EQ(ended[0].at, 2U);
        EXPECT_EQ(this->joiner.size(), 0U);
        ended = this->join(frames);
        ASSERT_EQ(ended.size(), 1U);
        EXPECT_FALSE(ended[0].lost());
    }
}

/// @brief it should ignore the second copy of a frame, which a controller can receive
/// after a bus error.
TEST_F(JoinerTest, IgnoresRepeatedFrame) {
    const auto data = bytes(40);
    for (const auto &frames: {
             testutil::transfer(0x21, ALL, FAULTS, data),
             testutil::transfer(0x21, 0x40, FAULTS, data),
             testutil::fast_packet(POSITION, 3, data),
         }) {
        std::vector<Frame> twice;
        for (const auto &f: frames)
            twice.insert(twice.end(), 2, f);
        const auto ended = this->join(twice);
        ASSERT_EQ(ended.size(), 1U);
        ASSERT_FALSE(ended[0].lost());
        EXPECT_EQ(*ended[0].message.data, data);
        EXPECT_EQ(this->joiner.size(), 0U);
    }
}

/// @brief it should place each frame of a connection by its number, when the receiver
/// asks for a lost frame again.
TEST_F(JoinerTest, PlacesFramesThatReceiverAsksForAgain) {
    const auto data = bytes(28);
    const auto sent = testutil::transfer(0x21, 0x40, FAULTS, data);
    const auto ended = this->join(
        {sent[0],
         clear_to_send(0x40, 0x21, 4, 1, FAULTS),
         sent[1],
         sent[3],
         sent[4],
         clear_to_send(0x40, 0x21, 3, 2, FAULTS),
         sent[2],
         sent[3],
         sent[4]}
    );
    ASSERT_EQ(ended.size(), 1U);
    expect_joined(ended[0], FAULTS_ID, data);
    EXPECT_EQ(ended[0].at, 6U);
}

/// @brief it should lose a connection that the receiver confirms while a frame is
/// missing, as when the host dropped it.
TEST_F(JoinerTest, LosesConnectionThatEndsWithMissingFrame) {
    auto frames = testutil::transfer(0x21, 0x40, FAULTS, bytes(20));
    frames.erase(frames.begin() + 2);
    frames.push_back(testutil::control(0x40, 0x21, {19, 20, 0, 3, 0xFF}, FAULTS));
    const auto ended = this->join(frames);
    ASSERT_EQ(ended.size(), 1U);
    EXPECT_TRUE(ended[0].lost());
    EXPECT_EQ(ended[0].message.id, FAULTS_ID);
}

/// @brief it should lose a connection that its sender or its receiver aborts, and keep
/// it when the abort names another group.
TEST_F(JoinerTest, LosesAbortedConnection) {
    const auto sent = testutil::transfer(0x21, 0x40, FAULTS, bytes(20));
    for (const auto &end: {abort(0x21, 0x40, FAULTS), abort(0x40, 0x21, FAULTS)}) {
        const auto ended = this->join({sent[0], sent[1], end, sent[2], sent[3]});
        ASSERT_EQ(ended.size(), 1U);
        EXPECT_TRUE(ended[0].lost());
        EXPECT_EQ(ended[0].at, 2U);
        EXPECT_EQ(this->joiner.size(), 0U);
    }
    const auto ended = this->join(
        {sent[0], sent[1], abort(0x40, 0x21, MEMORY), sent[2], sent[3]}
    );
    ASSERT_EQ(ended.size(), 1U);
    EXPECT_FALSE(ended[0].lost());
}

/// @brief it should lose an open transfer when its sender starts another, and join the
/// new one.
TEST_F(JoinerTest, ReplacesOpenTransfer) {
    const std::vector<std::uint8_t> next(30, 0xB0);
    for (const auto &[first, second]: {
             std::pair{
                 testutil::transfer(0x21, ALL, FAULTS, bytes(40)),
                 testutil::transfer(0x21, ALL, FAULTS, next),
             },
             std::pair{
                 testutil::fast_packet(POSITION, 3, bytes(40)),
                 testutil::fast_packet(POSITION, 3, next),
             },
         }) {
        std::vector<Frame> frames(first.begin(), first.begin() + 3);
        append(frames, second);
        const auto ended = this->join(frames);
        ASSERT_EQ(ended.size(), 2U);
        EXPECT_TRUE(ended[0].lost());
        EXPECT_EQ(ended[0].at, 3U);
        ASSERT_FALSE(ended[1].lost());
        EXPECT_EQ(*ended[1].message.data, next);
    }
}

/// @brief it should lose no message when a sender repeats a request to send that no one
/// answered.
TEST_F(JoinerTest, TakesRepeatedRequestToSend) {
    const auto data = bytes(20);
    auto frames = testutil::transfer(0x21, 0x40, FAULTS, data);
    frames.insert(frames.begin(), frames[0]);
    const auto ended = this->join(frames);
    ASSERT_EQ(ended.size(), 1U);
    expect_joined(ended[0], FAULTS_ID, data);
}

/// @brief it should ignore the data frames of a transfer whose start it did not read,
/// as when the Driver starts in the middle.
TEST_F(JoinerTest, IgnoresTransferWithNoStart) {
    for (auto frames: {
             testutil::transfer(0x21, ALL, FAULTS, bytes(40)),
             testutil::transfer(0x21, 0x40, FAULTS, bytes(40)),
             testutil::fast_packet(POSITION, 3, bytes(40)),
         }) {
        frames.erase(frames.begin());
        EXPECT_TRUE(this->join(frames).empty());
        EXPECT_EQ(this->joiner.size(), 0U);
    }
}

/// @brief it should lose a broadcast and a fast packet that wait 750 ms for a frame.
TEST_F(JoinerTest, TimesOutBroadcastAndFastPacket) {
    for (const auto &frames: {
             testutil::transfer(0x21, ALL, FAULTS, bytes(20)),
             testutil::fast_packet(POSITION, 3, bytes(20)),
         }) {
        EXPECT_TRUE(this->join({frames[0]}).empty());
        this->advance(749 * x::telem::MILLISECOND);
        EXPECT_TRUE(this->join({frames[1]}).empty());
        this->advance(749 * x::telem::MILLISECOND);
        EXPECT_TRUE(this->join({}).empty());
        this->advance(x::telem::MILLISECOND);
        const auto ended = this->join({});
        ASSERT_EQ(ended.size(), 1U);
        EXPECT_TRUE(ended[0].lost());
        EXPECT_EQ(this->joiner.size(), 0U);
    }
}

/// @brief it should lose a connection that waits 1250 ms for a frame. A frame of the
/// receiver, such as one that holds the sender, starts the wait again.
TEST_F(JoinerTest, TimesOutConnection) {
    const auto sent = testutil::transfer(0x21, 0x40, FAULTS, bytes(20));
    EXPECT_TRUE(this->join({sent[0]}).empty());
    this->advance(1249 * x::telem::MILLISECOND);
    EXPECT_TRUE(this->join({clear_to_send(0x40, 0x21, 0, 0xFF, FAULTS)}).empty());
    this->advance(1249 * x::telem::MILLISECOND);
    EXPECT_TRUE(this->join({}).empty());
    this->advance(x::telem::MILLISECOND);
    const auto ended = this->join({});
    ASSERT_EQ(ended.size(), 1U);
    EXPECT_TRUE(ended[0].lost());
}

/// @brief it should keep a late transfer while a batch is full, since the port may hold
/// its next frame.
TEST_F(JoinerTest, KeepsLateTransferWhileBatchIsFull) {
    const auto data = bytes(20);
    const auto sent = testutil::transfer(0x21, ALL, FAULTS, data);
    EXPECT_TRUE(this->join({sent[0], sent[1]}).empty());
    this->advance(2 * x::telem::SECOND);
    const std::vector other(BATCH_SIZE, testutil::data_frame(0x123, {1}));
    EXPECT_TRUE(this->join(other).empty());
    const auto ended = this->join({sent[2], sent[3]});
    ASSERT_EQ(ended.size(), 1U);
    expect_joined(ended[0], FAULTS_ID, data);
}

/// @brief it should ignore a start whose size no transfer can have, whose frame count
/// does not match its size, or whose action does not fit its destination.
TEST_F(JoinerTest, IgnoresMalformedStart) {
    auto short_start = testutil::fast_packet(POSITION, 0, bytes(20))[0];
    short_start.length = 5;
    auto short_control = testutil::transfer(0x21, ALL, FAULTS, bytes(20))[0];
    short_control.length = 7;
    const std::vector<Frame> starts{
        testutil::control(0x21, ALL, {32, 8, 0, 2, 0xFF}, FAULTS),
        testutil::control(0x21, ALL, {32, 0xFA, 0x06, 0xFF, 0xFF}, FAULTS),
        testutil::control(0x21, ALL, {32, 20, 0, 2, 0xFF}, FAULTS),
        testutil::control(0x21, 0x40, {16, 20, 0, 4, 0xFF}, FAULTS),
        testutil::control(0x21, ALL, {16, 20, 0, 3, 0xFF}, FAULTS),
        testutil::control(0x21, 0x40, {32, 20, 0, 3, 0xFF}, FAULTS),
        short_control,
        testutil::data_frame(POSITION, {0, 0, 1, 2, 3, 4, 5, 6}, {}, true),
        testutil::data_frame(POSITION, {0, 224, 1, 2, 3, 4, 5, 6}, {}, true),
        testutil::data_frame(POSITION, {0}, {}, true),
        testutil::data_frame(POSITION, {}, {}, true),
        short_start,
    };
    for (std::size_t i = 0; i < starts.size(); i++) {
        EXPECT_TRUE(this->join({starts[i]}).empty()) << i;
        EXPECT_EQ(this->joiner.size(), 0U) << i;
    }
}

/// @brief it should lose a transfer with a frame number outside its message.
TEST_F(JoinerTest, LosesTransferWithBadFrameNumber) {
    for (const std::uint8_t number: {0, 4}) {
        auto frames = testutil::transfer(0x21, 0x40, FAULTS, bytes(20));
        frames[2].data[0] = number;
        const auto ended = this->join(frames);
        ASSERT_EQ(ended.size(), 1U);
        EXPECT_TRUE(ended[0].lost());
        EXPECT_EQ(ended[0].at, 2U);
    }
}

/// @brief it should take a last frame that holds only the bytes that are left, and
/// lose a broadcast with a frame that holds fewer.
TEST_F(JoinerTest, TakesLastFrameWithNoPadding) {
    const auto data = bytes(16);
    auto frames = testutil::transfer(0x21, ALL, FAULTS, data);
    frames.back().length = 3;
    auto ended = this->join(frames);
    ASSERT_EQ(ended.size(), 1U);
    expect_joined(ended[0], FAULTS_ID, data);
    frames.back().length = 2;
    ended = this->join(frames);
    ASSERT_EQ(ended.size(), 1U);
    EXPECT_TRUE(ended[0].lost());
}

/// @brief it should open no transfer of a message that no selector selects: another
/// group, or another source than the one that the mask keeps.
TEST_F(JoinerTest, OpensOnlySelectedMessages) {
    this->joiner.select({selector(
        synnax::icd::CANIdentifier{
            .id = 0x18000000 | FAULTS_ID,
            .extended = true,
            .transport = synnax::icd::J1939Transport{},
        }
    )});
    EXPECT_TRUE(this->join(testutil::transfer(0x21, ALL, MEMORY, bytes(20))).empty());
    EXPECT_TRUE(this->join(testutil::transfer(0x22, ALL, FAULTS, bytes(20))).empty());
    EXPECT_TRUE(this->join(testutil::fast_packet(POSITION, 0, bytes(20))).empty());
    EXPECT_EQ(this->joiner.size(), 0U);
    EXPECT_EQ(this->join(testutil::transfer(0x21, ALL, FAULTS, bytes(20))).size(), 1U);
}

/// @brief it should join no standard, remote, or CAN FD frame.
TEST_F(JoinerTest, IgnoresFramesOfOtherKinds) {
    const auto with = [](const auto &change) {
        auto frames = testutil::transfer(0x21, ALL, FAULTS, bytes(20));
        for (auto &f: frames)
            change(f);
        return frames;
    };
    EXPECT_TRUE(this->join(with([](Frame &f) { f.extended = false; })).empty());
    EXPECT_TRUE(this->join(with([](Frame &f) { f.remote = true; })).empty());
    EXPECT_TRUE(this->join(with([](Frame &f) { f.fd = true; })).empty());
    EXPECT_EQ(this->joiner.size(), 0U);
}

/// @brief it should lose the transfer that waits longest when it opens one more than
/// its limit, and join the new one and the ones that still get frames.
TEST_F(JoinerTest, LosesLongestWaitingTransferAtLimit) {
    const auto data = bytes(20);
    const auto kept = testutil::transfer(0x20, 0x40, FAULTS, data);
    EXPECT_TRUE(this->join({kept[0]}).empty());
    const auto start = [&data](const std::size_t i) {
        const auto source = static_cast<std::uint8_t>(0x21 + i / 250);
        return testutil::transfer(
            source,
            static_cast<std::uint8_t>(i % 250),
            FAULTS,
            data
        );
    };
    for (std::size_t i = 0; i < MAX_TRANSFERS - 1; i++)
        EXPECT_TRUE(this->join({start(i)[0]}).empty());
    EXPECT_TRUE(this->join({kept[1]}).empty());
    EXPECT_EQ(this->joiner.size(), MAX_TRANSFERS);
    const auto next = start(MAX_TRANSFERS);
    auto ended = this->join({next[0]});
    ASSERT_EQ(ended.size(), 1U);
    EXPECT_TRUE(ended[0].lost());
    EXPECT_EQ(this->joiner.size(), MAX_TRANSFERS);
    EXPECT_TRUE(this->join({start(0)[1]}).empty());
    ended = this->join({next[1], next[2], next[3], kept[2], kept[3]});
    ASSERT_EQ(ended.size(), 2U);
    EXPECT_FALSE(ended[0].lost());
    expect_joined(ended[1], FAULTS_ID - 1, data);
}

/// @brief it should hold at most its limit of transfers on a bus full of starts that no
/// data follows, half of them malformed, and still join a broadcast between them.
TEST_F(JoinerTest, HoldsLimitOnBusFullOfStarts) {
    const auto data = bytes(70);
    std::size_t joined = 0;
    std::size_t most = 0;
    std::size_t start = 0;
    for (const auto &frame: testutil::transfer(0xFE, ALL, FAULTS, data)) {
        std::vector<Frame> frames;
        for (std::size_t i = 0; i < BATCH_SIZE - 1; i++, start++) {
            const std::uint8_t count = i % 2 == 0 ? 255 : 254;
            frames.push_back(
                testutil::control(
                    static_cast<std::uint8_t>(start / 250),
                    static_cast<std::uint8_t>(start % 250),
                    {16, 0xF9, 6, count, 0},
                    FAULTS
                )
            );
        }
        frames.push_back(frame);
        for (const auto &e: this->join(frames))
            if (!e.lost()) joined++;
        most = std::max(most, this->joiner.size());
    }
    EXPECT_EQ(joined, 1U);
    EXPECT_EQ(most, MAX_TRANSFERS);
}

/// @brief it should drop its open transfers with no loss when it clears, and when no
/// selector needs a join.
TEST_F(JoinerTest, DropsOpenTransfers) {
    const auto sent = testutil::transfer(0x21, ALL, FAULTS, bytes(20));
    EXPECT_TRUE(this->join({sent[0], sent[1]}).empty());
    this->joiner.clear();
    EXPECT_TRUE(this->join({sent[2], sent[3]}).empty());
    EXPECT_TRUE(this->join({sent[0], sent[1]}).empty());
    EXPECT_FALSE(this->joiner.idle());
    this->joiner.select({selector(synnax::icd::CANIdentifier{.id = 0x123})});
    EXPECT_TRUE(this->joiner.idle());
    EXPECT_EQ(this->joiner.size(), 0U);
}

/// @brief it should give a port the filter of each selector once, and the filters of
/// the J1939 transport protocol only for a J1939 selector.
TEST(PortFilters, AddsProtocolOfJ1939) {
    const auto frame = selector(synnax::icd::CANIdentifier{.id = 0x123});
    const auto packet = packets(POSITION);
    EXPECT_EQ(port_filters({}), std::vector<Filter>{});
    EXPECT_EQ(
        port_filters({frame, packet, frame}),
        (std::vector{frame.filter, packet.filter})
    );
    const auto filters = port_filters({frame, group(FAULTS), group(MEMORY)});
    ASSERT_EQ(filters.size(), 5U);
    EXPECT_EQ(filters[0], frame.filter);
    const auto sent = testutil::transfer(0x21, 0x40, FAULTS, bytes(20));
    for (const auto &f: {sent[0], sent[1], clear_to_send(0x40, 0x21, 1, 1, FAULTS)})
        EXPECT_TRUE(filters[3].matches(f) || filters[4].matches(f));
    for (const auto id: {0x18EA0021U, 0x18ED0021U, 0x19EC0021U}) {
        const auto f = testutil::data_frame(id, {}, {}, true);
        EXPECT_FALSE(filters[3].matches(f) || filters[4].matches(f));
    }
}
}
