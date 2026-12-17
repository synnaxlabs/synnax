// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "driver/spool/order.h"

namespace driver::spool {
namespace {
x::telem::Timestamp at(const std::int64_t t) {
    return x::telem::Timestamp(t);
}
}

/// @brief it should block only the frames of other owners after a mark on the same
/// channel.
TEST(OrderTest, BlocksLaterFramesOfOtherOwners) {
    Order order;
    ASSERT_TRUE(order.empty());
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, a, 7, at(10));
    ASSERT_FALSE(order.empty());
    ASSERT_TRUE(order.blocked(b, {7}, at(11)));
    ASSERT_FALSE(order.blocked(b, {7}, at(10)));
    ASSERT_FALSE(order.blocked(b, {8}, at(11)));
    ASSERT_FALSE(order.blocked(a, {7}, at(11)));
    order.remove_segment(1);
    ASSERT_TRUE(order.empty());
    ASSERT_FALSE(order.blocked(b, {7}, at(11)));
}

/// @brief it should keep the first mark of a segment on a channel.
TEST(OrderTest, KeepsTheFirstMarkOfASegment) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, a, 7, at(10));
    order.mark_segment(1, a, 7, at(5));
    ASSERT_FALSE(order.blocked(b, {7}, at(6)));
    ASSERT_TRUE(order.blocked(b, {7}, at(11)));
}

/// @brief it should give the marks of a given segment to the drainer.
TEST(OrderTest, MovesTheMarksOfAGivenSegment) {
    Order order;
    const auto a = order.owner();
    order.mark_segment(1, a, 7, at(10));
    ASSERT_FALSE(order.blocked(a, {7}, at(11)));
    order.give(1, Order::DRAINER);
    ASSERT_TRUE(order.blocked(a, {7}, at(11)));
}

/// @brief it should give the drainer the earliest mark of a forwarder that shares a
/// channel, on any of its channels, since the forwarder sends nothing before it.
TEST(OrderTest, GivesTheDrainerTheFirstMarkOfAForwarder) {
    Order order;
    const auto a = order.owner();
    order.mark_segment(1, a, 1, at(30));
    order.mark_segment(2, a, 2, at(10));
    ASSERT_EQ(order.first_forwarder({1}), at(10));
    ASSERT_FALSE(order.first_forwarder({3}).has_value());
    order.set_waiting(a, at(5));
    ASSERT_EQ(order.first_forwarder({1}), at(5));
    order.set_done(a);
    order.remove_segment(2);
    ASSERT_EQ(order.first_forwarder({1}), at(30));
}

/// @brief it should let one of two waiting forwarders go first when their marks cross
/// on a shared channel, so crossed marks cannot stop both.
TEST(OrderTest, LetsOneOfTwoWaitingForwardersWithCrossedMarksGoFirst) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, a, 1, at(10));
    order.mark_segment(2, b, 1, at(20));
    order.mark_segment(3, a, 1, at(30));
    order.set_waiting(a, at(30));
    ASSERT_TRUE(order.blocked(a, {1}, at(30)));
    order.set_waiting(b, at(20));
    ASSERT_FALSE(order.blocked(b, {1}, at(20)));
    ASSERT_TRUE(order.blocked(a, {1}, at(30)));
    // The tie-break holds only while the blocker waits.
    order.set_done(a);
    ASSERT_TRUE(order.blocked(b, {1}, at(20)));
}

/// @brief it should move the marks of a segment forward as its frames go out, so two
/// owners with overlapping marks take turns.
TEST(OrderTest, AdvancesTheMarksOfASegment) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, a, 7, at(10));
    order.mark_segment(2, b, 7, at(20));
    ASSERT_TRUE(order.blocked(b, {7}, at(20)));
    order.advance(1, at(30));
    ASSERT_FALSE(order.blocked(b, {7}, at(20)));
    ASSERT_TRUE(order.blocked(a, {7}, at(30)));
    order.advance(1, at(5));
    ASSERT_FALSE(order.blocked(b, {7}, at(29)));
}

/// @brief it should block a forwarder at a frame later than a mark of the drainer, also
/// while the drainer waits, since the drainer waits only for an earlier forwarder.
TEST(OrderTest, BlocksAForwarderBehindAnEarlierMarkOfTheDrainer) {
    Order order;
    const auto a = order.owner();
    order.mark_segment(1, Order::DRAINER, 7, at(10));
    order.mark_segment(2, a, 7, at(20));
    order.set_waiting(a, at(20));
    ASSERT_TRUE(order.blocked(a, {7}, at(11)));
    ASSERT_FALSE(order.blocked(a, {7}, at(10)));
    ASSERT_FALSE(order.blocked(a, {8}, at(11)));
    ASSERT_EQ(order.first_forwarder({7}), at(20));
    ASSERT_FALSE(order.blocked(a, {7}, at(11), false));
}

/// @brief it should let the drainer send before a forwarder that waits for it, also
/// when a later segment of the forwarder has earlier frames, as after the clock of the
/// host steps back, so the two never wait for each other.
TEST(OrderTest, LetsTheDrainerGoBeforeAForwarderThatWaitsForIt) {
    Order order;
    const auto a = order.owner();
    order.mark_segment(1, a, 7, at(30));
    order.mark_segment(2, a, 7, at(10));
    order.mark_segment(3, Order::DRAINER, 7, at(20));
    order.set_waiting(a, at(30));
    ASSERT_TRUE(order.blocked(a, {7}, at(30)));
    const auto fwd = order.first_forwarder({7});
    ASSERT_TRUE(fwd.has_value());
    ASSERT_FALSE(*fwd < at(20));
}

/// @brief it should give the earliest mark of the drainer on the given channels.
TEST(OrderTest, GivesTheFirstMarkOfTheDrainer) {
    Order order;
    const auto a = order.owner();
    ASSERT_FALSE(order.first_drainer({7}).has_value());
    order.mark_segment(1, Order::DRAINER, 7, at(20));
    order.mark_segment(2, Order::DRAINER, 8, at(10));
    order.mark_segment(3, a, 7, at(5));
    ASSERT_EQ(order.first_drainer({7}), at(20));
    ASSERT_EQ(order.first_drainer({7, 8}), at(10));
    ASSERT_FALSE(order.first_drainer({9}).has_value());
}

}
