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
#include <functional>
#include <future>
#include <memory>
#include <mutex>
#include <optional>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/errors/errors.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/errors/errors.h"
#include "driver/pipeline/control.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::pipeline {
namespace {
/// @brief a breaker that waits 10 microseconds before its one retry.
const x::breaker::Config ONE_FAST_RETRY{
    .base_interval = x::telem::MICROSECOND * 10,
    .max_retries = 1,
};

/// @returns two one-channel frames, of 1.0 and then 2.0, for a mock streamer to read.
std::shared_ptr<std::vector<x::telem::Frame>> two_frames() {
    auto fr_1 = x::telem::Frame(1);
    fr_1.emplace(1, x::telem::Series(1.0));
    auto fr_2 = x::telem::Frame(1);
    fr_2.emplace(1, x::telem::Series(2.0));
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(std::move(fr_1));
    reads->push_back(std::move(fr_2));
    return reads;
}

/// @returns a sink whose first write fails with err.
std::shared_ptr<testutil::Sink> failing_sink(const x::errors::Error &err) {
    return std::make_shared<testutil::Sink>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::make_shared<std::vector<x::errors::Error>>(std::vector{err})
    );
}
}

/// @brief it should read frames from streamer and write to sink.
TEST(ControlPipeline, testHappyPath) {
    const auto reads = two_frames();
    const auto read_errors = std::make_shared<std::vector<x::errors::Error>>(
        std::vector{
            x::errors::NIL,
            x::errors::NIL,
        }
    );
    const auto streamer_config = synnax::framer::StreamerConfig{.channels = {1}};
    const auto streamer_factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{testutil::StreamerConfig{reads, read_errors, x::errors::NIL}}
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        streamer_factory,
        streamer_config,
        sink,
        x::breaker::Config{}
    );
    control.start();
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_EQ(sink->writes->size(), 2);
}

/// @brief it should set the channels of the open streamer.
TEST(ControlPipeline, SetChannelsReachesOpenStreamer) {
    const auto sets = std::make_shared<testutil::ChannelSets>();
    const auto factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{testutil::StreamerConfig{
            std::make_shared<std::vector<x::telem::Frame>>(),
            {},
            x::errors::NIL,
            sets,
        }}
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(factory, {.channels = {1}}, sink, x::breaker::Config{});
    control.start();
    ASSERT_EVENTUALLY_GE(factory->streamer_opens.load(), 1);
    ASSERT_EVENTUALLY_TRUE(sink->opens.load() >= 1);
    ASSERT_NIL(control.set_channels({2}));
    ASSERT_EQ(sets->snapshot(), std::vector<std::vector<synnax::channel::Key>>{{2}});
    control.stop();
}

/// @brief it should open the next streamer with the channels that set_channels named.
TEST(ControlPipeline, SetChannelsAppliesToNextOpen) {
    const auto factory = testutil::simple_streamer_factory(
        {1},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(factory, {.channels = {1}}, sink, x::breaker::Config{});
    ASSERT_NIL(control.set_channels({3}));
    control.start();
    ASSERT_EVENTUALLY_GE(factory->streamer_opens.load(), 1);
    ASSERT_EQ(factory->config.channels, std::vector<synnax::channel::Key>{3});
    control.stop();
}

/// @brief it should return the error of an open streamer that rejects the channels.
TEST(ControlPipeline, SetChannelsReturnsRejection) {
    const auto factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{testutil::StreamerConfig{
            .reads = std::make_shared<std::vector<x::telem::Frame>>(),
            .set_channels_err = x::errors::VALIDATION,
        }}
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(factory, {.channels = {1}}, sink, x::breaker::Config{});
    control.start();
    ASSERT_EVENTUALLY_GE(sink->opens.load(), 1);
    ASSERT_OCCURRED_AS(control.set_channels({2}), x::errors::VALIDATION);
    control.stop();
}

/// @brief it should stop with the error of a streamer that rejects channels set while
/// it opened.
TEST(ControlPipeline, StopsWhenReopenedStreamerRejectsChannels) {
    const auto factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{testutil::StreamerConfig{
            .reads = std::make_shared<std::vector<x::telem::Frame>>(),
            .set_channels_err = x::errors::VALIDATION,
        }}
    );
    std::promise<void> release;
    factory->open_gate = release.get_future().share();
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(factory, {.channels = {1}}, sink, x::breaker::Config{});
    ASSERT_TRUE(control.start());
    ASSERT_EVENTUALLY_GE(factory->open_calls.load(), 1);
    ASSERT_NIL(control.set_channels({2}));
    release.set_value();
    ASSERT_EVENTUALLY_FALSE(control.running());
    control.stop();
    ASSERT_MATCHES(sink->stop_err, x::errors::VALIDATION);
    EXPECT_EQ(sink->opens.load(), 0);
}

/// @brief it should open again when a streamer that opened while channels were set
/// rejects them with an interrupted error.
TEST(ControlPipeline, RetriesReopenedStreamerInterruptedOnSetChannels) {
    const auto factory = std::make_shared<testutil::StreamerFactory>(std::vector{
        testutil::StreamerConfig{
            .reads = std::make_shared<std::vector<x::telem::Frame>>(),
            .set_channels_err = synnax::errors::INTERRUPTED,
        },
        testutil::StreamerConfig{
            .reads = std::make_shared<std::vector<x::telem::Frame>>(),
        },
    });
    std::promise<void> release;
    factory->open_gate = release.get_future().share();
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        factory,
        {.channels = {1}},
        sink,
        x::breaker::Config{
            .base_interval = 10 * x::telem::MILLISECOND,
            .scale = 1,
            .max_interval = 10 * x::telem::MILLISECOND,
        }
    );
    ASSERT_TRUE(control.start());
    ASSERT_EVENTUALLY_GE(factory->open_calls.load(), 1);
    ASSERT_NIL(control.set_channels({2}));
    release.set_value();
    ASSERT_EVENTUALLY_GE(factory->streamer_opens.load(), 2);
    EXPECT_TRUE(control.running());
    control.stop();
    ASSERT_EQ(factory->config.channels, std::vector<synnax::channel::Key>{2});
    ASSERT_NIL(sink->stop_err);
}

/// @brief it should change only the channels of the next open while it waits for the
/// Core, and not call a streamer that it closed.
TEST(ControlPipeline, SetChannelsWhileWaitingForCore) {
    const auto factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{testutil::StreamerConfig{
            .reads = std::make_shared<std::vector<x::telem::Frame>>(),
            .read_errors = std::make_shared<std::vector<x::errors::Error>>(
                std::vector{freighter::UNREACHABLE}
            ),
            .close_err = freighter::UNREACHABLE,
            .set_channels_err = x::errors::VALIDATION,
        }}
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        factory,
        {.channels = {1}},
        sink,
        x::breaker::Config{
            .base_interval = 200 * x::telem::MILLISECOND,
            .max_retries = 1,
            .scale = 1,
            .max_interval = 200 * x::telem::MILLISECOND,
        }
    );
    control.start();
    ASSERT_EVENTUALLY_GE(sink->core_waits.load(), 1);
    ASSERT_NIL(control.set_channels({2}));
    const auto opens = factory->streamer_opens.load();
    ASSERT_EVENTUALLY_GE(factory->streamer_opens.load(), opens + 1);
    control.stop();
    ASSERT_EQ(factory->config.channels, std::vector<synnax::channel::Key>{2});
}

/// @brief it should report missed commands to the sink and keep running.
TEST(ControlPipeline, ReportsMissedCommands) {
    const auto streamer_factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{testutil::StreamerConfig{
            std::make_shared<std::vector<x::telem::Frame>>(),
            nullptr,
            x::errors::NIL
        }}
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        streamer_factory,
        synnax::framer::StreamerConfig{.channels = {1}},
        sink,
        x::breaker::Config{}
    );
    control.start();
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_GE(
        streamer_factory->streamer_opens.load(std::memory_order_acquire),
        1
    );
    streamer_factory->config.on_missed();
    ASSERT_EQ(sink->misses, 1);
    ASSERT_NIL(sink->stop_err);
}

/// @brief it should stop and report error when streamer open fails with unknown error.
TEST(ControlPipeline, testUnknownErrOnOpen) {
    const auto streamer_factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{x::errors::UNKNOWN},
        std::make_shared<std::vector<testutil::StreamerConfig>>()
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        streamer_factory,
        synnax::framer::StreamerConfig{},
        sink,
        x::breaker::Config{}
    );
    control.start();
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_EQ(sink->writes->size(), 0);
    control.stop();
    ASSERT_MATCHES(sink->stop_err, x::errors::UNKNOWN);
}

namespace {
/// @brief asserts that the pipeline retries a streamer open failing twice with
/// open_err, then succeeds.
void assert_open_retries(const x::errors::Error &open_err) {
    const auto reads = two_frames();
    const auto read_errors = std::make_shared<std::vector<x::errors::Error>>(
        std::vector{
            x::errors::NIL,
            x::errors::NIL,
        }
    );
    const auto streamer_config = synnax::framer::StreamerConfig{.channels = {1}};
    const auto streamer_factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{
            testutil::StreamerConfig{
                reads,
                read_errors,
                x::errors::NIL,
            },
            testutil::StreamerConfig{
                reads,
                read_errors,
                x::errors::NIL,
            },
            testutil::StreamerConfig{reads, read_errors, x::errors::NIL}
        },
        std::vector{open_err, open_err, x::errors::NIL}
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        streamer_factory,
        streamer_config,
        sink,
        x::breaker::Config{
            .base_interval = x::telem::MICROSECOND * 10,
            .max_retries = 2,
        }
    );

    control.start();
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_EQ(
        streamer_factory->streamer_opens.load(std::memory_order_acquire),
        3
    );
    ASSERT_EVENTUALLY_EQ(sink->writes->size(), 2);
}
}

/// @brief it should retry opening streamer on unreachable error and succeed.
TEST(ControlPipeline, testOpenRetrySuccessful) {
    assert_open_retries(freighter::UNREACHABLE);
}

/// @brief it should wait out an unlicensed Core and succeed once it is licensed.
TEST(ControlPipeline, testOpenRetryUnlicensed) {
    assert_open_retries(synnax::errors::LICENSE_MISSING);
}

/// @brief it should open the streamer again after an interrupted open, since a
/// streamer only reads.
TEST(ControlPipeline, RetriesOpenAfterInterruptedError) {
    assert_open_retries(synnax::errors::INTERRUPTED);
}
/// @brief it should tell the sink once the streamer is open.
TEST(ControlPipeline, OpenedFollowsStreamerOpen) {
    const auto factory = testutil::simple_streamer_factory(
        {1},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    std::promise<void> release;
    factory->open_gate = release.get_future().share();
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{.channels = {1}},
        sink,
        x::breaker::Config{}
    );
    ASSERT_TRUE(control.start());
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_GE(factory->open_calls.load(), 1);
    EXPECT_EQ(sink->opens.load(), 0);
    release.set_value();
    ASSERT_EVENTUALLY_EQ(sink->opens.load(), 1);
}

/// @brief it should not tell the sink the streamer is open when it fails to open.
TEST(ControlPipeline, OpenedSkippedOnOpenFailure) {
    const auto factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{x::errors::UNKNOWN},
        std::make_shared<std::vector<testutil::StreamerConfig>>()
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{},
        sink,
        x::breaker::Config{}
    );
    ASSERT_TRUE(control.start());
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_EQ(factory->streamer_opens.load(), 1);
    control.stop();
    ASSERT_MATCHES(sink->stop_err, x::errors::UNKNOWN);
    ASSERT_EQ(sink->opens.load(), 0);
}

namespace {
/// @brief answers each open with the next scripted error.
class ScriptedStreamerFactory final : public StreamerFactory {
    std::vector<x::errors::Error> errors;

public:
    std::atomic<size_t> opens{0};

    explicit ScriptedStreamerFactory(std::vector<x::errors::Error> errors):
        errors(std::move(errors)) {}

    std::pair<std::unique_ptr<Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {nullptr, this->errors.at(this->opens.fetch_add(1))};
    }
};
}

/// @brief it should open the streamer again while the Core is unreachable, past the
/// retry limit of the breaker, and stop on another error.
TEST(ControlPipeline, RetriesOpenWhileCoreUnreachable) {
    const auto factory = std::make_shared<ScriptedStreamerFactory>(std::vector{
        freighter::UNREACHABLE,
        freighter::UNREACHABLE,
        freighter::UNREACHABLE,
        x::errors::UNKNOWN,
    });
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{},
        sink,
        ONE_FAST_RETRY
    );
    ASSERT_TRUE(control.start());
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_EQ(factory->opens.load(), 4);
    control.stop();
    ASSERT_MATCHES(sink->stop_err, x::errors::UNKNOWN);
}

/// @brief it should retry a hardware error right after the Core comes back from an
/// outage longer than the retry limit of the breaker.
TEST(ControlPipeline, RetriesHardwareErrorAfterCoreOutage) {
    const auto reads = two_frames();
    const auto factory = std::make_shared<testutil::StreamerFactory>(
        std::vector{testutil::StreamerConfig{reads, nullptr, x::errors::NIL}},
        std::vector{freighter::UNREACHABLE, freighter::UNREACHABLE, x::errors::NIL}
    );
    const auto sink = failing_sink(errors::TEMPORARY_HARDWARE_ERROR);
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{.channels = {1}},
        sink,
        ONE_FAST_RETRY
    );
    ASSERT_TRUE(control.start());
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_EQ(sink->writes->size(), 2);
    control.stop();
    ASSERT_NIL(sink->stop_err);
}

/// @brief it should stop with a critical sink error when the close of the streamer
/// fails with a transient error.
TEST(ControlPipeline, StopsOnCriticalSinkErrorWhenCloseFails) {
    const auto factory = std::make_shared<testutil::StreamerFactory>(std::vector{
        testutil::StreamerConfig{two_frames(), nullptr, freighter::UNREACHABLE},
        testutil::StreamerConfig{two_frames(), nullptr, x::errors::NIL},
    });
    const auto sink = failing_sink(errors::CRITICAL_HARDWARE_ERROR);
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{.channels = {1}},
        sink,
        ONE_FAST_RETRY
    );
    ASSERT_TRUE(control.start());
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_FALSE(control.running());
    control.stop();
    ASSERT_MATCHES(sink->stop_err, errors::CRITICAL_HARDWARE_ERROR);
    ASSERT_EQ(factory->streamer_opens.load(), 1);
}

/// @brief it should open the streamer again when its close fails with a transient
/// error after a temporary sink error that the breaker retried.
TEST(ControlPipeline, ReopensAfterRetriedSinkErrorWhenCloseFails) {
    const auto reads = two_frames();
    auto fr_3 = x::telem::Frame(1);
    fr_3.emplace(1, x::telem::Series(3.0));
    reads->push_back(std::move(fr_3));
    const auto factory = std::make_shared<testutil::StreamerFactory>(std::vector{
        testutil::StreamerConfig{
            reads,
            std::make_shared<std::vector<x::errors::Error>>(std::vector{
                x::errors::NIL,
                x::errors::NIL,
                freighter::UNREACHABLE,
            }),
            freighter::UNREACHABLE
        },
        testutil::StreamerConfig{two_frames(), nullptr, x::errors::NIL},
    });
    const auto sink = failing_sink(errors::TEMPORARY_HARDWARE_ERROR);
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{.channels = {1}},
        sink,
        ONE_FAST_RETRY
    );
    ASSERT_TRUE(control.start());
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_EQ(factory->streamer_opens.load(), 2);
    control.stop();
    ASSERT_NIL(sink->stop_err);
}

/// @brief it should wait for an unlicensed Core past the retry limit of the breaker,
/// and stop on the first error that is not transient.
TEST(ControlPipeline, WaitsForLicensePastLimit) {
    const auto factory = std::make_shared<ScriptedStreamerFactory>(std::vector{
        synnax::errors::LICENSE_MISSING,
        synnax::errors::LICENSE_MISSING,
        x::errors::UNKNOWN,
    });
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{},
        sink,
        ONE_FAST_RETRY
    );
    ASSERT_TRUE(control.start());
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_FALSE(control.running());
    control.stop();
    ASSERT_EQ(factory->opens.load(), 3);
    ASSERT_MATCHES(sink->stop_err, x::errors::UNKNOWN);
}

namespace {
/// @brief opens streamers through a frame client, as SynnaxStreamerFactory does.
class ClientStreamerFactory final : public StreamerFactory {
    synnax::framer::Client client;

public:
    explicit ClientStreamerFactory(synnax::framer::Client client):
        client(std::move(client)) {}

    std::pair<std::unique_ptr<Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        auto [streamer, err] = this->client.open_streamer(config, canceler);
        if (err) return {nullptr, err};
        return {std::make_unique<SynnaxStreamer>(std::move(streamer)), x::errors::NIL};
    }
};

/// @brief opens mock streamers and keeps the canceler of the last open.
class CancelerStreamerFactory final : public StreamerFactory {
    std::mutex mu;
    std::shared_ptr<freighter::Canceler> last;

public:
    testutil::StreamerFactory mock;

    explicit CancelerStreamerFactory(
        const x::errors::Error &close_err = x::errors::NIL
    ):
        mock(
            {},
            std::make_shared<std::vector<testutil::StreamerConfig>>(
                std::vector{testutil::StreamerConfig{
                    .reads = std::make_shared<std::vector<x::telem::Frame>>(),
                    .close_err = close_err,
                }}
            )
        ) {}

    std::pair<std::unique_ptr<Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        {
            std::lock_guard lock(this->mu);
            this->last = canceler;
        }
        return this->mock.open_streamer(std::move(config), canceler);
    }

    std::shared_ptr<freighter::Canceler> canceler() {
        std::lock_guard lock(this->mu);
        return this->last;
    }
};
}

/// @brief it should stop with no error while its streamer open waits on a Core that
/// does not answer.
TEST(ControlPipeline, StopsDuringOpenToSilentCore) {
    CorePipe pipe(test_client_config().port);
    pipe.hold();
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        std::make_shared<ClientStreamerFactory>(
            unauthenticated_framer_client(pipe.port)
        ),
        synnax::framer::StreamerConfig{},
        sink,
        x::breaker::Config{.base_interval = x::telem::MICROSECOND * 10}
    );
    ASSERT_TRUE(control.start());
    ASSERT_EVENTUALLY_TRUE(pipe.held() > 0);
    control.stop();
    ASSERT_NIL(sink->stop_err);
}

/// @brief it should stop with no error when the stop comes as the streamer opens, which
/// also cancels the streamer.
TEST(ControlPipeline, StopsWhenStopComesAsStreamerOpens) {
    std::promise<void> release;
    const auto factory = std::make_shared<CancelerStreamerFactory>(
        x::errors::CANCELLED
    );
    factory->mock.open_gate = release.get_future().share();
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{},
        sink,
        x::breaker::Config{.base_interval = x::telem::MICROSECOND * 10}
    );
    ASSERT_TRUE(control.start());
    ASSERT_EVENTUALLY_TRUE(factory->canceler() != nullptr);
    auto stopped = std::async(std::launch::async, [&control] { control.stop(); });
    ASSERT_EVENTUALLY_TRUE(factory->canceler()->is_cancelled());
    release.set_value();
    stopped.get();
    ASSERT_NIL(sink->stop_err);
}

/// @brief it should cancel a streamer that is open when the pipeline stops, so the stop
/// does not wait for a silent Core, and report no error.
TEST(ControlPipeline, CancelsOpenStreamerOnStop) {
    const auto factory = std::make_shared<CancelerStreamerFactory>(
        x::errors::CANCELLED
    );
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{},
        sink,
        x::breaker::Config{.base_interval = x::telem::MICROSECOND * 10}
    );
    ASSERT_TRUE(control.start());
    ASSERT_EVENTUALLY_GE(sink->opens.load(), 1);
    control.stop();
    ASSERT_NIL(sink->stop_err);
    ASSERT_TRUE(factory->canceler()->is_cancelled());
}

/// @brief it should tell the sink about each wait for the Core before a reopen.
TEST(ControlPipeline, ReportsEachWaitToTheSink) {
    const auto factory = std::make_shared<ScriptedStreamerFactory>(std::vector{
        freighter::UNREACHABLE,
        freighter::UNREACHABLE,
        x::errors::UNKNOWN,
    });
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        factory,
        synnax::framer::StreamerConfig{},
        sink,
        ONE_FAST_RETRY
    );
    ASSERT_TRUE(control.start());
    ASSERT_EVENTUALLY_FALSE(control.running());
    control.stop();
    ASSERT_EQ(sink->core_waits.load(), 2);
}

namespace {
/// @brief a streamer that reports one Core wait and one reopen to its watcher, then
/// reads nothing until close_send.
class WatchedStreamer final : public Streamer {
    std::promise<void> closed;
    std::shared_future<void> done = closed.get_future().share();

public:
    std::pair<x::telem::Frame, x::errors::Error> read() override {
        done.wait();
        return {x::telem::Frame(), freighter::ERR_EOF};
    }

    x::errors::Error close() override { return x::errors::NIL; }

    void close_send() override { this->closed.set_value(); }

    x::errors::Error set_channels(const std::vector<synnax::channel::Key> &) override {
        return x::errors::NIL;
    }

    void watch_core(
        const std::function<void(const x::errors::Error &)> &on_change
    ) override {
        on_change(freighter::UNREACHABLE);
        on_change(x::errors::NIL);
    }
};

class WatchedStreamerFactory final : public StreamerFactory {
public:
    std::pair<std::unique_ptr<Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<WatchedStreamer>(), x::errors::NIL};
    }
};
}

/// @brief it should forward the Core waits and reopens of a streamer to the sink.
TEST(ControlPipeline, ForwardsWatchedCoreChangesToTheSink) {
    const auto sink = std::make_shared<testutil::Sink>();
    auto control = Control(
        std::make_shared<WatchedStreamerFactory>(),
        synnax::framer::StreamerConfig{},
        sink,
        x::breaker::Config{.base_interval = x::telem::MICROSECOND * 10}
    );
    ASSERT_TRUE(control.start());
    ASSERT_EVENTUALLY_EQ(sink->core_reopens.load(), 1);
    ASSERT_EQ(sink->core_waits.load(), 1);
    control.stop();
}

namespace {
/// @brief a control pipeline on a Backlog whose sink fails its first writes.
struct OutageTest {
    std::shared_ptr<testutil::Backlog> backlog = std::make_shared<testutil::Backlog>();
    std::shared_ptr<testutil::Sink> sink;
    Control control;

    /// @param failures how many writes fail with a temporary hardware error.
    /// @param wait the wait after each failure.
    OutageTest(
        const size_t failures,
        const x::telem::TimeSpan max_command_age,
        const x::telem::TimeSpan wait = 200 * x::telem::MILLISECOND
    ):
        sink(
            std::make_shared<testutil::Sink>(
                std::make_shared<x::sync::List<x::telem::Frame>>(),
                std::make_shared<std::vector<x::errors::Error>>(
                    failures,
                    x::errors::Error(errors::TEMPORARY_HARDWARE_ERROR)
                )
            )
        ),
        control(
            std::make_shared<testutil::BacklogStreamerFactory>(this->backlog),
            synnax::framer::StreamerConfig{.channels = {1, 2}},
            this->sink,
            x::breaker::Config{
                .base_interval = wait,
                .max_retries = x::breaker::RETRY_INFINITELY,
                .scale = 1,
            },
            "",
            max_command_age,
            this->sink->clock.now()
        ) {}

    /// @returns the first value that write i gave channel key, or nothing.
    [[nodiscard]] std::optional<double>
    value(const size_t i, const synnax::channel::Key key) const {
        const auto &fr = this->sink->writes->at(i);
        if (!fr.contains(key)) return std::nullopt;
        return fr.at<double>(key, 0);
    }
};
}

/// @brief it should write only the newest command that waited out an outage.
TEST(ControlPipeline, WritesNewestCommandAfterOutage) {
    OutageTest t(1, x::telem::MINUTE);
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    t.backlog->push({{1, 1}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    for (const double v: {2, 3, 4, 5})
        t.backlog->push({{1, v}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 2);
    EXPECT_EQ(t.value(1, 1), 5);
    t.backlog->push({{1, 6}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 3);
    EXPECT_EQ(t.value(2, 1), 6);
    EXPECT_EQ(t.sink->drops.size(), 0);
    ASSERT_EQ(t.sink->skips.size(), 1);
    EXPECT_EQ(t.sink->skips.at(0), std::vector<synnax::channel::Key>{1});
}

/// @brief it should report no skipped command when each one had the same value, such as
/// an abort that an Arc sends again each second.
TEST(ControlPipeline, ReportsNoSkipOfTheSameCommand) {
    OutageTest t(1, x::telem::MINUTE);
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    t.backlog->push({{1, 1}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    for (int i = 0; i < 3; i++)
        t.backlog->push({{1, 1}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 2);
    t.backlog->push({{1, 1}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 3);
    EXPECT_EQ(t.sink->skips.size(), 0);
}

/// @brief it should write the failed command again when no newer one came, such as an
/// abort that an operator sent once.
TEST(ControlPipeline, WritesFailedCommandAgain) {
    OutageTest t(3, x::telem::MINUTE, x::telem::MILLISECOND);
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    t.backlog->push({{1, 7}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 4);
    EXPECT_EQ(t.value(3, 1), 7);
    EXPECT_EQ(t.sink->drops.size(), 0);
}

/// @brief it should keep the newest command of each channel when a later command is on
/// another channel.
TEST(ControlPipeline, KeepsNewestCommandOfEachChannel) {
    OutageTest t(1, x::telem::MINUTE);
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    t.backlog->push({{1, 1}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    t.backlog->push({{2, 10}});
    t.backlog->push({{2, 11}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 2);
    EXPECT_EQ(t.value(1, 1), 1);
    EXPECT_EQ(t.value(1, 2), 11);
}

/// @brief it should keep the newest command of a channel when an older one comes out of
/// the streamer after it, as when an Arc and a client both command the channel.
TEST(ControlPipeline, KeepsNewestCommandWhenAnOlderOneComesLater) {
    OutageTest t(1, x::telem::MINUTE);
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    t.backlog->push({{1, 1}}, 2 * x::telem::SECOND);
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    t.backlog->push({{1, 3}});
    t.backlog->push({{1, 2}}, x::telem::SECOND);
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 2);
    EXPECT_EQ(t.value(1, 1), 3);
    ASSERT_EQ(t.sink->skips.size(), 1);
}

/// @brief it should drop and report a command that the sink did not take in time, and
/// write the next command.
TEST(ControlPipeline, DropsCommandPastMaxAge) {
    OutageTest t(1, x::telem::MINUTE, x::telem::MILLISECOND);
    t.sink->failure_time = 2 * x::telem::MINUTE;
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    t.backlog->push({{1, 1}});
    ASSERT_EVENTUALLY_EQ(t.sink->drops.size(), 1);
    EXPECT_EQ(t.sink->drops.at(0), std::vector<synnax::channel::Key>{1});
    EXPECT_TRUE(t.sink->late_drops.at(0).empty());
    EXPECT_EQ(t.sink->writes->size(), 1);
    t.sink->clock.reset();
    t.backlog->push({{1, 2}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 2);
    EXPECT_EQ(t.value(1, 1), 2);
}

namespace {
/// @brief a sink whose report of a drop takes time on its clock, as one that waits on
/// the Core does.
class SlowReportSink final : public testutil::Sink {
public:
    const x::telem::TimeSpan wait;

    explicit SlowReportSink(const x::telem::TimeSpan wait): wait(wait) {}

    void dropped(const std::vector<Drop> &drops) override {
        Sink::dropped(drops);
        this->clock.advance(this->wait);
    }
};
}

/// @brief it should drop a command that gets too old while the sink reports another
/// drop, and never write it.
TEST(ControlPipeline, ChecksAgesAgainAfterADropReport) {
    const auto max_age = x::telem::MINUTE;
    const auto backlog = std::make_shared<testutil::Backlog>();
    const auto sink = std::make_shared<SlowReportSink>(max_age * 2);
    Control control(
        std::make_shared<testutil::BacklogStreamerFactory>(backlog),
        synnax::framer::StreamerConfig{.channels = {1, 2}},
        sink,
        x::breaker::Config{},
        "",
        max_age,
        sink->clock.now()
    );
    backlog->push({{1, 1}}, max_age * 2);
    backlog->push({{2, 2}});
    ASSERT_TRUE(control.start());
    x::defer::defer stop([&] { control.stop(); });
    ASSERT_EVENTUALLY_EQ(sink->drops.size(), 2);
    EXPECT_EQ(sink->drops.at(0), std::vector<synnax::channel::Key>{1});
    EXPECT_EQ(sink->drops.at(1), std::vector<synnax::channel::Key>{2});
    EXPECT_EQ(sink->writes->size(), 0);
}

/// @brief it should skip to the newest command when commands waited too long behind a
/// slow write, with no error from the sink.
TEST(ControlPipeline, SkipsToNewestCommandBehindASlowWrite) {
    OutageTest t(0, x::telem::MINUTE);
    t.backlog->push({{1, 1}}, 2 * x::telem::MINUTE);
    t.backlog->push({{2, 2}}, 2 * x::telem::MINUTE);
    t.backlog->push({{1, 3}});
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    EXPECT_EQ(t.value(0, 1), 3);
    EXPECT_EQ(t.value(0, 2), std::nullopt);
    ASSERT_EQ(t.sink->drops.size(), 1);
    EXPECT_EQ(t.sink->drops.at(0), std::vector<synnax::channel::Key>{2});
}

/// @brief it should give the sink the arrival time of a command that waited in the
/// streamer.
TEST(ControlPipeline, GivesTheArrivalTimeOfAWaitingCommand) {
    OutageTest t(0, x::telem::MINUTE);
    t.backlog->push({{1, 1}}, 30 * x::telem::SECOND);
    const auto at = t.backlog->queue.front().at;
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    EXPECT_EQ(t.sink->arrivals.at(0).of(1), at);
}

/// @brief it should give the sink the arrival time of each command when one frame holds
/// commands of different ages.
TEST(ControlPipeline, GivesTheArrivalTimeOfEachHeldCommand) {
    OutageTest t(0, x::telem::MINUTE);
    t.backlog->push({{1, 1}}, 2 * x::telem::MINUTE);
    t.backlog->push({{1, 2}}, 30 * x::telem::SECOND);
    t.backlog->push({{2, 3}});
    const auto first = t.backlog->queue[1].at;
    const auto second = t.backlog->queue[2].at;
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    EXPECT_EQ(t.value(0, 1), 2);
    EXPECT_EQ(t.value(0, 2), 3);
    EXPECT_EQ(t.sink->arrivals.at(0).of(1), first);
    EXPECT_EQ(t.sink->arrivals.at(0).of(2), second);
}

/// @brief it should drop only the command of a frame whose event is too old, even when
/// the frame just arrived.
TEST(ControlPipeline, DropsOnlyTheCommandWithAnOldEvent) {
    OutageTest t(0, x::telem::MINUTE);
    t.backlog->push(
        {{1, 1}, {2, 2}, {3, 3}},
        x::telem::TimeSpan::ZERO(),
        {{1, 2 * x::telem::MINUTE}, {2, 30 * x::telem::SECOND}}
    );
    const auto arrived = t.backlog->queue.front().at;
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    EXPECT_EQ(t.value(0, 1), std::nullopt);
    EXPECT_EQ(t.value(0, 2), 2);
    EXPECT_EQ(t.value(0, 3), 3);
    ASSERT_EQ(t.sink->drops.size(), 1);
    EXPECT_EQ(t.sink->drops.at(0), std::vector<synnax::channel::Key>{1});
    EXPECT_EQ(t.sink->late_drops.at(0), std::vector<synnax::channel::Key>{1});
    const auto times = t.sink->arrivals.at(0);
    EXPECT_LT(times.of(2), arrived - std::chrono::seconds(20));
    EXPECT_EQ(times.of(3), arrived);
}

/// @brief it should keep a command that can still act when one with an event that is
/// too old arrives after it, and report the late one as dropped, not as skipped.
TEST(ControlPipeline, KeepsACommandWhenALateOneFollows) {
    OutageTest t(1, x::telem::MINUTE);
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    t.backlog->push({{1, 1}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    t.backlog->push({{1, 2}}, x::telem::TimeSpan::ZERO(), {{1, 2 * x::telem::MINUTE}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 2);
    EXPECT_EQ(t.value(1, 1), 1);
    ASSERT_EVENTUALLY_EQ(t.sink->drops.size(), 1);
    EXPECT_EQ(t.sink->drops.at(0), std::vector<synnax::channel::Key>{1});
    EXPECT_EQ(t.sink->late_drops.at(0), std::vector<synnax::channel::Key>{1});
    EXPECT_EQ(t.sink->skips.size(), 0);
}

/// @brief it should write each queued command in order while the sink takes them, so a
/// short pulse is never cut.
TEST(ControlPipeline, WritesEachCommandInOrderWithNoOutage) {
    OutageTest t(0, x::telem::MINUTE);
    for (const double v: {1, 0, 1, 0})
        t.backlog->push({{1, v}});
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 4);
    for (size_t i = 0; i < 4; i++)
        EXPECT_EQ(t.value(i, 1), i % 2 == 0 ? 1 : 0);
}

/// @brief it should write every later frame, however late, with no max command age.
TEST(ControlPipeline, WritesEveryFrameWithNoMaxAge) {
    OutageTest t(1, x::telem::TimeSpan::ZERO());
    ASSERT_TRUE(t.control.start());
    x::defer::defer stop([&] { t.control.stop(); });
    t.backlog->push({{1, 1}});
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 1);
    for (const double v: {2, 3})
        t.backlog->push({{1, v}}, x::telem::HOUR);
    ASSERT_EVENTUALLY_EQ(t.sink->writes->size(), 3);
    EXPECT_EQ(t.value(1, 1), 2);
    EXPECT_EQ(t.value(2, 1), 3);
}
}
