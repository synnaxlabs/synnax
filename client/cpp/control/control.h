// Copyright 2027 Synnax Labs, Inc.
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

#include "client/cpp/channel/channel.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/control/control.h"
#include "x/cpp/errors/errors.h"

namespace grpc::control {
class RetrieveRequest;
class RetrieveResponse;
}

namespace synnax::control {

/// @brief the free virtual channel carrying control updates for the whole cluster.
inline const std::string CHANNEL_NAME = "sy_control";

/// @brief the control state of a single channel.
using State = x::control::State<synnax::channel::Key>;

/// @brief the transport used to retrieve control state.
using RetrieveClient = freighter::
    UnaryClient<grpc::control::RetrieveRequest, grpc::control::RetrieveResponse>;

/// @brief Client for reading the control state of channels in a Synnax cluster.
class Client {
public:
    Client() = default;

    explicit Client(std::shared_ptr<RetrieveClient> retrieve_client):
        retrieve_client(std::move(retrieve_client)) {}

    /// @brief Retrieves the control state of the given channels.
    /// @param keys The channels to read the state of. An empty set reads every
    /// controlled channel in the cluster.
    /// @param canceler Ends the retrieve from another thread, which then returns
    /// x::errors::CANCELLED. Null leaves the retrieve to synnax::Config::canceler.
    /// @returns One state per controlled channel. Channels that no subject controls
    /// are absent from the result.
    [[nodiscard]] std::pair<std::vector<State>, x::errors::Error> retrieve(
        const std::vector<synnax::channel::Key> &keys = {},
        const std::shared_ptr<freighter::Canceler> &canceler = nullptr
    ) const;

private:
    std::shared_ptr<RetrieveClient> retrieve_client;
};

}
