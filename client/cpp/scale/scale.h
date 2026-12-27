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

#include "client/cpp/scale/json.gen.h"
#include "client/cpp/scale/types.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/json.gen.h"

namespace api::scale::pb {
class RetrieveRequest;
class RetrieveResponse;
}

namespace synnax::scale {
/// @brief the transport used to retrieve scales.
using RetrieveClient = freighter::UnaryClient<
    ::api::scale::pb::RetrieveRequest,
    ::api::scale::pb::RetrieveResponse>;

/// @brief Client for retrieving scales from a Core.
class Client {
public:
    /// @brief constructs a client that sends its requests on the given transport.
    /// @param retrieve_client the transport that retrieves scales.
    explicit Client(std::shared_ptr<RetrieveClient> retrieve_client):
        retrieve_client(std::move(retrieve_client)) {}

    /// @brief retrieves the scale with the given key.
    /// @param key the key of the scale to retrieve.
    /// @returns the scale, and an error that matches NOT_FOUND when no
    /// scale has the key.
    [[nodiscard]] std::pair<Scale, x::errors::Error>
    retrieve(const Key &key) const;

    /// @brief retrieves the scales with the given keys.
    /// @param keys the keys of the scales to retrieve.
    /// @returns the scales whose keys exist, in no set order.
    [[nodiscard]] std::pair<std::vector<Scale>, x::errors::Error>
    retrieve(const std::vector<Key> &keys) const;

private:
    std::shared_ptr<RetrieveClient> retrieve_client;

    [[nodiscard]] std::pair<std::vector<Scale>, x::errors::Error>
    retrieve(const Where &where) const;
};
}
