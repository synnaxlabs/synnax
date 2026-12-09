// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <filesystem>
#include <memory>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "benchmark/benchmark.h"

#include "client/cpp/ranger/ranger.h"
#include "client/cpp/status/status.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/outbox/outbox.h"

namespace driver::outbox { namespace {
using SetRequest = ::grpc::status::SetByKeyOrNameRequest;
using SetResponse = ::grpc::status::SetByKeyOrNameResponse;

/// @brief a transport to a Core that never answers.
template<typename RQ, typename RS>
class Unreachable final : public freighter::UnaryClient<RQ, RS> {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<RS, x::errors::Error> send(const std::string &, RQ &) override {
        return {RS(), freighter::UNREACHABLE};
    }
};

/// @brief an outbox in a new directory, with room for every call of a benchmark, whose
/// Core never answers. A benchmark then measures only the queue and its disk writes.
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
                std::make_shared<Unreachable<SetRequest, SetResponse>>(),
                std::make_shared<synnax::connection::Versions>("0.0.0")
            ),
            .ranges = synnax::ranger::Client(
                nullptr,
                std::make_shared<Unreachable<
                    ::grpc::ranger::CreateRequest,
                    ::grpc::ranger::CreateResponse>>(),
                std::make_shared<Unreachable<
                    ::grpc::ranger::DispatchRequest,
                    google::protobuf::Empty>>(),
                std::make_shared<synnax::connection::Versions>("0.0.0")
            ),
            .max_bytes = std::uint64_t{16} * 1024 * 1024 * 1024,
            .max_calls = std::size_t{1} << 30,
        });
        if (err) throw std::runtime_error(err.data());
        this->outbox = std::move(outbox);
    }

    ~Bench() {
        this->outbox.reset();
        std::filesystem::remove_all(this->dir);
    }
};

/// @brief the open of an empty outbox, as the rack does once at start.
void BM_Open(benchmark::State &state) {
    for (auto _: state) {
        const Bench b;
        benchmark::DoNotOptimize(b.outbox.get());
    }
}
BENCHMARK(BM_Open);

SetRequest set_of(const std::string &key_or_name) {
    SetRequest req;
    req.set_key_or_name(key_or_name);
    req.set_message("pressure above limit");
    req.set_variant("warning");
    req.set_time(42);
    return req;
}

/// @brief one status set, as an Arc status.set node queues it each time it runs.
void BM_SetStatus(benchmark::State &state) {
    Bench b;
    const auto req = set_of("pump status");
    for (auto _: state)
        if (const auto err = b.outbox->set_status(req, nullptr)) {
            state.SkipWithError(err.data());
            break;
        }
    state.SetItemsProcessed(state.iterations());
}
BENCHMARK(BM_SetStatus);

/// @brief a burst of sets of distinct statuses, back to back.
void BM_SetStatusBurst(benchmark::State &state) {
    Bench b;
    const auto count = static_cast<std::size_t>(state.range(0));
    std::vector<SetRequest> reqs;
    reqs.reserve(count);
    for (std::size_t i = 0; i < count; i++)
        reqs.push_back(set_of("status " + std::to_string(i)));
    for (auto _: state)
        for (const auto &req: reqs)
            if (const auto err = b.outbox->set_status(req, nullptr)) {
                state.SkipWithError(err.data());
                return;
            }
    state.SetItemsProcessed(state.iterations() * state.range(0));
}
BENCHMARK(BM_SetStatusBurst)->Arg(100)->Arg(1000);

/// @brief one range create, as an Arc ranges.create node queues it.
void BM_CreateRange(benchmark::State &state) {
    Bench b;
    const auto now = x::telem::TimeStamp::now();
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
    }
}
BENCHMARK(BM_CreateRange);

/// @brief one range end, as an Arc ranges.end node queues it.
void BM_EndRange(benchmark::State &state) {
    Bench b;
    const auto key = x::uuid::create();
    const auto end = x::telem::TimeStamp::now();
    for (auto _: state)
        if (const auto err = b.outbox->end_range(key, end, nullptr)) {
            state.SkipWithError(err.data());
            break;
        }
}
BENCHMARK(BM_EndRange);
}}

BENCHMARK_MAIN();
