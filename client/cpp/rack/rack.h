// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstdint>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/installation/types.gen.h"
#include "client/cpp/rack/actions.gen.h"
#include "client/cpp/rack/json.gen.h"
#include "client/cpp/rack/types.gen.h"
#include "client/cpp/rack/update/types.gen.h"
#include "client/cpp/resource/id.h"
#include "client/cpp/status/json.gen.h"
#include "client/cpp/task/task.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"
#include "x/cpp/json/json.h"

namespace api::rack::pb {
class RetrieveResponse;
}

namespace service::rack_update::pb {
class Answer;
class Check;
}

namespace google::protobuf {
class Empty;
}

namespace grpc::rack {
class CreateRequest;
class CreateResponse;
class DeleteRequest;
class DispatchRequest;
class RetrieveRequest;
class WriteLogRequest;
}

namespace synnax::rack {

const std::string SET_CHANNEL = "sy_rack_set";

/// @brief the transport used to create a rack.
using CreateClient = freighter::
    UnaryClient<grpc::rack::CreateRequest, grpc::rack::CreateResponse>;

/// @brief the transport used to retrieve a rack.
using RetrieveClient = freighter::
    UnaryClient<grpc::rack::RetrieveRequest, ::api::rack::pb::RetrieveResponse>;

/// @brief the transport used to delete a rack.
using DeleteClient = freighter::
    UnaryClient<grpc::rack::DeleteRequest, google::protobuf::Empty>;

using DispatchClient = freighter::
    UnaryClient<grpc::rack::DispatchRequest, google::protobuf::Empty>;

/// @brief the transport used to send the log of a rack.
using WriteLogClient = freighter::
    UnaryClient<grpc::rack::WriteLogRequest, google::protobuf::Empty>;

/// @brief the transport used to check for an update of the Driver of a rack.
using CheckUpdateClient = freighter::
    UnaryClient<::service::rack_update::pb::Check, ::service::rack_update::pb::Answer>;

using Key = std::uint32_t;

/// @brief Extracts the node ID from a rack key.
/// @param key The rack key.
/// @returns The node ID portion of the rack key.
inline std::uint16_t rack_key_node(const Key key) {
    return key >> 16;
}

/// @brief Client for managing racks in a Synnax cluster.
class Client {
public:
    /// @brief Constructs a new rack client with the given transport clients.
    /// @param rack_create_client Client for creating racks.
    /// @param rack_retrieve_client Client for retrieving racks.
    /// @param rack_delete_client Client for deleting racks.
    /// @param rack_dispatch_client Client for dispatching actions to racks.
    /// @param rack_write_log_client Client for sending the log of a rack.
    /// @param rack_check_update_client Client for checking for an update of a Driver.
    Client(
        std::unique_ptr<CreateClient> rack_create_client,
        std::unique_ptr<RetrieveClient> rack_retrieve_client,
        std::unique_ptr<DeleteClient> rack_delete_client,
        std::unique_ptr<DispatchClient> rack_dispatch_client,
        std::unique_ptr<WriteLogClient> rack_write_log_client,
        std::unique_ptr<CheckUpdateClient> rack_check_update_client,
        task::Client tasks
    );

    /// @brief Creates a rack in the cluster.
    /// @param rack The rack to create. Will be updated with the assigned key and
    /// task client.
    /// @returns An error if the creation failed.
    [[nodiscard]]
    x::errors::Error create(Rack &rack) const;

    /// @brief Creates a rack with the given name in the cluster.
    /// @param name The name of the rack to create.
    /// @returns A pair containing the created rack and an error if one occurred.
    [[nodiscard]]
    std::pair<Rack, x::errors::Error> create(const std::string &name) const;

    /// @brief retrieves the rack with the given key.
    /// @param key the key of the rack.
    /// @param options the options of the retrieve.
    /// @returns the rack, and an error that matches NOT_FOUND when no rack has the key.
    [[nodiscard]]
    std::pair<Rack, x::errors::Error>
    retrieve(Key key, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the rack with the given name.
    /// @param name the name of the rack.
    /// @param options the options of the retrieve.
    /// @returns the rack, and an error that matches NOT_FOUND when no rack has the
    /// name, or MULTIPLE_RESULTS when more than one does.
    [[nodiscard]]
    std::pair<Rack, x::errors::Error>
    retrieve(const std::string &name, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the racks that where selects.
    /// @param where the filter that the racks match. An empty filter matches all racks.
    /// @param options the options of the retrieve.
    [[nodiscard]]
    std::pair<std::vector<Rack>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the one rack that where selects.
    /// @param where the filter that the rack matches.
    /// @param options the options of the retrieve.
    /// @returns the rack, and an error that matches NOT_FOUND when no rack matches,
    /// MULTIPLE_RESULTS when more than one does, or VALIDATION when options set a
    /// limit or a cursor.
    [[nodiscard]]
    std::pair<Rack, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief applies the actions to the rack with the given key in order, as one
    /// atomic edit.
    /// @param key the key of the rack.
    /// @param actions the actions to apply.
    /// @returns an error that matches NOT_FOUND when no rack has the key, or VALIDATION
    /// when the rack cannot hold an action.
    [[nodiscard]]
    x::errors::Error dispatch(Key key, const std::vector<Action> &actions) const;

    /// @brief Deletes a rack by its key.
    /// @param key The key of the rack to delete.
    /// @returns An error if the deletion failed.
    [[nodiscard]]
    x::errors::Error del(std::uint32_t key) const;

    /// @brief adds entries to the log that the Core keeps in memory for the rack that
    /// this client is logged in as.
    /// @param entries the new entries, oldest first.
    /// @returns an error that matches ACCESS_DENIED when the client is not logged in as
    /// a rack, or VALIDATION when the rack is embedded.
    [[nodiscard]]
    x::errors::Error
    write_log(const std::vector<installation::LogEntry> &entries) const;

    /// @brief tells the Core what the Driver of the rack that this client is logged in
    /// as runs and does.
    /// @param deadline the time at which the check gives up with freighter::TIMEOUT.
    /// @returns the answer of the Core, or an error that matches ACCESS_DENIED when the
    /// client is not logged in as a rack, or VALIDATION when the rack is embedded.
    [[nodiscard]]
    std::pair<update::Answer, x::errors::Error> check_update(
        const update::Check &check,
        std::chrono::system_clock::time_point deadline
    ) const;

private:
    std::unique_ptr<CreateClient> rack_create_client;
    std::unique_ptr<RetrieveClient> rack_retrieve_client;
    std::unique_ptr<DeleteClient> rack_delete_client;
    std::unique_ptr<DispatchClient> rack_dispatch_client;
    std::unique_ptr<WriteLogClient> rack_write_log_client;
    std::unique_ptr<CheckUpdateClient> rack_check_update_client;
    task::Client tasks;
};

inline std::ostream &operator<<(std::ostream &os, const Rack &rack) {
    os << rack.name << " (" << rack.key << ")";
    return os;
}

}
