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
#include <cstdint>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <unordered_map>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/url/url.h"

namespace freighter {
inline const std::string ERR_TYPE_UNREACHABLE = "freighter.unreachable";
inline const std::string ERR_TYPE_NIL = "nil";
inline const std::string ERR_TYPE_UNKNOWN = "unknown";

inline const x::errors::Error STREAM_CLOSED = {
    "freighter.stream_closed",
    "Stream closed"
};
inline const x::errors::Error ERR_EOF = {"freighter.eof", "EOF"};
inline const x::errors::Error UNREACHABLE = {ERR_TYPE_UNREACHABLE, "Unreachable"};
/// @brief a client that uses TLS reached a target that does not.
inline const x::errors::Error NO_TLS = UNREACHABLE.sub("no_tls");
/// @brief the target sent no response before the deadline of the request.
inline const x::errors::Error TIMEOUT = {"freighter.timeout", "Timeout"};
/// @brief the transport broke the request off, such as with a stream reset.
inline const x::errors::Error TRANSPORT = {"freighter.transport", "Transport error"};
/// @brief the target or the transport ran out of a resource, such as memory or a
/// message size limit.
inline const x::errors::Error RESOURCE_EXHAUSTED = {
    "freighter.resource_exhausted",
    "Resource exhausted"
};
/// @brief the target or the transport cancelled the request. A cancel from the caller
/// is x::errors::CANCELLED instead.
inline const x::errors::Error CANCELLED = {"freighter.cancelled", "Cancelled"};
/// @brief the request failed for a reason that the transport does not name.
inline const x::errors::Error UNKNOWN = {"freighter.unknown", "Unknown"};
/// @brief the target stopped while it handled the request, or a server that passes the
/// request on lost the target. The request may or may not have taken effect, so it is
/// not safe to resend it.
inline const x::errors::Error INTERRUPTED = {"freighter.interrupted", "Interrupted"};

enum TransportVariant { UNARY, STREAM };

/// @brief lets one thread cancel the requests that another thread sends with it. Safe
/// for concurrent use.
class Canceler {
    std::mutex mu;
    bool cancelled = false;
    std::uint64_t next_key = 0;
    std::unordered_map<std::uint64_t, std::function<void()>> held;

    void release(const std::uint64_t key) {
        std::lock_guard lock(this->mu);
        this->held.erase(key);
    }

public:
    /// @brief keeps a function that hold added until the Hold is destroyed. Once
    /// destroyed, cancel no longer calls the function.
    class Hold {
        Canceler *canceler;
        std::uint64_t key;

    public:
        Hold(Canceler *canceler, const std::uint64_t key):
            canceler(canceler), key(key) {}
        Hold(const Hold &) = delete;
        Hold &operator=(const Hold &) = delete;
        Hold(Hold &&other) noexcept:
            canceler(std::exchange(other.canceler, nullptr)), key(other.key) {}
        Hold &operator=(Hold &&other) noexcept {
            if (this == &other) return *this;
            if (this->canceler != nullptr) this->canceler->release(this->key);
            this->canceler = std::exchange(other.canceler, nullptr);
            this->key = other.key;
            return *this;
        }
        ~Hold() {
            if (this->canceler != nullptr) this->canceler->release(this->key);
        }
    };

    /// @brief ends every request in flight, and makes every later request with this
    /// canceler fail at once with x::errors::CANCELLED.
    void cancel() {
        std::lock_guard lock(this->mu);
        this->cancelled = true;
        for (const auto &[_, on_cancel]: this->held)
            on_cancel();
    }

    /// @brief returns true once cancel has run.
    [[nodiscard]] bool is_cancelled() {
        std::lock_guard lock(this->mu);
        return this->cancelled;
    }

    /// @brief adds fn, which ends one request in flight. A transport calls it before
    /// it sends, and keeps the Hold until the request ends. fn runs under the
    /// canceler's lock, so it must not call cancel, hold, or destroy a Hold.
    /// @returns no Hold if cancel already ran, and the transport must not send.
    [[nodiscard]] std::optional<Hold> hold(std::function<void()> fn) {
        std::lock_guard lock(this->mu);
        if (this->cancelled) return std::nullopt;
        const auto key = this->next_key++;
        this->held.emplace(key, std::move(fn));
        return std::optional<Hold>(std::in_place, this, key);
    }
};

/// @brief A Context object that can be used to inject metadata into an outbound
/// request or process metadata from an inbound response.
class Context {
public:
    /// @brief unique hash used to retrieve sent data.
    int id{0};
    /// @brief The protocol used to send the request. Should be set by the
    /// underlying transport implementation.
    std::string protocol;
    /// @brief The target passed to UnaryClient::send or StreamClient::stream along
    /// with any base target configured in the underlying transport.
    x::url::URL target;
    /// @brief The transport variant that the context is associated with. Can either
    /// be a streaming (STREAM) or unary (UNARY) transport.
    TransportVariant variant;
    /// @brief The time after which the transport gives up on the request. Unset means
    /// the request waits as long as the transport allows.
    std::optional<std::chrono::system_clock::time_point> deadline;
    /// @brief lets another thread end the request. Null means the request cannot be
    /// cancelled.
    std::shared_ptr<Canceler> canceler;

    /// @brief Constructs the context with an empty set of parameters.
    Context(std::string protocol, x::url::URL target, const TransportVariant variant):
        protocol(std::move(protocol)), target(std::move(target)), variant(variant) {
        params = std::unordered_map<std::string, std::string>();
    }

    /// @brief Copy constructor
    Context(const Context &other):
        id(other.id),
        protocol(other.protocol),
        target(other.target),
        variant(other.variant),
        deadline(other.deadline),
        canceler(other.canceler) {
        for (const auto &[k, v]: other.params)
            params[k] = v;
    }

    /// @brief Copy assignment
    Context &operator=(const Context &other) = default;

    /// @brief Gets the parameter with the given key.
    std::string get(const std::string &key) { return params[key]; }

    [[nodiscard]] bool has(const std::string &key) const {
        return params.contains(key);
    }

    /// @brief Sets the given parameter to the given value.
    void set(const std::string &key, const std::string &value) { params[key] = value; }

    std::unordered_map<std::string, std::string> params;
};

class Next {
public:
    virtual std::pair<Context, x::errors::Error> operator()(Context context) = 0;

    virtual ~Next() = default;
};

/// @brief Interface for middleware that can be used to parse/attach metadata to a
/// request, handle errors, or otherwise alter the request or its lifecycle.
class Middleware {
public:
    /// @brief executes the middleware.
    /// @param context the context for the outgoing request. The context for the
    /// inbound response can be accessed by calling the next middleware in the
    /// chain.
    /// @param next a lambda that can be called to execute the next middleware in
    /// the chain.
    /// @returns a pair containing the context for the inbound response and an
    /// error.
    virtual std::pair<Context, x::errors::Error>
    operator()(Context context, Next &next) = 0;

    virtual ~Middleware() = default;
};

/// @brief A middleware implementation that passes the request to the next middleware
/// in the chain. This is useful as a base class for middleware that only needs to
/// modify the request or response.
/// @implements Middleware
class PassthroughMiddleware : public Middleware {
public:
    /// @brief Constructs the middleware with a nullptr next middleware.
    PassthroughMiddleware() = default;

    /// @implements Middleware::operator()
    std::pair<Context, x::errors::Error>
    operator()(const Context context, Next &next) override {
        return next(context);
    }
};

template<typename RS>
struct FinalizerReturn {
    Context context;
    x::errors::Error error;
    RS response;
};

/// @brief A middleware implementation that returns the context and a nullptr error.
/// This is useful as a finalizer for a middleware chain.
template<typename RQ, typename RS>
class Finalizer {
public:
    virtual FinalizerReturn<RS> operator()(Context context, RQ &req) {
        return {context, x::errors::NIL};
    }

    virtual ~Finalizer() = default;
};

/// @brief A collector that can be used to configure and execute a chain of
/// middleware with a finalizer. This is useful as a base class for implementing
/// UnaryClient or StreamClient.
/// @see UnaryClient
/// @see StreamClient
template<typename RQ, typename RS>
class MiddlewareCollector {
    /// @brief The middlewares in the chain.
    std::vector<std::shared_ptr<Middleware>> middlewares;

public:
    MiddlewareCollector() = default;

    /// @brief Adds a middleware to the chain. Middleware is executed in the order
    /// it is added i.e. the last middleware added will be executed as the final
    /// middleware before the finalizer.
    /// @implements UnaryClient::use
    /// @implements StreamClient::use
    void use(std::shared_ptr<Middleware> middleware) {
        this->middlewares.push_back(std::move(middleware));
    }

    /// @brief Executes the middleware chain.
    /// @param context - contains context information for the request that can be
    /// modified by the middleware prior to it's executing. Middleware key-value
    /// pairs should be sent to the server by the finalizer.
    /// @param finalizer - A finalizer that represents the last middleware in the
    /// chain, and is responsible for executing the request.
    /// @param req - the request to execute.
    std::pair<RS, x::errors::Error> exec(
        const freighter::Context &context,
        freighter::Finalizer<RQ, RS> *finalizer,
        RQ &req
    ) const {
        class NextImpl : public Next {
            const MiddlewareCollector &collector;
            Finalizer<RQ, RS> *finalizer;
            RQ &req;
            RS &res;
            /// @brief the position in the chain of the middleware this call runs.
            std::size_t index;

        public:
            NextImpl(
                const MiddlewareCollector &collector,
                Finalizer<RQ, RS> *finalizer,
                RQ &req,
                RS &res,
                const std::size_t index
            ):
                collector(collector),
                finalizer(finalizer),
                req(req),
                res(res),
                index(index) {}

            std::pair<Context, x::errors::Error>
            operator()(freighter::Context context) override {
                if (this->index >= this->collector.middlewares.size()) {
                    auto f_res = this->finalizer->operator()(context, this->req);
                    this->res = std::move(f_res.response);
                    return {f_res.context, f_res.error};
                }
                NextImpl next(
                    this->collector,
                    this->finalizer,
                    this->req,
                    this->res,
                    this->index + 1
                );
                return this->collector.middlewares[this->index]->operator()(
                    context,
                    next
                );
            }
        };
        RS res{};
        NextImpl next(*this, finalizer, req, res, 0);
        auto err = next(context).second;
        return {std::move(res), err};
    }
};

/// @brief the options of one unary request.
struct SendOptions {
    /// @brief the time after which the transport gives up on the request. Unset means
    /// the request waits as long as the transport allows.
    std::optional<std::chrono::system_clock::time_point> deadline;
    /// @brief lets another thread end the request. Null leaves the request to the
    /// canceler of the transport, if it has one.
    std::shared_ptr<Canceler> canceler;
    /// @brief the context params the request starts with, ahead of any middleware.
    std::unordered_map<std::string, std::string> params;
};

/// @brief The client side interface for a simple request-response transport between
/// two entities.
/// @tparam RS the expected response type.
/// @tparam RQ the request type.
template<typename RQ, typename RS>
class UnaryClient {
public:
    /// @brief binds the middleware to the given transport. Middleware is executed
    /// in the order it is added i.e. the last middleware added will be executed as
    /// the final middleware before the request is sent.
    virtual void use(std::shared_ptr<Middleware> middleware) = 0;

    /// @brief sends the request to the target with opts and blocks until a response is
    /// received. A request with a deadline returns TIMEOUT when the target does not
    /// answer before it, and a request that opts.canceler cancels returns
    /// x::errors::CANCELLED. A transport with no deadlines, such as a fake in a test,
    /// ignores the deadline, and a transport that cannot end a request in flight fails
    /// it only when the canceler cancelled before the send.
    /// @returns the response and an error.
    virtual std::pair<RS, x::errors::Error>
    send_with(const std::string &target, RQ &request, const SendOptions &opts) = 0;

    /// @brief sends the request to the target and blocks until a response is received.
    /// @returns the response and an error.
    std::pair<RS, x::errors::Error> send(const std::string &target, RQ &request) {
        return this->send_with(target, request, SendOptions{});
    }

    /// @brief sends the request to the target, and gives up at deadline.
    /// @see send_with.
    std::pair<RS, x::errors::Error> send_until(
        const std::string &target,
        RQ &request,
        const std::chrono::system_clock::time_point deadline
    ) {
        return this->send_with(target, request, SendOptions{.deadline = deadline});
    }

    /// @brief sends the request as send does, and lets canceler end it. A request whose
    /// canceler cancelled before the send returns x::errors::CANCELLED unsent.
    /// @see send_with.
    std::pair<RS, x::errors::Error> send_cancellable(
        const std::string &target,
        RQ &request,
        const std::shared_ptr<Canceler> &canceler
    ) {
        if (canceler != nullptr && canceler->is_cancelled())
            return {RS(), x::errors::CANCELLED};
        return this->send_with(target, request, SendOptions{.canceler = canceler});
    }

    virtual ~UnaryClient() = default;
};

/// @brief An interface for a bidirectional stream between two entities.
/// @tparam RS the expected response type.
/// @tparam RQ the request type.
template<typename RQ, typename RS>
class Stream {
public:
    /// @brief Receives a response from the stream. It's not safe to call receive
    /// concurrently with itself.
    /// @returns a pair containing the response and an error.
    virtual std::pair<RS, x::errors::Error> receive() = 0;

    /// @brief reads a response like receive, but leaves an ended stream unfinished, so
    /// the next receive finishes it and returns its error. It may run on a second
    /// thread while send and close_send run, but never with receive.
    /// @returns false once the stream has ended.
    virtual bool read(RS &res) = 0;

    /// @brief Sends a request to the stream. It is not safe to call send
    /// concurrently with itself or close_send.
    /// @param request - the request to send.
    virtual x::errors::Error send(RQ &request) const = 0;

    /// @brief Closes the sending end of the stream, signaling to the server that no
    /// more requests will be sent, and (if desired) allowing the server to close
    /// the receiving end of the stream.
    virtual void close_send() = 0;

    /// @brief ends the stream at once, so a blocked send, receive, or close returns an
    /// error. Safe to call from any thread, concurrently with any other call.
    virtual void cancel() = 0;

    virtual ~Stream() = default;
};

/// @brief The client side interface for opening bidirectional streams between two
/// entities.
template<typename RQ, typename RS>
class StreamClient {
public:
    /// @brief binds the middleware to the given transport. Middleware is executed
    /// in the order it is added i.e. the last middleware added will be executed as
    /// the final middleware before the stream is opened.
    virtual void use(std::shared_ptr<Middleware> middleware) = 0;

    /// @brief Opens a stream to the given target.
    /// @see Stream.
    /// @param target the target to open the stream to.
    /// @returns a pointer to an object implementing the Stream interface.
    virtual std::pair<std::unique_ptr<Stream<RQ, RS>>, x::errors::Error>
    stream(const std::string &target) = 0;

    /// @brief opens a stream as stream does, and lets canceler end it at any point in
    /// its life. A cancelled open returns x::errors::CANCELLED, and a cancelled stream
    /// fails its receive with x::errors::CANCELLED. A transport that cannot end a
    /// stream fails the open only when canceler cancelled before it.
    /// @param canceler ends the stream from another thread. Null leaves the stream
    /// to the canceler of the transport, if it has one.
    virtual std::pair<std::unique_ptr<Stream<RQ, RS>>, x::errors::Error>
    stream_cancellable(
        const std::string &target,
        const std::shared_ptr<Canceler> &canceler
    ) {
        if (canceler != nullptr && canceler->is_cancelled())
            return {nullptr, x::errors::CANCELLED};
        return this->stream(target);
    }

    virtual ~StreamClient() = default;
};
}
