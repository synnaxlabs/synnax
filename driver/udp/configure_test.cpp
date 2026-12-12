// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "client/cpp/udp/json.gen.h"
#include "client/cpp/udp/socket/types.gen.h"
#include "client/cpp/udp/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/net/types.gen.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/testutil/testutil.h"
#include "driver/task/task.h"
#include "driver/udp/udp.h"

namespace driver::udp {
namespace {
using bus::testutil::create_lines;

/// @brief UDPConfigure configures UDP tasks on a socket of a live Core.
class UDPConfigure : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        this->client
    );
    std::unique_ptr<task::Factory> factory = create_factory();
    synnax::rack::Key rack = 0;
    synnax::udp::socket::Socket socket;

    void SetUp() override {
        this->rack = ASSERT_NIL_P(this->client->racks.create("udp_configure")).key;
        this->socket = this->create_socket(std::nullopt);
    }

    /// @returns a socket bound to 127.0.0.1:5031 that sends to remote, which it
    /// creates.
    synnax::udp::socket::Socket
    create_socket(std::optional<x::net::Endpoint> remote, bool bind_port = true) {
        synnax::udp::socket::Socket s{
            .rack = this->rack,
            .name = "udp socket",
            .local = {.host = "127.0.0.1"},
            .remote = std::move(remote),
        };
        if (bind_port) s.local.port = 5031;
        EXPECT_NIL(this->client->udp.sockets.create(s));
        return s;
    }

    /// @returns the task of a commanded configure of a read task named name with
    /// entries, or nullptr when the configure fails.
    std::unique_ptr<task::Task> configure_task(
        const std::vector<synnax::bus::ReadEntry> &entries,
        const std::string &name = "udp read"
    ) {
        synnax::udp::ReadConfig cfg;
        cfg.device = this->socket.key;
        cfg.entries = entries;
        return bus::testutil::configure(
            *this->factory,
            this->ctx,
            this->cancel,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = name,
                .type = READ_TASK_TYPE,
                .config = cfg.to_json(),
            }
        );
    }

    /// @returns the task of a commanded configure of a read task named name with entry,
    /// or nullptr when the configure fails.
    std::unique_ptr<task::Task> configure_task(
        const synnax::bus::ReadEntry &entry,
        const std::string &name = "udp read"
    ) {
        return this->configure_task(std::vector{entry}, name);
    }

    /// @returns the status of a commanded configure of a read task with entry that
    /// fails.
    synnax::task::Status configure(const synnax::bus::ReadEntry &entry) {
        EXPECT_EQ(this->configure_task(entry), nullptr);
        const auto statuses = this->ctx->snapshot();
        EXPECT_FALSE(statuses.empty());
        return statuses.empty() ? synnax::task::Status{} : statuses.back();
    }

    /// @returns the task of a commanded configure of a write task with cfg, or nullptr
    /// when the configure fails.
    std::unique_ptr<task::Task> configure_write(const synnax::udp::WriteConfig &cfg) {
        return bus::testutil::configure(
            *this->factory,
            this->ctx,
            this->cancel,
            synnax::task::Task{
                .key = x::uuid::create(),
                .name = "udp write",
                .type = WRITE_TASK_TYPE,
                .config = cfg.to_json(),
            }
        );
    }

    /// @returns a virtual float64 channel that it creates.
    synnax::channel::Channel channel() {
        synnax::channel::Channel ch{
            .name = make_unique_channel_name("udp_value"),
            .data_type = x::telem::FLOAT64_T,
            .is_virtual = true,
        };
        EXPECT_NIL(this->client->channels.create(ch));
        return ch;
    }
};
}

/// @brief it should refuse a write task on a socket with no remote, and name the
/// socket.
TEST_F(UDPConfigure, RefusesWriteTaskOnSocketWithNoRemote) {
    synnax::udp::WriteConfig cfg;
    cfg.device = this->socket.key;
    cfg.targets = {
        {.icd = x::uuid::create(), .message = {.message = x::uuid::create()}}
    };
    ASSERT_EQ(this->configure_write(cfg), nullptr);
    const auto statuses = this->ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].message, "Failed to configure task");
    EXPECT_EQ(
        statuses[0].description,
        "The socket 'udp socket' has no remote to send to. Set a remote on the socket."
    );
}

/// @brief it should refuse a read task that polls on a socket with no remote, and name
/// the socket.
TEST_F(UDPConfigure, RefusesPolledReadTaskOnSocketWithNoRemote) {
    auto entry = create_lines(*this->client, this->channel().key);
    entry.poll = synnax::bus::Poll{.query = {'?'}, .rate = x::telem::Rate(1)};
    const auto status = this->configure(entry);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "The socket 'udp socket' has no remote to send to. Set a remote on the socket."
    );
}

/// @brief it should refuse a read task that sends a start request on a socket with no
/// remote, and name the socket.
TEST_F(UDPConfigure, RefusesStartRequestOnSocketWithNoRemote) {
    auto entry = create_lines(*this->client, this->channel().key);
    entry.start_request = {'S'};
    const auto status = this->configure(entry);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "The socket 'udp socket' has no remote to send to. Set a remote on the socket."
    );
}

/// @brief it should configure a read task on a socket with no remote when only a
/// disabled entry polls.
TEST_F(UDPConfigure, ConfiguresReadTaskWhosePolledEntryIsDisabled) {
    auto polled = create_lines(*this->client, this->channel().key);
    polled.disabled = true;
    polled.poll = synnax::bus::Poll{.query = {'?'}, .rate = x::telem::Rate(1)};
    EXPECT_NE(
        this->configure_task(
            std::vector{create_lines(*this->client, this->channel().key), polled}
        ),
        nullptr
    );
}

/// @brief it should refuse a second read task on a device and name the first, and
/// configure the second once the first is gone.
TEST_F(UDPConfigure, RefusesSecondReadTaskOnDevice) {
    const auto entry = create_lines(*this->client, this->channel().key);
    auto first = this->configure_task(entry, "oven");
    ASSERT_NE(first, nullptr);
    const auto status = this->configure(entry);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "A UDP device runs one read task at a time, and the task 'oven' reads from "
        "this device. Add these entries to that task."
    );
    first.reset();
    EXPECT_NE(this->configure_task(entry), nullptr);
}

/// @brief it should configure a read task of an ICD with no framing, since each
/// datagram holds one message.
TEST_F(UDPConfigure, ConfiguresReadTaskOfUnframedICD) {
    EXPECT_NE(
        this->configure_task(
            create_lines(*this->client, this->channel().key, std::nullopt)
        ),
        nullptr
    );
}

/// @brief it should configure a write task of an ICD with no framing, since each
/// datagram holds one message.
TEST_F(UDPConfigure, ConfiguresWriteTaskOfUnframedICD) {
    this->socket = this->create_socket(
        x::net::Endpoint{.host = "127.0.0.1", .port = 5032}
    );
    const auto v = bus::testutil::text_field("v");
    auto ic = bus::testutil::text_icd(v, {.framing = std::nullopt});
    ASSERT_NIL(this->client->icds.create(ic));
    synnax::udp::WriteConfig cfg;
    cfg.device = this->socket.key;
    cfg.targets = {bus::testutil::write_target(ic, v, this->channel().key)};
    EXPECT_NE(this->configure_write(cfg), nullptr);
}

/// @brief it should leave the status of the socket alone while its read task reads,
/// since an open socket says nothing about whether the remote answers.
TEST_F(UDPConfigure, LeavesDeviceStatusWhileReadTaskReads) {
    this->socket = this->create_socket(
        x::net::Endpoint{.host = "127.0.0.1", .port = 9},
        false
    );
    const auto tsk = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    tsk->stop(false);
    EXPECT_TRUE(this->ctx->device_snapshot().empty());
}
}
