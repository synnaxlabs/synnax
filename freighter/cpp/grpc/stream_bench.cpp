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
#include <thread>

#include "benchmark/benchmark.h"

#include "freighter/cpp/grpc/grpc.h"
#include "freighter/cpp/grpc/testutil/freighter/cpp/grpc/testutil/service.grpc.pb.h"
#include "freighter/cpp/grpc/testutil/server.h"
#include "x/cpp/bench/latency.h"

namespace {
using test::Message;
using Client = freighter::grpc::
    StreamClient<Message, Message, test::StreamMessageService>;

std::unique_ptr<freighter::Stream<Message, Message>> open(Client &client) {
    auto [stream, err] = client.stream("");
    if (err) throw std::runtime_error(err.message());
    return std::move(stream);
}

void close(freighter::Stream<Message, Message> &stream) {
    stream.close_send();
    while (!stream.receive().second) {}
}
}

/// Sends a message and waits for the server to echo it, as a writer does for a lone
/// frame.
static void BM_StreamRoundTrip(benchmark::State &state) {
    const freighter::grpc::testutil::Server server;
    Client client(std::make_shared<freighter::grpc::Pool>(), server.target);
    const auto stream = open(client);
    Message msg;
    const std::string payload(state.range(0), 'x');
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        msg.set_payload(payload);
        if (const auto err = stream->send(msg)) {
            state.SkipWithError(err.message());
            break;
        }
        auto [res, err] = stream->receive();
        latency.record(std::chrono::steady_clock::now() - start);
        if (err) {
            state.SkipWithError(err.message());
            break;
        }
        benchmark::DoNotOptimize(res);
    }
    latency.report(state);
    close(*stream);
}
BENCHMARK(BM_StreamRoundTrip)->Arg(64)->Arg(1600)->Arg(400000)->UseRealTime();

/// Times each send while another thread reads the echoes, so a send that waits for the
/// transport shows in its time.
static void BM_StreamSend(benchmark::State &state) {
    const freighter::grpc::testutil::Server server;
    Client client(std::make_shared<freighter::grpc::Pool>(), server.target);
    const auto stream = open(client);
    std::thread reader([&stream] {
        while (!stream->receive().second) {}
    });
    Message msg;
    const std::string payload(state.range(0), 'x');
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        msg.set_payload(payload);
        const auto err = stream->send(msg);
        latency.record(std::chrono::steady_clock::now() - start);
        if (err) {
            state.SkipWithError(err.message());
            break;
        }
    }
    latency.report(state);
    stream->close_send();
    reader.join();
}
BENCHMARK(BM_StreamSend)->Arg(64)->Arg(1600)->Arg(400000)->UseRealTime();

namespace {
const std::string CERT_PATH = "freighter/cpp/grpc/testutil/test_cert.pem";
const std::string KEY_PATH = "freighter/cpp/grpc/testutil/test_key.pem";

/// @brief a TLS 1.3 server that accepts only ML-KEM-1024, as a Core in a strict
/// mode does.
freighter::grpc::testutil::Server tls_server() {
    return freighter::grpc::testutil::Server(
        freighter::grpc::testutil::tls_credentials(
            CERT_PATH,
            KEY_PATH,
            {GRPC_TLS_GROUP_MLKEM1024}
        )
    );
}

std::shared_ptr<freighter::grpc::Pool> tls_pool() {
    auto [creds, err] = freighter::grpc::ssl_credentials(CERT_PATH);
    if (err) throw std::runtime_error(err.message());
    return std::make_shared<freighter::grpc::Pool>(creds);
}
}

/// Opens a new TLS connection and stream, and closes them, as a Driver does when it
/// connects to a Core.
static void BM_TLSConnect(benchmark::State &state) {
    const auto server = tls_server();
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        Client client(tls_pool(), server.target);
        const auto stream = open(client);
        close(*stream);
        latency.record(std::chrono::steady_clock::now() - start);
    }
    latency.report(state);
}
BENCHMARK(BM_TLSConnect)->UseRealTime();

/// Sends a message over TLS and waits for the server to echo it.
static void BM_TLSStreamRoundTrip(benchmark::State &state) {
    const auto server = tls_server();
    Client client(tls_pool(), server.target);
    const auto stream = open(client);
    Message msg;
    const std::string payload(state.range(0), 'x');
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        msg.set_payload(payload);
        if (const auto err = stream->send(msg)) {
            state.SkipWithError(err.message());
            break;
        }
        auto [res, err] = stream->receive();
        latency.record(std::chrono::steady_clock::now() - start);
        if (err) {
            state.SkipWithError(err.message());
            break;
        }
        benchmark::DoNotOptimize(res);
    }
    latency.report(state);
    close(*stream);
}
BENCHMARK(BM_TLSStreamRoundTrip)->Arg(64)->Arg(1600)->Arg(400000)->UseRealTime();
