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
#include <condition_variable>
#include <cstddef>
#include <cstdlib>
#include <deque>
#include <memory>
#include <mutex>
#include <optional>
#include <utility>
#include <vector>

#include "grpc/grpc.h"
#include "grpcpp/channel.h"
#include "grpcpp/client_context.h"
#include "grpcpp/security/credentials.h"
#include "grpcpp/support/client_callback.h"

#include "freighter/cpp/freighter.h"
#include "x/cpp/fs/fs.h"

namespace freighter::grpc {
namespace priv {
const std::string PROTOCOL = "grpc";
const std::string ERROR_KEY = "error";
/// @brief the gRPC environment variable naming a PEM file of trust anchors.
const std::string ROOTS_FILE_ENV = "GRPC_DEFAULT_SSL_ROOTS_FILE_PATH";

/// @brief converts a ::grpc::Status to a x::errors::Error. A type---data message from
/// the Core keeps its type. Any other message becomes the data of the Freighter error
/// for the status code.
inline x::errors::Error err_from_status(const ::grpc::Status &status) {
    if (status.ok()) return x::errors::NIL;
    const auto &msg = status.error_message();
    if (msg.contains("---")) return x::errors::Error(msg);
    switch (status.error_code()) {
        case ::grpc::StatusCode::UNAVAILABLE:
            return {UNREACHABLE, msg};
        case ::grpc::StatusCode::DEADLINE_EXCEEDED:
            return {TIMEOUT, msg};
        case ::grpc::StatusCode::CANCELLED:
            return {CANCELLED, msg};
        case ::grpc::StatusCode::INTERNAL:
            return {TRANSPORT, msg};
        case ::grpc::StatusCode::RESOURCE_EXHAUSTED:
            return {RESOURCE_EXHAUSTED, msg};
        default:
            return {UNKNOWN, msg};
    }
}
}

/// @brief builds TLS credentials that verify the server against the trust anchors in a
/// PEM file. A leaf certificate can be its own anchor.
/// @param ca_cert the path to the PEM file. When empty, the credentials use the file
/// named by GRPC_DEFAULT_SSL_ROOTS_FILE_PATH, or the system trust store when that is
/// unset.
/// @returns the credentials, or an error when the file at ca_cert cannot be read or
/// holds no certificates.
inline std::pair<std::shared_ptr<::grpc::ChannelCredentials>, x::errors::Error>
ssl_credentials(const std::string &ca_cert) {
    // Both files go in as explicit roots, because gRPC allows a leaf certificate as
    // the anchor only there, not in the store it builds from the variable.
    ::grpc::SslCredentialsOptions opts;
    if (!ca_cert.empty()) {
        auto [roots, err] = x::fs::read_file(ca_cert);
        if (err) return {nullptr, err};
        // gRPC reads empty roots as the system trust store.
        if (roots.find_first_not_of(" \t\r\n") == std::string::npos)
            return {
                nullptr,
                x::errors::Error(
                    x::errors::VALIDATION,
                    "the CA certificate file " + ca_cert + " is empty"
                )
            };
        opts.pem_root_certs = std::move(roots);
    } else if (
        const char *path = std::getenv(priv::ROOTS_FILE_ENV.c_str()); path != nullptr
    )
        if (auto [roots, err] = x::fs::read_file(path); !err)
            opts.pem_root_certs = std::move(roots);
    return {::grpc::SslCredentials(opts), x::errors::NIL};
}

/// @brief how a channel finds a server that stops answering while calls run.
struct Keepalive {
    /// @brief how long the channel gets no bytes from the server before it pings. A
    /// Core closes a connection that pings more often than every five seconds.
    std::chrono::milliseconds time = std::chrono::seconds(10);
    /// @brief how long the channel waits for the answer to any ping, a keepalive ping
    /// or a flow control ping, before it closes the connection, which fails its calls
    /// with UNREACHABLE. With time, it finds a silent network loss in about 30 s. A
    /// ping waits behind queued data, so a slow uplink needs this margin.
    std::chrono::milliseconds timeout = std::chrono::seconds(20);
};

/// @brief the default Pool::unary_timeout.
const std::chrono::milliseconds UNARY_TIMEOUT = std::chrono::seconds(60);

class Pool {
    std::mutex mu;
    /// @brief A map of channels to targets.
    std::unordered_map<std::string, std::shared_ptr<::grpc::Channel>> channels;
    /// @brief gRPC credentials to provide when connecting to a target.
    std::shared_ptr<::grpc::ChannelCredentials> credentials;
    /// @brief the error that every call fails with, when the pool has no credentials.
    x::errors::Error err;
    Keepalive keepalive;

public:
    /// @brief how long a unary call waits for its response when its context sets no
    /// deadline. Each attempt of a retried call gets the full time.
    const std::chrono::milliseconds unary_timeout = UNARY_TIMEOUT;

    /// @brief instantiates a gRPC pool that connects with the provided credentials.
    explicit Pool(
        const std::shared_ptr<::grpc::ChannelCredentials> &credentials =
            ::grpc::InsecureChannelCredentials(),
        const Keepalive keepalive = {},
        const std::chrono::milliseconds unary_timeout = UNARY_TIMEOUT
    ):
        credentials(credentials), keepalive(keepalive), unary_timeout(unary_timeout) {}

    /// @brief instantiates a gRPC pool that fails every call with err. Use it when
    /// building the credentials fails.
    explicit Pool(const x::errors::Error &err): err(err) {}

    /// @brief returns the number of channels in the pool.
    size_t size() {
        std::lock_guard lock(this->mu);
        return this->channels.size();
    }

    /// @brief Get a channel for a given target.
    /// @param target The target to connect to.
    /// @returns A channel to the target, or the error the pool was built with.
    std::pair<std::shared_ptr<::grpc::Channel>, x::errors::Error>
    get_channel(const x::url::URL &target) {
        if (this->err) return {nullptr, this->err};
        std::lock_guard lock(this->mu);
        const auto host_addr = target.host_address();
        const auto it = this->channels.find(host_addr);
        if (it != this->channels.end()) {
            auto channel = it->second;
            if (channel->GetState(true) == GRPC_CHANNEL_TRANSIENT_FAILURE)
                this->channels.erase(host_addr);
            else
                return {channel, x::errors::NIL};
        }
        ::grpc::ChannelArguments args;
        args.SetInt(
            GRPC_ARG_KEEPALIVE_TIME_MS,
            static_cast<int>(this->keepalive.time.count())
        );
        args.SetInt(
            GRPC_ARG_KEEPALIVE_TIMEOUT_MS,
            static_cast<int>(this->keepalive.timeout.count())
        );
        // gRPC times out a keepalive ping with its ping timeout, which has no public
        // name.
        args.SetInt(
            "grpc.http2.ping_timeout_ms",
            static_cast<int>(this->keepalive.timeout.count())
        );
        // A stream that only receives sends no data, so its keepalive pings must not
        // wait for a budget of pings without data.
        args.SetInt(GRPC_ARG_HTTP2_MAX_PINGS_WITHOUT_DATA, 0);
        auto channel = CreateCustomChannel(host_addr, this->credentials, args);
        this->channels[host_addr] = channel;
        return {channel, x::errors::NIL};
    }
};

/// @brief An implementation of UnaryClient that uses gRPC as the backing transport.
/// Safe to be shared between threads.
/// @implements UnaryClient
/// @see UnaryClient
template<typename RQ, typename RS, typename RPC>
class UnaryClient final : public freighter::UnaryClient<RQ, RS>, Finalizer<RQ, RS> {
    /// Middleware collector.
    MiddlewareCollector<RQ, RS> mw;
    /// Pool to pool connections across clients.
    const std::shared_ptr<Pool> pool;
    /// Base target for all requests.
    const x::url::URL base_target;

public:
    UnaryClient(const std::shared_ptr<Pool> &pool, const std::string &base_target):
        pool(pool), base_target(x::url::URL(base_target)) {}

    explicit UnaryClient(const std::shared_ptr<Pool> &pool): pool(pool) {}

    /// @brief Adds a middleware to the chain.
    /// @implements UnaryClient::use
    void use(const std::shared_ptr<Middleware> middleware) override {
        this->mw.use(middleware);
    }

    /// @brief Interface for unary send.
    /// @param target
    /// @param request Should be of a generated proto message type.
    /// @returns Should be of a generated proto message type.
    std::pair<RS, x::errors::Error>
    send(const std::string &target, RQ &request) override {
        return this->send_cancellable(target, request, nullptr);
    }

    std::pair<RS, x::errors::Error> send_cancellable(
        const std::string &target,
        RQ &request,
        const std::shared_ptr<Canceler> &canceler
    ) override {
        Context ctx(priv::PROTOCOL, this->base_target.child(target), UNARY);
        ctx.canceler = canceler;
        return mw.exec(ctx, this, request);
    }

    /// @implements UnaryClient::send_until
    std::pair<RS, x::errors::Error> send_until(
        const std::string &target,
        RQ &request,
        const std::chrono::system_clock::time_point deadline
    ) override {
        Context ctx(priv::PROTOCOL, this->base_target.child(target), UNARY);
        ctx.deadline = deadline;
        return mw.exec(ctx, this, request);
    }

    /// @brief the finalizer that executes the request.
    FinalizerReturn<RS> operator()(Context req_ctx, RQ &req) override {
        // Set outbound metadata.
        ::grpc::ClientContext grpc_ctx;
        for (const auto &[k, v]: req_ctx.params)
            grpc_ctx.AddMetadata(k, v);
        grpc_ctx.set_deadline(req_ctx.deadline.value_or(
            std::chrono::system_clock::now() + this->pool->unary_timeout
        ));

        auto res = RS();
        auto res_ctx = Context(req_ctx.protocol, req_ctx.target, UNARY);
        auto [channel, ch_err] = this->pool->get_channel(req_ctx.target);
        if (ch_err) return {res_ctx, ch_err, res};
        auto stub = RPC::NewStub(channel);

        const auto &canceler = req_ctx.canceler;
        std::optional<Canceler::Hold> held;
        if (canceler != nullptr) {
            held = canceler->hold([&grpc_ctx] { grpc_ctx.TryCancel(); });
            if (!held.has_value()) return {res_ctx, x::errors::CANCELLED, res};
        }
        const auto stat = stub->Exec(&grpc_ctx, req, &res);
        held.reset();
        if (stat.error_code() == ::grpc::StatusCode::CANCELLED && canceler != nullptr &&
            canceler->is_cancelled())
            return {res_ctx, x::errors::CANCELLED, res};
        if (!stat.ok()) return {res_ctx, priv::err_from_status(stat), res};

        // Set inbound metadata.
        for (const auto &[k, v]: grpc_ctx.GetServerInitialMetadata())
            res_ctx.set(
                std::string(k.data(), k.size()),
                std::string(v.data(), v.size())
            );
        return {res_ctx, x::errors::NIL, std::move(res)};
    }
};

/// @brief the most sends that a stream holds before a send waits.
constexpr size_t MAX_QUEUED_SENDS = 16;

/// @brief Freighter stream object. It runs on the gRPC callback API. A send with none
/// in flight starts the write on the calling thread. Later sends wait in a queue that
/// gRPC drains, so a send never waits for the transport unless the queue is full.
template<typename RQ, typename RS, typename RPC>
class Stream final
    : public freighter::Stream<RQ, RS>,
      Finalizer<std::nullptr_t, std::unique_ptr<freighter::Stream<RQ, RS>>> {
    /// @brief receives the gRPC callbacks and holds what they change, under mu.
    class Reactor final : public ::grpc::ClientBidiReactor<RQ, RS> {
    public:
        std::mutex mu;
        std::condition_variable cv;
        /// @brief the request that gRPC writes, which must live until OnWriteDone.
        RQ sending;
        /// @brief the requests that wait for sending, oldest first.
        std::deque<RQ> queued;
        /// @brief requests sent while others waited in queued, which give their memory
        /// back to the sends that queue.
        std::vector<RQ> spare;
        /// @brief the response of the read in flight.
        RS read;
        bool writing = false;
        /// @brief true while a send waits for room in queued.
        bool send_waiting = false;
        bool reading = false;
        bool read_ok = false;
        /// @brief true once a write fails, or the call fails before it starts.
        bool broken = false;
        bool metadata = false;
        bool done = false;
        ::grpc::Status status;

        void OnReadInitialMetadataDone(const bool ok) override {
            std::lock_guard lock(this->mu);
            this->metadata = true;
            if (!ok) this->broken = true;
            this->cv.notify_all();
        }

        void OnWriteDone(const bool ok) override {
            std::unique_lock lock(this->mu);
            if (!ok) {
                this->broken = true;
                this->writing = false;
                this->cv.notify_all();
                return;
            }
            // Keeps the sent request in sending, which the next send gives back.
            if (this->queued.empty()) {
                this->writing = false;
                this->cv.notify_all();
                return;
            }
            if (this->spare.size() < MAX_QUEUED_SENDS)
                this->spare.push_back(std::move(this->sending));
            this->sending = std::move(this->queued.front());
            this->queued.pop_front();
            if (this->send_waiting) this->cv.notify_all();
            lock.unlock();
            this->StartWrite(&this->sending);
        }

        void OnReadDone(const bool ok) override {
            std::lock_guard lock(this->mu);
            this->reading = false;
            this->read_ok = ok;
            this->cv.notify_all();
        }

        // Notifies under the lock, so ~Stream cannot destroy cv before it returns.
        void OnDone(const ::grpc::Status &s) override {
            std::lock_guard lock(this->mu);
            this->status = s;
            this->done = true;
            this->cv.notify_all();
        }
    };

    MiddlewareCollector<std::nullptr_t, std::unique_ptr<freighter::Stream<RQ, RS>>> mw;
    /// gRPC requires us to keep the context around so the stream doesn't die.
    ::grpc::ClientContext grpc_ctx;
    /// @brief the RPC stub used to instantiate the connection.
    const std::unique_ptr<typename RPC::Stub> stub;
    std::shared_ptr<Canceler> canceler;
    /// @brief declared after grpc_ctx, so it destroys before grpc_ctx.
    mutable Reactor reactor;
    /// @brief declared after grpc_ctx, so it releases before grpc_ctx is destroyed.
    std::optional<Canceler::Hold> held;

    /// @brief true once the call starts.
    bool started = false;
    /// @brief true once the stream lets the call end, after which it starts no more
    /// operations. Changed only under reactor.mu.
    bool released = false;
    /// @brief set to true when the stream is closed.
    bool closed = false;
    /// @brief the error that the stream closed with.
    x::errors::Error close_err = x::errors::NIL;
    /// @brief set to true on the first call to close_send.
    bool writes_done_called = false;

    [[nodiscard]] bool cancelled() const {
        return this->canceler != nullptr && this->canceler->is_cancelled();
    }

    /// @brief lets the call end, and waits until it does.
    void finish() {
        std::unique_lock lock(this->reactor.mu);
        if (!this->started) return;
        if (!this->released) {
            this->released = true;
            lock.unlock();
            this->reactor.RemoveHold();
            lock.lock();
        }
        this->reactor.cv.wait(lock, [this] { return this->reactor.done; });
    }

    /// @brief starts writing request, or queues it behind the write in flight.
    /// Requires lock on reactor.mu, and may give it up.
    /// @returns a sent request, or an empty one, for the caller to refill.
    std::pair<RQ, x::errors::Error>
    enqueue(std::unique_lock<std::mutex> &lock, RQ &&request) const {
        auto &r = this->reactor;
        if (r.broken || this->released) return {std::move(request), STREAM_CLOSED};
        RQ spent;
        if (r.writing) {
            if (!r.spare.empty()) {
                spent = std::move(r.spare.back());
                r.spare.pop_back();
            }
            r.queued.push_back(std::move(request));
            return {std::move(spent), x::errors::NIL};
        }
        spent = std::move(r.sending);
        r.sending = std::move(request);
        r.writing = true;
        lock.unlock();
        r.StartWrite(&r.sending);
        return {std::move(spent), x::errors::NIL};
    }

public:
    Stream(
        const std::shared_ptr<::grpc::Channel> &ch,
        const MiddlewareCollector<
            std::nullptr_t,
            std::unique_ptr<freighter::Stream<RQ, RS>>> &mw,
        const std::shared_ptr<Canceler> &canceler
    ):
        mw(mw), stub(RPC::NewStub(ch)), canceler(canceler) {}

    Stream(const Stream &) = delete;
    Stream &operator=(const Stream &) = delete;

    ~Stream() override {
        if (!this->started) return;
        this->grpc_ctx.TryCancel();
        this->finish();
    }

    /// @brief starts the call and waits for the server's initial metadata.
    /// @returns x::errors::CANCELLED if the canceler cancels before the server answers.
    x::errors::Error open(const Context &req_ctx, Context &res_ctx) {
        if (this->canceler != nullptr) {
            this->held = this->canceler->hold([this] { this->grpc_ctx.TryCancel(); });
            if (!this->held.has_value()) return x::errors::CANCELLED;
        }
        for (const auto &[k, v]: req_ctx.params)
            this->grpc_ctx.AddMetadata(k, v);
        this->stub->async()->Exec(&this->grpc_ctx, &this->reactor);
        // Holds the call open, so the stream can start operations from its own
        // threads until finish lets it end.
        this->reactor.AddHold();
        this->reactor.StartCall();
        this->started = true;
        {
            std::unique_lock lock(this->reactor.mu);
            this->reactor.cv.wait(lock, [this] { return this->reactor.metadata; });
        }
        if (this->cancelled()) return x::errors::CANCELLED;
        for (const auto &[k, v]: this->grpc_ctx.GetServerInitialMetadata())
            res_ctx.set(
                std::string(k.data(), k.size()),
                std::string(v.data(), v.size())
            );
        return x::errors::NIL;
    }

    /// @brief implements Stream::send.
    std::pair<RQ, x::errors::Error> send(RQ &&request) const override {
        std::unique_lock lock(this->reactor.mu);
        this->reactor.send_waiting = true;
        this->reactor.cv.wait(lock, [this] {
            return this->reactor.broken ||
                   this->reactor.queued.size() < MAX_QUEUED_SENDS;
        });
        this->reactor.send_waiting = false;
        return this->enqueue(lock, std::move(request));
    }

    /// @brief implements Stream::try_send.
    std::pair<RQ, x::errors::Error> try_send(RQ &&request) const override {
        std::unique_lock lock(this->reactor.mu);
        if (!this->reactor.broken && !this->released &&
            this->reactor.queued.size() >= MAX_QUEUED_SENDS)
            return {std::move(request), STREAM_FULL};
        return this->enqueue(lock, std::move(request));
    }

    /// @brief implements Stream::receive.
    std::pair<RS, x::errors::Error> receive() override {
        {
            std::unique_lock lock(this->reactor.mu);
            if (!this->released) {
                this->reactor.reading = true;
                lock.unlock();
                this->reactor.StartRead(&this->reactor.read);
                lock.lock();
                this->reactor.cv.wait(lock, [this] { return !this->reactor.reading; });
                if (this->reactor.read_ok)
                    return {std::move(this->reactor.read), x::errors::NIL};
            }
        }
        const auto ctx = Context(priv::PROTOCOL, x::url::URL(), STREAM);
        auto v = nullptr;
        const auto err = this->mw.exec(ctx, this, v).second;
        return {RS(), err};
    }

    /// @brief implements Stream::close_send. It waits for the queued sends.
    void close_send() override {
        if (this->writes_done_called) return;
        this->writes_done_called = true;
        {
            std::unique_lock lock(this->reactor.mu);
            this->reactor.cv.wait(lock, [this] { return !this->reactor.writing; });
            if (this->reactor.broken || this->released) return;
        }
        this->reactor.StartWritesDone();
    }

    FinalizerReturn<std::unique_ptr<freighter::Stream<RQ, RS>>>
    operator()(Context outbound, std::nullptr_t &_) override {
        if (this->closed) return {outbound, this->close_err};
        this->finish();
        this->closed = true;
        const auto &status = this->reactor.status;
        if (status.ok())
            this->close_err = ERR_EOF;
        else if (
            status.error_code() == ::grpc::StatusCode::CANCELLED && this->cancelled()
        )
            this->close_err = x::errors::CANCELLED;
        else
            this->close_err = priv::err_from_status(status);
        return {outbound, this->close_err, nullptr};
    }
};

/// @brief An implementation of StreamClient that uses gRPC as the backing transport.
/// Safe to be shared between threads.
/// @implements StreamClient
/// @see StreamClient
template<typename RQ, typename RS, typename RPC>
class StreamClient final
    : public freighter::StreamClient<RQ, RS>,
      Finalizer<std::nullptr_t, std::unique_ptr<freighter::Stream<RQ, RS>>> {
    /// Pool to pool connections across clients.
    const std::shared_ptr<Pool> pool;
    /// Base target for all requests.
    const x::url::URL base_target;
    /// Middleware collector.

    MiddlewareCollector<std::nullptr_t, std::unique_ptr<freighter::Stream<RQ, RS>>> mw;

public:
    StreamClient(const std::shared_ptr<Pool> &pool, const std::string &base_target):
        pool(pool), base_target(x::url::URL(base_target)) {}

    explicit StreamClient(const std::shared_ptr<Pool> &pool): pool(pool) {}

    /// @brief Adds a middleware to the chain.
    /// @implements StreamClient::use
    void use(std::shared_ptr<Middleware> middleware) override {
        this->mw.use(middleware);
    }

    /// @brief Interface for stream.
    /// @param target The server's IP.
    /// @returns A stream object, which can be used to listen to the server.
    /// NOTE: Sharing stream invocations is not thread safe. It is suggested to create
    /// one StreamClient and create a stream per thread.
    std::pair<std::unique_ptr<freighter::Stream<RQ, RS>>, x::errors::Error>
    stream(const std::string &target) override {
        return this->stream_cancellable(target, nullptr);
    }

    /// @implements StreamClient::stream_cancellable
    std::pair<std::unique_ptr<freighter::Stream<RQ, RS>>, x::errors::Error>
    stream_cancellable(
        const std::string &target,
        const std::shared_ptr<Canceler> &canceler
    ) override {
        auto ctx = Context(priv::PROTOCOL, this->base_target.child(target), STREAM);
        ctx.canceler = canceler;
        auto v = nullptr;
        auto [stream, err] = this->mw.exec(ctx, this, v);
        return {std::move(stream), err};
    }

    /// @brief the finalizer that opens the stream.
    FinalizerReturn<std::unique_ptr<freighter::Stream<RQ, RS>>>
    operator()(Context req_ctx, std::nullptr_t &_) override {
        auto res_ctx = Context(req_ctx.protocol, req_ctx.target, STREAM);
        auto [channel, ch_err] = this->pool->get_channel(req_ctx.target);
        if (ch_err) return {res_ctx, ch_err};
        auto stream = std::make_unique<Stream<RQ, RS, RPC>>(
            channel,
            this->mw,
            req_ctx.canceler
        );
        if (const auto err = stream->open(req_ctx, res_ctx)) return {res_ctx, err};
        if (res_ctx.has(priv::ERROR_KEY))
            return {res_ctx, x::errors::Error(res_ctx.get(priv::ERROR_KEY))};
        return {res_ctx, x::errors::NIL, std::move(stream)};
    }
};
}
