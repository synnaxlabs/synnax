// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <filesystem>
#include <memory>
#include <stdexcept>
#include <string>
#include <type_traits>
#include <utility>

#include "benchmark/benchmark.h"

#include "client/cpp/ranger/ranger.h"
#include "client/cpp/status/status.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/bench/latency.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "core/pkg/transport/grpc/ranger/ranger.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"
#include "driver/outbox/outbox.h"

namespace driver::outbox { namespace {
using SetRequest = ::grpc::status::SetByKeyOrNameRequest;
using SetResponse = ::grpc::status::SetByKeyOrNameResponse;

/// @brief a transport to a Core that takes every call at once.
template<typename RQ, typename RS>
class Core final : public freighter::UnaryClient<RQ, RS> {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<RS, x::errors::Error>
    send_with(const std::string &, RQ &req, const freighter::SendOptions &) override {
        RS res;
        if constexpr (std::is_same_v<RS, ::grpc::ranger::CreateResponse>)
            *res.mutable_ranges() = req.ranges();
        return {res, x::errors::NIL};
    }
};

/// @brief an outbox in a new directory with the production limits, whose Core takes
/// every call. The outbox sends calls from its own thread while the benchmark queues
/// them, so the queue stays bounded as it does in production.
class Bench {
public:
    std::filesystem::path dir;
    std::unique_ptr<Outbox> outbox;

    Bench():
        dir(std::filesystem::temp_directory_path() /
            ("outbox_bench_" + x::uuid::create().to_string())) {
        auto [outbox, err] = Outbox::open({
            .dir = this->dir,
            .statuses = synnax::status::Client(
                nullptr,
                nullptr,
                nullptr,
                std::make_shared<Core<SetRequest, SetResponse>>()
            ),
            .ranges = synnax::ranger::Client(
                nullptr,
                std::make_shared<Core<
                    ::grpc::ranger::CreateRequest,
                    ::grpc::ranger::CreateResponse>>(),
                std::make_shared<
                    Core<::grpc::ranger::DispatchRequest, google::protobuf::Empty>>()
            ),
        });
        if (err) throw std::runtime_error(err.data());
        this->outbox = std::move(outbox);
    }

    ~Bench() {
        this->outbox.reset();
        std::filesystem::remove_all(this->dir);
    }
};

SetRequest set_of(const std::string &key_or_name) {
    SetRequest req;
    req.set_key_or_name(key_or_name);
    req.set_message("pressure above limit");
    req.set_variant("warning");
    req.set_time(42);
    return req;
}

// Each case queues a fixed number of calls. The outbox's thread sends them slower than
// a tight loop queues them, so a timed run would fill the outbox, which production
// never does at this rate.

/// @brief the latency of one status set, which the Arc runtime thread waits on each
/// time a status.set node runs.
void BM_SetStatus(benchmark::State &state) {
    Bench b;
    const auto req = set_of("pump status");
    x::bench::Latency latency;
    for (auto _: state) {
        const auto start = std::chrono::steady_clock::now();
        const auto err = b.outbox->set_status(req, nullptr);
        latency.record(std::chrono::steady_clock::now() - start);
        if (err) {
            state.SkipWithError(err.data());
            break;
        }
    }
    latency.report(state);
}
BENCHMARK(BM_SetStatus)->Iterations(20000);

/// @brief the latency of one range create, which the Arc runtime thread waits on each
/// time a ranges.create node runs.
void BM_CreateRange(benchmark::State &state) {
    Bench b;
    const auto now = x::telem::Timestamp::now();
    x::bench::Latency latency;
    for (auto _: state) {
        const synnax::ranger::Range range{
            .key = x::uuid::create(),
            .name = "run",
            .time_range = {now, now + x::telem::SECOND},
        };
        const auto start = std::chrono::steady_clock::now();
        const auto err = b.outbox->create_range(range, nullptr);
        latency.record(std::chrono::steady_clock::now() - start);
        if (err) {
            state.SkipWithError(err.data());
            break;
        }
    }
    latency.report(state);
}
BENCHMARK(BM_CreateRange)->Iterations(20000);

/// @brief the latency of one range end, which the Arc runtime thread waits on each time
/// a ranges.end node runs. Each iteration first creates the range it ends, as
/// production does: the time per iteration counts both calls, and P50, P99 and P100
/// count only the end.
void BM_EndRange(benchmark::State &state) {
    Bench b;
    const auto now = x::telem::Timestamp::now();
    x::bench::Latency latency;
    for (auto _: state) {
        const synnax::ranger::Range range{
            .key = x::uuid::create(),
            .name = "run",
            .time_range = {now, now + x::telem::SECOND},
        };
        if (const auto err = b.outbox->create_range(range, nullptr)) {
            state.SkipWithError(err.data());
            break;
        }
        const auto start = std::chrono::steady_clock::now();
        const auto err = b.outbox->end_range(range.key, now, nullptr);
        latency.record(std::chrono::steady_clock::now() - start);
        if (err) {
            state.SkipWithError(err.data());
            break;
        }
    }
    latency.report(state);
}
BENCHMARK(BM_EndRange)->Iterations(20000);
}}

BENCHMARK_MAIN();
