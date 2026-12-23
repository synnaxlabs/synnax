// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/poller.h"
#include "driver/bus/requests.h"

namespace driver::bus {
namespace {
/// @returns a message that names replies as its replies.
synnax::icd::Message message(std::vector<synnax::icd::MessageKey> replies = {}) {
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.replies = std::move(replies);
    return m;
}

/// @returns a request that sends m at hz.
synnax::bus::Request request(const synnax::icd::Message &m, const double hz = 10) {
    return {
        .key = x::uuid::create().to_string(),
        .message = {.message = m.key},
        .rate = x::telem::Rate(hz),
    };
}
}

/// @brief it should list the ICD and the message of each read, in task order.
TEST(Requests, ReadsOfListsEachReadInTaskOrder) {
    const auto a = x::uuid::create();
    const auto b = x::uuid::create();
    const auto m1 = x::uuid::create();
    const auto m2 = x::uuid::create();
    const auto m3 = x::uuid::create();
    const std::vector<synnax::bus::ReadEntry> entries{
        {.icd = a, .messages = {{.message = m1}, {.message = m2}}},
        {.icd = b, .messages = {{.message = m3}}},
    };
    ASSERT_EQ(reads_of(entries), (Reads{{a, m1}, {a, m2}, {b, m3}}));
}

/// @brief it should mark each read that the message of the request names as its reply,
/// only in the ICD of the request.
TEST(Requests, PolledMarksTheRepliesOfTheMessage) {
    const auto x_reply = message();
    const auto other = message();
    const auto sent = message({x_reply.key});
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.messages = {x_reply, other, sent};
    const Reads reads{
        {ic.key, other.key},
        {ic.key, x_reply.key},
        {x::uuid::create(), x_reply.key},
    };
    const auto p = polled(request(sent, 5), ic, reads);
    ASSERT_TRUE(p.has_value());
    ASSERT_EQ(p.value().message->key, sent.key);
    ASSERT_EQ(p.value().replies, (std::vector{false, true, false}));
    ASSERT_EQ(p.value().timing.period, x::telem::Rate(5).period());
    ASSERT_EQ(p.value().timing.reply_time, REPLY_TIME);
}

/// @brief it should take the reply time of the message when the message states one.
TEST(Requests, PolledTakesTheReplyTimeOfTheMessage) {
    auto sent = message();
    sent.reply_time = 250 * x::telem::MILLISECOND;
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.messages = {sent};
    const auto p = polled(request(sent), ic, {});
    ASSERT_TRUE(p.has_value());
    ASSERT_EQ(p.value().timing.reply_time, 250 * x::telem::MILLISECOND);
    ASSERT_TRUE(p.value().replies.empty());
}

/// @brief it should return nothing when the ICD has no message of the request.
TEST(Requests, PolledReturnsNothingWhenTheICDLacksTheMessage) {
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.messages = {message()};
    ASSERT_FALSE(
        polled(request(message()), ic, {{ic.key, x::uuid::create()}}).has_value()
    );
}
}
