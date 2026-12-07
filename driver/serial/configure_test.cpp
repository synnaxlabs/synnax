// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <utility>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/serial/json.gen.h"
#include "client/cpp/serial/port/json.gen.h"
#include "client/cpp/serial/port/types.gen.h"
#include "client/cpp/serial/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/serial/serial.h"
#include "driver/task/status_cache.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"

namespace driver::serial {
namespace {
/// @brief SerialConfigure configures serial tasks on a serial port of a live Core.
class SerialConfigure : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        this->client
    );
    std::unique_ptr<task::Factory> factory = create_factory();
    synnax::serial::port::Port port;

    void SetUp() override {
        const auto rack = ASSERT_NIL_P(this->client->racks.create("serial_configure"));
        this->port = synnax::serial::port::Port{
            .rack = rack.key,
            .name = "serial port",
            .path = "/dev/synnax-missing-port",
        };
        ASSERT_NIL(this->client->serial.ports.create(this->port));
    }

    /// @returns the task of a commanded configure of a read task named name with
    /// entries, or nullptr when the configure fails.
    std::unique_ptr<task::Task> configure_task(
        const std::vector<synnax::bus::ReadEntry> &entries,
        const std::string &name = "serial read"
    ) {
        synnax::serial::ReadConfig cfg;
        cfg.device = this->port.key;
        cfg.entries = entries;
        this->cancel.start();
        auto [tsk, handled] = this->factory->configure_task(
            this->ctx,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = name,
                .type = READ_TASK_TYPE,
                .config = cfg.to_json(),
            },
            "start-cmd",
            this->cancel
        );
        this->cancel.stop();
        EXPECT_TRUE(handled);
        return std::move(tsk);
    }

    /// @returns the status of a commanded configure of a read task with entries that
    /// fails.
    synnax::task::Status configure(const std::vector<synnax::bus::ReadEntry> &entries) {
        EXPECT_EQ(this->configure_task(entries), nullptr);
        const auto statuses = this->ctx->snapshot();
        EXPECT_FALSE(statuses.empty());
        return statuses.empty() ? synnax::task::Status{} : statuses.back();
    }

    /// @returns an entry that reads lines of one text field into the channel with key,
    /// on an ICD that it creates.
    synnax::bus::ReadEntry lines(const synnax::channel::Key key) {
        synnax::icd::DelimitedTextField v;
        v.key = x::uuid::create();
        v.name = "v";
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "reading";
        m.payload = synnax::icd::TextPayload{.fields = {v}};
        synnax::icd::ICD ic;
        ic.key = x::uuid::create();
        ic.name = "sensor";
        ic.framing = synnax::icd::DelimitedFraming{};
        ic.messages = {m};
        EXPECT_NIL(this->client->icds.create(ic));
        return {
            .icd = ic.key,
            .messages = {{
                .message = m.key,
                .bindings = {{.field = v.key, .channel = key}},
            }},
        };
    }

    /// @returns the task of a commanded configure of a write task with targets, or
    /// nullptr when the configure fails.
    std::unique_ptr<task::Task>
    configure_write_task(const std::vector<synnax::bus::WriteTarget> &targets) {
        synnax::serial::WriteConfig cfg;
        cfg.device = this->port.key;
        cfg.targets = targets;
        this->cancel.start();
        auto [tsk, handled] = this->factory->configure_task(
            this->ctx,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = "serial write",
                .type = WRITE_TASK_TYPE,
                .config = cfg.to_json(),
            },
            "start-cmd",
            this->cancel
        );
        this->cancel.stop();
        EXPECT_TRUE(handled);
        return std::move(tsk);
    }

    /// @returns the description of the status of a commanded configure of a write task
    /// with targets that fails.
    std::string
    configure_write_error(const std::vector<synnax::bus::WriteTarget> &targets) {
        EXPECT_EQ(this->configure_write_task(targets), nullptr);
        const auto statuses = this->ctx->snapshot();
        EXPECT_FALSE(statuses.empty());
        if (statuses.empty()) return "";
        EXPECT_EQ(statuses.back().message, "Failed to configure task");
        return statuses.back().description;
    }

    /// @returns a target that sends lines such as "SET,12.5" of the channel with key,
    /// on an ICD that it creates.
    synnax::bus::WriteTarget setpoints(const synnax::channel::Key key) {
        synnax::icd::DelimitedTextField v;
        v.key = x::uuid::create();
        v.name = "setpoint";
        v.position = 1;
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "setpoint";
        m.payload = synnax::icd::TextPayload{.prefix = "SET", .fields = {v}};
        synnax::icd::ICD ic;
        ic.key = x::uuid::create();
        ic.name = "controller";
        ic.framing = synnax::icd::DelimitedFraming{};
        ic.messages = {m};
        EXPECT_NIL(this->client->icds.create(ic));
        synnax::icd::ChannelWriteBinding b;
        b.field = v.key;
        b.channel = key;
        return {.icd = ic.key, .message = {.message = m.key, .bindings = {b}}};
    }

    /// @returns a virtual float64 channel that it creates.
    synnax::channel::Channel channel() {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name("serial_value"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        };
        EXPECT_NIL(this->client->channels.create(ch));
        return ch;
    }
};
}

/// @brief it should fail to configure an entry whose ICD does not exist, and name it.
TEST_F(SerialConfigure, NamesMissingICD) {
    const synnax::bus::ReadEntry entry{
        .icd = x::uuid::create(),
        .messages = {{.message = x::uuid::create()}},
    };
    const auto status = this->configure({entry});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(status.description, "ICD " + entry.icd.to_string() + " does not exist");
}

/// @brief it should fail to configure a binding to a channel that does not exist, and
/// name the channel.
TEST_F(SerialConfigure, NamesChannelOfBadBinding) {
    const auto missing = this->channel().key + 1000000;
    const auto status = this->configure({this->lines(missing)});
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "message reading: channel " + std::to_string(missing) + " does not exist"
    );
}

/// @brief it should refuse a second read task on a device and name the first, and
/// configure the second once the first is gone.
TEST_F(SerialConfigure, RefusesSecondReadTaskOnDevice) {
    const auto entry = this->lines(this->channel().key);
    auto first = this->configure_task({entry}, "oven");
    ASSERT_NE(first, nullptr);
    const auto status = this->configure({entry});
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "A serial device runs one read task at a time, and the task 'oven' reads from "
        "this device. Add these entries to that task."
    );
    first.reset();
    EXPECT_NE(this->configure_task({entry}), nullptr);
}

/// @brief it should refuse a task whose entries are all disabled.
TEST_F(SerialConfigure, RefusesTaskWithNoEnabledEntry) {
    auto entry = this->lines(this->channel().key);
    entry.disabled = true;
    const auto status = this->configure({entry});
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(status.description, "entries: at least one entry must be enabled");
}

/// @brief it should configure a task whose disabled entry names an ICD and a channel
/// that do not exist.
TEST_F(SerialConfigure, SkipsDisabledEntry) {
    const synnax::bus::ReadEntry off{
        .disabled = true,
        .icd = x::uuid::create(),
        .messages = {{
            .message = x::uuid::create(),
            .bindings = {{.field = x::uuid::create(), .channel = 4000000}},
        }},
    };
    EXPECT_NE(this->configure_task({off, this->lines(this->channel().key)}), nullptr);
}

/// @brief it should configure a write task that sends a channel to the device.
TEST_F(SerialConfigure, ConfiguresWriteTask) {
    EXPECT_NE(
        this->configure_write_task({this->setpoints(this->channel().key)}),
        nullptr
    );
}

/// @brief it should fail to configure a write target whose ICD does not exist, and
/// name the ICD.
TEST_F(SerialConfigure, NamesMissingICDOfWriteTarget) {
    auto target = this->setpoints(this->channel().key);
    target.icd = x::uuid::create();
    EXPECT_EQ(
        this->configure_write_error({target}),
        "ICD " + target.icd.to_string() + " does not exist"
    );
}

/// @brief it should fail to configure a write target that binds no channel to a field,
/// and name its message.
TEST_F(SerialConfigure, NamesMessageThatBindsChannelZero) {
    EXPECT_EQ(
        this->configure_write_error({this->setpoints(0)}),
        "message setpoint: channel 0 does not exist"
    );
}

/// @brief it should refuse a write task whose targets are all disabled.
TEST_F(SerialConfigure, RefusesWriteTaskWithNoEnabledTarget) {
    auto target = this->setpoints(this->channel().key);
    target.disabled = true;
    EXPECT_EQ(
        this->configure_write_error({target}),
        "targets: at least one target must be enabled"
    );
}

/// @brief it should configure a write task whose disabled target names an ICD and a
/// channel that do not exist.
TEST_F(SerialConfigure, SkipsDisabledWriteTarget) {
    synnax::icd::ChannelWriteBinding b;
    b.field = x::uuid::create();
    b.channel = 4000000;
    const synnax::bus::WriteTarget off{
        .disabled = true,
        .icd = x::uuid::create(),
        .message = {.message = x::uuid::create(), .bindings = {b}},
    };
    EXPECT_NE(
        this->configure_write_task({off, this->setpoints(this->channel().key)}),
        nullptr
    );
}

/// @brief it should fail to configure a task on a serial port that the Core does not
/// hold.
TEST_F(SerialConfigure, FailsOnMissingPort) {
    this->port.key = x::uuid::create();
    const auto status = this->configure({this->lines(this->channel().key)});
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_NE(status.description.find("serial port"), std::string::npos)
        << status.description;
}

/// @brief it should read the name, rack, path, and line settings of a serial port.
TEST_F(SerialConfigure, RetrievesPort) {
    const auto dev = ASSERT_NIL_P(retrieve(*this->client, this->port.key.to_string()));
    EXPECT_EQ(dev.key, this->port.key.to_string());
    EXPECT_EQ(dev.name, "serial port");
    EXPECT_EQ(dev.rack, this->port.rack);
    EXPECT_EQ(dev.props.path, "/dev/synnax-missing-port");
    EXPECT_EQ(dev.props.line.baud_rate, this->port.line.baud_rate);
}

/// @brief it should fail to read a serial port that the Core does not hold.
TEST_F(SerialConfigure, RetrieveFailsOnMissingPort) {
    ASSERT_OCCURRED_AS_P(
        retrieve(*this->client, x::uuid::create().to_string()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should fail to read a serial port with a key that is not a UUID.
TEST_F(SerialConfigure, RetrieveFailsOnInvalidKey) {
    const auto [dev, err] = retrieve(*this->client, "oven");
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "the serial port key 'oven' is not a valid UUID");
}

/// @brief it should write the status that a task reports on a serial port to the Core,
/// with the name and rack of the port.
TEST_F(SerialConfigure, WritesPortStatusToCore) {
    const auto report = report_status(
        this->ctx,
        ASSERT_NIL_P(retrieve(*this->client, this->port.key.to_string()))
    );
    report(transport::Reach::REACHED, x::errors::NIL);
    const auto reported = this->ctx->resource_snapshot();
    ASSERT_EQ(reported.size(), 1);
    task::DeviceStatusCache cache(this->client, this->port.rack);
    cache.set(reported[0]);
    ASSERT_NIL(cache.flush());
    const auto stored = ASSERT_NIL_P(this->client->serial.ports.retrieve(
        this->port.key,
        synnax::serial::port::RetrieveOptions{.include_status = true}
    ));
    ASSERT_TRUE(stored.status.has_value());
    EXPECT_EQ(stored.status->name, "serial port");
    EXPECT_EQ(stored.status->variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stored.status->message, "Device connected");
    EXPECT_EQ(stored.status->details.port, this->port.key);
    EXPECT_EQ(stored.status->details.rack, this->port.rack);
    EXPECT_TRUE(stored.status->details.connected);
}
}
