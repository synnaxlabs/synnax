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
#include <utility>
#include <vector>

#include "google/protobuf/empty.pb.h"

#include "client/cpp/connection/versions.h"
#include "client/cpp/opcua/server/actions.gen.h"
#include "client/cpp/opcua/server/json.gen.h"
#include "client/cpp/opcua/server/types.gen.h"
#include "client/cpp/status/json.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"

#include "core/pkg/api/opcua/server/pb/opcua_server.pb.h"
#include "core/pkg/transport/grpc/opcua/server/server.pb.h"

namespace synnax::opcua::server {
/// @brief the transport that creates OPC UA servers.
using CreateClient = freighter::UnaryClient<
    ::grpc::opcua_server::CreateRequest,
    ::grpc::opcua_server::CreateResponse>;

/// @brief the transport that retrieves OPC UA servers.
using RetrieveClient = freighter::UnaryClient<
    ::api::opcua_server::pb::RetrieveRequest,
    ::api::opcua_server::pb::RetrieveResponse>;

/// @brief the transport that applies actions to an OPC UA server.
using DispatchClient = freighter::UnaryClient<
    ::grpc::opcua_server::DispatchRequest,
    ::grpc::opcua_server::DispatchResponse>;

/// @brief the transport that deletes OPC UA servers.
using DeleteClient = freighter::
    UnaryClient<::grpc::opcua_server::DeleteRequest, google::protobuf::Empty>;

/// @brief creates, retrieves, updates, and deletes OPC UA servers in a Core.
class Client {
public:
    Client(
        std::unique_ptr<CreateClient> create_client,
        std::unique_ptr<RetrieveClient> retrieve_client,
        std::unique_ptr<DispatchClient> dispatch_client,
        std::unique_ptr<DeleteClient> delete_client,
        std::shared_ptr<const connection::Versions> versions
    );

    /// @brief creates the server, and sets the key that the Core assigns to it.
    /// @param server the server to create. A nil key takes a new one.
    /// @returns an error that matches VALIDATION when the server is invalid.
    [[nodiscard]] x::errors::Error create(Server &server) const;

    /// @brief retrieves the server with the given key.
    /// @param key the key of the server.
    /// @param options the options of the retrieve.
    /// @returns the server, and an error that matches NOT_FOUND when no server has
    /// the key.
    [[nodiscard]] std::pair<Server, x::errors::Error>
    retrieve(const Key &key, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the servers that where selects.
    /// @param where the filter that the servers match. An empty filter matches all
    /// servers.
    /// @param options the options of the retrieve.
    [[nodiscard]] std::pair<std::vector<Server>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the one server that where selects.
    /// @param where the filter that the server matches.
    /// @param options the options of the retrieve.
    /// @returns the server, and an error that matches NOT_FOUND when no server
    /// matches, MULTIPLE_RESULTS when more than one does, or VALIDATION when options
    /// set a limit or a cursor.
    [[nodiscard]] std::pair<Server, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief applies the actions to the server with the given key in one transaction.
    /// Each action edits only its path, so concurrent edits to different fields both
    /// survive. An empty list does nothing and returns no error.
    /// @param key the key of the server.
    /// @param actions the actions to apply, in order.
    /// @returns the actions that the Core added: a set of the stored reads or writes
    /// when it stored a node ID in another form. The error matches NOT_FOUND when no
    /// server has the key, or VALIDATION when the server cannot hold an action.
    [[nodiscard]] std::pair<std::vector<Action>, x::errors::Error>
    dispatch(const Key &key, const std::vector<Action> &actions) const;

    /// @brief deletes the servers with the given keys.
    /// @param keys the keys of the servers.
    /// @returns an error if the delete failed.
    [[nodiscard]] x::errors::Error del(const std::vector<Key> &keys) const;

private:
    std::unique_ptr<CreateClient> create_client;
    std::unique_ptr<RetrieveClient> retrieve_client;
    std::unique_ptr<DispatchClient> dispatch_client;
    std::unique_ptr<DeleteClient> delete_client;
    std::shared_ptr<const connection::Versions> versions;
};
}
