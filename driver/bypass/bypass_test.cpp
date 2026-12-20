// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <latch>
#include <memory>
#include <thread>
#include <unordered_map>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/series.h"

#include "driver/bypass/bypass.h"

namespace driver::bypass {
namespace {
/// @brief returns channels with no index for the given keys.
std::vector<synnax::channel::Channel>
unindexed(const std::vector<synnax::channel::Key> &keys) {
    std::vector<synnax::channel::Channel> channels(keys.size());
    for (size_t i = 0; i < keys.size(); i++)
        channels[i].key = keys[i];
    return channels;
}

/// @returns a frame of value on channel 1.
x::telem::Frame frame_of(const float value) {
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(value));
    return frame;
}

/// @returns an index channel with the given key.
synnax::channel::Channel index_channel(const synnax::channel::Key key) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.is_index = true;
    return ch;
}

/// @returns a channel with the given key on the given index.
synnax::channel::Channel
on_index(const synnax::channel::Key key, const synnax::channel::Key index) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.index = index;
    return ch;
}

/// @returns a frame with n samples on each of keys, and a time of n stamps from start
/// for each of groups.
x::telem::Frame timed(
    const std::vector<synnax::channel::Key> &keys,
    const std::vector<std::uint32_t> &groups,
    const size_t n,
    const std::int64_t start = 0
) {
    x::telem::Frame frame;
    for (const auto key: keys) {
        x::telem::Series s(x::telem::FLOAT32_T, n);
        for (size_t i = 0; i < n; i++)
            s.write(static_cast<float>(i));
        frame.emplace(key, std::move(s));
    }
    for (const auto group: groups)
        frame.emplace_time(
            group,
            x::telem::Series::linspace(
                x::telem::Timestamp(start),
                x::telem::Timestamp(start + static_cast<std::int64_t>(n)),
                n
            )
        );
    return frame;
}

/// @returns the time of group in frame, or null when it has none.
const x::telem::GroupTime *time_of(const x::telem::Frame &frame, std::uint32_t group) {
    if (frame.times == nullptr) return nullptr;
    for (const auto &t: *frame.times)
        if (t.group == group) return &t;
    return nullptr;
}

/// @returns the series of key in frame.
const x::telem::Series &series_of(const x::telem::Frame &frame, std::uint32_t key) {
    for (size_t i = 0; i < frame.size(); i++)
        if (frame.channels->at(i) == key) return frame.series->at(i);
    throw std::runtime_error("channel not found");
}

/// @returns an origin for writer with the given time groups, open on bus.
std::shared_ptr<const Origin> open_origin(
    Bus &bus,
    const std::uint64_t writer,
    std::vector<std::vector<synnax::channel::Key>> groups
) {
    auto origin = std::make_shared<const Origin>(writer, std::move(groups));
    bus.open_writer(origin);
    return origin;
}
}

/// @brief it should merge the groups that share an index, through a chain of groups,
/// and keep a group with another index apart.
TEST(MergeGroupsTest, ChainsGroupsThatShareAnIndex) {
    const std::unordered_map<synnax::channel::Key, synnax::channel::Key> indexes{
        {1, 10},
        {2, 20},
        {3, 20},
        {4, 30},
        {5, 40},
    };
    const auto merged = merge_groups(
        {{1, 2}, {3, 4}, {5}},
        [&](const synnax::channel::Key key) { return indexes.at(key); }
    );
    EXPECT_EQ(merged.of, (std::vector<std::uint32_t>{0, 0, 1}));
    EXPECT_EQ(
        merged.indexes,
        (std::vector<std::vector<synnax::channel::Key>>{{10, 20, 30}, {40}})
    );
}

/// @brief it should merge two groups that a later group joins.
TEST(MergeGroupsTest, MergesGroupsThatALaterGroupJoins) {
    const std::unordered_map<synnax::channel::Key, synnax::channel::Key> indexes{
        {1, 10},
        {2, 20},
        {3, 30},
        {4, 10},
        {5, 20},
    };
    const auto merged = merge_groups(
        {{1}, {2}, {3}, {4, 5}},
        [&](const synnax::channel::Key key) { return indexes.at(key); }
    );
    EXPECT_EQ(merged.of, (std::vector<std::uint32_t>{0, 0, 1, 0}));
    EXPECT_EQ(
        merged.indexes,
        (std::vector<std::vector<synnax::channel::Key>>{{10, 20}, {30}})
    );
}

/// @brief it should keep apart the groups whose channels have no known index.
TEST(MergeGroupsTest, KeepsGroupsWithNoIndexApart) {
    const auto merged = merge_groups({{1, 2}, {3}}, [](synnax::channel::Key) {
        return synnax::channel::Key{0};
    });
    EXPECT_EQ(merged.of, (std::vector<std::uint32_t>{0, 1}));
    EXPECT_EQ(merged.indexes, (std::vector<std::vector<synnax::channel::Key>>{{}, {}}));
}

/// @brief it should give a subscription to one channel of a group that channel, its
/// group, the writer, and the time of its group, and no other time.
TEST(BusTest, GivesASubscriberTheTimeOfItsGroupOnly) {
    Bus bus;
    bus.register_channels(unindexed({1, 2, 3}));
    const auto origin = open_origin(bus, 7, {{1, 2}, {3}});
    auto sub = bus.subscribe({1});
    bus.publish(timed({1, 2, 3}, {0, 1}, 2), *origin);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    ASSERT_EQ(*r.channels, (std::vector<std::uint32_t>{1}));
    ASSERT_NE(r.groups, nullptr);
    EXPECT_EQ(*r.groups, (std::vector<std::uint32_t>{0}));
    EXPECT_EQ(r.writer, 7);
    ASSERT_NE(r.times, nullptr);
    ASSERT_EQ(r.times->size(), 1);
    EXPECT_EQ(r.times->at(0).group, 0);
    EXPECT_EQ(r.times->at(0).series.size(), 2);
}

/// @brief it should give each subscription of a grouped frame its own channels and the
/// times of their groups, where the last subscription takes the frame and keeps its
/// channels in place.
TEST(BusTest, GivesEachSubscriberOfAGroupedFrameItsOwnChannels) {
    Bus bus;
    bus.register_channels(unindexed({1, 2, 3}));
    const auto origin = open_origin(bus, 7, {{1, 2}, {3}});
    auto all = bus.subscribe({1, 2, 3});
    auto first = bus.subscribe({1});
    auto last = bus.subscribe({3});
    bus.publish(timed({1, 2, 3}, {0, 1}, 2), *origin);
    x::telem::Frame r;
    ASSERT_TRUE(all->try_pop(r));
    EXPECT_EQ(*r.channels, (std::vector<std::uint32_t>{1, 2, 3}));
    EXPECT_EQ(*r.groups, (std::vector<std::uint32_t>{0, 0, 1}));
    ASSERT_EQ(r.times->size(), 2);
    ASSERT_TRUE(first->try_pop(r));
    EXPECT_EQ(*r.channels, (std::vector<std::uint32_t>{1}));
    ASSERT_EQ(r.times->size(), 1);
    EXPECT_EQ(r.times->at(0).group, 0);
    ASSERT_TRUE(last->try_pop(r));
    EXPECT_EQ(*r.channels, (std::vector<std::uint32_t>{3}));
    EXPECT_EQ(*r.groups, (std::vector<std::uint32_t>{1}));
    EXPECT_EQ(r.writer, 7);
    ASSERT_EQ(r.times->size(), 1);
    EXPECT_EQ(r.times->at(0).group, 1);
    EXPECT_FALSE(all->try_pop(r));
}

/// @brief it should give every series of a group and its time one alignment past the
/// alignment of each of its channels, and start the next frame past it.
TEST(BusTest, GivesAGroupAndItsTimeOneAlignment) {
    Bus bus;
    bus.register_channels(unindexed({1, 2}));
    x::telem::Frame external;
    auto s1 = x::telem::Series(1.0f);
    s1.alignment = x::telem::Alignment(4);
    external.emplace(1, std::move(s1));
    auto s2 = x::telem::Series(1.0f);
    s2.alignment = x::telem::Alignment(9);
    external.emplace(2, std::move(s2));
    bus.advance_alignments(external);
    const auto origin = open_origin(bus, 7, {{1, 2}});
    auto sub = bus.subscribe({1, 2});
    for (const std::uint64_t want: {10, 13}) {
        bus.publish(timed({1, 2}, {0}, 3), *origin);
        x::telem::Frame r;
        ASSERT_TRUE(sub->try_pop(r));
        EXPECT_EQ(series_of(r, 1).alignment.uint64(), want);
        EXPECT_EQ(series_of(r, 2).alignment.uint64(), want);
        ASSERT_NE(time_of(r, 0), nullptr);
        EXPECT_EQ(time_of(r, 0)->series.alignment.uint64(), want);
    }
}

/// @brief it should never give two writers that publish one channel from two threads
/// overlapping alignments.
TEST(BusTest, NeverOverlapsTheAlignmentsOfTwoWriters) {
    Bus bus;
    bus.register_channels(unindexed({1}));
    const auto first = open_origin(bus, 1, {{1}});
    const auto second = open_origin(bus, 2, {{1}});
    auto sub = bus.subscribe({1});
    constexpr int frames = 200;
    constexpr size_t n = 3;
    std::latch start(2);
    const auto publish = [&](const Origin &origin) {
        start.arrive_and_wait();
        for (int i = 0; i < frames; i++)
            bus.publish(timed({1}, {0}, n), origin);
    };
    std::thread a(publish, std::cref(*first));
    std::thread b(publish, std::cref(*second));
    a.join();
    b.join();
    std::vector<std::uint64_t> starts;
    x::telem::Frame r;
    while (sub->try_pop(r))
        starts.push_back(r.series->at(0).alignment.uint64());
    ASSERT_EQ(starts.size(), 2 * frames);
    std::ranges::sort(starts);
    for (size_t i = 1; i < starts.size(); i++)
        ASSERT_GE(starts[i], starts[i - 1] + n) << "at " << i;
}

/// @brief it should give a grouped frame that waited more than 5 s the time it was
/// published, on the copy and on the moved frame, and keep the time of the group apart
/// from that time.
TEST(BusTest, GivesAGroupedFrameThatWaitedItsPublishTime) {
    Bus bus;
    bus.register_channels({index_channel(10), on_index(1, 10)});
    const auto origin = open_origin(bus, 7, {{1}});
    auto copied = bus.subscribe({1});
    auto moved = bus.subscribe({1});
    const auto before = std::chrono::steady_clock::now();
    bus.publish(timed({1}, {0}, 1, 100), *origin);
    const auto after = std::chrono::steady_clock::now();
    std::this_thread::sleep_for(std::chrono::milliseconds(5100));
    for (const auto &sub: {copied, moved}) {
        x::telem::Frame r;
        std::chrono::steady_clock::time_point at;
        ASSERT_TRUE(sub->try_pop(r, at));
        EXPECT_GE(at, before);
        EXPECT_LE(at, after);
        EXPECT_GT(std::chrono::steady_clock::now() - at, std::chrono::seconds(5));
        ASSERT_NE(time_of(r, 0), nullptr);
        EXPECT_EQ(
            time_of(r, 0)->series.at<x::telem::Timestamp>(0),
            x::telem::Timestamp(100)
        );
    }
}

/// @brief it should show the time of a group over two indexes under each index key,
/// with the alignment of the group and the clock of the index.
TEST(BusTest, ShowsTheTimeOfAGroupUnderEachOfItsIndexes) {
    Bus bus;
    bus.register_channels(
        {index_channel(10), index_channel(20), on_index(1, 10), on_index(2, 20)}
    );
    const auto origin = open_origin(bus, 7, {{1, 2}});
    auto indexes = bus.subscribe({10, 20});
    auto data = bus.subscribe({1});
    bus.publish(timed({1, 2}, {0}, 2, 100), *origin);
    x::telem::Frame r;
    ASSERT_TRUE(indexes->try_pop(r));
    ASSERT_EQ(r.size(), 2);
    for (const synnax::channel::Key index: {10, 20}) {
        const auto &s = series_of(r, index);
        EXPECT_EQ(s.clock, index);
        EXPECT_EQ(s.alignment.uint64(), 0);
        EXPECT_EQ(s.at<x::telem::Timestamp>(0), x::telem::Timestamp(100));
        EXPECT_EQ(s.at<x::telem::Timestamp>(1), x::telem::Timestamp(101));
    }
    EXPECT_EQ(time_of(r, 0), nullptr);
    ASSERT_TRUE(data->try_pop(r));
    EXPECT_EQ(*r.channels, (std::vector<std::uint32_t>{1}));
    ASSERT_NE(time_of(r, 0), nullptr);
    EXPECT_EQ(time_of(r, 0)->series.clock, 10);
}

/// @brief it should share one counter between groups that chain through shared
/// indexes, and keep the declared position of each series and time.
TEST(BusTest, MergesChainedGroupsAndKeepsTheirPositions) {
    Bus bus;
    bus.register_channels(
        {on_index(1, 10), on_index(2, 20), on_index(3, 20), on_index(4, 30)}
    );
    const auto origin = open_origin(bus, 7, {{1, 2}, {3, 4}});
    auto sub = bus.subscribe({1, 2, 3, 4, 10, 20, 30});
    bus.publish(timed({1, 2}, {0}, 2), *origin);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(
        *r.groups,
        (std::vector<std::uint32_t>{
            0,
            0,
            x::telem::NO_GROUP,
            x::telem::NO_GROUP,
            x::telem::NO_GROUP
        })
    );
    EXPECT_EQ(*r.channels, (std::vector<std::uint32_t>{1, 2, 10, 20, 30}));
    bus.publish(timed({3, 4}, {1}, 2), *origin);
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(*r.channels, (std::vector<std::uint32_t>{3, 4, 10, 20, 30}));
    EXPECT_EQ(
        (std::vector<std::uint32_t>{r.groups->at(0), r.groups->at(1)}),
        (std::vector<std::uint32_t>{1, 1})
    );
    for (const auto &s: *r.series)
        EXPECT_EQ(s.alignment.uint64(), 2);
    ASSERT_NE(time_of(r, 1), nullptr);
    EXPECT_EQ(time_of(r, 1)->series.alignment.uint64(), 2);
}

/// @brief it should show the time of a group under its index once the channel records
/// arrive after the open.
TEST(BusTest, ShowsIndexTimesOnceRecordsArriveAfterTheOpen) {
    Bus bus;
    bus.register_keys({1});
    const auto origin = open_origin(bus, 7, {{1}});
    auto index = bus.subscribe({10});
    auto data = bus.subscribe({1});
    bus.publish(timed({1}, {0}, 2), *origin);
    x::telem::Frame r;
    ASSERT_FALSE(index->try_pop(r));
    ASSERT_TRUE(data->try_pop(r));
    EXPECT_EQ(r.series->at(0).clock, 0);
    bus.register_channels({on_index(1, 10)});
    bus.publish(timed({1}, {0}, 2), *origin);
    ASSERT_TRUE(index->try_pop(r));
    EXPECT_EQ(*r.channels, (std::vector<std::uint32_t>{10}));
    EXPECT_EQ(r.series->at(0).alignment.uint64(), 2);
    ASSERT_TRUE(data->try_pop(r));
    EXPECT_EQ(r.series->at(0).clock, 10);
}

/// @brief it should join the counters of groups that the channel records merge after
/// the open, so the merged group starts past both.
TEST(BusTest, JoinsTheCountersOfGroupsThatRecordsMerge) {
    Bus bus;
    bus.register_keys({1, 2});
    const auto origin = open_origin(bus, 7, {{1}, {2}});
    auto sub = bus.subscribe({1, 2});
    bus.publish(timed({1}, {0}, 4), *origin);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    bus.register_channels({on_index(1, 10), on_index(2, 10)});
    bus.publish(timed({2}, {1}, 2), *origin);
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(r.series->at(0).alignment.uint64(), 4);
}

/// @brief it should give a group with no index channel its time and an alignment
/// before the Core gives any channel record.
TEST(BusTest, PublishesAGroupWithNoIndexBeforeAnyRecord) {
    Bus bus;
    bus.register_keys({1});
    const auto origin = open_origin(bus, 7, {{1}});
    auto sub = bus.subscribe({1});
    for (const std::uint64_t want: {0, 2}) {
        bus.publish(timed({1}, {0}, 2), *origin);
        x::telem::Frame r;
        ASSERT_TRUE(sub->try_pop(r));
        EXPECT_EQ(r.series->at(0).alignment.uint64(), want);
        EXPECT_EQ(r.series->at(0).clock, 0);
        ASSERT_NE(time_of(r, 0), nullptr);
        EXPECT_EQ(time_of(r, 0)->series.alignment.uint64(), want);
        EXPECT_EQ(time_of(r, 0)->series.clock, 0);
    }
}

/// @brief it should give the frame of a closed writer alignments past the alignments
/// of its channels, and make no counter for it.
TEST(BusTest, MakesNoCounterForAFrameAfterItsWriterCloses) {
    Bus bus;
    bus.register_channels(unindexed({1}));
    const auto origin = open_origin(bus, 7, {{1}});
    ASSERT_EQ(bus.counted_writers(), 1);
    auto sub = bus.subscribe({1});
    bus.publish(timed({1}, {0}, 2), *origin);
    bus.close_writer(7);
    ASSERT_EQ(bus.counted_writers(), 0);
    bus.publish(timed({1}, {0}, 2), *origin);
    ASSERT_EQ(bus.counted_writers(), 0);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(r.series->at(0).alignment.uint64(), 2);
    EXPECT_EQ(time_of(r, 0)->series.alignment.uint64(), 2);
}

/// @brief it should start the next writer of a channel past the alignments that a
/// closed writer gave.
TEST(BusTest, StartsTheNextWriterPastAClosedWriter) {
    Bus bus;
    bus.register_channels(unindexed({1}));
    const auto first = open_origin(bus, 7, {{1}});
    auto sub = bus.subscribe({1});
    bus.publish(timed({1}, {0}, 5), *first);
    bus.close_writer(7);
    const auto second = open_origin(bus, 8, {{1}});
    bus.publish(timed({1}, {0}, 1), *second);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(r.writer, 8);
    EXPECT_EQ(r.series->at(0).alignment.uint64(), 5);
}

/// @brief it should keep the counter of its channel for a series with no group.
TEST(BusTest, KeepsTheCounterOfTheChannelForASeriesWithNoGroup) {
    Bus bus;
    bus.register_channels(unindexed({1, 9}));
    const auto origin = open_origin(bus, 7, {{1}});
    auto sub = bus.subscribe({9});
    for (const std::uint64_t want: {0, 1}) {
        auto frame = timed({1}, {0}, 4);
        frame.emplace(9, x::telem::Series(1.0f));
        bus.publish(frame, *origin);
        x::telem::Frame r;
        ASSERT_TRUE(sub->try_pop(r));
        EXPECT_EQ(*r.groups, (std::vector<std::uint32_t>{x::telem::NO_GROUP}));
        EXPECT_EQ(r.series->at(0).alignment.uint64(), want);
        EXPECT_TRUE(r.times == nullptr || r.times->empty());
    }
}

/// @brief it should give the series of a channel with an index that index as clock,
/// one with no index zero, and each time the index of its group.
TEST(BusTest, StampsTheClockOfEachSeriesAndTime) {
    Bus bus;
    bus.register_channels({index_channel(10), on_index(1, 10), on_index(2, 0)});
    const auto origin = open_origin(bus, 7, {{1}, {2}});
    auto sub = bus.subscribe({1, 2});
    bus.publish(timed({1, 2}, {0, 1}, 2), *origin);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(series_of(r, 1).clock, 10);
    EXPECT_EQ(series_of(r, 2).clock, 0);
    EXPECT_EQ(time_of(r, 0)->series.clock, 10);
    EXPECT_EQ(time_of(r, 1)->series.clock, 0);
}

/// @brief it should set the writer on a frame of a writer with no time groups and keep
/// the counter of each channel.
TEST(BusTest, SetsTheWriterOfAFrameWithNoTimeGroups) {
    Bus bus;
    bus.register_channels(unindexed({1}));
    const auto origin = open_origin(bus, 7, {});
    ASSERT_EQ(bus.counted_writers(), 0);
    auto sub = bus.subscribe({1});
    bus.publish(frame_of(1.0f), *origin);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(r.writer, 7);
    EXPECT_EQ(r.groups, nullptr);
}

TEST(BusTest, PublishNoSubscribers) {
    Bus bus;
    auto frame = frame_of(1.0f);
    bus.publish(frame);
}

TEST(BusTest, SingleSubscriber) {
    Bus bus;
    auto sub = bus.subscribe({1, 2});
    auto frame = frame_of(42.0f);
    bus.publish(frame);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 1);
}

TEST(BusTest, MultipleSubscribers) {
    Bus bus;
    auto sub1 = bus.subscribe({1});
    auto sub2 = bus.subscribe({1});
    auto frame = frame_of(1.0f);
    bus.publish(frame);
    x::telem::Frame r1, r2;
    ASSERT_TRUE(sub1->try_pop(r1));
    ASSERT_TRUE(sub2->try_pop(r2));
}

TEST(BusTest, SubscriberKeyFiltering) {
    Bus bus;
    auto sub = bus.subscribe({2});
    auto frame = frame_of(1.0f);
    bus.publish(frame);
    x::telem::Frame received;
    ASSERT_FALSE(sub->try_pop(received));
}

TEST(BusTest, Unsubscribe) {
    Bus bus;
    auto sub = bus.subscribe({1});
    bus.unsubscribe(*sub);
    auto frame = frame_of(1.0f);
    bus.publish(frame);
    x::telem::Frame received;
    ASSERT_FALSE(sub->try_pop(received));
}

TEST(BusTest, DestroyedSubscriptionExpires) {
    Bus bus;
    { auto sub = bus.subscribe({1}); }
    auto frame = frame_of(1.0f);
    bus.publish(frame);
}

TEST(BusTest, DestroyedSubscriptionDoesNotReceive) {
    Bus bus;
    auto sub1 = bus.subscribe({1});
    auto sub2 = bus.subscribe({1});
    sub1.reset();
    auto frame = frame_of(1.0f);
    bus.publish(frame);
    x::telem::Frame received;
    ASSERT_TRUE(sub2->try_pop(received));
    ASSERT_EQ(received.size(), 1);
}

TEST(BusTest, DeepCopyIsolation) {
    Bus bus;
    auto sub = bus.subscribe({1});
    auto frame = frame_of(42.0f);
    bus.publish(frame);
    frame.clear();
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 1);
}

TEST(BusTest, MultipleFramesQueue) {
    Bus bus;
    auto sub = bus.subscribe({1});
    for (int i = 0; i < 3; i++) {
        auto frame = frame_of(static_cast<float>(i));
        bus.publish(frame);
    }
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    ASSERT_TRUE(sub->try_pop(r));
    ASSERT_TRUE(sub->try_pop(r));
    ASSERT_FALSE(sub->try_pop(r));
}

TEST(BusTest, BlockingPop) {
    Bus bus;
    auto sub = bus.subscribe({1});
    std::thread publisher([&bus] {
        std::this_thread::sleep_for(std::chrono::milliseconds(10));
        auto frame = frame_of(99.0f);
        bus.publish(frame);
    });
    x::telem::Frame received;
    ASSERT_TRUE(sub->pop(received));
    ASSERT_EQ(received.size(), 1);
    publisher.join();
}

TEST(BusTest, CloseUnblocksPop) {
    Bus bus;
    auto sub = bus.subscribe({1});
    std::thread closer([&sub] {
        std::this_thread::sleep_for(std::chrono::milliseconds(10));
        sub->close();
    });
    x::telem::Frame received;
    ASSERT_FALSE(sub->pop(received));
    closer.join();
}

/// @brief it should wake a pop that is about to wait when the subscription closes.
TEST(BusTest, CloseNeverLosesWakeupOfPop) {
    constexpr int iterations = 20000;
    std::vector<std::unique_ptr<Subscription>> subs;
    subs.reserve(iterations);
    for (int i = 0; i < iterations; i++)
        subs.push_back(
            std::make_unique<Subscription>(std::vector<synnax::channel::Key>{1})
        );
    std::atomic<int> started{0};
    std::atomic<int> returned{0};
    std::thread popper([&] {
        for (int i = 0; i < iterations; i++) {
            while (started.load() <= i)
                std::this_thread::yield();
            x::telem::Frame received;
            subs[i]->pop(received);
            returned.store(i + 1);
        }
    });
    int missed_at = -1;
    for (int i = 0; i < iterations && missed_at < 0; i++) {
        started.store(i + 1);
        subs[i]->close();
        const auto deadline = std::chrono::steady_clock::now() +
                              std::chrono::seconds(2);
        while (returned.load() <= i && std::chrono::steady_clock::now() < deadline)
            std::this_thread::yield();
        if (returned.load() <= i) missed_at = i;
    }
    if (missed_at >= 0) {
        subs[missed_at]->push(x::telem::Frame{});
        for (int i = missed_at + 1; i < iterations; i++)
            subs[i]->close();
        started.store(iterations);
    }
    popper.join();
    ASSERT_EQ(missed_at, -1) << "pop missed close at iteration " << missed_at;
}

TEST(BusTest, SingleDeliveryPerPublish) {
    Bus bus;
    auto sub = bus.subscribe({1, 2});
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(2.0)));
    bus.publish(frame);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_FALSE(sub->try_pop(received));
}

TEST(BusTest, ExpiredEntriesSweptOnPublish) {
    Bus bus;
    auto sub1 = bus.subscribe({1});
    auto sub2 = bus.subscribe({1});
    sub1.reset();
    auto frame = frame_of(1.0f);
    bus.publish(frame);
    x::telem::Frame received;
    ASSERT_TRUE(sub2->try_pop(received));
    ASSERT_EQ(received.size(), 1);
    sub2.reset();
    bus.publish(frame);
}

TEST(BusTest, DeliveredFrameContainsOnlySubscribedChannels) {
    Bus bus;
    auto sub = bus.subscribe({1, 3});
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(10.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(20.0)));
    frame.emplace(3, x::telem::Series(static_cast<float>(30.0)));
    bus.publish(frame);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 2);
    ASSERT_EQ(received.at<float>(1, 0), 10.0f);
    ASSERT_EQ(received.at<float>(3, 0), 30.0f);
}

TEST(BusTest, DeliveredFramePassthroughWhenAllChannelsMatch) {
    Bus bus;
    auto sub = bus.subscribe({1, 2});
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(10.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(20.0)));
    bus.publish(frame);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 2);
}

TEST(BusTest, DeliveredFrameFiltersExtraChannelsMultipleSubscribers) {
    Bus bus;
    auto sub1 = bus.subscribe({1});
    auto sub2 = bus.subscribe({2});
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(10.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(20.0)));
    frame.emplace(3, x::telem::Series(static_cast<float>(30.0)));
    bus.publish(frame);
    x::telem::Frame r1, r2;
    ASSERT_TRUE(sub1->try_pop(r1));
    ASSERT_EQ(r1.size(), 1);
    ASSERT_EQ(r1.at<float>(1, 0), 10.0f);
    ASSERT_TRUE(sub2->try_pop(r2));
    ASSERT_EQ(r2.size(), 1);
    ASSERT_EQ(r2.at<float>(2, 0), 20.0f);
}

TEST(BusTest, PublishAssignsIncreasingAlignmentPerChannel) {
    Bus bus;
    bus.register_channels(unindexed({1, 2}));
    auto sub = bus.subscribe({1, 2});
    for (int i = 0; i < 3; i++) {
        x::telem::Frame frame;
        frame.emplace(1, x::telem::Series(static_cast<float>(i)));
        frame.emplace(2, x::telem::Series(static_cast<float>(i)));
        bus.publish(frame);
    }
    uint64_t prev_1 = 0, prev_2 = 0;
    bool first = true;
    for (int i = 0; i < 3; i++) {
        x::telem::Frame r;
        ASSERT_TRUE(sub->try_pop(r));
        ASSERT_EQ(r.size(), 2);
        auto a1 = r.series->at(0).alignment.uint64();
        auto a2 = r.series->at(1).alignment.uint64();
        if (!first) {
            EXPECT_GT(a1, prev_1) << "channel 1 alignment did not increase at i=" << i;
            EXPECT_GT(a2, prev_2) << "channel 2 alignment did not increase at i=" << i;
        }
        prev_1 = a1;
        prev_2 = a2;
        first = false;
    }
}

TEST(BusTest, PublishAlignmentAdvancesBySeriesSize) {
    Bus bus;
    bus.register_channels(unindexed({1}));
    auto sub = bus.subscribe({1});
    auto multi = x::telem::Series(x::telem::FLOAT32_T, 3);
    multi.write(1.0f);
    multi.write(2.0f);
    multi.write(3.0f);
    x::telem::Frame frame;
    frame.emplace(1, std::move(multi));
    bus.publish(frame);

    x::telem::Frame r1;
    ASSERT_TRUE(sub->try_pop(r1));
    auto first_alignment = r1.series->at(0).alignment.uint64();

    x::telem::Frame frame2;
    frame2.emplace(1, x::telem::Series(static_cast<float>(4.0)));
    bus.publish(frame2);

    x::telem::Frame r2;
    ASSERT_TRUE(sub->try_pop(r2));
    EXPECT_GE(r2.series->at(0).alignment.uint64(), first_alignment + 3);
}

TEST(BusTest, PublishAlignmentUnregisteredChannelLeftAtZero) {
    Bus bus;
    auto sub = bus.subscribe({1});
    auto frame = frame_of(1.0f);
    bus.publish(frame);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(r.series->at(0).alignment.uint64(), 0);
}

/// @brief it should give each series the clock of its channel, and zero to a channel
/// that was not registered.
TEST(BusTest, PublishStampsTheClockOfEachChannel) {
    Bus bus;
    synnax::channel::Channel index;
    index.key = 1;
    index.is_index = true;
    synnax::channel::Channel data;
    data.key = 2;
    data.index = 1;
    bus.register_channels({index, data});
    auto sub = bus.subscribe({1, 2, 3});
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(1.0f));
    frame.emplace(2, x::telem::Series(1.0f));
    frame.emplace(3, x::telem::Series(1.0f));
    bus.publish(frame);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(r.series->at(0).clock, 1);
    EXPECT_EQ(r.series->at(1).clock, 1);
    EXPECT_EQ(r.series->at(2).clock, 0);
}

/// @brief it should keep a channel's alignment and take its new clock when the channel
/// registers again.
TEST(BusTest, RegisterAgainKeepsAlignmentAndTakesTheNewClock) {
    Bus bus;
    synnax::channel::Channel data;
    data.key = 2;
    data.index = 1;
    bus.register_channels({data});
    auto sub = bus.subscribe({2});
    x::telem::Frame frame;
    frame.emplace(2, x::telem::Series(1.0f));
    bus.publish(frame);
    data.index = 5;
    bus.register_channels({data});
    bus.publish(frame);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(r.series->at(0).clock, 1);
    ASSERT_TRUE(sub->try_pop(r));
    EXPECT_EQ(r.series->at(0).alignment.uint64(), 1);
    EXPECT_EQ(r.series->at(0).clock, 5);
}

TEST(BusTest, ConcurrentPublishAndSubscribeLifecycle) {
    Bus bus;
    bus.register_channels(unindexed({1, 2, 3}));
    auto persistent_sub = bus.subscribe({1, 2, 3});
    constexpr int num_publishers = 4;
    constexpr int num_subscribers = 4;
    constexpr int frames_per_publisher = 50;
    std::vector<std::thread> threads;
    threads.reserve(num_publishers);
    for (int p = 0; p < num_publishers; p++) {
        threads.emplace_back([&bus] {
            for (int i = 0; i < frames_per_publisher; i++) {
                x::telem::Frame frame;
                frame.emplace(1, x::telem::Series(static_cast<float>(i)));
                frame.emplace(2, x::telem::Series(static_cast<float>(i)));
                bus.publish(frame);
            }
        });
    }
    for (int s = 0; s < num_subscribers; s++) {
        threads.emplace_back([&bus] {
            auto sub = bus.subscribe({1});
            for (int i = 0; i < 10; i++) {
                x::telem::Frame r;
                sub->try_pop(r);
                std::this_thread::sleep_for(std::chrono::microseconds(100));
            }
            bus.unsubscribe(*sub);
        });
    }
    for (auto &t: threads)
        t.join();
    int received = 0;
    x::telem::Frame r;
    while (persistent_sub->try_pop(r))
        received++;
    ASSERT_EQ(received, num_publishers * frames_per_publisher);
}

TEST(BusTest, AdvanceAlignmentUpdatesCounter) {
    Bus bus;
    bus.register_channels(unindexed({1}));
    auto sub = bus.subscribe({1});

    x::telem::Frame external;
    auto s = x::telem::Series(static_cast<float>(1.0));
    s.alignment = x::telem::Alignment(500);
    external.emplace(1, std::move(s));
    bus.advance_alignments(external);

    auto frame = frame_of(2.0f);
    bus.publish(frame);

    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    EXPECT_GE(received.series->at(0).alignment.uint64(), 501);
}

TEST(BusTest, AdvanceAlignmentDoesNotDecrease) {
    Bus bus;
    bus.register_channels(unindexed({1}));
    auto sub = bus.subscribe({1});

    auto multi = x::telem::Series(x::telem::FLOAT32_T, 100);
    for (int i = 0; i < 100; i++)
        multi.write(static_cast<float>(i));
    x::telem::Frame big;
    big.emplace(1, std::move(multi));
    bus.publish(big);
    x::telem::Frame r1;
    ASSERT_TRUE(sub->try_pop(r1));
    auto after_publish = r1.series->at(0).alignment.uint64();

    x::telem::Frame external;
    auto s = x::telem::Series(static_cast<float>(1.0));
    s.alignment = x::telem::Alignment(5);
    external.emplace(1, std::move(s));
    bus.advance_alignments(external);

    x::telem::Frame frame2;
    frame2.emplace(1, x::telem::Series(static_cast<float>(3.0)));
    bus.publish(frame2);
    x::telem::Frame r2;
    ASSERT_TRUE(sub->try_pop(r2));
    EXPECT_GE(r2.series->at(0).alignment.uint64(), after_publish + 100);
}

TEST(BusTest, AdvanceAlignmentSkipsUnregisteredChannels) {
    Bus bus;
    bus.register_channels(unindexed({1}));

    x::telem::Frame external;
    auto s = x::telem::Series(static_cast<float>(1.0));
    s.alignment = x::telem::Alignment(999);
    external.emplace(99, std::move(s));
    bus.advance_alignments(external);
}

TEST(BusTest, AdvanceAlignmentConcurrentWithPublish) {
    Bus bus;
    bus.register_channels(unindexed({1}));
    auto sub = bus.subscribe({1});

    constexpr int iterations = 200;
    std::thread advancer([&bus] {
        for (int i = 0; i < iterations; i++) {
            x::telem::Frame ext;
            auto s = x::telem::Series(static_cast<float>(1.0));
            s.alignment = x::telem::Alignment(static_cast<uint64_t>(i) * 10);
            ext.emplace(1, std::move(s));
            bus.advance_alignments(ext);
        }
    });
    std::thread publisher([&bus] {
        for (int i = 0; i < iterations; i++) {
            auto frame = frame_of(static_cast<float>(i));
            bus.publish(frame);
        }
    });
    advancer.join();
    publisher.join();

    uint64_t prev = 0;
    x::telem::Frame r;
    while (sub->try_pop(r)) {
        auto a = r.series->at(0).alignment.uint64();
        EXPECT_GE(a, prev) << "alignment decreased: " << a << " < " << prev;
        prev = a;
    }
}

TEST(SubscriptionTest, Empty) {
    Subscription sub({1});
    ASSERT_TRUE(sub.empty());
    sub.push(x::telem::Frame());
    ASSERT_FALSE(sub.empty());
    x::telem::Frame out;
    sub.try_pop(out);
    ASSERT_TRUE(sub.empty());
}

TEST(SubscriptionTest, DropsOldestWhenFull) {
    Subscription sub({1}, 3);
    for (int i = 0; i < 5; i++) {
        auto frame = frame_of(static_cast<float>(i));
        sub.push(std::move(frame));
    }
    x::telem::Frame r;
    ASSERT_TRUE(sub.try_pop(r));
    ASSERT_EQ(r.at<float>(1, 0), 2.0f);
    ASSERT_TRUE(sub.try_pop(r));
    ASSERT_EQ(r.at<float>(1, 0), 3.0f);
    ASSERT_TRUE(sub.try_pop(r));
    ASSERT_EQ(r.at<float>(1, 0), 4.0f);
    ASSERT_FALSE(sub.try_pop(r));
}

TEST(SubscriptionTest, QueueStaysAtCapacity) {
    Subscription sub({1}, 3);
    for (int i = 0; i < 100; i++) {
        auto frame = frame_of(static_cast<float>(i));
        sub.push(std::move(frame));
    }
    int count = 0;
    x::telem::Frame r;
    while (sub.try_pop(r))
        count++;
    ASSERT_EQ(count, 3);
}
/// @brief it should stamp the clock on the part of a frame that a subscriber takes.
TEST(BusTest, PublishStampsTheClockOnThePartOfAFrameASubscriberTakes) {
    Bus bus;
    synnax::channel::Channel index;
    index.key = 1;
    index.is_index = true;
    synnax::channel::Channel data;
    data.key = 2;
    data.index = 1;
    bus.register_channels({index, data});
    auto sub = bus.subscribe({2});
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(1.0f));
    frame.emplace(2, x::telem::Series(1.0f));
    bus.publish(frame);
    x::telem::Frame r;
    ASSERT_TRUE(sub->try_pop(r));
    ASSERT_EQ(r.size(), 1);
    EXPECT_EQ(r.series->at(0).clock, 1);
}
}
