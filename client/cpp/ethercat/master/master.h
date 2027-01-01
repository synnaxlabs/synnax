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

#include "client/cpp/ethercat/master/actions.gen.h"
#include "client/cpp/ethercat/master/json.gen.h"
#include "client/cpp/ethercat/master/types.gen.h"
#include "client/cpp/status/json.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"

namespace api::ethercat_master::pb {
class RetrieveRequest;
class RetrieveResponse;
}

namespace google::protobuf {
class Empty;
}

namespace grpc::ethercat_master {
class CreateRequest;
class CreateResponse;
class DeleteRequest;
class DispatchRequest;
}

namespace synnax::ethercat::master {
/// @brief the channel on which the Core publishes each EtherCAT master that a write
/// sets.
inline const std::string SET_CHANNEL = "sy_ethercat_master_set";
/// @brief the channel on which the Core publishes the key of each deleted EtherCAT
/// master.
inline const std::string DELETE_CHANNEL = "sy_ethercat_master_delete";

/// @brief the transport that creates EtherCAT masters.
using CreateClient = freighter::UnaryClient<
    grpc::ethercat_master::CreateRequest,
    grpc::ethercat_master::CreateResponse>;

/// @brief the transport that retrieves EtherCAT masters.
using RetrieveClient = freighter::UnaryClient<
    ::api::ethercat_master::pb::RetrieveRequest,
    ::api::ethercat_master::pb::RetrieveResponse>;

/// @brief the transport that applies actions to an EtherCAT master.
using DispatchClient = freighter::
    UnaryClient<grpc::ethercat_master::DispatchRequest, google::protobuf::Empty>;

/// @brief the transport that deletes EtherCAT masters.
using DeleteClient = freighter::
    UnaryClient<grpc::ethercat_master::DeleteRequest, google::protobuf::Empty>;

/// @brief the options of Client::create.
struct CreateOptions {
    /// @brief whether an EtherCAT master whose name is taken gets the first free
    /// number, such as "eth0 (1)". Without it, a taken name is a VALIDATION error.
    bool rename_if_taken = false;
};

/// @brief creates, retrieves, dispatches actions to, and deletes EtherCAT masters in a
/// Core.
class Client {
public:
    Client(
        std::unique_ptr<CreateClient> create_client,
        std::unique_ptr<RetrieveClient> retrieve_client,
        std::unique_ptr<DispatchClient> dispatch_client,
        std::unique_ptr<DeleteClient> delete_client
    );

    /// @brief creates the masters, and sets the key and the stored name of each one.
    /// @param masters the masters to create.
    /// @param options the options of the create.
    /// @returns an error if the create failed.
    [[nodiscard]] x::errors::Error
    create(std::vector<Master> &masters, const CreateOptions &options = {}) const;

    /// @brief creates the master, and sets its key and its stored name.
    /// @param master the master to create.
    /// @param options the options of the create.
    /// @returns an error if the create failed.
    [[nodiscard]] x::errors::Error
    create(Master &master, const CreateOptions &options = {}) const;

    /// @brief retrieves the master with the given key.
    /// @param key the key of the master.
    /// @param options the options of the retrieve.
    /// @returns the master, and an error that matches NOT_FOUND when no master has the
    /// key.
    [[nodiscard]] std::pair<Master, x::errors::Error>
    retrieve(const Key &key, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the masters that where selects.
    /// @param where the filter that the masters match. An empty filter matches all
    /// masters.
    /// @param options the options of the retrieve.
    [[nodiscard]] std::pair<std::vector<Master>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the one master that where selects.
    /// @param where the filter that the master matches.
    /// @param options the options of the retrieve.
    /// @returns the master, and an error that matches NOT_FOUND when no master matches,
    /// MULTIPLE_RESULTS when more than one does, or VALIDATION when options set a limit
    /// or a cursor.
    [[nodiscard]] std::pair<Master, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief applies the actions to the master with the given key in one transaction.
    /// Each action edits only its path, so concurrent edits to different fields both
    /// survive.
    /// @param key the key of the master.
    /// @param actions the actions to apply, in order.
    /// @returns an error that matches NOT_FOUND when no master has the key, or
    /// VALIDATION when the master cannot hold an action.
    [[nodiscard]] x::errors::Error
    dispatch(const Key &key, const std::vector<Action> &actions) const;

    /// @brief deletes the masters with the given keys and the slaves on their buses.
    /// @param keys the keys of the masters.
    /// @returns an error if the delete failed.
    [[nodiscard]] x::errors::Error del(const std::vector<Key> &keys) const;

private:
    std::unique_ptr<CreateClient> create_client;
    std::unique_ptr<RetrieveClient> retrieve_client;
    std::unique_ptr<DispatchClient> dispatch_client;
    std::unique_ptr<DeleteClient> delete_client;
};
}
