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
#include <variant>
#include <vector>

#include "client/cpp/auth/apikey/json.gen.h"
#include "client/cpp/auth/apikey/types.gen.h"
#include "client/cpp/resource/id.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

namespace google::protobuf {
class Empty;
}

namespace grpc::auth {
class APIKey;
class APIKeyCreateRequest;
class APIKeyCreateResponse;
class APIKeyDeleteRequest;
class APIKeyRetrieveRequest;
class APIKeyRetrieveResponse;
class APIKeyRotateRequest;
}

namespace synnax::auth::apikey {
/// @brief transport that creates API keys.
using CreateClient = freighter::
    UnaryClient<grpc::auth::APIKeyCreateRequest, grpc::auth::APIKeyCreateResponse>;
/// @brief transport that lists API keys.
using RetrieveClient = freighter::
    UnaryClient<grpc::auth::APIKeyRetrieveRequest, grpc::auth::APIKeyRetrieveResponse>;
/// @brief transport that deletes API keys.
using DeleteClient = freighter::
    UnaryClient<grpc::auth::APIKeyDeleteRequest, google::protobuf::Empty>;
/// @brief transport that rotates the API key of the caller's session.
using RotateClient = freighter::
    UnaryClient<grpc::auth::APIKeyRotateRequest, grpc::auth::APIKeyCreateResponse>;

/// @brief returns the API key in a gRPC message. Returns an error when its key is not
/// a UUID.
std::pair<APIKey, x::errors::Error> from_pb(const grpc::auth::APIKey &pb);

/// @brief asks for the longest expiry the Core allows: its maximum key lifetime from
/// now, or never when it sets no maximum.
struct LongestExpiry {};

/// @brief when a new key stops logging in: the longest the Core allows, a lifetime from
/// when the Core creates it, or a fixed time.
using Expiry = std::variant<LongestExpiry, x::telem::TimeSpan, x::telem::Timestamp>;

/// @brief an API key just created, with the token that holds its secret.
struct New {
    /// @brief the token to log in with. It is the only copy of the key's secret.
    std::string token;
    /// @brief the stored key.
    APIKey key;
};

/// @brief returns the API key and its token in a gRPC create or rotate response.
std::pair<New, x::errors::Error>
new_from_pb(const grpc::auth::APIKeyCreateResponse &res);

/// @brief creates, lists, and deletes API keys.
class Client {
    std::unique_ptr<CreateClient> create_client;
    std::unique_ptr<RetrieveClient> retrieve_client;
    std::unique_ptr<DeleteClient> delete_client;

public:
    Client(
        std::unique_ptr<CreateClient> create_client,
        std::unique_ptr<RetrieveClient> retrieve_client,
        std::unique_ptr<DeleteClient> delete_client
    );

    /// @brief creates an API key for the subject, or for the caller when the subject
    /// is empty. Returns a validation error when the name is empty or has whitespace at
    /// an end, a lifetime is not positive, a time is not in the future, or either is
    /// past the Core's limit.
    [[nodiscard]] std::pair<New, x::errors::Error> create(
        const std::string &name,
        const resource::ID &subject = {},
        const Expiry &expiry = LongestExpiry{}
    ) const;

    /// @brief lists the caller's API keys, or those of the given subjects when the
    /// caller may retrieve them.
    [[nodiscard]] std::pair<std::vector<APIKey>, x::errors::Error>
    retrieve(const std::vector<resource::ID> &subjects = {}) const;

    /// @brief deletes API keys and ends their sessions. Unknown keys are ignored.
    [[nodiscard]] x::errors::Error del(const std::vector<Key> &keys) const;
};
}
