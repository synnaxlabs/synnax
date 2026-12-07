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
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/tcp/json.gen.h"
#include "client/cpp/tcp/server/json.gen.h"
#include "client/cpp/tcp/server/types.gen.h"
#include "client/cpp/tcp/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/task/status_cache.h"
#include "driver/task/task.h"
#include "driver/tcp/tcp.h"
#include "driver/transport/connection.h"

namespace driver::tcp {
namespace {
/// @brief TCPConfigure configures TCP tasks on a TCP server of a live Core.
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
    synnax::tcp::server::Server server;

    void SetUp() override {
        const auto rack = ASSERT_NIL_P(this->client->racks.create("tcp_configure"));
        this->server = synnax::tcp::server::Server{
            .rack = rack.key,
            .name = "tcp server",
            .address = {.host = "127.0.0.1", .port = 1},
        };
        ASSERT_NIL(this->client->tcp.servers.create(this->server));
    }

    /// @returns the task of a commanded configure of a read task named name with entry,
    /// or nullptr when the configure fails.
    std::unique_ptr<task::Task> configure_task(
        const synnax::bus::ReadEntry &entry,
        const std::string &name = "tcp read"
    ) {
        synnax::tcp::ReadConfig cfg;
        cfg.device = this->server.key;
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
        cfg.device = this->server.key;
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

    /// @brief creates the TCP server again with the address of acceptor.
    void serve(const asio::ip::tcp::acceptor &acceptor) {
        this->server.key = x::uuid::UUID{};
        this->server.address.port = acceptor.local_endpoint().port();
        ASSERT_NIL(this->client->tcp.servers.create(this->server));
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

    /// @returns the last status that the tasks set on the TCP server.
    synnax::tcp::server::Status status() {
        EXPECT_TRUE(this->ctx->device_snapshot().empty());
        const auto statuses = this->ctx->resource_snapshot();
        EXPECT_FALSE(statuses.empty());
        if (statuses.empty()) return synnax::tcp::server::Status{};
        EXPECT_EQ(
            statuses.back().owner,
            synnax::tcp::server::resource_id(this->server.key)
        );
        auto status = synnax::tcp::server::Status::parse(
            x::json::Parser(statuses.back().to_json())
        );
        EXPECT_EQ(status.details.server, this->server.key);
        return status;
    }
};
}

/// @brief it should mark the TCP server connected while its read task reads, and not
/// connected once the task stops.
TEST_F(TCPConfigure, MarksServerConnectedWhileReadTaskReads) {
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
    tsk->stop(false);
    status = this->status();
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device not connected");
}

/// @brief it should mark the TCP server connected while its write task writes, and not
/// connected once the task stops.
TEST_F(TCPConfigure, MarksServerConnectedWhileWriteTaskWrites) {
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
    tsk->stop(false);
    status = this->status();
    EXPECT_FALSE(status.details.connected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_EQ(status.message, "Device not connected");
}

/// @brief it should warn that the TCP server cannot be reached, with the error, while
/// its read task cannot connect.
TEST_F(TCPConfigure, WarnsServerUnreachableWhileReadTaskCannotConnect) {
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

/// @brief it should refuse a second read task on a TCP server and name the first, and
/// configure the second once the first is gone.
TEST_F(TCPConfigure, RefusesSecondReadTaskOnServer) {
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

/// @brief it should fail to configure a task on a TCP server that the Core does not
/// hold.
TEST_F(TCPConfigure, FailsOnMissingServer) {
    this->server.key = x::uuid::create();
    const auto status = this->configure(this->lines(this->channel().key));
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_NE(status.description.find("TCP server"), std::string::npos)
        << status.description;
}

/// @brief it should read the name, rack, and address of a TCP server.
TEST_F(TCPConfigure, RetrievesServer) {
    const auto dev = ASSERT_NIL_P(retrieve(*this->client, this->server.key.to_string()));
    EXPECT_EQ(dev.key, this->server.key.to_string());
    EXPECT_EQ(dev.name, "tcp server");
    EXPECT_EQ(dev.rack, this->server.rack);
    EXPECT_EQ(dev.props.host, "127.0.0.1");
    EXPECT_EQ(dev.props.port, 1);
}

/// @brief it should fail to read a TCP server that the Core does not hold.
TEST_F(TCPConfigure, RetrieveFailsOnMissingServer) {
    ASSERT_OCCURRED_AS_P(
        retrieve(*this->client, x::uuid::create().to_string()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should fail to read a TCP server with a key that is not a UUID.
TEST_F(TCPConfigure, RetrieveFailsOnInvalidKey) {
    const auto [dev, err] = retrieve(*this->client, "oven");
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "the TCP server key 'oven' is not a valid UUID");
}

/// @brief it should write the status that a task reports on a TCP server to the Core,
/// with the name and rack of the server.
TEST_F(TCPConfigure, WritesServerStatusToCore) {
    const auto report = report_status(
        this->ctx,
        ASSERT_NIL_P(retrieve(*this->client, this->server.key.to_string()))
    );
    report(transport::Reach::REACHED, x::errors::NIL);
    const auto reported = this->ctx->resource_snapshot();
    ASSERT_EQ(reported.size(), 1);
    task::DeviceStatusCache cache(this->client, this->server.rack);
    cache.set(reported[0]);
    ASSERT_NIL(cache.flush());
    const auto stored = ASSERT_NIL_P(
        this->client->tcp.servers.retrieve(
            this->server.key,
            synnax::tcp::server::RetrieveOptions{.include_status = true}
        )
    );
    ASSERT_TRUE(stored.status.has_value());
    EXPECT_EQ(stored.status->name, "tcp server");
    EXPECT_EQ(stored.status->variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stored.status->message, "Device connected");
    EXPECT_EQ(stored.status->details.server, this->server.key);
    EXPECT_EQ(stored.status->details.rack, this->server.rack);
    EXPECT_TRUE(stored.status->details.connected);
}
}
