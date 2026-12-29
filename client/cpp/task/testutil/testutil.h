// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/task/proto.gen.h"
#include "client/cpp/task/task.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"

#include "core/pkg/api/task/pb/task.pb.h"
#include "core/pkg/transport/grpc/task/task.pb.h"

namespace synnax::task::testutil {
/// @brief holds one task in memory, and answers its retrieves and its tares as the Core
/// does. Safe to use while tasks send requests.
class Store {
    mutable std::mutex mu;
    std::condition_variable cv;
    Task task;
    x::errors::Error err;
    std::size_t sent = 0;
    std::optional<std::chrono::system_clock::time_point> last_deadline;
    bool held = false;

public:
    explicit Store(Task task): task(std::move(task)) {}

    /// @returns the tares that the task holds now.
    [[nodiscard]] std::vector<Tare> tares() const {
        std::lock_guard lock(this->mu);
        return this->task.tares;
    }

    /// @returns the number of tare requests that came in, held ones included.
    [[nodiscard]] std::size_t requests() const {
        std::lock_guard lock(this->mu);
        return this->sent;
    }

    /// @returns the deadline of the last tare request, or nullopt when it had none.
    [[nodiscard]] std::optional<std::chrono::system_clock::time_point>
    deadline() const {
        std::lock_guard lock(this->mu);
        return this->last_deadline;
    }

    /// @brief answers each request with err from now on, or answers again when err is
    /// nil.
    void fail(const x::errors::Error &err) {
        std::lock_guard lock(this->mu);
        this->err = err;
    }

    /// @brief holds each tare request until release, like a slow Core.
    void hold() {
        std::lock_guard lock(this->mu);
        this->held = true;
    }

    /// @brief answers the held requests, and each later one at once.
    void release() {
        {
            std::lock_guard lock(this->mu);
            this->held = false;
        }
        this->cv.notify_all();
    }

    std::pair<Task, x::errors::Error> retrieve() const {
        std::lock_guard lock(this->mu);
        return {this->task, this->err};
    }

    x::errors::Error
    tare(const ::grpc::task::TareRequest &req, const freighter::SendOptions &opts) {
        std::unique_lock lock(this->mu);
        this->sent++;
        this->last_deadline = opts.deadline;
        this->cv.wait(lock, [this] { return !this->held; });
        if (this->err) return this->err;
        std::erase_if(this->task.tares, [&](const Tare &t) {
            return std::ranges::contains(req.clear(), t.channel);
        });
        for (const auto &pb: req.tares()) {
            auto [next, next_err] = Tare::from_proto(pb);
            if (next_err) return next_err;
            std::erase_if(this->task.tares, [&](const Tare &t) {
                return t.channel == next.channel;
            });
            this->task.tares.push_back(std::move(next));
        }
        return x::errors::NIL;
    }
};

/// @brief sends each retrieve to a store.
class RetrieveTransport final : public RetrieveClient {
    std::shared_ptr<Store> store;

public:
    explicit RetrieveTransport(std::shared_ptr<Store> store): store(std::move(store)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<::api::task::pb::RetrieveResponse, x::errors::Error> send_with(
        const std::string &,
        ::grpc::task::RetrieveRequest &,
        const freighter::SendOptions &
    ) override {
        const auto [task, err] = this->store->retrieve();
        if (err) return {::api::task::pb::RetrieveResponse(), err};
        return RetrieveResponse{.tasks = {task}}.to_proto();
    }
};

/// @brief sends each tare to a store.
class TareTransport final : public TareClient {
    std::shared_ptr<Store> store;

public:
    explicit TareTransport(std::shared_ptr<Store> store): store(std::move(store)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<google::protobuf::Empty, x::errors::Error> send_with(
        const std::string &,
        ::grpc::task::TareRequest &req,
        const freighter::SendOptions &opts
    ) override {
        return {google::protobuf::Empty(), this->store->tare(req, opts)};
    }
};

/// @returns a client that only retrieves and tares the task of store.
inline Client client(const std::shared_ptr<Store> &store) {
    return {
        nullptr,
        std::make_shared<RetrieveTransport>(store),
        nullptr,
        nullptr,
        std::make_shared<TareTransport>(store),
    };
}
}
