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

/// @brief it should block the owner that gave a segment away on its marks.
TEST(OrderTest, MovesTheMarksOfAGivenSegment) {
    Order order;
    const auto a = order.owner();
    order.set_channels(1, {7});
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
    ASSERT_TRUE(order.blocked(a, {1}, at(30), false));
    order.set_waiting(b, at(20));
    ASSERT_FALSE(order.blocked(b, {1}, at(20), false));
    ASSERT_TRUE(order.blocked(a, {1}, at(30), false));
    // The tie-break holds only while the blocker waits.
    order.set_done(a);
    ASSERT_TRUE(order.blocked(b, {1}, at(20), false));
}

/// @brief it should not count a drainer mark while another owner holds any channel of
/// its segment, since the Core refuses the drainer's writer on all of them then.
TEST(OrderTest, SkipsTheDrainerWhileAnotherOwnerHoldsAChannelOfItsSegment) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.set_channels(1, {1, 3});
    order.mark_segment(1, Order::DRAINER, 3, at(10));
    ASSERT_TRUE(order.blocked(b, {3}, at(11)));
    order.set_open(a, {1});
    ASSERT_FALSE(order.blocked(b, {3}, at(11)));
    order.set_closed(a);
    ASSERT_TRUE(order.blocked(b, {3}, at(11)));
    order.remove_segment(1);
    ASSERT_TRUE(order.empty());
}

/// @brief it should count a drainer mark of a segment with no channels, and report
/// the segment, since it cannot tell if the Core refuses the drainer.
TEST(OrderTest, CountsTheDrainerOfASegmentWithNoChannels) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, Order::DRAINER, 3, at(10));
    order.set_open(a, {3});
    ASSERT_TRUE(order.blocked(b, {3}, at(11)));
    ASSERT_TRUE(order.unlisted());
    order.remove_segment(1);
    ASSERT_FALSE(order.unlisted());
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

/// @brief it should count the marks of the drainer only when asked, and only while no
/// other owner has a writer open on the channel.
TEST(OrderTest, CountsTheDrainerOnlyWhileNoWriterHoldsTheChannel) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.set_channels(1, {7});
    order.mark_segment(1, Order::DRAINER, 7, at(10));
    ASSERT_TRUE(order.blocked(a, {7}, at(11)));
    ASSERT_FALSE(order.blocked(a, {7}, at(11), false));
    order.set_open(b, {7});
    ASSERT_FALSE(order.blocked(a, {7}, at(11)));
    order.set_open(a, {7});
    ASSERT_FALSE(order.blocked(b, {7}, at(11)));
    order.set_closed(b);
    ASSERT_FALSE(order.blocked(b, {7}, at(11)));
    order.set_closed(a);
    ASSERT_TRUE(order.blocked(b, {7}, at(11)));
}

}
