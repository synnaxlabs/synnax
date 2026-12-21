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
#include <memory>
#include <optional>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/device.h"
#include "driver/bus/poller.h"
#include "driver/bus/receiver.h"
#include "driver/can/frame.h"
#include "driver/can/requester.h"
#include "driver/can/session.h"
#include "driver/can/testutil.h"
#include "driver/common/common.h"
#include "driver/errors/errors.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @brief REQUEST_ID and REPLY_ID are the identifiers of an OBD-II request and its
/// reply.
constexpr std::uint32_t REQUEST_ID = 0x7DF;
constexpr std::uint32_t REPLY_ID = 0x7E8;

const x::telem::Rate HZ = x::telem::Rate(1);

/// @brief adds to ic a message with the CAN identifier can, of one unsigned byte field
/// for each of values, with the value as its default.
/// @returns the message.
synnax::icd::Message &
add(synnax::icd::ICD &ic,
    const synnax::icd::CANIdentifier &can,
    const std::vector<std::uint8_t> &values = {}) {
    synnax::icd::BinaryPayload p{.identifier = can};
    for (std::size_t i = 0; i < values.size(); i++) {
        synnax::icd::UnsignedBinaryField f;
        f.key = x::uuid::create();
        f.name = "byte " + std::to_string(i);
        f.start_bit = static_cast<std::uint16_t>(i * 8);
        f.default_ = x::payload::Unsigned(values[i]);
        p.fields.emplace_back(f);
    }
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "message " + std::to_string(ic.messages.size());
    m.payload = p;
    ic.messages.push_back(m);
    return ic.messages.back();
}

/// @returns a new ICD named name with no messages.
synnax::icd::ICD icd(const std::string &name = "obd") {
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.name = name;
    return ic;
}

/// @returns the request of msg at rate.
synnax::bus::Request
request(const synnax::icd::Message &msg, const x::telem::Rate rate) {
    return {.key = msg.name, .message = {.message = msg.key}, .rate = rate};
}

/// @returns an entry of ic that reads msgs and sends requests.
synnax::bus::ReadEntry entry(
    const synnax::icd::ICD &ic,
    const std::vector<const synnax::icd::Message *> &msgs,
    const std::vector<synnax::bus::Request> &requests = {}
) {
    synnax::bus::ReadEntry e{.icd = ic.key, .requests = requests};
    for (const auto *m: msgs)
        e.messages.push_back({.message = m->key});
    return e;
}

/// @returns a classic CAN bus with no CAN FD.
bus::Device<synnax::can::bus::Bus> classic() {
    return {.key = "bus", .name = "Bus"};
}

/// @brief RequesterTest sends the requests of entries on a fake bus, at a time that the
/// spec sets.
class RequesterTest : public ::testing::Test {
protected:
    std::shared_ptr<testutil::Backend> backend = std::make_shared<testutil::Backend>();
    std::shared_ptr<Session> session;
    std::chrono::steady_clock::time_point now{std::chrono::hours(1)};
    Requester requester;

    void SetUp() override {
        this->session = ASSERT_NIL_P(
            Sessions({.backend = this->backend}).acquire({}, testutil::NO_REPORT)
        );
    }

    /// @brief makes the requester of entries of icds.
    void create(
        const std::vector<synnax::bus::ReadEntry> &entries,
        const std::vector<synnax::icd::ICD> &icds
    ) {
        this->requester = ASSERT_NIL_P(
            Requester::create(classic(), entries, icds, {}, [this] {
                return this->now;
            })
        );
    }

    void advance(const int ms) { this->now += std::chrono::milliseconds(ms); }

    /// @returns how long a read may wait after the send.
    x::telem::TimeSpan send() {
        this->requester.send(*this->session);
        return this->requester.wait();
    }

    /// @returns the first data byte of each frame that went out, in order.
    [[nodiscard]] std::vector<int> sent() const {
        std::vector<int> out;
        for (const auto &f: this->backend->sent())
            out.push_back(f.data[0]);
        return out;
    }
};

/// @brief OBD holds an ICD whose two requests, of the bytes 1 and 2, each name Reply
/// as their reply, and the entry that reads Reply and Other. A spec may add up to four
/// more messages to the ICD.
struct OBD {
    synnax::icd::ICD ic = icd();
    const synnax::icd::Message *first;
    const synnax::icd::Message *second;
    const synnax::icd::Message *reply;
    const synnax::icd::Message *other;

    OBD() {
        this->ic.messages.reserve(8);
        add(this->ic, {.id = REQUEST_ID}, {1});
        add(this->ic, {.id = REQUEST_ID}, {2});
        add(this->ic, {.id = REPLY_ID});
        add(this->ic, {.id = 0x100});
        this->ic.messages[0].replies = {this->ic.messages[2].key};
        this->ic.messages[1].replies = {this->ic.messages[2].key};
        this->first = &this->ic.messages[0];
        this->second = &this->ic.messages[1];
        this->reply = &this->ic.messages[2];
        this->other = &this->ic.messages[3];
    }

    /// @returns the entry that reads Reply and Other, and sends requests.
    [[nodiscard]] synnax::bus::ReadEntry
    reads(const std::vector<synnax::bus::Request> &requests) const {
        return entry(this->ic, {this->reply, this->other}, requests);
    }
};
}

/// @brief it should send nothing and wait for a whole read with no requests.
TEST_F(RequesterTest, SendsNothingWithNoRequests) {
    const OBD obd;
    this->create({obd.reads({})}, {obd.ic});
    ASSERT_EQ(this->send(), bus::READ_TIMEOUT);
    this->requester.received(0, REPLY_ID, false);
    ASSERT_TRUE(this->sent().empty());
    this->requester = Requester();
    ASSERT_EQ(this->send(), bus::READ_TIMEOUT);
}

/// @brief it should send the frame of the request message: its CAN identifier, and its
/// payload with the defaults of its fields.
TEST_F(RequesterTest, SendsFrameOfRequestMessage) {
    auto ic = icd();
    const auto msg = add(ic, {.id = 0x18DB33F1, .extended = true}, {2, 1, 0x0C});
    this->create({entry(ic, {}, {request(msg, HZ)})}, {ic});
    this->send();
    const auto frames = this->backend->sent();
    ASSERT_EQ(frames.size(), 1);
    ASSERT_EQ(frames[0].id, 0x18DB33F1);
    ASSERT_TRUE(frames[0].extended);
    ASSERT_FALSE(frames[0].fd);
    ASSERT_EQ(frames[0].length, 3);
    ASSERT_EQ(frames[0].data[2], 0x0C);
}

/// @brief it should send the requests of one entry in turn, each after a reply to the
/// last, and each once per period.
TEST_F(RequesterTest, SendsRequestsOfEntryInTurn) {
    const OBD obd;
    this->create(
        {obd.reads({request(*obd.first, 10 * HZ), request(*obd.second, 10 * HZ)})},
        {obd.ic}
    );
    ASSERT_EQ(this->send(), bus::READ_TIMEOUT);
    ASSERT_EQ(this->sent(), (std::vector{1}));
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1}));
    this->requester.received(0, REPLY_ID, false);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1, 2}));
    this->requester.received(0, REPLY_ID, false);
    this->advance(99);
    ASSERT_EQ(this->send(), x::telem::MILLISECOND);
    ASSERT_EQ(this->sent(), (std::vector{1, 2}));
    this->advance(1);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1, 2, 1}));
}

/// @brief it should keep waiting after a message that the request does not name as a
/// reply.
TEST_F(RequesterTest, KeepsWaitingAfterMessageThatIsNotReply) {
    const OBD obd;
    this->create(
        {obd.reads({request(*obd.first, HZ), request(*obd.second, HZ)})},
        {obd.ic}
    );
    this->send();
    this->requester.received(1, 0x100, false);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1}));
}

/// @brief it should send the next request after the reply time of the message of the
/// last one passes with no reply.
TEST_F(RequesterTest, SendsNextRequestAfterReplyTime) {
    OBD obd;
    obd.ic.messages[0].reply_time = 20 * x::telem::MILLISECOND;
    this->create(
        {obd.reads({request(*obd.first, HZ), request(*obd.second, HZ)})},
        {obd.ic}
    );
    this->send();
    this->advance(19);
    ASSERT_EQ(this->send(), x::telem::MILLISECOND);
    ASSERT_EQ(this->sent(), (std::vector{1}));
    this->advance(1);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1, 2}));
}

/// @brief it should not take the copy of a request that the session gives back for its
/// reply. A frame whose identifier has the same value in the other format is a reply.
TEST_F(RequesterTest, KeepsWaitingAfterCopyOfRequest) {
    OBD obd;
    obd.ic.messages[0].replies = {obd.ic.messages[0].key};
    const synnax::icd::Message *first = &obd.ic.messages[0];
    this->create(
        {entry(obd.ic, {first}, {request(*first, HZ), request(*obd.second, HZ)})},
        {obd.ic}
    );
    this->send();
    this->requester.received(0, REQUEST_ID, false);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1}));
    this->requester.received(0, REQUEST_ID, true);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1, 2}));
}

/// @brief it should poll an entry whose device answers at its rate while the device of
/// another entry does not answer.
TEST_F(RequesterTest, SendsToLiveEntryAtItsRateBesideDeadOne) {
    const OBD dead;
    const OBD live;
    this->create(
        {dead.reads({request(*dead.first, 100 * HZ)}),
         live.reads({request(*live.second, 100 * HZ)})},
        {dead.ic, live.ic}
    );
    for (int ms = 0; ms < 100; ms++) {
        const auto before = this->sent().size();
        this->send();
        if (this->sent().size() > before && this->sent().back() == 2)
            this->requester.received(2, REPLY_ID, false);
        this->advance(1);
    }
    const auto out = this->sent();
    ASSERT_EQ(std::ranges::count(out, 1), 1);
    ASSERT_EQ(std::ranges::count(out, 2), 10);
}

/// @brief it should end the wait of a request only for the reply of its own ICD, past
/// the messages of an entry with no requests.
TEST_F(RequesterTest, EndsWaitOnlyForReplyOfItsICD) {
    const OBD quiet;
    const OBD asked;
    this->create(
        {quiet.reads({}),
         asked.reads({request(*asked.first, HZ), request(*asked.second, HZ)})},
        {quiet.ic, asked.ic}
    );
    this->send();
    this->requester.received(0, REPLY_ID, false);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1}));
    this->requester.received(2, REPLY_ID, false);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1, 2}));
}

/// @brief it should send each start request once, before any request, and again after
/// a reset.
TEST_F(RequesterTest, SendsStartRequestsFirstAfterEachReset) {
    OBD obd;
    const auto start = add(obd.ic, {.id = 0x7E0}, {9});
    auto e = obd.reads({request(obd.ic.messages[0], HZ)});
    e.start_request = {.message = start.key};
    this->create({e}, {obd.ic});
    ASSERT_EQ(this->requester.wait(), x::telem::TimeSpan::ZERO());
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{9, 1}));
    this->advance(1000);
    this->requester.received(0, REPLY_ID, false);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{9, 1, 1}));
    this->requester.reset();
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{9, 1, 1, 9, 1}));
}

/// @brief it should hold the requests back until each start request goes out, and
/// wait a whole read between tries.
TEST_F(RequesterTest, HoldsRequestsUntilStartRequestGoesOut) {
    OBD obd;
    const auto start = add(obd.ic, {.id = 0x7E0}, {9});
    auto e = obd.reads({request(obd.ic.messages[0], HZ)});
    e.start_request = {.message = start.key};
    this->create({e}, {obd.ic});
    this->backend->fail_writes(
        x::errors::Error(transport::UNREACHABLE_ERROR, "The send queue stayed full.")
    );
    ASSERT_EQ(this->send(), bus::READ_TIMEOUT);
    ASSERT_EQ(this->requester.warning().message, "Failed to send request");
    this->backend->fail_writes(x::errors::NIL);
    this->send();
    ASSERT_TRUE(this->requester.warning().empty());
    ASSERT_EQ(this->sent(), (std::vector{9, 1}));
}

/// @brief it should try one request of a send queue that stays full, warn until a
/// request goes out, and put the request off to its next period.
TEST_F(RequesterTest, WarnsUntilRequestGoesOut) {
    const OBD a;
    const OBD b;
    this->create(
        {a.reads({request(*a.first, 10 * HZ)}), b.reads({request(*b.second, 10 * HZ)})},
        {a.ic, b.ic}
    );
    this->backend->fail_writes(
        x::errors::Error(transport::UNREACHABLE_ERROR, "The send queue stayed full.")
    );
    const common::Warning expected{
        .message = "Failed to send request",
        .description = "The send queue stayed full.",
    };
    ASSERT_EQ(this->send(), x::telem::TimeSpan::ZERO());
    ASSERT_EQ(this->requester.warning(), expected);
    ASSERT_EQ(this->send(), bus::READ_TIMEOUT);
    ASSERT_EQ(this->send(), bus::READ_TIMEOUT);
    ASSERT_EQ(this->requester.warning(), expected);
    this->backend->fail_writes(x::errors::NIL);
    this->advance(100);
    this->send();
    ASSERT_TRUE(this->requester.warning().empty());
    ASSERT_EQ(this->sent(), (std::vector{1, 2}));
}

/// @brief it should send each request at once after a reset, with no warning left.
TEST_F(RequesterTest, SendsEachRequestAfterReset) {
    const OBD obd;
    this->create({obd.reads({request(*obd.first, HZ)})}, {obd.ic});
    this->send();
    this->requester.reset();
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1, 1}));
    this->requester.reset();
    this->backend->fail_writes(
        x::errors::Error(transport::UNREACHABLE_ERROR, "The send queue stayed full.")
    );
    this->send();
    ASSERT_FALSE(this->requester.warning().empty());
    this->requester.reset();
    ASSERT_TRUE(this->requester.warning().empty());
}

/// @brief it should refuse a CAN FD request on a bus with no CAN FD.
TEST(Requester, RefusesCANFDRequestOnClassicBus) {
    auto ic = icd();
    const auto msg = add(ic, {.id = REQUEST_ID, .fd = true}, {1});
    const auto err = std::get<1>(Requester::create(
        classic(),
        {entry(ic, {}, {request(msg, HZ)})},
        {ic},
        {},
        std::chrono::steady_clock::now
    ));
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "message " + msg.name +
            " of ICD obd is a CAN FD frame, but CAN bus Bus has no "
            "CAN FD"
    );
}

/// @brief it should refuse a start request that can take more than one frame.
TEST(Requester, RefusesStartRequestOfSeveralFrames) {
    auto ic = icd();
    const auto msg = add(
        ic,
        {.id = 0x18EA00F9,
         .extended = true,
         .transport = synnax::icd::J1939Transport{}},
        {1}
    );
    auto e = entry(ic, {});
    e.start_request = {.message = msg.key};
    ASSERT_OCCURRED_AS_P(
        Requester::create(classic(), {e}, {ic}, {}, std::chrono::steady_clock::now),
        driver::errors::CONFIGURATION_ERROR
    );
}

/// @brief it should refuse a request whose payload does not fit in its frame.
TEST(Requester, RefusesRequestLongerThanFrame) {
    auto ic = icd();
    const auto msg = add(ic, {.id = REQUEST_ID}, {1, 2, 3, 4, 5, 6, 7, 8, 9});
    const auto err = std::get<1>(Requester::create(
        classic(),
        {entry(ic, {}, {request(msg, HZ)})},
        {ic},
        {},
        std::chrono::steady_clock::now
    ));
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "message " + msg.name +
            " of ICD obd: a payload of 9 bytes does not fit in a classic CAN frame, "
            "which holds at most 8"
    );
}
}
