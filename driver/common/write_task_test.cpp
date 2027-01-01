// Copyright 2027 Synnax Labs, Inc.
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
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <format>
#include <functional>
#include <future>
#include <iterator>
#include <memory>
#include <stdexcept>
#include <thread>
#include <unordered_map>
#include <utility>

#include "gtest/gtest.h"

#include "x/cpp/defer/defer.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bypass/bypass.h"
#include "driver/bypass/pipeline/streamer.h"
#include "driver/common/testutil.h"
#include "driver/common/write_task.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::common {
namespace {
/// @brief creates a mock task context with no client and an open outbox.
std::shared_ptr<task::MockContext> create_context() {
    return std::make_shared<task::MockContext>(
        nullptr,
        ::driver::outbox::testutil::open({})
    );
}

/// @brief asserts that fn comes to return expected within 5 s, which outlasts the
/// status window that a warning opens.
#define ASSERT_SOON_EQ(fn, expected)                                                   \
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(                                               \
        fn,                                                                            \
        expected,                                                                      \
        std::chrono::seconds(5),                                                       \
        std::chrono::milliseconds(10)                                                  \
    )

/// @returns true when ctx holds a status with message.
bool has_message(task::MockContext &ctx, const std::string &message) {
    return std::ranges::any_of(ctx.snapshot(), [&](const auto &s) {
        return s.message == message;
    });
}

/// @brief returns a uint8 state channel with key 3.
synnax::channel::Channel state_channel() {
    synnax::channel::Channel state;
    state.key = 3;
    state.data_type = x::telem::UINT8_T;
    return state;
}
}

/// @brief a sink that records the commands of each write as its outputs take them.
class MockSink final : public Sink, public pipeline::testutil::Sink {
    /// @brief the outputs of the sink.
    std::vector<Output> outs;

public:
    /// @brief number of times start() was called.
    size_t start_count = 0;
    /// @brief number of times stop() was called.
    size_t stop_count = 0;
    /// @brief the command key that the last start() got.
    std::string start_key;
    /// @brief the cancel token that the last start() got.
    const x::breaker::Breaker *start_cancel = nullptr;

    MockSink(
        const x::telem::Rate state_rate,
        const std::vector<Output> &outputs,
        const bool data_saving_disabled,
        const std::shared_ptr<x::sync::List<x::telem::Frame>> &writes =
            std::make_shared<x::sync::List<x::telem::Frame>>(),
        const std::shared_ptr<std::vector<x::errors::Error>> &errors =
            std::make_shared<std::vector<x::errors::Error>>()
    ):
        common::Sink(state_rate, outputs, data_saving_disabled),
        driver::pipeline::testutil::Sink(writes, errors),
        outs(outputs) {}

    x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) override {
        this->start_count++;
        this->start_key = cmd_key;
        this->start_cancel = &cancel;
        return x::errors::NIL;
    }

    x::errors::Error stop() override {
        this->stop_count++;
        return x::errors::NIL;
    }

    /// @brief records a frame of the command of each output, as the data type of the
    /// output. Records nothing when no output has a command.
    x::errors::Error write(x::telem::Frame &frame) override {
        const auto &commands = this->convert(frame);
        x::telem::Frame taken;
        for (const auto &out: this->outs)
            if (const auto *value = commands.find(out.command, out.data_type))
                taken.emplace(out.command, x::telem::Series(*value, out.data_type));
        if (taken.empty()) return x::errors::NIL;
        auto err = pipeline::testutil::Sink::write(taken);
        this->set_state();
        return err;
    }
};

namespace {
/// @returns a sink at 10 Hz with one uint8 command channel 1 whose state goes to the
/// channel of state_channel. It records its writes in writes.
std::unique_ptr<MockSink> state_sink(
    const std::shared_ptr<x::sync::List<x::telem::Frame>> &writes =
        std::make_shared<x::sync::List<x::telem::Frame>>()
) {
    return std::make_unique<MockSink>(
        x::telem::HERTZ * 10,
        std::vector<Sink::Output>{{1, state_channel(), x::telem::UINT8_T, "cmd"}},
        false,
        writes
    );
}

/// @returns a sink at 10 Hz with a uint8 valve command on channel 1, whose state goes
/// to the channel of state_channel, and a float64 setpoint command on channel 4 with no
/// state. It records its writes in writes.
std::unique_ptr<MockSink>
valve_and_setpoint_sink(const std::shared_ptr<x::sync::List<x::telem::Frame>> &writes) {
    return std::make_unique<MockSink>(
        x::telem::HERTZ * 10,
        std::vector<Sink::Output>{
            {1, state_channel(), x::telem::UINT8_T, "valve_cmd"},
            {4, std::nullopt, x::telem::FLOAT64_T, "setpoint_cmd"},
        },
        false,
        writes
    );
}
}

/// @brief it should read each command in the unit of its channel, and name the unit of
/// each state channel that has one.
TEST(TestCommonWriteTask, SinkNamesTheUnitsOfItsChannels) {
    auto state = state_channel();
    state.unit_key = 2;
    state.unit = "bar";
    const synnax::channel::Unit psi{.key = 1, .text = "psi"};
    const MockSink sink(
        x::telem::HERTZ * 10,
        std::vector<Sink::Output>{
            {1, state, x::telem::FLOAT64_T, "setpoint_cmd", psi},
            {4, std::nullopt, x::telem::UINT8_T, "valve_cmd"},
        },
        false
    );
    EXPECT_EQ(sink.streamer_config().units, (synnax::framer::Units{{1, psi}, {4, {}}}));
    EXPECT_EQ(
        sink.writer_config().units,
        (synnax::framer::Units{{state.key, {.key = 2, .text = "bar"}}})
    );
}

/// @brief a sink that skips each command of 0 and reports a warning for it. A command
/// of 2 also warns, but fails with a temporary error.
class SkippingSink final : public Sink {
public:
    /// @brief the frames the sink did not skip.
    std::shared_ptr<x::sync::List<x::telem::Frame>> writes;

    explicit SkippingSink(
        const std::shared_ptr<x::sync::List<x::telem::Frame>> &writes
    ):
        Sink(std::vector<synnax::channel::Key>{1}), writes(writes) {}

    x::errors::Error write(x::telem::Frame &frame) override {
        const auto value = frame.at<uint8_t>(1, 0);
        if (value == 0 || value == 2)
            this->warn({
                .message = "Skipped invalid command",
                .description = "Channel 1: 0 is not valid. Write 1.",
            });
        if (value == 0) return x::errors::NIL;
        if (value == 2) return {errors::TEMPORARY_HARDWARE_ERROR, "device unreachable"};
        this->writes->push_back(frame.deep_copy());
        return x::errors::NIL;
    }
};

/// @brief a sink that refuses each command above 5 on channel 1.
class RefusingSink final : public Sink {
public:
    using Sink::Sink;

    x::errors::Error write(x::telem::Frame &frame) override {
        const auto &commands = this->convert(frame);
        const auto *value = commands.find(1, x::telem::FLOAT64_T);
        if (value != nullptr && x::telem::cast<double>(*value) > 5) this->refuse(1);
        this->set_state();
        return x::errors::NIL;
    }
};

/// @brief holds the opens of a test factory until release.
class Gate {
    std::promise<void> promise;
    bool released = false;

public:
    /// @brief the future that the factory waits on before each open.
    std::shared_future<void> future = this->promise.get_future().share();

    /// @brief lets the opens through. Later calls do nothing.
    void release() {
        if (this->released) return;
        this->released = true;
        this->promise.set_value();
    }
};

/// @brief set_state should use the last sample from a multi-sample series.
TEST(TestCommonWriteTask, testSetStateUsesLastSample) {
    x::breaker::Breaker cancel;
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    auto sink = state_sink(writes);

    x::telem::Frame fr(1);
    fr.emplace(1, x::telem::Series(std::vector<uint8_t>{10, 20, 30}));
    ASSERT_NIL(sink->write(fr));

    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    auto cmd_reads = std::make_shared<std::vector<x::telem::Frame>>();
    cmd_reads->push_back(std::move(fr));
    auto mock_streamer_factory = pipeline::testutil::simple_streamer_factory(
        std::vector<synnax::channel::Key>{1},
        cmd_reads
    );

    const synnax::task::Task task{.key = x::uuid::create()};
    auto ctx = create_context();

    WriteTask write_task(
        task,
        ctx,
        x::breaker::default_config("cat"),
        std::move(sink),
        mock_writer_factory,
        mock_streamer_factory
    );

    std::string cmd_key = "cmd";
    ASSERT_TRUE(write_task.start(cmd_key, cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    ASSERT_EVENTUALLY_GE(mock_writer_factory->writes->size(), 1);

    auto check_state = [&]() -> uint8_t {
        const auto &state_fr = mock_writer_factory->writes->at(
            mock_writer_factory->writes->size() - 1
        );
        if (!state_fr.contains(3)) return 0;
        return state_fr.at<uint8_t>(3, 0);
    };
    ASSERT_EVENTUALLY_EQ_F(check_state, 30);

    const std::string stop_cmd_key = "stop";
    ASSERT_TRUE(write_task.stop(stop_cmd_key, true));
}

/// @brief a command that arrives while the state loop is not waiting should still wake
/// the next state read instead of waiting out the full state period.
TEST(TestCommonWriteTask, ReadWakesForCommandSetBeforeWait) {
    const auto state = state_channel();
    for (const float hz: {1.0F, 10.0F, 100.0F}) {
        const auto rate = x::telem::HERTZ * hz;
        SCOPED_TRACE(std::to_string(hz) + " Hz");
        MockSink sink(rate, {{1, state, x::telem::UINT8_T, "cmd"}}, false);
        x::telem::Frame cmd(1);
        cmd.emplace(1, x::telem::Series(static_cast<uint8_t>(1)));
        ASSERT_NIL(sink.write(cmd));
        x::breaker::Breaker breaker;
        x::telem::Frame fr;
        pipeline::Authorities authorities;
        const auto start = std::chrono::steady_clock::now();
        ASSERT_NIL(sink.read(breaker, fr, authorities));
        const auto elapsed = std::chrono::steady_clock::now() - start;
        EXPECT_EQ(fr.at<uint8_t>(3, 0), 1);
        EXPECT_LT(elapsed, rate.period().chrono() / 2);
    }
}

/// @brief after a read reports a command, the next read should wait for a new command
/// instead of returning at once.
TEST(TestCommonWriteTask, ReadWaitsForNextCommandAfterReport) {
    const auto state = state_channel();
    const auto rate = x::telem::HERTZ * 10;
    const auto half_period = rate.period().chrono() / 2;
    MockSink sink(rate, {{1, state, x::telem::UINT8_T, "cmd"}}, false);
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    pipeline::Authorities authorities;
    x::telem::Frame first(1);
    first.emplace(1, x::telem::Series(static_cast<uint8_t>(1)));
    ASSERT_NIL(sink.write(first));
    ASSERT_NIL(sink.read(breaker, fr, authorities));

    auto start = std::chrono::steady_clock::now();
    ASSERT_NIL(sink.read(breaker, fr, authorities));
    EXPECT_GE(std::chrono::steady_clock::now() - start, half_period);

    x::telem::Frame second(1);
    second.emplace(1, x::telem::Series(static_cast<uint8_t>(0)));
    ASSERT_NIL(sink.write(second));
    start = std::chrono::steady_clock::now();
    ASSERT_NIL(sink.read(breaker, fr, authorities));
    EXPECT_LT(std::chrono::steady_clock::now() - start, half_period);
    EXPECT_EQ(fr.at<uint8_t>(3, 0), 0);
}

/// @brief it should echo the command of a channel that two outputs share to the state
/// channel of each output, as the data type of each output, and skip only the state of
/// the output whose data type cannot hold the command.
TEST(TestCommonWriteTask, SharedCommandChannelEchoesEachState) {
    synnax::channel::Channel precise;
    precise.key = 3;
    precise.data_type = x::telem::FLOAT64_T;
    synnax::channel::Channel coarse;
    coarse.key = 5;
    coarse.data_type = x::telem::UINT8_T;
    MockSink sink(
        x::telem::HERTZ * 10,
        {{1, precise, x::telem::FLOAT64_T, "cmd"},
         {1, coarse, x::telem::UINT8_T, "cmd"}},
        false
    );
    EXPECT_EQ(sink.streamer_config().channels, (std::vector<synnax::channel::Key>{1}));
    EXPECT_EQ(sink.writer_config().channels, (std::vector<synnax::channel::Key>{3, 5}));
    x::telem::Frame fr(1, x::telem::Series(2.5));
    ASSERT_NIL(sink.write(fr));
    EXPECT_EQ(std::get<double>(sink.chan_state.at(3)), 2.5);
    EXPECT_EQ(std::get<uint8_t>(sink.chan_state.at(5)), 2);
    x::telem::Frame wide(1, x::telem::Series(300.0));
    ASSERT_NIL(sink.write(wide));
    EXPECT_EQ(std::get<double>(sink.chan_state.at(3)), 300.0);
    EXPECT_EQ(std::get<uint8_t>(sink.chan_state.at(5)), 2);
    const auto warning = sink.take_warning();
    EXPECT_EQ(warning.message, "Skipped invalid command");
    EXPECT_EQ(
        warning.description,
        "channel cmd: value 300 of a float64 series is out of range of uint8."
    );
}

/// @brief it should put the stored state channels in one time group, and give each
/// state frame one time.
TEST(TestCommonWriteTask, StatesShareOneTime) {
    auto first = state_channel();
    auto second = state_channel();
    second.key = 5;
    MockSink sink(
        x::telem::HERTZ * 10,
        {{1, first, x::telem::UINT8_T, "one"}, {4, second, x::telem::UINT8_T, "four"}},
        false
    );
    const auto cfg = sink.writer_config();
    EXPECT_EQ(cfg.channels, (std::vector<synnax::channel::Key>{3, 5}));
    EXPECT_EQ(
        cfg.time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{{3, 5}})
    );
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    pipeline::Authorities authorities;
    const auto before = x::telem::Timestamp::now();
    ASSERT_NIL(sink.read(breaker, fr, authorities));
    EXPECT_EQ(fr.size(), 2);
    ASSERT_NE(fr.times, nullptr);
    ASSERT_EQ(fr.times->size(), 1);
    EXPECT_EQ(fr.times->at(0).group, 0);
    ASSERT_EQ(fr.times->at(0).series.size(), 1);
    EXPECT_GE(fr.times->at(0).series.at<x::telem::Timestamp>(0), before);
}

/// @brief it should name the type of each state channel.
TEST(TestCommonWriteTask, NamesTheTypesOfItsStates) {
    auto first = state_channel();
    first.data_type = x::telem::UINT8_T;
    auto second = state_channel();
    second.key = 5;
    second.data_type = x::telem::FLOAT32_T;
    const MockSink sink(
        x::telem::HERTZ * 10,
        {{1, first, x::telem::UINT8_T, "one"},
         {4, second, x::telem::FLOAT32_T, "four"}},
        false
    );
    EXPECT_EQ(
        sink.writer_config().data_types,
        (std::unordered_map<synnax::channel::Key, x::telem::DataType>{
            {3, x::telem::UINT8_T},
            {5, x::telem::FLOAT32_T},
        })
    );
}

/// @brief it should write a virtual state channel with no group and no time.
TEST(TestCommonWriteTask, VirtualStateHasNoGroup) {
    auto stored = state_channel();
    auto live = state_channel();
    live.key = 5;
    live.is_virtual = true;
    MockSink sink(
        x::telem::HERTZ * 10,
        {{1, stored, x::telem::UINT8_T, "one"}, {4, live, x::telem::UINT8_T, "four"}},
        false
    );
    const auto cfg = sink.writer_config();
    EXPECT_EQ(cfg.channels, (std::vector<synnax::channel::Key>{3, 5}));
    EXPECT_EQ(cfg.time_groups, (std::vector<std::vector<synnax::channel::Key>>{{3}}));
    MockSink only_virtual(
        x::telem::HERTZ * 10,
        {{4, live, x::telem::UINT8_T, "four"}},
        false
    );
    EXPECT_TRUE(only_virtual.writer_config().time_groups.empty());
    x::breaker::Breaker breaker;
    x::telem::Frame fr;
    pipeline::Authorities authorities;
    ASSERT_NIL(only_virtual.read(breaker, fr, authorities));
    EXPECT_TRUE(fr.contains(5));
    EXPECT_TRUE(fr.times == nullptr || fr.times->empty());
}

/// @brief it should stream every command channel but report state only for the outputs
/// that have a state channel.
TEST(TestCommonWriteTask, OutputWithoutStateChannelReportsNoState) {
    const auto state = state_channel();
    MockSink sink(
        x::telem::HERTZ * 10,
        {{1, std::nullopt, x::telem::UINT8_T, "one"},
         {4, state, x::telem::UINT8_T, "four"}},
        false
    );
    EXPECT_EQ(
        sink.streamer_config().channels,
        (std::vector<synnax::channel::Key>{1, 4})
    );
    EXPECT_EQ(sink.writer_config().channels, (std::vector<synnax::channel::Key>{3}));
    x::telem::Frame fr(1);
    fr.emplace(1, x::telem::Series(static_cast<uint8_t>(10)));
    ASSERT_NIL(sink.write(fr));
    EXPECT_EQ(std::get<uint8_t>(sink.chan_state.at(3)), 0);
    x::telem::Frame fr_2(1);
    fr_2.emplace(4, x::telem::Series(static_cast<uint8_t>(20)));
    ASSERT_NIL(sink.write(fr_2));
    EXPECT_EQ(std::get<uint8_t>(sink.chan_state.at(3)), 20);
}

/// @brief it should process command frames and write state updates.
TEST(TestCommonWriteTask, testBasicOperation) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    const auto cmd_reads = std::make_shared<std::vector<x::telem::Frame>>();
    const auto s = x::telem::Series(static_cast<uint8_t>(1), x::telem::UINT8_T);
    cmd_reads->emplace_back(1, s.deep_copy());
    auto mock_streamer_factory = pipeline::testutil::simple_streamer_factory(
        std::vector<synnax::channel::Key>{1},
        cmd_reads
    );
    auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    auto sink = state_sink(writes);

    const synnax::task::Task task{.key = x::uuid::create()};

    auto ctx = create_context();

    WriteTask write_task(
        task,
        ctx,
        x::breaker::default_config("cat"),
        std::move(sink),
        mock_writer_factory,
        mock_streamer_factory
    );

    auto start_ts = x::telem::Timestamp::now();

    std::string cmd_key = "cmd";
    ASSERT_TRUE(write_task.start(cmd_key, cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    auto start_state = ctx->snapshot()[0];
    EXPECT_EQ(start_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(start_state.details.cmd, cmd_key);
    EXPECT_EQ(start_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(start_state.message, "Started task");

    ASSERT_EVENTUALLY_GE(
        mock_writer_factory->writer_opens.load(std::memory_order_acquire),
        1
    );
    ASSERT_EVENTUALLY_GE(
        mock_streamer_factory->streamer_opens.load(std::memory_order_acquire),
        1
    );

    ASSERT_EVENTUALLY_GE(mock_writer_factory->writes->size(), 1);
    ASSERT_EVENTUALLY_EQ(writes->size(), 1);
    auto check_state_writes = [&]() -> uint8_t {
        const auto fr = mock_writer_factory->writes
                            ->at(mock_writer_factory->writes->size() - 1)
                            .deep_copy();
        if (fr.empty()) return 0;
        if (!fr.contains(3)) return 0;
        return fr.at<uint8_t>(3, 0);
    };
    ASSERT_EVENTUALLY_EQ_F(check_state_writes, 1);

    const std::string stop_cmd_key = "stop_cmd";
    ASSERT_TRUE(write_task.stop(stop_cmd_key, true));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    auto stop_state = ctx->snapshot()[1];
    EXPECT_EQ(stop_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(stop_state.details.cmd, stop_cmd_key);
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state.message, "Stopped task");

    auto write_fr = writes->at(0).deep_copy();
    ASSERT_EQ(write_fr.size(), 1);
    ASSERT_EQ(write_fr.length(), 1);
    ASSERT_EQ(write_fr.contains(1), true);
    ASSERT_EQ(write_fr.contains(2), false);
    ASSERT_EQ(write_fr.contains(3), false);
    ASSERT_GE(write_fr.at<uint8_t>(1, 0), 1);

    auto state_fr = mock_writer_factory->writes
                        ->at(mock_writer_factory->writes->size() - 1)
                        .deep_copy();
    ASSERT_EQ(state_fr.size(), 1);
    ASSERT_EQ(state_fr.length(), 1);
    ASSERT_EQ(state_fr.contains(1), false);
    ASSERT_EQ(state_fr.contains(2), false);
    ASSERT_EQ(state_fr.contains(3), true);
    ASSERT_EQ(state_fr.at<uint8_t>(3, 0), 1);
    ASSERT_NE(state_fr.times, nullptr);
    ASSERT_EQ(state_fr.times->size(), 1);
    EXPECT_EQ(state_fr.times->at(0).group, 0);
    ASSERT_GE(state_fr.times->at(0).series.at<x::telem::Timestamp>(0), start_ts);
}

/// @brief a start on a running task should ack the command without reopening
/// the sink.
TEST(TestCommonWriteTask, testStartWhileRunningAcks) {
    x::breaker::Breaker cancel;
    auto mock_writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    const auto cmd_reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto mock_streamer_factory = pipeline::testutil::simple_streamer_factory(
        std::vector<synnax::channel::Key>{1},
        cmd_reads
    );
    auto sink = state_sink();
    const synnax::task::Task task{.key = x::uuid::create()};
    auto ctx = create_context();
    WriteTask write_task(
        task,
        ctx,
        x::breaker::default_config("cat"),
        std::move(sink),
        mock_writer_factory,
        mock_streamer_factory
    );
    ASSERT_TRUE(write_task.start("cmd", cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    ASSERT_EVENTUALLY_GE(
        mock_streamer_factory->streamer_opens.load(std::memory_order_acquire),
        1
    );
    ASSERT_FALSE(write_task.start("cmd_2", cancel));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    auto ack_state = ctx->snapshot()[1];
    EXPECT_EQ(ack_state.owner, synnax::task::resource_id(task.key));
    EXPECT_EQ(ack_state.details.cmd, "cmd_2");
    EXPECT_EQ(ack_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ack_state.message, "Started task");
    EXPECT_EQ(ack_state.details.running, true);
    // The live sink was not closed and reopened.
    EXPECT_EQ(mock_streamer_factory->streamer_opens.load(std::memory_order_acquire), 1);
    ASSERT_TRUE(write_task.stop("stop_cmd", true));
}

namespace {
/// @brief creates a write task with one command channel and no state channels.
std::unique_ptr<WriteTask> create_write_task(
    const std::shared_ptr<driver::task::MockContext> &ctx,
    const std::shared_ptr<pipeline::testutil::StreamerFactory> &streamer_factory,
    MockSink *&sink
) {
    auto s = std::make_unique<MockSink>(
        x::telem::Rate(0),
        std::vector<Sink::Output>{{1, std::nullopt, x::telem::UINT8_T, "cmd"}},
        false
    );
    sink = s.get();
    const synnax::task::Task task{.key = x::uuid::create()};
    return std::make_unique<WriteTask>(
        task,
        ctx,
        x::breaker::default_config("cat"),
        std::move(s),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        streamer_factory
    );
}
}

/// @brief it should answer a start only after the command streamer opens, so a
/// command written after the answer reaches the sink.
TEST(TestCommonWriteTask, StartAnsweredAfterStreamerOpens) {
    x::breaker::Breaker cancel;
    auto streamer_factory = pipeline::testutil::simple_streamer_factory(
        std::vector<synnax::channel::Key>{1},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    Gate open;
    streamer_factory->open_gate = open.future;
    auto ctx = create_context();
    MockSink *sink = nullptr;
    auto write_task = create_write_task(ctx, streamer_factory, sink);

    ASSERT_TRUE(write_task->start("start_cmd", cancel));
    x::defer::defer stop([&] {
        open.release();
        write_task->stop("", false);
    });
    ASSERT_FALSE(write_task->start("start_cmd_2", cancel));
    EXPECT_TRUE(ctx->snapshot().empty());
    open.release();
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    const auto statuses = ctx->snapshot();
    EXPECT_EQ(statuses[0].details.cmd, "start_cmd");
    EXPECT_EQ(statuses[1].details.cmd, "start_cmd_2");
    for (const auto &status: statuses) {
        EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
        EXPECT_EQ(status.message, "Started task");
        EXPECT_TRUE(status.details.running);
    }
    ASSERT_TRUE(write_task->stop("stop_cmd", true));
}

/// @brief it should show a missed commands warning that holds while the task runs.
TEST(TestCommonWriteTask, MissedCommandsWarningHolds) {
    x::breaker::Breaker cancel;
    auto streamer_factory = pipeline::testutil::simple_streamer_factory(
        std::vector<synnax::channel::Key>{1},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    auto ctx = create_context();
    MockSink *sink = nullptr;
    auto write_task = create_write_task(ctx, streamer_factory, sink);
    ASSERT_TRUE(write_task->start("start_cmd", cancel));
    x::defer::defer stop([&] { write_task->stop("", false); });
    // The start answer comes after the streamer opens, so a miss must follow it.
    ASSERT_SOON_EQ([&] { return has_message(*ctx, "Started task"); }, true);
    streamer_factory->config.on_missed();
    const auto last = [&] { return ctx->last_status().message; };
    ASSERT_SOON_EQ(last, std::string("Missed commands"));
    std::this_thread::sleep_for(std::chrono::milliseconds(1500));
    const auto statuses = ctx->snapshot();
    EXPECT_EQ(statuses.back().message, "Missed commands");
    EXPECT_EQ(statuses.back().variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(statuses.back().details.running);
    ASSERT_TRUE(write_task->stop("stop_cmd", true));
}

namespace {
/// @brief commands that a spec pushes while the task runs.
struct CommandQueue {
    std::mutex mu;
    std::vector<x::telem::Frame> frames;
    bool closed = false;

    void push(x::telem::Frame fr) {
        std::lock_guard lock(this->mu);
        this->frames.push_back(std::move(fr));
    }
};

/// @brief reads the commands of a CommandQueue.
class QueueStreamer final : public pipeline::Streamer {
    std::shared_ptr<CommandQueue> queue;

public:
    explicit QueueStreamer(std::shared_ptr<CommandQueue> queue):
        queue(std::move(queue)) {}

    std::pair<x::telem::Frame, x::errors::Error> read() override {
        std::this_thread::sleep_for(std::chrono::milliseconds(5));
        std::lock_guard lock(this->queue->mu);
        if (this->queue->closed) return {x::telem::Frame(), freighter::STREAM_CLOSED};
        if (this->queue->frames.empty()) return {x::telem::Frame(0), x::errors::NIL};
        auto fr = std::move(this->queue->frames.front());
        this->queue->frames.erase(this->queue->frames.begin());
        return {std::move(fr), x::errors::NIL};
    }

    x::errors::Error close() override { return x::errors::NIL; }

    void close_send() override {
        std::lock_guard lock(this->queue->mu);
        this->queue->closed = true;
    }
    x::errors::Error set_channels(
        const std::vector<synnax::channel::Key> &,
        const synnax::framer::Units &
    ) override {
        return x::errors::NIL;
    }
};

/// @brief opens QueueStreamers on one queue and keeps the config of the last open.
class QueueStreamerFactory final : public pipeline::StreamerFactory {
    std::shared_ptr<CommandQueue> queue;

public:
    std::mutex mu;
    synnax::framer::StreamerConfig config;
    std::atomic<int> opens{0};

    explicit QueueStreamerFactory(std::shared_ptr<CommandQueue> queue):
        queue(std::move(queue)) {}

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        const synnax::framer::StreamerConfig cfg,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        {
            std::lock_guard lock(this->mu);
            this->config = cfg;
        }
        {
            std::lock_guard lock(this->queue->mu);
            this->queue->closed = false;
        }
        ++this->opens;
        return {std::make_unique<QueueStreamer>(this->queue), x::errors::NIL};
    }
};
}

/// @brief it should replace a missed commands warning with a later write error, so the
/// clean write after that error clears the warning status.
TEST(TestCommonWriteTask, WriteErrorAfterMissClearsOnACleanWrite) {
    x::breaker::Breaker cancel;
    const auto queue = std::make_shared<CommandQueue>();
    const auto streamer_factory = std::make_shared<QueueStreamerFactory>(queue);
    const auto ctx = create_context();
    const auto errors = std::make_shared<std::vector<x::errors::Error>>(std::vector{
        x::errors::Error(driver::errors::TEMPORARY_HARDWARE_ERROR, "busy"),
        x::errors::NIL,
    });
    const synnax::task::Task task{.key = x::uuid::create()};
    WriteTask write_task(
        task,
        ctx,
        // Longer than the window that a status waits for, so the error shows.
        x::breaker::Config{
            .name = "test",
            .base_interval = 1500 * x::telem::MILLISECOND,
        },
        std::make_unique<MockSink>(
            x::telem::Rate(0),
            std::vector<Sink::Output>{{1, std::nullopt, x::telem::UINT8_T, "cmd"}},
            false,
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            errors
        ),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        streamer_factory
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    // The start answer comes after the streamer opens, so a miss must follow it.
    ASSERT_SOON_EQ([&] { return has_message(*ctx, "Started task"); }, true);
    {
        std::lock_guard lock(streamer_factory->mu);
        streamer_factory->config.on_missed();
    }
    const auto last = [&] { return ctx->last_status().message; };
    ASSERT_SOON_EQ(last, std::string("Missed commands"));
    queue->push(x::telem::Frame(1, x::telem::Series(1.0)));
    ASSERT_SOON_EQ(last, std::string("Failed to write commands"));
    // The task sends the failed command again, which is the clean write.
    ASSERT_SOON_EQ(last, std::string("Task running"));
    EXPECT_EQ(ctx->snapshot().back().variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_TRUE(write_task.stop("stop", true));
}

namespace {
/// @brief a write task with two command channels, pump (1) and valve (4), whose
/// streamer reads a bypass bus, as it does in the Driver.
struct BusTest {
    std::shared_ptr<bypass::Bus> bus = std::make_shared<bypass::Bus>();
    std::shared_ptr<task::MockContext> ctx = create_context();
    std::shared_ptr<x::sync::List<x::telem::Frame>>
        writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    /// @brief the frames that the Core streams once the task starts.
    std::shared_ptr<std::vector<x::telem::Frame>>
        core_frames = std::make_shared<std::vector<x::telem::Frame>>();
    /// @brief the errors of the next writes.
    std::shared_ptr<std::vector<x::errors::Error>> errors;
    x::breaker::Breaker cancel;
    /// @brief the sink of the task, which the task owns.
    MockSink *sink;
    std::unique_ptr<WriteTask> task;

    /// @param failures how many writes fail with a temporary hardware error.
    /// @param wait the wait after each failure.
    /// @param slots the channels of the task with the units that the task states.
    explicit BusTest(
        const size_t failures,
        const x::telem::TimeSpan wait,
        const int max_retries = x::breaker::RETRY_INFINITELY,
        std::vector<synnax::task::ChannelSlot> slots = {}
    ):
        errors(
            std::make_shared<std::vector<x::errors::Error>>(
                failures,
                x::errors::Error(errors::TEMPORARY_HARDWARE_ERROR, "unplugged")
            )
        ) {
        auto s = std::make_unique<MockSink>(
            x::telem::Rate(0),
            std::vector<Sink::Output>{
                {1, std::nullopt, x::telem::UINT8_T, "pump"},
                {4, std::nullopt, x::telem::UINT8_T, "valve"},
            },
            false,
            this->writes,
            this->errors
        );
        this->sink = s.get();
        this->task = std::make_unique<WriteTask>(
            synnax::task::Task{
                .key = x::uuid::create(),
                .channel_slots = std::move(slots),
            },
            this->ctx,
            x::breaker::Config{
                .name = "test",
                .base_interval = wait,
                .max_retries = max_retries,
                .scale = 1,
            },
            std::move(s),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            std::make_shared<bypass::pipeline::StreamerFactory>(
                pipeline::testutil::simple_streamer_factory({1, 4}, this->core_frames),
                this->bus,
                x::control::WriterSubject{.name = "test"},
                x::breaker::Config{}
            ),
            MAX_COMMAND_AGE,
            this->sink->clock.now()
        );
    }

    ~BusTest() { this->task->stop("", false); }

    BusTest(const BusTest &) = delete;
    BusTest &operator=(const BusTest &) = delete;

    void start() {
        ASSERT_TRUE(this->task->start("start", this->cancel));
        this->wait_for("Started task");
    }

    void wait_for(const std::string &message) const {
        ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
            [&] { return this->ctx->last_status().message; },
            message,
            std::chrono::seconds(5),
            std::chrono::milliseconds(5)
        );
    }

    void send(const synnax::channel::Key key, const uint8_t value) const {
        this->bus->publish(
            x::telem::Frame(key, x::telem::Series(value, x::telem::UINT8_T))
        );
    }
};
}

/// @brief it should convert a command to the unit that the task states for its channel,
/// and send no command whose unit does not convert.
TEST(TestCommonWriteTask, TakesCommandsInTheStatedUnit) {
    BusTest t(
        0,
        x::telem::MILLISECOND,
        x::breaker::RETRY_INFINITELY,
        {{.channel = 4, .unit = "kPa"}}
    );
    t.start();
    const auto send = [&](const double value, const synnax::channel::Unit &unit) {
        x::telem::Frame fr(1, x::telem::Series(1.0));
        fr.emplace(4, x::telem::Series(value));
        t.bus->publish(fr, bypass::Origin(9, {}, {{4, unit}}));
    };
    send(2000, {.key = 5, .text = "Pa"});
    ASSERT_EVENTUALLY_EQ(t.writes->size(), 1);
    EXPECT_EQ(t.writes->at(0).at<uint8_t>(4, 0), 2);
    send(3, {.key = 6, .text = "V"});
    t.wait_for("Skipped invalid command");
    EXPECT_EQ(
        t.ctx->snapshot().back().description,
        "The unit of the last command on valve does not convert to kPa."
    );
    // The output that shares the frame still takes its command.
    ASSERT_EVENTUALLY_EQ(t.writes->size(), 2);
    EXPECT_FALSE(t.writes->at(1).contains(4));
    EXPECT_TRUE(t.writes->at(1).contains(1));
    send(4, {.key = 7, .text = "kPa"});
    t.wait_for("Task running");
}

/// @brief it should send the hardware only the newest command after an outage, not
/// each command that came during it.
TEST(TestCommonWriteTask, SendsOnlyTheNewestCommandAfterAnOutage) {
    BusTest t(1, 500 * x::telem::MILLISECOND);
    t.start();
    t.send(1, 1);
    ASSERT_EVENTUALLY_EQ(t.writes->size(), 1);
    for (const uint8_t v: {2, 3, 4, 5})
        t.send(1, v);
    t.wait_for("Skipped earlier commands");
    // A command after the outage shows that no other command follows the newest one.
    t.send(1, 6);
    t.wait_for("Task running");
    ASSERT_EQ(t.writes->size(), 3);
    EXPECT_EQ(t.writes->at(1).at<uint8_t>(1, 0), 5);
    EXPECT_EQ(t.writes->at(2).at<uint8_t>(1, 0), 6);
}

/// @brief it should name the channel of a dropped command until the hardware takes a
/// later command of that channel.
TEST(TestCommonWriteTask, NamesADroppedCommandUntilItsChannelWorks) {
    BusTest t(1, x::telem::MILLISECOND);
    t.sink->failure_time = x::telem::MINUTE;
    t.start();
    t.send(4, 1);
    t.wait_for("Dropped command");
    const auto status = t.ctx->snapshot().back();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(status.details.running);
    EXPECT_EQ(
        status.description,
        "The hardware did not take the last command on valve within 5 s. unplugged. "
        "Check the hardware, then send the command again."
    );
    t.sink->clock.reset();
    t.send(1, 1);
    ASSERT_EVENTUALLY_EQ(t.writes->size(), 2);
    t.wait_for("Dropped command");
    EXPECT_EQ(t.ctx->snapshot().back().description, status.description);
    t.send(4, 1);
    t.wait_for("Task running");
}

/// @brief it should keep the name of a dropped command while the hardware refuses the
/// next command of its channel.
TEST(TestCommonWriteTask, KeepsADroppedCommandAfterARefusedOne) {
    BusTest t(1, x::telem::MILLISECOND);
    t.sink->failure_time = x::telem::MINUTE;
    t.start();
    t.send(4, 1);
    t.wait_for("Dropped command");
    const auto dropped = t.ctx->snapshot().back();
    t.sink->clock.reset();
    // The output takes a uint8, so this command does not convert.
    t.bus->publish(x::telem::Frame(4, x::telem::Series(300.0)));
    t.wait_for("Skipped invalid command");
    t.send(1, 1);
    t.wait_for("Dropped command");
    EXPECT_EQ(t.ctx->snapshot().back().description, dropped.description);
    t.send(4, 1);
    t.wait_for("Task running");
}

/// @brief it should say that a command was dropped, and not that the hardware took the
/// last one, when the hardware refuses the newest command after an outage.
TEST(TestCommonWriteTask, NamesADropWhenTheNewestCommandIsRefused) {
    BusTest t(1, 500 * x::telem::MILLISECOND);
    t.start();
    t.send(4, 1);
    ASSERT_EVENTUALLY_EQ(t.writes->size(), 1);
    t.bus->publish(x::telem::Frame(4, x::telem::Series(300.0)));
    t.wait_for("Skipped invalid command");
    t.send(1, 1);
    t.wait_for("Dropped command");
    EXPECT_EQ(
        t.ctx->snapshot().back().description,
        "The hardware did not take the last command on valve within 5 s. Check the "
        "hardware, then send the command again."
    );
}

/// @brief it should say what to do when the task stops after its last try.
TEST(TestCommonWriteTask, SaysToStartAgainAfterTheLastTry) {
    BusTest t(10, x::telem::MILLISECOND, 2);
    t.start();
    t.send(4, 1);
    ASSERT_EVENTUALLY_FALSE(t.ctx->last_status().details.running);
    const auto status = t.ctx->last_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to write commands");
    EXPECT_EQ(
        status.description,
        "unplugged. The task stopped after too many failed tries. Check the hardware, "
        "then start the task again."
    );
    EXPECT_EQ(t.writes->size(), 3);
}

/// @brief it should say that the hardware may have missed the first part of a pulse,
/// until the hardware takes a later command of that channel.
TEST(TestCommonWriteTask, NamesAChannelWhosePulseWasSkipped) {
    BusTest t(1, 500 * x::telem::MILLISECOND);
    t.start();
    t.send(4, 1);
    ASSERT_EVENTUALLY_EQ(t.writes->size(), 1);
    t.send(4, 0);
    t.wait_for("Skipped earlier commands");
    const auto status = t.ctx->snapshot().back();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        status.description,
        "The hardware took the last command on valve, but may have missed earlier "
        "ones, which came while it was away or busy. Check its state, and send them "
        "again if you need them."
    );
    EXPECT_EQ(t.writes->at(1).at<uint8_t>(4, 0), 0);
    t.send(4, 1);
    t.wait_for("Task running");
}

/// @brief it should not say that the hardware took the last command of a channel once
/// it drops a later one.
TEST(TestCommonWriteTask, ReplacesASkipWithADropOfTheSameChannel) {
    BusTest t(1, 500 * x::telem::MILLISECOND);
    t.start();
    t.send(4, 1);
    ASSERT_EVENTUALLY_EQ(t.writes->size(), 1);
    t.send(4, 0);
    t.wait_for("Skipped earlier commands");
    t.sink->failure_time = x::telem::MINUTE;
    t.errors->emplace_back(errors::TEMPORARY_HARDWARE_ERROR, "unplugged");
    t.send(4, 1);
    t.wait_for("Dropped command");
    EXPECT_EQ(
        t.ctx->snapshot().back().description,
        "The hardware did not take the last command on valve within 5 s. unplugged. "
        "Check the hardware, then send the command again."
    );
}

/// @brief it should not name a channel of the frame of a dropped command that is not a
/// command channel of the task.
TEST(TestCommonWriteTask, NamesOnlyCommandChannelsOfADroppedCommand) {
    BusTest t(1, x::telem::MILLISECOND);
    t.sink->failure_time = x::telem::MINUTE;
    x::telem::Frame fr(2);
    fr.emplace(4, x::telem::Series(uint8_t{1}, x::telem::UINT8_T));
    fr.emplace(5, x::telem::Series(x::telem::Timestamp(1)));
    t.core_frames->push_back(std::move(fr));
    // The frame comes at the open, so another status can replace the start status.
    ASSERT_TRUE(t.task->start("start", t.cancel));
    t.wait_for("Dropped command");
    EXPECT_EQ(
        t.ctx->snapshot().back().description,
        "The hardware did not take the last command on valve within 5 s. unplugged. "
        "Check the hardware, then send the command again."
    );
}

/// @brief it should report a failed start and release the sink when the command
/// streamer fails to open.
TEST(TestCommonWriteTask, StreamerOpenErrorFailsStart) {
    x::breaker::Breaker cancel;
    auto streamer_factory = std::make_shared<pipeline::testutil::StreamerFactory>(
        std::vector{x::errors::UNKNOWN},
        std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>()
    );
    auto ctx = create_context();
    MockSink *sink = nullptr;
    auto write_task = create_write_task(ctx, streamer_factory, sink);

    write_task->start("start_cmd", cancel);
    x::defer::defer stop([&] { write_task->stop("", false); });
    // The failed start sends its reply, then a stop status.
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 2);
    const auto status = ctx->snapshot()[0];
    EXPECT_EQ(status.details.cmd, "start_cmd");
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to start task");
    EXPECT_FALSE(status.details.running);
    EXPECT_EQ(sink->stop_count, 1);
    write_task->stop("stop_cmd", true);
    EXPECT_EQ(sink->stop_count, 1);
}

/// @brief it should restart a task whose command pipeline failed, whether or not the
/// failed run has stopped yet.
TEST(TestCommonWriteTask, StartAfterFailureRestarts) {
    x::breaker::Breaker cancel;
    auto streamer_factory = pipeline::testutil::simple_streamer_factory(
        std::vector<synnax::channel::Key>{1},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    streamer_factory->open_errors = {x::errors::UNKNOWN};
    auto ctx = create_context();
    MockSink *sink = nullptr;
    auto write_task = create_write_task(ctx, streamer_factory, sink);

    ASSERT_TRUE(write_task->start("start_cmd", cancel));
    x::defer::defer stop([&] { write_task->stop("", false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    EXPECT_EQ(ctx->snapshot()[0].message, "Failed to start task");
    ASSERT_TRUE(write_task->start("start_cmd_2", cancel));
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().back().details.cmd, "start_cmd_2");
    const auto status = ctx->snapshot().back();
    EXPECT_EQ(status.message, "Started task");
    EXPECT_TRUE(status.details.running);
    EXPECT_EQ(sink->start_count, 2);
    EXPECT_EQ(sink->stop_count, 1);
    ASSERT_TRUE(write_task->stop("stop_cmd", true));
    EXPECT_EQ(sink->stop_count, 2);
}

/// @brief it should stop the sink before it restarts a task whose command pipeline
/// exited without an error.
TEST(TestCommonWriteTask, StartAfterCleanExitStopsSink) {
    x::breaker::Breaker cancel;
    auto streamer_factory = std::make_shared<pipeline::testutil::StreamerFactory>(
        std::vector<x::errors::Error>{},
        std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>(
            std::vector{pipeline::testutil::StreamerConfig{
                std::make_shared<std::vector<x::telem::Frame>>(),
                std::make_shared<std::vector<x::errors::Error>>(
                    std::vector{freighter::STREAM_CLOSED}
                ),
                x::errors::NIL,
            }}
        )
    );
    auto ctx = create_context();
    MockSink *sink = nullptr;
    auto write_task = create_write_task(ctx, streamer_factory, sink);

    ASSERT_TRUE(write_task->start("start_cmd", cancel));
    x::defer::defer stop([&] { write_task->stop("", false); });
    // A start while the command pipeline still runs is answered without a restart.
    ASSERT_EVENTUALLY_TRUE(write_task->start("start_cmd_2", cancel));
    EXPECT_EQ(sink->stop_count, 1);
    EXPECT_EQ(sink->start_count, 2);
    ASSERT_TRUE(write_task->stop("stop_cmd", true));
    EXPECT_EQ(sink->stop_count, 2);
}

namespace {
const auto OPEN_ERR = x::errors::Error(x::errors::UNAUTHORIZED, "no control authority");

/// @brief creates a write task with one state channel.
std::unique_ptr<WriteTask> create_state_write_task(
    const std::shared_ptr<driver::task::MockContext> &ctx,
    const std::shared_ptr<pipeline::testutil::WriterFactory> &writer_factory,
    const std::shared_ptr<std::vector<x::telem::Frame>> &cmd_reads,
    const std::shared_ptr<x::sync::List<x::telem::Frame>> &writes =
        std::make_shared<x::sync::List<x::telem::Frame>>(),
    const std::shared_ptr<std::vector<x::errors::Error>> &write_errors =
        std::make_shared<std::vector<x::errors::Error>>()
) {
    synnax::channel::Channel state;
    state.key = 2;
    state.data_type = x::telem::UINT8_T;
    state.is_virtual = true;
    const synnax::task::Task task{.key = x::uuid::create()};
    return std::make_unique<WriteTask>(
        task,
        ctx,
        x::breaker::Config{.name = "cat", .base_interval = x::telem::MILLISECOND},
        std::make_unique<MockSink>(
            x::telem::HERTZ * 100,
            std::vector<Sink::Output>{{1, state, x::telem::UINT8_T, "cmd"}},
            false,
            writes,
            write_errors
        ),
        writer_factory,
        pipeline::testutil::simple_streamer_factory(
            std::vector<synnax::channel::Key>{1},
            cmd_reads
        )
    );
}

/// @brief starts write_task, lets its state writer open after the start answer, and
/// expects the next status to be an error with message, caused by OPEN_ERR.
void expect_error_once_writer_opens(
    driver::task::MockContext &ctx,
    WriteTask &write_task,
    Gate &open,
    const std::string &message
) {
    x::breaker::Breaker cancel;
    ASSERT_TRUE(write_task.start("start_cmd", cancel));
    x::defer::defer stop([&] {
        open.release();
        write_task.stop("stop_cmd", true);
    });
    ASSERT_EVENTUALLY_EQ(ctx.snapshot().size(), 1);
    EXPECT_EQ(ctx.snapshot()[0].message, "Started task");
    open.release();
    ASSERT_EVENTUALLY_GE(ctx.snapshot().size(), 2);
    const auto status = ctx.snapshot()[1];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, message);
    EXPECT_EQ(status.description, OPEN_ERR.data());
}
}

/// @brief it should report a failed start when the state writer fails to open after
/// the command streamer opens.
TEST(TestCommonWriteTask, StateWriterOpenErrorFailsStart) {
    auto ctx = create_context();
    Gate open;
    const auto writer_factory = std::make_shared<pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector{OPEN_ERR}
    );
    writer_factory->open_gate = open.future;
    auto write_task = create_state_write_task(
        ctx,
        writer_factory,
        std::make_shared<std::vector<x::telem::Frame>>()
    );

    ASSERT_NO_FATAL_FAILURE(
        expect_error_once_writer_opens(*ctx, *write_task, open, "Failed to start task")
    );
}

/// @brief it should report a failed command while the state writer is still opening.
TEST(TestCommonWriteTask, CommandErrorWhileStateWriterOpens) {
    x::breaker::Breaker cancel;
    auto ctx = create_context();
    Gate open;
    const auto cmd_reads = std::make_shared<std::vector<x::telem::Frame>>();
    cmd_reads->emplace_back(1, x::telem::Series(static_cast<uint8_t>(1)));
    const auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const auto writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    writer_factory->open_gate = open.future;
    auto write_task = create_state_write_task(
        ctx,
        writer_factory,
        cmd_reads,
        writes,
        std::make_shared<std::vector<x::errors::Error>>(
            std::vector{x::errors::Error("base", "write error")}
        )
    );

    ASSERT_TRUE(write_task->start("start_cmd", cancel));
    x::defer::defer stop([&] {
        open.release();
        write_task->stop("stop_cmd", true);
    });
    ASSERT_EVENTUALLY_GE(writes->size(), 1);
    // The failed command stops the task, which waits for the state writer to open.
    open.release();
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    const auto status = ctx->snapshot()[1];
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to write commands");
    EXPECT_EQ(status.description, "write error");
}

/// @brief it should report a failed write when the state writer fails to reopen
/// after it opened.
TEST(TestCommonWriteTask, StateWriterReopenErrorFailsWrite) {
    auto ctx = create_context();
    // The second state write fails, the writer closes as unreachable, and the reopen
    // fails.
    const auto writer_factory = std::make_shared<pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector{x::errors::NIL, OPEN_ERR},
        std::vector{freighter::UNREACHABLE},
        std::vector{1}
    );
    // A writer error before the command streamer opens fails the start, so the writer
    // opens only after the start answer.
    Gate open;
    writer_factory->open_gate = open.future;
    auto write_task = create_state_write_task(
        ctx,
        writer_factory,
        std::make_shared<std::vector<x::telem::Frame>>()
    );

    ASSERT_NO_FATAL_FAILURE(expect_error_once_writer_opens(
        *ctx,
        *write_task,
        open,
        "Failed to write commands"
    ));
}

/// @brief it should stop when both pipelines run out of retries while the Core is
/// unreachable.
TEST(TestCommonWriteTask, CoreOutageStopsBothPipelines) {
    x::breaker::Breaker cancel;
    auto ctx = create_context();
    const std::vector unreachable(10, freighter::UNREACHABLE);
    synnax::channel::Channel state;
    state.key = 2;
    state.data_type = x::telem::UINT8_T;
    state.is_virtual = true;
    const synnax::task::Task task{.key = x::uuid::create()};
    auto write_task = std::make_unique<WriteTask>(
        task,
        ctx,
        x::breaker::Config{
            .name = "cat",
            .base_interval = x::telem::MILLISECOND,
            .max_retries = 2,
        },
        std::make_unique<MockSink>(
            x::telem::HERTZ * 100,
            std::vector<Sink::Output>{{1, state, x::telem::UINT8_T, "cmd"}},
            false
        ),
        std::make_shared<pipeline::testutil::WriterFactory>(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            unreachable
        ),
        std::make_shared<pipeline::testutil::StreamerFactory>(
            unreachable,
            std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>()
        )
    );

    ASSERT_TRUE(write_task->start("start_cmd", cancel));
    x::defer::defer stop([&] { write_task->stop("", false); });
    // The failed start sends its reply, then a stop status.
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    EXPECT_EQ(ctx->snapshot()[0].message, "Failed to start task");
    EXPECT_FALSE(write_task->stop("stop_cmd", true));
    const auto status = ctx->snapshot().back();
    EXPECT_EQ(status.details.cmd, "stop_cmd");
    EXPECT_FALSE(status.details.running);
}

/// @brief a task whose sink has no state channels never starts the state pipeline.
/// Stopping it must still release the sink, and must release it exactly once, so a
/// sink that claims hardware on start does not hold it while the task is stopped.
TEST(TestCommonWriteTask, testStopReleasesSinkWithoutStateChannels) {
    x::breaker::Breaker cancel;
    auto ctx = create_context();
    MockSink *raw_sink = nullptr;
    auto write_task = create_write_task(
        ctx,
        pipeline::testutil::simple_streamer_factory(
            std::vector<synnax::channel::Key>{1},
            std::make_shared<std::vector<x::telem::Frame>>()
        ),
        raw_sink
    );

    ASSERT_TRUE(write_task->start("start_cmd", cancel));
    x::defer::defer stop([&] { write_task->stop("", false); });
    ASSERT_EVENTUALLY_EQ(ctx->snapshot().size(), 1);
    EXPECT_EQ(raw_sink->start_count, 1);
    EXPECT_EQ(raw_sink->stop_count, 0);

    ASSERT_TRUE(write_task->stop("stop_cmd", true));
    EXPECT_EQ(raw_sink->stop_count, 1);

    ASSERT_FALSE(write_task->stop("stop_cmd_2", true));
    EXPECT_EQ(raw_sink->stop_count, 1);

    ASSERT_TRUE(write_task->start("start_cmd_2", cancel));
    EXPECT_EQ(raw_sink->start_count, 2);
    ASSERT_TRUE(write_task->stop("stop_cmd_3", true));
    EXPECT_EQ(raw_sink->stop_count, 2);
}

/// @brief it should refuse to build a sink with an output that has no data type, so
/// that an integration that leaves it out fails its first spec.
TEST(TestCommonWriteTask, OutputWithoutDataTypeThrows) {
    EXPECT_THROW(
        (void) std::make_unique<MockSink>(
            x::telem::Rate(0),
            std::vector<Sink::Output>{{.command = 1, .name = "cmd"}},
            false
        ),
        std::invalid_argument
    );
}

/// @brief it should run a sink with no outputs from start to stop with no streamer or
/// writer, and release its hardware exactly once.
TEST(TestCommonWriteTask, testRunsWithoutCommandChannels) {
    x::breaker::Breaker cancel;
    auto writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    auto streamer_factory = pipeline::testutil::simple_streamer_factory(
        {},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    auto sink = std::make_unique<MockSink>(
        x::telem::Rate(0),
        std::vector<Sink::Output>{},
        false
    );
    auto *raw_sink = sink.get();
    const synnax::task::Task task{.key = x::uuid::create()};
    auto ctx = create_context();
    WriteTask write_task(
        task,
        ctx,
        x::breaker::default_config("cat"),
        std::move(sink),
        writer_factory,
        streamer_factory
    );

    ASSERT_TRUE(write_task.start("start_cmd", cancel));
    ASSERT_EQ(ctx->snapshot().size(), 1);
    EXPECT_EQ(ctx->snapshot()[0].message, "Started task");
    EXPECT_TRUE(ctx->snapshot()[0].details.running);
    EXPECT_EQ(raw_sink->start_count, 1);

    ASSERT_FALSE(write_task.start("start_cmd_2", cancel));
    EXPECT_EQ(raw_sink->start_count, 1);

    ASSERT_TRUE(write_task.stop("stop_cmd", true));
    EXPECT_EQ(ctx->snapshot().back().message, "Stopped task");
    EXPECT_EQ(raw_sink->stop_count, 1);
    ASSERT_FALSE(write_task.stop("stop_cmd_2", true));
    EXPECT_EQ(raw_sink->stop_count, 1);

    EXPECT_EQ(streamer_factory->streamer_opens.load(), 0);
    EXPECT_EQ(writer_factory->writer_opens.load(), 0);
}

/// @brief it should give the sink the key and cancel token of the start command.
TEST(TestCommonWriteTask, ExecGivesTheSinkTheStartCommand) {
    x::breaker::Breaker cancel;
    auto sink = std::make_unique<MockSink>(
        x::telem::Rate(0),
        std::vector<Sink::Output>{},
        false
    );
    const auto *raw_sink = sink.get();
    WriteTask write_task(
        synnax::task::Task{.key = x::uuid::create()},
        create_context(),
        x::breaker::default_config("cat"),
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory(
            {},
            std::make_shared<std::vector<x::telem::Frame>>()
        )
    );
    synnax::task::Command cmd{.type = "start", .key = "start_cmd"};
    write_task.exec(cmd, cancel);
    EXPECT_EQ(raw_sink->start_key, "start_cmd");
    EXPECT_EQ(raw_sink->start_cancel, &cancel);
    ASSERT_TRUE(write_task.stop("stop_cmd", true));
}

/// @brief it should warn once without a retry wait for a skipped command, and clear the
/// warning on the next command.
TEST(TestCommonWriteTask, SkippedCommandWarnsWithoutBreaker) {
    x::breaker::Breaker cancel;
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    for (const uint8_t v: {0, 0, 1})
        reads->emplace_back(1, x::telem::Series(v, x::telem::UINT8_T));
    const auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    const synnax::task::Task task{.key = x::uuid::create()};
    const auto ctx = create_context();
    // A breaker wait would outlast the timeout below.
    WriteTask write_task(
        task,
        ctx,
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND},
        std::make_unique<SkippingSink>(writes),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        writes->size(),
        1,
        std::chrono::seconds(2),
        std::chrono::milliseconds(5)
    );
    ASSERT_SOON_EQ(
        [&] { return ctx->last_status().message; },
        std::string("Task running")
    );
    const auto statuses = ctx->snapshot();
    std::vector<synnax::task::Status> warnings;
    std::ranges::copy_if(statuses, std::back_inserter(warnings), [](const auto &s) {
        return s.variant == synnax::status::VARIANT_WARNING;
    });
    ASSERT_EQ(warnings.size(), 1);
    EXPECT_EQ(warnings[0].message, "Skipped invalid command");
    EXPECT_EQ(warnings[0].description, "Channel 1: 0 is not valid. Write 1.");
    EXPECT_TRUE(warnings[0].details.running);
    EXPECT_EQ(statuses.back().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(statuses.back().details.running);
    ASSERT_TRUE(write_task.stop("stop", true));
}

/// @brief it should convert each command to the data type of its output, and skip a
/// command out of the range of that type with a warning that names its channel and
/// value, while it writes the other commands of the frame and keeps running.
TEST(TestCommonWriteTask, ConvertsCommandsAndSkipsOutOfRange) {
    x::breaker::Breaker cancel;
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame mixed(2);
    mixed.emplace(1, x::telem::Series(300.0));
    mixed.emplace(4, x::telem::Series(static_cast<std::int64_t>(7)));
    reads->push_back(std::move(mixed));
    reads->emplace_back(4, x::telem::Series(8.0F));
    reads->emplace_back(1, x::telem::Series(static_cast<std::int64_t>(1)));
    const auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    auto sink = valve_and_setpoint_sink(writes);
    auto *raw = sink.get();
    const synnax::task::Task task{.key = x::uuid::create()};
    const auto ctx = create_context();
    WriteTask write_task(
        task,
        ctx,
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1, 4}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(writes->size(), 3);
    const auto &first = writes->at(0);
    ASSERT_EQ(first.size(), 1);
    EXPECT_FALSE(first.contains(1));
    EXPECT_EQ(first.series->at(0).data_type(), x::telem::FLOAT64_T);
    EXPECT_EQ(first.at<double>(4, -1), 7.0);
    EXPECT_EQ(writes->at(1).at<double>(4, -1), 8.0);
    EXPECT_EQ(writes->at(2).series->at(0).data_type(), x::telem::UINT8_T);
    EXPECT_EQ(writes->at(2).at<std::uint8_t>(1, -1), 1);
    ASSERT_EVENTUALLY_EQ_F(
        [&] {
            std::lock_guard lock(raw->chan_state_lock);
            return std::get<std::uint8_t>(raw->chan_state.at(3));
        },
        1
    );
    const auto statuses = ctx->snapshot();
    std::vector<synnax::task::Status> warnings;
    std::ranges::copy_if(statuses, std::back_inserter(warnings), [](const auto &s) {
        return s.variant == synnax::status::VARIANT_WARNING;
    });
    ASSERT_EQ(warnings.size(), 1);
    EXPECT_EQ(warnings[0].message, "Skipped invalid command");
    EXPECT_EQ(
        warnings[0].description,
        "channel valve_cmd: value 300 of a float64 series is out of range of uint8."
    );
    EXPECT_TRUE(warnings[0].details.running);
    EXPECT_TRUE(statuses.back().details.running);
    ASSERT_TRUE(write_task.stop("stop", true));
}

/// @brief it should skip the state of a command that does not convert to the data type
/// of its output.
TEST(TestCommonWriteTask, SkipsStateOfRefusedCommand) {
    x::breaker::Breaker cancel;
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->emplace_back(1, x::telem::Series(static_cast<std::int64_t>(5)));
    reads->emplace_back(1, x::telem::Series(-1.0));
    reads->emplace_back(4, x::telem::Series(1.0));
    const auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    auto sink = valve_and_setpoint_sink(writes);
    auto *raw = sink.get();
    const synnax::task::Task task{.key = x::uuid::create()};
    WriteTask write_task(
        task,
        create_context(),
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1, 4}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(writes->size(), 2);
    EXPECT_FALSE(writes->at(1).contains(1));
    std::lock_guard lock(raw->chan_state_lock);
    EXPECT_EQ(std::get<std::uint8_t>(raw->chan_state.at(3)), 5);
}

/// @brief it should keep the state of a command that the sink refuses, and echo the
/// other commands of the same write.
TEST(TestCommonWriteTask, KeepsStateOfACommandThatTheSinkRefuses) {
    auto state = state_channel();
    state.data_type = x::telem::FLOAT64_T;
    auto other = state;
    other.key = 4;
    RefusingSink sink(
        x::telem::HERTZ * 10,
        {{1, state, x::telem::FLOAT64_T, "a_cmd"},
         {2, other, x::telem::FLOAT64_T, "b_cmd"}},
        false
    );
    x::telem::Frame taken(1, x::telem::Series(3.0));
    ASSERT_NIL(sink.write(taken));
    x::telem::Frame mixed(2);
    mixed.emplace(1, x::telem::Series(7.0));
    mixed.emplace(2, x::telem::Series(8.0));
    ASSERT_NIL(sink.write(mixed));
    std::lock_guard lock(sink.chan_state_lock);
    EXPECT_EQ(std::get<double>(sink.chan_state.at(state.key)), 3);
    EXPECT_EQ(std::get<double>(sink.chan_state.at(other.key)), 8);
}

/// @brief a write task that runs a SkippingSink on the given commands.
struct SkippingWrite {
    std::shared_ptr<x::sync::List<x::telem::Frame>>
        writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    std::shared_ptr<driver::task::MockContext> ctx = create_context();
    std::unique_ptr<WriteTask> task;

    explicit SkippingWrite(const std::vector<uint8_t> &commands) {
        const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
        for (const auto v: commands)
            reads->emplace_back(1, x::telem::Series(v, x::telem::UINT8_T));
        synnax::task::Task t;
        t.key = x::uuid::create();
        this->task = std::make_unique<WriteTask>(
            t,
            this->ctx,
            x::breaker::Config{.name = "test", .base_interval = x::telem::MILLISECOND},
            std::make_unique<SkippingSink>(this->writes),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            pipeline::testutil::simple_streamer_factory({1}, reads)
        );
    }
};

/// @brief it should report a temporary error instead of a warning from the same write.
TEST(TestCommonWriteTask, TemporaryErrorTakesPrecedenceOverWarning) {
    x::breaker::Breaker cancel;
    SkippingWrite w({2});
    ASSERT_TRUE(w.task->start("start", cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ_F(
        [&] { return w.ctx->last_status().variant; },
        synnax::status::VARIANT_WARNING
    );
    const auto status = w.ctx->snapshot().back();
    EXPECT_EQ(status.message, "Failed to write commands");
    EXPECT_EQ(status.description, "device unreachable");
    ASSERT_TRUE(w.task->stop("stop", true));
}

/// @brief it should log a repeated warning once, and log it again after a clean write.
TEST(TestCommonWriteTask, RepeatedWarningLogsOnce) {
    x::breaker::Breaker cancel;
    WarningSink log;
    SkippingWrite w({0, 0, 1, 0});
    ASSERT_TRUE(w.task->start("start", cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ(log.count("0 is not valid"), 2);
    EXPECT_EQ(w.writes->size(), 1);
    ASSERT_TRUE(w.task->stop("stop", true));
}

namespace {
/// @brief a write task whose sink warns about each command as warn_of says. The clock
/// of the task moves only when a spec sets it.
struct WarningWrite {
    /// @brief the seconds on the clock of the task.
    std::shared_ptr<std::atomic<std::int64_t>>
        seconds = std::make_shared<std::atomic<std::int64_t>>(100);
    /// @brief the commands that the sink took.
    std::shared_ptr<std::atomic<std::size_t>>
        taken = std::make_shared<std::atomic<std::size_t>>(0);
    std::unique_ptr<WriteTask> task;

    class CallbackSink final : public Sink {
        std::function<Warning(double)> warn_of;
        std::shared_ptr<std::atomic<std::size_t>> taken;

    public:
        CallbackSink(
            std::function<Warning(double)> warn_of,
            std::shared_ptr<std::atomic<std::size_t>> taken
        ):
            Sink(std::vector<synnax::channel::Key>{1}),
            warn_of(std::move(warn_of)),
            taken(std::move(taken)) {}

        x::errors::Error write(x::telem::Frame &frame) override {
            this->warn(this->warn_of(frame.at<double>(1, 0)));
            ++*this->taken;
            return x::errors::NIL;
        }
    };

    /// @brief creates a task that takes the commands 0 to count - 1 in each of its
    /// first two runs.
    WarningWrite(const std::size_t count, std::function<Warning(double)> warn_of) {
        std::vector<pipeline::testutil::StreamerConfig> runs(2);
        for (auto &run: runs) {
            run.reads = std::make_shared<std::vector<x::telem::Frame>>();
            for (std::size_t i = 0; i < count; i++)
                run.reads->emplace_back(1, x::telem::Series(static_cast<double>(i)));
        }
        this->task = std::make_unique<WriteTask>(
            synnax::task::Task{.key = x::uuid::create()},
            create_context(),
            x::breaker::Config{.name = "test"},
            std::make_unique<CallbackSink>(std::move(warn_of), this->taken),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            std::make_shared<pipeline::testutil::StreamerFactory>(std::move(runs)),
            MAX_COMMAND_AGE,
            [seconds = this->seconds] {
                return std::chrono::steady_clock::time_point(
                    std::chrono::seconds(seconds->load())
                );
            }
        );
    }
};

/// @returns a warning about value, as a sink gives for a command it skips.
Warning invalid(const double value) {
    return {
        .message = "Skipped invalid command",
        .description = std::format("value {} is out of range.", value),
    };
}
}

/// @brief it should limit the lines of a warning whose text changes with each command,
/// and count the lines it skips on the next line.
TEST(TestCommonWriteTask, LimitsLinesOfAChangingWarning) {
    x::breaker::Breaker cancel;
    WarningSink log;
    WarningWrite w(1001, [&](const double value) {
        if (value == 1000) ++*w.seconds;
        return invalid(value);
    });
    ASSERT_TRUE(w.task->start("start", cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ(
        log.count("value 1000 is out of range. (990 lines skipped)"),
        1
    );
    EXPECT_EQ(log.count("value 0 is out of range."), 1);
    EXPECT_EQ(log.count("Skipped invalid command"), 11);
}

/// @brief it should limit the lines of a warning that a clean write clears each time.
TEST(TestCommonWriteTask, LimitsLinesOfAWarningThatComesBack) {
    x::breaker::Breaker cancel;
    WarningSink log;
    WarningWrite w(1000, [](const double value) {
        return std::fmod(value, 2) == 0 ? invalid(300) : Warning{};
    });
    ASSERT_TRUE(w.task->start("start", cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ(w.taken->load(), 1000);
    ASSERT_TRUE(w.task->stop("stop", true));
    EXPECT_EQ(log.count("Skipped invalid command"), 10);
}

/// @brief it should not count the repeats of a skipped warning, which are no lines, and
/// log that warning once the limit allows it.
TEST(TestCommonWriteTask, CountsNoRepeatsOfASkippedWarning) {
    x::breaker::Breaker cancel;
    WarningSink log;
    WarningWrite w(1001, [&](const double value) {
        if (value == 1000) ++*w.seconds;
        return invalid(std::min(value, 19.0));
    });
    ASSERT_TRUE(w.task->start("start", cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ(w.taken->load(), 1001);
    ASSERT_TRUE(w.task->stop("stop", true));
    EXPECT_EQ(log.count("value 19 is out of range. (9 lines skipped)"), 1);
    EXPECT_EQ(log.count("Skipped invalid command"), 11);
}

/// @brief it should log the first warning after a restart, although the run before used
/// up the limit in the same second.
TEST(TestCommonWriteTask, RestartLogsItsFirstWarning) {
    x::breaker::Breaker cancel;
    WarningSink log;
    WarningWrite w(100, invalid);
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_TRUE(w.task->start("start", cancel));
    ASSERT_EVENTUALLY_EQ(w.taken->load(), 100);
    ASSERT_TRUE(w.task->stop("stop", true));
    ASSERT_TRUE(w.task->start("restart", cancel));
    ASSERT_EVENTUALLY_EQ(w.taken->load(), 200);
    ASSERT_TRUE(w.task->stop("stop", true));
    EXPECT_EQ(log.count("value 0 is out of range."), 2);
}

/// @brief it should not count the lines that the run before a restart skipped.
TEST(TestCommonWriteTask, RestartForgetsTheSkippedLines) {
    x::breaker::Breaker cancel;
    WarningSink log;
    WarningWrite w(100, invalid);
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_TRUE(w.task->start("start", cancel));
    ASSERT_EVENTUALLY_EQ(w.taken->load(), 100);
    ASSERT_TRUE(w.task->stop("stop", true));
    ++*w.seconds;
    ASSERT_TRUE(w.task->start("restart", cancel));
    ASSERT_EVENTUALLY_EQ(w.taken->load(), 200);
    ASSERT_TRUE(w.task->stop("stop", true));
    EXPECT_EQ(log.count("value 0 is out of range."), 2);
    EXPECT_EQ(log.count("lines skipped"), 0);
}

/// @brief it should log a warning with a new message while it skips the lines of
/// another one.
TEST(TestCommonWriteTask, LogsANewMessagePastTheLimitOfAnother) {
    x::breaker::Breaker cancel;
    WarningSink log;
    WarningWrite w(100, [](const double value) {
        if (value < 99) return invalid(value);
        return Warning{.message = "Failed to write commands", .description = "Busy."};
    });
    ASSERT_TRUE(w.task->start("start", cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ(log.count("Failed to write commands: Busy."), 1);
    EXPECT_EQ(log.count("Skipped invalid command"), 10);
}

/// @brief it should log each command that the task sends, after the name of its
/// channel, with the result of the write.
TEST(TestCommonWriteTask, LogsEachCommandWithItsResult) {
    x::breaker::Breaker cancel;
    InfoSink log;
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->emplace_back(1, x::telem::Series(std::uint8_t{1}, x::telem::UINT8_T));
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = "heater";
    const auto writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    WriteTask write_task(
        t,
        create_context(),
        x::breaker::Config{.name = "test"},
        std::make_unique<MockSink>(
            x::telem::Rate(0),
            std::vector<Sink::Output>{
                {.command = 1, .data_type = x::telem::UINT8_T, .name = "valve"},
            },
            false,
            writes
        ),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    ASSERT_EVENTUALLY_EQ(
        log.count("heater (" + t.key.to_string() + "): sent valve=1: ok"),
        1
    );
    ASSERT_TRUE(write_task.stop("stop", true));
}

/// @brief it should log a command whose write failed, with the error.
TEST(TestCommonWriteTask, LogsFailedCommandWithItsError) {
    x::breaker::Breaker cancel;
    InfoSink log;
    SkippingWrite w({2});
    ASSERT_TRUE(w.task->start("start", cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    const x::errors::Error err(errors::TEMPORARY_HARDWARE_ERROR, "device unreachable");
    ASSERT_EVENTUALLY_GE(log.count("sent channel 1=2: failed: " + err.message()), 1);
    ASSERT_TRUE(w.task->stop("stop", true));
}

/// @brief a sink whose device answers each write and refuses each command above 5 on
/// channel 1, with a warning.
class AnsweringSink final : public Sink {
public:
    /// @brief how many times the task called write().
    std::size_t writes = 0;

    using Sink::Sink;

    x::errors::Error write(x::telem::Frame &frame) override {
        this->writes++;
        const auto &commands = this->convert(frame);
        this->answer("busy");
        const auto *value = commands.find(1, x::telem::UINT8_T);
        if (value != nullptr && x::telem::cast<double>(*value) > 5) {
            this->refuse(1);
            this->warn({.message = "Dropped command", .description = "Pump refused."});
        }
        this->set_state();
        return x::errors::NIL;
    }
};

/// @brief it should show both warnings when one command of a write has a foreign unit
/// and the device refuses another. A later write with only a foreign command should
/// reach no device and show nothing of the write before. No state should change.
TEST(TestCommonWriteTask, ShowsForeignAndRefusedCommands) {
    x::breaker::Breaker cancel;
    InfoSink log;
    const auto volts = [](const double value) {
        x::telem::Series s(value);
        s.unit_key = 6;
        return s;
    };
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->emplace_back(1, x::telem::Series(9.0));
    reads->back().emplace(4, volts(3));
    reads->emplace_back(4, volts(2));
    // The index of the command.
    reads->back().emplace(2, x::telem::Series(1.0));
    auto pump_state = state_channel();
    auto valve_state = state_channel();
    valve_state.key = 5;
    auto owned = std::make_unique<AnsweringSink>(
        x::telem::Rate(10),
        std::vector<Sink::Output>{
            {1, pump_state, x::telem::UINT8_T, "pump"},
            {4, valve_state, x::telem::UINT8_T, "valve"},
        },
        false
    );
    const auto *sink = owned.get();
    const auto ctx = create_context();
    WriteTask write_task(
        synnax::task::Task{
            .key = x::uuid::create(),
            .channel_slots = std::vector<
                synnax::task::ChannelSlot>{{.channel = 4, .unit = "kPa"}},
        },
        ctx,
        x::breaker::Config{.name = "test"},
        std::move(owned),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1, 4}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    const std::string
        foreign = "The unit of the last command on valve does not convert to kPa.";
    ASSERT_EVENTUALLY_EQ(
        log.count(
            "did not send valve=2, channel 2=1: Skipped invalid command: " + foreign
        ),
        1
    );
    EXPECT_EQ(
        log.count(
            "sent pump=9, valve=3: Dropped command: Pump refused. " + foreign +
            "; device answered: busy"
        ),
        1
    );
    EXPECT_EQ(log.count("device answered"), 1);
    ASSERT_TRUE(write_task.stop("stop", false));
    EXPECT_EQ(sink->writes, 1);
    for (const auto &[key, value]: sink->chan_state)
        EXPECT_EQ(x::telem::cast<double>(value), 0) << key;
    std::vector<common::Warning> warnings;
    for (const auto &s: ctx->snapshot())
        if (s.variant == synnax::status::VARIANT_WARNING)
            warnings.push_back({.message = s.message, .description = s.description});
    EXPECT_EQ(
        warnings,
        (std::vector<common::Warning>{
            {.message = "Dropped command", .description = "Pump refused. " + foreign},
            {.message = "Skipped invalid command", .description = foreign},
        })
    );
}

/// @brief a sink whose hardware a spec loses and gets back.
class HoldingSink final : public Sink {
    std::mutex mu;
    Warning held;
    std::vector<synnax::channel::Key> dropped_channels;

public:
    /// @brief the frames the sink wrote.
    std::shared_ptr<x::sync::List<x::telem::Frame>>
        writes = std::make_shared<x::sync::List<x::telem::Frame>>();
    std::atomic<bool> running{false};
    /// @brief the calls of held_warning().
    std::atomic<size_t> reads{0};
    /// @brief the calls of held_warning() while the sink was stopped.
    std::atomic<size_t> stopped_reads{0};
    /// @brief the error that flush() returns.
    x::errors::Error flush_err = x::errors::NIL;
    /// @brief the error that stop() returns.
    x::errors::Error stop_err = x::errors::NIL;
    /// @brief the clock of the task, which a failed command moves past its age.
    pipeline::testutil::Clock clock;

    explicit HoldingSink(Warning held, std::vector<synnax::channel::Key> commands):
        Sink(std::move(commands)), held(std::move(held)) {}

    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        this->running = true;
        return x::errors::NIL;
    }

    x::errors::Error flush() override { return this->flush_err; }

    x::errors::Error stop() override {
        this->running = false;
        return this->stop_err;
    }

    /// @brief skips a command of 0 with a warning of its own, and fails a command of 3
    /// for a minute.
    x::errors::Error write(x::telem::Frame &frame) override {
        const auto value = frame.at<uint8_t>(1, 0);
        if (value == 0) {
            this->warn({.message = "Skipped invalid command"});
            return x::errors::NIL;
        }
        if (value == 3) {
            this->clock.advance(x::telem::MINUTE);
            return {errors::TEMPORARY_HARDWARE_ERROR, "unplugged"};
        }
        this->writes->push_back(frame.deep_copy());
        return x::errors::NIL;
    }

    Warning held_warning() override {
        ++this->reads;
        if (!this->running) ++this->stopped_reads;
        std::lock_guard lock(this->mu);
        return this->held;
    }

    std::vector<synnax::channel::Key> held_drops() override {
        std::lock_guard lock(this->mu);
        return this->dropped_channels;
    }

    /// @brief reports the channels of the commands that the sink dropped by itself.
    void drop(std::vector<synnax::channel::Key> channels) {
        {
            std::lock_guard lock(this->mu);
            this->dropped_channels = std::move(channels);
        }
        this->warning_changed();
    }

    /// @brief holds warning, as the hardware thread of a sink does.
    void hold(Warning warning) {
        {
            std::lock_guard lock(this->mu);
            this->held = std::move(warning);
        }
        this->warning_changed();
    }
};

/// @brief a write task that runs a HoldingSink on the given commands to channel 1, or
/// with no command channels when commanded is false.
struct HoldingWrite {
    std::shared_ptr<driver::task::MockContext> ctx = create_context();
    HoldingSink *sink;
    x::breaker::Breaker cancel;
    std::unique_ptr<WriteTask> task;

    explicit HoldingWrite(
        const std::vector<uint8_t> &commands,
        Warning held = {},
        const bool commanded = true
    ) {
        const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
        for (const auto v: commands)
            reads->emplace_back(1, x::telem::Series(v, x::telem::UINT8_T));
        auto s = std::make_unique<HoldingSink>(
            std::move(held),
            commanded ? std::vector<synnax::channel::Key>{1}
                      : std::vector<synnax::channel::Key>{}
        );
        this->sink = s.get();
        synnax::task::Task t;
        t.key = x::uuid::create();
        this->task = std::make_unique<WriteTask>(
            t,
            this->ctx,
            x::breaker::Config{.name = "test", .base_interval = x::telem::MILLISECOND},
            std::move(s),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            pipeline::testutil::simple_streamer_factory({1}, reads),
            MAX_COMMAND_AGE,
            this->sink->clock.now()
        );
    }

    /// @brief returns the message of the latest status.
    [[nodiscard]] std::string message() const {
        return this->ctx->last_status().message;
    }

    /// @brief returns the description of the latest status.
    [[nodiscard]] std::string description() const {
        return this->ctx->last_status().description;
    }
};

/// @brief it should show a held warning of the sink beside a dropped command that came
/// before it, until the sink clears it.
TEST(TestCommonWriteTask, ShowsAHeldWarningBesideADroppedCommand) {
    HoldingWrite w({3});
    ASSERT_TRUE(w.task->start("start", w.cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    const std::string
        dropped = "The hardware did not take the last command on channel 1 within 5 s. "
                  "unplugged. Check the hardware, then send the command again.";
    // A status can wait out the window of the one before it.
    const auto wait_for = [&w](const std::string &description) {
        ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
            [&] { return w.description(); },
            description,
            std::chrono::seconds(5),
            std::chrono::milliseconds(5)
        );
    };
    ASSERT_NO_FATAL_FAILURE(wait_for(dropped));
    w.sink->hold(
        {.message = "Interrupted outputs", .description = "Module 3 left the bus."}
    );
    ASSERT_NO_FATAL_FAILURE(
        wait_for(dropped + " Interrupted outputs: Module 3 left the bus.")
    );
    EXPECT_EQ(w.message(), "Dropped command");
    w.sink->hold({});
    ASSERT_NO_FATAL_FAILURE(wait_for(dropped));
}

/// @brief it should name a command that the sink dropped by itself, through a later
/// write that the hardware has not taken, until the sink clears it.
TEST(TestCommonWriteTask, NamesACommandThatTheSinkDropped) {
    HoldingWrite w({1});
    w.sink->drop({1});
    ASSERT_TRUE(w.task->start("start", w.cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ(w.sink->writes->size(), 1);
    ASSERT_EVENTUALLY_EQ_F(
        [&] { return w.description(); },
        std::string(
            "The hardware did not take the last command on channel 1 within 5 s. "
            "Check the hardware, then send the command again."
        )
    );
    EXPECT_EQ(w.message(), "Dropped command");
    w.sink->drop({});
    // A status can wait out the window of the one before it.
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        w.message() != "Dropped command",
        std::chrono::seconds(5),
        std::chrono::milliseconds(5)
    );
}

/// @brief it should show a failed write of the commands that the sink held at the
/// stop as a failed write, and not as a failed stop.
TEST(TestCommonWriteTask, FailedFlushShowsAsFailedWrite) {
    HoldingWrite w({});
    w.sink->flush_err = x::errors::Error(
        driver::errors::CRITICAL_HARDWARE_ERROR,
        "device lost"
    );
    w.sink->stop_err = x::errors::Error(
        driver::errors::CRITICAL_HARDWARE_ERROR,
        "stop failed"
    );
    ASSERT_TRUE(w.task->start("start", w.cancel));
    ASSERT_EVENTUALLY_EQ_F([&] { return w.message(); }, std::string("Started task"));
    ASSERT_TRUE(w.task->stop("stop", true));
    const auto stopped = w.ctx->snapshot().back();
    EXPECT_EQ(stopped.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stopped.message, "Failed to write commands");
    EXPECT_EQ(stopped.description, "device lost");
}

/// @brief it should show a failed stop of the hardware as a failed stop when the sink
/// wrote the commands that it held.
TEST(TestCommonWriteTask, FailedStopShowsAsFailedStop) {
    HoldingWrite w({});
    w.sink->stop_err = x::errors::Error(
        driver::errors::CRITICAL_HARDWARE_ERROR,
        "stop failed"
    );
    ASSERT_TRUE(w.task->start("start", w.cancel));
    ASSERT_EVENTUALLY_EQ_F([&] { return w.message(); }, std::string("Started task"));
    ASSERT_TRUE(w.task->stop("stop", true));
    const auto stopped = w.ctx->snapshot().back();
    EXPECT_EQ(stopped.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stopped.message, "Failed to stop task");
    EXPECT_EQ(stopped.description, "stop failed");
}

/// @brief it should show a held warning as soon as the sink reports it, without a
/// write, and clear it once the sink reports that it ended.
TEST(TestCommonWriteTask, HeldWarningShowsWithoutAWrite) {
    HoldingWrite w({});
    ASSERT_TRUE(w.task->start("start", w.cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ_F([&] { return w.message(); }, std::string("Started task"));
    w.sink->hold(
        {.message = "Lost device", .description = "Device 1 is not answering."}
    );
    ASSERT_EVENTUALLY_EQ_F([&] { return w.message(); }, std::string("Lost device"));
    const auto warning = w.ctx->snapshot().back();
    EXPECT_EQ(warning.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(warning.description, "Device 1 is not answering.");
    EXPECT_TRUE(warning.details.running);
    w.sink->hold({});
    // The clear waits for the status window that the warning opened.
    ASSERT_SOON_EQ([&] { return w.message(); }, std::string("Task running"));
    EXPECT_EQ(w.ctx->snapshot().back().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(w.sink->writes->empty());
    ASSERT_TRUE(w.task->stop("stop", true));
}

/// @brief it should show a warning that the sink held before the task started.
TEST(TestCommonWriteTask, HeldWarningShowsWhenTheTaskStarts) {
    HoldingWrite w({}, {.message = "Lost device"});
    ASSERT_TRUE(w.task->start("start", w.cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_SOON_EQ([&] { return w.message(); }, std::string("Lost device"));
    ASSERT_TRUE(w.task->stop("stop", true));
}

/// @brief it should show the held warning of a sink with no command channels when the
/// task starts.
TEST(TestCommonWriteTask, HeldWarningShowsWhenATaskWithNoCommandsStarts) {
    HoldingWrite w({}, {.message = "Lost device"}, false);
    ASSERT_TRUE(w.task->start("start", w.cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_SOON_EQ([&] { return w.message(); }, std::string("Lost device"));
    ASSERT_TRUE(w.task->stop("stop", true));
}

/// @brief it should show the held warning again after a write that reports no warning
/// of its own.
TEST(TestCommonWriteTask, WriteShowsTheHeldWarningAfterItsOwn) {
    WarningSink log;
    HoldingWrite w({0, 1}, {.message = "Lost device"});
    ASSERT_TRUE(w.task->start("start", w.cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ(w.sink->writes->size(), 1);
    // Each change of the shown warning logs it: at the start, then after each write.
    ASSERT_EVENTUALLY_EQ(log.count("Lost device"), 2);
    EXPECT_EQ(log.count("Skipped invalid command"), 1);
    ASSERT_TRUE(w.task->stop("stop", true));
}

/// @brief it should keep the warning of the latest write when a held warning ends.
TEST(TestCommonWriteTask, EndedHeldWarningKeepsTheWarningOfAWrite) {
    WarningSink log;
    HoldingWrite w({0});
    ASSERT_TRUE(w.task->start("start", w.cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_EVENTUALLY_EQ(log.count("Skipped invalid command"), 1);
    const size_t reads = w.sink->reads;
    w.sink->hold({});
    ASSERT_EVENTUALLY_GE(w.sink->reads.load(), reads + 1);
    // Waits out the status window, so that a clear would reach the context.
    std::this_thread::sleep_for(std::chrono::milliseconds(1500));
    EXPECT_EQ(w.message(), "Skipped invalid command");
    ASSERT_TRUE(w.task->stop("stop", true));
}

/// @brief it should not read the held warning of a stopped sink.
TEST(TestCommonWriteTask, StoppedSinkGivesNoHeldWarning) {
    HoldingWrite w({});
    ASSERT_TRUE(w.task->start("start", w.cancel));
    x::defer::defer stop([&] { w.task->stop("", false); });
    ASSERT_TRUE(w.task->stop("stop", true));
    w.sink->hold(
        {.message = "Lost device", .description = "Device 1 is not answering."}
    );
    // Gives the notifier time to see the stopped sink before the next start.
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    ASSERT_TRUE(w.task->start("start", w.cancel));
    w.sink->hold(
        {.message = "Lost device", .description = "Device 2 is not answering."}
    );
    ASSERT_SOON_EQ(
        [&] { return w.description(); },
        std::string("Device 2 is not answering.")
    );
    EXPECT_EQ(w.sink->stopped_reads, 0);
    ASSERT_TRUE(w.task->stop("stop", true));
}

namespace {
/// @brief a breaker that retries a wait for a license each millisecond.
const x::breaker::Config LICENSE_BREAKER{
    .name = "license",
    .base_interval = x::telem::MILLISECOND,
    .max_retries = x::breaker::RETRY_INFINITELY,
    .scale = 1,
};

/// @brief expects ctx to show a wait for a license, ends refusing, then expects a later
/// status that clears the wait. A status that answers no command goes out at most once
/// per second.
void expect_license_wait_shown_then_cleared(
    driver::task::MockContext &ctx,
    std::atomic<bool> &refusing
) {
    const auto shows = [&] {
        const auto statuses = ctx.snapshot();
        return !statuses.empty() && statuses.back().message == "Waiting for a license";
    };
    ASSERT_SOON_EQ([&] { return has_message(ctx, "Waiting for a license"); }, true);
    refusing = false;
    ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(
        shows(),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
}
}

/// @brief it should show a license warning while its state writer waits for a license,
/// and clear it once the writer has stayed open for the warning delay.
TEST(TestCommonWriteTask, WarnsWhileStateWriterWaitsForALicense) {
    x::breaker::Breaker cancel;
    const auto state = state_channel();
    auto sink = std::make_unique<MockSink>(
        x::telem::HERTZ * 100,
        std::vector<Sink::Output>{{1, state, x::telem::UINT8_T, "cmd"}},
        false
    );
    auto writer_factory = std::make_shared<pipeline::testutil::WriterFactory>();
    writer_factory->refusal = synnax::errors::LICENSE_MISSING;
    writer_factory->refusing = true;
    auto streamer_factory = pipeline::testutil::simple_streamer_factory(
        std::vector<synnax::channel::Key>{1},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    const synnax::task::Task task{.key = x::uuid::create()};
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ctx->warning_delay = x::telem::MILLISECOND * 50;
    WriteTask write_task(
        task,
        ctx,
        LICENSE_BREAKER,
        std::move(sink),
        writer_factory,
        streamer_factory
    );
    ASSERT_TRUE(write_task.start("cmd", cancel));
    x::defer::defer stop([&] { write_task.stop("stop", true); });
    ASSERT_NO_FATAL_FAILURE(
        expect_license_wait_shown_then_cleared(*ctx, writer_factory->refusing)
    );
}

/// @brief it should show a license warning while its command streamer reopens into a
/// Core with no license, and clear it when the streamer opens, since no state loop
/// runs.
TEST(TestCommonWriteTask, WarnsWhileCommandStreamerWaitsForALicense) {
    x::breaker::Breaker cancel;
    auto sink = std::make_unique<MockSink>(
        x::telem::HERTZ * 100,
        std::vector<Sink::Output>{{1, std::nullopt, x::telem::UINT8_T, "cmd"}},
        false
    );
    // The first streamer loses the Core after the start, and the reopens then wait
    // for a license. The start answer waits for the first open, so a wait before it
    // shows nothing.
    const auto lost = std::make_shared<std::vector<x::telem::Frame>>();
    lost->emplace_back();
    auto streamer_factory = std::make_shared<pipeline::testutil::StreamerFactory>(
        std::vector{x::errors::NIL},
        std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>(
            std::vector<pipeline::testutil::StreamerConfig>{
                {lost,
                 std::make_shared<std::vector<x::errors::Error>>(
                     std::vector{freighter::UNREACHABLE}
                 ),
                 freighter::UNREACHABLE},
                {std::make_shared<std::vector<x::telem::Frame>>(),
                 nullptr,
                 x::errors::NIL},
            }
        )
    );
    streamer_factory->refusal = synnax::errors::LICENSE_MISSING;
    streamer_factory->refusing = true;
    const synnax::task::Task task{.key = x::uuid::create()};
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    WriteTask write_task(
        task,
        ctx,
        LICENSE_BREAKER,
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        streamer_factory
    );
    ASSERT_TRUE(write_task.start("cmd", cancel));
    x::defer::defer stop([&] { write_task.stop("stop", true); });
    ASSERT_NO_FATAL_FAILURE(
        expect_license_wait_shown_then_cleared(*ctx, streamer_factory->refusing)
    );
}

/// @brief it should keep the Core warning of a task with no state channels while its
/// command streamer opens and then fails again before the delay.
TEST(TestCommonWriteTask, KeepsCoreWarningThroughShortOpens) {
    x::breaker::Breaker cancel;
    auto sink = std::make_unique<MockSink>(
        x::telem::HERTZ * 100,
        std::vector<Sink::Output>{{1, std::nullopt, x::telem::UINT8_T, "cmd"}},
        false
    );
    // Each streamer opens, then loses the Core at its first read.
    auto streamer_factory = std::make_shared<pipeline::testutil::StreamerFactory>(
        std::vector<x::errors::Error>{},
        std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>(
            std::vector<pipeline::testutil::StreamerConfig>{
                {std::make_shared<std::vector<x::telem::Frame>>(),
                 std::make_shared<std::vector<x::errors::Error>>(
                     std::vector{freighter::UNREACHABLE}
                 ),
                 freighter::UNREACHABLE},
            }
        )
    );
    const synnax::task::Task task{.key = x::uuid::create()};
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ctx->warning_delay = x::telem::MILLISECOND * 50;
    WriteTask write_task(
        task,
        ctx,
        x::breaker::Config{
            .name = "flap",
            .base_interval = x::telem::MILLISECOND * 5,
            .max_retries = x::breaker::RETRY_INFINITELY,
            .scale = 1,
        },
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        streamer_factory
    );
    ASSERT_TRUE(write_task.start("cmd", cancel));
    const auto first_warning = [&]() -> std::optional<size_t> {
        const auto statuses = ctx->snapshot();
        for (size_t i = 0; i < statuses.size(); i++)
            if (statuses[i].message == "Failed to reach the Core") return i;
        return std::nullopt;
    };
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        first_warning().has_value(),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    // Longer than the status window, so a cleared warning would go out.
    std::this_thread::sleep_for(std::chrono::milliseconds(1500));
    const auto statuses = ctx->snapshot();
    for (auto i = first_warning().value_or(statuses.size()); i < statuses.size(); i++)
        ASSERT_EQ(statuses[i].message, "Failed to reach the Core");
    ASSERT_TRUE(write_task.stop("stop", true));
}
}
