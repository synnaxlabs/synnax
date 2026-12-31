// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <map>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/receiver.h"
#include "driver/bus/sender.h"
#include "driver/bus/tasks.h"
#include "driver/bus/testutil/testutil.h"
#include "driver/common/common.h"
#include "driver/common/holders.h"
#include "driver/common/read_task.h"
#include "driver/common/testutil.h"
#include "driver/common/write_task.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/serial/ports.h"
#include "driver/serial/pty.h"
#include "driver/serial/serial.h"
#include "driver/serial/settings.h"
#include "driver/task/task.h"
#include "driver/transport/errors.h"

namespace driver::serial {
namespace {
/// @brief Command is an ICD of lines such as "4.5" whose only item takes the commands
/// of float64 channel 2 up to 100, or 7 before the first command.
struct Command {
    synnax::icd::ICD ic;
    synnax::bus::WriteTarget target;
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;

    explicit Command(std::optional<x::telem::TimeSpan> period = std::nullopt) {
        auto v = bus::testutil::text_field("v");
        v.default_ = 7.0;
        v.max = 100.0;
        this->ic = bus::testutil::text_icd(v, {.icd = "valve", .message = "setpoint"});
        this->target = bus::testutil::write_target(this->ic, v, 2);
        this->target.period = period;
        synnax::channel::Channel ch;
        ch.key = 2;
        ch.name = "valve_setpoint";
        ch.data_type = x::telem::FLOAT64_T;
        ch.is_virtual = true;
        this->channels = {{2, ch}};
    }
};

/// @brief SerialWriteTask runs write tasks on a pseudo-terminal that plays the device.
class SerialWriteTask : public PtyTest {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        nullptr
    );
    std::shared_ptr<Ports> ports = std::make_shared<Ports>();
    std::unique_ptr<common::WriteTask> task;

    /// @brief creates the task of a target that sends Command on the port of props, and
    /// gets commands from commands.
    void create(
        const Settings &props,
        const Command &cmd,
        std::vector<x::telem::Frame> commands = {}
    ) {
        auto sender = ASSERT_NIL_P(
            bus::Sender::create({cmd.target}, {cmd.ic}, cmd.channels, {}, false)
        );
        this->task = bus::testutil::write_task(
            this->ctx,
            "serial write",
            this->acquire(props),
            std::move(sender),
            cmd.channels.at(2),
            std::move(commands)
        );
    }

    void TearDown() override {
        if (this->task != nullptr) this->task->stop("", false);
        PtyTest::TearDown();
    }

    /// @returns the bus::Acquire of the device on the port of props.
    [[nodiscard]] bus::Acquire acquire(const Settings &props) const {
        return [ports = this->ports, props] {
            return ports->acquire(
                Device{.key = "device", .name = "device", .props = props}
            );
        };
    }

    /// @brief reads from the port until what it read ends with suffix, or two seconds
    /// pass.
    [[nodiscard]] std::string read_until(const std::string &suffix) const {
        std::string got;
        const x::telem::Stopwatch sw;
        while (!got.ends_with(suffix) && sw.elapsed() < 2 * x::telem::SECOND)
            got += this->peer_read(suffix.size());
        return got;
    }
};
}

/// @brief it should send a message for a command on a target with no period.
TEST_F(SerialWriteTask, SendsCommandedMessage) {
    std::vector<x::telem::Frame> commands;
    commands.emplace_back(2, x::telem::Series(4.5));
    this->create(this->props(), Command(), std::move(commands));
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->peer_read(4), "4.5\n");
}

/// @brief it should log each command that it sends, after the name of its channel.
TEST_F(SerialWriteTask, LogsCommandWithChannelName) {
    common::InfoSink log;
    std::vector<x::telem::Frame> commands;
    commands.emplace_back(2, x::telem::Series(4.5));
    this->create(this->props(), Command(), std::move(commands));
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->peer_read(4), "4.5\n");
    ASSERT_EVENTUALLY_EQ(log.count("sent valve_setpoint=4.5: ok"), 1);
}

/// @brief it should skip a command that its field refuses with a warning, and send the
/// next good command.
TEST_F(SerialWriteTask, WarnsOnRefusedCommand) {
    std::vector<x::telem::Frame> commands;
    commands.emplace_back(2, x::telem::Series(1000.0));
    commands.emplace_back(2, x::telem::Series(4.5));
    this->create(this->props(), Command(), std::move(commands));
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->peer_read(4), "4.5\n");
    const auto statuses = this->ctx->snapshot();
    const auto refused = std::ranges::find_if(statuses, [](const auto &status) {
        return status.message == "Skipped invalid command";
    });
    ASSERT_NE(refused, statuses.end());
    ASSERT_EQ(refused->variant, synnax::status::VARIANT_WARNING);
    ASSERT_EQ(
        refused->description,
        "message setpoint: field v: 1000 is above the max 100"
    );
}

/// @brief it should send the message of a target on its period, with the default of a
/// field before its first command.
TEST_F(SerialWriteTask, SendsMessageOnPeriod) {
    this->create(this->props(), Command(100 * x::telem::MILLISECOND));
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->peer_read(2), "7\n");
    const x::telem::Stopwatch sw;
    ASSERT_EQ(this->peer_read(4), "7\n7\n");
    ASSERT_GE(sw.elapsed(), 150 * x::telem::MILLISECOND);
}

/// @brief it should send the last command of a target with a period on each period.
TEST_F(SerialWriteTask, SendsLastCommandOnPeriod) {
    std::vector<x::telem::Frame> commands;
    commands.emplace_back(2, x::telem::Series(3.0));
    this->create(
        this->props(),
        Command(50 * x::telem::MILLISECOND),
        std::move(commands)
    );
    ASSERT_TRUE(this->task->start("start", this->cancel));
    const auto got = this->read_until("3\n3\n");
    ASSERT_TRUE(got.ends_with("3\n3\n")) << got;
}

/// @brief it should share the port of a device with a read task on the device.
TEST_F(SerialWriteTask, SharesPortWithReadTask) {
    std::vector<x::telem::Frame> commands;
    commands.emplace_back(2, x::telem::Series(4.5));
    this->create(this->props(), Command(), std::move(commands));
    const auto v = bus::testutil::text_field("v");
    const auto ic = bus::testutil::text_icd(v);
    synnax::channel::Channel ch;
    ch.key = 3;
    ch.data_type = x::telem::FLOAT64_T;
    ch.is_virtual = true;
    auto receiver = ASSERT_NIL_P(
        bus::Receiver::create(
            {bus::testutil::read_entry(ic, v, 3)},
            {ic},
            {{3, ch}},
            {},
            false
        )
    );
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = "serial read";
    const auto writes = std::make_shared<pipeline::testutil::WriterFactory>();
    common::ReadClaims claims(INTEGRATION_NAME);
    common::ReadTask reader(
        t,
        this->ctx,
        common::unlimited_retry_config(t.name),
        std::make_unique<bus::Source>(
            this->acquire(this->props()),
            ASSERT_NIL_P(claims.claim("device", t)),
            std::move(receiver),
            std::vector{common::Input{.ch = ch}},
            true
        ),
        writes
    );
    ASSERT_TRUE(reader.start("start", this->cancel));
    x::defer::defer stop_reader([&reader] { reader.stop("stop", true); });
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->peer_read(4), "4.5\n");
    this->peer_write("1.5\n");
    ASSERT_EVENTUALLY_GE(writes->writes->size(), 1);
    ASSERT_EQ(writes->writes->at(0).at<double>(3, 0), 1.5);
}

/// @brief it should keep the port open for the other tasks on the device after a send
/// fails on an error of its own.
TEST_F(SerialWriteTask, KeepsPortOpenAfterFramingError) {
    Command cmd;
    cmd.ic.framing = synnax::icd::DelimitedFraming{.delimiter = "5"};
    std::vector<x::telem::Frame> commands;
    commands.emplace_back(2, x::telem::Series(4.5));
    const auto conn = ASSERT_NIL_P(this->ports->acquire(
        Device{.key = "device", .name = "device", .props = this->props()}
    ));
    this->create(this->props(), cmd, std::move(commands));
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EVENTUALLY_EQ(
        this->ctx->last_status().variant,
        synnax::status::VARIANT_ERROR
    );
    const auto status = this->ctx->last_status();
    ASSERT_EQ(status.message, "Failed to write commands");
    ASSERT_EQ(status.description, "the frame holds the delimiter");
    auto guard = conn->lock();
    ASSERT_NIL_P(guard.transport());
    ASSERT_EQ(guard.opens(), 1);
}

/// @brief it should fail a command of a target with a period while the port is
/// missing, and send the command when a write after the port opens takes it.
TEST_F(SerialWriteTask, FailsCommandOfPeriodicTargetWhilePortIsMissing) {
    const Link link("/dev/synnax-missing-port");
    auto props = this->props();
    props.path = link.path.string();
    const Command cmd(100 * x::telem::MILLISECOND);
    bus::Sink sink(
        this->acquire(props),
        ASSERT_NIL_P(
            bus::Sender::create({cmd.target}, {cmd.ic}, cmd.channels, {}, false)
        ),
        {cmd.channels.at(2)}
    );
    ASSERT_NIL(sink.start("start", this->cancel));
    x::defer::defer stop([&sink] { ASSERT_NIL(sink.stop()); });
    x::telem::Frame fr(2, x::telem::Series(4.5));
    ASSERT_OCCURRED_AS(sink.write(fr), transport::UNREACHABLE_ERROR);
    link.point(this->path());
    ASSERT_EVENTUALLY_NIL(sink.write(fr));
    // The target can send its default between the open and the write.
    const auto got = this->read_until("4.5\n");
    ASSERT_TRUE(got.ends_with("4.5\n")) << got;
}

/// @brief it should put the command that waited for a first message in the frame whose
/// write failed, so that a write of the frame sends the whole message.
TEST_F(SerialWriteTask, CompletesFrameOfFailedFirstMessage) {
    const auto v = bus::testutil::text_field("v");
    const auto w = bus::testutil::text_field("w", 1);
    auto ic = bus::testutil::text_icd(v);
    std::get<synnax::icd::TextPayload>(ic.messages[0].payload).fields.emplace_back(w);
    auto target = bus::testutil::write_target(ic, v, 2);
    target.message.bindings.push_back(
        bus::testutil::write_target(ic, w, 3).message.bindings[0]
    );
    const Link link("/dev/synnax-missing-port");
    auto props = this->props();
    props.path = link.path.string();
    const auto v_ch = bus::testutil::channel(2, x::telem::FLOAT64_T);
    const auto w_ch = bus::testutil::channel(3, x::telem::FLOAT64_T);
    bus::Sink sink(
        this->acquire(props),
        ASSERT_NIL_P(
            bus::Sender::create({target}, {ic}, {{2, v_ch}, {3, w_ch}}, {}, false)
        ),
        {v_ch, w_ch}
    );
    ASSERT_NIL(sink.start("start", this->cancel));
    x::defer::defer stop([&sink] { ASSERT_NIL(sink.stop()); });
    x::telem::Frame waiting(2, x::telem::Series(1.5));
    ASSERT_NIL(sink.write(waiting));
    x::telem::Frame fr(3, x::telem::Series(5.5));
    ASSERT_OCCURRED_AS(sink.write(fr), transport::UNREACHABLE_ERROR);
    link.point(this->path());
    ASSERT_EVENTUALLY_NIL(sink.write(fr));
    ASSERT_EQ(this->read_until("\n"), "1.5,5.5\n");
}

/// @brief it should send the default of a field after a restart, not the last command
/// of the earlier run.
TEST_F(SerialWriteTask, SendsDefaultAfterRestart) {
    const Command cmd(50 * x::telem::MILLISECOND);
    bus::Sink sink(
        this->acquire(this->props()),
        ASSERT_NIL_P(
            bus::Sender::create({cmd.target}, {cmd.ic}, cmd.channels, {}, false)
        ),
        {cmd.channels.at(2)}
    );
    ASSERT_NIL(sink.start("start", this->cancel));
    x::telem::Frame fr(2, x::telem::Series(4.5));
    ASSERT_NIL(sink.write(fr));
    ASSERT_TRUE(this->read_until("4.5\n").ends_with("4.5\n"));
    ASSERT_NIL(sink.stop());
    (void) this->peer_read(1024);
    ASSERT_NIL(sink.start("start", this->cancel));
    x::defer::defer stop([&sink] { ASSERT_NIL(sink.stop()); });
    ASSERT_EQ(this->peer_read(2), "7\n");
}

/// @brief it should warn when a send fails on the port, then reopen the port, send
/// again, and clear the warning.
TEST_F(SerialWriteTask, WarnsWhenPortFailsAndSendsWhenItReturns) {
    const Link link(this->path());
    auto props = this->props();
    props.path = link.path.string();
    this->create(props, Command(50 * x::telem::MILLISECOND));
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->read_until("7\n"), "7\n");
    this->close_peer();
    ASSERT_EVENTUALLY_EQ(this->ctx->last_status().message, "Failed to send message");
    const auto status = this->ctx->last_status();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    ASSERT_TRUE(status.details.running);
    this->open_peer();
    link.point(this->path());
    ASSERT_TRUE(this->read_until("7\n").ends_with("7\n"));
    ASSERT_EVENTUALLY_EQ(
        this->ctx->last_status().variant,
        synnax::status::VARIANT_SUCCESS
    );
    ASSERT_EQ(this->ctx->last_status().message, "Task running");
}

/// @brief it should warn when a periodic send fails on an error of its own, and keep
/// the port open for the other tasks on the device.
TEST_F(SerialWriteTask, WarnsWhenPeriodicSendFailsAndKeepsPortOpen) {
    Command cmd(50 * x::telem::MILLISECOND);
    cmd.ic.framing = synnax::icd::DelimitedFraming{.delimiter = "7"};
    const auto conn = ASSERT_NIL_P(this->ports->acquire(
        Device{.key = "device", .name = "device", .props = this->props()}
    ));
    this->create(this->props(), cmd);
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EVENTUALLY_EQ(this->ctx->last_status().message, "Failed to send message");
    const auto status = this->ctx->last_status();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    ASSERT_EQ(status.description, "the frame holds the delimiter");
    ASSERT_TRUE(status.details.running);
    auto guard = conn->lock();
    ASSERT_NIL_P(guard.transport());
    ASSERT_EQ(guard.opens(), 1);
}

/// @brief it should start a target with a period on a missing port, and warn while it
/// tries to open the port.
TEST_F(SerialWriteTask, WarnsWhilePortIsMissing) {
    auto props = this->props();
    props.path = "/dev/synnax-missing-port";
    this->create(props, Command(100 * x::telem::MILLISECOND));
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EVENTUALLY_EQ(this->ctx->last_status().message, "Failed to send message");
    const auto status = this->ctx->last_status();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    ASSERT_TRUE(status.details.running);
    ASSERT_TRUE(
        status.description.starts_with("failed to open serial port " + props.path)
    ) << status.description;
}

/// @brief it should fail to configure a task with no device and no target, and name
/// both.
TEST(SerialWriteConfigure, NamesMissingDeviceAndTargets) {
    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto factory = create_factory();
    cancel.start();
    const auto [tsk, handled] = factory->configure_task(
        ctx,
        synnax::task::Task{.name = "t", .type = WRITE_TASK_TYPE},
        "start-cmd",
        cancel
    );
    cancel.stop();
    ASSERT_TRUE(handled);
    ASSERT_EQ(tsk, nullptr);
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    ASSERT_EQ(statuses[0].variant, synnax::status::VARIANT_ERROR);
    ASSERT_EQ(statuses[0].message, "Failed to configure task");
    ASSERT_EQ(
        statuses[0].description,
        "device: this field is required\ntargets: at least one target must be enabled"
    );
}
}
