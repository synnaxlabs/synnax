// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <limits>
#include <memory>
#include <mutex>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/write_task.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::common {
namespace {
constexpr synnax::channel::Key VALVE = 1;
constexpr synnax::channel::Key SETPOINT = 2;
constexpr synnax::channel::Key PUMP = 3;
constexpr synnax::channel::Key VALVE_STATE = 11;
constexpr synnax::channel::Key SETPOINT_STATE = 12;
constexpr synnax::channel::Key PUMP_STATE = 13;
constexpr synnax::channel::Key VALVE_WIDE_STATE = 14;
constexpr synnax::channel::Key PUMP_TWIN_STATE = 15;

/// @brief one write the sink received: the command channel, data type, and value of
/// each output whose command converted.
using Write = std::vector<
    std::tuple<synnax::channel::Key, x::telem::DataType, x::telem::SampleValue>>;

/// @brief a sink that records each write and echoes its state.
class RecordingSink final : public Sink {
    std::vector<Output> outs;
    std::mutex mu;
    std::vector<Write> writes;

public:
    explicit RecordingSink(const std::vector<Output> &outputs):
        Sink(x::telem::Rate(200), outputs, false), outs(outputs) {}

    x::errors::Error write(x::telem::Frame &frame) override {
        const auto &commands = this->convert(frame);
        Write w;
        for (const auto &out: this->outs)
            if (const auto *v = commands.find(out.command, out.data_type))
                w.emplace_back(out.command, out.data_type, *v);
        {
            std::lock_guard lock(this->mu);
            this->writes.push_back(std::move(w));
        }
        this->set_state();
        return x::errors::NIL;
    }

    std::vector<Write> recorded() {
        std::lock_guard lock(this->mu);
        return this->writes;
    }
};

synnax::channel::Channel
state_channel(const synnax::channel::Key key, const x::telem::DataType &dt) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.name = "state_" + std::to_string(key);
    ch.data_type = dt;
    ch.is_virtual = true;
    return ch;
}

std::vector<Sink::Output> outputs() {
    return {
        {.command = VALVE,
         .state = state_channel(VALVE_STATE, x::telem::UINT8_T),
         .data_type = x::telem::UINT8_T,
         .name = "valve_a"},
        {.command = SETPOINT,
         .state = state_channel(SETPOINT_STATE, x::telem::FLOAT64_T),
         .data_type = x::telem::FLOAT64_T,
         .name = "setpoint_b"},
        {.command = PUMP,
         .state = state_channel(PUMP_STATE, x::telem::INT16_T),
         .data_type = x::telem::INT16_T,
         .name = "pump_c"},
    };
}

/// @brief a write task over a RecordingSink that reads frames from a mock streamer.
struct Harness {
    synnax::task::Task task;
    std::shared_ptr<task::MockContext> ctx;
    std::shared_ptr<pipeline::testutil::WriterFactory> writer_factory;
    RecordingSink *sink;
    std::unique_ptr<WriteTask> write_task;

    explicit Harness(
        std::vector<x::telem::Frame> frames,
        const std::vector<Sink::Output> &outs = outputs()
    ):
        ctx(std::make_shared<task::MockContext>(nullptr)),
        writer_factory(std::make_shared<pipeline::testutil::WriterFactory>()) {
        this->task.key = x::uuid::create();
        this->task.name = "check write task";
        this->task.type = "check";
        auto reads = std::make_shared<std::vector<x::telem::Frame>>(std::move(frames));
        auto owned = std::make_unique<RecordingSink>(outs);
        this->sink = owned.get();
        this->write_task = std::make_unique<WriteTask>(
            this->task,
            this->ctx,
            x::breaker::default_config(this->task.name),
            std::move(owned),
            this->writer_factory,
            pipeline::testutil::simple_streamer_factory({VALVE, SETPOINT, PUMP}, reads)
        );
        synnax::task::Command cmd;
        cmd.task = this->task.key;
        cmd.type = synnax::task::START_CMD_TYPE;
        cmd.key = "start";
        x::breaker::Breaker cancel;
        this->write_task->exec(cmd, cancel);
    }

    ~Harness() { this->write_task->stop(false); }

    [[nodiscard]] std::optional<synnax::task::Status> latest() const {
        return this->ctx->latest_status(this->task.key);
    }

    /// @brief true when the latest status is a running warning whose description
    /// holds each of parts.
    [[nodiscard]] bool warns(const std::vector<std::string> &parts) const {
        const auto s = this->latest();
        if (!s.has_value() || s->variant != synnax::status::VARIANT_WARNING ||
            s->message != "Skipped invalid command" || !s->details.running)
            return false;
        for (const auto &p: parts)
            if (!s->description.contains(p)) return false;
        return true;
    }

    /// @brief returns each state value written for key.
    [[nodiscard]] std::vector<x::telem::SampleValue>
    states(const synnax::channel::Key key) const {
        std::vector<x::telem::SampleValue> out;
        for (const auto &fr: this->writer_factory->writes->snapshot())
            for (const auto &[k, s]: fr)
                if (k == key) out.push_back(s.at(-1));
        return out;
    }
};

x::telem::Frame
frame(std::vector<std::pair<synnax::channel::Key, x::telem::Series>> entries) {
    x::telem::Frame fr(entries.size());
    for (auto &[key, s]: entries)
        fr.emplace(key, std::move(s));
    return fr;
}

template<typename... Entries>
x::telem::Frame frame_of(Entries &&...entries) {
    std::vector<std::pair<synnax::channel::Key, x::telem::Series>> v;
    (v.emplace_back(std::forward<Entries>(entries)), ...);
    return frame(std::move(v));
}

constexpr auto TIMEOUT = std::chrono::seconds(5);
constexpr auto INTERVAL = std::chrono::milliseconds(5);
}

/// @brief it should throw at construction for an output without a data type.
TEST(WriteTaskCheck, OutputWithoutDataTypeThrows) {
    EXPECT_THROW(
        RecordingSink({{.command = VALVE, .name = "valve_a"}}),
        std::invalid_argument
    );
    auto outs = outputs();
    outs[2].data_type = x::telem::DataType();
    EXPECT_THROW(RecordingSink{outs}, std::invalid_argument);
}

/// @brief it should write the other commands of a frame whose first command is refused,
/// each as the type of its output, warn with the channel and value, and not echo the
/// refused state.
TEST(WriteTaskCheck, RefusedFirstCommandKeepsTheOthers) {
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(
        std::pair{VALVE, x::telem::Series(300.0)},
        std::pair{SETPOINT, x::telem::Series(std::int64_t{5})},
        std::pair{PUMP, x::telem::Series(-2.7)}
    ));
    Harness h(std::move(frames));
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        h.warns({"channel valve_a", "300"}),
        TIMEOUT,
        INTERVAL
    );
    const auto writes = h.sink->recorded();
    ASSERT_EQ(writes.size(), 1);
    const Write want = {
        {SETPOINT, x::telem::FLOAT64_T, 5.0},
        {PUMP, x::telem::INT16_T, std::int16_t{-2}},
    };
    EXPECT_EQ(writes[0], want);
    for (const auto &v: h.states(VALVE_STATE))
        EXPECT_EQ(x::telem::cast<std::uint8_t>(v), 0);
    const auto latest = h.latest();
    ASSERT_TRUE(latest.has_value());
    EXPECT_FALSE(latest.value().description.contains("setpoint_b"));
    EXPECT_FALSE(latest.value().description.contains("pump_c"));
}

/// @brief it should keep the commands on each side of a refused command in the middle
/// of a frame.
TEST(WriteTaskCheck, RefusedMiddleCommandKeepsTheOthers) {
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(
        std::pair{VALVE, x::telem::Series(1.0)},
        std::pair{SETPOINT, x::telem::Series(std::string("abc"))},
        std::pair{PUMP, x::telem::Series(std::int64_t{7})}
    ));
    Harness h(std::move(frames));
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        h.warns({"channel setpoint_b"}),
        TIMEOUT,
        INTERVAL
    );
    const auto writes = h.sink->recorded();
    ASSERT_EQ(writes.size(), 1);
    const Write want = {
        {VALVE, x::telem::UINT8_T, std::uint8_t{1}},
        {PUMP, x::telem::INT16_T, std::int16_t{7}},
    };
    EXPECT_EQ(writes[0], want);
}

/// @brief it should keep the commands before a refused last command.
TEST(WriteTaskCheck, RefusedLastCommandKeepsTheOthers) {
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(
        std::pair{SETPOINT, x::telem::Series(2.5)},
        std::pair{PUMP, x::telem::Series(1e6)}
    ));
    Harness h(std::move(frames));
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(h.warns({"channel pump_c"}), TIMEOUT, INTERVAL);
    const auto writes = h.sink->recorded();
    ASSERT_EQ(writes.size(), 1);
    const Write want = {{SETPOINT, x::telem::FLOAT64_T, 2.5}};
    EXPECT_EQ(writes[0], want);
    for (const auto &v: h.states(PUMP_STATE))
        EXPECT_EQ(x::telem::cast<std::int16_t>(v), 0);
}

/// @brief it should give the sink no command when every command of a frame is refused,
/// warn with each channel, and keep the task running.
TEST(WriteTaskCheck, AllRefusedSkipsTheWriteAndTheTaskRunsOn) {
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(
        std::pair{VALVE, x::telem::Series(std::numeric_limits<double>::quiet_NaN())},
        std::pair{PUMP, x::telem::Series(40000.0)}
    ));
    Harness h(std::move(frames));
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        h.warns({"channel valve_a", "channel pump_c", "40000"}),
        TIMEOUT,
        INTERVAL
    );
    const auto writes = h.sink->recorded();
    ASSERT_EQ(writes.size(), 1);
    EXPECT_TRUE(writes[0].empty());
    for (const auto &v: h.states(PUMP_STATE))
        EXPECT_EQ(x::telem::cast<std::int16_t>(v), 0);
}

/// @brief it should write a good command after a refused frame and clear the warning.
TEST(WriteTaskCheck, GoodCommandAfterRefusedFrameClearsTheWarning) {
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(std::pair{PUMP, x::telem::Series(-40000.0)}));
    frames.push_back(frame_of(std::pair{PUMP, x::telem::Series(std::uint64_t{12})}));
    Harness h(std::move(frames));
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            const auto s = h.latest();
            return h.sink->recorded().size() == 2 && s.has_value() &&
                   s->variant == synnax::status::VARIANT_SUCCESS && s->details.running;
        }(),
        TIMEOUT,
        INTERVAL
    );
    const auto writes = h.sink->recorded();
    EXPECT_TRUE(writes[0].empty());
    const Write want = {{PUMP, x::telem::INT16_T, std::int16_t{12}}};
    EXPECT_EQ(writes[1], want);
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            const auto states = h.states(PUMP_STATE);
            return !states.empty() && x::telem::cast<std::int16_t>(states.back()) == 12;
        }(),
        TIMEOUT,
        INTERVAL
    );
}

/// @brief it should convert a shared command to the data type of each output, and skip
/// only the output and state echo whose type refuses it.
TEST(WriteTaskCheck, SharedChannelConvertsForEachOutput) {
    auto outs = outputs();
    outs.push_back(
        {.command = VALVE,
         .state = state_channel(VALVE_WIDE_STATE, x::telem::INT16_T),
         .data_type = x::telem::INT16_T,
         .name = "valve_a"}
    );
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(std::pair{VALVE, x::telem::Series(300.0)}));
    Harness h(std::move(frames), outs);
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        h.warns({"channel valve_a", "300"}),
        TIMEOUT,
        INTERVAL
    );
    const auto writes = h.sink->recorded();
    ASSERT_EQ(writes.size(), 1);
    const Write want = {{VALVE, x::telem::INT16_T, std::int16_t{300}}};
    EXPECT_EQ(writes[0], want);
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            const auto states = h.states(VALVE_WIDE_STATE);
            return !states.empty() &&
                   x::telem::cast<std::int16_t>(states.back()) == 300;
        }(),
        TIMEOUT,
        INTERVAL
    );
    for (const auto &v: h.states(VALVE_STATE))
        EXPECT_EQ(x::telem::cast<std::uint8_t>(v), 0);
}

/// @brief it should give a command to each of two outputs of one data type on one
/// command channel, and echo it for both.
TEST(WriteTaskCheck, SharedChannelOfOneTypeWritesEachOutput) {
    auto outs = outputs();
    outs.push_back(
        {.command = PUMP,
         .state = state_channel(PUMP_TWIN_STATE, x::telem::INT16_T),
         .data_type = x::telem::INT16_T,
         .name = "pump_c"}
    );
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(std::pair{PUMP, x::telem::Series(std::int64_t{7})}));
    Harness h(std::move(frames), outs);
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            const auto a = h.states(PUMP_STATE);
            const auto b = h.states(PUMP_TWIN_STATE);
            return !a.empty() && !b.empty() &&
                   x::telem::cast<std::int16_t>(a.back()) == 7 &&
                   x::telem::cast<std::int16_t>(b.back()) == 7;
        }(),
        TIMEOUT,
        INTERVAL
    );
    const auto writes = h.sink->recorded();
    ASSERT_EQ(writes.size(), 1);
    const Write want = {
        {PUMP, x::telem::INT16_T, std::int16_t{7}},
        {PUMP, x::telem::INT16_T, std::int16_t{7}},
    };
    EXPECT_EQ(writes[0], want);
}

/// @brief it should give the sink only the commands of its own frame, never a command
/// from an earlier frame.
TEST(WriteTaskCheck, LaterFrameDoesNotRepeatAnEarlierCommand) {
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(std::pair{VALVE, x::telem::Series(1.0)}));
    frames.push_back(frame_of(std::pair{PUMP, x::telem::Series(std::int64_t{7})}));
    frames.push_back(frame_of(std::pair{VALVE, x::telem::Series(300.0)}));
    Harness h(std::move(frames));
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        h.sink->recorded().size() == 3 && h.warns({"channel valve_a", "300"}),
        TIMEOUT,
        INTERVAL
    );
    const auto writes = h.sink->recorded();
    const Write first = {{VALVE, x::telem::UINT8_T, std::uint8_t{1}}};
    const Write second = {{PUMP, x::telem::INT16_T, std::int16_t{7}}};
    EXPECT_EQ(writes[0], first);
    EXPECT_EQ(writes[1], second);
    EXPECT_TRUE(writes[2].empty());
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            const auto states = h.states(VALVE_STATE);
            return !states.empty() && x::telem::cast<std::uint8_t>(states.back()) == 1;
        }(),
        TIMEOUT,
        INTERVAL
    );
}

/// @brief it should give the sink the last sample of each command series, with or
/// without a conversion.
TEST(WriteTaskCheck, TakesTheLastSampleOfEachCommand) {
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(
        std::pair{VALVE, x::telem::Series(std::vector<double>{0.0, 1.0})},
        std::pair{PUMP, x::telem::Series(std::vector<std::int16_t>{1, 9})}
    ));
    Harness h(std::move(frames));
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        h.sink->recorded().size() == 1,
        TIMEOUT,
        INTERVAL
    );
    const Write want = {
        {VALVE, x::telem::UINT8_T, std::uint8_t{1}},
        {PUMP, x::telem::INT16_T, std::int16_t{9}},
    };
    EXPECT_EQ(h.sink->recorded()[0], want);
}

/// @brief it should skip an empty command series, as the Core relays one, and write
/// the other commands of the frame.
TEST(WriteTaskCheck, SkipsAnEmptyCommandSeries) {
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of(
        std::pair{VALVE, x::telem::Series(x::telem::UINT8_T, 0)},
        std::pair{SETPOINT, x::telem::Series(x::telem::FLOAT32_T, 0)},
        std::pair{PUMP, x::telem::Series(std::int16_t{7})}
    ));
    Harness h(std::move(frames));
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        h.sink->recorded().size() == 1,
        TIMEOUT,
        INTERVAL
    );
    const Write want = {{PUMP, x::telem::INT16_T, std::int16_t{7}}};
    EXPECT_EQ(h.sink->recorded()[0], want);
    const auto status = h.latest();
    ASSERT_TRUE(status.has_value());
    EXPECT_NE(status.value().variant, synnax::status::VARIANT_ERROR);
    EXPECT_TRUE(status.value().details.running);
}
}
