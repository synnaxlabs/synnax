// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <thread>

#include "gtest/gtest.h"

#include "driver/spool/order.h"

namespace driver::spool {
namespace {
constexpr auto POLL = std::chrono::milliseconds(5);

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

/// @brief it should block an open while another owner has a mark before the first
/// mark of the owner, or before now when the owner has none.
TEST(OrderTest, BlocksAnOpenBeforeTheFirstMarkOfTheOwner) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, a, 7, at(10));
    ASSERT_TRUE(order.blocked_open(b, {7}, at(100)));
    order.mark_segment(2, b, 7, at(5));
    ASSERT_FALSE(order.blocked_open(b, {7}, at(100)));
    ASSERT_TRUE(order.blocked_open(a, {7}, at(100)));
}

/// @brief it should let the forwarder with the earliest op open when crossed marks on
/// two shared channels block each waiting forwarder on the other.
TEST(OrderTest, OpensTheEarliestOfForwardersWithCrossedMarks) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, a, 2, at(10));
    order.mark_segment(2, b, 1, at(20));
    order.mark_change(b, {1, 2}, at(30));
    order.mark_segment(1, a, 1, at(40));
    ASSERT_TRUE(order.blocked_open(a, {1, 2}, at(100)));
    ASSERT_TRUE(order.blocked_open(b, {1, 2}, at(100)));
    order.set_waiting_open(b, at(100));
    order.set_waiting_open(a, at(100));
    ASSERT_FALSE(order.blocked_open(a, {1, 2}, at(100)));
    ASSERT_TRUE(order.blocked_open(b, {1, 2}, at(100)));
    order.set_done(b);
    ASSERT_TRUE(order.blocked_open(a, {1, 2}, at(100)));
}

/// @brief it should open the earliest of forwarders with crossed marks while a third
/// forwarder with marks on other channels does not wait.
TEST(OrderTest, OpensCrossedMarksPastAForwarderOnOtherChannels) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    const auto c = order.owner();
    order.mark_segment(1, a, 2, at(10));
    order.mark_segment(2, b, 1, at(20));
    order.mark_change(b, {1, 2}, at(30));
    order.mark_segment(1, a, 1, at(40));
    order.mark_segment(3, c, 3, at(5));
    order.set_waiting_open(b, at(100));
    order.set_waiting_open(a, at(100));
    ASSERT_FALSE(order.blocked_open(a, {1, 2}, at(100)));
    ASSERT_TRUE(order.blocked_open(b, {1, 2}, at(100)));
}

/// @brief it should let a forwarder open when it has an earlier op than an open
/// forwarder that waits for it.
TEST(OrderTest, OpensBeforeAnOpenForwarderThatWaitsForIt) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, a, 2, at(10));
    order.mark_segment(1, a, 1, at(40));
    order.mark_segment(2, b, 1, at(20));
    order.mark_change(b, {1, 2}, at(30));
    order.set_open(a, {1, 2});
    order.set_waiting(a, at(40));
    ASSERT_TRUE(order.blocked(a, {1}, at(40), false));
    ASSERT_FALSE(order.blocked_open(b, {1, 2}, at(100)));
}

/// @brief it should compare a channel without a mark of the owner with the earliest
/// mark of the owner for another forwarder, so an owner that waits for it can open.
TEST(OrderTest, OpensBeforeLaterMarksOnChannelsItHasNotWritten) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, a, 1, at(30));
    order.mark_segment(1, a, 2, at(30));
    order.mark_segment(2, b, 1, at(20));
    ASSERT_FALSE(order.blocked_open(b, {1, 2}, at(100)));
    ASSERT_TRUE(order.blocked_open(a, {1, 2}, at(100)));
    order.set_channels(3, {2});
    order.mark_segment(3, Order::DRAINER, 2, at(50));
    // b sends nothing before its mark at 20, so the drainer waits for b instead.
    ASSERT_FALSE(order.blocked_open(b, {1, 2}, at(100)));
    order.set_waiting_open(b, at(100), {1, 2});
    ASSERT_EQ(order.first_forwarder({2}), at(20));
}

/// @brief it should give the drainer and a forwarder with crossed marks one order, so
/// the one with the earlier key goes first and the other waits for it.
TEST(OrderTest, OrdersTheDrainerAndAForwarderWithCrossedMarks) {
    Order order;
    const auto a = order.owner();
    order.mark_change(a, {1}, at(10));
    order.mark_change(a, {2}, at(40));
    order.set_channels(7, {1, 2});
    order.mark_segment(7, Order::DRAINER, 1, at(20));
    order.mark_segment(7, Order::DRAINER, 2, at(20));
    ASSERT_FALSE(order.blocked_open(a, {1, 2}, at(100)));
    ASSERT_EQ(order.first_forwarder({1, 2}), at(10));
    order.remove_changes(a);
    order.mark_change(a, {1}, at(20));
    // At the same time, the drainer goes first.
    ASSERT_TRUE(order.blocked_open(a, {1, 2}, at(100)));
    ASSERT_EQ(order.first_forwarder({1, 2}), at(20));
}

/// @brief it should let one of two open forwarders go first when their marks cross on
/// a shared channel, as when a take marked at the wall clock comes before frames with
/// an earlier sample time.
TEST(OrderTest, LetsOneOfTwoWaitingForwardersWithCrossedMarksGoFirst) {
    Order order;
    const auto taker = order.owner();
    const auto other = order.owner();
    order.mark_change(taker, {1}, at(30));
    order.mark_segment(1, taker, 1, at(10));
    order.mark_segment(2, other, 1, at(20));
    order.set_waiting(taker, at(30));
    ASSERT_TRUE(order.blocked(taker, {1}, at(30), false));
    order.set_waiting(other, at(20));
    ASSERT_FALSE(order.blocked(other, {1}, at(20), false));
    ASSERT_TRUE(order.blocked(taker, {1}, at(30), false));
    // The tie-break holds only while the blocker waits.
    order.set_done(taker);
    ASSERT_TRUE(order.blocked(other, {1}, at(20), false));
}

/// @brief it should not count a drainer mark while another owner holds any channel of
/// its segment, since the Core refuses the drainer's writer on all of them then.
TEST(OrderTest, SkipsTheDrainerWhileAnotherOwnerHoldsAChannelOfItsSegment) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.set_channels(1, {1, 3});
    order.mark_segment(1, Order::DRAINER, 3, at(10));
    ASSERT_TRUE(order.blocked_open(b, {3}, at(100)));
    ASSERT_TRUE(order.blocked(b, {3}, at(11)));
    order.set_open(a, {1});
    ASSERT_FALSE(order.blocked_open(b, {3}, at(100)));
    ASSERT_FALSE(order.blocked(b, {3}, at(11)));
    order.set_closed(a);
    ASSERT_TRUE(order.blocked_open(b, {3}, at(100)));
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

/// @brief it should remove the change marks of one id or of one owner.
TEST(OrderTest, RemovesChangeMarks) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    const auto first = order.mark_change(a, {7, 8}, at(10));
    order.mark_change(a, {9}, at(20));
    ASSERT_EQ(order.change_time(first), at(10));
    ASSERT_TRUE(order.blocked(b, {8}, at(11)));
    order.remove_change(first);
    ASSERT_EQ(order.change_time(first), at(0));
    ASSERT_FALSE(order.blocked(b, {8}, at(11)));
    ASSERT_TRUE(order.blocked(b, {9}, at(21)));
    order.remove_changes(a);
    ASSERT_TRUE(order.empty());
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
    ASSERT_TRUE(order.blocked_open(a, {7}, at(100)));
    order.set_open(b, {7});
    ASSERT_FALSE(order.blocked(a, {7}, at(11)));
    ASSERT_FALSE(order.blocked_open(a, {7}, at(100)));
    order.set_open(a, {7});
    ASSERT_FALSE(order.blocked(b, {7}, at(11)));
    order.set_closed(b);
    ASSERT_FALSE(order.blocked(b, {7}, at(11)));
    order.set_closed(a);
    ASSERT_TRUE(order.blocked(b, {7}, at(11)));
}

/// @brief it should wait until the mark that blocks it goes, or until stop.
TEST(OrderTest, WaitsForTheBlockingMark) {
    Order order;
    const auto a = order.owner();
    const auto b = order.owner();
    order.mark_segment(1, a, 7, at(10));
    const auto blocked = [&] { return order.blocked(b, {7}, at(11)); };
    ASSERT_FALSE(order.wait(blocked, [] { return true; }, POLL));
    std::thread remover([&] { order.remove_segment(1); });
    ASSERT_TRUE(order.wait(blocked, [] { return false; }, POLL));
    remover.join();
}
}
