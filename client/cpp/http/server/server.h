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

#include "client/cpp/connection/versions.h"
#include "client/cpp/http/server/json.gen.h"
#include "client/cpp/http/server/types.gen.h"
#include "client/cpp/status/json.gen.h"
#include "client/cpp/tls/json.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"
#include "x/cpp/http/json.gen.h"
#include "x/cpp/net/json.gen.h"

#include "core/pkg/api/http/server/pb/http_server.pb.h"
#include "core/pkg/transport/grpc/http/server/server.pb.h"

namespace synnax::http::server {
/// @brief the transport that creates HTTP servers.
using CreateClient = freighter::UnaryClient<
    ::grpc::http_server::CreateRequest,
    ::grpc::http_server::CreateResponse>;

/// @brief the transport that retrieves HTTP servers.
using RetrieveClient = freighter::UnaryClient<
    ::api::http_server::pb::RetrieveRequest,
    ::api::http_server::pb::RetrieveResponse>;

/// @brief creates and retrieves HTTP servers in a Core.
class Client {
public:
    Client(
        std::unique_ptr<CreateClient> create_client,
        std::unique_ptr<RetrieveClient> retrieve_client,
        std::shared_ptr<const connection::Versions> versions
    );

    /// @brief creates the server, and sets it to the server that the Core stores.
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

private:
    std::unique_ptr<CreateClient> create_client;
    std::unique_ptr<RetrieveClient> retrieve_client;
    std::shared_ptr<const connection::Versions> versions;
};
}
