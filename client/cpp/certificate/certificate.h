// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/certificate/json.gen.h"
#include "client/cpp/certificate/types.gen.h"
#include "client/cpp/secret/json.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/json.gen.h"

namespace api::certificate::pb {
class RetrieveRequest;
class RetrieveResponse;
}

namespace google::protobuf {
class Empty;
}

namespace grpc::certificate {
class CreateRequest;
class CreateResponse;
class DeleteRequest;
class DispatchRequest;
class RefreshRequest;
}

namespace synnax::certificate {
/// @brief Freighter retrieve transport.
using RetrieveClient = freighter::UnaryClient<
    ::api::certificate::pb::RetrieveRequest,
    ::api::certificate::pb::RetrieveResponse>;

/// @brief Freighter create transport.
using CreateClient = freighter::
    UnaryClient<grpc::certificate::CreateRequest, grpc::certificate::CreateResponse>;

/// @brief Freighter dispatch transport.
using DispatchClient = freighter::
    UnaryClient<grpc::certificate::DispatchRequest, google::protobuf::Empty>;

/// @brief Freighter refresh transport.
using RefreshClient = freighter::
    UnaryClient<grpc::certificate::RefreshRequest, google::protobuf::Empty>;

/// @brief Freighter delete transport.
using DeleteClient = freighter::
    UnaryClient<grpc::certificate::DeleteRequest, google::protobuf::Empty>;

/// @brief the options of Client::create.
struct CreateOptions {
    /// @brief whether a certificate whose name is taken gets the first free number,
    /// such as "Plant CA (1)". Without it, a taken name is a VALIDATION error.
    bool rename_if_taken = false;
};

/// @brief Client for reading and writing certificates in the Core.
class Client {
public:
    Client() = default;

    Client(
        std::shared_ptr<RetrieveClient> retrieve_client,
        std::shared_ptr<CreateClient> create_client,
        std::shared_ptr<RefreshClient> refresh_client,
        std::shared_ptr<DispatchClient> dispatch_client,
        std::shared_ptr<DeleteClient> delete_client
    );

    /// @brief retrieves the certificate with the given key.
    /// @returns the certificate, and an error that matches NOT_FOUND when no
    /// certificate has the key.
    [[nodiscard]] std::pair<Certificate, x::errors::Error>
    retrieve(const Key &key) const;

    /// @brief retrieves the certificates that where selects.
    /// @param where the filter that the certificates match. An empty filter matches
    /// all certificates.
    /// @param options the options of the retrieve.
    [[nodiscard]] std::pair<std::vector<Certificate>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief creates the certificate. The Core reads the details of a stored
    /// certificate from its PEM.
    /// @param certificate the certificate to create. On success, it holds the created
    /// certificate, with its key and details.
    /// @param private_key_pem the PEM private key of a stored certificate, which the
    /// Core saves as a secret that the certificate uses. Empty for none.
    /// @param options the options of the create.
    /// @returns an error that matches VALIDATION when a certificate with the key or
    /// the name exists.
    [[nodiscard]] x::errors::Error create(
        Certificate &certificate,
        const std::string &private_key_pem = "",
        const CreateOptions &options = {}
    ) const;

    /// @brief renames the certificate with the given key, and the secret of its
    /// private key.
    /// @param key the key of the certificate to rename.
    /// @param name the new name of the certificate.
    [[nodiscard]] x::errors::Error
    rename(const Key &key, const std::string &name) const;

    /// @brief saves the details that the calling rack read from the files of a file
    /// certificate. Only the rack that the certificate names may call it.
    [[nodiscard]] x::errors::Error
    refresh(const Key &key, const Details &details) const;

    /// @brief deletes the certificates with the given keys, the secrets that hold
    /// their private keys, and their expiry statuses. A rack may delete only the file
    /// certificates on it.
    [[nodiscard]] x::errors::Error del(const std::vector<Key> &keys) const;

private:
    std::shared_ptr<RetrieveClient> retrieve_client;
    std::shared_ptr<CreateClient> create_client;
    std::shared_ptr<RefreshClient> refresh_client;
    std::shared_ptr<DispatchClient> dispatch_client;
    std::shared_ptr<DeleteClient> delete_client;
};
}
