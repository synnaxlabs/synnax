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

#include "client/cpp/ni/chassis/actions.gen.h"
#include "client/cpp/ni/chassis/json.gen.h"
#include "client/cpp/ni/chassis/types.gen.h"
#include "client/cpp/status/json.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"

namespace api::ni_chassis::pb {
class RetrieveRequest;
class RetrieveResponse;
}

namespace google::protobuf {
class Empty;
}

namespace grpc::ni_chassis {
class CreateRequest;
class CreateResponse;
class DeleteRequest;
class DispatchRequest;
}

namespace synnax::ni::chassis {
/// @brief the channel on which the Core publishes each NI chassis that a write sets.
inline const std::string SET_CHANNEL = "sy_ni_chassis_set";
/// @brief the channel on which the Core publishes the key of each deleted NI chassis.
inline const std::string DELETE_CHANNEL = "sy_ni_chassis_delete";

/// @brief the transport that creates NI chassis.
using CreateClient = freighter::
    UnaryClient<grpc::ni_chassis::CreateRequest, grpc::ni_chassis::CreateResponse>;

/// @brief the transport that retrieves NI chassis.
using RetrieveClient = freighter::UnaryClient<
    ::api::ni_chassis::pb::RetrieveRequest,
    ::api::ni_chassis::pb::RetrieveResponse>;

/// @brief the transport that applies actions to an NI chassis.
using DispatchClient = freighter::
    UnaryClient<grpc::ni_chassis::DispatchRequest, google::protobuf::Empty>;

/// @brief the transport that deletes NI chassis.
using DeleteClient = freighter::
    UnaryClient<grpc::ni_chassis::DeleteRequest, google::protobuf::Empty>;

/// @brief the options of Client::create.
struct CreateOptions {
    /// @brief whether an NI chassis whose name is taken gets the first free number,
    /// such as "cDAQ-9189 (1)". Without it, a taken name is a VALIDATION error.
    bool rename_if_taken = false;
};

/// @brief creates, retrieves, updates, and deletes NI chassis in a Core.
class Client {
public:
    Client(
        std::unique_ptr<CreateClient> create_client,
        std::unique_ptr<RetrieveClient> retrieve_client,
        std::unique_ptr<DispatchClient> dispatch_client,
        std::unique_ptr<DeleteClient> delete_client
    );

    /// @brief creates the chassis, and sets the key and the stored name of each one.
    /// @param chassis the chassis to create.
    /// @param options the options of the create.
    /// @returns an error if the create failed.
    [[nodiscard]] x::errors::Error
    create(std::vector<Chassis> &chassis, const CreateOptions &options = {}) const;

    /// @brief creates the chassis, and sets its key and its stored name.
    /// @param chassis the chassis to create.
    /// @param options the options of the create.
    /// @returns an error if the create failed.
    [[nodiscard]] x::errors::Error
    create(Chassis &chassis, const CreateOptions &options = {}) const;

    /// @brief retrieves the chassis with the given key.
    /// @param key the key of the chassis.
    /// @param options the options of the retrieve.
    /// @returns the chassis, and an error that matches NOT_FOUND when no chassis has
    /// the key.
    [[nodiscard]] std::pair<Chassis, x::errors::Error>
    retrieve(const Key &key, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the chassis that where selects.
    /// @param where the filter that the chassis match. An empty filter matches all
    /// chassis.
    /// @param options the options of the retrieve.
    [[nodiscard]] std::pair<std::vector<Chassis>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the one chassis that where selects.
    /// @param where the filter that the chassis matches.
    /// @param options the options of the retrieve.
    /// @returns the chassis, and an error that matches NOT_FOUND when no chassis
    /// matches, MULTIPLE_RESULTS when more than one does, or VALIDATION when options
    /// set a limit or a cursor.
    [[nodiscard]] std::pair<Chassis, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief applies the actions to the chassis with the given key in one transaction.
    /// Each action edits only its path, so concurrent edits to different fields both
    /// survive.
    /// @param key the key of the chassis.
    /// @param actions the actions to apply, in order.
    /// @returns an error that matches NOT_FOUND when no chassis has the key, or
    /// VALIDATION when the chassis cannot hold an action.
    [[nodiscard]] x::errors::Error
    dispatch(const Key &key, const std::vector<Action> &actions) const;

    /// @brief deletes the chassis with the given keys.
    /// @param keys the keys of the chassis.
    /// @returns an error if the delete failed.
    [[nodiscard]] x::errors::Error del(const std::vector<Key> &keys) const;

private:
    std::unique_ptr<CreateClient> create_client;
    std::unique_ptr<RetrieveClient> retrieve_client;
    std::unique_ptr<DispatchClient> dispatch_client;
    std::unique_ptr<DeleteClient> delete_client;
};
}
