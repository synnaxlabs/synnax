// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

#include "google/protobuf/empty.pb.h"

#include "freighter/cpp/freighter.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "core/pkg/transport/grpc/ranger/kv/kv.pb.h"

namespace synnax::ranger::kv {
/// @brief type alias for the transport used to retrieve range-scoped key-values.
using RetrieveClient = freighter::
    UnaryClient<grpc::kv::RetrieveRequest, grpc::kv::RetrieveResponse>;

/// @brief type alias for the transport used to create range-scoped key-values.
using CreateClient = freighter::
    UnaryClient<grpc::kv::CreateRequest, grpc::kv::CreateResponse>;

/// @brief type alias for the transport used to delete range-scoped key-values.
using DeleteClient = freighter::
    UnaryClient<grpc::kv::DeleteRequest, google::protobuf::Empty>;

/// @brief a range-scoped key-value store for storing metadata and configuration
/// about a range.
class Client {
    x::uuid::UUID range_key;
    std::shared_ptr<RetrieveClient> retrieve_client;
    std::shared_ptr<CreateClient> create_client;
    std::shared_ptr<DeleteClient> delete_client;

public:
    Client() = default;

    Client(
        std::shared_ptr<RetrieveClient> retrieve_client,
        std::shared_ptr<CreateClient> create_client,
        std::shared_ptr<DeleteClient> delete_client
    ):
        retrieve_client(std::move(retrieve_client)),
        create_client(std::move(create_client)),
        delete_client(std::move(delete_client)) {}

    /// @brief gets the value of the given key.
    /// @param key - the key to get the value of.
    /// @returns a pair containing the value and an error where ok() is false if the
    /// value could not be retrieved. Use err.message() to get the error message
    /// or err.type() to get the error type.
    [[nodiscard]] std::pair<std::string, x::errors::Error>
    get(const std::string &key) const;

    /// @brief creates a pair with the given key and value.
    /// @param key - the key of the pair.
    /// @param value - the value of the pair.
    /// @returns an error where ok() is false if the pair could not be created, such
    /// as a validation error when the range has a pair with the key.
    [[nodiscard]] x::errors::Error
    create(const std::string &key, const std::string &value) const;

    /// @brief deletes the value of the given key.
    /// @param key - the key to delete the value of.
    /// @returns an error where ok() is false if the value could not be deleted.
    /// Use err.message() to get the error message or err.type() to get the error
    /// type.
    /// @note this operation is idempotent, an will not error if the key does not
    /// exist.
    [[nodiscard]] x::errors::Error del(const std::string &key) const;

    [[nodiscard]] Client scope_to_range(const x::uuid::UUID range_key_) const {
        auto c = *this;
        c.range_key = range_key_;
        return c;
    }
};
}
