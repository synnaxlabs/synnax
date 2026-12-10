// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <memory>
#include <string>
#include <utility>

#include "benchmark/benchmark.h"
#include "google/protobuf/empty.pb.h"

#include "client/cpp/connection/checked.h"
#include "x/cpp/bench/latency.h"

#include "core/pkg/api/channel/pb/channel.pb.h"

namespace synnax::connection { namespace {
using Response = ::api::channel::pb::RetrieveResponse;
using Client = freighter::UnaryClient<google::protobuf::Empty, Response>;

/// @brief a unary transport that answers each request with the same reply, as a Core
/// does for a channel retrieve.
class Reply final : public Client {
    Response res;

public:
    explicit Reply(const std::int64_t channels) {
        for (std::int64_t i = 0; i < channels; i++) {
            auto *ch = this->res.add_channels();
            ch->set_key(static_cast<std::uint32_t>(i + 1));
            ch->set_name("channel_" + std::to_string(i));
            ch->set_data_type("float64");
            ch->set_concurrency(::x::control::pb::CONCURRENCY_EXCLUSIVE);
        }
    }

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<Response, x::errors::Error> send_with(
        const std::string &,
        google::protobuf::Empty &,
        const freighter::SendOptions &
    ) override {
        return {this->res, x::errors::NIL};
    }
};

/// @brief times one send of a retrieve reply of state.range(0) channels.
void run(benchmark::State &state, Client &client) {
    google::protobuf::Empty req;
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        auto res = client.send("/channel/retrieve", req);
        latency.record(std::chrono::steady_clock::now() - start);
        benchmark::DoNotOptimize(res);
    }
    latency.report(state);
}

/// @brief a send with no check, as the client made before the check.
void BM_Unchecked(benchmark::State &state) {
    Reply client(state.range(0));
    run(state, client);
}

/// @brief a checked send while the Core is at the client's version, the usual case.
void BM_CheckedSameVersion(benchmark::State &state) {
    auto versions = std::make_shared<Versions>("0.63.0");
    versions->set_core("0.63.0");
    Checked<google::protobuf::Empty, Response> client(
        std::make_unique<Reply>(state.range(0)),
        versions
    );
    run(state, client);
}

/// @brief a checked send while the Core is at another version, which reads each enum
/// of the reply.
void BM_CheckedOtherVersion(benchmark::State &state) {
    auto versions = std::make_shared<Versions>("0.63.0");
    versions->set_core("0.61.2");
    Checked<google::protobuf::Empty, Response> client(
        std::make_unique<Reply>(state.range(0)),
        versions
    );
    run(state, client);
}

BENCHMARK(BM_Unchecked)->ArgName("channels")->Arg(1)->Arg(100)->Iterations(20000);
BENCHMARK(BM_CheckedSameVersion)
    ->ArgName("channels")
    ->Arg(1)
    ->Arg(100)
    ->Iterations(20000);
BENCHMARK(BM_CheckedOtherVersion)
    ->ArgName("channels")
    ->Arg(1)
    ->Arg(100)
    ->Iterations(20000);
}}

BENCHMARK_MAIN();
