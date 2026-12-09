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
#include "client/cpp/serial/port/json.gen.h"
#include "client/cpp/serial/port/types.gen.h"
#include "client/cpp/status/json.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"

#include "core/pkg/api/serial/port/pb/serial_port.pb.h"
#include "core/pkg/transport/grpc/serial/port/port.pb.h"

namespace synnax::serial::port {
/// @brief the transport that creates serial ports.
using CreateClient = freighter::UnaryClient<
    ::grpc::serial_port::CreateRequest,
    ::grpc::serial_port::CreateResponse>;

/// @brief the transport that retrieves serial ports.
using RetrieveClient = freighter::UnaryClient<
    ::api::serial_port::pb::RetrieveRequest,
    ::api::serial_port::pb::RetrieveResponse>;

/// @brief creates and retrieves serial ports in a Core.
class Client {
public:
    Client(
        std::unique_ptr<CreateClient> create_client,
        std::unique_ptr<RetrieveClient> retrieve_client,
        std::shared_ptr<const connection::Versions> versions
    );

    /// @brief creates the port, and sets it to the port that the Core stores.
    /// @param port the port to create. A nil key takes a new one.
    /// @returns an error that matches VALIDATION when the port is invalid.
    [[nodiscard]] x::errors::Error create(Port &port) const;

    /// @brief retrieves the port with the given key.
    /// @param key the key of the port.
    /// @param options the options of the retrieve.
    /// @returns the port, and an error that matches NOT_FOUND when no port has
    /// the key.
    [[nodiscard]] std::pair<Port, x::errors::Error>
    retrieve(const Key &key, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the ports that where selects.
    /// @param where the filter that the ports match. An empty filter matches all
    /// ports.
    /// @param options the options of the retrieve.
    [[nodiscard]] std::pair<std::vector<Port>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the one port that where selects.
    /// @param where the filter that the port matches.
    /// @param options the options of the retrieve.
    /// @returns the port, and an error that matches NOT_FOUND when no port
    /// matches, MULTIPLE_RESULTS when more than one does, or VALIDATION when options
    /// set a limit or a cursor.
    [[nodiscard]] std::pair<Port, x::errors::Error> retrieve(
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
