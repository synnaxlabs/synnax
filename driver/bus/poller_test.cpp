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
#include <optional>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/telem.h"

#include "driver/bus/poller.h"

namespace driver::bus {
namespace {
using Due = std::optional<std::size_t>;

/// @returns the time ms milliseconds after the first poll.
std::chrono::steady_clock::time_point at(const int ms) {
    return std::chrono::steady_clock::time_point(std::chrono::hours(1)) +
           std::chrono::milliseconds(ms);
}

x::telem::TimeSpan millis(const int ms) {
    return ms * x::telem::MILLISECOND;
}
}

/// @brief it should have nothing due, and no end to its wait, with no requests.
TEST(Poller, WaitsForeverWithNoRequests) {
    const Poller p;
    ASSERT_EQ(p.due(at(0)), std::nullopt);
    ASSERT_EQ(p.waiting(), std::nullopt);
    ASSERT_EQ(p.wait(at(0)), x::telem::TimeSpan::max());
}

/// @brief it should have a request due at once, and then once per period.
TEST(Poller, HasRequestDueOncePerPeriod) {
    Poller p({millis(250)});
    ASSERT_EQ(p.due(at(0)), Due(0));
    ASSERT_EQ(p.wait(at(0)), x::telem::TimeSpan::ZERO());
    p.sent(0, at(0));
    p.replied();
    ASSERT_EQ(p.due(at(249)), std::nullopt);
    ASSERT_EQ(p.wait(at(249)), millis(1));
    ASSERT_EQ(p.due(at(250)), Due(0));
}

/// @brief it should keep the period of a request that goes out late.
TEST(Poller, KeepsPeriodOfLateRequest) {
    Poller p({millis(200)});
    p.sent(0, at(0));
    p.sent(0, at(230));
    ASSERT_EQ(p.due(at(399)), std::nullopt);
    ASSERT_EQ(p.due(at(400)), Due(0));
}

/// @brief it should have a request due once after a stall, not once for each period it
/// missed.
TEST(Poller, SkipsMissedPeriods) {
    Poller p({millis(200)});
    p.sent(0, at(0));
    p.sent(0, at(950));
    ASSERT_EQ(p.due(at(1149)), std::nullopt);
    ASSERT_EQ(p.due(at(1150)), Due(0));
}

/// @brief it should have the request that has been due the longest go first, and the
/// earlier one of two that are due at one time.
TEST(Poller, HasLongestDueRequestGoFirst) {
    Poller p({millis(300), millis(200)});
    ASSERT_EQ(p.due(at(0)), Due(0));
    p.sent(0, at(0));
    p.replied();
    ASSERT_EQ(p.due(at(0)), Due(1));
    p.sent(1, at(0));
    p.replied();
    ASSERT_EQ(p.due(at(350)), Due(1));
}

/// @brief it should have nothing due until the reply to the last request ends its wait.
TEST(Poller, HoldsNextRequestUntilReply) {
    Poller p({millis(200), millis(200)});
    p.sent(0, at(0));
    ASSERT_EQ(p.waiting(), Due(0));
    ASSERT_EQ(p.due(at(10)), std::nullopt);
    ASSERT_EQ(p.wait(at(10)), millis(90));
    p.replied();
    ASSERT_EQ(p.waiting(), std::nullopt);
    ASSERT_EQ(p.due(at(10)), Due(1));
    ASSERT_EQ(p.wait(at(10)), x::telem::TimeSpan::ZERO());
}

/// @brief it should stop holding the next request after REPLY_TIMEOUT.
TEST(Poller, StopsHoldingNextRequestAfterReplyTimeout) {
    Poller p({millis(200), millis(200)});
    p.sent(0, at(0));
    ASSERT_EQ(p.due(at(99)), std::nullopt);
    ASSERT_EQ(p.due(at(100)), Due(1));
    ASSERT_EQ(p.wait(at(100)), x::telem::TimeSpan::ZERO());
}

/// @brief it should wait for the next period, not for the reply, when the period is
/// longer.
TEST(Poller, WaitsForNextPeriodAfterReplyTimeout) {
    Poller p({millis(500)});
    p.sent(0, at(0));
    ASSERT_EQ(p.wait(at(0)), millis(500));
}

/// @brief it should put a request that could not go out off to its next period, and
/// hold no other request back for it.
TEST(Poller, PutsSkippedRequestOffToNextPeriod) {
    Poller p({millis(200), millis(300)});
    p.skip(0, at(0));
    ASSERT_EQ(p.waiting(), std::nullopt);
    ASSERT_EQ(p.due(at(0)), Due(1));
    p.skip(1, at(0));
    ASSERT_EQ(p.due(at(199)), std::nullopt);
    ASSERT_EQ(p.wait(at(199)), millis(1));
    ASSERT_EQ(p.due(at(200)), Due(0));
}

/// @brief it should have each request due at once after a reset, with no reply due.
TEST(Poller, HasEachRequestDueAfterReset) {
    Poller p({millis(200), millis(300)});
    p.sent(0, at(0));
    p.reset();
    ASSERT_EQ(p.waiting(), std::nullopt);
    ASSERT_EQ(p.due(at(1)), Due(0));
    p.skip(0, at(1));
    ASSERT_EQ(p.due(at(1)), Due(1));
}
}
