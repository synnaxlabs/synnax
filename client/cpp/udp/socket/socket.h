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
#include "client/cpp/status/json.gen.h"
#include "client/cpp/udp/socket/json.gen.h"
#include "client/cpp/udp/socket/types.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"
#include "x/cpp/net/json.gen.h"

#include "core/pkg/api/udp/socket/pb/udp_socket.pb.h"
#include "core/pkg/transport/grpc/udp/socket/socket.pb.h"

namespace synnax::udp::socket {
/// @brief the transport that creates UDP sockets.
using CreateClient = freighter::
    UnaryClient<::grpc::udp_socket::CreateRequest, ::grpc::udp_socket::CreateResponse>;

/// @brief the transport that retrieves UDP sockets.
using RetrieveClient = freighter::UnaryClient<
    ::api::udp_socket::pb::RetrieveRequest,
    ::api::udp_socket::pb::RetrieveResponse>;

/// @brief creates and retrieves UDP sockets in a Core.
class Client {
public:
    Client(
        std::unique_ptr<CreateClient> create_client,
        std::unique_ptr<RetrieveClient> retrieve_client,
        std::shared_ptr<const connection::Versions> versions
    );

    /// @brief creates the socket, and sets it to the socket that the Core stores.
    /// @param socket the socket to create. A nil key takes a new one.
    /// @returns an error that matches VALIDATION when the socket is invalid.
    [[nodiscard]] x::errors::Error create(Socket &socket) const;

    /// @brief retrieves the socket with the given key.
    /// @param key the key of the socket.
    /// @param options the options of the retrieve.
    /// @returns the socket, and an error that matches NOT_FOUND when no socket has
    /// the key.
    [[nodiscard]] std::pair<Socket, x::errors::Error>
    retrieve(const Key &key, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the sockets that where selects.
    /// @param where the filter that the sockets match. An empty filter matches all
    /// sockets.
    /// @param options the options of the retrieve.
    [[nodiscard]] std::pair<std::vector<Socket>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the one socket that where selects.
    /// @param where the filter that the socket matches.
    /// @param options the options of the retrieve.
    /// @returns the socket, and an error that matches NOT_FOUND when no socket
    /// matches, MULTIPLE_RESULTS when more than one does, or VALIDATION when options
    /// set a limit or a cursor.
    [[nodiscard]] std::pair<Socket, x::errors::Error> retrieve(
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
