// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <string>
#include <vector>

#include "benchmark/benchmark.h"

#include "x/cpp/bench/latency.h"
#include "x/cpp/telem/telem.h"

#include "driver/curl/curl.h"
#include "driver/http/errors/errors.h"
#include "driver/http/processor/processor.h"
#include "driver/http/testutil/server.h"

namespace driver::http {
namespace {
testutil::Route route(const std::string &path, const x::telem::TimeSpan &delay) {
    return {
        .method = Method::GET,
        .path = path,
        .status_code = 200,
        .response_body = R"({"pressure": 12.5, "temperature": 21.0})",
        .content_type = "application/json",
        .delay = delay,
    };
}
}

/// @brief the latency of one read task cycle: a batch of GET requests to a device that
/// answers at once, through the batch overload that read and write tasks call. Arg:
/// requests per batch.
static void BM_ExecuteBatch(benchmark::State &state) {
    testutil::ServerConfig cfg;
    cfg.routes = {route("/read", x::telem::TimeSpan(0))};
    testutil::Server server(cfg);
    if (const auto err = server.start()) {
        state.SkipWithError(err.message());
        return;
    }
    Processor proc;
    const std::vector<Request> batch(
        static_cast<size_t>(state.range(0)),
        Request{
            .url = server.base_url() + "/read",
            .method = Method::GET,
            .timeout = x::telem::SECOND,
        }
    );
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        const auto results = proc.execute(batch);
        latency.record(std::chrono::steady_clock::now() - start);
        for (const auto &[resp, err]: results)
            if (err) {
                state.SkipWithError(err.message());
                return;
            }
    }
    latency.report(state);
}

BENCHMARK(BM_ExecuteBatch)->Arg(1)->Arg(10)->UseRealTime();

/// @brief the latency of one request to a device that answers at once, with no login
/// (arg 0) and with a Digest login (arg 1), which takes a second round trip.
static void BM_DigestLogin(benchmark::State &state) {
    testutil::ServerConfig cfg;
    cfg.routes = {route("/read", x::telem::TimeSpan(0))};
    Request req{.method = Method::GET, .timeout = x::telem::SECOND};
    if (state.range(0) == 1) {
        cfg.digest = testutil::DigestLogin{.username = "user", .password = "pass"};
        req.digest = curl::DigestLogin{.username = "user", .password = "pass"};
    }
    testutil::Server server(cfg);
    if (const auto err = server.start()) {
        state.SkipWithError(err.message());
        return;
    }
    req.url = server.base_url() + "/read";
    Processor proc;
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        const auto [resp, err] = proc.execute(req);
        latency.record(std::chrono::steady_clock::now() - start);
        if (err || resp.status_code != 200) {
            state.SkipWithError("the request failed");
            return;
        }
    }
    latency.report(state);
}

BENCHMARK(BM_DigestLogin)->Arg(0)->Arg(1)->UseRealTime();

/// @brief how late a request timeout fires when the device stays silent, with the
/// production poll timeout. P50, P99 and P100 are of the overshoot past the timeout.
static void BM_TimeoutOvershoot(benchmark::State &state) {
    const auto timeout = 10 * x::telem::MILLISECOND;
    testutil::ServerConfig cfg;
    cfg.routes = {route("/slow", 50 * x::telem::MILLISECOND)};
    testutil::Server server(cfg);
    if (const auto err = server.start()) {
        state.SkipWithError(err.message());
        return;
    }
    Processor proc;
    const std::vector<Request> batch{
        Request{
            .url = server.base_url() + "/slow",
            .method = Method::GET,
            .timeout = timeout,
        },
    };
    x::bench::Latency overshoot;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        const auto results = proc.execute(batch);
        const auto elapsed = std::chrono::steady_clock::now() - start;
        if (!results[0].second.matches(errors::UNREACHABLE_ERROR)) {
            state.SkipWithError("expected a timeout");
            break;
        }
        overshoot.record(elapsed - timeout.chrono());
    }
    overshoot.report(state);
}

// 100 samples per repetition, so P99 is not the maximum.
BENCHMARK(BM_TimeoutOvershoot)
    ->Iterations(100)
    ->Repetitions(3)
    ->UseRealTime()
    ->Unit(benchmark::kMillisecond);
}
