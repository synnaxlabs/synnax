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

#include "client/cpp/color/json.gen.h"
#include "client/cpp/connection/versions.h"
#include "client/cpp/enumeration/json.gen.h"
#include "client/cpp/enumeration/types.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/json.gen.h"

#include "core/pkg/api/enumeration/pb/enumeration.pb.h"

namespace synnax::enumeration {
/// @brief the transport used to retrieve enumerations.
using RetrieveClient = freighter::UnaryClient<
    ::api::enumeration::pb::RetrieveRequest,
    ::api::enumeration::pb::RetrieveResponse>;

/// @brief Client for retrieving enumerations from a Core.
class Client {
public:
    /// @brief constructs a client that sends its requests on the given transport.
    /// @param retrieve_client the transport that retrieves enumerations.
    Client(
        std::shared_ptr<RetrieveClient> retrieve_client,
        std::shared_ptr<const connection::Versions> versions
    ):
        retrieve_client(std::move(retrieve_client)), versions(std::move(versions)) {}

    /// @brief retrieves the enumeration with the given key.
    /// @param key the key of the enumeration to retrieve.
    /// @returns the enumeration, and an error that matches NOT_FOUND when no
    /// enumeration has the key.
    [[nodiscard]] std::pair<Enumeration, x::errors::Error>
    retrieve(const Key &key) const;

    /// @brief retrieves the enumerations with the given keys.
    /// @param keys the keys of the enumerations to retrieve.
    /// @returns the enumerations whose keys exist, in no set order.
    [[nodiscard]] std::pair<std::vector<Enumeration>, x::errors::Error>
    retrieve(const std::vector<Key> &keys) const;

private:
    std::shared_ptr<RetrieveClient> retrieve_client;
    std::shared_ptr<const connection::Versions> versions;

    [[nodiscard]] std::pair<std::vector<Enumeration>, x::errors::Error>
    retrieve(const Where &where) const;
};
}
