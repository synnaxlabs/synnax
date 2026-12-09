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
#include <future>
#include <memory>
#include <stdexcept>
#include <string>
#include <thread>

#include "gtest/gtest.h"
#include <arpa/inet.h>
#include <netinet/in.h>
#include <poll.h>
#include <sys/socket.h>
#include <unistd.h>

#include "freighter/cpp/freighter.h"
#include "freighter/cpp/grpc/grpc.h"
#include "freighter/cpp/grpc/testutil/freighter/cpp/grpc/testutil/service.grpc.pb.h"
#include "freighter/cpp/grpc/testutil/server.h"
#include "x/cpp/testutil/testutil.h"

namespace freighter::grpc {
using namespace std::chrono_literals;

/// @brief relays one TCP connection to an upstream port. After drop(), it discards all
/// bytes but keeps both sockets open, as a lost network does.
class Blackhole {
    int listener = -1;
    int client = -1;
    int upstream = -1;
    std::atomic<bool> dropping = false;
    std::atomic<bool> closing = false;
    std::thread relay;

    void run(const std::uint16_t upstream_port) {
        pollfd listening{this->listener, POLLIN, 0};
        while (poll(&listening, 1, 50) <= 0)
            if (this->closing) return;
        this->client = accept(this->listener, nullptr, nullptr);
        this->upstream = socket(AF_INET, SOCK_STREAM, 0);
        sockaddr_in addr{};
        addr.sin_family = AF_INET;
        addr.sin_port = htons(upstream_port);
        addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        if (connect(
                this->upstream,
                reinterpret_cast<sockaddr *>(&addr),
                sizeof(addr)
            ) != 0)
            return;
        pollfd fds[2] = {{this->client, POLLIN, 0}, {this->upstream, POLLIN, 0}};
        char buf[16384];
        while (!this->closing) {
            if (poll(fds, 2, 50) <= 0) continue;
            for (int i = 0; i < 2; i++) {
                if ((fds[i].revents & POLLIN) == 0) continue;
                const auto n = recv(fds[i].fd, buf, sizeof(buf), 0);
                if (n <= 0) return;
                if (!this->dropping) send(fds[1 - i].fd, buf, n, 0);
            }
        }
    }

public:
    std::uint16_t port = 0;

    explicit Blackhole(const std::uint16_t upstream_port):
        listener(socket(AF_INET, SOCK_STREAM, 0)) {
        sockaddr_in addr{};
        addr.sin_family = AF_INET;
        addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        socklen_t len = sizeof(addr);
        if (bind(this->listener, reinterpret_cast<sockaddr *>(&addr), len) != 0 ||
            getsockname(this->listener, reinterpret_cast<sockaddr *>(&addr), &len) !=
                0 ||
            listen(this->listener, 1) != 0)
            throw std::runtime_error("failed to open the relay listener");
        this->port = ntohs(addr.sin_port);
        this->relay = std::thread([this, upstream_port] { this->run(upstream_port); });
    }

    void drop() { this->dropping = true; }

    ~Blackhole() {
        this->closing = true;
        this->relay.join();
        for (const int fd: {this->listener, this->client, this->upstream})
            if (fd >= 0) close(fd);
    }

    Blackhole(const Blackhole &) = delete;
    Blackhole &operator=(const Blackhole &) = delete;
};

/// @brief serves the test services behind a Blackhole, with a pool that pings soon.
class KeepaliveTest : public ::testing::Test {
protected:
    std::unique_ptr<testutil::Server> server;
    std::unique_ptr<Blackhole> hole;
    std::shared_ptr<Pool> pool;
    std::string target;

    void serve(const Keepalive keepalive) {
        this->server = std::make_unique<testutil::Server>();
        this->hole = std::make_unique<Blackhole>(this->server->port);
        this->pool = std::make_shared<Pool>(
            ::grpc::InsecureChannelCredentials(),
            keepalive
        );
        this->target = "127.0.0.1:" + std::to_string(this->hole->port);
    }

    void TearDown() override {
        this->hole.reset();
        this->server.reset();
    }
};

/// @brief it should fail a stream with UNREACHABLE when its server stops answering
/// pings.
TEST_F(KeepaliveTest, FailsStreamOnLostConnection) {
    this->serve({.time = 500ms, .timeout = 500ms});
    StreamClient<test::Message, test::Message, test::StreamMessageService> client(
        this->pool,
        this->target
    );
    auto stream = ASSERT_NIL_P(client.stream(""));
    test::Message msg;
    msg.set_payload("ping");
    ASSERT_NIL(stream->send(std::move(msg)).second);
    ASSERT_NIL_P(stream->receive());
    // Lets the server answer the ping that the reply started. Any ping that finds the
    // drop fails the stream, so the sleep picks that ping, not the result.
    std::this_thread::sleep_for(200ms);
    this->hole->drop();
    auto received = std::async(std::launch::async, [&stream] {
        return stream->receive();
    });
    const auto status = received.wait_for(10s);
    // Closing the relay ends a receive that keepalive did not end.
    this->hole.reset();
    EXPECT_EQ(status, std::future_status::ready);
    ASSERT_OCCURRED_AS_P(received.get(), UNREACHABLE);
}

/// @brief it should fail a stream that sent nothing since it opened with UNREACHABLE
/// when its server stops answering pings.
TEST_F(KeepaliveTest, FailsReceiveOnlyStream) {
    this->serve({.time = 200ms, .timeout = 500ms});
    StreamClient<test::Message, test::Message, test::StreamMessageService> client(
        this->pool,
        this->target
    );
    auto stream = ASSERT_NIL_P(client.stream(""));
    // Lets keepalive pings go out and come back before the drop. The sleep picks the
    // ping that finds the drop, not the result.
    std::this_thread::sleep_for(1500ms);
    this->hole->drop();
    auto received = std::async(std::launch::async, [&stream] {
        return stream->receive();
    });
    const auto status = received.wait_for(10s);
    this->hole.reset();
    EXPECT_EQ(status, std::future_status::ready);
    ASSERT_OCCURRED_AS_P(received.get(), UNREACHABLE);
}

/// @brief it should fail a unary call with UNREACHABLE when its server stops answering
/// pings.
TEST_F(KeepaliveTest, FailsUnaryOnLostConnection) {
    this->serve({.time = 200ms, .timeout = 500ms});
    UnaryClient<test::Message, test::Message, test::UnaryMessageService> client(
        this->pool,
        this->target
    );
    test::Message msg;
    msg.set_payload("ping");
    ASSERT_NIL_P(client.send("", msg));
    this->hole->drop();
    auto sent = std::async(std::launch::async, [&client, &msg] {
        return client.send("", msg);
    });
    const auto status = sent.wait_for(10s);
    this->hole.reset();
    EXPECT_EQ(status, std::future_status::ready);
    ASSERT_OCCURRED_AS_P(sent.get(), UNREACHABLE);
}

/// @brief it should end a unary call to a server that does not answer once its canceler
/// cancels.
TEST_F(KeepaliveTest, CancelsUnaryToSilentServer) {
    this->serve({.time = 60s, .timeout = 60s});
    UnaryClient<test::Message, test::Message, test::UnaryMessageService> client(
        this->pool,
        this->target
    );
    test::Message msg;
    msg.set_payload("ping");
    ASSERT_NIL_P(client.send("", msg));
    this->hole->drop();
    const auto canceler = std::make_shared<Canceler>();
    auto sent = std::async(std::launch::async, [&client, &msg, &canceler] {
        return client.send_cancellable("", msg, canceler);
    });
    EXPECT_EQ(sent.wait_for(200ms), std::future_status::timeout);
    canceler->cancel();
    EXPECT_EQ(sent.wait_for(5s), std::future_status::ready);
    ASSERT_OCCURRED_AS_P(sent.get(), x::errors::CANCELLED);
}

/// @brief it should fail a unary call at once when its canceler already cancelled.
TEST_F(KeepaliveTest, FailsUnaryWithCancelledCanceler) {
    this->serve({.time = 60s, .timeout = 60s});
    UnaryClient<test::Message, test::Message, test::UnaryMessageService> client(
        this->pool,
        this->target
    );
    test::Message msg;
    msg.set_payload("ping");
    const auto canceler = std::make_shared<Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(
        client.send_cancellable("", msg, canceler),
        x::errors::CANCELLED
    );
    ASSERT_NIL_P(client.send("", msg));
}

/// @brief it should return the response of a call that completed before its canceler
/// cancelled, and fail the calls after.
TEST_F(KeepaliveTest, KeepsResponseOfCallCompletedBeforeCancel) {
    this->serve({.time = 60s, .timeout = 60s});
    UnaryClient<test::Message, test::Message, test::UnaryMessageService> client(
        this->pool,
        this->target
    );
    test::Message msg;
    msg.set_payload("ping");
    const auto canceler = std::make_shared<Canceler>();
    const auto res = ASSERT_NIL_P(client.send_cancellable("", msg, canceler));
    canceler->cancel();
    ASSERT_EQ(res.payload(), "Read request: ping");
    ASSERT_OCCURRED_AS_P(
        client.send_cancellable("", msg, canceler),
        x::errors::CANCELLED
    );
}

/// @brief it should end a stream open to a server that does not answer once its
/// canceler cancels.
TEST_F(KeepaliveTest, CancelsStreamOpenToSilentServer) {
    this->serve({.time = 60s, .timeout = 60s});
    StreamClient<test::Message, test::Message, test::StreamMessageService> client(
        this->pool,
        this->target
    );
    ASSERT_NIL_P(client.stream(""));
    this->hole->drop();
    const auto canceler = std::make_shared<Canceler>();
    auto opened = std::async(std::launch::async, [&client, &canceler] {
        return client.stream_cancellable("", canceler);
    });
    EXPECT_EQ(opened.wait_for(200ms), std::future_status::timeout);
    canceler->cancel();
    EXPECT_EQ(opened.wait_for(5s), std::future_status::ready);
    ASSERT_OCCURRED_AS_P(opened.get(), x::errors::CANCELLED);
}

/// @brief it should fail the receive of an open stream with CANCELLED once its
/// canceler cancels.
TEST_F(KeepaliveTest, CancelsReceiveOfOpenStream) {
    this->serve({.time = 60s, .timeout = 60s});
    StreamClient<test::Message, test::Message, test::StreamMessageService> client(
        this->pool,
        this->target
    );
    const auto canceler = std::make_shared<Canceler>();
    auto stream = ASSERT_NIL_P(client.stream_cancellable("", canceler));
    auto received = std::async(std::launch::async, [&stream] {
        return stream->receive();
    });
    EXPECT_EQ(received.wait_for(200ms), std::future_status::timeout);
    canceler->cancel();
    EXPECT_EQ(received.wait_for(5s), std::future_status::ready);
    ASSERT_OCCURRED_AS_P(received.get(), x::errors::CANCELLED);
}

/// @brief it should fail a stream open at once when its canceler already cancelled.
TEST_F(KeepaliveTest, FailsStreamOpenWithCancelledCanceler) {
    this->serve({.time = 60s, .timeout = 60s});
    StreamClient<test::Message, test::Message, test::StreamMessageService> client(
        this->pool,
        this->target
    );
    const auto canceler = std::make_shared<Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(client.stream_cancellable("", canceler), x::errors::CANCELLED);
    ASSERT_NIL_P(client.stream(""));
}
}
