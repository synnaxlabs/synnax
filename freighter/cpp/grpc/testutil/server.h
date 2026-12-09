// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <fstream>
#include <memory>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

#include <grpc/grpc.h>
#include <grpcpp/security/server_credentials.h>
#include <grpcpp/security/tls_certificate_provider.h>
#include <grpcpp/security/tls_credentials_options.h>
#include <grpcpp/server.h>
#include <grpcpp/server_builder.h>
#include <grpcpp/server_context.h>

#include "freighter/cpp/grpc/testutil/freighter/cpp/grpc/testutil/service.grpc.pb.h"

namespace freighter::grpc::testutil {
/// @brief Implements .proto generated interface Unary.
class unaryServiceImpl final : public test::UnaryMessageService::Service {
public:
    /// @brief The implementation on the server side of unary communication.
    ::grpc::Status Exec(
        ::grpc::ServerContext *context,
        const test::Message *request,
        test::Message *reply
    ) override {
        // get the key 'test' from metadata
        const auto test = context->client_metadata().find("test");
        const std::string rep("Read request: ");
        // if the test value exists, set the reply key back to the same value.
        if (test != context->client_metadata().end()) {
            context->AddInitialMetadata("test", "dog");
        }
        reply->set_payload(rep + request->payload());
        return ::grpc::Status::OK;
    }
};

class myStreamServiceImpl final : public test::StreamMessageService::Service {
    /// @brief The implementation of the server side stream.
    ::grpc::Status Exec(
        ::grpc::ServerContext *context,
        ::grpc::ServerReaderWriter<test::Message, test::Message> *stream
    ) override {
        context->AddInitialMetadata("test", "dog");
        // Echoes a requested error, as the Core does when a stream fails to open.
        const auto err = context->client_metadata().find("error");
        if (err != context->client_metadata().end())
            context->AddInitialMetadata(
                "error",
                std::string(err->second.data(), err->second.size())
            );
        stream->SendInitialMetadata();
        test::Message request;
        while (stream->Read(&request)) {
            test::Message res;
            std::string rep("Read request: ");
            res.set_payload(rep + request.payload());
            stream->Write(res);
        }

        return ::grpc::Status::OK;
    }
};

inline std::string read_file(const std::string &path) {
    std::ifstream file(path);
    std::stringstream buf;
    buf << file.rdbuf();
    return buf.str();
}

/// @brief serves the unary and stream services on a free port of 127.0.0.1 from
/// construction until destruction.
class Server {
    unaryServiceImpl unary;
    myStreamServiceImpl stream;
    std::unique_ptr<::grpc::Server> server;

public:
    /// @brief the port that the server listens on.
    std::uint16_t port = 0;
    /// @brief the 127.0.0.1:port address that the server listens on.
    std::string target;

    /// @throws std::runtime_error if the server fails to start.
    explicit Server(
        const std::shared_ptr<::grpc::ServerCredentials> &credentials =
            ::grpc::InsecureServerCredentials()
    ) {
        int port = 0;
        ::grpc::ServerBuilder builder;
        // Accepts frequent pings, so a GOAWAY for too many pings never ends a keepalive
        // spec.
        builder.AddChannelArgument(
            GRPC_ARG_HTTP2_MIN_RECV_PING_INTERVAL_WITHOUT_DATA_MS,
            0
        );
        builder.AddChannelArgument(GRPC_ARG_HTTP2_MAX_PING_STRIKES, 0);
        builder.AddListeningPort("127.0.0.1:0", credentials, &port);
        builder.RegisterService(&this->unary);
        builder.RegisterService(&this->stream);
        this->server = builder.BuildAndStart();
        if (this->server == nullptr || port == 0)
            throw std::runtime_error("failed to start the test gRPC server");
        this->port = static_cast<std::uint16_t>(port);
        this->target = "127.0.0.1:" + std::to_string(port);
    }

    ~Server() { this->server->Shutdown(); }

    Server(const Server &) = delete;
    Server &operator=(const Server &) = delete;
};

/// @brief returns TLS credentials with the PEM certificate and key at the given paths.
inline std::shared_ptr<::grpc::ServerCredentials>
tls_credentials(const std::string &cert_path, const std::string &key_path) {
    ::grpc::SslServerCredentialsOptions opts;
    opts.pem_key_cert_pairs.push_back({read_file(key_path), read_file(cert_path)});
    return ::grpc::SslServerCredentials(opts);
}

/// @brief returns TLS credentials with the PEM certificate and key at the given paths
/// that accept only the given key exchange groups.
inline std::shared_ptr<::grpc::ServerCredentials> tls_credentials(
    const std::string &cert_path,
    const std::string &key_path,
    const std::vector<grpc_tls_key_exchange_group> &groups
) {
    const auto identity = std::make_shared<
        ::grpc::experimental::InMemoryCertificateProvider>();
    if (const auto status = identity->UpdateIdentityKeyCertPair(
            std::vector<::grpc::experimental::IdentityKeyOrSignerCertPair>{
                {read_file(key_path), read_file(cert_path)}
            }
        );
        !status.ok())
        throw std::runtime_error(std::string(status.message()));
    auto opts = ::grpc::experimental::TlsServerCredentialsOptions::Create(identity);
    if (!opts.ok()) throw std::runtime_error(std::string(opts.status().message()));
    opts->set_min_tls_version(TLS1_3);
    opts->set_key_exchange_groups(groups);
    return ::grpc::experimental::TlsServerCredentials(*opts);
}

/// @brief an address that no server listens on.
const std::string UNREACHABLE_TARGET = "localhost:1";
}
