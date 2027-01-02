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
#include <memory>
#include <mutex>
#include <span>
#include <string>
#include <string_view>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/defer/defer.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/curl/curl.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"
#include "driver/websocket/client.h"
#include "driver/websocket/testutil/testutil.h"

namespace driver::websocket {
namespace {
using httplib::ws::ReadResult;

const auto TIMEOUT = x::telem::SECOND;

/// @returns the config of a client of url that waits 10 s between pings.
Config config(const std::string &url) {
    return Config{
        .url = url,
        .address = url,
        .max_message_size = std::size_t{1} << 20,
        // The server answers the upgrade on a thread of the test, so only a hang
        // reaches this.
        .connect_timeout = testutil::RawServer::TIMEOUT.count() * x::telem::SECOND,
        .ping_interval = 10 * x::telem::SECOND,
        .pong_timeout = 10 * x::telem::SECOND,
    };
}

/// @returns the config of a client of url that trusts the test certificate.
Config trusting(const std::string &url) {
    auto cfg = config(url);
    cfg.tls.certificate_authority = testutil::CERTIFICATE;
    return cfg;
}

std::span<const std::uint8_t> bytes(const std::string_view s) {
    return {reinterpret_cast<const std::uint8_t *>(s.data()), s.size()};
}

std::string text(const transport::Chunk &chunk) {
    return {chunk.data.begin(), chunk.data.end()};
}

/// @returns the text of the next message of client.
std::string next(Client &client) {
    const auto chunk = ASSERT_NIL_P(client.read(TIMEOUT));
    return text(chunk);
}

/// @brief Received holds each message that a server read, with its kind.
struct Received {
    std::mutex mu;
    std::vector<std::pair<ReadResult, std::string>> messages;

    void add(const ReadResult kind, std::string msg) {
        std::lock_guard lock(this->mu);
        this->messages.emplace_back(kind, std::move(msg));
    }

    std::vector<std::pair<ReadResult, std::string>> snapshot() {
        std::lock_guard lock(this->mu);
        return this->messages;
    }
};

/// @brief registers a route at path that echoes each message in its kind, and keeps
/// each in received.
void echo(testutil::Server &server, Received &received, const std::string &path) {
    server.http().WebSocket(
        path,
        [&received](const httplib::Request &, httplib::ws::WebSocket &ws) {
            std::string msg;
            while (true) {
                const auto kind = ws.read(msg);
                if (kind == ReadResult::Fail) return;
                received.add(kind, msg);
                if (kind == ReadResult::Text)
                    ws.send(msg);
                else
                    ws.send(msg.data(), msg.size());
            }
        }
    );
}

/// @brief registers a route at path that sends each of msgs in order, then closes.
void sends(
    testutil::Server &server,
    const std::string &path,
    std::vector<std::string> msgs
) {
    server.http().WebSocket(
        path,
        [msgs = std::move(msgs)](const httplib::Request &, httplib::ws::WebSocket &ws) {
            for (const auto &msg: msgs)
                ws.send(msg);
            ws.close();
        }
    );
}

/// @brief ClientEcho runs a spec against an echo server in plain text and over TLS.
class ClientEcho : public ::testing::TestWithParam<bool> {
protected:
    Received received;
    testutil::Server server{GetParam()};

    void SetUp() override {
        echo(this->server, this->received, "/echo");
        this->server.start();
    }

    [[nodiscard]] Config cfg() const { return trusting(this->server.url("/echo")); }
};
}

/// @brief it should send text and binary messages in their frame kinds, and read each
/// echo whole.
TEST_P(ClientEcho, RoundTripsTextAndBinary) {
    auto client = ASSERT_NIL_P(Client::connect(this->cfg()));
    const std::string sub = R"({"op":"subscribe","topic":"temps"})";
    ASSERT_NIL(client->write(bytes(sub), transport::FrameKind::TEXT, TIMEOUT));
    ASSERT_EQ(next(*client), sub);
    const std::string bin("\x01\x02\x00\x03", 4);
    ASSERT_NIL(client->write(bytes(bin), transport::FrameKind::BINARY, TIMEOUT));
    ASSERT_EQ(next(*client), bin);
    const auto got = this->received.snapshot();
    ASSERT_EQ(got.size(), 2);
    EXPECT_EQ(got[0], std::pair(ReadResult::Text, sub));
    EXPECT_EQ(got[1], std::pair(ReadResult::Binary, bin));
}

/// @brief it should send a message larger than the socket buffer whole.
TEST_P(ClientEcho, SendsLargeMessage) {
    auto client = ASSERT_NIL_P(Client::connect(this->cfg()));
    const std::string big(std::size_t{4} << 20, 'x');
    ASSERT_NIL(client->write(bytes(big), transport::FrameKind::BINARY, TIMEOUT));
    ASSERT_EVENTUALLY_EQ(this->received.snapshot().size(), 1);
    EXPECT_EQ(this->received.snapshot()[0].second.size(), big.size());
}

INSTANTIATE_TEST_SUITE_P(
    PlainAndTLS,
    ClientEcho,
    ::testing::Bool(),
    [](const ::testing::TestParamInfo<bool> &info) {
        return info.param ? "TLS" : "Plain";
    }
);

/// @brief it should refuse a server whose certificate it does not trust.
TEST(Client, VerifiesServerCertificate) {
    Received received;
    testutil::Server server(true);
    echo(server, received, "/echo");
    server.start();
    const auto err = Client::connect(config(server.url("/echo"))).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_TRUE(err.data().contains("certificate")) << err;
}

/// @brief it should connect to a server with any certificate when verification is
/// disabled.
TEST(Client, AcceptsAnyCertificateWithoutVerification) {
    Received received;
    testutil::Server server(true);
    echo(server, received, "/echo");
    server.start();
    auto cfg = config(server.url("/echo"));
    cfg.tls.verification_disabled = true;
    auto client = ASSERT_NIL_P(Client::connect(cfg));
    ASSERT_NIL(client->write(bytes("hi"), transport::FrameKind::TEXT, TIMEOUT));
    ASSERT_EQ(next(*client), "hi");
}

/// @brief it should send its headers and its query on the upgrade request.
TEST(Client, SendsHeadersAndQuery) {
    testutil::Server server;
    server.http().WebSocket(
        "/feed",
        [](const httplib::Request &req, httplib::ws::WebSocket &ws) {
            ws.send(
                req.get_header_value("X-Token") + "," + req.get_param_value("topic")
            );
        }
    );
    server.start();
    auto cfg = config(server.url("/feed?topic=temps"));
    cfg.headers = {"X-Token: abc123"};
    auto client = ASSERT_NIL_P(Client::connect(cfg));
    ASSERT_EQ(next(*client), "abc123,temps");
}

/// @brief it should name the Driver in the User-Agent header of the upgrade request,
/// unless its headers hold one, in any letter case.
TEST(Client, SendsUserAgent) {
    testutil::Server server;
    server.http().WebSocket(
        "/ws",
        [](const httplib::Request &req, httplib::ws::WebSocket &ws) {
            std::string agents;
            for (std::size_t i = 0; i < req.get_header_value_count("User-Agent"); i++)
                agents += req.get_header_value("User-Agent", "", i) + ";";
            ws.send(agents);
            ws.close();
        }
    );
    server.start();
    auto cfg = config(server.url("/ws"));
    const auto by_default = ASSERT_NIL_P(Client::connect(cfg));
    EXPECT_EQ(next(*by_default), curl::user_agent() + ";");
    cfg.headers = {"user-agent: custom/1.0"};
    const auto by_header = ASSERT_NIL_P(Client::connect(cfg));
    EXPECT_EQ(next(*by_header), "custom/1.0;");
}

/// @brief it should offer a subprotocol through a Sec-WebSocket-Protocol header, and
/// accept the server's choice.
TEST(Client, OffersSubprotocolThroughHeader) {
    testutil::Server server;
    server.http().WebSocket(
        "/graphql",
        [](const httplib::Request &, httplib::ws::WebSocket &ws) { ws.send("ok"); },
        [](const std::vector<std::string> &protocols) -> std::string {
            for (const auto &p: protocols)
                if (p == "graphql-transport-ws") return p;
            return "";
        }
    );
    server.start();
    auto cfg = config(server.url("/graphql"));
    cfg.headers = {"Sec-WebSocket-Protocol: graphql-transport-ws"};
    auto client = ASSERT_NIL_P(Client::connect(cfg));
    ASSERT_EQ(next(*client), "ok");
}

/// @brief it should return an empty chunk when no message arrives before the timeout.
TEST(Client, ReturnsEmptyChunkAtTimeout) {
    Received received;
    testutil::Server server;
    echo(server, received, "/echo");
    server.start();
    auto client = ASSERT_NIL_P(Client::connect(config(server.url("/echo"))));
    const auto start = std::chrono::steady_clock::now();
    const auto chunk = ASSERT_NIL_P(client->read(50 * x::telem::MILLISECOND));
    const auto elapsed = std::chrono::steady_clock::now() - start;
    EXPECT_TRUE(chunk.data.empty());
    EXPECT_GE(elapsed, std::chrono::milliseconds(45));
    EXPECT_LT(elapsed, std::chrono::seconds(1));
}

/// @brief it should join the fragments of a message into one message.
TEST(Client, JoinsFragmentsOfMessage) {
    testutil::RawServer server;
    auto accepted = server.accept();
    auto connected = Client::connect(config(server.url()));
    ASSERT_NO_THROW(accepted.get());
    auto client = ASSERT_NIL_P(std::move(connected));
    server.send(0x1, false, "part1-");
    server.send(0x0, false, "part2-");
    server.send(0x0, true, "part3");
    ASSERT_EQ(next(*client), "part1-part2-part3");
}

/// @brief it should answer a ping with a pong that carries its payload, on a link
/// with no other traffic.
TEST(Client, AnswersPingWithItsPayload) {
    testutil::RawServer server;
    auto accepted = server.accept();
    auto connected = Client::connect(config(server.url()));
    ASSERT_NO_THROW(accepted.get());
    auto client = ASSERT_NIL_P(std::move(connected));
    server.send(0x9, true, "beat");
    const auto pong = server.read();
    EXPECT_EQ(pong.opcode, 0xA);
    EXPECT_EQ(pong.payload, "beat");
}

/// @brief it should drop a message larger than its maximum, count it, and read the
/// messages after it.
TEST(Client, DropsMessageOverMaximum) {
    testutil::Server server;
    const std::string fits(std::size_t{50} << 10, 'a');
    const std::string over(std::size_t{200} << 10, 'b');
    sends(server, "/feed", {fits, over, "after"});
    server.start();
    auto cfg = config(server.url("/feed"));
    cfg.max_message_size = std::size_t{100} << 10;
    auto client = ASSERT_NIL_P(Client::connect(cfg));
    const auto first = ASSERT_NIL_P(client->read(TIMEOUT));
    EXPECT_EQ(text(first), fits);
    const auto second = ASSERT_NIL_P(client->read(TIMEOUT));
    EXPECT_EQ(text(second), "after");
    // A chunk counts the drops since the last read, and the client can drop the
    // message before or after the first read, so either read can carry the count.
    EXPECT_EQ(first.dropped + second.dropped, 1);
}

/// @brief it should drop its oldest messages when the messages that no read took
/// exceed its maximum.
TEST(Client, DropsOldestMessagesOfBacklog) {
    testutil::RawServer server;
    auto accepted = server.accept();
    auto cfg = config(server.url());
    cfg.max_message_size = 100;
    auto connected = Client::connect(cfg);
    ASSERT_NO_THROW(accepted.get());
    auto client = ASSERT_NIL_P(std::move(connected));
    std::vector<std::string> msgs;
    for (char c = '0'; c < '5'; c++) {
        msgs.emplace_back(40, c);
        server.send(0x1, true, msgs.back());
    }
    // The client handles frames in order, so its pong means it queued each message.
    server.send(0x9, true, "");
    ASSERT_EQ(server.read().opcode, 0xA);
    const auto first = ASSERT_NIL_P(client->read(TIMEOUT));
    EXPECT_EQ(text(first), msgs[3]);
    EXPECT_EQ(first.dropped, 3);
    const auto second = ASSERT_NIL_P(client->read(TIMEOUT));
    EXPECT_EQ(text(second), msgs[4]);
    EXPECT_EQ(second.dropped, 0);
    EXPECT_TRUE(ASSERT_NIL_P(client->read(x::telem::MILLISECOND)).data.empty());
}

/// @brief it should give the messages that arrived before the server closed the
/// connection, then the error that closed it.
TEST(Client, ReadsMessagesBeforeServerClose) {
    testutil::Server server;
    sends(server, "/feed", {"a", "b"});
    server.start();
    auto client = ASSERT_NIL_P(Client::connect(config(server.url("/feed"))));
    ASSERT_EQ(next(*client), "a");
    ASSERT_EQ(next(*client), "b");
    const auto err = client->read(TIMEOUT).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(
        err.data(),
        "the server at " + server.url("/feed") + " closed the connection"
    );
}

/// @brief it should fail the connection when the server does not answer a ping in
/// time.
TEST(Client, FailsWhenPongIsLate) {
    std::atomic<bool> done = false;
    testutil::Server server;
    // cpp-httplib answers pings only inside a read, so this route never does.
    server.http().WebSocket(
        "/silent",
        [&done](const httplib::Request &, httplib::ws::WebSocket &) {
            while (!done)
                std::this_thread::sleep_for(std::chrono::milliseconds(5));
        }
    );
    server.start();
    x::defer::defer finish([&done] { done = true; });
    auto cfg = config(server.url("/silent"));
    cfg.ping_interval = 50 * x::telem::MILLISECOND;
    cfg.pong_timeout = 100 * x::telem::MILLISECOND;
    auto client = ASSERT_NIL_P(Client::connect(cfg));
    const auto err = client->read(TIMEOUT).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(
        err.data(),
        "the server at " + server.url("/silent") + " did not answer a ping within " +
            cfg.pong_timeout.to_string()
    );
}

/// @brief it should keep a connection whose server answers each ping.
TEST(Client, StaysUpWhileServerAnswersPings) {
    Received received;
    testutil::Server server;
    echo(server, received, "/echo");
    server.start();
    auto cfg = config(server.url("/echo"));
    cfg.ping_interval = 20 * x::telem::MILLISECOND;
    cfg.pong_timeout = 250 * x::telem::MILLISECOND;
    auto client = ASSERT_NIL_P(Client::connect(cfg));
    // Spans many pings and pong deadlines, each of which a pong must meet.
    const auto chunk = ASSERT_NIL_P(client->read(600 * x::telem::MILLISECOND));
    EXPECT_TRUE(chunk.data.empty());
    ASSERT_NIL(client->write(bytes("still"), transport::FrameKind::TEXT, TIMEOUT));
    ASSERT_EQ(next(*client), "still");
}

/// @brief it should fail to connect when the server refuses the upgrade.
TEST(Client, FailsOnRefusedUpgrade) {
    testutil::Server server;
    server.start();
    const auto err = Client::connect(config(server.url("/missing"))).second;
    ASSERT_OCCURRED_AS(err, transport::REJECTED_ERROR);
    EXPECT_TRUE(err.data().contains("Refused WebSocket upgrade: 404")) << err;
}

/// @brief it should not report a rejection when the server answers the upgrade with a
/// 5xx, as one that starts up does, so that the next try comes soon.
TEST(Client, KeepsTryingServerThatStartsUp) {
    testutil::Server server;
    server.http().Get("/feed", [](const httplib::Request &, httplib::Response &res) {
        res.status = 503;
    });
    server.start();
    const auto err = Client::connect(config(server.url("/feed"))).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_FALSE(err.matches(transport::REJECTED_ERROR));
    EXPECT_TRUE(err.data().contains("Refused WebSocket upgrade: 503")) << err;
}

/// @brief it should fail to connect when no server listens.
TEST(Client, FailsOnClosedPort) {
    std::string url;
    {
        testutil::RawServer server;
        url = server.url();
    }
    const auto err = Client::connect(config(url)).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_TRUE(err.data().starts_with("failed to connect to " + url)) << err;
}

/// @brief it should not blame the upgrade when the server never answers the TLS
/// handshake.
TEST(Client, TimesOutHandshakeThatNeverAnswers) {
    testutil::RawServer server;
    auto cfg = config("wss" + server.url().substr(2));
    cfg.connect_timeout = 200 * x::telem::MILLISECOND;
    const auto err = Client::connect(cfg).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_TRUE(err.data().contains("timeout") || err.data().contains("timed out"))
        << err;
    EXPECT_FALSE(err.data().contains("upgrade")) << err;
}

/// @brief it should fail to connect when the server never answers the upgrade.
TEST(Client, TimesOutUpgradeThatNeverAnswers) {
    testutil::RawServer server;
    auto cfg = config(server.url());
    cfg.connect_timeout = 200 * x::telem::MILLISECOND;
    const auto start = std::chrono::steady_clock::now();
    const auto err = Client::connect(cfg).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_EQ(
        err.data(),
        "failed to connect to " + cfg.address +
            ": the server did not finish the upgrade within " +
            cfg.connect_timeout.to_string()
    );
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(2));
}

/// @brief it should return the error that closed the connection on a write after the
/// server closed it.
TEST(Client, ReturnsCloseErrorOnWrite) {
    testutil::Server server;
    sends(server, "/feed", {});
    server.start();
    auto client = ASSERT_NIL_P(Client::connect(config(server.url("/feed"))));
    ASSERT_OCCURRED_AS_P(client->read(TIMEOUT), transport::UNREACHABLE_ERROR);
    ASSERT_OCCURRED_AS(
        client->write(bytes("x"), transport::FrameKind::TEXT, TIMEOUT),
        transport::UNREACHABLE_ERROR
    );
}
}
