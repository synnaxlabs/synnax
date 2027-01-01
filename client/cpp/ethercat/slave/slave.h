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

#include "client/cpp/ethercat/slave/actions.gen.h"
#include "client/cpp/ethercat/slave/json.gen.h"
#include "client/cpp/ethercat/slave/types.gen.h"
#include "client/cpp/status/json.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"

namespace api::ethercat_slave::pb {
class RetrieveRequest;
class RetrieveResponse;
}

namespace google::protobuf {
class Empty;
}

namespace grpc::ethercat_slave {
class CreateRequest;
class CreateResponse;
class DeleteRequest;
class DispatchRequest;
}

namespace synnax::ethercat::slave {
/// @brief the channel on which the Core publishes each EtherCAT slave that a write
/// sets.
inline const std::string SET_CHANNEL = "sy_ethercat_slave_set";
/// @brief the channel on which the Core publishes the key of each deleted EtherCAT
/// slave.
inline const std::string DELETE_CHANNEL = "sy_ethercat_slave_delete";

/// @brief the transport that creates EtherCAT slaves.
using CreateClient = freighter::UnaryClient<
    grpc::ethercat_slave::CreateRequest,
    grpc::ethercat_slave::CreateResponse>;

/// @brief the transport that retrieves EtherCAT slaves.
using RetrieveClient = freighter::UnaryClient<
    ::api::ethercat_slave::pb::RetrieveRequest,
    ::api::ethercat_slave::pb::RetrieveResponse>;

/// @brief the transport that applies actions to an EtherCAT slave.
using DispatchClient = freighter::
    UnaryClient<grpc::ethercat_slave::DispatchRequest, google::protobuf::Empty>;

/// @brief the transport that deletes EtherCAT slaves.
using DeleteClient = freighter::
    UnaryClient<grpc::ethercat_slave::DeleteRequest, google::protobuf::Empty>;

/// @brief the options of Client::create.
struct CreateOptions {
    /// @brief whether an EtherCAT slave whose name is taken gets the first free number,
    /// such as "EL3102 (1)". Without it, a taken name is a VALIDATION error.
    bool rename_if_taken = false;
};

/// @brief creates, retrieves, dispatches actions to, and deletes EtherCAT slaves in a
/// Core.
class Client {
public:
    Client(
        std::unique_ptr<CreateClient> create_client,
        std::unique_ptr<RetrieveClient> retrieve_client,
        std::unique_ptr<DispatchClient> dispatch_client,
        std::unique_ptr<DeleteClient> delete_client
    );

    /// @brief creates the slaves, and sets the key and the stored name of each one.
    /// @param slaves the slaves to create.
    /// @param options the options of the create.
    /// @returns an error if the create failed.
    [[nodiscard]] x::errors::Error
    create(std::vector<Slave> &slaves, const CreateOptions &options = {}) const;

    /// @brief creates the slave, and sets its key and its stored name.
    /// @param slave the slave to create.
    /// @param options the options of the create.
    /// @returns an error if the create failed.
    [[nodiscard]] x::errors::Error
    create(Slave &slave, const CreateOptions &options = {}) const;

    /// @brief retrieves the slave with the given key.
    /// @param key the key of the slave.
    /// @param options the options of the retrieve.
    /// @returns the slave, and an error that matches NOT_FOUND when no slave has the
    /// key.
    [[nodiscard]] std::pair<Slave, x::errors::Error>
    retrieve(const Key &key, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the slaves that where selects.
    /// @param where the filter that the slaves match. An empty filter matches all
    /// slaves.
    /// @param options the options of the retrieve.
    [[nodiscard]] std::pair<std::vector<Slave>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the one slave that where selects.
    /// @param where the filter that the slave matches.
    /// @param options the options of the retrieve.
    /// @returns the slave, and an error that matches NOT_FOUND when no slave matches,
    /// MULTIPLE_RESULTS when more than one does, or VALIDATION when options set a limit
    /// or a cursor.
    [[nodiscard]] std::pair<Slave, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief applies the actions to the slave with the given key in one transaction.
    /// Each action edits only its path, so concurrent edits to different fields both
    /// survive.
    /// @param key the key of the slave.
    /// @param actions the actions to apply, in order.
    /// @returns an error that matches NOT_FOUND when no slave has the key, or
    /// VALIDATION when the slave cannot hold an action.
    [[nodiscard]] x::errors::Error
    dispatch(const Key &key, const std::vector<Action> &actions) const;

    /// @brief deletes the slaves with the given keys.
    /// @param keys the keys of the slaves.
    /// @returns an error if the delete failed.
    [[nodiscard]] x::errors::Error del(const std::vector<Key> &keys) const;

private:
    std::unique_ptr<CreateClient> create_client;
    std::unique_ptr<RetrieveClient> retrieve_client;
    std::unique_ptr<DispatchClient> dispatch_client;
    std::unique_ptr<DeleteClient> delete_client;
};
}
