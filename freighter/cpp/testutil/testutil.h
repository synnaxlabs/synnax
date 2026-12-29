// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstddef>
#include <deque>
#include <limits>
#include <memory>
#include <mutex>
#include <optional>
#include <stdexcept>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "freighter/cpp/freighter.h"

namespace freighter::testutil {
template<typename RQ, typename RS>
class UnaryClient final : public freighter::UnaryClient<RQ, RS>, Finalizer<RQ, RS> {
public:
    std::vector<RQ> requests{};
    std::vector<RS> responses{};
    std::vector<x::errors::Error> response_errors;

    UnaryClient() = default;

    UnaryClient(
        std::vector<RS> responses,
        std::vector<x::errors::Error> response_errors
    ):
        responses(responses), response_errors(std::move(response_errors)) {}

    UnaryClient(RS response, const x::errors::Error &response_error):
        responses({response}), response_errors({response_error}) {}

    void use(std::shared_ptr<Middleware> middleware) override { mw.use(middleware); }

    /// @brief the deadline of each request, or std::nullopt for a request with none.
    std::vector<std::optional<std::chrono::system_clock::time_point>> deadlines;

    /// @returns a copy of requests, safe while another thread sends.
    std::vector<RQ> sent() const {
        std::lock_guard lock(this->requests_mu);
        return this->requests;
    }

    /// @brief the context params of each request, as middleware received them.
    std::vector<std::unordered_map<std::string, std::string>> params;

    /// @brief runs the middleware, then fails the request with x::errors::CANCELLED
    /// if the canceler cancelled, as a transport does.
    std::pair<RS, x::errors::Error> send_with(
        const std::string &target,
        RQ &request,
        const SendOptions &opts
    ) override {
        {
            std::lock_guard lock(this->requests_mu);
            requests.push_back(request);
        }
        deadlines.push_back(opts.deadline);
        if (responses.empty())
            throw std::runtime_error("mock unary client has no responses left!");
        auto ctx = Context("mock", x::url::URL(target), TransportVariant::STREAM);
        ctx.deadline = opts.deadline;
        ctx.canceler = opts.canceler;
        for (const auto &[k, v]: opts.params)
            ctx.set(k, v);
        return mw.exec(ctx, this, request);
    }

    FinalizerReturn<RS> operator()(Context outboundContext, RQ &req) override {
        params.push_back(outboundContext.params);
        if (outboundContext.canceler != nullptr &&
            outboundContext.canceler->is_cancelled())
            return {outboundContext, x::errors::CANCELLED, RS()};
        auto response_error = response_errors.front();
        response_errors.erase(response_errors.begin());
        auto res = responses.front();
        responses.erase(responses.begin());
        return {outboundContext, response_error, res};
    }

private:
    MiddlewareCollector<RQ, RS> mw;
    mutable std::mutex requests_mu;
};

/// @brief what a ScriptedStream returns and records. The test keeps it while the client
/// under test owns the stream. Use it on one thread.
template<typename RQ, typename RS>
struct Script {
    /// @brief the responses to return, in order.
    std::deque<RS> responses;
    /// @brief the error to return after the last response.
    x::errors::Error status = ERR_EOF;
    /// @brief the number of requests to take. A later send returns STREAM_CLOSED.
    std::size_t takes = std::numeric_limits<std::size_t>::max();
    /// @brief the requests that the stream took.
    std::vector<RQ> requests;
};

/// @brief a stream that plays a Script.
template<typename RQ, typename RS>
class ScriptedStream final : public Stream<RQ, RS> {
    std::shared_ptr<Script<RQ, RS>> script;

public:
    explicit ScriptedStream(std::shared_ptr<Script<RQ, RS>> script):
        script(std::move(script)) {}

    std::pair<RS, x::errors::Error> receive() override {
        RS res;
        if (!this->read(res)) return {RS(), this->script->status};
        return {std::move(res), x::errors::NIL};
    }

    bool read(RS &res) override {
        if (this->script->responses.empty()) return false;
        res = std::move(this->script->responses.front());
        this->script->responses.pop_front();
        return true;
    }

    x::errors::Error send(RQ &request) const override {
        if (this->script->requests.size() == this->script->takes) return STREAM_CLOSED;
        this->script->requests.push_back(request);
        return x::errors::NIL;
    }

    void close_send() override {}

    void cancel() override {}
};

/// @brief a stream transport that opens the one stream it is given.
template<typename RQ, typename RS>
class StreamClient final : public freighter::StreamClient<RQ, RS> {
    std::unique_ptr<Stream<RQ, RS>> next;

public:
    explicit StreamClient(std::unique_ptr<Stream<RQ, RS>> stream):
        next(std::move(stream)) {}

    void use(std::shared_ptr<Middleware>) override {}

    std::pair<std::unique_ptr<Stream<RQ, RS>>, x::errors::Error>
    stream(const std::string &) override {
        if (this->next == nullptr)
            throw std::runtime_error("mock stream client has no stream left!");
        return {std::move(this->next), x::errors::NIL};
    }
};

/// @returns a transport whose one stream plays script.
template<typename RQ, typename RS>
std::unique_ptr<StreamClient<RQ, RS>>
scripted_client(std::shared_ptr<Script<RQ, RS>> script) {
    return std::make_unique<StreamClient<RQ, RS>>(
        std::make_unique<ScriptedStream<RQ, RS>>(std::move(script))
    );
}
}
