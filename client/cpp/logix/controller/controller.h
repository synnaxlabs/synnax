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

#include "client/cpp/logix/controller/json.gen.h"
#include "client/cpp/logix/controller/types.gen.h"
#include "client/cpp/status/json.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"
#include "x/cpp/net/json.gen.h"

namespace api::logix_controller::pb {
class RetrieveRequest;
class RetrieveResponse;
}

namespace grpc::logix_controller {
class CreateRequest;
class CreateResponse;
}

namespace synnax::logix::controller {
/// @brief the transport that creates Logix controllers.
using CreateClient = freighter::UnaryClient<
    ::grpc::logix_controller::CreateRequest,
    ::grpc::logix_controller::CreateResponse>;

/// @brief the transport that retrieves Logix controllers.
using RetrieveClient = freighter::UnaryClient<
    ::api::logix_controller::pb::RetrieveRequest,
    ::api::logix_controller::pb::RetrieveResponse>;

/// @brief creates and retrieves Logix controllers in a Core.
class Client {
public:
    Client(
        std::unique_ptr<CreateClient> create_client,
        std::unique_ptr<RetrieveClient> retrieve_client
    );

    /// @brief creates the controller, and sets it to the controller that the Core
    /// stores.
    /// @param controller the controller to create. A nil key takes a new one.
    /// @returns an error that matches VALIDATION when the controller is invalid, or
    /// when its rack does not run Logix.
    [[nodiscard]] x::errors::Error create(Controller &controller) const;

    /// @brief retrieves the controller with the given key.
    /// @param key the key of the controller.
    /// @param options the options of the retrieve.
    /// @returns the controller, and an error that matches NOT_FOUND when no controller
    /// has the key.
    [[nodiscard]] std::pair<Controller, x::errors::Error>
    retrieve(const Key &key, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the controllers that where selects.
    /// @param where the filter that the controllers match. An empty filter matches all
    /// controllers.
    /// @param options the options of the retrieve.
    [[nodiscard]] std::pair<std::vector<Controller>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the one controller that where selects.
    /// @param where the filter that the controller matches.
    /// @param options the options of the retrieve.
    /// @returns the controller, and an error that matches NOT_FOUND when no controller
    /// matches, MULTIPLE_RESULTS when more than one does, or VALIDATION when options
    /// set a limit or a cursor.
    [[nodiscard]] std::pair<Controller, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {}
    ) const;

private:
    std::unique_ptr<CreateClient> create_client;
    std::unique_ptr<RetrieveClient> retrieve_client;
};
}
