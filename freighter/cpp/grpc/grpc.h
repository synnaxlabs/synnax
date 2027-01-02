// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <cctype>
#include <chrono>
#include <cstddef>
#include <cstdlib>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "grpc/grpc.h"
#include "grpc/grpc_security_constants.h"
#include "grpcpp/channel.h"
#include "grpcpp/client_context.h"
#include "grpcpp/security/credentials.h"
#include "grpcpp/security/tls_certificate_provider.h"
#include "grpcpp/security/tls_certificate_verifier.h"
#include "grpcpp/security/tls_credentials_options.h"
#include "openssl/err.h"
#include "openssl/pem.h"
#include "openssl/x509.h"

#include "freighter/cpp/freighter.h"
#include "freighter/cpp/grpc/keepalive.h"
#include "x/cpp/fs/fs.h"

namespace freighter::grpc {
namespace priv {
inline const std::string PROTOCOL = "grpc";
inline const std::string ERROR_KEY = "error";
/// @brief the gRPC environment variable naming a PEM file of trust anchors.
inline const std::string ROOTS_FILE_ENV = "GRPC_DEFAULT_SSL_ROOTS_FILE_PATH";
/// @brief the key exchange groups that TLS credentials offer, most preferred first.
/// OpenSSL sends a key share for the first group only, so a Core that accepts only
/// MLKEM1024 asks for it in one more round trip.
inline const std::vector<grpc_tls_key_exchange_group> KEY_EXCHANGE_GROUPS = {
    GRPC_TLS_GROUP_X25519_MLKEM768,
    GRPC_TLS_GROUP_MLKEM1024,
    GRPC_TLS_GROUP_X25519,
    GRPC_TLS_GROUP_SECP256R1,
    GRPC_TLS_GROUP_SECP384R1,
};

/// @brief returns the reason OpenSSL gives for refusing the first certificate in pem
/// that it cannot read, such as " (invalid utf8string)" for a name that is not valid
/// UTF-8, or an empty string.
inline std::string pem_error(const std::string &pem) {
    ERR_clear_error();
    BIO *bio = BIO_new_mem_buf(pem.data(), static_cast<int>(pem.size()));
    while (X509 *cert = PEM_read_bio_X509(bio, nullptr, nullptr, nullptr))
        X509_free(cert);
    BIO_free(bio);
    // The first error on the queue is the cause. The others wrap it.
    const char *reason = ERR_reason_error_string(ERR_get_error());
    ERR_clear_error();
    if (reason == nullptr) return "";
    return " (" + std::string(reason) + ")";
}

/// @brief returns true when msg is the TLS error for a peer whose reply is not TLS.
/// OpenSSL reads the first bytes of such a reply as a record header, so it reports a
/// wrong version or, when the bytes hold a valid version, a record that is too long.
inline bool is_not_tls(const std::string &msg) {
    return msg.contains("wrong version number") ||
           msg.contains("WRONG_VERSION_NUMBER") ||
           msg.contains("packet length too long");
}

/// @brief adds each param of ctx to grpc_ctx as metadata. gRPC accepts only lowercase
/// metadata keys, so each key is lowercased.
inline void add_metadata(const Context &ctx, ::grpc::ClientContext &grpc_ctx) {
    for (const auto &[k, v]: ctx.params) {
        std::string key = k;
        std::ranges::transform(key, key.begin(), [](const unsigned char c) {
            return static_cast<char>(std::tolower(c));
        });
        grpc_ctx.AddMetadata(key, v);
    }
}

/// @brief converts a ::grpc::Status to a x::errors::Error. A type---data message from
/// the Core keeps its type. Any other message becomes the data of the Freighter error
/// for the status code.
inline x::errors::Error err_from_status(const ::grpc::Status &status) {
    if (status.ok()) return x::errors::NIL;
    const auto &msg = status.error_message();
    if (msg.contains("---")) return x::errors::Error(msg);
    switch (status.error_code()) {
        case ::grpc::StatusCode::UNAVAILABLE:
            if (priv::is_not_tls(msg)) return {NO_TLS, msg};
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
/// unset or names a file that does not open.
/// @returns the credentials, or an error when the file at ca_cert cannot be read or
/// holds no certificates, when the file of the variable opens but cannot be read, or
/// when the trust anchors are not valid PEM.
inline std::pair<std::shared_ptr<::grpc::ChannelCredentials>, x::errors::Error>
ssl_credentials(const std::string &ca_cert) {
    // Both files go in as explicit roots, because gRPC allows a leaf certificate as
    // the anchor only there, not in the store it builds from the variable.
    std::string roots;
    std::string roots_path = ca_cert;
    if (!ca_cert.empty()) {
        auto [contents, err] = x::fs::read_file(ca_cert);
        if (err) return {nullptr, err};
        // gRPC reads empty roots as the system trust store.
        if (contents.find_first_not_of(" \t\r\n") == std::string::npos)
            return {
                nullptr,
                x::errors::Error(
                    x::errors::VALIDATION,
                    "the CA certificate file " + ca_cert + " is empty"
                )
            };
        roots = std::move(contents);
    } else if (
        const char *path = std::getenv(priv::ROOTS_FILE_ENV.c_str()); path != nullptr
    ) {
        auto [contents, err] = x::fs::read_file(path);
        // As in gRPC, a missing file means the system trust store.
        if (err && !err.matches(x::fs::NOT_FOUND)) return {nullptr, err};
        roots = std::move(contents);
        roots_path = path;
    }
    ::grpc::experimental::TlsChannelCredentialsOptions opts;
    if (!roots.empty()) {
        auto provider = std::make_shared<
            ::grpc::experimental::InMemoryCertificateProvider>();
        auto status = provider->UpdateRoot(roots);
        if (status.ok()) status = provider->ValidateCredentials();
        if (!status.ok())
            return {
                nullptr,
                x::errors::Error(
                    x::errors::VALIDATION,
                    "the trust anchors in " + roots_path + " are not valid: " +
                        std::string(status.message()) + priv::pem_error(roots)
                )
            };
        opts.set_root_certificate_provider(provider);
    }
    opts.set_certificate_verifier(
        std::make_shared<::grpc::experimental::HostNameCertificateVerifier>()
    );
    opts.set_key_exchange_groups(priv::KEY_EXCHANGE_GROUPS);
    return {::grpc::experimental::TlsCredentials(opts), x::errors::NIL};
}

/// @brief the default Pool::unary_timeout.
inline constexpr std::chrono::milliseconds UNARY_TIMEOUT = std::chrono::seconds(60);

/// @brief the longest wait of a channel between two tries to connect, give or take 20%.
/// A call in that wait fails at once, so it must be shorter than the time between the
/// tries of a caller. The gRPC default grows to two minutes over a long outage.
inline constexpr std::chrono::milliseconds MAX_RECONNECT_BACKOFF = std::chrono::seconds(
    1
);

/// @brief the longest message in bytes that a client reads. A longer one fails its call
/// with RESOURCE_EXHAUSTED. It is about twice the largest frame that the Core sends for
/// a read: 256 MiB of samples and stamps, and one sample of up to 256 MiB.
constexpr int MAX_RECEIVE_SIZE = 1 << 30;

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
    /// @brief ends each request that has no canceler of its own. Null ends none.
    const std::shared_ptr<Canceler> canceler;

    /// @brief instantiates a gRPC pool that connects with the provided credentials.
    explicit Pool(
        const std::shared_ptr<::grpc::ChannelCredentials> &credentials =
            ::grpc::InsecureChannelCredentials(),
        const Keepalive keepalive = {},
        const std::chrono::milliseconds unary_timeout = UNARY_TIMEOUT,
        std::shared_ptr<Canceler> canceler = nullptr
    ):
        credentials(credentials),
        keepalive(keepalive),
        unary_timeout(unary_timeout),
        canceler(std::move(canceler)) {}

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
        args.SetInt(
            GRPC_ARG_MAX_RECONNECT_BACKOFF_MS,
            static_cast<int>(MAX_RECONNECT_BACKOFF.count())
        );
        args.SetMaxReceiveMessageSize(MAX_RECEIVE_SIZE);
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
    UnaryClient(const std::shared_ptr<Pool> &pool, x::url::URL base_target):
        pool(pool), base_target(std::move(base_target)) {}

    /// @throws std::invalid_argument if base_target is not a valid address.
    UnaryClient(const std::shared_ptr<Pool> &pool, const std::string &base_target):
        UnaryClient(pool, x::url::URL(base_target)) {}

    explicit UnaryClient(const std::shared_ptr<Pool> &pool): pool(pool) {}

    /// @brief Adds a middleware to the chain.
    /// @implements UnaryClient::use
    void use(const std::shared_ptr<Middleware> middleware) override {
        this->mw.use(middleware);
    }

    /// @implements UnaryClient::send_with
    std::pair<RS, x::errors::Error> send_with(
        const std::string &target,
        RQ &request,
        const SendOptions &opts
    ) override {
        auto [url, err] = this->base_target.child(target);
        if (err) return {RS(), err};
        Context ctx(priv::PROTOCOL, url, UNARY);
        ctx.deadline = opts.deadline;
        ctx.canceler = opts.canceler != nullptr ? opts.canceler : this->pool->canceler;
        for (const auto &[k, v]: opts.params)
            ctx.set(k, v);
        return mw.exec(ctx, this, request);
    }

    /// @brief the finalizer that executes the request.
    FinalizerReturn<RS> operator()(Context req_ctx, RQ &req) override {
        // Set outbound metadata.
        ::grpc::ClientContext grpc_ctx;
        priv::add_metadata(req_ctx, grpc_ctx);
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

/// @brief Freighter stream object.
template<typename RQ, typename RS, typename RPC>
class Stream final
    : public freighter::Stream<RQ, RS>,
      Finalizer<std::nullptr_t, std::unique_ptr<freighter::Stream<RQ, RS>>> {

    MiddlewareCollector<std::nullptr_t, std::unique_ptr<freighter::Stream<RQ, RS>>> mw;

    /// @brief the underlying gRPC stream.
    std::unique_ptr<::grpc::ClientReaderWriter<RQ, RS>> stream;
    /// gRPC requires us to keep the context around so the stream doesn't die.
    ::grpc::ClientContext grpc_ctx;
    /// @brief the RPC stub used to instantiate the connection.
    const std::unique_ptr<typename RPC::Stub> stub;
    /// @brief stored to check connection state.
    std::shared_ptr<::grpc::Channel> channel;
    std::shared_ptr<Canceler> canceler;
    /// @brief declared after grpc_ctx, so it releases before grpc_ctx is destroyed.
    std::optional<Canceler::Hold> held;

    /// @brief set to true when the stream is closed.
    bool closed = false;
    /// @brief the error that the stream closed with.
    x::errors::Error close_err = x::errors::NIL;
    /// @brief set to true on the first call to close_send.
    bool writes_done_called = false;
    /// @brief set to true once Read returns false.
    bool read_done = false;

    [[nodiscard]] bool cancelled() const {
        return this->canceler != nullptr && this->canceler->is_cancelled();
    }

public:
    Stream(
        std::shared_ptr<::grpc::Channel> ch,
        const MiddlewareCollector<
            std::nullptr_t,
            std::unique_ptr<freighter::Stream<RQ, RS>>> &mw,
        const std::shared_ptr<Canceler> &canceler
    ):
        mw(mw), stub(RPC::NewStub(ch)), channel(std::move(ch)), canceler(canceler) {}

    /// @brief starts the call and waits for the server's initial metadata.
    /// @returns x::errors::CANCELLED if the canceler cancels before the server answers.
    x::errors::Error open(const Context &req_ctx, Context &res_ctx) {
        if (this->canceler != nullptr) {
            this->held = this->canceler->hold([this] { this->grpc_ctx.TryCancel(); });
            if (!this->held.has_value()) return x::errors::CANCELLED;
        }
        priv::add_metadata(req_ctx, this->grpc_ctx);
        this->stream = this->stub->Exec(&this->grpc_ctx);
        this->stream->WaitForInitialMetadata();
        if (this->cancelled()) return x::errors::CANCELLED;
        for (const auto &[k, v]: this->grpc_ctx.GetServerInitialMetadata())
            res_ctx.set(
                std::string(k.data(), k.size()),
                std::string(v.data(), v.size())
            );
        return x::errors::NIL;
    }

    /// @brief implements Stream::send.
    x::errors::Error send(RQ &request) const override {
        if (this->stream->Write(request)) return x::errors::NIL;
        return STREAM_CLOSED;
    }

    /// @brief implements Stream::receive.
    std::pair<RS, x::errors::Error> receive() override {
        RS res;
        if (this->read(res)) return {std::move(res), x::errors::NIL};
        const auto ctx = Context(priv::PROTOCOL, x::url::URL(), STREAM);
        auto v = nullptr;
        const auto err = this->mw.exec(ctx, this, v).second;
        return {std::move(res), err};
    }

    /// @brief implements Stream::read.
    bool read(RS &res) override {
        if (!this->read_done) this->read_done = !this->stream->Read(&res);
        return !this->read_done;
    }

    /// @brief implements Stream::close_send.
    void close_send() override {
        if (this->writes_done_called) return;
        this->writes_done_called = true;
        auto state = this->channel->GetState(false);
        if (state == GRPC_CHANNEL_SHUTDOWN || state == GRPC_CHANNEL_TRANSIENT_FAILURE)
            return;
        this->stream->WritesDone();
    }

    /// @brief implements Stream::cancel.
    void cancel() override { this->grpc_ctx.TryCancel(); }

    FinalizerReturn<std::unique_ptr<freighter::Stream<RQ, RS>>>
    operator()(Context outbound, std::nullptr_t &_) override {
        if (this->closed) return {outbound, this->close_err};
        const ::grpc::Status status = this->stream->Finish();
        this->closed = true;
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
    StreamClient(const std::shared_ptr<Pool> &pool, x::url::URL base_target):
        pool(pool), base_target(std::move(base_target)) {}

    /// @throws std::invalid_argument if base_target is not a valid address.
    StreamClient(const std::shared_ptr<Pool> &pool, const std::string &base_target):
        StreamClient(pool, x::url::URL(base_target)) {}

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
        auto [url, url_err] = this->base_target.child(target);
        if (url_err) return {nullptr, url_err};
        auto ctx = Context(priv::PROTOCOL, url, STREAM);
        ctx.canceler = canceler != nullptr ? canceler : this->pool->canceler;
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
