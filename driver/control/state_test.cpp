// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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

TEST(StatesTest, MoveFilterAllPass) {
    States states;
    acquire(states, ARC, 200);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(99.0)));
    auto filtered = states.filter(std::move(frame), ARC);
    ASSERT_EQ(filtered.size(), 2);
    ASSERT_FLOAT_EQ(filtered.at<float>(1, 0), 42.0f);
    ASSERT_FLOAT_EQ(filtered.at<float>(2, 0), 99.0f);
}

TEST(StatesTest, MoveFilterPartialPass) {
    States states;
    acquire(states, OPERATOR, 250);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(99.0)));
    auto filtered = states.filter(std::move(frame), ARC);
    ASSERT_EQ(filtered.size(), 1);
    ASSERT_FLOAT_EQ(filtered.at<float>(2, 0), 99.0f);
}

TEST(StatesTest, MoveFilterNonePass) {
    States states;
    acquire(states, OPERATOR, 250);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    auto filtered = states.filter(std::move(frame), ARC);
    ASSERT_TRUE(filtered.empty());
}

TEST(StatesTest, MoveFilterEmptyFrame) {
    States states;
    x::telem::Frame frame;
    auto filtered = states.filter(std::move(frame), ARC);
    ASSERT_TRUE(filtered.empty());
}

TEST(StatesTest, ApplyIncreaseUpdatesState) {
    States states;
    states.apply_increase(ARC, 1, 200);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ApplyIncreaseOverridesLowerAuthority) {
    States states;
    states.apply_increase(ARC, 1, 100);
    states.apply_increase(OPERATOR, 1, 200);
    ASSERT_FALSE(states.is_authorized(1, ARC));
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ApplyIncreaseIgnoresEqualAuthority) {
    States states;
    states.apply_increase(ARC, 1, 200);
    states.apply_increase(OPERATOR, 1, 200);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_FALSE(states.is_authorized(1, OPERATOR));
}

TEST(StatesTest, ApplyIncreaseIgnoresLowerAuthority) {
    States states;
    states.apply_increase(ARC, 1, 200);
    states.apply_increase(OPERATOR, 1, 100);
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
    states.apply_increase(ARC, 1, 200);
    states.apply_increase(ARC, 2, 200);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(2.0)));
    ASSERT_TRUE(states.all_authorized(frame, ARC));
}

TEST(StatesTest, AllAuthorizedFalseWhenOneUnauthorized) {
    States states;
    states.apply_increase(ARC, 1, 200);
    states.apply_increase(OPERATOR, 2, 200);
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
    states.apply_increase(ARC, 1, 200);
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
    states.apply_increase(ARC, 1, 200);
    auto series = x::telem::Series(std::vector<float>{1.0f});
    states.apply(series);
    ASSERT_TRUE(states.is_authorized(1, ARC));
}

TEST(StatesTest, SetReplacesTheMirror) {
    States states;
    states.apply_increase(ARC, 1, 200);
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
    states.apply_increase(ARC, 1, 200);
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
}

/// @brief it should publish nothing while a hold lasts, then publish the held frames
/// of a subject with authority in order, and drop the held frames of one without it.
TEST(StatesTest, HoldPublishesHeldFramesAfterSet) {
    States states;
    std::vector<double> published;
    const Publish publish = [&](const x::telem::Frame &fr) {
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
    const Publish publish = [&](const x::telem::Frame &fr) {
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
    const Publish publish = [&](const x::telem::Frame &fr) {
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
    const Publish publish = [&](const x::telem::Frame &fr) {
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
    const Publish publish = [&](const x::telem::Frame &fr) {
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
/// a read that it ignores or an increase that changes nothing.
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
    states.apply_increase(OPERATOR, 1, 200);
    ASSERT_EQ(calls, 3);
    states.apply_increase(ARC, 1, 200);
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
    ASSERT_EQ(holder.subject, OPERATOR);
    ASSERT_EQ(holder.authority, 200);
    ASSERT_FALSE(states.holder(2).has_value());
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
    const Publish publish = [&](const x::telem::Frame &fr) {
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
    const Publish publish = [&](const x::telem::Frame &fr) {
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

/// @brief it should apply an increase to each channel under one call, with one
/// authority for all channels or one per channel, and call each listener once.
TEST(StatesTest, ApplyIncreaseSetsEachChannel) {
    States states;
    int calls = 0;
    states.watch([&calls] { calls++; });
    states.apply_increase(OPERATOR, std::vector<synnax::channel::Key>{1, 2}, {150});
    ASSERT_EQ(calls, 1);
    ASSERT_TRUE(states.is_authorized(1, OPERATOR));
    ASSERT_TRUE(states.is_authorized(2, OPERATOR));
    states.apply_increase(ARC, std::vector<synnax::channel::Key>{1, 2}, {200, 100});
    ASSERT_EQ(calls, 2);
    ASSERT_TRUE(states.is_authorized(1, ARC));
    ASSERT_TRUE(states.is_authorized(2, OPERATOR));
    states.apply_increase(ARC, std::vector<synnax::channel::Key>{2}, {150});
    ASSERT_EQ(calls, 2);
}
}
