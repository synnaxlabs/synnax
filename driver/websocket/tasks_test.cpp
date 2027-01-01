// Copyright 2027 Synnax Labs, Inc.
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
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/http/auth/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/status/status.h"
#include "client/cpp/task/types.gen.h"
#include "client/cpp/tls/types.gen.h"
#include "client/cpp/websocket/server/json.gen.h"
#include "client/cpp/websocket/server/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/factory.h"
#include "driver/bus/tasks.h"
#include "driver/bus/testutil/testutil.h"
#include "driver/common/common.h"
#include "driver/common/holders.h"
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
using httplib::ws::ReadResult;
using Received = std::vector<std::pair<ReadResult, std::string>>;

/// @brief the key of the WebSocket server in the task specs.
const synnax::websocket::server::Key SERVER_KEY = x::uuid::create();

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
    /// @brief connections counts the upgrade requests to /feed. Each one counts before
    /// the server answers it, so a client that connected is in the count.
    std::atomic<int> connections = 0;
    testutil::Server server;

    Feed() {
        this->server.http().set_pre_request_handler(
            [this](const httplib::Request &req, httplib::Response &) {
                if (req.path == "/feed") this->connections++;
                return httplib::Server::HandlerResponse::Unhandled;
            }
        );
        this->server.http().WebSocket(
            "/feed",
            [this](const httplib::Request &, httplib::ws::WebSocket &ws) {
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
                std::lock_guard lock(this->mu);
                this->peer = nullptr;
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
    std::shared_ptr<transport::Connections>
        connections = std::make_shared<transport::Connections>();
    common::ReadClaims claims{"WebSocket"};
    std::shared_ptr<pipeline::testutil::WriterFactory>
        writes = std::make_shared<pipeline::testutil::WriterFactory>();
    std::unique_ptr<common::ReadTask> reader;
    std::unique_ptr<common::WriteTask> writer;
    std::size_t max_message_size = std::size_t{1} << 20;
    /// @brief url is the URL of the device, or empty for the route /feed of dev.
    std::string url;
    x::telem::TimeSpan connect_timeout = CONNECT_TIMEOUT;

    void SetUp() override { this->dev.server.start(); }

    void TearDown() override {
        if (this->reader != nullptr) this->reader->stop("", false);
        if (this->writer != nullptr) this->writer->stop("", false);
    }

    /// @returns the bus::Acquire of the WebSocket server that dev plays.
    [[nodiscard]] bus::Acquire acquire() const {
        const auto url = this->url.empty() ? this->dev.server.url("/feed") : this->url;
        const Config cfg{
            .url = url,
            .address = url,
            .max_message_size = this->max_message_size,
            .connect_timeout = this->connect_timeout,
            .ping_interval = PING_INTERVAL,
            .pong_timeout = PONG_TIMEOUT,
        };
        return [connections = this->connections, cfg] {
            return connections->acquire(
                SERVER_KEY.to_string(),
                cfg.url,
                {.open = [cfg] { return open(cfg); }}
            );
        };
    }

    /// @brief creates a read task of entry on ic, whose field writes to float64
    /// channel 2.
    void create_read(const synnax::bus::ReadEntry &entry, const synnax::icd::ICD &ic) {
        this->reader = bus::testutil::read_task(
            this->ctx,
            "websocket read",
            this->acquire(),
            this->claims,
            SERVER_KEY.to_string(),
            entry,
            ic,
            true,
            this->writes
        );
    }

    /// @brief creates a read task of text lines such as "T,12.5" that sends
    /// start_request each time it connects.
    void create_text_read(const std::string &start_request = "") {
        const auto v = bus::testutil::text_field("v", 1);
        auto ic = text_icd(v);
        auto entry = bus::testutil::read_entry(ic, v, 2);
        if (!start_request.empty())
            entry.start_request = bus::testutil::add_line(ic, start_request);
        this->create_read(entry, ic);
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
    auto ic = binary_icd(v);
    synnax::bus::ReadEntry entry{
        .icd = ic.key,
        .messages = {{
            .message = ic.messages[0].key,
            .bindings = {{.field = v.key, .channel = 2}},
        }},
    };
    entry.start_request = bus::testutil::add_bytes(ic, {0x01, 0x02});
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
    ASSERT_EVENTUALLY_EQ(this->ctx->last_status().message, "Dropped messages");
    EXPECT_EQ(this->ctx->last_status().variant, synnax::status::VARIANT_WARNING);
    ASSERT_EVENTUALLY_GE(this->writes->writes->size(), 1);
    EXPECT_EQ(this->writes->writes->at(0).at<double>(2, 0), 2);
}

namespace {
/// @brief RawTasks runs WebSocket tasks against a server that reads and writes single
/// frames. The server answers the upgrade on a thread of the test, so the connect
/// waits as long as the server does, and only a hang reaches its timeout.
class RawTasks : public WebSocketTasks {
protected:
    testutil::RawServer raw;

    void SetUp() override {
        WebSocketTasks::SetUp();
        this->url = this->raw.url();
        this->connect_timeout = testutil::RawServer::TIMEOUT.count() * x::telem::SECOND;
    }
};
}

/// @brief it should answer each ping of the server on the connection of a write task
/// that sends nothing.
TEST_F(RawTasks, AnswersPingsOnIdleWriteConnection) {
    this->writer = bus::testutil::setpoint_task(
        this->ctx,
        "websocket write",
        this->acquire(),
        true,
        std::nullopt
    );
    auto accepted = this->raw.accept();
    const bool started = this->writer->start("start", this->cancel);
    ASSERT_NO_THROW(accepted.get());
    ASSERT_TRUE(started);
    const auto command = this->raw.read();
    EXPECT_EQ(command.opcode, 0x1);
    EXPECT_EQ(command.payload, "4.5");
    for (const std::string beat: {"beat1", "beat2"}) {
        this->raw.send(0x9, true, beat);
        const auto pong = this->raw.read();
        EXPECT_EQ(pong.opcode, 0xA);
        EXPECT_EQ(pong.payload, beat);
    }
}

/// @brief it should fail with an error that a reopen can fix when the server does not
/// answer, and with one that it cannot fix when curl cannot parse the URL.
TEST(Open, TellsUnreachableServerFromInvalidURL) {
    std::string closed_url;
    {
        testutil::RawServer server;
        closed_url = server.url();
    }
    ASSERT_OCCURRED_AS_P(
        open({.url = closed_url, .connect_timeout = CONNECT_TIMEOUT}),
        transport::UNREACHABLE_ERROR
    );
    ASSERT_OCCURRED_AS_P(
        open({.url = "ws://[::1/", .connect_timeout = CONNECT_TIMEOUT}),
        transport::CONFIG_ERROR
    );
}

namespace {
/// @returns the reply to a connection test of server through a new factory, whose
/// reader reaches no Core.
synnax::task::Status test_server(const synnax::websocket::server::Server &server) {
    return bus::testutil::test_connection(
        *create_factory(std::make_shared<secret::Reader>(offline_reader())),
        SCAN_TASK_TYPE,
        server.to_json()
    );
}

/// @returns a plain text server on port of the loopback interface with path /feed.
synnax::websocket::server::Server local_server(const std::uint16_t port) {
    return synnax::websocket::server::Server{
        .rack = 1,
        .name = "feed",
        .transport = synnax::tls::PlaintextTransport{},
        .address = {.host = "127.0.0.1", .port = port},
        .path = "/feed",
    };
}
}

/// @brief it should pass a connection test of a server that accepts the upgrade, and
/// fail one of a path that the server does not have.
TEST(WebSocketFactory, TestsConnection) {
    Feed feed;
    feed.server.start();
    auto server = local_server(feed.server.port());
    bus::testutil::expect_passed(test_server(server));
    EXPECT_EQ(feed.connections, 1);
    server.path = "/other";
    bus::testutil::expect_failed(
        test_server(server),
        "failed to connect to ws://127.0.0.1:" + std::to_string(feed.server.port()) +
            "/other: "
    );
}

/// @brief it should refuse a connection test that names a secret or a client
/// certificate with no grant, so a command cannot send either to any server.
TEST(WebSocketFactory, TestOfSecretNeedsGrant) {
    const std::string
        refused = "The command sends a server with a secret or a client certificate, "
                  "so it must carry a grant.";
    auto login = local_server(1);
    login.auth = synnax::http::auth::BearerAuth{.token = x::uuid::create()};
    bus::testutil::expect_failed(test_server(login), refused);
    auto certificate = local_server(1);
    synnax::tls::TLSTransport tls;
    tls.client_certificate = x::uuid::create();
    certificate.transport = tls;
    bus::testutil::expect_failed(test_server(certificate), refused);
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
