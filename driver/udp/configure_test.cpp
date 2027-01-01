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

#include "driver/bus/testutil/configure.h"
#include "driver/bus/testutil/testutil.h"
#include "driver/task/task.h"
#include "driver/udp/udp.h"

namespace driver::udp {
namespace {
using bus::testutil::create_lines;

/// @brief UDPConfigure configures UDP tasks on a socket of a live Core.
class UDPConfigure
    : public bus::testutil::
          ConfigureFixture<synnax::udp::ReadConfig, synnax::udp::WriteConfig> {
protected:
    synnax::rack::Key rack = 0;
    synnax::udp::socket::Socket socket;

    UDPConfigure():
        ConfigureFixture("udp", READ_TASK_TYPE, WRITE_TASK_TYPE, create_factory()) {}

    void SetUp() override {
        this->rack = ASSERT_NIL_P(this->client->racks.create("udp_configure")).key;
        this->socket = this->create_socket(std::nullopt);
    }

    [[nodiscard]] x::uuid::UUID device() const override { return this->socket.key; }

    /// @returns a socket bound to 127.0.0.1:5031 that sends to remote, which it
    /// creates.
    synnax::udp::socket::Socket
    create_socket(std::optional<x::net::Endpoint> remote, bool bind_port = true) {
        synnax::udp::socket::Socket s{
            .rack = this->rack,
            .name = make_unique_name("udp socket"),
            .local = {.host = "127.0.0.1"},
            .remote = std::move(remote),
        };
        if (bind_port) s.local.port = 5031;
        EXPECT_NIL(this->client->udp.sockets.create(s));
        return s;
    }
};
}

/// @brief it should refuse a write task on a socket with no remote, and name the
/// socket.
TEST_F(UDPConfigure, RefusesWriteTaskOnSocketWithNoRemote) {
    ASSERT_EQ(
        this->configure_write_task(
            {.icd = x::uuid::create(), .message = {.message = x::uuid::create()}}
        ),
        nullptr
    );
    const auto statuses = this->ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].message, "Failed to configure task");
    EXPECT_EQ(
        statuses[0].description,
        "The socket '" + this->socket.name +
            "' has no remote to send to. Set a remote on the socket."
    );
}

/// @brief it should refuse a read task that polls on a socket with no remote, and name
/// the socket.
TEST_F(UDPConfigure, RefusesPolledReadTaskOnSocketWithNoRemote) {
    auto entry = create_lines(*this->client, this->channel().key);
    entry.requests = {{.message = {.message = x::uuid::create()}}};
    const auto status = this->configure(entry);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "The socket '" + this->socket.name +
            "' has no remote to send to. Set a remote on the socket."
    );
}

/// @brief it should refuse a read task that sends a start request on a socket with no
/// remote, and name the socket.
TEST_F(UDPConfigure, RefusesStartRequestOnSocketWithNoRemote) {
    auto entry = create_lines(*this->client, this->channel().key);
    entry.start_request = synnax::icd::WriteMessage{.message = x::uuid::create()};
    const auto status = this->configure(entry);
    EXPECT_EQ(status.message, "Failed to configure task");
    EXPECT_EQ(
        status.description,
        "The socket '" + this->socket.name +
            "' has no remote to send to. Set a remote on the socket."
    );
}

/// @brief it should configure a read task on a socket with no remote when only a
/// disabled entry polls.
TEST_F(UDPConfigure, ConfiguresReadTaskWhosePolledEntryIsDisabled) {
    auto polled = create_lines(*this->client, this->channel().key);
    polled.disabled = true;
    polled.requests = {{.message = {.message = x::uuid::create()}}};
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

/// @brief it should pass a connection test of a socket whose local port its own task
/// holds, and fail one of another socket on that port.
TEST_F(UDPConfigure, TestsSocketThatTaskHasOpen) {
    const auto tsk = this->configure_task(
        create_lines(*this->client, this->channel().key)
    );
    ASSERT_NE(tsk, nullptr);
    synnax::task::Command start{.type = "start", .key = "start"};
    tsk->exec(start, this->cancel);
    const auto test = [this](const synnax::udp::socket::Socket &socket) {
        return bus::testutil::test_connection(
            *this->factory,
            SCAN_TASK_TYPE,
            socket.to_json()
        );
    };
    bus::testutil::expect_passed(test(this->socket));
    auto other = this->socket;
    other.key = x::uuid::create();
    bus::testutil::expect_failed(
        test(other),
        "failed to bind UDP port 127.0.0.1:5031: "
    );
    tsk->stop(false);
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
    ic.name += " " + ic.key.to_string();
    ASSERT_NIL(this->client->icds.create(ic));
    EXPECT_NE(
        this->configure_write_task(
            bus::testutil::write_target(ic, v, this->channel().key)
        ),
        nullptr
    );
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
