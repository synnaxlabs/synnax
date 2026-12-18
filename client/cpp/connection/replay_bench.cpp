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

#include "client/cpp/connection/replay.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/bench/latency.h"

#include "core/pkg/transport/grpc/connectivity/connectivity.pb.h"

namespace synnax::connection { namespace {
/// @brief a unary transport that runs its middleware and fails every failures-th send
/// as unreachable.
class Transport final : public freighter::UnaryClient<int, int>,
                        freighter::Finalizer<int, int> {
    freighter::MiddlewareCollector<int, int> mw;
    const std::int64_t failures;
    std::int64_t sends = 0;

public:
    explicit Transport(const std::int64_t failures): failures(failures) {}

    void use(std::shared_ptr<freighter::Middleware> middleware) override {
        this->mw.use(std::move(middleware));
    }

    std::pair<int, x::errors::Error> send_with(
        const std::string &target,
        int &req,
        const freighter::SendOptions &
    ) override {
        const freighter::Context ctx(
            "bench",
            x::url::URL(target),
            freighter::TransportVariant::UNARY
        );
        return this->mw.exec(ctx, this, req);
    }

    freighter::FinalizerReturn<int>
    operator()(freighter::Context context, int &req) override {
        this->sends++;
        if (this->failures > 0 && this->sends % this->failures == 0)
            return {context, freighter::UNREACHABLE, 0};
        return {context, x::errors::NIL, req};
    }
};

/// @brief a replayable that lists /label/retrieve.
std::shared_ptr<Replayable> listing() {
    grpc::connectivity::CheckResponse res;
    res.set_replayable_hash("bench");
    auto *route = res.add_replayable_routes();
    route->set_path("/label/retrieve");
    auto r = std::make_shared<Replayable>();
    r->update(res);
    return r;
}

/// @brief times one send of a label retrieve.
void run(benchmark::State &state, Transport &client) {
    int req = 1;
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        auto res = client.send("localhost:9090/label/retrieve", req);
        latency.record(std::chrono::steady_clock::now() - start);
        benchmark::DoNotOptimize(res);
    }
    latency.report(state);
}

/// @brief a send with no replay middleware, as the client made before it.
void BM_NoReplay(benchmark::State &state) {
    Transport client(0);
    run(state, client);
}

/// @brief a send through the replay middleware that every state.range(0)-th send
/// fails as unreachable, with no wait between sends. 0 never fails.
void BM_Replay(benchmark::State &state) {
    Transport client(state.range(0));
    client.use(
        std::make_shared<ReplayMiddleware>(
            listing(),
            x::breaker::Config{
                .name = "bench",
                .base_interval = x::telem::MILLISECOND,
                .max_retries = 3,
                .scale = 2,
                .max_interval = x::telem::SECOND,
            },
            [](x::telem::TimeSpan) {}
        )
    );
    run(state, client);
}

BENCHMARK(BM_NoReplay)->Iterations(100000);
BENCHMARK(BM_Replay)->ArgName("fail_every")->Arg(0)->Arg(2)->Iterations(100000);
}}

BENCHMARK_MAIN();
