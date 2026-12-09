// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <future>
#include <mutex>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include <grpcpp/security/server_credentials.h>
#include <grpcpp/server.h>
#include <grpcpp/server_builder.h>
#include <grpcpp/server_context.h>

#include "freighter/cpp/freighter.h"
#include "freighter/cpp/grpc/grpc.h"
#include "freighter/cpp/grpc/testutil/freighter/cpp/grpc/testutil/service.grpc.pb.h"
#include "freighter/cpp/grpc/testutil/server.h"
#include "x/cpp/testutil/testutil.h"

namespace freighter::grpc {
/// Internal response type uses message.
using RQ = test::Message;
using RS = test::Message;
using UNARY_RPC = test::UnaryMessageService;
using STREAM_RPC = test::StreamMessageService;

/// @brief it should set and get payload in a message proto.
TEST(testGRPC, basicProto) {
    auto m = test::Message();
    m.set_payload("Hello");
    ASSERT_EQ(m.payload(), "Hello");
}

/// @brief it should send a unary request and receive a response.
TEST(testGRPC, testBasicUnary) {
    const testutil::Server server;
    const auto pool = std::make_shared<Pool>();
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, server.target);
    auto mes = test::Message();
    mes.set_payload("Sending to Server");
    const auto res = ASSERT_NIL_P(client.send("", mes));
    ASSERT_EQ(res.payload(), "Read request: Sending to Server");
}

class myMiddleware : public PassthroughMiddleware {
public:
    bool ack = false;

    std::pair<Context, x::errors::Error>
    operator()(Context context, Next &next) override {
        context.set("test", "5");
        auto [outContext, exc] = next(context);
        auto a = outContext.get("test");
        if (a == "dog") { ack = true; }
        return {outContext, exc};
    }
};

/// @brief it should propagate metadata headers through middleware.
TEST(testGRPC, testMiddlewareInjection) {
    const testutil::Server server;
    const auto pool = std::make_shared<Pool>();
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, server.target);
    const auto mw = std::make_shared<myMiddleware>();
    client.use(mw);
    auto mes = test::Message();
    mes.set_payload("Sending to Server");
    auto res = ASSERT_NIL_P(client.send("", mes));
    ASSERT_EQ(res.payload(), "Read request: Sending to Server");
    ASSERT_TRUE(mw->ack);
}

/// @brief it should pass the initial metadata of a stream to middleware.
TEST(testGRPC, testStreamMiddlewareInjection) {
    const testutil::Server server;
    const auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    const auto mw = std::make_shared<myMiddleware>();
    client.use(mw);
    const auto stream = ASSERT_NIL_P(client.stream(""));
    stream->close_send();
    ASSERT_TRUE(mw->ack);
}

class errorMiddleware : public PassthroughMiddleware {
public:
    std::pair<Context, x::errors::Error>
    operator()(Context context, Next &next) override {
        context.set("error", "sy.test.open---stream failed to open");
        return next(context);
    }
};

/// @brief it should return the error that the server sends when a stream opens.
TEST(testGRPC, testStreamOpenError) {
    const testutil::Server server;
    const auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    client.use(std::make_shared<errorMiddleware>());
    const auto [stream, err] = client.stream("");
    ASSERT_EQ(stream, nullptr);
    ASSERT_OCCURRED_AS(err, x::errors::Error("sy.test.open", ""));
    ASSERT_EQ(err.data(), "stream failed to open");
}

/// @brief it should return an unreachable error when server is not available.
TEST(testGRPC, testFailedUnary) {
    // With no server set up, the call gets no response.
    const auto pool = std::make_shared<Pool>();
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, testutil::UNREACHABLE_TARGET);
    auto mes = test::Message();
    mes.set_payload("Sending to Server");
    ASSERT_OCCURRED_AS_P(client.send("", mes), UNREACHABLE);
}

/// @brief it should send messages to multiple targets.
TEST(testGRPC, testMultipleTargets) {
    const testutil::Server server_one;
    const testutil::Server server_two;
    const auto &target_one = server_one.target;
    const auto &target_two = server_two.target;
    auto pool = std::make_shared<Pool>();
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool);
    auto mes_one = test::Message();
    mes_one.set_payload("Sending to Server One");
    auto res_one = ASSERT_NIL_P(client.send(target_one, mes_one));
    ASSERT_EQ(res_one.payload(), "Read request: Sending to Server One");

    auto mes_two = test::Message();
    mes_two.set_payload("Sending to Server Two");
    auto res_two = ASSERT_NIL_P(client.send(target_two, mes_two));
    ASSERT_EQ(res_two.payload(), "Read request: Sending to Server Two");
}

/// @brief it should send and receive a message over a stream.
TEST(testGRPC, testBasicStream) {
    const testutil::Server server;

    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    auto mes = test::Message();

    auto streamer = ASSERT_NIL_P(client.stream(""));
    mes.set_payload("Sending to Streaming Server");
    ASSERT_NIL(streamer->send(std::move(mes)).second);
    streamer->close_send();
    auto res = ASSERT_NIL_P(streamer->receive());
    ASSERT_EQ(res.payload(), "Read request: Sending to Streaming Server");
    ASSERT_OCCURRED_AS_P(streamer->receive(), ERR_EOF);
}

/// @brief it should send messages using multiple stream objects to different targets.
TEST(testGRPC, testMultipleStreamObjects) {
    const testutil::Server server_one;
    const testutil::Server server_two;
    const auto &target_one = server_one.target;
    const auto &target_two = server_two.target;

    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool);
    auto mes_one = test::Message();
    auto mes_two = test::Message();

    auto streamer_one = ASSERT_NIL_P(client.stream(target_one));
    auto streamer_two = ASSERT_NIL_P(client.stream(target_two));
    mes_one.set_payload("Sending to Streaming Server from Streamer One");
    mes_two.set_payload("Sending to Streaming Server from Streamer Two");
    ASSERT_NIL(streamer_one->send(std::move(mes_one)).second);
    streamer_one->close_send();
    ASSERT_NIL(streamer_two->send(std::move(mes_two)).second);
    streamer_two->close_send();
    auto res_one = ASSERT_NIL_P(streamer_one->receive());
    auto res_two = ASSERT_NIL_P(streamer_two->receive());
    ASSERT_EQ(
        res_one.payload(),
        "Read request: Sending to Streaming Server from Streamer One"
    );
    ASSERT_EQ(
        res_two.payload(),
        "Read request: Sending to Streaming Server from Streamer Two"
    );
    ASSERT_OCCURRED_AS_P(streamer_one->receive(), ERR_EOF);
    ASSERT_OCCURRED_AS_P(streamer_two->receive(), ERR_EOF);
}

/// @brief it should send and receive multiple messages over a single stream.
TEST(testGRPC, testSendMultipleMessages) {
    const testutil::Server server;

    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    auto mes = test::Message();
    auto mes_two = test::Message();

    auto streamer = ASSERT_NIL_P(client.stream(""));
    mes.set_payload("Sending to Streaming Server");
    ASSERT_NIL(streamer->send(std::move(mes)).second);
    auto res = ASSERT_NIL_P(streamer->receive());
    ASSERT_EQ(res.payload(), "Read request: Sending to Streaming Server");

    mes_two.set_payload("Sending New Message");
    ASSERT_NIL(streamer->send(std::move(mes_two)).second);
    streamer->close_send();
    auto res_two = ASSERT_NIL_P(streamer->receive());
    ASSERT_EQ(res_two.payload(), "Read request: Sending New Message");

    ASSERT_OCCURRED_AS_P(streamer->receive(), ERR_EOF);
}

/// @brief it should return an error when stream server is not available.
TEST(testGRPC, testStreamError) {
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool);
    auto mes = test::Message();

    auto streamer = ASSERT_NIL_P(client.stream(testutil::UNREACHABLE_TARGET));
    ASSERT_OCCURRED_AS(streamer->send(std::move(mes)).second, STREAM_CLOSED);

    ASSERT_OCCURRED_AS_P(streamer->receive(), UNREACHABLE);
}

class stallMiddleware : public PassthroughMiddleware {
public:
    std::pair<Context, x::errors::Error>
    operator()(Context context, Next &next) override {
        context.set("stall", "true");
        return next(context);
    }
};

/// @brief a middleware that makes the server read nothing for ms milliseconds, and
/// then fail the call.
class abortMiddleware : public PassthroughMiddleware {
    std::string ms;

public:
    explicit abortMiddleware(const int ms): ms(std::to_string(ms)) {}

    std::pair<Context, x::errors::Error>
    operator()(Context context, Next &next) override {
        context.set("abort", this->ms);
        return next(context);
    }
};

/// @brief it should fail a later send once a send fails in the transport, and return
/// the cause from receive.
TEST(testGRPC, testSendFailsAfterTransportFails) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    client.use(std::make_shared<abortMiddleware>(0));
    auto stream = ASSERT_NIL_P(client.stream(""));
    x::errors::Error err;
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(5);
    while (!err && std::chrono::steady_clock::now() < deadline) {
        auto mes = test::Message();
        mes.set_payload("test");
        err = stream->send(std::move(mes)).second;
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    ASSERT_OCCURRED_AS(err, STREAM_CLOSED);
    ASSERT_OCCURRED_AS_P(stream->receive(), UNREACHABLE);
}

/// @brief it should return STREAM_CLOSED from try_send, not STREAM_FULL, once a stream
/// with a full queue fails.
TEST(testGRPC, testTrySendReturnsClosedOnFailedFullStream) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    client.use(std::make_shared<abortMiddleware>(500));
    auto stream = ASSERT_NIL_P(client.stream(""));
    const std::string payload(1024 * 1024, 'x');
    x::errors::Error err;
    for (int i = 0; i < 256 && !err; i++) {
        auto mes = test::Message();
        mes.set_payload(payload);
        err = stream->try_send(std::move(mes)).second;
    }
    ASSERT_OCCURRED_AS(err, STREAM_FULL);
    ASSERT_EVENTUALLY_TRUE([&] {
        auto mes = test::Message();
        return stream->try_send(std::move(mes)).second.matches(STREAM_CLOSED);
    }());
}

/// @brief it should send every queued request before close_send half-closes the
/// stream.
TEST(testGRPC, testCloseSendWaitsForQueuedSends) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    auto stream = ASSERT_NIL_P(client.stream(""));
    constexpr int N = 100;
    for (int i = 0; i < N; i++) {
        auto mes = test::Message();
        mes.set_payload(std::to_string(i));
        ASSERT_NIL(stream->send(std::move(mes)).second);
    }
    stream->close_send();
    for (int i = 0; i < N; i++) {
        const auto res = ASSERT_NIL_P(stream->receive());
        ASSERT_EQ(res.payload(), "Read request: " + std::to_string(i));
    }
    ASSERT_OCCURRED_AS_P(stream->receive(), ERR_EOF);
}

/// @brief it should start a send with try_send when no send is in flight.
TEST(testGRPC, testTrySend) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    auto stream = ASSERT_NIL_P(client.stream(""));
    auto mes = test::Message();
    mes.set_payload("one");
    ASSERT_NIL(stream->try_send(std::move(mes)).second);
    auto res = ASSERT_NIL_P(stream->receive());
    ASSERT_EQ(res.payload(), "Read request: one");
    stream->close_send();
    ASSERT_OCCURRED_AS_P(stream->receive(), ERR_EOF);
}

/// @brief it should send queued requests in order.
TEST(testGRPC, testSendsQueuedRequestsInOrder) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    auto stream = ASSERT_NIL_P(client.stream(""));
    for (int i = 0; i < 100; i++) {
        auto mes = test::Message();
        mes.set_payload(std::to_string(i));
        ASSERT_NIL(stream->send(std::move(mes)).second);
    }
    for (int i = 0; i < 100; i++) {
        auto res = ASSERT_NIL_P(stream->receive());
        ASSERT_EQ(res.payload(), "Read request: " + std::to_string(i));
    }
    stream->close_send();
    ASSERT_OCCURRED_AS_P(stream->receive(), ERR_EOF);
}

/// @brief it should return STREAM_FULL and the request at once, once its sends wait on
/// a server that reads nothing.
TEST(testGRPC, testTrySendDoesNotBlockOnAStalledServer) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    client.use(std::make_shared<stallMiddleware>());
    auto stream = ASSERT_NIL_P(client.stream(""));
    const std::string payload(1024 * 1024, 'x');
    x::errors::Error err;
    for (int i = 0; i < 256 && !err; i++) {
        auto mes = test::Message();
        mes.set_payload(payload);
        const auto start = std::chrono::steady_clock::now();
        auto [back, send_err] = stream->try_send(std::move(mes));
        err = send_err;
        ASSERT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(1));
        if (err) ASSERT_EQ(back.payload(), payload);
    }
    ASSERT_OCCURRED_AS(err, STREAM_FULL);
}

/// @brief it should end the call when a stream with a stalled send is destroyed.
TEST(testGRPC, testDestroyEndsAStalledStream) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    client.use(std::make_shared<stallMiddleware>());
    auto stream = ASSERT_NIL_P(client.stream(""));
    const std::string payload(1024 * 1024, 'x');
    for (int i = 0; i < 256; i++) {
        auto mes = test::Message();
        mes.set_payload(payload);
        if (stream->try_send(std::move(mes)).second) break;
    }
    auto done = std::async(std::launch::async, [&stream] { stream.reset(); });
    ASSERT_EQ(done.wait_for(std::chrono::seconds(5)), std::future_status::ready);
}

void client_send(
    const int num,
    const std::shared_ptr<UnaryClient<RQ, RS, UNARY_RPC>> &client
) {
    auto mes = test::Message();
    mes.set_payload(std::to_string(num));
    auto res = ASSERT_NIL_P(client->send("", mes));
    ASSERT_EQ(res.payload(), "Read request: " + std::to_string(num));
}

constexpr int N_THREADS = 3;

/// @brief it should handle concurrent unary requests from multiple threads.
TEST(testGRPC, stressTestUnaryWithManyThreads) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto global_unary_client = std::make_shared<UnaryClient<RQ, RS, UNARY_RPC>>(
        pool,
        server.target
    );

    const auto mw = std::make_shared<myMiddleware>();
    global_unary_client->use(mw);
    std::vector<std::thread> threads;

    threads.reserve(N_THREADS);
    for (int i = 0; i < N_THREADS; i++)
        threads.emplace_back(client_send, i, global_unary_client);
    for (size_t i = 0; i < N_THREADS; i++) {
        threads[i].join();
    }
}

void stream_send(
    const int num,
    const std::shared_ptr<StreamClient<RQ, RS, STREAM_RPC>> &client
) {
    auto mes = test::Message();
    mes.set_payload(std::to_string(num));
    const auto stream = ASSERT_NIL_P(client->stream(""));
    ASSERT_NIL(stream->send(std::move(mes)).second);
    const auto res = ASSERT_NIL_P(stream->receive());
    ASSERT_EQ(res.payload(), "Read request: " + std::to_string(num));
}

/// @brief it should handle concurrent stream requests from multiple threads.
TEST(testGRPC, stressTestStreamWithManyThreads) {
    const testutil::Server server;

    auto pool = std::make_shared<Pool>();
    auto global_stream_client = std::make_shared<StreamClient<RQ, RS, STREAM_RPC>>(
        pool,
        server.target
    );

    const auto mw = std::make_shared<myMiddleware>();
    global_stream_client->use(mw);
    std::vector<std::thread> threads;

    threads.reserve(N_THREADS);
    for (int i = 0; i < N_THREADS; i++)
        threads.emplace_back(stream_send, i, global_stream_client);
    for (size_t i = 0; i < N_THREADS; i++)
        threads[i].join();
}

/// @brief it should reuse the same channel for requests to the same host.
TEST(testGRPC, testPoolChannelReuse) {
    const testutil::Server server;

    auto pool = std::make_shared<Pool>();
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool);

    // Send to first endpoint
    auto mes1 = test::Message();
    mes1.set_payload("First endpoint");
    const auto res1 = ASSERT_NIL_P(client.send(server.target + "/endpoint1", mes1));
    ASSERT_EQ(res1.payload(), "Read request: First endpoint");

    // Send to second endpoint with same host:port
    auto mes2 = test::Message();
    mes2.set_payload("Second endpoint");
    const auto res2 = ASSERT_NIL_P(client.send(server.target + "/endpoint2", mes2));
    ASSERT_EQ(res2.payload(), "Read request: Second endpoint");

    // Get the channel count from the pool's internal map
    size_t channel_count = pool->size();
    EXPECT_EQ(channel_count, 1)
        << "Pool should maintain only one channel for the same host:port";
}

/// @brief it should not crash when calling close_send on a dead connection.
TEST(testGRPC, testCloseSendOnDeadConnection) {
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, testutil::UNREACHABLE_TARGET);
    auto streamer = ASSERT_NIL_P(client.stream(""));
    auto mes = test::Message();
    mes.set_payload("test");
    static_cast<void>(streamer->send(std::move(mes)));
    ASSERT_OCCURRED_AS_P(streamer->receive(), UNREACHABLE);
    streamer->close_send();
}

/// @brief it should safely call close_send multiple times.
TEST(testGRPC, testCloseSendIdempotent) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    auto streamer = ASSERT_NIL_P(client.stream(""));
    streamer->close_send();
    streamer->close_send();
}

/// @brief a unary service that records how long each call has left before its
/// deadline. Each call waits for delay or until it is cancelled, and the first
/// `failures` calls fail as unavailable.
class DeadlineRecorder final : public test::UnaryMessageService::Service {
public:
    std::chrono::milliseconds delay{0};
    std::size_t failures = 0;
    std::mutex mu;
    std::vector<std::chrono::system_clock::duration> remaining;

    ::grpc::Status Exec(
        ::grpc::ServerContext *context,
        const test::Message *,
        test::Message *
    ) override {
        std::size_t call = 0;
        {
            std::lock_guard lock(this->mu);
            this->remaining.push_back(
                context->deadline() - std::chrono::system_clock::now()
            );
            call = this->remaining.size();
        }
        const auto end = std::chrono::steady_clock::now() + this->delay;
        while (!context->IsCancelled() && std::chrono::steady_clock::now() < end)
            std::this_thread::sleep_for(std::chrono::milliseconds(10));
        if (call <= this->failures)
            return {::grpc::StatusCode::UNAVAILABLE, "unavailable"};
        return ::grpc::Status::OK;
    }
};

/// @brief sends a request a second time when the first attempt fails.
class RetryOnce final : public PassthroughMiddleware {
public:
    std::pair<Context, x::errors::Error>
    operator()(const Context context, Next &next) override {
        auto [res_ctx, err] = next(context);
        if (!err) return {res_ctx, err};
        return next(context);
    }
};

/// @brief sets the deadline of each request to timeout from now.
class FixedDeadline final : public PassthroughMiddleware {
    std::chrono::milliseconds timeout;

public:
    explicit FixedDeadline(const std::chrono::milliseconds timeout): timeout(timeout) {}

    std::pair<Context, x::errors::Error>
    operator()(Context context, Next &next) override {
        context.deadline = std::chrono::system_clock::now() + this->timeout;
        return next(context);
    }
};

class DeadlineTest : public ::testing::Test {
protected:
    DeadlineRecorder service;
    std::unique_ptr<::grpc::Server> server;
    std::string target;

    void SetUp() override {
        int port = 0;
        ::grpc::ServerBuilder builder;
        builder.AddListeningPort(
            "127.0.0.1:0",
            ::grpc::InsecureServerCredentials(),
            &port
        );
        builder.RegisterService(&this->service);
        this->server = builder.BuildAndStart();
        ASSERT_NE(this->server, nullptr);
        this->target = "127.0.0.1:" + std::to_string(port);
    }

    void TearDown() override {
        this->server->Shutdown(std::chrono::system_clock::now());
    }
};

/// @brief it should fail a unary call with TIMEOUT when the server does not answer
/// before the unary timeout of the pool.
TEST_F(DeadlineTest, UnaryFailsAtPoolTimeout) {
    this->service.delay = std::chrono::seconds(10);
    const auto pool = std::make_shared<Pool>(
        ::grpc::InsecureChannelCredentials(),
        Keepalive{},
        std::chrono::milliseconds(300)
    );
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, this->target);
    auto sent = std::async(std::launch::async, [&client] {
        auto mes = test::Message();
        return client.send("", mes);
    });
    const auto status = sent.wait_for(std::chrono::seconds(5));
    // Cancels a call that the timeout did not end.
    this->server->Shutdown(std::chrono::system_clock::now());
    const auto err = sent.get().second;
    EXPECT_EQ(status, std::future_status::ready);
    ASSERT_OCCURRED_AS(err, TIMEOUT);
}

/// @brief it should fail a unary call with TIMEOUT at the deadline the caller gives,
/// before the unary timeout of the pool.
TEST_F(DeadlineTest, UnaryFailsAtCallerDeadline) {
    this->service.delay = std::chrono::seconds(10);
    const auto pool = std::make_shared<Pool>(
        ::grpc::InsecureChannelCredentials(),
        Keepalive{},
        std::chrono::seconds(60)
    );
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, this->target);
    auto sent = std::async(std::launch::async, [&client] {
        auto mes = test::Message();
        return client.send_until(
            "",
            mes,
            std::chrono::system_clock::now() + std::chrono::milliseconds(300)
        );
    });
    const auto status = sent.wait_for(std::chrono::seconds(5));
    // Cancels a call that the deadline did not end.
    this->server->Shutdown(std::chrono::system_clock::now());
    const auto err = sent.get().second;
    EXPECT_EQ(status, std::future_status::ready);
    ASSERT_OCCURRED_AS(err, TIMEOUT);
}

/// @brief it should give each attempt of a retried unary call the full unary timeout
/// of the pool.
TEST_F(DeadlineTest, RetryGetsFullPoolTimeout) {
    this->service.delay = std::chrono::seconds(1);
    this->service.failures = 1;
    const auto pool = std::make_shared<Pool>(
        ::grpc::InsecureChannelCredentials(),
        Keepalive{},
        std::chrono::seconds(5)
    );
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, this->target);
    client.use(std::make_shared<RetryOnce>());
    auto mes = test::Message();
    ASSERT_NIL_P(client.send("", mes));
    ASSERT_EQ(this->service.remaining.size(), 2);
    for (const auto &remaining: this->service.remaining) {
        EXPECT_GT(remaining, std::chrono::milliseconds(4500));
        EXPECT_LT(remaining, std::chrono::seconds(6));
    }
}

/// @brief it should use the deadline a middleware sets instead of the unary timeout
/// of the pool.
TEST_F(DeadlineTest, ContextDeadlineReplacesPoolTimeout) {
    const auto pool = std::make_shared<Pool>();
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, this->target);
    client.use(std::make_shared<FixedDeadline>(std::chrono::seconds(2)));
    auto mes = test::Message();
    ASSERT_NIL_P(client.send("", mes));
    ASSERT_EQ(this->service.remaining.size(), 1);
    EXPECT_LT(this->service.remaining[0], std::chrono::seconds(3));
    EXPECT_GT(this->service.remaining[0], std::chrono::seconds(1));
}

/// @brief it should keep the type of a type---data payload from the Core.
TEST(testGRPC, testErrFromStatusKeepsPayloadType) {
    const auto err = priv::err_from_status(
        ::grpc::Status(::grpc::StatusCode::UNKNOWN, "sy.validation---bad key")
    );
    ASSERT_EQ(err.type(), x::errors::VALIDATION.type());
    ASSERT_EQ(err.data(), "bad key");
}

/// @brief it should keep the type of a payload that comes with any status code.
TEST(testGRPC, testErrFromStatusKeepsPayloadTypeOfAnyCode) {
    const auto err = priv::err_from_status(
        ::grpc::Status(::grpc::StatusCode::INTERNAL, "sy.internal---panic")
    );
    ASSERT_EQ(err.type(), x::errors::INTERNAL.type());
    ASSERT_EQ(err.data(), "panic");
}

/// @brief it should map a status with no payload to the Freighter error of its code.
TEST(testGRPC, testErrFromStatusMapsCodes) {
    const std::vector<std::pair<::grpc::StatusCode, x::errors::Error>> cases = {
        {::grpc::StatusCode::UNAVAILABLE, UNREACHABLE},
        {::grpc::StatusCode::DEADLINE_EXCEEDED, TIMEOUT},
        {::grpc::StatusCode::CANCELLED, CANCELLED},
        {::grpc::StatusCode::INTERNAL, TRANSPORT},
        {::grpc::StatusCode::RESOURCE_EXHAUSTED, RESOURCE_EXHAUSTED},
        {::grpc::StatusCode::UNKNOWN, UNKNOWN},
        {::grpc::StatusCode::UNIMPLEMENTED, UNKNOWN},
        {::grpc::StatusCode::PERMISSION_DENIED, UNKNOWN},
    };
    const std::string msg = "Received RST_STREAM with error code 2";
    for (const auto &[code, expected]: cases) {
        const auto err = priv::err_from_status(::grpc::Status(code, msg));
        ASSERT_EQ(err.type(), expected.type());
        ASSERT_EQ(err.data(), msg);
    }
}

/// @brief it should return nil for an ok status.
TEST(testGRPC, testErrFromStatusOk) {
    ASSERT_NIL(priv::err_from_status(::grpc::Status::OK));
}
}
