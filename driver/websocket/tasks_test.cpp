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
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/rack/types.gen.h"
#include "client/cpp/status/status.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/tls/types.gen.h"
#include "client/cpp/websocket/server/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/factory.h"
#include "driver/bus/holders.h"
#include "driver/bus/receiver.h"
#include "driver/bus/sender.h"
#include "driver/bus/tasks.h"
#include "driver/bus/testutil/testutil.h"
#include "driver/common/common.h"
#include "driver/common/read_task.h"
#include "driver/common/write_task.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/secret/secret.h"
#include "driver/task/task.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"
#include "driver/websocket/testutil/testutil.h"
#include "driver/websocket/websocket.h"

namespace driver::websocket {
namespace {
using bus::testutil::channel;
using httplib::ws::ReadResult;
using Received = std::vector<std::pair<ReadResult, std::string>>;

/// @brief the key of the WebSocket server in the task specs.
const synnax::websocket::server::Key SERVER_KEY = x::uuid::create();

/// @brief the rack of the Driver in the task specs.
constexpr synnax::rack::Key RACK = 1;

/// @returns a reader that no read reaches the Core through.
secret::Reader offline_reader() {
    return secret::Reader(nullptr, secret::Config{});
}

/// @returns an ICD of text messages with no framing, whose field v at position 1
/// follows the prefix T.
synnax::icd::ICD text_icd(const synnax::icd::DelimitedTextField &v) {
    return bus::testutil::text_icd(v, {.prefix = "T", .framing = std::nullopt});
}

/// @returns an ICD of one binary message with no framing, whose first byte is v.
synnax::icd::ICD binary_icd(synnax::icd::UnsignedBinaryField &v) {
    v.key = x::uuid::create();
    v.name = "v";
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "frame";
    m.payload = synnax::icd::BinaryPayload{.fields = {v}};
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.name = "sensor";
    ic.messages = {m};
    return ic;
}

/// @brief Feed is a WebSocket server that plays the device on its route /feed. It
/// keeps each message that it reads, with its kind.
class Feed {
    std::mutex mu;
    httplib::ws::WebSocket *peer = nullptr;
    Received received;

public:
    std::atomic<int> connections = 0;
    std::atomic<int> closed = 0;
    testutil::Server server;

    Feed() {
        this->server.http().WebSocket(
            "/feed",
            [this](const httplib::Request &, httplib::ws::WebSocket &ws) {
                this->connections++;
                {
                    std::lock_guard lock(this->mu);
                    this->peer = &ws;
                }
                std::string msg;
                while (true) {
                    const auto kind = ws.read(msg);
                    if (kind == ReadResult::Fail) break;
                    std::lock_guard lock(this->mu);
                    this->received.emplace_back(kind, msg);
                }
                {
                    std::lock_guard lock(this->mu);
                    this->peer = nullptr;
                }
                this->closed++;
            }
        );
    }

    /// @brief sends text to the open connection.
    /// @returns false when no connection is open.
    bool send(const std::string &text) {
        std::lock_guard lock(this->mu);
        return this->peer != nullptr && this->peer->send(text);
    }

    /// @brief closes the open connection.
    /// @returns false when no connection is open.
    bool close() {
        std::lock_guard lock(this->mu);
        if (this->peer == nullptr) return false;
        this->peer->close();
        return true;
    }

    /// @returns each message that the device read.
    Received messages() {
        std::lock_guard lock(this->mu);
        return this->received;
    }
};

/// @brief WebSocketTasks runs WebSocket tasks against a server that plays the device.
class WebSocketTasks : public ::testing::Test {
protected:
    x::breaker::Breaker cancel;
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        nullptr
    );
    Feed dev;
    std::shared_ptr<Devices> devices = std::make_shared<Devices>(open);
    bus::ReadClaims claims{"WebSocket"};
    std::shared_ptr<pipeline::testutil::WriterFactory>
        writes = std::make_shared<pipeline::testutil::WriterFactory>();
    std::unique_ptr<common::ReadTask> reader;
    std::unique_ptr<common::WriteTask> writer;
    std::size_t max_message_size = std::size_t{1} << 20;

    void SetUp() override { this->dev.server.start(); }

    void TearDown() override {
        if (this->reader != nullptr) this->reader->stop("", false);
        if (this->writer != nullptr) this->writer->stop("", false);
    }

    /// @returns the WebSocket server that dev plays.
    [[nodiscard]] websocket::Device device() const {
        const auto url = this->dev.server.url("/feed");
        return websocket::Device{
            .key = SERVER_KEY.to_string(),
            .name = "server",
            .props =
                Config{
                    .url = url,
                    .address = url,
                    .max_message_size = this->max_message_size,
                    .connect_timeout = CONNECT_TIMEOUT,
                    .ping_interval = PING_INTERVAL,
                    .pong_timeout = PONG_TIMEOUT,
                },
            .rack = RACK,
        };
    }

    /// @returns the bus::Acquire of the device.
    [[nodiscard]] bus::Acquire acquire() const {
        return [devices = this->devices, d = this->device()] {
            return devices->acquire(d);
        };
    }

    /// @brief creates a read task of entry on ic, whose field writes to float64
    /// channel 2.
    void create_read(const synnax::bus::ReadEntry &entry, const synnax::icd::ICD &ic) {
        const std::map<synnax::channel::Key, synnax::channel::Channel> channels{
            {1, channel(1, x::telem::TIMESTAMP_T, 1)},
            {2, channel(2, x::telem::FLOAT64_T, 1)},
        };
        auto receiver = ASSERT_NIL_P(
            bus::Receiver::create({entry}, {ic}, channels, {}, true)
        );
        synnax::task::Task t;
        t.key = x::uuid::create();
        t.name = "websocket read";
        this->reader = std::make_unique<common::ReadTask>(
            t,
            this->ctx,
            common::unlimited_retry_config(t.name),
            std::make_unique<bus::Source>(
                this->acquire(),
                ASSERT_NIL_P(this->claims.claim(this->device().key, t)),
                std::move(receiver),
                std::vector{channels.at(2)},
                true
            ),
            this->writes
        );
    }

    /// @brief creates a read task of text lines such as "T,12.5" that sends
    /// start_request each time it connects.
    void create_text_read(const std::string &start_request = "") {
        const auto v = bus::testutil::text_field("v", 1);
        const auto ic = text_icd(v);
        auto entry = bus::testutil::read_entry(ic, v, 2);
        entry.start_request.assign(start_request.begin(), start_request.end());
        this->create_read(entry, ic);
    }

    /// @returns the last status of the task.
    [[nodiscard]] synnax::task::Status last_status() const {
        const auto statuses = this->ctx->snapshot();
        return statuses.empty() ? synnax::task::Status{} : statuses.back();
    }
};
}

/// @brief it should read a message from the server into a frame.
TEST_F(WebSocketTasks, ReadsMessage) {
    this->create_text_read();
    ASSERT_TRUE(this->reader->start("start", this->cancel));
    ASSERT_EVENTUALLY_TRUE(this->dev.send("T,12.5"));
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    ASSERT_EQ(this->writes->writes->at(0).at<double>(2, 0), 12.5);
}

/// @brief it should send the start request of a text entry as a text frame when it
/// connects, and again after the server drops the connection.
TEST_F(WebSocketTasks, SendsStartRequestAgainAfterReconnect) {
    const std::string sub = R"({"op":"subscribe","topic":"temps"})";
    this->create_text_read(sub);
    ASSERT_TRUE(this->reader->start("start", this->cancel));
    ASSERT_EVENTUALLY_EQ(this->dev.messages().size(), 1);
    ASSERT_EQ(this->dev.messages()[0], std::pair(ReadResult::Text, sub));
    ASSERT_TRUE(this->dev.close());
    // The task waits out the backoff of its retry before it connects again.
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        this->dev.messages().size(),
        2,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(this->dev.messages()[1], std::pair(ReadResult::Text, sub));
    EXPECT_EQ(this->dev.connections.load(), 2);
    ASSERT_EVENTUALLY_TRUE(this->dev.send("T,7"));
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    EXPECT_EQ(this->writes->writes->at(0).at<double>(2, 0), 7);
}

/// @brief it should send the start request of a binary entry as a binary frame.
TEST_F(WebSocketTasks, SendsStartRequestOfBinaryEntryAsBinary) {
    synnax::icd::UnsignedBinaryField v;
    const auto ic = binary_icd(v);
    synnax::bus::ReadEntry entry{
        .icd = ic.key,
        .messages = {{
            .message = ic.messages[0].key,
            .bindings = {{.field = v.key, .channel = 2}},
        }},
    };
    entry.start_request = {0x01, 0x02};
    this->create_read(entry, ic);
    ASSERT_TRUE(this->reader->start("start", this->cancel));
    ASSERT_EVENTUALLY_EQ(this->dev.messages().size(), 1);
    EXPECT_EQ(
        this->dev.messages()[0],
        std::pair(ReadResult::Binary, std::string("\x01\x02"))
    );
}

/// @brief it should warn about a message larger than the maximum of the device, and
/// read the messages after it.
TEST_F(WebSocketTasks, WarnsAboutDroppedMessage) {
    this->max_message_size = 16;
    this->create_text_read();
    ASSERT_TRUE(this->reader->start("start", this->cancel));
    ASSERT_EVENTUALLY_TRUE(this->dev.send("T,1," + std::string(40, 'x')));
    ASSERT_TRUE(this->dev.send("T,2"));
    ASSERT_EVENTUALLY_EQ(this->last_status().message, "Dropped messages");
    EXPECT_EQ(this->last_status().variant, synnax::status::VARIANT_WARNING);
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    EXPECT_EQ(this->writes->writes->at(0).at<double>(2, 0), 2);
}

namespace {
/// @brief PingingTasks runs WebSocket tasks against a server that pings each second,
/// and drops a connection that leaves a ping unanswered at the next one.
class PingingTasks : public WebSocketTasks {
protected:
    void SetUp() override {
        this->dev.server.http().set_websocket_ping_interval(1);
        this->dev.server.http().set_websocket_max_missed_pongs(1);
        WebSocketTasks::SetUp();
    }
};
}

/// @brief it should keep the connection of a write task that sends nothing past the
/// ping timeout of the server, since the Driver answers each ping between turns.
TEST_F(PingingTasks, KeepsIdleWriteConnection) {
    const auto v = bus::testutil::text_field("v");
    const auto ic = bus::testutil::text_icd(
        v,
        {.icd = "valve", .message = "setpoint", .framing = std::nullopt}
    );
    auto sender = ASSERT_NIL_P(
        bus::Sender::create(
            {bus::testutil::write_target(ic, v, 2)},
            {ic},
            {{2, channel(2, x::telem::FLOAT64_T, 0)}},
            {},
            true
        )
    );
    std::vector<x::telem::Frame> commands;
    commands.emplace_back(2, x::telem::Series(4.5));
    synnax::task::Task t;
    t.key = x::uuid::create();
    t.name = "websocket write";
    this->writer = std::make_unique<common::WriteTask>(
        t,
        this->ctx,
        common::unlimited_retry_config(t.name),
        std::make_unique<bus::Sink>(
            this->acquire(),
            std::move(sender),
            std::vector<synnax::channel::Key>{2}
        ),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory(
            {2},
            std::make_shared<std::vector<x::telem::Frame>>(std::move(commands))
        )
    );
    ASSERT_TRUE(this->writer->start("start", this->cancel));
    ASSERT_EVENTUALLY_EQ(this->dev.messages().size(), 1);
    EXPECT_EQ(this->dev.messages()[0], std::pair(ReadResult::Text, std::string("4.5")));
    // Spans three pings of the server, the second of which drops a connection that
    // left the first unanswered.
    std::this_thread::sleep_for(std::chrono::seconds(3));
    EXPECT_EQ(this->dev.closed.load(), 0);
    EXPECT_EQ(this->dev.connections.load(), 1);
}

/// @brief it should acquire a device whose server does not answer, and fail on a
/// device with a URL that curl cannot parse.
TEST(Devices, FailsOnlyOnDeviceThatCannotConnect) {
    Devices devices(open);
    std::string closed_url;
    {
        testutil::RawServer server;
        closed_url = server.url();
    }
    websocket::Device closed{.key = "closed", .name = "closed"};
    closed.props.url = closed_url;
    closed.props.connect_timeout = CONNECT_TIMEOUT;
    ASSERT_NIL_P(devices.acquire(closed));
    websocket::Device malformed{.key = "malformed", .name = "malformed"};
    malformed.props.url = "ws://[::1/";
    malformed.props.connect_timeout = CONNECT_TIMEOUT;
    ASSERT_OCCURRED_AS_P(devices.acquire(malformed), transport::CONFIG_ERROR);
}

/// @brief it should fail to configure a task with no device and no entry or target,
/// and name each.
TEST(WebSocketFactory, NamesMissingFields) {
    bus::testutil::expect_missing_fields(
        *create_factory(std::make_shared<secret::Reader>(offline_reader())),
        READ_TASK_TYPE,
        WRITE_TASK_TYPE
    );
}

namespace {
/// @returns a plain text server at 10.0.0.5:8080 with no login.
synnax::websocket::server::Server plain_server() {
    return synnax::websocket::server::Server{
        .name = "feed",
        .transport = synnax::tls::PlaintextTransport{},
        .address = {.host = "10.0.0.5", .port = 8080},
    };
}
}

/// @brief it should build the URL of a server from its address, path, and query, and
/// name the server by the URL without its query.
TEST(ReadConnection, BuildsURL) {
    auto server = plain_server();
    server.path = "/stream";
    server.query = {
        {.parameter = "topic", .value = "temps"},
        {.parameter = "q", .value = "a b&c"},
    };
    const auto cfg = ASSERT_NIL_P(read_connection(server, offline_reader()));
    EXPECT_EQ(cfg.url, "ws://10.0.0.5:8080/stream?topic=temps&q=a+b%26c");
    EXPECT_EQ(cfg.address, "ws://10.0.0.5:8080/stream");
}

/// @brief it should encode the path of a server, and connect to a path with a space.
TEST(ReadConnection, ConnectsToPathWithSpace) {
    std::mutex mu;
    std::string target;
    const auto requested = [&] {
        std::lock_guard lock(mu);
        return target;
    };
    testutil::Server srv;
    srv.http().WebSocket(
        "/live feed",
        [&](const httplib::Request &req, httplib::ws::WebSocket &ws) {
            {
                std::lock_guard lock(mu);
                target = req.target;
            }
            std::string msg;
            while (ws.read(msg) != ReadResult::Fail) {}
        }
    );
    srv.start();
    auto server = plain_server();
    server.address = {.host = "127.0.0.1", .port = srv.port()};
    server.path = "/live feed";
    const auto cfg = ASSERT_NIL_P(read_connection(server, offline_reader()));
    EXPECT_EQ(cfg.address, srv.url("/live%20feed"));
    const auto conn = ASSERT_NIL_P(open(cfg));
    ASSERT_EVENTUALLY_EQ(requested(), "/live%20feed");
}

/// @brief it should connect over TLS to the root path of a server by default.
TEST(ReadConnection, DefaultsToTLSAndRootPath) {
    synnax::websocket::server::Server server{.address = {.host = "feed.local"}};
    const auto cfg = ASSERT_NIL_P(read_connection(server, offline_reader()));
    EXPECT_EQ(cfg.url, "wss://feed.local/");
    EXPECT_FALSE(cfg.tls.verification_disabled);
    EXPECT_EQ(cfg.max_message_size, 16777216);
    EXPECT_EQ(cfg.connect_timeout, CONNECT_TIMEOUT);
    EXPECT_EQ(cfg.ping_interval, PING_INTERVAL);
    EXPECT_EQ(cfg.pong_timeout, PONG_TIMEOUT);
}

/// @brief it should put brackets around an IPv6 host.
TEST(ReadConnection, BracketsIPv6Host) {
    auto server = plain_server();
    server.address = {.host = "::1", .port = 9000};
    EXPECT_EQ(
        ASSERT_NIL_P(read_connection(server, offline_reader())).url,
        "ws://[::1]:9000/"
    );
}

/// @brief it should send each header of the server, and a header with no value.
TEST(ReadConnection, FormatsHeaders) {
    auto server = plain_server();
    server.headers = {
        {.name = "Sec-WebSocket-Protocol", .value = "v1"},
        {.name = "X-Empty", .value = ""},
    };
    EXPECT_EQ(
        ASSERT_NIL_P(read_connection(server, offline_reader())).headers,
        (std::vector<std::string>{"Sec-WebSocket-Protocol: v1", "X-Empty;"})
    );
}

/// @brief it should accept any certificate from a server that disables validation.
TEST(ReadConnection, DisablesVerification) {
    auto server = plain_server();
    synnax::tls::TLSTransport tls;
    tls.server_trust = synnax::tls::ValidationDisabledServerTrust{};
    server.transport = tls;
    const auto cfg = ASSERT_NIL_P(read_connection(server, offline_reader()));
    EXPECT_TRUE(cfg.url.starts_with("wss://"));
    EXPECT_TRUE(cfg.tls.verification_disabled);
}

/// @brief it should refuse a server with no host or a maximum message size of 0.
TEST(ReadConnection, RefusesInvalidServer) {
    auto hostless = plain_server();
    hostless.address.host = "";
    ASSERT_OCCURRED_AS_P(
        read_connection(hostless, offline_reader()),
        transport::CONFIG_ERROR
    );
    auto empty = plain_server();
    empty.max_message_size = 0;
    ASSERT_OCCURRED_AS_P(
        read_connection(empty, offline_reader()),
        transport::CONFIG_ERROR
    );
}
}
