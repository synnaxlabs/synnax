// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <memory>
#include <mutex>
#include <sstream>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/ni/write_task.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::ni {
namespace {
/// @brief holds each buffer that a RecordingWriter wrote.
struct Recorder {
    std::mutex mu;
    std::vector<std::vector<std::uint8_t>> writes;

    std::vector<std::vector<std::uint8_t>> recorded() {
        std::lock_guard lock(this->mu);
        return this->writes;
    }
};

/// @brief digital output hardware that records each write.
class RecordingWriter final : public hardware::Writer<std::uint8_t> {
    std::shared_ptr<Recorder> rec;

public:
    explicit RecordingWriter(std::shared_ptr<Recorder> rec): rec(std::move(rec)) {}

    x::errors::Error start() override { return x::errors::NIL; }
    x::errors::Error stop() override { return x::errors::NIL; }
    x::errors::Error abort() override { return x::errors::NIL; }

    x::errors::Error write(const std::vector<std::uint8_t> &data) override {
        std::lock_guard lock(this->rec->mu);
        this->rec->writes.push_back(data);
        return x::errors::NIL;
    }

    std::pair<bool, x::errors::Error> wait(x::telem::TimeSpan) override {
        return {false, x::errors::NIL};
    }
};

/// @brief a digital write task with one output line on a Core, over recording
/// hardware, that reads one command from a mock streamer.
struct Harness {
    std::shared_ptr<synnax::Synnax> client;
    synnax::task::Task task;
    std::shared_ptr<driver::task::MockContext> ctx;
    std::shared_ptr<Recorder> rec = std::make_shared<Recorder>();
    std::unique_ptr<common::WriteTask> write_task;

    Harness():
        client(std::make_shared<synnax::Synnax>(new_test_client())),
        ctx(std::make_shared<driver::task::MockContext>(this->client)) {}

    /// @brief creates the task on the Core and starts it with command as its only
    /// command.
    void start(x::telem::Series command) {
        synnax::rack::Rack rack;
        rack.name = "digital write check rack";
        ASSERT_NIL(this->client->racks.create(rack));
        synnax::ni::device::Device dev;
        dev.rack = rack.key;
        dev.name = make_unique_name("digital write check device");
        dev.resource_name = "Dev1";
        dev.alias = "Dev1";
        dev.model = "NI 9472";
        ASSERT_NIL(this->client->ni.devices.create(dev));
        const auto cmd = create_virtual_channel(*this->client, x::telem::UINT8_T);
        const auto state = create_virtual_channel(*this->client, x::telem::UINT8_T);
        this->task.key = x::uuid::create();
        this->task.rack = rack.key;
        this->task.name = "digital write check";
        this->task.type = "ni_digital_write";
        this->task.config =
            x::json::json{
                {"state_rate", 50},
                {"channels",
                 x::json::json::array(
                     {{{"key", "do0"},
                       {"cmd_channel", cmd.key},
                       {"state_channel", state.key},
                       {"port", 0},
                       {"line", 0},
                       {"device", dev.key.to_string()}}}
                 )},
            }
                .get<x::json::json::object_t>();
        auto cfg = ASSERT_NIL_P(
            WriteTaskConfig::parse(this->client, this->task, common::TimingConfig())
        );
        auto sink = std::make_unique<WriteTaskSink<std::uint8_t>>(
            std::move(cfg),
            [rec = this->rec](const WriteTaskConfig &)
                -> std::pair<
                    std::unique_ptr<hardware::Writer<std::uint8_t>>,
                    x::errors::Error> {
                return {std::make_unique<RecordingWriter>(rec), x::errors::NIL};
            },
            nullptr,
            this->task,
            common::OutputClaims()
        );
        auto reads = std::make_shared<std::vector<x::telem::Frame>>();
        reads->emplace_back(cmd.key, std::move(command));
        this->write_task = std::make_unique<common::WriteTask>(
            this->task,
            this->ctx,
            x::breaker::default_config(this->task.name),
            std::move(sink),
            std::make_shared<driver::pipeline::testutil::WriterFactory>(),
            driver::pipeline::testutil::simple_streamer_factory({cmd.key}, reads)
        );
        synnax::task::Command start;
        start.task = this->task.key;
        start.type = synnax::task::START_CMD_TYPE;
        start.key = "start";
        x::breaker::Breaker cancel;
        this->write_task->exec(start, cancel);
    }

    ~Harness() {
        if (this->write_task != nullptr) this->write_task->stop(false);
    }

    [[nodiscard]] bool warned() const {
        const auto s = this->ctx->latest_status(this->task.key);
        return s.has_value() && s->variant == synnax::status::VARIANT_WARNING;
    }
};
}

/// @brief it should take each command to a digital output line as a boolean, as a
/// Modbus coil does: a number is on unless it is 0. A command of 0.5, -1, or 2 turns
/// the line on, with no skipped command.
TEST(DigitalWriteCheck, LineTakesCommandsAsBooleans) {
    const auto check = [](x::telem::Series command, const std::uint8_t want) {
        std::ostringstream os;
        os << command;
        const auto text = os.str();
        Harness h;
        h.start(std::move(command));
        ASSERT_NE(h.write_task, nullptr) << text;
        ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
            !h.rec->recorded().empty() || h.warned(),
            std::chrono::seconds(5),
            std::chrono::milliseconds(5)
        );
        const auto s = h.ctx->latest_status(h.task.key);
        const std::string status = s.has_value()
                                     ? s.value().message + ": " + s.value().description
                                     : "no status";
        EXPECT_FALSE(h.warned()) << text << ": " << status;
        const auto writes = h.rec->recorded();
        ASSERT_EQ(writes.size(), 1) << text;
        ASSERT_EQ(writes[0].size(), 1) << text;
        EXPECT_EQ(int{writes[0][0]}, int{want}) << text;
    };
    check(x::telem::Series(0.0), 0);
    check(x::telem::Series(1.0), 1);
    check(x::telem::Series(0.5), 1);
    check(x::telem::Series(std::int64_t{-1}), 1);
    check(x::telem::Series(std::uint8_t{2}), 1);
}
}
