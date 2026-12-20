// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/can/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/bus/device.h"
#include "driver/bus/receiver.h"
#include "driver/can/frame.h"
#include "driver/can/requester.h"
#include "driver/can/session.h"
#include "driver/can/testutil.h"
#include "driver/errors/errors.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @brief REQUEST_ID and REPLY_ID are the identifiers of an OBD-II request and its
/// reply.
constexpr std::uint32_t REQUEST_ID = 0x7DF;
constexpr std::uint32_t REPLY_ID = 0x7E8;

const x::telem::Rate HZ = x::telem::Rate(1);

/// @returns an entry of messages messages that sends requests.
synnax::can::ReadEntry entry(
    const std::size_t messages,
    const std::vector<synnax::can::FrameRequest> &requests
) {
    synnax::can::ReadEntry e;
    e.messages.resize(messages);
    e.requests.assign(requests.begin(), requests.end());
    return e;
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

    /// @brief makes the requester one of entries.
    void create(const std::vector<synnax::can::ReadEntry> &entries) {
        this->requester = ASSERT_NIL_P(Requester::create({}, entries, [this] {
            return this->now;
        }));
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
}

/// @brief it should send nothing and wait for a whole read with no requests.
TEST_F(RequesterTest, SendsNothingWithNoRequests) {
    this->create({entry(1, {})});
    ASSERT_EQ(this->send(), bus::READ_TIMEOUT);
    this->requester.received(0, REPLY_ID, false);
    ASSERT_TRUE(this->sent().empty());
    this->requester = Requester();
    ASSERT_EQ(this->send(), bus::READ_TIMEOUT);
}

/// @brief it should send the requests of one entry in turn, each after the reply to the
/// last, and each once per period.
TEST_F(RequesterTest, SendsRequestsOfEntryInTurn) {
    this->create({entry(
        1,
        {testutil::request(REQUEST_ID, {1}, 10 * HZ),
         testutil::request(REQUEST_ID, {2}, 10 * HZ)}
    )});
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

/// @brief it should not take the echo of a request for its reply. A frame whose
/// identifier has the same value in the other format is a reply.
TEST_F(RequesterTest, KeepsWaitingAfterEchoOfRequest) {
    this->create({entry(
        1,
        {testutil::request(REQUEST_ID, {1}, HZ), testutil::request(REQUEST_ID, {2}, HZ)}
    )});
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
    this->create(
        {entry(1, {testutil::request(REQUEST_ID, {1}, 100 * HZ)}),
         entry(1, {testutil::request(REQUEST_ID, {2}, 100 * HZ)})}
    );
    for (int ms = 0; ms < 100; ms++) {
        const auto before = this->sent().size();
        this->send();
        if (this->sent().size() > before && this->sent().back() == 2)
            this->requester.received(1, REPLY_ID, false);
        this->advance(1);
    }
    const auto out = this->sent();
    ASSERT_EQ(std::ranges::count(out, 1), 1);
    ASSERT_EQ(std::ranges::count(out, 2), 10);
}

/// @brief it should give each message to the entry that reads it, past the messages of
/// an entry with no requests.
TEST_F(RequesterTest, GivesReplyToEntryOfMessage) {
    this->create(
        {entry(2, {}),
         entry(
             2,
             {testutil::request(REQUEST_ID, {1}, HZ),
              testutil::request(REQUEST_ID, {2}, HZ)}
         )}
    );
    this->send();
    this->requester.received(1, REPLY_ID, false);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1}));
    this->requester.received(3, REPLY_ID, false);
    this->send();
    ASSERT_EQ(this->sent(), (std::vector{1, 2}));
}

/// @brief it should try one request of a send queue that stays full, warn until a
/// request goes out, and put the request off to its next period.
TEST_F(RequesterTest, WarnsUntilRequestGoesOut) {
    this->create(
        {entry(1, {testutil::request(REQUEST_ID, {1}, 10 * HZ)}),
         entry(1, {testutil::request(REQUEST_ID, {2}, 10 * HZ)})}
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
    this->create({entry(1, {testutil::request(REQUEST_ID, {1}, HZ)})});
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

/// @brief it should refuse a request that the bus cannot send.
TEST_F(RequesterTest, RefusesRequestThatBusCannotSend) {
    auto request = testutil::request(REQUEST_ID, {1}, HZ);
    request.fd = true;
    ASSERT_OCCURRED_AS_P(
        Requester::create({}, {entry(1, {request})}, [this] { return this->now; }),
        driver::errors::CONFIGURATION_ERROR
    );
}
}
