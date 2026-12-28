// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <functional>
#include <future>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include <grpcpp/security/server_credentials.h>
#include <grpcpp/security/tls_certificate_verifier.h>
#include <grpcpp/security/tls_credentials_options.h>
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

/// @brief it should receive a response that is longer than the default limit of gRPC.
TEST(testGRPC, testLongResponse) {
    const testutil::Server server;
    const auto pool = std::make_shared<Pool>();
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, server.target);
    constexpr std::size_t limit = 4 * 1024 * 1024;
    auto mes = test::Message();
    // The server takes this request, and its prefix puts the response over the limit.
    mes.set_payload(std::string(limit - 10, 'a'));
    const auto res = ASSERT_NIL_P(client.send("", mes));
    ASSERT_GT(res.payload().size(), limit);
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

/// @brief a middleware that records the params of the response.
class responseRecorder final : public PassthroughMiddleware {
public:
    std::string test;

    std::pair<Context, x::errors::Error>
    operator()(Context context, Next &next) override {
        auto [out, err] = next(context);
        this->test = out.get("test");
        return {out, err};
    }
};

/// @brief it should send the params of a request as lowercase metadata.
TEST(testGRPC, testSendWithParams) {
    const testutil::Server server;
    const auto pool = std::make_shared<Pool>();
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, server.target);
    const auto mw = std::make_shared<responseRecorder>();
    client.use(mw);
    auto mes = test::Message();
    mes.set_payload("Sending to Server");
    auto res = ASSERT_NIL_P(client.send_with("", mes, {.params = {{"Test", "5"}}}));
    ASSERT_EQ(res.payload(), "Read request: Sending to Server");
    ASSERT_EQ(mw->test, "dog");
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

/// @brief it should fail a call to a closed port of each address of a host faster
/// than the time between the tries of a caller.
TEST(testGRPC, testFailsRefusedConnectFast) {
    const auto pool = std::make_shared<Pool>();
    // gRPC shares the connections to a target across channels, so a target that no
    // other spec dials makes sure that this call starts a new connect.
    auto client = UnaryClient<RQ, RS, UNARY_RPC>(pool, "localhost:2");
    auto mes = test::Message();
    const auto start = std::chrono::steady_clock::now();
    ASSERT_OCCURRED_AS_P(client.send("", mes), UNREACHABLE);
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::seconds(1));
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

/// @brief it should return an error, not throw, when a target is not a valid address.
TEST(testGRPC, testInvalidTarget) {
    auto pool = std::make_shared<Pool>();
    auto unary = UnaryClient<RQ, RS, UNARY_RPC>(pool);
    auto mes = test::Message();
    ASSERT_OCCURRED_AS_P(unary.send("localhost:0", mes), x::url::INVALID);
    auto stream = StreamClient<RQ, RS, STREAM_RPC>(pool);
    ASSERT_OCCURRED_AS_P(stream.stream("[::1"), x::url::INVALID);
}

/// @brief it should send and receive a message over a stream.
TEST(testGRPC, testBasicStream) {
    const testutil::Server server;

    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    auto mes = test::Message();

    auto streamer = ASSERT_NIL_P(client.stream(""));
    mes.set_payload("Sending to Streaming Server");
    ASSERT_NIL(streamer->send(mes));
    streamer->close_send();
    auto res = ASSERT_NIL_P(streamer->receive());
    ASSERT_EQ(res.payload(), "Read request: Sending to Streaming Server");
    ASSERT_OCCURRED_AS_P(streamer->receive(), ERR_EOF);
}

/// @brief it should end a receive that waits on the server when the stream is
/// cancelled from another thread.
TEST(testGRPC, testStreamCancel) {
    const testutil::Server server;
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    auto streamer = ASSERT_NIL_P(client.stream(""));
    x::errors::Error receive_err;
    std::thread receiver([&] { receive_err = streamer->receive().second; });
    streamer->cancel();
    receiver.join();
    ASSERT_OCCURRED_AS(receive_err, CANCELLED);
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
    ASSERT_NIL(streamer_one->send(mes_one));
    streamer_one->close_send();
    ASSERT_NIL(streamer_two->send(mes_two));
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
    streamer->send(mes);
    auto res = ASSERT_NIL_P(streamer->receive());
    ASSERT_EQ(res.payload(), "Read request: Sending to Streaming Server");

    mes_two.set_payload("Sending New Message");
    streamer->send(mes_two);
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
    ASSERT_OCCURRED_AS(streamer->send(mes), STREAM_CLOSED);

    ASSERT_OCCURRED_AS_P(streamer->receive(), UNREACHABLE);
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
    ASSERT_NIL(stream->send(mes));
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

/// @brief the times at which a channel reached its server.
struct Dials {
    std::mutex mu;
    std::vector<std::chrono::steady_clock::time_point> times;

    std::size_t count() {
        std::lock_guard lock(this->mu);
        return this->times.size();
    }

    /// @brief returns the time between dial i and the one after it.
    std::chrono::steady_clock::duration gap(const std::size_t i) {
        std::lock_guard lock(this->mu);
        return this->times.at(i + 1) - this->times.at(i);
    }
};

/// @brief refuses the certificate of each server and records the dial, so no try of a
/// channel to connect succeeds.
class RefusingVerifier final
    : public ::grpc::experimental::ExternalCertificateVerifier {
    std::shared_ptr<Dials> dials;

public:
    explicit RefusingVerifier(std::shared_ptr<Dials> dials): dials(std::move(dials)) {}

    bool Verify(
        ::grpc::experimental::TlsCustomVerificationCheckRequest *,
        std::function<void(::grpc::Status)>,
        ::grpc::Status *sync_status
    ) override {
        std::lock_guard lock(this->dials->mu);
        this->dials->times.push_back(std::chrono::steady_clock::now());
        *sync_status = {::grpc::StatusCode::UNAUTHENTICATED, "refused"};
        return true;
    }

    void Cancel(::grpc::experimental::TlsCustomVerificationCheckRequest *) override {}
};

/// @brief it should not wait longer between its tries to connect as an outage goes on.
TEST(testGRPC, testKeepsPaceOfReconnects) {
    const testutil::Server server(
        testutil::tls_credentials(
            "freighter/cpp/grpc/testutil/test_cert.pem",
            "freighter/cpp/grpc/testutil/test_key.pem"
        )
    );
    const auto dials = std::make_shared<Dials>();
    ::grpc::experimental::TlsChannelCredentialsOptions opts;
    opts.set_verify_server_certs(false);
    opts.set_certificate_verifier(
        ::grpc::experimental::ExternalCertificateVerifier::Create<RefusingVerifier>(
            dials
        )
    );
    Pool pool(::grpc::experimental::TlsCredentials(opts));
    const auto channel = ASSERT_NIL_P(pool.get_channel(x::url::URL(server.target)));
    channel->GetState(true);
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        dials->count(),
        5,
        std::chrono::seconds(60),
        std::chrono::milliseconds(10)
    );
    // The least of two gaps, so one late thread does not fail the spec.
    EXPECT_LT(std::min(dials->gap(2), dials->gap(3)), std::chrono::seconds(2));
}

/// @brief it should not crash when calling close_send on a dead connection.
TEST(testGRPC, testCloseSendOnDeadConnection) {
    auto pool = std::make_shared<Pool>();
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, testutil::UNREACHABLE_TARGET);
    auto streamer = ASSERT_NIL_P(client.stream(""));
    auto mes = test::Message();
    mes.set_payload("test");
    streamer->send(mes);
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

    /// @brief returns the number of calls that arrived.
    std::size_t calls() {
        std::lock_guard lock(this->mu);
        return this->remaining.size();
    }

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

    /// @returns a unary client of the server, through a pool with unary_timeout and
    /// canceler.
    UnaryClient<RQ, RS, UNARY_RPC> unary_client(
        const std::chrono::milliseconds unary_timeout = UNARY_TIMEOUT,
        std::shared_ptr<Canceler> canceler = nullptr
    ) {
        return UnaryClient<RQ, RS, UNARY_RPC>(
            std::make_shared<Pool>(
                ::grpc::InsecureChannelCredentials(),
                Keepalive{},
                unary_timeout,
                std::move(canceler)
            ),
            this->target
        );
    }

    /// @brief sends an empty message through client on another thread.
    static std::future<std::pair<RS, x::errors::Error>>
    send_async(UnaryClient<RQ, RS, UNARY_RPC> &client) {
        return std::async(std::launch::async, [&client] {
            auto mes = test::Message();
            return client.send("", mes);
        });
    }
};

/// @brief it should fail a unary call with TIMEOUT when the server does not answer
/// before the unary timeout of the pool.
TEST_F(DeadlineTest, UnaryFailsAtPoolTimeout) {
    this->service.delay = std::chrono::seconds(10);
    auto client = this->unary_client(std::chrono::milliseconds(300));
    auto sent = send_async(client);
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
    auto client = this->unary_client(std::chrono::seconds(60));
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

/// @brief it should end a unary call in flight, and refuse a later one, once the
/// canceler of the pool cancels.
TEST_F(DeadlineTest, PoolCancelerEndsUnaryCalls) {
    this->service.delay = std::chrono::seconds(10);
    const auto canceler = std::make_shared<Canceler>();
    auto client = this->unary_client(UNARY_TIMEOUT, canceler);
    auto sent = send_async(client);
    ASSERT_EVENTUALLY_EQ(this->service.calls(), 1);
    canceler->cancel();
    const auto status = sent.wait_for(std::chrono::seconds(5));
    // Ends a call that the canceler did not end.
    this->server->Shutdown(std::chrono::system_clock::now());
    EXPECT_EQ(status, std::future_status::ready);
    ASSERT_OCCURRED_AS_P(sent.get(), x::errors::CANCELLED);
    auto mes = test::Message();
    ASSERT_OCCURRED_AS_P(client.send("", mes), x::errors::CANCELLED);
    EXPECT_EQ(this->service.calls(), 1);
}

/// @brief it should send a call that has a canceler of its own after the canceler of
/// the pool cancels.
TEST_F(DeadlineTest, OwnCancelerReplacesPoolCanceler) {
    const auto canceler = std::make_shared<Canceler>();
    canceler->cancel();
    auto client = this->unary_client(UNARY_TIMEOUT, canceler);
    auto mes = test::Message();
    ASSERT_NIL_P(client.send_cancellable("", mes, std::make_shared<Canceler>()));
}

/// @brief it should end an open stream that waits on the server once the canceler of
/// the pool cancels.
TEST(testGRPC, testPoolCancelerEndsStream) {
    const testutil::Server server;
    const auto canceler = std::make_shared<Canceler>();
    auto pool = std::make_shared<Pool>(
        ::grpc::InsecureChannelCredentials(),
        Keepalive{},
        UNARY_TIMEOUT,
        canceler
    );
    auto client = StreamClient<RQ, RS, STREAM_RPC>(pool, server.target);
    auto stream = ASSERT_NIL_P(client.stream(""));
    auto received = std::async(std::launch::async, [&] {
        return stream->receive().second;
    });
    canceler->cancel();
    ASSERT_OCCURRED_AS(received.get(), x::errors::CANCELLED);
    ASSERT_OCCURRED_AS_P(client.stream(""), x::errors::CANCELLED);
}

/// @brief it should give each attempt of a retried unary call the full unary timeout
/// of the pool.
TEST_F(DeadlineTest, RetryGetsFullPoolTimeout) {
    this->service.delay = std::chrono::seconds(1);
    this->service.failures = 1;
    auto client = this->unary_client(std::chrono::seconds(5));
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
    auto client = this->unary_client();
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

/// @brief it should map each TLS error for a reply that is not TLS to NO_TLS, and other
/// TLS errors to UNREACHABLE.
TEST(testGRPC, testErrFromStatusMapsNoTLS) {
    const std::vector<std::pair<std::string, x::errors::Error>> cases = {
        {"error:0A00010B:SSL routines::wrong version number", NO_TLS},
        {"error:0A0000C6:SSL routines::packet length too long", NO_TLS},
        {"error:100000f7:SSL routines:OPENSSL_internal:WRONG_VERSION_NUMBER", NO_TLS},
        {"error:0A000086:SSL routines::certificate verify failed", UNREACHABLE},
        {"error:0A000139:SSL routines::record layer failure", UNREACHABLE},
    };
    for (const auto &[msg, expected]: cases) {
        const auto err = priv::err_from_status(
            ::grpc::Status(::grpc::StatusCode::UNAVAILABLE, msg)
        );
        ASSERT_EQ(err.type(), expected.type()) << msg;
    }
}

/// @brief it should return nil for an ok status.
TEST(testGRPC, testErrFromStatusOk) {
    ASSERT_NIL(priv::err_from_status(::grpc::Status::OK));
}
}
