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
#include <memory>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/holders.h"
#include "driver/bus/tasks.h"
#include "driver/bus/testutil/testutil.h"
#include "driver/common/common.h"
#include "driver/common/read_task.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/serial/port.h"
#include "driver/serial/ports.h"
#include "driver/serial/pty.h"
#include "driver/serial/serial.h"
#include "driver/serial/settings.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"

namespace driver::serial {
namespace {
/// @brief SerialReadTask runs read tasks on a pseudo-terminal that plays the device.
class SerialReadTask : public PtyTest {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        nullptr
    );
    std::shared_ptr<pipeline::testutil::WriterFactory>
        writes = std::make_shared<pipeline::testutil::WriterFactory>();
    std::shared_ptr<Ports> ports = std::make_shared<Ports>();
    bus::ReadClaims claims{INTEGRATION_NAME};
    Device device;
    std::unique_ptr<common::ReadTask> task;

    /// @brief creates the task of an entry that reads bus::testutil::Lines on the port
    /// of props, sends poll, and sends start each time the port opens.
    void create(
        const Settings &props,
        std::optional<synnax::bus::Poll> poll = std::nullopt,
        const std::string &start = ""
    ) {
        bus::testutil::Lines lines;
        lines.entry.start_request.assign(start.begin(), start.end());
        lines.entry.poll = std::move(poll);
        this->create(props, lines);
    }

    /// @brief creates the task that reads lines on the port of props.
    void create(const Settings &props, const bus::testutil::Lines &lines) {
        this->device = Device{.key = "device", .name = "device", .props = props};
        this->task = bus::testutil::read_task(
            this->ctx,
            "serial read",
            [ports = this->ports, dev = this->device] { return ports->acquire(dev); },
            this->claims,
            "device",
            lines.entry,
            lines.ic,
            false,
            this->writes
        );
    }

    void TearDown() override {
        if (this->task != nullptr) this->task->stop("", false);
        PtyTest::TearDown();
    }

    /// @returns the last status of the task.
    [[nodiscard]] synnax::task::Status last_status() const {
        const auto statuses = this->ctx->snapshot();
        EXPECT_FALSE(statuses.empty());
        if (statuses.empty()) return {};
        return statuses.back();
    }
};
}

/// @brief it should decode a framed message from the port into a frame.
TEST_F(SerialReadTask, DecodesFramedMessageIntoFrame) {
    this->create(this->props());
    ASSERT_TRUE(this->task->start("start", this->cancel));
    this->peer_write("T,12.5\n");
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    ASSERT_EQ(this->writes->config.channels, (std::vector<synnax::channel::Key>{2, 1}));
    const auto &fr = this->writes->writes->at(0);
    ASSERT_EQ(fr.at<double>(2, 0), 12.5);
    ASSERT_GT(fr.at<std::int64_t>(1, 0), 0);
}

/// @brief it should send the poll query of an entry on its rate and read the reply.
TEST_F(SerialReadTask, SendsPollQueryOnItsRate) {
    this->create(
        this->props(),
        synnax::bus::Poll{.query = {'?'}, .rate = x::telem::Rate(5)}
    );
    const x::telem::Stopwatch sw;
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->peer_read(6), "?\n?\n?\n");
    ASSERT_GE(sw.elapsed(), 400 * x::telem::MILLISECOND);
    this->peer_write("T,7\n");
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    ASSERT_EQ(this->writes->writes->at(0).at<double>(2, 0), 7);
}

/// @brief it should drop the partial frame of the last open when another task on the
/// device fails the port and the port reopens.
TEST_F(SerialReadTask, DropsPartialFrameWhenAnotherTaskReopensPort) {
    this->create(this->props());
    ASSERT_TRUE(this->task->start("start", this->cancel));
    this->peer_write("T,5\nT,1");
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    const auto conn = ASSERT_NIL_P(this->ports->acquire(this->device));
    conn->lock().fail(x::errors::Error(transport::UNREACHABLE_ERROR, "hung up"));
    std::this_thread::sleep_until(conn->retry_at());
    ASSERT_NIL_P(conn->lock().transport());
    this->peer_write("2.5\nT,7\n");
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 2);
    ASSERT_EQ(this->writes->writes->at(1).at<double>(2, 0), 7);
}

/// @brief it should send the start request when the port opens, and again after the
/// port reopens.
TEST_F(SerialReadTask, SendsStartRequestEachTimePortOpens) {
    this->create(this->props(), std::nullopt, "S");
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->peer_read(2), "S\n");
    const auto conn = ASSERT_NIL_P(this->ports->acquire(this->device));
    conn->lock().fail(x::errors::Error(transport::UNREACHABLE_ERROR, "hung up"));
    std::this_thread::sleep_until(conn->retry_at());
    ASSERT_NIL_P(conn->lock().transport());
    std::string again;
    const x::telem::Stopwatch sw;
    while (again.size() < 2 && sw.elapsed() < 5 * x::telem::SECOND)
        again += this->peer_read(2 - again.size());
    ASSERT_EQ(again, "S\n");
    this->peer_write("T,7\n");
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    ASSERT_EQ(this->writes->writes->at(0).at<double>(2, 0), 7);
}

/// @brief it should send the start request again when the task restarts on a port that
/// another holder keeps open.
TEST_F(SerialReadTask, SendsStartRequestAgainWhenTaskRestarts) {
    this->create(this->props(), std::nullopt, "S");
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->peer_read(2), "S\n");
    const auto conn = ASSERT_NIL_P(this->ports->acquire(this->device));
    this->task->stop("stop", true);
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EQ(this->peer_read(2), "S\n");
}

/// @brief it should show a warning while the time in the lines is behind the last
/// stamp, and follow that time after the task restarts.
TEST_F(SerialReadTask, WarnsWhileDeviceTimeIsBehind) {
    synnax::icd::TimestampJSONField t;
    t.key = x::uuid::create();
    t.name = "t";
    t.pointer = "/t";
    t.time_format = "unix_sec";
    synnax::icd::FloatJSONField v;
    v.key = x::uuid::create();
    v.name = "v";
    v.pointer = "/v";
    bus::testutil::Lines lines;
    lines.ic.messages[0].payload = synnax::icd::JSONPayload{.fields = {t, v}};
    auto &read = lines.entry.messages[0];
    read.index = t.key;
    read.bindings = {{.field = t.key, .channel = 1}, {.field = v.key, .channel = 2}};
    this->create(this->props(), lines);
    ASSERT_TRUE(this->task->start("start", this->cancel));
    this->peer_write("{\"t\":100,\"v\":1}\n{\"t\":50,\"v\":2}\n");
    ASSERT_EVENTUALLY_EQ(this->last_status().message, "Device time not advancing");
    this->task->stop("stop", true);
    const auto before = this->writes->writes->size();
    ASSERT_TRUE(this->task->start("start", this->cancel));
    this->peer_write("{\"t\":50,\"v\":2}\n");
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), before + 1);
    ASSERT_EQ(
        this->writes->writes->at(before).at<std::int64_t>(1, 0),
        (50 * x::telem::SECOND).nanoseconds()
    );
}

/// @brief it should warn when the port fails while the task reads, and read again once
/// the port comes back.
TEST_F(SerialReadTask, WarnsWhenPortFailsAndReadsWhenItReturns) {
    const Link link(this->path());
    auto props = this->props();
    props.path = link.path.string();
    this->create(props);
    ASSERT_TRUE(this->task->start("start", this->cancel));
    this->peer_write("T,5\n");
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    this->close_peer();
    ASSERT_EVENTUALLY_EQ(this->last_status().message, "Failed to read data");
    const auto status = this->last_status();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    ASSERT_TRUE(status.details.running);
    this->open_peer();
    link.point(this->path());
    const x::telem::Stopwatch sw;
    while (this->writes->writes->size() < 2 && sw.elapsed() < 5 * x::telem::SECOND) {
        this->peer_write("T,7\n");
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
    }
    ASSERT_GE(this->writes->writes->size(), 2);
    ASSERT_EQ(this->writes->writes->at(1).at<double>(2, 0), 7);
}

/// @brief it should release the port when the task stops.
TEST_F(SerialReadTask, ReleasesPortOnStop) {
    this->create(this->props());
    ASSERT_TRUE(this->task->start("start", this->cancel));
    this->task->stop("stop", true);
    const auto port = ASSERT_NIL_P(Port::open(this->props()));
}

/// @brief it should fail to start when the port refuses its settings, and name the
/// setting.
TEST_F(SerialReadTask, FailsStartWhenPortRefusesSettings) {
    auto props = this->props();
    props.line.data_bits = 9;
    this->create(props);
    ASSERT_FALSE(this->task->start("start", this->cancel));
    const auto status = this->last_status();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    ASSERT_EQ(status.message, "Failed to start task");
    ASSERT_EQ(status.description, "data bits must be 5, 6, 7, or 8, got 9");
}

/// @brief it should start with a missing port, and warn while it tries to open it.
TEST_F(SerialReadTask, WarnsWhilePortIsMissing) {
    auto props = this->props();
    props.path = "/dev/synnax-missing-port";
    this->create(props);
    ASSERT_TRUE(this->task->start("start", this->cancel));
    ASSERT_EVENTUALLY_EQ(this->last_status().message, "Failed to read data");
    const auto status = this->last_status();
    ASSERT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    ASSERT_TRUE(status.details.running);
    ASSERT_TRUE(
        status.description.starts_with("failed to open serial port " + props.path)
    ) << status.description;
}
}
