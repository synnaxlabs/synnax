// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <functional>
#include <memory>
#include <optional>
#include <string>
#include <unordered_set>
#include <vector>

#include "gtest/gtest.h"

#include "driver/control/state.h"

namespace driver::control {
const x::control::Subject ARC{.key = "arc-1", .name = "arc"};
const x::control::Subject OPERATOR{.key = "op-1", .name = "operator"};

void acquire(
    States &states,
    const x::control::Subject &subject,
    const x::control::Authority authority
) {
    states.apply(
        x::control::Update<synnax::channel::Key>{
            .transfers = {{
                .from = std::nullopt,
                .to = x::control::State<synnax::channel::Key>{
                    .subject = subject,
                    .resource = 1,
                    .authority = authority
                },
            }}
        }
    );
}

/// @brief returns a reconnect that adds name to calls and returns connected.
std::function<bool()> record(
    std::vector<std::string> &calls,
    const std::string &name,
    const bool connected = true
) {
    return [&calls, name, connected] {
        calls.emplace_back(name);
        return connected;
    };
}

TEST(StatesTest, AuthorizedWhenNoState) {
    States states;
    ASSERT_TRUE(states.is_authorized(1, ARC));
}

TEST(StatesTest, AcquireTransfer) {
    States states;
    acquire(states, ARC, 200);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ReleaseTransfer) {
    States states;
    acquire(states, ARC, 200);
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
    states.apply(
        x::control::Update<synnax::channel::Key>{
            .transfers = {{
                .from = x::control::State<
                    synnax::channel::
                        Key>{.subject = ARC, .resource = 1, .authority = 200},
                .to = std::nullopt,
            }}
        }
    );
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, HandoffTransfer) {
    States states;
    acquire(states, ARC, 200);
    states.apply(
        x::control::Update<synnax::channel::Key>{
            .transfers = {{
                .from = x::control::State<
                    synnax::channel::
                        Key>{.subject = ARC, .resource = 1, .authority = 200},
                .to = x::control::State<synnax::channel::Key>{
                    .subject = OPERATOR,
                    .resource = 1,
                    .authority = 250
                },
            }}
        }
    );
    ASSERT_FALSE(states.is_authorized(1, ARC));
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

/// @brief it should know the Core's holder as the local writer of the same task, by the
/// source of the subject and not by its key.
TEST(StatesTest, KnowsATaskByItsSource) {
    const x::control::WriterSubject writer{
        .name = "arc",
        .source = x::control::Reference{.type = "task", .key = "arc-1"},
    };
    const x::control::Subject on_core{
        .key = "made by the Core",
        .name = "arc",
        .source = writer.source,
        .owner = x::control::Reference{.type = "rack", .key = "1"},
    };
    const auto local = local_subject(writer);
    EXPECT_EQ(local.key, "arc-1");
    States streamed;
    acquire(streamed, on_core, 200);
    EXPECT_TRUE(streamed.is_authorized(1, local));
    EXPECT_FALSE(streamed.is_authorized(1, OPERATOR));
    States read;
    read.set({{.subject = on_core, .resource = 1, .authority = 200}});
    EXPECT_TRUE(read.is_authorized(1, local));
    EXPECT_FALSE(read.is_authorized(1, OPERATOR));
}

/// @brief it should tell two schematics of the same source apart by their keys.
TEST(StatesTest, KnowsAnyOtherSubjectByItsKey) {
    const x::control::Reference sheet{.type = "schematic", .key = "sheet"};
    const x::control::Subject first{.key = "1", .name = "Sheet", .source = sheet};
    const x::control::Subject second{.key = "2", .name = "Sheet", .source = sheet};
    States states;
    acquire(states, first, 200);
    EXPECT_TRUE(states.is_authorized(1, first));
    EXPECT_FALSE(states.is_authorized(1, second));
}

TEST(StatesTest, FilterKeepsAuthorized) {
    States states;
    acquire(states, ARC, 200);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(99.0)));
    auto filtered = states.filter(frame, ARC);
    ASSERT_EQ(filtered.size(), 2);
}

TEST(StatesTest, FilterRemovesUnauthorized) {
    States states;
    acquire(states, OPERATOR, 250);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(99.0)));
    auto filtered = states.filter(frame, ARC);
    ASSERT_EQ(filtered.size(), 1);
}

TEST(StatesTest, FilterAllUnauthorized) {
    States states;
    acquire(states, OPERATOR, 250);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    auto filtered = states.filter(frame, ARC);
    ASSERT_TRUE(filtered.empty());
}

TEST(StatesTest, ApplyIncreaseUpdatesState) {
    States states;
    states.set_authority(ARC, 1, 1, 200);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ApplyIncreaseOverridesLowerAuthority) {
    States states;
    states.set_authority(ARC, 1, 1, 100);
    states.set_authority(OPERATOR, 2, 1, 200);
    ASSERT_FALSE(states.is_authorized(1, ARC));
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ApplyIncreaseIgnoresEqualAuthority) {
    States states;
    states.set_authority(ARC, 1, 1, 200);
    states.set_authority(OPERATOR, 2, 1, 200);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ApplyIncreaseIgnoresLowerAuthority) {
    States states;
    states.set_authority(ARC, 1, 1, 200);
    states.set_authority(OPERATOR, 2, 1, 100);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, AllAuthorizedWhenNoState) {
    States states;
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(2.0)));
    ASSERT_TRUE(states.all_authorized(frame, ARC));
}

TEST(StatesTest, AllAuthorizedWhenSubjectHoldsAll) {
    States states;
    states.set_authority(ARC, 1, 1, 200);
    states.set_authority(ARC, 1, 2, 200);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(2.0)));
    ASSERT_TRUE(states.all_authorized(frame, ARC));
}

TEST(StatesTest, AllAuthorizedFalseWhenOneUnauthorized) {
    States states;
    states.set_authority(ARC, 1, 1, 200);
    states.set_authority(OPERATOR, 2, 2, 200);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(2.0)));
    ASSERT_FALSE(states.all_authorized(frame, ARC));
}

TEST(StatesTest, ApplyFromSeriesAcquire) {
    States states;
    const std::string json =
        R"({"transfers":[{"to":{"resource":1,"subject":{"key":"arc-1","name":"arc"},"authority":200}}]})";
    auto series = x::telem::Series(std::vector<std::string>{json}, x::telem::JSON_T);
    states.apply(series);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ApplyFromSeriesRelease) {
    States states;
    states.set({{.subject = ARC, .resource = 1, .authority = 200}});
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
    const std::string json =
        R"({"transfers":[{"from":{"resource":1,"subject":{"key":"arc-1","name":"arc"},"authority":200},"to":null}]})";
    auto series = x::telem::Series(std::vector<std::string>{json}, x::telem::JSON_T);
    states.apply(series);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ApplyFromSeriesIgnoresInvalidJson) {
    States states;
    auto series = x::telem::Series(
        std::vector<std::string>{"not valid json"},
        x::telem::JSON_T
    );
    states.apply(series);
    ASSERT_TRUE(states.is_authorized(1, ARC));
}

TEST(StatesTest, ApplyFromSeriesIgnoresNonJSONType) {
    States states;
    states.set_authority(ARC, 1, 1, 200);
    auto series = x::telem::Series(std::vector<float>{1.0f});
    states.apply(series);
    ASSERT_TRUE(states.is_authorized(1, ARC));
}

TEST(StatesTest, SetReplacesTheMirror) {
    States states;
    states.set({
        x::control::State<synnax::channel::Key>{
            .subject = ARC,
            .resource = 1,
            .authority = 200,
        },
    });
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
    states.set({
        x::control::State<synnax::channel::Key>{
            .subject = OPERATOR,
            .resource = 2,
            .authority = 200,
        },
    });
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(2, ARC));
    ASSERT_TRUE(states.is_authorized(2, OPERATOR));
}

TEST(StatesTest, SetWithNoStatesClearsTheMirror) {
    States states;
    states.set({
        x::control::State<synnax::channel::Key>{
            .subject = ARC,
            .resource = 1,
            .authority = 200,
        },
    });
    states.set({});
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ApplyFromSeriesMultipleUpdates) {
    States states;
    const std::string json1 =
        R"({"transfers":[{"to":{"resource":1,"subject":{"key":"arc-1","name":"arc"},"authority":200}}]})";
    const std::string json2 =
        R"({"transfers":[{"to":{"resource":2,"subject":{"key":"op-1","name":"operator"},"authority":250}}]})";
    auto series = x::telem::Series(
        std::vector<std::string>{json1, json2},
        x::telem::JSON_T
    );
    states.apply(series);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_TRUE(states.is_authorized(2, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(2, ARC));
}

namespace {
/// @brief returns a frame of one sample on channel 1.
x::telem::Frame sample(const double v) {
    return x::telem::Frame(1, x::telem::Series(v));
}

/// @returns a frame of writer 7 as the bus sees it: channel 1 and 2 in group 0, channel
/// 3 in group 1, and the time of each group.
x::telem::Frame grouped() {
    x::telem::Frame fr;
    fr.writer = 7;
    fr.groups = std::make_unique<std::vector<std::uint32_t>>();
    for (const synnax::channel::Key key: {1, 2, 3})
        fr.emplace(key, x::telem::Series(1.0));
    *fr.groups = {0, 0, 1};
    fr.emplace_time(0, x::telem::Series(x::telem::Timestamp(10)));
    fr.emplace_time(1, x::telem::Series(x::telem::Timestamp(20)));
    return fr;
}

/// @returns the groups of the times of fr, in order.
std::vector<std::uint32_t> time_groups(const x::telem::Frame &fr) {
    std::vector<std::uint32_t> groups;
    if (fr.times != nullptr)
        for (const auto &t: *fr.times)
            groups.push_back(t.group);
    return groups;
}

/// @brief makes subject hold channel key at authority 250.
void hold(
    States &states,
    const x::control::Subject &subject,
    const synnax::channel::Key key
) {
    states.apply(
        x::control::Update<synnax::channel::Key>{
            .transfers = {{
                .from = std::nullopt,
                .to = x::control::State<synnax::channel::Key>{
                    .subject = subject,
                    .resource = key,
                    .authority = 250
                },
            }}
        }
    );
}
}

/// @brief it should keep the time of a group that keeps a channel, with the writer and
/// the group of each channel kept.
TEST(StatesTest, FilterKeepsTheTimeOfAGroupWithAChannelLeft) {
    States states;
    hold(states, OPERATOR, 1);
    const auto filtered = states.filter(grouped(), ARC);
    EXPECT_EQ(*filtered.channels, (std::vector<std::uint32_t>{2, 3}));
    ASSERT_NE(filtered.groups, nullptr);
    EXPECT_EQ(*filtered.groups, (std::vector<std::uint32_t>{0, 1}));
    EXPECT_EQ(filtered.writer, 7);
    EXPECT_EQ(time_groups(filtered), (std::vector<std::uint32_t>{0, 1}));
}

/// @brief it should drop the time of a group whose last channel the filter removes.
TEST(StatesTest, FilterDropsTheTimeOfAGroupWithNoChannelLeft) {
    States states;
    hold(states, OPERATOR, 3);
    const auto filtered = states.filter(grouped(), ARC);
    EXPECT_EQ(*filtered.channels, (std::vector<std::uint32_t>{1, 2}));
    EXPECT_EQ(*filtered.groups, (std::vector<std::uint32_t>{0, 0}));
    EXPECT_EQ(time_groups(filtered), (std::vector<std::uint32_t>{0}));
}

/// @brief it should keep the time of a group of a frame that route keeps for the
/// spool, and drop the time of a group with no channel left.
TEST(StatesTest, RouteKeepsTheTimeOfEachGroupWithAChannelLeft) {
    States states;
    hold(states, OPERATOR, 3);
    const Publish publish = [](const x::telem::Frame &, auto) {};
    const auto routed = states.route(grouped(), ARC, publish);
    ASSERT_TRUE(routed.kept.has_value());
    const auto &kept = routed.kept.value();
    EXPECT_EQ(*kept.channels, (std::vector<std::uint32_t>{1, 2}));
    EXPECT_EQ(kept.writer, 7);
    EXPECT_EQ(time_groups(kept), (std::vector<std::uint32_t>{0}));
}

/// @brief it should publish a held frame with its writer, its groups, and the time of
/// each group that keeps a channel against the mirror of the release.
TEST(StatesTest, HeldFrameKeepsItsTimeAndGroups) {
    States states;
    std::vector<x::telem::Frame> published;
    const Publish publish = [&](const x::telem::Frame &fr, auto) {
        published.push_back(fr.shallow_copy());
    };
    states.hold();
    states.route(grouped(), ARC, publish);
    ASSERT_TRUE(published.empty());
    states.set({{.subject = OPERATOR, .resource = 1, .authority = 250}});
    ASSERT_EQ(published.size(), 1);
    const auto &fr = published.front();
    EXPECT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3}));
    EXPECT_EQ(*fr.groups, (std::vector<std::uint32_t>{0, 1}));
    EXPECT_EQ(fr.writer, 7);
    EXPECT_EQ(time_groups(fr), (std::vector<std::uint32_t>{0, 1}));
    published.clear();
    states.hold();
    states.route(grouped(), ARC, publish);
    states.set(
        {{.subject = OPERATOR, .resource = 1, .authority = 250},
         {.subject = OPERATOR, .resource = 2, .authority = 250}}
    );
    ASSERT_EQ(published.size(), 1);
    EXPECT_EQ(*published.front().channels, (std::vector<std::uint32_t>{3}));
    EXPECT_EQ(time_groups(published.front()), (std::vector<std::uint32_t>{1}));
}

/// @brief it should publish the whole frame and keep no copy when the subject may
/// write every channel of the frame.
TEST(StatesTest, RouteChecksAFrameThatTheSubjectMayWrite) {
    States states;
    states.set({{.subject = ARC, .resource = 1, .authority = 200}});
    size_t published = 0;
    const auto routed = states.route(
        sample(1),
        ARC,
        [&](const x::telem::Frame &, auto) { published++; }
    );
    ASSERT_TRUE(routed.checked);
    ASSERT_FALSE(routed.kept.has_value());
    ASSERT_EQ(published, 1);
}

/// @brief it should publish and keep only the channels that the subject may write.
TEST(StatesTest, RouteKeepsTheChannelsThatTheSubjectMayWrite) {
    States states;
    states.set({
        {.subject = ARC, .resource = 1, .authority = 200},
        {.subject = OPERATOR, .resource = 2, .authority = 200},
    });
    x::telem::Frame fr(1, x::telem::Series(1.0));
    fr.emplace(2, x::telem::Series(2.0));
    std::vector<synnax::channel::Key> published;
    const auto routed = states.route(fr, ARC, [&](const x::telem::Frame &out, auto) {
        published = *out.channels;
    });
    ASSERT_TRUE(routed.checked);
    ASSERT_TRUE(routed.kept.has_value());
    ASSERT_EQ(*routed.kept.value().channels, (std::vector<synnax::channel::Key>{1}));
    ASSERT_EQ(published, (std::vector<synnax::channel::Key>{1}));
}

/// @brief it should publish nothing and keep an empty frame with no buffers when the
/// subject may write no channel of the frame.
TEST(StatesTest, RouteKeepsAnEmptyFrameWhenTheSubjectMayWriteNone) {
    States states;
    states.set({{.subject = ARC, .resource = 1, .authority = 200}});
    size_t published = 0;
    const auto routed = states.route(
        sample(1),
        OPERATOR,
        [&](const x::telem::Frame &, auto) { published++; }
    );
    ASSERT_TRUE(routed.checked);
    ASSERT_TRUE(routed.kept.has_value());
    ASSERT_TRUE(routed.kept.value().empty());
    ASSERT_EQ(routed.kept.value().channels, nullptr);
    ASSERT_EQ(published, 0);
}

/// @brief it should not check a frame during a hold or before the first set.
TEST(StatesTest, RouteDoesNotCheckAFrameDuringAHoldOrBeforeTheFirstSet) {
    States states;
    const Publish publish = [](const x::telem::Frame &, auto) {};
    states.close();
    auto routed = states.route(sample(1), ARC, publish);
    ASSERT_FALSE(routed.checked);
    ASSERT_FALSE(routed.kept.has_value());
    states.hold();
    routed = states.route(sample(2), ARC, publish);
    ASSERT_FALSE(routed.checked);
    ASSERT_FALSE(routed.kept.has_value());
}

/// @brief it should publish nothing while a hold lasts, then publish the held frames
/// of a subject with authority in order, and drop the held frames of one without it.
TEST(StatesTest, HoldPublishesHeldFramesAfterSet) {
    States states;
    std::vector<double> published;
    const Publish publish = [&](const x::telem::Frame &fr, auto) {
        published.push_back(fr.at<double>(1, 0));
    };
    states.hold();
    states.route(sample(1), ARC, publish);
    states.route(sample(2), OPERATOR, publish);
    states.route(sample(3), ARC, publish);
    ASSERT_TRUE(published.empty());
    states.set({{.subject = ARC, .resource = 1, .authority = 200}});
    ASSERT_EQ(published, (std::vector<double>{1, 3}));
    states.route(sample(4), ARC, publish);
    states.route(sample(5), OPERATOR, publish);
    ASSERT_EQ(published, (std::vector<double>{1, 3, 4}));
}

/// @brief it should publish the held frames filtered against the last mirror when the
/// read of a hold fails, and keep the bus open with that mirror.
TEST(StatesTest, ReleaseFiltersHeldAgainstTheLastMirror) {
    States states;
    std::vector<double> published;
    const Publish publish = [&](const x::telem::Frame &fr, auto) {
        published.push_back(fr.at<double>(1, 0));
    };
    states.set({{.subject = ARC, .resource = 1, .authority = 200}});
    states.hold();
    states.route(sample(1), ARC, publish);
    states.route(sample(2), OPERATOR, publish);
    ASSERT_TRUE(published.empty());
    states.release();
    ASSERT_EQ(published, (std::vector<double>{1}));
    states.route(sample(3), ARC, publish);
    states.route(sample(4), OPERATOR, publish);
    ASSERT_EQ(published, (std::vector<double>{1, 3}));
}

/// @brief it should drop the held frames when the read of a hold fails before any read
/// opened the bus, and keep the bus closed.
TEST(StatesTest, ReleaseBeforeTheFirstSetKeepsTheBusClosed) {
    States states;
    std::vector<double> published;
    const Publish publish = [&](const x::telem::Frame &fr, auto) {
        published.push_back(fr.at<double>(1, 0));
    };
    states.close();
    states.hold();
    states.route(sample(1), ARC, publish);
    states.release();
    states.route(sample(2), ARC, publish);
    ASSERT_TRUE(published.empty());
}

/// @brief it should publish the held frames and open the bus when the read of a hold
/// fails on a bus that was open before any read landed.
TEST(StatesTest, ReleaseBeforeTheFirstSetReopensAnOpenBus) {
    States states;
    std::vector<double> published;
    const Publish publish = [&](const x::telem::Frame &fr, auto) {
        published.push_back(fr.at<double>(1, 0));
    };
    states.hold();
    states.route(sample(1), ARC, publish);
    ASSERT_TRUE(published.empty());
    states.release();
    ASSERT_EQ(published, (std::vector<double>{1}));
    states.route(sample(2), ARC, publish);
    ASSERT_EQ(published, (std::vector<double>{1, 2}));
}

/// @brief it should ignore a read that started before a hold, so the read cannot end
/// that hold with a mirror from before the drop.
TEST(StatesTest, SetIgnoresAReadThatAHoldOutdated) {
    States states;
    std::vector<double> published;
    const Publish publish = [&](const x::telem::Frame &fr, auto) {
        published.push_back(fr.at<double>(1, 0));
    };
    states.set({});
    const auto stale = states.begin_read();
    states.hold();
    const auto current = states.begin_read();
    states.route(sample(1), ARC, publish);
    ASSERT_FALSE(states.set({}, stale));
    ASSERT_TRUE(published.empty());
    ASSERT_TRUE(states.set({}, current));
    ASSERT_EQ(published, (std::vector<double>{1}));
}

/// @brief it should mark the mirror stale when a failed read follows a set, until the
/// next set.
TEST(StatesTest, ReleaseAfterASetMarksTheMirrorStale) {
    States states;
    ASSERT_TRUE(states.set({}, states.begin_read()));
    ASSERT_FALSE(states.stale());
    states.hold();
    states.abandon(states.begin_read());
    states.release();
    ASSERT_TRUE(states.stale());
    states.set({});
    ASSERT_FALSE(states.stale());
}

/// @brief it should keep the mirror stale when a read that a hold outdated lands after
/// the release of that hold.
TEST(StatesTest, OutdatedSetKeepsTheMirrorStale) {
    States states;
    states.set({});
    const auto outdated = states.begin_read();
    states.hold();
    states.abandon(states.begin_read());
    states.release();
    ASSERT_FALSE(states.set({}, outdated));
    ASSERT_TRUE(states.stale());
}

/// @brief it should apply the updates that land while a read is open on top of its
/// snapshot, so a read is never ignored for a transfer and a transfer is never undone.
TEST(StatesTest, SetAppliesUpdatesThatLandDuringTheRead) {
    States states;
    const auto read = states.begin_read();
    acquire(states, OPERATOR, 200);
    ASSERT_TRUE(states.set(
        {{.subject = ARC, .resource = 1, .authority = 200},
         {.subject = ARC, .resource = 2, .authority = 200}},
        read
    ));
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
    ASSERT_TRUE(states.is_authorized(2, ARC));
}

/// @brief it should call each listener after every change of the mirror, and not after
/// a read that it ignores or an authority change that changes nothing.
TEST(StatesTest, WatchCallsListenersOnEachChange) {
    States states;
    int calls = 0;
    states.watch([&calls] { calls++; });
    states.apply(
        x::control::Update<synnax::channel::Key>{
            .transfers = {{
                .from = std::nullopt,
                .to = x::control::State<synnax::channel::Key>{
                    .subject = ARC,
                    .resource = 1,
                    .authority = 100
                },
            }}
        }
    );
    ASSERT_EQ(calls, 1);
    states.set({{.subject = ARC, .resource = 1, .authority = 100}});
    ASSERT_EQ(calls, 2);
    states.set_authority(OPERATOR, 2, 1, 200);
    ASSERT_EQ(calls, 3);
    states.set_authority(ARC, 1, 1, 200);
    ASSERT_EQ(calls, 3);
    const auto read = states.begin_read();
    states.outdate_reads();
    ASSERT_FALSE(states.set({}, read));
    ASSERT_EQ(calls, 3);
}

/// @brief it should stop calling a listener once it is unwatched.
TEST(StatesTest, UnwatchStopsCalls) {
    States states;
    int first = 0;
    int second = 0;
    const auto key = states.watch([&first] { first++; });
    states.watch([&second] { second++; });
    states.unwatch(key);
    states.set({});
    ASSERT_EQ(first, 0);
    ASSERT_EQ(second, 1);
}

/// @brief it should return the state of a controlled channel, and nullopt for one that
/// no subject controls.
TEST(StatesTest, HolderReturnsTheStateOfAChannel) {
    States states;
    states.set({{.subject = OPERATOR, .resource = 1, .authority = 200}});
    const auto holder = states.holder(1).value();
    ASSERT_EQ(holder.subject.key, OPERATOR.key);
    ASSERT_EQ(holder.authority, 200);
    ASSERT_FALSE(states.holder(2).has_value());
}

/// @brief it should return the keys that a subject holds and the keys with no state,
/// but not the keys that another subject holds.
TEST(StatesTest, WritableKeepsHeldAndFreeKeys) {
    States states;
    states.set({
        {.subject = OPERATOR, .resource = 1, .authority = 200},
        {.subject = ARC, .resource = 2, .authority = 200},
    });
    ASSERT_EQ(
        states.writable(OPERATOR, {1, 2, 3}),
        (std::vector<synnax::channel::Key>{1, 3})
    );
}

/// @brief it should ignore a read that began before a stream restart and lands after
/// the read of the new run.
TEST(StatesTest, SetIgnoresAReadThatARestartOutdated) {
    States states;
    const auto old_read = states.begin_read();
    states.outdate_reads();
    const auto new_read = states.begin_read();
    ASSERT_TRUE(
        states.set({{.subject = OPERATOR, .resource = 1, .authority = 200}}, new_read)
    );
    ASSERT_FALSE(
        states.set({{.subject = ARC, .resource = 1, .authority = 200}}, old_read)
    );
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
}

/// @brief it should ignore a read that more than MAX_LOG updates landed during, so the
/// log of updates stays bounded.
TEST(StatesTest, SetIgnoresAReadPastTheLogCap) {
    States states;
    const auto read = states.begin_read();
    for (size_t i = 0; i <= States::MAX_LOG; i++)
        states.apply(
            x::control::Update<synnax::channel::Key>{
                .transfers = {{
                    .from = std::nullopt,
                    .to = x::control::State<synnax::channel::Key>{
                        .subject = OPERATOR,
                        .resource = static_cast<synnax::channel::Key>(i + 1),
                        .authority = 200
                    },
                }}
            }
        );
    ASSERT_FALSE(states.set({}, read));
    ASSERT_TRUE(states.set({}, states.begin_read()));
}

/// @brief it should publish nothing while closed at the start of a run, and open once
/// the first read sets the mirror.
TEST(StatesTest, ClosedUntilTheFirstSet) {
    States states;
    std::vector<double> published;
    const Publish publish = [&](const x::telem::Frame &fr, auto) {
        published.push_back(fr.at<double>(1, 0));
    };
    states.close();
    states.hold();
    states.route(sample(1), ARC, publish);
    ASSERT_TRUE(published.empty());
    states.set({{.subject = ARC, .resource = 1, .authority = 200}});
    ASSERT_TRUE(published.empty());
    states.route(sample(2), ARC, publish);
    ASSERT_EQ(published, (std::vector<double>{2}));
}

/// @brief it should publish the held frames filtered against the last mirror once a
/// hold reaches MAX_HELD, forward later frames with that mirror, and let the read
/// that lands later replace the mirror.
TEST(StatesTest, HoldReleasesAtTheCapWithTheLastMirror) {
    States states;
    std::vector<double> published;
    const Publish publish = [&](const x::telem::Frame &fr, auto) {
        published.push_back(fr.at<double>(1, 0));
    };
    states.set({{.subject = ARC, .resource = 1, .authority = 200}});
    states.hold();
    const auto read = states.begin_read();
    for (size_t i = 0; i < States::MAX_HELD; i++)
        states.route(sample(static_cast<double>(i)), ARC, publish);
    ASSERT_TRUE(published.empty());
    // The frame past the cap releases the held frames, then goes through the mirror.
    states.route(sample(-1), OPERATOR, publish);
    ASSERT_EQ(published.size(), States::MAX_HELD);
    states.route(sample(-2), ARC, publish);
    ASSERT_EQ(published.size(), States::MAX_HELD + 1);
    for (size_t i = 0; i < States::MAX_HELD; i++)
        ASSERT_EQ(published[i], static_cast<double>(i));
    ASSERT_EQ(published.back(), -2);
    ASSERT_TRUE(
        states.set({{.subject = OPERATOR, .resource = 1, .authority = 200}}, read)
    );
    states.route(sample(-3), OPERATOR, publish);
    ASSERT_EQ(published.back(), -3);
}

/// @brief it should give a tie to the earlier gate, as the Core does.
TEST(StatesTest, OpenGateGivesATieToTheEarlierGate) {
    States states;
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {200});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

/// @brief it should open a gate with absolute authority when it names none.
TEST(StatesTest, OpenGateDefaultsToAbsoluteAuthority) {
    States states;
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {});
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

/// @brief it should hand the channel to the next gate by authority, then by order,
/// when the holder closes after disconnect.
TEST(StatesTest, CloseGateHandsOffToTheNextGate) {
    States states;
    states.disconnect();
    const x::control::Subject third{"third", "third-1"};
    states.open_gate(OPERATOR, 2, {1}, {100});
    states.open_gate(third, 3, {1}, {100});
    states.open_gate(ARC, 1, {1}, {200});
    states.close_gate(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    states.close_gate(OPERATOR, 2);
    ASSERT_TRUE(states.is_authorized(1, third));
    states.close_gate(third, 3);
    ASSERT_TRUE(states.is_authorized(1, ARC));
}

/// @brief it should keep the holder when a gate that does not hold the channel closes.
TEST(StatesTest, CloseGateKeepsAnotherHolder) {
    States states;
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {100});
    states.close_gate(OPERATOR, 2);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

/// @brief it should keep a channel with its holder when the holder lowers its
/// authority and no other gate writes it.
TEST(StatesTest, SetAuthorityDecreaseKeepsALoneHolder) {
    States states;
    states.open_gate(ARC, 1, {1}, {200});
    states.set_authority(ARC, 1, 1, 50);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

/// @brief it should give a channel the Core reports as uncontrolled to its local gates.
TEST(StatesTest, SetFallsBackToLocalGates) {
    States states;
    states.open_gate(ARC, 1, {1, 2}, {200});
    states.set({x::control::State<synnax::channel::Key>{
        .subject = OPERATOR,
        .resource = 2,
        .authority = 250,
    }});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_TRUE(states.is_authorized(2, OPERATOR));
    ASSERT_FALSE(states.is_authorized(2, ARC));
}

/// @brief it should give the channel back to an earlier gate that raises its authority
/// to a tie after disconnect, as the Core does.
TEST(StatesTest, EarlierGateTakesBackATieAfterDisconnect) {
    States states;
    states.disconnect();
    states.open_gate(ARC, 1, {1}, {150});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.set_authority(ARC, 1, 1, 100);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    states.set_authority(ARC, 1, 1, 150);
    ASSERT_TRUE(states.is_authorized(1, ARC));
}

/// @brief it should keep the holder while the Core is connected, so the Core decides
/// who takes the channel next.
TEST(StatesTest, WaitsForTheCoreWhileConnected) {
    States states;
    states.opened_on_core(ARC, 1);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {100});
    states.set_authority(ARC, 1, 1, 50);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.close_gate(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, ARC));
}

/// @brief it should leave a holder that the Core reported in place after disconnect,
/// unless a local gate has more authority.
TEST(StatesTest, KeepsARemoteHolderAfterDisconnect) {
    States states;
    states.set({x::control::State<synnax::channel::Key>{
        .subject = OPERATOR,
        .resource = 1,
        .authority = 200,
    }});
    states.disconnect();
    states.open_gate(ARC, 1, {1}, {150});
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    states.set_authority(ARC, 1, 1, 250);
    ASSERT_TRUE(states.is_authorized(1, ARC));
}

/// @brief it should hand a channel to the next local gate on disconnect when its holder
/// closed while the Core was connected.
TEST(StatesTest, DisconnectHandsOffAChannelAClosedWriterHeld) {
    States states;
    states.opened_on_core(ARC, 1);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.close_gate(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.disconnect();
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
}

/// @brief it should hand a channel to the next local gate on disconnect when its holder
/// lowered its authority while the Core was connected.
TEST(StatesTest, DisconnectAppliesADecreaseMadeWhileConnected) {
    States states;
    states.opened_on_core(ARC, 1);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.set_authority(ARC, 1, 1, 100);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.disconnect();
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

/// @brief it should wait for the Core again after set marks it connected.
TEST(StatesTest, SetWaitsForTheCoreAgain) {
    States states;
    states.disconnect();
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.opened_on_core(ARC, 1);
    states.set({x::control::State<synnax::channel::Key>{
        .subject = ARC,
        .resource = 1,
        .authority = 200,
    }});
    states.close_gate(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

/// @brief it should keep the local rule after reconnect for a writer whose Core writer
/// failed and has not opened again, and wait for the Core once it has.
TEST(StatesTest, KeepsTheLocalRuleUntilAWriterReopens) {
    States states;
    states.opened_on_core(ARC, 1);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.disconnect();
    states.closed_on_core(ARC, 1);
    states.set({});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.set_authority(ARC, 1, 1, 100);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    states.opened_on_core(OPERATOR, 2);
    states.set_authority(OPERATOR, 2, 1, 50);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    states.close_gate(OPERATOR, 2);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

/// @brief it should hand a channel to the next local gate when a writer that has not
/// opened on the Core again closes after reconnect.
TEST(StatesTest, HandsOffWhenAWriterClosesBeforeItReopens) {
    States states;
    states.opened_on_core(ARC, 1);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.disconnect();
    states.closed_on_core(ARC, 1);
    states.set({});
    states.close_gate(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

/// @brief it should wait for the Core's transfers after reconnect when a writer reopens
/// on the Core before the disconnect runs.
TEST(StatesTest, KeepsAWriterThatReopenedBeforeTheDisconnect) {
    States states;
    states.opened_on_core(ARC, 1);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.closed_on_core(ARC, 1);
    states.opened_on_core(ARC, 1);
    states.disconnect();
    states.set({x::control::State<synnax::channel::Key>{
        .subject = ARC,
        .resource = 1,
        .authority = 200,
    }});
    states.set_authority(ARC, 1, 1, 100);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.close_gate(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

/// @brief it should keep waiting for the Core after reconnect for a writer still open
/// on the Core, even when the Core does not list it as a holder.
TEST(StatesTest, SetKeepsAnUnlistedWriterWaitingForTheCore) {
    States states;
    states.opened_on_core(ARC, 1);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.disconnect();
    states.set({});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.set_authority(ARC, 1, 1, 100);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.close_gate(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

namespace {
x::control::Update<synnax::channel::Key>
transfer_to(const x::control::Subject &subject, const x::control::Authority authority) {
    return {
        .transfers = {{
            .from = std::nullopt,
            .to = x::control::State<synnax::channel::Key>{
                .subject = subject,
                .resource = 1,
                .authority = authority,
            },
        }},
    };
}

x::control::Update<synnax::channel::Key> release_from(
    const x::control::Subject &subject,
    const x::control::Authority authority
) {
    return {
        .transfers = {{
            .from =
                x::control::State<synnax::channel::Key>{
                    .subject = subject,
                    .resource = 1,
                    .authority = authority,
                },
            .to = std::nullopt,
        }},
    };
}

/// @brief opens high at 200 and low at 100 on channel 1, both open on the Core, then
/// loses the Core and both Core writers, as an outage does.
void lose_the_core(
    States &states,
    const x::control::Subject &high,
    const x::control::Subject &low
) {
    states.opened_on_core(high, 1);
    states.opened_on_core(low, 2);
    states.open_gate(high, 1, {1}, {200});
    states.open_gate(low, 2, {1}, {100});
    states.disconnect();
    states.closed_on_core(high, 1);
    states.closed_on_core(low, 2);
}
}

/// @brief it should keep a channel with a higher-authority local writer that has not
/// reopened on the Core when the Core hands it to a lower one that has.
TEST(StatesTest, ReconnectFlipViaTransfer) {
    States states;
    lose_the_core(states, ARC, OPERATOR);
    states.set({});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.opened_on_core(OPERATOR, 2);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.apply(transfer_to(OPERATOR, 100));
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
    states.opened_on_core(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.apply(transfer_to(ARC, 200));
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

/// @brief it should keep a channel with a higher-authority local writer when the read
/// after reconnect names a lower one that reopened on the Core first.
TEST(StatesTest, ReconnectFlipViaSet) {
    States states;
    lose_the_core(states, ARC, OPERATOR);
    states.opened_on_core(OPERATOR, 2);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.set({{.subject = OPERATOR, .resource = 1, .authority = 100}});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

/// @brief it should give a channel that the Core releases to the local writers that
/// have not reopened on the Core, by the Core's rule, so only one of them writes it.
TEST(StatesTest, ReleaseLeavesTwoLocalGatesUncontrolled) {
    States states;
    const x::control::Subject console{.key = "console", .name = "console"};
    lose_the_core(states, ARC, OPERATOR);
    states.set({{.subject = console, .resource = 1, .authority = 250}});
    ASSERT_TRUE(states.is_authorized(1, console));
    ASSERT_FALSE(states.is_authorized(1, ARC));
    states.apply(release_from(console, 250));
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

/// @brief it should follow the Core's holder in a tie between writers open on the Core,
/// even when another writer opened earlier locally.
TEST(StatesTest, TieOrderDivergesFromCore) {
    States states;
    const x::control::Subject third{.key = "third", .name = "third"};
    states.disconnect();
    states.open_gate(ARC, 1, {1}, {100});
    states.open_gate(OPERATOR, 2, {1}, {100});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.set({});
    states.opened_on_core(OPERATOR, 2);
    states.apply(transfer_to(OPERATOR, 100));
    states.opened_on_core(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
    states.open_gate(third, 3, {1}, {50});
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
    states.set_authority(third, 3, 1, 60);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

/// @brief it should keep a tie with an earlier local writer that has not reopened on
/// the Core, then follow the Core once that writer reopens and the Core keeps its
/// holder.
TEST(StatesTest, FollowsTheCoreOnceAnEarlierTieReopens) {
    States states;
    states.disconnect();
    states.open_gate(ARC, 1, {1}, {100});
    states.open_gate(OPERATOR, 2, {1}, {100});
    states.set({});
    states.opened_on_core(OPERATOR, 2);
    states.apply(transfer_to(OPERATOR, 100));
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.opened_on_core(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
}

/// @brief it should give a channel to a local writer that has not reopened on the Core
/// when it has more authority than the Core's holder outside the Driver, and leave a
/// tie with that holder.
TEST(StatesTest, LocalWriterTakesAChannelFromAWeakerRemoteHolder) {
    States states;
    const x::control::Subject console{.key = "console", .name = "console"};
    states.open_gate(ARC, 1, {1}, {200});
    states.set({{.subject = console, .resource = 1, .authority = 150}});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.set({{.subject = console, .resource = 1, .authority = 200}});
    ASSERT_TRUE(states.is_authorized(1, console));
}

/// @brief it should apply the local rule to a writer's channels once its Core writer
/// closes, so a decrease it made takes effect.
TEST(StatesTest, ClosedOnCoreAppliesTheLocalRule) {
    States states;
    states.opened_on_core(ARC, 1);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.set_authority(ARC, 1, 1, 100);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.closed_on_core(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
}

/// @brief it should give each channel on set to the writer open on the Core with the
/// most authority over the Core's holder, and a tie between them to the earlier gate.
TEST(StatesTest, SetPredictsTheIncreasesOfWritersOpenOnTheCore) {
    States states;
    const x::control::Subject console{.key = "console", .name = "console"};
    const x::control::Subject third{.key = "third", .name = "third"};
    states.open_gate(ARC, 1, {1, 2, 3}, {100, 200, 60});
    states.open_gate(OPERATOR, 2, {1, 2, 3}, {150, 200, 60});
    states.open_gate(third, 3, {2, 3}, {200, 60});
    states.opened_on_core(third, 3);
    states.opened_on_core(OPERATOR, 2);
    states.opened_on_core(ARC, 1);
    states.set({
        {.subject = console, .resource = 1, .authority = 120},
        {.subject = console, .resource = 2, .authority = 200},
        {.subject = console, .resource = 3, .authority = 50},
    });
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_TRUE(states.is_authorized(2, console));
    ASSERT_TRUE(states.is_authorized(3, ARC));
    ASSERT_FALSE(states.is_authorized(3, OPERATOR));
    ASSERT_FALSE(states.is_authorized(3, third));
}

/// @brief it should call the on_connect of each open gate on each set, and never after
/// the gate closes.
TEST(StatesTest, SetCallsOnConnectOfOpenGates) {
    States states;
    size_t calls = 0;
    states.open_gate(ARC, 1, {1}, {200}, [&calls] {
        calls++;
        return true;
    });
    states.disconnect();
    states.set({});
    ASSERT_EQ(calls, 1);
    states.set({});
    ASSERT_EQ(calls, 2);
    states.close_gate(ARC, 1);
    states.set({});
    ASSERT_EQ(calls, 2);
}

/// @brief it should keep a channel with the local writer of most authority when a
/// writer that lowered its authority during an outage reopens on the Core with its old
/// authority, until the Core hands the channel on.
TEST(StatesTest, StaleReopenKeepsTheLocalHolder) {
    States states;
    lose_the_core(states, ARC, OPERATOR);
    states.set_authority(OPERATOR, 2, 1, 150);
    states.set_authority(ARC, 1, 1, 100);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    states.set({});
    states.opened_on_core(OPERATOR, 2);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    // The Core writer of ARC opens with 200 before it sends the decrease.
    states.apply(transfer_to(ARC, 200));
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
    states.opened_on_core(ARC, 1);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    states.apply(transfer_to(OPERATOR, 150));
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
}

/// @brief it should hand a channel on at disconnect when a writer closed while the
/// Core was connected and a read of control state still named it as the holder.
TEST(StatesTest, DisconnectHandsOffAClosedHolderThatAReadStillNamed) {
    States states;
    states.opened_on_core(ARC, 1);
    states.opened_on_core(OPERATOR, 2);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {100});
    states.set({{.subject = ARC, .resource = 1, .authority = 200}});
    states.close_gate(ARC, 1);
    states.set({{.subject = ARC, .resource = 1, .authority = 200}});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.disconnect();
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_FALSE(states.is_authorized(1, ARC));
}

/// @brief it should ignore a read that began before a disconnect, so the Core stays
/// lost until a later read lands.
TEST(StatesTest, DisconnectOutdatesAnOpenRead) {
    States states;
    states.open_gate(ARC, 1, {1}, {100});
    const auto read = states.begin_read();
    states.disconnect();
    ASSERT_FALSE(
        states.set({{.subject = OPERATOR, .resource = 1, .authority = 200}}, read)
    );
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

/// @brief it should ask the writers to reopen on the Core in gate order, one after
/// the open of the one before, so the Core breaks their ties as the gates do.
TEST(StatesTest, SetConnectsGatesInGateOrder) {
    States states;
    std::vector<std::string> calls;
    states.open_gate(ARC, 1, {1}, {100}, record(calls, "arc"));
    states.open_gate(OPERATOR, 2, {1}, {100}, record(calls, "operator"));
    states.disconnect();
    states.set({});
    ASSERT_EQ(calls, std::vector<std::string>{"arc"});
    states.opened_on_core(ARC, 1);
    ASSERT_EQ(calls, (std::vector<std::string>{"arc", "operator"}));
    states.opened_on_core(OPERATOR, 2);
    ASSERT_EQ(calls.size(), 2);
}

/// @brief it should ask the next writer to reopen when the one before fails to.
TEST(StatesTest, SetConnectsTheNextGateWhenAReopenFails) {
    States states;
    std::vector<std::string> calls;
    states.open_gate(ARC, 1, {1}, {100}, record(calls, "arc"));
    states.open_gate(OPERATOR, 2, {1}, {100}, record(calls, "operator"));
    states.disconnect();
    states.set({});
    states.closed_on_core(ARC, 1);
    ASSERT_EQ(calls, (std::vector<std::string>{"arc", "operator"}));
}

/// @brief it should ask the next writer to reopen when the one asked before closes
/// before it reopens.
TEST(StatesTest, CloseGateConnectsTheNextGate) {
    States states;
    std::vector<std::string> calls;
    states.open_gate(ARC, 1, {1}, {100}, record(calls, "arc"));
    states.open_gate(OPERATOR, 2, {1}, {100}, record(calls, "operator"));
    states.disconnect();
    states.set({});
    states.close_gate(ARC, 1);
    ASSERT_EQ(calls, (std::vector<std::string>{"arc", "operator"}));
    states.closed_on_core(ARC, 1);
    ASSERT_EQ(calls.size(), 2);
}

/// @brief it should ask the next writer to reopen at once when the one asked before
/// cannot reopen.
TEST(StatesTest, SetSkipsAGateThatCannotReopen) {
    States states;
    std::vector<std::string> calls;
    states.open_gate(ARC, 1, {1}, {100}, record(calls, "arc", false));
    states.open_gate(OPERATOR, 2, {1}, {100}, record(calls, "operator"));
    states.disconnect();
    states.set({});
    ASSERT_EQ(calls, (std::vector<std::string>{"arc", "operator"}));
}

/// @brief opens ARC, OPERATOR, and a third gate in that order, each recording its
/// on_connect calls in calls.
void open_three_gates(States &states, std::vector<std::string> &calls) {
    const std::vector<std::pair<x::control::Subject, std::uint64_t>> gates{
        {ARC, 1},
        {OPERATOR, 2},
        {x::control::Subject{.key = "py-1", .name = "python"}, 3},
    };
    for (const auto &[subject, writer]: gates)
        states.open_gate(subject, writer, {1}, {100}, [&calls, name = subject.name] {
            calls.push_back(name);
            return true;
        });
}

/// @brief it should start the next gate only once when the reopens of a gate keep
/// failing.
TEST(StatesTest, RepeatedFailedReopensStartTheNextGateOnce) {
    States states;
    std::vector<std::string> calls;
    open_three_gates(states, calls);
    states.disconnect();
    states.set({});
    states.closed_on_core(ARC, 1);
    states.closed_on_core(ARC, 1);
    ASSERT_EQ(calls, (std::vector<std::string>{"arc", "operator"}));
}

/// @brief it should not start another gate when a gate that opened on the Core loses
/// its stream.
TEST(StatesTest, ALostStreamAfterTheOpenStartsNoOtherGate) {
    States states;
    std::vector<std::string> calls;
    open_three_gates(states, calls);
    states.disconnect();
    states.set({});
    states.opened_on_core(ARC, 1);
    states.closed_on_core(ARC, 1);
    ASSERT_EQ(calls, (std::vector<std::string>{"arc", "operator"}));
}

/// @brief it should not start another gate on the last close of a writer whose gate
/// closed and already started the next one.
TEST(StatesTest, CloseAfterCloseGateStartsNoOtherGate) {
    States states;
    std::vector<std::string> calls;
    open_three_gates(states, calls);
    states.disconnect();
    states.set({});
    states.close_gate(ARC, 1);
    states.closed_on_core(ARC, 1);
    ASSERT_EQ(calls, (std::vector<std::string>{"arc", "operator"}));
}

/// @brief it should ask a writer that the set saw as open on the Core to reopen once
/// its old stream turns out lost.
TEST(StatesTest, AWriterWhoseStreamWasLostRejoinsAfterTheSet) {
    States states;
    std::vector<std::string> calls;
    states.open_gate(ARC, 1, {1}, {100}, record(calls, "arc"));
    states.opened_on_core(ARC, 1);
    states.disconnect();
    states.set({});
    ASSERT_TRUE(calls.empty());
    states.closed_on_core(ARC, 1);
    ASSERT_EQ(calls, std::vector<std::string>{"arc"});
    states.closed_on_core(ARC, 1);
    ASSERT_EQ(calls.size(), 1);
}

/// @brief it should not let a writer whose gate closed rejoin the reopen chain on its
/// last close, so it never wakes the backoff of a newer writer.
TEST(StatesTest, AClosedGateDoesNotRejoinOnItsLastClose) {
    States states;
    std::vector<std::string> calls;
    states.open_gate(ARC, 1, {1}, {100}, record(calls, "arc"));
    states.opened_on_core(ARC, 1);
    states.disconnect();
    states.set({});
    states.open_gate(OPERATOR, 2, {1}, {100}, record(calls, "operator"));
    states.close_gate(ARC, 1);
    states.closed_on_core(ARC, 1);
    ASSERT_TRUE(calls.empty());
}

/// @brief it should keep the gate of a writer that replaces an earlier writer of its
/// subject when the earlier writer closes on the Core and closes its gate.
TEST(StatesTest, AReplacedWriterLeavesTheGateOfItsReplacement) {
    States states;
    states.set({});
    states.opened_on_core(ARC, 1);
    states.open_gate(ARC, 1, {1}, {200});
    states.open_gate(ARC, 7, {1}, {200});
    states.open_gate(OPERATOR, 2, {1}, {150});
    states.closed_on_core(ARC, 1);
    states.close_gate(ARC, 1);
    states.set_authority(ARC, 1, 1, 10);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.disconnect();
    ASSERT_TRUE(states.is_authorized(1, ARC));
    states.close_gate(ARC, 7);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

namespace {
/// @brief ARC open on the Core at authority 100 on channels 1 and 2, with OPERATOR as
/// the holder of channel 1 at 255. It records what reaches the bus.
struct TieRig {
    std::chrono::steady_clock::time_point now{std::chrono::hours(1)};
    States states{[this] { return this->now; }};
    /// @brief the first sample of each series of channel 1 on the bus, in order.
    std::vector<double> published;
    /// @brief the first sample of each series of channel 2 on the bus, in order.
    std::vector<double> untied;
    /// @brief the write time of the last frame, when it did not publish at once.
    std::optional<std::chrono::steady_clock::time_point> at;
    Publish publish = [this](const x::telem::Frame &fr, const auto written) {
        if (fr.contains(1)) this->published.push_back(fr.at<double>(1, 0));
        if (fr.contains(2)) this->untied.push_back(fr.at<double>(2, 0));
        this->at = written;
    };

    explicit TieRig(std::unordered_set<synnax::channel::Key> shared = {}) {
        this->states.set({operator_at(255)});
        this->states.opened_on_core(ARC, 1, std::move(shared));
        this->states.open_gate(ARC, 1, {1, 2}, {100});
    }

    static x::control::State<synnax::channel::Key>
    operator_at(const x::control::Authority authority) {
        return {.subject = OPERATOR, .resource = 1, .authority = authority};
    }

    static x::control::State<synnax::channel::Key>
    arc_at(const x::control::Authority authority) {
        return {.subject = ARC, .resource = 1, .authority = authority};
    }

    Tied raise(const x::control::Authority authority = 255) {
        return this->states.set_authority(ARC, 1, 1, authority);
    }

    void write(const double v) { this->states.route(sample(v), ARC, this->publish); }
};
}

/// @brief it should let a writer at the authority of the holder of a shared channel
/// write at once, and still stop one below it.
TEST(StatesTest, WritesBesideTheHolderOfASharedChannel) {
    TieRig r({1});
    r.write(1);
    ASSERT_TRUE(r.published.empty());
    ASSERT_TRUE(r.raise(254).channels.empty());
    r.write(2);
    ASSERT_TRUE(r.published.empty());
    ASSERT_TRUE(r.raise().channels.empty());
    r.write(3);
    ASSERT_EQ(r.published, std::vector<double>{3});
    ASSERT_TRUE(r.states.is_authorized(1, ARC));
    ASSERT_EQ(r.states.writable(ARC, {1}), std::vector<synnax::channel::Key>{1});
    r.raise(200);
    r.write(4);
    ASSERT_EQ(r.published, std::vector<double>{3});
}

/// @brief it should let both local writers of a shared channel write at one authority.
TEST(StatesTest, TwoLocalWritersShareAChannelAtOneAuthority) {
    States states;
    states.set({});
    states.opened_on_core(ARC, 1, {1});
    states.open_gate(ARC, 1, {1}, {200});
    states.opened_on_core(OPERATOR, 2, {1});
    states.open_gate(OPERATOR, 2, {1}, {200});
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

/// @brief it should keep a shared channel with the outside holder at a tie while the
/// Core is lost.
TEST(StatesTest, ALostCoreEndsTheShareOfAChannel) {
    TieRig r({1});
    r.raise();
    r.states.disconnect();
    r.write(1);
    ASSERT_TRUE(r.published.empty());
}

/// @brief it should hold the frames of a tied channel, then publish them once and in
/// order with the time of their write when the Core gives the channel to the writer.
TEST(StatesTest, PublishesTheHeldFramesOfAWonTie) {
    TieRig r;
    const auto tied = r.raise();
    ASSERT_EQ(tied.channels, std::vector<synnax::channel::Key>{1});
    ASSERT_EQ(tied.authorities, std::vector<x::control::Authority>{255});
    const auto written = r.now;
    r.write(1);
    r.write(2);
    ASSERT_TRUE(r.published.empty());
    r.now += std::chrono::seconds(1);
    r.states.settle(ARC, tied.id, {TieRig::arc_at(255)});
    const std::vector<double> held{1, 2};
    ASSERT_EQ(r.published, held);
    ASSERT_EQ(r.at, std::optional(written));
    r.write(3);
    const std::vector<double> all{1, 2, 3};
    ASSERT_EQ(r.published, all);
    ASSERT_FALSE(r.states.is_authorized(1, OPERATOR));
}

/// @brief it should drop the frames of a tied channel when the Core keeps the holder.
TEST(StatesTest, DropsTheHeldFramesOfALostTie) {
    TieRig r;
    const auto tied = r.raise();
    r.write(1);
    r.states.settle(ARC, tied.id, {TieRig::operator_at(255)});
    r.write(2);
    ASSERT_TRUE(r.published.empty());
    ASSERT_TRUE(r.states.is_authorized(1, OPERATOR));
}

/// @brief it should keep waiting when the Core does not say who holds the channel, so a
/// transfer can still decide.
TEST(StatesTest, AnUnknownHolderLeavesATieOpen) {
    TieRig r;
    const auto tied = r.raise();
    r.write(1);
    r.states.settle(ARC, tied.id, {});
    ASSERT_TRUE(r.published.empty());
    acquire(r.states, ARC, 255);
    ASSERT_EQ(r.published, std::vector<double>{1});
}

/// @brief it should publish a channel with no tie at once, also from a frame that
/// holds a tied one.
TEST(StatesTest, AnUntiedChannelDoesNotWait) {
    TieRig r;
    const auto tied = r.states.set_authority(ARC, 1, {1, 2}, {255});
    ASSERT_EQ(tied.channels, std::vector<synnax::channel::Key>{1});
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(1.0));
    fr.emplace(2, x::telem::Series(2.0));
    const auto routed = r.states.route(fr, ARC, r.publish);
    ASSERT_FALSE(routed.checked);
    ASSERT_EQ(r.untied, std::vector<double>{2});
    ASSERT_TRUE(r.published.empty());
    r.states.settle(ARC, tied.id, {TieRig::arc_at(255)});
    ASSERT_EQ(r.published, std::vector<double>{1});
    ASSERT_EQ(r.untied, std::vector<double>{2});
}

/// @brief it should let other writers publish while a tie waits.
TEST(StatesTest, ATieDoesNotHoldOtherWriters) {
    TieRig r;
    r.raise();
    r.states.route(sample(1), OPERATOR, r.publish);
    ASSERT_EQ(r.published, std::vector<double>{1});
}

/// @brief it should end the wait at a transfer that gives the channel to the writer at
/// the authority of the raise, and not at one from before the raise.
TEST(StatesTest, ATransferToTheWriterEndsItsWait) {
    TieRig r;
    const auto tied = r.raise();
    r.write(1);
    acquire(r.states, ARC, 100);
    r.write(2);
    ASSERT_TRUE(r.published.empty());
    acquire(r.states, ARC, 255);
    const std::vector<double> want{1, 2};
    ASSERT_EQ(r.published, want);
    r.states.settle(ARC, tied.id, {TieRig::arc_at(255)});
    ASSERT_EQ(r.published, want);
}

/// @brief it should drop frames that waited for the longest time, at the decision, at
/// a transfer, and at the next frame.
TEST(StatesTest, DropsFramesThatWaitTooLong) {
    const auto limit = States::MAX_TIE_WAIT.chrono();
    TieRig decided;
    const auto tied = decided.raise();
    decided.write(1);
    decided.now += limit;
    decided.states.settle(ARC, tied.id, {TieRig::arc_at(255)});
    ASSERT_TRUE(decided.published.empty());
    decided.write(2);
    ASSERT_EQ(decided.published, std::vector<double>{2});

    TieRig transferred;
    transferred.raise();
    transferred.write(1);
    transferred.now += limit;
    acquire(transferred.states, ARC, 255);
    ASSERT_TRUE(transferred.published.empty());

    TieRig written;
    written.raise();
    written.write(1);
    written.now += limit;
    written.write(2);
    acquire(written.states, ARC, 255);
    ASSERT_TRUE(written.published.empty());
}

/// @brief it should drop the frames of a tie that holds too many.
TEST(StatesTest, DropsATieWithTooManyFrames) {
    TieRig r;
    const auto tied = r.raise();
    for (size_t i = 0; i <= States::MAX_HELD; i++)
        r.write(1);
    r.states.settle(ARC, tied.id, {TieRig::arc_at(255)});
    ASSERT_TRUE(r.published.empty());
}

/// @brief it should drop the frames of a tie when the Core is lost, the stream of the
/// writer is lost, or the writer closes or gives way to a new one.
TEST(StatesTest, AnEndedWriterDropsItsTie) {
    const std::vector<std::function<void(States &)>> ends{
        [](States &s) { s.disconnect(); },
        [](States &s) { s.closed_on_core(ARC, 1); },
        [](States &s) { s.close_gate(ARC, 1); },
        [](States &s) { s.open_gate(ARC, 2, {1}, {100}); },
    };
    for (const auto &end: ends) {
        TieRig r;
        const auto tied = r.raise();
        r.write(1);
        end(r.states);
        r.states.settle(ARC, tied.id, {TieRig::arc_at(255)});
        acquire(r.states, ARC, 255);
        ASSERT_TRUE(r.published.empty());
    }
}

/// @brief it should drop the frames of a tie at a new authority, and ignore the
/// decision of the old tie in the wait of a new one.
TEST(StatesTest, ANewAuthorityEndsATie) {
    TieRig r;
    const auto first = r.raise();
    r.write(1);
    r.raise(200);
    r.write(2);
    const auto second = r.raise();
    ASSERT_NE(first.id, second.id);
    r.write(3);
    r.states.settle(ARC, first.id, {TieRig::arc_at(255)});
    ASSERT_TRUE(r.published.empty());
    r.states.settle(ARC, second.id, {TieRig::arc_at(255)});
    ASSERT_EQ(r.published, std::vector<double>{3});
}

/// @brief it should keep the wait when the writer sets the same authority again.
TEST(StatesTest, TheSameAuthorityKeepsATie) {
    TieRig r;
    const auto tied = r.raise();
    r.write(1);
    ASSERT_TRUE(r.raise().channels.empty());
    r.states.settle(ARC, tied.id, {TieRig::arc_at(255)});
    ASSERT_EQ(r.published, std::vector<double>{1});
}

/// @brief it should ask the Core about a tie of two local writers, since the earlier
/// gate on the Core wins it.
TEST(StatesTest, TheCoreDecidesATieOfTwoLocalWriters) {
    TieRig r;
    r.states.set({});
    r.states.opened_on_core(OPERATOR, 2);
    r.states.open_gate(OPERATOR, 2, {1}, {200});
    ASSERT_TRUE(r.states.is_authorized(1, OPERATOR));
    const auto tied = r.raise(200);
    ASSERT_EQ(tied.channels, std::vector<synnax::channel::Key>{1});
    r.write(1);
    ASSERT_TRUE(r.published.empty());
    r.states.settle(ARC, tied.id, {TieRig::arc_at(200)});
    ASSERT_EQ(r.published, std::vector<double>{1});
    ASSERT_FALSE(r.states.is_authorized(1, OPERATOR));
}

/// @brief it should keep the order of frames when a read of the control state holds
/// the bus while a tie waits.
TEST(StatesTest, AHoldKeepsTheOrderOfATie) {
    TieRig r;
    const auto tied = r.raise();
    r.write(1);
    r.states.hold();
    r.write(2);
    r.states.set({TieRig::operator_at(255)});
    r.write(3);
    ASSERT_TRUE(r.published.empty());
    r.states.settle(ARC, tied.id, {TieRig::arc_at(255)});
    const std::vector<double> want{1, 2, 3};
    ASSERT_EQ(r.published, want);
}
}
