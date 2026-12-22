// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <future>
#include <memory>
#include <numeric>
#include <optional>
#include <stdexcept>
#include <thread>

#include "gtest/gtest.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/bypass/pipeline/streamer.h"
#include "driver/pipeline/control.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::bypass::pipeline {
const x::control::Subject TEST_SUBJECT{"test_writer", "tw-1"};
const x::breaker::Config TEST_BREAKER{
    .name = "test_streamer",
    .base_interval = x::telem::MILLISECOND,
    .max_retries = 2,
    .scale = 1,
    .max_interval = x::telem::MILLISECOND,
};

namespace {
/// @brief returns channels with no index for the given keys.
std::vector<synnax::channel::Channel>
unindexed(const std::vector<synnax::channel::Key> &keys) {
    std::vector<synnax::channel::Channel> channels(keys.size());
    for (size_t i = 0; i < keys.size(); i++)
        channels[i].key = keys[i];
    return channels;
}

std::shared_ptr<::driver::pipeline::testutil::StreamerFactory> failing_core_factory(
    std::vector<x::errors::Error> open_errors,
    std::vector<::driver::pipeline::testutil::StreamerConfig> configs = {
        {std::make_shared<std::vector<x::telem::Frame>>(), {}, x::errors::NIL}
    }
) {
    return std::make_shared<::driver::pipeline::testutil::StreamerFactory>(
        std::move(configs),
        std::move(open_errors)
    );
}

/// @brief a Core streamer that resolves handled once its first frame is handled, which
/// is when the bypass Streamer calls read() a second time.
class HandledStreamer final : public ::driver::pipeline::Streamer {
    std::unique_ptr<::driver::pipeline::Streamer> inner;
    std::promise<void> &handled;
    size_t reads = 0;

public:
    HandledStreamer(
        std::unique_ptr<::driver::pipeline::Streamer> inner,
        std::promise<void> &handled
    ):
        inner(std::move(inner)), handled(handled) {}

    std::pair<x::telem::Frame, x::errors::Error> read() override {
        if (++this->reads == 2) this->handled.set_value();
        return this->inner->read();
    }

    x::errors::Error close() override { return this->inner->close(); }

    void close_send() override { this->inner->close_send(); }

    x::errors::Error
    set_channels(const std::vector<synnax::channel::Key> &channels) override {
        return this->inner->set_channels(channels);
    }
};

/// @brief opens one HandledStreamer over the given factory.
class HandledStreamerFactory final : public ::driver::pipeline::StreamerFactory {
    std::shared_ptr<::driver::pipeline::StreamerFactory> inner;

public:
    std::promise<void> handled;

    explicit HandledStreamerFactory(
        std::shared_ptr<::driver::pipeline::StreamerFactory> inner
    ):
        inner(std::move(inner)) {}

    std::pair<std::unique_ptr<::driver::pipeline::Streamer>, x::errors::Error>
    open_streamer(
        synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        auto [streamer, err] = this->inner->open_streamer(std::move(config), canceler);
        if (err) return {nullptr, err};
        return {
            std::make_unique<HandledStreamer>(std::move(streamer), this->handled),
            x::errors::NIL,
        };
    }
};

/// @returns a streamer of channel 1 that reads frames from bus and from a Core that
/// sends the frames in reads.
std::unique_ptr<::driver::pipeline::Streamer> open_test_streamer(
    const std::shared_ptr<Bus> &bus,
    const std::shared_ptr<std::vector<x::telem::Frame>> &reads
) {
    StreamerFactory factory(
        ::driver::pipeline::testutil::simple_streamer_factory({1}, reads),
        bus,
        TEST_SUBJECT,
        TEST_BREAKER
    );
    return ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
}

x::telem::Frame float_frame(const float value) {
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(value));
    return frame;
}
}

TEST(StreamerTest, DeliversLocalBusFrames) {
    auto bus = std::make_shared<Bus>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto streamer = open_test_streamer(bus, reads);
    bus->publish(float_frame(42));
    auto frame = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(frame.size(), 1);
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

/// @brief it should give a waiting bus frame with the time it was published, and
/// nothing once no frame waits.
TEST(StreamerTest, PollGivesTheArrivalTime) {
    auto bus = std::make_shared<Bus>();
    auto streamer = open_test_streamer(
        bus,
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    const auto before = std::chrono::steady_clock::now();
    bus->publish(float_frame(42));
    const auto after = std::chrono::steady_clock::now();
    std::this_thread::sleep_for(std::chrono::milliseconds(5));
    const auto arrival = streamer->poll();
    ASSERT_TRUE(arrival.has_value());
    EXPECT_EQ(arrival.value().frame.at<float>(1, 0), 42);
    EXPECT_GE(arrival.value().at, before);
    EXPECT_LE(arrival.value().at, after);
    EXPECT_FALSE(streamer->poll().has_value());
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

/// @brief it should give a waiting Core frame with a time before the poll.
TEST(StreamerTest, PollGivesCoreFrames) {
    auto bus = std::make_shared<Bus>();
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(float_frame(7));
    auto streamer = open_test_streamer(bus, reads);
    std::optional<::driver::pipeline::Arrival> arrival;
    ASSERT_EVENTUALLY_TRUE((arrival = streamer->poll()).has_value());
    EXPECT_EQ(arrival.value().frame.at<float>(1, 0), 7);
    EXPECT_LE(arrival.value().at, std::chrono::steady_clock::now());
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

/// @brief it should deliver bus frames of the channels that set_channels names, and
/// not of the channels it replaced.
TEST(StreamerTest, SetChannelsReplacesBusChannels) {
    auto bus = std::make_shared<Bus>();
    auto mock_factory = ::driver::pipeline::testutil::simple_streamer_factory(
        {1},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_NIL(streamer->set_channels({2}));
    bus->publish(x::telem::Frame(1, x::telem::Series(1.0f)));
    bus->publish(x::telem::Frame(2, x::telem::Series(2.0f)));
    auto frame = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(frame.size(), 1);
    ASSERT_TRUE(frame.contains(2));
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

/// @brief it should keep its bus channels and return the error when the Core half
/// rejects a channel set.
TEST(StreamerTest, SetChannelsKeepsBusChannelsWhenCoreRejects) {
    auto bus = std::make_shared<Bus>();
    auto sets = std::make_shared<::driver::pipeline::testutil::ChannelSets>();
    auto mock_factory = failing_core_factory(
        {},
        {{std::make_shared<std::vector<x::telem::Frame>>(),
          {},
          x::errors::NIL,
          sets,
          x::errors::VALIDATION}}
    );
    StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_OCCURRED_AS(streamer->set_channels({2}), x::errors::VALIDATION);
    bus->publish(x::telem::Frame(2, x::telem::Series(2.0f)));
    bus->publish(x::telem::Frame(1, x::telem::Series(1.0f)));
    auto frame = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(frame.size(), 1);
    ASSERT_TRUE(frame.contains(1));
    ASSERT_EQ(sets->snapshot(), std::vector<std::vector<synnax::channel::Key>>{{2}});
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

/// @brief it should give the Core half the channels set while the Core was unreachable
/// once it reopens.
TEST(StreamerTest, ReopensCoreWithChannelsSetWhileUnreachable) {
    auto bus = std::make_shared<Bus>();
    auto sets = std::make_shared<::driver::pipeline::testutil::ChannelSets>();
    auto mock_factory = failing_core_factory(
        {freighter::UNREACHABLE, freighter::UNREACHABLE, freighter::UNREACHABLE},
        {{std::make_shared<std::vector<x::telem::Frame>>(), {}, x::errors::NIL, sets}}
    );
    StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_NIL(streamer->set_channels({2}));
    ASSERT_EVENTUALLY_GE(mock_factory->streamer_opens.load(), 4);
    streamer->close_send();
    ASSERT_NIL(streamer->close());
    const std::vector<synnax::channel::Key> want{2};
    const auto calls = sets->snapshot();
    EXPECT_TRUE(
        mock_factory->config.channels == want ||
        (!calls.empty() && calls.back() == want)
    );
}

TEST(StreamerTest, DeliversCoreFrames) {
    auto bus = std::make_shared<Bus>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(float_frame(99));
    auto streamer = open_test_streamer(bus, reads);
    auto frame = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(frame.size(), 1);
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

TEST(StreamerTest, CloseSendDelegatesToCore) {
    auto bus = std::make_shared<Bus>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto streamer = open_test_streamer(bus, reads);
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

/// @brief it should open the Core streamer before open_streamer returns.
TEST(StreamerTest, OpensCoreBeforeReturning) {
    auto bus = std::make_shared<Bus>();
    auto mock_factory = failing_core_factory({});
    StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_EQ(mock_factory->streamer_opens.load(), 1);
    ASSERT_NIL(streamer->close());
}

/// @brief it should return a Core open error that is not transient, without retry.
TEST(StreamerTest, ReturnsNonTransientOpenError) {
    for (const auto &open_err: {x::errors::VALIDATION, x::errors::UNKNOWN}) {
        auto bus = std::make_shared<Bus>();
        auto mock_factory = failing_core_factory({open_err});
        StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
        ASSERT_OCCURRED_AS_P(
            factory.open_streamer({.channels = {1}}, nullptr),
            open_err
        );
        ASSERT_EQ(mock_factory->streamer_opens.load(), 1);
    }
}

/// @brief it should deliver local frames while the Core streamer fails to open as
/// unreachable.
TEST(StreamerTest, DeliversLocalFramesWhileCoreIsUnreachable) {
    auto bus = std::make_shared<Bus>();
    auto mock_factory = failing_core_factory(
        std::vector(10000, freighter::UNREACHABLE)
    );
    StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_EVENTUALLY_GE(mock_factory->streamer_opens.load(), 5);
    for (const float value: {1.0f, 2.0f}) {
        bus->publish(float_frame(value));
        auto frame = ASSERT_NIL_P(streamer->read());
        ASSERT_EQ(frame.at<float>(1, 0), value);
    }
    ASSERT_NIL(streamer->close());
}

/// @brief reads Core frames through a Core streamer that fails with read_err, and
/// checks that the streamer reopens and delivers Core frames again.
void reopens_core_after(const x::errors::Error &read_err) {
    auto first_reads = std::make_shared<std::vector<x::telem::Frame>>();
    first_reads->push_back(float_frame(1));
    first_reads->emplace_back();
    auto first_errors = std::make_shared<std::vector<x::errors::Error>>(
        std::vector{x::errors::NIL, read_err}
    );
    auto second_reads = std::make_shared<std::vector<x::telem::Frame>>();
    second_reads->push_back(float_frame(2));
    auto bus = std::make_shared<Bus>();
    auto mock_factory = failing_core_factory(
        {x::errors::NIL, read_err},
        {
            {first_reads, first_errors, x::errors::NIL},
            {second_reads, {}, x::errors::NIL},
        }
    );
    StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    auto first = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(first.at<float>(1, 0), 1.0f);
    auto second = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(second.at<float>(1, 0), 2.0f);
    ASSERT_EQ(mock_factory->streamer_opens.load(), 3);
    ASSERT_NIL(streamer->close());
}

/// @brief it should reopen the Core streamer after a transient or interrupted Core
/// error, and deliver Core frames again.
TEST(StreamerTest, ReopensCoreAfterTransientError) {
    for (const auto &read_err:
         {freighter::UNREACHABLE,
          freighter::TRANSPORT,
          synnax::errors::LICENSE_MISSING,
          synnax::errors::INTERRUPTED})
        reopens_core_after(read_err);
}

/// @brief it should let a control pipeline write local frames to its sink while the
/// Core is unreachable.
TEST(StreamerTest, ControlPipelineWritesLocalFramesWhileCoreIsUnreachable) {
    auto bus = std::make_shared<Bus>();
    auto mock_factory = failing_core_factory(
        std::vector(10000, freighter::UNREACHABLE)
    );
    auto factory = std::make_shared<StreamerFactory>(
        mock_factory,
        bus,
        TEST_SUBJECT,
        TEST_BREAKER
    );
    auto sink = std::make_shared<::driver::pipeline::testutil::Sink>();
    ::driver::pipeline::Control control(factory, {.channels = {1}}, sink, TEST_BREAKER);
    control.start();
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_EQ(sink->opens.load(), 1);
    bus->publish(float_frame(1));
    bus->publish(float_frame(2));
    ASSERT_EVENTUALLY_EQ(sink->writes->size(), 2);
    ASSERT_GE(mock_factory->streamer_opens.load(), 1);
    control.stop();
    ASSERT_NIL(sink->stop_err);
    ASSERT_EQ(sink->opens.load(), 1);
}

TEST(StreamerTest, InjectsExcludeGroupsFromSubjectGroup) {
    auto bus = std::make_shared<Bus>();
    const x::control::Subject grouped_subject{"grouped_writer", "gw-1", 42};
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(float_frame(99));
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::StreamerFactory>(
        std::vector{
            ::driver::pipeline::testutil::StreamerConfig{reads, {}, x::errors::NIL}
        }
    );
    StreamerFactory factory(mock_factory, bus, grouped_subject, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_EQ(mock_factory->config.exclude_groups.size(), 1);
    ASSERT_EQ(mock_factory->config.exclude_groups[0], 42);
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

TEST(StreamerTest, DoesNotInjectExcludeGroupsWhenGroupIsZero) {
    auto bus = std::make_shared<Bus>();
    const x::control::Subject no_group_subject{"no_group", "ng-1", 0};
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(float_frame(99));
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::StreamerFactory>(
        std::vector{
            ::driver::pipeline::testutil::StreamerConfig{reads, {}, x::errors::NIL}
        }
    );
    StreamerFactory factory(mock_factory, bus, no_group_subject, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_TRUE(mock_factory->config.exclude_groups.empty());
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

/// @brief it should end read with a Core read error that is not an outage.
TEST(StreamerTest, NonOutageReadErrorEndsRead) {
    auto bus = std::make_shared<Bus>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(float_frame(99));
    reads->emplace_back();
    auto read_errors = std::make_shared<std::vector<x::errors::Error>>();
    read_errors->push_back(x::errors::NIL);
    read_errors->push_back(x::errors::VALIDATION);
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::StreamerFactory>(
        std::vector{::driver::pipeline::testutil::StreamerConfig{
            reads,
            read_errors,
            x::errors::NIL
        }}
    );
    StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    auto first = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(first.size(), 1);
    ASSERT_OCCURRED_AS_P(streamer->read(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(streamer->close(), x::errors::VALIDATION);
}

TEST(StreamerTest, ReadWakesOnLocalPushNotification) {
    auto bus = std::make_shared<Bus>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto streamer = open_test_streamer(bus, reads);
    std::thread publisher([&bus] {
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
        x::telem::Frame frame;
        frame.emplace(1, x::telem::Series(static_cast<float>(77.0)));
        bus->publish(frame);
    });
    auto frame = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(frame.size(), 1);
    publisher.join();
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

TEST(StreamerTest, LocalFramesTakePriorityOverCoreFrames) {
    auto bus = std::make_shared<Bus>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(float_frame(1));
    auto streamer = open_test_streamer(bus, reads);
    std::this_thread::sleep_for(std::chrono::milliseconds(10));
    bus->publish(float_frame(2));
    auto first = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(first.at<float>(1, 0), 2.0f);
    auto second = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(second.at<float>(1, 0), 1.0f);
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

TEST(StreamerTest, CloseWithoutPriorCloseSendShutsDownCleanly) {
    auto bus = std::make_shared<Bus>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto streamer = open_test_streamer(bus, reads);
    ASSERT_NIL(streamer->close());
}

TEST(StreamerTest, DoubleCloseIsIdempotent) {
    auto bus = std::make_shared<Bus>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto streamer = open_test_streamer(bus, reads);
    streamer->close_send();
    ASSERT_NIL(streamer->close());
    ASSERT_NIL(streamer->close());
}

/// @brief it should give the frames of a local writer places in the stretch of that
/// writer, whatever alignments the Core gives the same channel.
TEST(StreamerTest, KeepsTheAlignmentsOfALocalWriterApartFromTheCore) {
    auto bus = std::make_shared<Bus>();
    bus->register_channels(unindexed({1}));
    const auto origin = std::make_shared<const Origin>(
        1,
        std::vector<std::vector<synnax::channel::Key>>{}
    );
    bus->open_writer(origin);

    const x::telem::Alignment from_core(2U << 30, 3);
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame core_frame;
    auto core_series = x::telem::Series(99.0f);
    core_series.alignment = from_core;
    core_frame.emplace(1, std::move(core_series));
    reads->push_back(std::move(core_frame));
    auto core_factory = std::make_shared<HandledStreamerFactory>(
        ::driver::pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    auto handled = core_factory->handled.get_future();
    StreamerFactory factory(core_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_EQ(handled.wait_for(std::chrono::seconds(5)), std::future_status::ready);

    std::vector<x::telem::Alignment> local;
    for (const auto value: {1.0f, 2.0f}) {
        bus->publish(float_frame(value), *origin);
        while (true) {
            const auto frame = ASSERT_NIL_P(streamer->read());
            const auto alignment = frame.series->at(0).alignment;
            if (alignment == from_core) continue;
            local.push_back(alignment);
            break;
        }
    }
    EXPECT_GE(local[0].domain_index(), FIRST_STRETCH);
    EXPECT_EQ(local[0].sample_index(), 0);
    EXPECT_EQ(local[1].domain_index(), local[0].domain_index());
    EXPECT_EQ(local[1].sample_index(), 1);

    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

namespace {
/// @brief channel 1 is an index, and channel 2 holds data on it.
constexpr synnax::channel::Key INDEX = 1, NOTE = 2;

/// @returns stamps of INDEX in a stretch of the Core, and a note at each stamp when
/// noted is true.
x::telem::Frame core_stamps(const std::vector<std::int64_t> &stamps, const bool noted) {
    x::telem::Frame frame(2);
    const auto add = [&frame](const auto key, x::telem::Series &&series) {
        series.alignment = x::telem::Alignment(4, 0);
        series.clock = INDEX;
        frame.emplace(key, std::move(series));
    };
    add(INDEX, x::telem::Series(stamps));
    if (noted) add(NOTE, x::telem::Series(std::vector<float>(stamps.size(), 7)));
    frame.add_index_times();
    return frame;
}

/// @brief gives a streamer of INDEX and NOTE the stamps from_bus of INDEX from the bus,
/// and then core from the Core.
/// @returns the frames of the Core that the streamer gives.
std::vector<x::telem::Frame> after_local_stamps(
    std::vector<x::telem::Frame> core,
    const std::vector<std::int64_t> &from_bus = {11, 12, 13, 14, 15}
) {
    const auto bus = std::make_shared<Bus>();
    synnax::channel::Channel index, note;
    index.key = index.index = INDEX;
    index.is_index = true;
    note.key = NOTE;
    note.index = INDEX;
    bus->register_channels({index, note});
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    // The first Core open fails, so no Core frame waits before the bus frame.
    StreamerFactory factory(
        failing_core_factory({freighter::UNREACHABLE}, {{reads, {}, x::errors::NIL}}),
        bus,
        TEST_SUBJECT,
        {.name = "after_local_stamps",
         .base_interval = 50 * x::telem::MILLISECOND,
         .max_retries = 2,
         .scale = 1,
         .max_interval = 50 * x::telem::MILLISECOND}
    );
    for (auto &frame: core)
        reads->push_back(std::move(frame));
    // The marker shows that the streamer gave every frame before it.
    reads->push_back(float_frame(0));
    reads->back().series->at(0).clock = 0;
    auto streamer = ASSERT_NIL_P(
        factory.open_streamer({.channels = {INDEX, NOTE}}, nullptr)
    );
    x::telem::Frame local;
    local.emplace(INDEX, x::telem::Series(from_bus));
    bus->publish(local);
    const auto first = ASSERT_NIL_P(streamer->read());
    EXPECT_GE(first.series->at(0).alignment.domain_index(), FIRST_STRETCH);
    std::vector<x::telem::Frame> given;
    while (true) {
        auto frame = ASSERT_NIL_P(streamer->read());
        if (frame.series->at(0).clock == 0) break;
        given.push_back(std::move(frame));
    }
    streamer->close_send();
    EXPECT_NIL(streamer->close());
    return given;
}
}

/// @brief it should give the stamps of an index once when the Core sends them again
/// beside the data of another writer, and keep them as the time of that data.
TEST(StreamerTest, GivesTheStampsOfTheBusOnce) {
    std::vector<x::telem::Frame> core;
    core.push_back(core_stamps({11, 12, 13, 14, 15}, true));
    const auto given = after_local_stamps(std::move(core));
    ASSERT_EQ(given.size(), 1);
    ASSERT_EQ(given[0].size(), 1);
    EXPECT_EQ(given[0].channels->at(0), NOTE);
    ASSERT_NE(given[0].times, nullptr);
    ASSERT_EQ(given[0].times->size(), 1);
    EXPECT_EQ(
        given[0].times->at(0).series.values<std::int64_t>(),
        (std::vector<std::int64_t>{11, 12, 13, 14, 15})
    );
}

/// @brief it should give no Core frame that holds only stamps that the bus gave.
TEST(StreamerTest, GivesNoFrameOfOnlyTheStampsOfTheBus) {
    std::vector<x::telem::Frame> core;
    core.push_back(core_stamps({14, 15}, false));
    EXPECT_TRUE(after_local_stamps(std::move(core)).empty());
}

/// @brief it should give the stamps of an index from the Core that the bus did not
/// give: those past its last one, and those of a backfill before its first one.
TEST(StreamerTest, GivesTheStampsOfTheCoreThatTheBusDidNotGive) {
    std::vector<x::telem::Frame> core;
    core.push_back(core_stamps({15, 16}, true));
    core.push_back(core_stamps({3, 4}, true));
    const auto given = after_local_stamps(std::move(core));
    ASSERT_EQ(given.size(), 2);
    EXPECT_EQ(given[0].size(), 2);
    EXPECT_EQ(given[1].size(), 2);
}

/// @brief it should give the stamps of an index from the Core that lie in a gap between
/// two stamps of the bus, since the bus did not give them.
TEST(StreamerTest, GivesTheStampsOfTheCoreInAGapOfTheBus) {
    std::vector<x::telem::Frame> core;
    core.push_back(core_stamps({15, 16}, true));
    core.push_back(core_stamps({17, 18}, false));
    const auto given = after_local_stamps(std::move(core), {11, 12, 21, 22});
    ASSERT_EQ(given.size(), 2);
    ASSERT_EQ(given[0].size(), 2);
    EXPECT_EQ(
        given[0].series->at(0).values<std::int64_t>(),
        (std::vector<std::int64_t>{15, 16})
    );
    EXPECT_EQ(
        given[1].series->at(0).values<std::int64_t>(),
        (std::vector<std::int64_t>{17, 18})
    );
}

/// @brief it should give old and new stamps of the bus once in a stream that is longer
/// than what it keeps.
TEST(StreamerTest, GivesTheStampsOfALongStreamOnce) {
    constexpr std::int64_t COUNT = 5 * Shown::KEPT;
    std::vector<std::int64_t> stamps(COUNT);
    std::ranges::iota(stamps, 1);
    std::vector<x::telem::Frame> core;
    core.push_back(core_stamps({1, 2}, false));
    core.push_back(core_stamps({COUNT / 2, COUNT / 2 + 1}, false));
    core.push_back(core_stamps({COUNT - 1, COUNT}, false));
    core.push_back(core_stamps({COUNT, COUNT + 1}, false));
    const auto given = after_local_stamps(std::move(core), stamps);
    ASSERT_EQ(given.size(), 1);
    EXPECT_EQ(
        given[0].series->at(0).values<std::int64_t>(),
        (std::vector<std::int64_t>{COUNT, COUNT + 1})
    );
}

/// @brief it should count a stamp in a gap as given only once the gap is older than the
/// stamps that it keeps.
TEST(ShownTest, CountsAStampInAnOldGapAsGiven) {
    Shown shown;
    shown.add({1, 2, 11, 12});
    EXPECT_FALSE(shown.holds({5}));
    std::vector<std::int64_t> later(2 * Shown::KEPT);
    std::ranges::iota(later, 13);
    later.back() += 10;
    shown.add(later);
    EXPECT_TRUE(shown.holds({1, 2}));
    EXPECT_TRUE(shown.holds({5}));
    EXPECT_FALSE(shown.holds({0}));
    EXPECT_FALSE(shown.holds({later.back() - 5}));
    EXPECT_TRUE(shown.holds({later.back()}));
}

/// @brief it should know the stamps that the bus gave when two local writers give them
/// out of order, and not those between them.
TEST(ShownTest, HoldsTheStampsThatCameOutOfOrder) {
    Shown shown;
    shown.add({20, 30});
    shown.add({15, 25});
    EXPECT_TRUE(shown.holds({15, 20, 25, 30}));
    EXPECT_TRUE(shown.holds({20, 25}));
    EXPECT_FALSE(shown.holds({15, 16}));
    EXPECT_FALSE(shown.holds({26}));
    EXPECT_FALSE(shown.holds({30, 31}));
}

/// @brief it should return a non-outage Core error from close.
TEST(StreamerTest, PropagatesNonOutageCoreErrorThroughClose) {
    auto bus = std::make_shared<Bus>();
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto read_errors = std::make_shared<std::vector<x::errors::Error>>();
    read_errors->push_back(x::errors::VALIDATION);
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::StreamerFactory>(
        std::vector{::driver::pipeline::testutil::StreamerConfig{
            reads,
            read_errors,
            x::errors::NIL
        }}
    );
    StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_OCCURRED_AS_P(streamer->read(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(streamer->close(), x::errors::VALIDATION);
}

namespace {
/// @brief fails the first open as unreachable, then waits in each later open until its
/// canceler cancels.
class SilentCoreFactory final : public ::driver::pipeline::StreamerFactory {
public:
    std::atomic<size_t> opens{0};

    std::pair<std::unique_ptr<::driver::pipeline::Streamer>, x::errors::Error>
    open_streamer(
        synnax::framer::StreamerConfig,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        if (this->opens.fetch_add(1) == 0) return {nullptr, freighter::UNREACHABLE};
        if (canceler == nullptr) throw std::runtime_error("reopen has no canceler");
        std::promise<void> cancelled;
        auto held = canceler->hold([&cancelled] { cancelled.set_value(); });
        if (held.has_value()) cancelled.get_future().wait();
        return {nullptr, x::errors::CANCELLED};
    }
};
}

/// @brief it should end a reopen of the Core half that waits on a silent Core when the
/// streamer closes.
TEST(StreamerTest, CloseEndsReopenToSilentCore) {
    const auto core = std::make_shared<SilentCoreFactory>();
    StreamerFactory factory(core, std::make_shared<Bus>(), TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    ASSERT_EVENTUALLY_GE(core->opens.load(), 2);
    ASSERT_NIL(streamer->close());
}

/// @brief it should report each Core error it waits on, and each reopen of its Core
/// half, to the callback of watch_core.
TEST(StreamerTest, ReportsCoreWaitsToItsWatcher) {
    auto first_reads = std::make_shared<std::vector<x::telem::Frame>>();
    first_reads->emplace_back();
    auto first_errors = std::make_shared<std::vector<x::errors::Error>>(
        std::vector{freighter::UNREACHABLE}
    );
    auto second_reads = std::make_shared<std::vector<x::telem::Frame>>();
    second_reads->push_back(float_frame(2));
    auto bus = std::make_shared<Bus>();
    auto mock_factory = failing_core_factory(
        {x::errors::NIL, x::errors::NIL},
        {
            {first_reads, first_errors, x::errors::NIL},
            {second_reads, {}, x::errors::NIL},
        }
    );
    StreamerFactory factory(mock_factory, bus, TEST_SUBJECT, TEST_BREAKER);
    auto streamer = ASSERT_NIL_P(factory.open_streamer({.channels = {1}}, nullptr));
    std::mutex mu;
    std::vector<x::errors::Error> changes;
    streamer->watch_core([&](const x::errors::Error &err) {
        std::lock_guard lock(mu);
        changes.push_back(err);
    });
    auto frame = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(frame.at<float>(1, 0), 2.0f);
    streamer->close_send();
    ASSERT_NIL(streamer->close());
    // The watcher can be set after the wait, which watch_core replays only as the last
    // change.
    std::lock_guard lock(mu);
    ASSERT_FALSE(changes.empty());
    ASSERT_NIL(changes.back());
    for (size_t i = 0; i + 1 < changes.size(); i++)
        ASSERT_MATCHES(changes[i], freighter::UNREACHABLE);
}
}
