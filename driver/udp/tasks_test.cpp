// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <cstdint>
#include <map>
#include <memory>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

#include "asio/io_context.hpp"
#include "asio/ip/udp.hpp"
#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/udp/socket/json.gen.h"
#include "client/cpp/udp/socket/types.gen.h"
#include "client/cpp/udp/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/net/types.gen.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/sender.h"
#include "driver/bus/tasks.h"
#include "driver/bus/testutil/testutil.h"
#include "driver/common/common.h"
#include "driver/common/holders.h"
#include "driver/common/read_task.h"
#include "driver/common/write_task.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/task/task.h"
#include "driver/transport/errors.h"
#include "driver/udp/udp.h"

namespace driver::udp {
namespace {
using bus::testutil::channel;

/// @brief Peer is a UDP socket on the loopback interface that plays the device.
struct Peer {
    asio::io_context ctx;
    asio::ip::udp::socket socket{
        ctx,
        asio::ip::udp::endpoint(asio::ip::make_address("127.0.0.1"), 0)
    };

    [[nodiscard]] std::uint16_t port() const {
        return this->socket.local_endpoint().port();
    }

    void send(const std::string_view text, const std::uint16_t port) {
        this->socket.send_to(
            asio::buffer(text),
            asio::ip::udp::endpoint(asio::ip::make_address("127.0.0.1"), port)
        );
    }

    /// @brief returns the text of the next datagram.
    [[nodiscard]] std::string receive() {
        std::array<char, 64> got{};
        const auto n = this->socket.receive(asio::buffer(got));
        return {got.data(), n};
    }
};

/// @returns a loopback port that no socket holds now.
std::uint16_t free_port() {
    const Peer p;
    return p.port();
}

/// @brief UDPTasks runs UDP tasks against a peer that plays the device.
class UDPTasks : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        nullptr
    );
    Peer peer;
    std::uint16_t port = free_port();
    std::shared_ptr<Devices> devices = std::make_shared<Devices>(open);
    common::ReadClaims claims{"UDP"};
    std::shared_ptr<pipeline::testutil::WriterFactory>
        writes = std::make_shared<pipeline::testutil::WriterFactory>();
    std::unique_ptr<common::ReadTask> reader;
    std::unique_ptr<common::WriteTask> writer;

    void TearDown() override {
        if (this->reader != nullptr) this->reader->stop("", false);
        if (this->writer != nullptr) this->writer->stop("", false);
    }

    /// @returns the bus::Acquire of a device bound to port that sends to the peer.
    [[nodiscard]] bus::Acquire acquire() const {
        Device dev{.key = "device", .name = "device"};
        dev.props.local_address = "127.0.0.1";
        dev.props.local_port = this->port;
        dev.props.remote = x::net::Endpoint{
            .host = "127.0.0.1",
            .port = this->peer.port()
        };
        return [devices = this->devices, dev] { return devices->acquire(dev); };
    }

    /// @brief creates a read task of lines whose field v writes to float64 channel 2,
    /// and skips its invalid values when invalid_skipped is true.
    void create_read(const bool invalid_skipped = false) {
        bus::testutil::Lines lines;
        lines.entry.messages[0].bindings[0].invalid_skipped = invalid_skipped;
        this->reader = bus::testutil::read_task(
            this->ctx,
            "udp read",
            this->acquire(),
            this->claims,
            "device",
            lines.entry,
            lines.ic,
            false,
            this->writes
        );
    }

    /// @returns the last status whose message is message, or an empty status.
    [[nodiscard]] synnax::task::Status status(const std::string &message) const {
        const auto statuses = this->ctx->snapshot();
        const auto it = std::ranges::find_if(statuses, [&](const auto &st) {
            return st.message == message;
        });
        return it == statuses.end() ? synnax::task::Status{} : *it;
    }
};
}

/// @brief it should read each message that the peer sends into a frame.
TEST_F(UDPTasks, ReadsMessageOfEachDatagram) {
    this->create_read();
    ASSERT_TRUE(this->reader->start("start", this->cancel));
    this->peer.send("T,12.5\n", this->port);
    this->peer.send("T,7\n", this->port);
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 2);
    ASSERT_EQ(this->writes->writes->at(0).at<double>(2, 0), 12.5);
    ASSERT_EQ(this->writes->writes->at(1).at<double>(2, 0), 7);
}

/// @brief it should note a field that skips its invalid values and had no valid one
/// yet, with no warning.
TEST_F(UDPTasks, NotesSkippedFieldWithNoValidValueYet) {
    this->create_read(true);
    ASSERT_TRUE(this->reader->start("start", this->cancel));
    this->peer.send("T,off\n", this->port);
    ASSERT_EVENTUALLY_EQ(
        this->ctx->last_status().description,
        "Waiting for the first valid value of v."
    );
    ASSERT_EQ(this->ctx->last_status().variant, synnax::status::VARIANT_SUCCESS);
}

/// @brief it should note a field with no valid value in this run, though it had one in
/// the run before.
TEST_F(UDPTasks, NotesSkippedFieldAgainAfterRestart) {
    this->create_read(true);
    ASSERT_TRUE(this->reader->start("start", this->cancel));
    this->peer.send("T,1\n", this->port);
    ASSERT_EVENTUALLY_EQ(this->writes->writes->size(), 1);
    ASSERT_TRUE(this->reader->stop("stop", true));
    ASSERT_TRUE(this->reader->start("start again", this->cancel));
    this->peer.send("T,off\n", this->port);
    ASSERT_EVENTUALLY_EQ(
        this->ctx->last_status().description,
        "Waiting for the first valid value of v."
    );
}

/// @brief it should send the message of a command to the remote.
TEST_F(UDPTasks, SendsCommandedMessage) {
    this->writer = bus::testutil::setpoint_task(
        this->ctx,
        "udp write",
        this->acquire(),
        false
    );
    ASSERT_TRUE(this->writer->start("start", this->cancel));
    ASSERT_EQ(this->peer.receive(), "4.5\n");
}

/// @brief it should keep the socket open for a read task on the device when a write
/// refuses a message too large for a datagram.
TEST_F(UDPTasks, ReadKeepsDatagramsAfterTooLargeWrite) {
    this->create_read();
    ASSERT_TRUE(this->reader->start("start", this->cancel));
    synnax::icd::StringJSONField blob;
    blob.key = x::uuid::create();
    blob.name = "blob";
    blob.pointer = "/blob";
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "dump";
    m.payload = synnax::icd::JSONPayload{.fields = {blob}};
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.name = "logger";
    ic.messages = {m};
    synnax::icd::ChannelWriteBinding b;
    b.field = blob.key;
    b.channel = 3;
    auto sender = ASSERT_NIL_P(
        bus::Sender::create(
            {{.icd = ic.key, .message = {.message = m.key, .bindings = {b}}}},
            {ic},
            {{3, channel(3, x::telem::STRING_T)}},
            {},
            true
        )
    );
    std::vector<x::telem::Frame> commands;
    commands.emplace_back(3, x::telem::Series(std::vector{std::string(70000, 'x')}));
    this->writer = bus::testutil::write_task(
        this->ctx,
        "udp write",
        this->acquire(),
        std::move(sender),
        channel(3, x::telem::STRING_T),
        std::move(commands)
    );
    ASSERT_TRUE(this->writer->start("start", this->cancel));
    const std::string failed = "Failed to write commands";
    ASSERT_EVENTUALLY_EQ(this->status(failed).message, failed);
    const auto description = this->status(failed).description;
    EXPECT_TRUE(description.ends_with("bytes exceed the 65507 bytes of a datagram"))
        << description;
    const auto conn = ASSERT_NIL_P(this->acquire()());
    {
        auto guard = conn->lock();
        ASSERT_NIL_P(guard.transport());
        ASSERT_EQ(guard.opens(), 1);
    }
    this->peer.send("T,7\n", this->port);
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    ASSERT_EQ(this->writes->writes->at(0).at<double>(2, 0), 7);
}

/// @brief it should fail to acquire a device whose local port another device holds.
TEST(Devices, FailsOnDeviceWhosePortIsHeld) {
    Devices devices(open);
    Device first{.key = "first", .name = "first"};
    first.props.local_address = "127.0.0.1";
    first.props.local_port = free_port();
    const auto held = ASSERT_NIL_P(devices.acquire(first));
    Device second{.key = "second", .name = "second"};
    second.props = first.props;
    const auto [conn, err] = devices.acquire(second);
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    ASSERT_TRUE(err.data().starts_with(
        "failed to bind UDP port 127.0.0.1:" + std::to_string(first.props.local_port) +
        ": "
    )) << err.data();
}

/// @brief it should acquire a device whose remote host does not resolve, and report the
/// failed resolve on its turn.
TEST(Devices, AcquiresDeviceWhoseRemoteDoesNotResolve) {
    Devices devices(open);
    Device dev{.key = "unresolved", .name = "unresolved"};
    dev.props.local_address = "127.0.0.1";
    dev.props.local_port = free_port();
    dev.props.remote = x::net::Endpoint{.host = "nonexistent.invalid", .port = 9000};
    const auto conn = ASSERT_NIL_P(devices.acquire(dev));
    auto guard = conn->lock();
    const auto [socket, err] = guard.transport();
    EXPECT_EQ(socket, nullptr);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_TRUE(err.data().starts_with("failed to resolve nonexistent.invalid: "))
        << err.data();
}

namespace {
/// @returns the reply to a connection test of a socket that binds local, through
/// factory.
synnax::task::Status test_socket(
    task::Factory &factory,
    const x::net::BindAddress &local,
    const std::optional<x::net::Endpoint> &remote = std::nullopt
) {
    const synnax::udp::socket::Socket socket{
        .rack = 1,
        .name = "gyro",
        .local = local,
        .remote = remote,
    };
    return bus::testutil::test_connection(factory, SCAN_TASK_TYPE, socket.to_json());
}
}

/// @brief it should pass a connection test of a socket whose local port is free, and
/// release the port again.
TEST(UDPFactory, TestsSocket) {
    const auto factory = create_factory();
    const auto port = free_port();
    for (int i = 0; i < 2; i++)
        bus::testutil::expect_passed(
            test_socket(*factory, {.host = "127.0.0.1", .port = port})
        );
}

/// @brief it should fail a connection test of a socket whose local port another program
/// holds, and of one whose remote does not resolve.
TEST(UDPFactory, TestDescribesFailure) {
    const auto factory = create_factory();
    const Peer holder;
    bus::testutil::expect_failed(
        test_socket(*factory, {.host = "127.0.0.1", .port = holder.port()}),
        "failed to bind UDP port 127.0.0.1:" + std::to_string(holder.port()) + ": "
    );
    bus::testutil::expect_failed(
        test_socket(
            *factory,
            {.host = "127.0.0.1", .port = free_port()},
            x::net::Endpoint{.host = "nonexistent.invalid", .port = 9000}
        ),
        "failed to resolve nonexistent.invalid: "
    );
}

/// @brief it should fail to configure a task with no device and no entry or target, and
/// name each.
TEST(UDPFactory, NamesMissingFields) {
    bus::testutil::expect_missing_fields(
        *create_factory(),
        READ_TASK_TYPE,
        WRITE_TASK_TYPE
    );
}
}
