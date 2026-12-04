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

#include "asio/io_context.hpp"
#include "asio/ip/tcp.hpp"
#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/device/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/tcp/json.gen.h"
#include "client/cpp/tcp/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/task/task.h"
#include "driver/tcp/tcp.h"

namespace driver::tcp {
namespace {
/// @brief TCPConfigure configures TCP tasks on a device of a live Core.
class TCPConfigure : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        this->client
    );
    std::unique_ptr<task::Factory> factory = create_factory();
    synnax::device::Device dev;

    void SetUp() override {
        const auto rack = ASSERT_NIL_P(this->client->racks.create("tcp_configure"));
        synnax::tcp::Properties props;
        props.host = "127.0.0.1";
        props.port = 1;
        this->dev = synnax::device::Device{
            .key = make_unique_channel_name("tcp_device"),
            .rack = rack.key,
            .location = "127.0.0.1:1",
            .make = "tcp",
            .model = "tcp",
            .name = "tcp device",
        };
        this->dev.properties = props.to_json();
        ASSERT_NIL(this->client->devices.create(this->dev));
    }

    /// @returns the task of a commanded configure of a read task named name with entry,
    /// or nullptr when the configure fails.
    std::unique_ptr<task::Task> configure_task(
        const synnax::bus::ReadEntry &entry,
        const std::string &name = "tcp read"
    ) {
        synnax::tcp::ReadConfig cfg;
        cfg.device = this->dev.key;
        cfg.entries = {entry};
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

    /// @returns the task of a commanded configure of a write task with target, or
    /// nullptr when the configure fails.
    std::unique_ptr<task::Task>
    configure_write_task(const synnax::bus::WriteTarget &target) {
        synnax::tcp::WriteConfig cfg;
        cfg.device = this->dev.key;
        cfg.targets = {target};
        this->cancel.start();
        auto [tsk, handled] = this->factory->configure_task(
            this->ctx,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = "tcp write",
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

    /// @brief creates the device again with the address of server.
    void serve(const asio::ip::tcp::acceptor &server) {
        synnax::tcp::Properties props;
        props.host = "127.0.0.1";
        props.port = server.local_endpoint().port();
        this->dev.key = make_unique_channel_name("tcp_device");
        this->dev.properties = props.to_json();
        ASSERT_NIL(this->client->devices.create(this->dev));
    }

    /// @returns the status of a commanded configure of a read task with entry that
    /// fails.
    synnax::task::Status configure(const synnax::bus::ReadEntry &entry) {
        EXPECT_EQ(this->configure_task(entry), nullptr);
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
            .name = make_unique_channel_name("tcp_value"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        };
        EXPECT_NIL(this->client->channels.create(ch));
        return ch;
    }

    /// @returns the last status that the tasks set on the device.
    synnax::device::Status status() {
        const auto statuses = this->ctx->device_snapshot();
        EXPECT_FALSE(statuses.empty());
        if (statuses.empty()) return synnax::device::Status{};
        EXPECT_EQ(statuses.back().owner, synnax::device::resource_id(this->dev.key));
        return statuses.back();
    }
};
}

/// @brief it should mark the device connected while its read task reads, and not
/// connected once the task stops.
TEST_F(TCPConfigure, MarksDeviceConnectedWhileReadTaskReads) {
    asio::io_context io;
    asio::ip::tcp::acceptor server(
        io,
        asio::ip::tcp::endpoint(asio::ip::make_address("127.0.0.1"), 0)
    );
    this->serve(server);
    const auto tsk = this->configure_task(this->lines(this->channel().key));
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    auto status = this->status();
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Device connected");
    EXPECT_EQ(status.details.rack, this->dev.rack);
    tsk->stop(false);
    status = this->status();
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device not connected");
}

/// @brief it should mark the device connected while its write task writes, and not
/// connected once the task stops.
TEST_F(TCPConfigure, MarksDeviceConnectedWhileWriteTaskWrites) {
    asio::io_context io;
    asio::ip::tcp::acceptor server(
        io,
        asio::ip::tcp::endpoint(asio::ip::make_address("127.0.0.1"), 0)
    );
    this->serve(server);
    const auto tsk = this->configure_write_task(this->setpoints(this->channel().key));
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    auto status = this->status();
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Device connected");
    EXPECT_EQ(status.details.rack, this->dev.rack);
    tsk->stop(false);
    status = this->status();
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device not connected");
}

/// @brief it should warn that the device cannot be reached, with the error, while its
/// read task cannot connect.
TEST_F(TCPConfigure, WarnsDeviceUnreachableWhileReadTaskCannotConnect) {
    const auto tsk = this->configure_task(this->lines(this->channel().key));
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    const auto status = this->status();
    tsk->stop(false);
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to reach device");
    EXPECT_FALSE(status.description.empty());
}

/// @brief it should refuse a second read task on a device and name the first, and
/// configure the second once the first is gone.
TEST_F(TCPConfigure, RefusesSecondReadTaskOnDevice) {
    const auto entry = this->lines(this->channel().key);
    auto first = this->configure_task(entry, "oven");
    ASSERT_NE(first, nullptr);
    const auto status = this->configure(entry);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "A TCP device runs one read task at a time, and the task 'oven' reads from this "
        "device. Add these entries to that task."
    );
    first.reset();
    EXPECT_NE(this->configure_task(entry), nullptr);
}
}
