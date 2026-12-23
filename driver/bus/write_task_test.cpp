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
#include <cstddef>
#include <cstdint>
#include <memory>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/sender.h"
#include "driver/bus/tasks.h"
#include "driver/bus/testutil/testutil.h"
#include "driver/common/write_task.h"
#include "driver/pipeline/control.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"

namespace driver::bus {
namespace {
/// @returns a channel of floats with key 2, named valve_cmd.
synnax::channel::Channel valve() {
    auto ch = testutil::channel(2, x::telem::FLOAT64_T, 0);
    ch.name = "valve_cmd";
    return ch;
}

/// @returns a sink that sends valve() every second, as a field with a max of 10, to a
/// device that is off.
Sink create_sink() {
    auto field = testutil::text_field("setpoint");
    field.max = 10;
    const auto ic = testutil::text_icd(field);
    auto target = testutil::write_target(ic, field, 2);
    target.period = x::telem::SECOND;
    auto sender = ASSERT_NIL_P(
        Sender::create({target}, {ic}, {{2, valve()}}, {}, false)
    );
    const auto conn = std::make_shared<transport::Connection>(
        transport::Connection::Config{
            .open = []
            -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
                return {nullptr, transport::UNREACHABLE_ERROR};
            },
        }
    );
    return {
        [conn] { return std::pair{conn, x::errors::NIL}; },
        std::move(sender),
        {valve()},
    };
}

/// @returns a float channel with key and name.
synnax::channel::Channel
command(const synnax::channel::Key key, const std::string &name) {
    auto ch = testutil::channel(key, x::telem::FLOAT64_T, 0);
    ch.name = name;
    return ch;
}

/// @brief Wire keeps the bytes of each write that a Port takes.
struct Wire {
    std::vector<std::string> writes;
    /// @brief written is true once writes holds a write.
    std::atomic<bool> written = false;
    /// @brief err is the error of each write, which then keeps no bytes.
    x::errors::Error err;
};

/// @brief Port is an open transport to a Wire.
class Port final : public transport::Transport {
    std::shared_ptr<Wire> wire;

public:
    explicit Port(std::shared_ptr<Wire> wire): wire(std::move(wire)) {}

    std::pair<transport::Chunk, x::errors::Error>
    read(x::telem::TimeSpan /*timeout*/) override {
        return {{}, x::errors::NIL};
    }

    x::errors::Error write(
        const std::span<const std::uint8_t> data,
        transport::FrameKind /*kind*/,
        x::telem::TimeSpan /*timeout*/
    ) override {
        if (this->wire->err) return this->wire->err;
        this->wire->writes.emplace_back(data.begin(), data.end());
        this->wire->written = true;
        return x::errors::NIL;
    }
};

/// @brief Drops passes each write of a pipeline to a sink, and records a drop.
class Drops final : public pipeline::Sink {
    bus::Sink &sink;

public:
    /// @brief dropped_any is true once the pipeline dropped a command.
    std::atomic<bool> dropped_any = false;

    explicit Drops(bus::Sink &sink): sink(sink) {}

    x::errors::Error write(x::telem::Frame &frame) override {
        return this->sink.write(frame);
    }

    void dropped(const std::vector<synnax::channel::Key> & /*channels*/) override {
        this->dropped_any = true;
    }
};

/// @returns the channel and value of each command in fr, in frame order.
std::vector<std::pair<synnax::channel::Key, double>>
commands_in(const x::telem::Frame &fr) {
    std::vector<std::pair<synnax::channel::Key, double>> out;
    for (const auto &[key, s]: fr)
        for (std::size_t i = 0; i < s.size(); i++)
            out.emplace_back(key, s.at<double>(static_cast<int>(i)));
    return out;
}
}

/// @brief it should give the name of each command channel, and nothing for another
/// channel.
TEST(Sink, NamesItsCommandChannels) {
    const auto sink = create_sink();
    EXPECT_EQ(sink.command_name(2), "valve_cmd");
    EXPECT_EQ(sink.command_name(3), std::nullopt);
    EXPECT_EQ(sink.streamer_config().channels, std::vector<synnax::channel::Key>{2});
}

/// @brief it should name the channel of a command that its field refuses, and no
/// channel of a command that waits for the device.
TEST(Sink, RefusesACommandOutOfRange) {
    auto sink = create_sink();
    x::breaker::Breaker cancel;
    ASSERT_NIL(sink.start("", cancel));
    x::telem::Frame good(2, x::telem::Series(5.0));
    ASSERT_OCCURRED_AS(sink.write(good), transport::UNREACHABLE_ERROR);
    EXPECT_TRUE(sink.take_refused().empty());
    x::telem::Frame bad(2, x::telem::Series(50.0));
    ASSERT_NIL(sink.write(bad));
    EXPECT_EQ(sink.take_warning().message, "Skipped invalid command");
    EXPECT_EQ(sink.take_refused(), std::set<synnax::channel::Key>{2});
    ASSERT_NIL(sink.stop());
}

/// @brief it should drop and name each command of a first message that the device did
/// not take within the command age, when the control pipeline sends the message again.
TEST(Sink, DropsEachCommandOfFailedFirstMessage) {
    const auto heater = command(1, "heater");
    const auto pump = command(2, "pump");
    const auto heater_field = testutil::text_field("heater");
    const auto pump_field = testutil::text_field("pump", 1);
    auto ic = testutil::text_icd(heater_field);
    std::get<synnax::icd::TextPayload>(ic.messages[0].payload)
        .fields.emplace_back(pump_field);
    // Neither field has a default, so the heater command waits for a pump command.
    auto target = testutil::write_target(ic, heater_field, heater.key);
    target.message.bindings.push_back(
        testutil::write_target(ic, pump_field, pump.key).message.bindings[0]
    );
    const pipeline::testutil::Clock clock;
    const auto failure_time = x::telem::MINUTE;
    // Each write opens the device again. The open fails and moves the clock past the
    // command age, so the retry of a failed message finds its commands too old.
    const auto conn = std::make_shared<transport::Connection>(
        transport::Connection::Config{
            .open = [clock, failure_time]
            -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
                clock.advance(failure_time);
                return {
                    nullptr,
                    x::errors::Error(transport::UNREACHABLE_ERROR, "device is off")
                };
            },
            .min_backoff = x::telem::TimeSpan::ZERO(),
        }
    );
    auto commands = std::make_shared<std::vector<x::telem::Frame>>();
    commands->emplace_back(heater.key, x::telem::Series(1.0));
    commands->emplace_back(pump.key, x::telem::Series(5.0));
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    common::WriteTask task(
        synnax::task::Task{.key = x::uuid::create(), .name = "heater and pump"},
        ctx,
        x::breaker::Config{
            .name = "heater and pump",
            .base_interval = x::telem::MILLISECOND,
            .max_retries = x::breaker::RETRY_INFINITELY,
            .scale = 1,
        },
        std::make_unique<Sink>(
            [conn] { return std::pair{conn, x::errors::NIL}; },
            ASSERT_NIL_P(
                Sender::create(
                    {target},
                    {ic},
                    {{heater.key, heater}, {pump.key, pump}},
                    {},
                    false
                )
            ),
            std::vector{heater, pump}
        ),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({heater.key, pump.key}, commands),
        common::MAX_COMMAND_AGE,
        clock.now()
    );
    x::breaker::Breaker cancel;
    ASSERT_TRUE(task.start("start", cancel));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return ctx->last_status().message; },
        std::string("Dropped commands"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(5)
    );
    EXPECT_EQ(
        ctx->last_status().description,
        "The hardware did not take the last commands on heater, pump within 5 s. "
        "device is off. Check the hardware, then send the commands again."
    );
    task.stop("", false);
}

/// @brief it should have the control pipeline drop a command of a target with a period
/// that the device did not take within the command age, and not send it once the
/// device opens.
TEST(Sink, DropsLateCommandOfTargetWithPeriod) {
    const auto heater = command(1, "heater");
    auto field = testutil::text_field("heater");
    field.default_ = 0;
    const auto ic = testutil::text_icd(field);
    auto target = testutil::write_target(ic, field, heater.key);
    target.period = x::telem::MILLISECOND;
    const pipeline::testutil::Clock clock;
    const auto on = std::make_shared<std::atomic<bool>>(false);
    const auto wire = std::make_shared<Wire>();
    // Each failed open moves the clock past the command age.
    const auto conn = std::make_shared<transport::Connection>(
        transport::Connection::Config{
            .open = [clock, on, wire]
            -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
                if (!on->load()) {
                    clock.advance(x::telem::MINUTE);
                    return {
                        nullptr,
                        x::errors::Error(transport::UNREACHABLE_ERROR, "device is off")
                    };
                }
                return {std::make_unique<Port>(wire), x::errors::NIL};
            },
            .min_backoff = x::telem::MILLISECOND,
            .max_backoff = x::telem::MILLISECOND,
        }
    );
    Sink sink(
        [conn] { return std::pair{conn, x::errors::NIL}; },
        ASSERT_NIL_P(Sender::create({target}, {ic}, {{heater.key, heater}}, {}, false)),
        {heater}
    );
    auto commands = std::make_shared<std::vector<x::telem::Frame>>();
    commands->emplace_back(heater.key, x::telem::Series(1.0));
    const auto drops = std::make_shared<Drops>(sink);
    pipeline::Control control(
        pipeline::testutil::simple_streamer_factory({heater.key}, commands),
        synnax::framer::StreamerConfig{.channels = {heater.key}},
        drops,
        x::breaker::Config{
            .name = "heater",
            .base_interval = x::telem::MILLISECOND,
            .max_retries = x::breaker::RETRY_INFINITELY,
            .scale = 1,
        },
        "",
        common::MAX_COMMAND_AGE,
        clock.now()
    );
    x::breaker::Breaker cancel;
    ASSERT_NIL(sink.start("", cancel));
    ASSERT_TRUE(control.start());
    EXPECT_EVENTUALLY_TRUE(drops->dropped_any.load());
    on->store(true);
    // The control pipeline can open the device before a send, so the open is no proof
    // of a send.
    EXPECT_EVENTUALLY_TRUE(wire->written.load());
    control.stop();
    ASSERT_NIL(sink.stop());
    ASSERT_FALSE(wire->writes.empty());
    for (const auto &write: wire->writes)
        EXPECT_EQ(write, "0\n");
}

/// @brief it should name only the channel of a refused command when the same write
/// takes the command of another target.
TEST(Sink, RefusesOnlyTheChannelOfTheRefusedCommand) {
    auto pressure = testutil::channel(3, x::telem::FLOAT64_T, 0);
    pressure.name = "pressure_cmd";
    std::vector<synnax::bus::WriteTarget> targets;
    std::vector<synnax::icd::ICD> icds;
    for (const synnax::channel::Key key: {2, 3}) {
        auto field = testutil::text_field("setpoint");
        field.max = 10;
        const auto ic = testutil::text_icd(field);
        auto target = testutil::write_target(ic, field, key);
        target.period = x::telem::SECOND;
        targets.push_back(target);
        icds.push_back(ic);
    }
    auto sender = ASSERT_NIL_P(
        Sender::create(targets, icds, {{2, valve()}, {3, pressure}}, {}, false)
    );
    const auto conn = std::make_shared<transport::Connection>(
        transport::Connection::Config{
            .open = []
            -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
                return {
                    std::make_unique<Port>(std::make_shared<Wire>()),
                    x::errors::NIL
                };
            },
        }
    );
    Sink sink(
        [conn] { return std::pair{conn, x::errors::NIL}; },
        std::move(sender),
        {valve(), pressure}
    );
    x::breaker::Breaker cancel;
    ASSERT_NIL(sink.start("", cancel));
    x::telem::Frame fr(2);
    fr.emplace(2, x::telem::Series(50.0));
    fr.emplace(3, x::telem::Series(5.0));
    ASSERT_NIL(sink.write(fr));
    EXPECT_EQ(sink.take_refused(), std::set<synnax::channel::Key>{2});
    ASSERT_NIL(sink.stop());
}

/// @brief it should put a command that waited for a failed message back in the frame,
/// after a refused command of its channel, so that a write of the frame again sends it.
TEST(Sink, GivesBackWaitingCommandAfterRefusedCommandOfItsChannel) {
    const auto heater = command(1, "heater");
    const auto pump = command(2, "pump");
    const auto fan = command(3, "fan");
    auto heater_field = testutil::text_field("heater");
    heater_field.max = 10;
    const auto pump_field = testutil::text_field("pump", 1);
    auto ic = testutil::text_icd(heater_field);
    std::get<synnax::icd::TextPayload>(ic.messages[0].payload)
        .fields.emplace_back(pump_field);
    // Neither field has a default, so a heater command waits for a pump command.
    auto target = testutil::write_target(ic, heater_field, heater.key);
    target.message.bindings.push_back(
        testutil::write_target(ic, pump_field, pump.key).message.bindings[0]
    );
    const auto fan_field = testutil::text_field("fan");
    const auto fan_ic = testutil::text_icd(fan_field);
    const auto wire = std::make_shared<Wire>();
    const auto conn = std::make_shared<transport::Connection>(
        transport::Connection::Config{
            .open = [wire]
            -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
                return {std::make_unique<Port>(wire), x::errors::NIL};
            },
            .min_backoff = x::telem::TimeSpan::ZERO(),
        }
    );
    Sink sink(
        [conn] { return std::pair{conn, x::errors::NIL}; },
        ASSERT_NIL_P(
            Sender::create(
                {target, testutil::write_target(fan_ic, fan_field, fan.key)},
                {ic, fan_ic},
                {{heater.key, heater}, {pump.key, pump}, {fan.key, fan}},
                {},
                false
            )
        ),
        {heater, pump, fan}
    );
    x::breaker::Breaker cancel;
    ASSERT_NIL(sink.start("", cancel));
    x::telem::Frame waits(heater.key, x::telem::Series(1.0));
    ASSERT_NIL(sink.write(waits));
    wire->err = x::errors::Error(transport::UNREACHABLE_ERROR, "device is off");
    x::telem::Frame fr(2);
    fr.emplace(heater.key, x::telem::Series(99.0));
    fr.emplace(fan.key, x::telem::Series(7.0));
    ASSERT_OCCURRED_AS(sink.write(fr), transport::UNREACHABLE_ERROR);
    EXPECT_EQ(sink.take_refused(), std::set<synnax::channel::Key>{heater.key});
    const auto warning = sink.take_warning();
    EXPECT_EQ(warning.message, "Skipped invalid command");
    EXPECT_EQ(
        warning.description,
        "message reading: field heater: 99 is above the max 10"
    );
    EXPECT_EQ(
        commands_in(fr),
        (std::vector<std::pair<synnax::channel::Key, double>>{
            {heater.key, 99.0},
            {fan.key, 7.0},
            {heater.key, 1.0},
        })
    );
    wire->err = x::errors::NIL;
    ASSERT_NIL(sink.write(fr));
    x::telem::Frame pumps(pump.key, x::telem::Series(5.0));
    ASSERT_NIL(sink.write(pumps));
    EXPECT_EQ(wire->writes, (std::vector<std::string>{"7\n", "1,5\n"}));
    ASSERT_NIL(sink.stop());
}
}
