// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <memory>
#include <optional>
#include <ostream>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/status/json.gen.h"
#include "client/cpp/status/status.h"
#include "client/cpp/task/actions.gen.h"
#include "client/cpp/task/json.gen.h"
#include "client/cpp/task/types.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/filter/field.h"
#include "x/cpp/filter/json.gen.h"
#include "x/cpp/json/json.h"

namespace api::task::pb {
class RetrieveResponse;
}

namespace google::protobuf {
class Empty;
}

namespace grpc::task {
class CreateRequest;
class CreateResponse;
class DeleteRequest;
class DispatchRequest;
class RetrieveRequest;
class TareRequest;
}

namespace synnax::task {

inline const std::string SET_CHANNEL = "sy_task_set";
inline const std::string DELETE_CHANNEL = "sy_task_delete";
inline const std::string CMD_CHANNEL = "sy_task_cmd";

/// @brief The command type that deploys a task's stored config and runs it.
inline const std::string START_CMD_TYPE = "start";

/// @brief The command type that stops a task. A stop cancels a start that runs.
inline const std::string STOP_CMD_TYPE = "stop";

/// @brief Type alias for the transport used to create a task.
using CreateClient = freighter::
    UnaryClient<grpc::task::CreateRequest, grpc::task::CreateResponse>;

/// @brief Type alias for the transport used to retrieve a task.
using RetrieveClient = freighter::
    UnaryClient<grpc::task::RetrieveRequest, ::api::task::pb::RetrieveResponse>;

/// @brief Type alias for the transport used to delete a task.
using DeleteClient = freighter::
    UnaryClient<grpc::task::DeleteRequest, google::protobuf::Empty>;

/// @brief Type alias for the transport used to dispatch actions to a task.
using DispatchClient = freighter::
    UnaryClient<grpc::task::DispatchRequest, google::protobuf::Empty>;

/// @brief Type alias for the transport used to change the tares of a task.
using TareClient = freighter::
    UnaryClient<grpc::task::TareRequest, google::protobuf::Empty>;

/// @brief Stream output operator for Task.
/// @param os The output stream.
/// @param task The task to output.
/// @returns The output stream.
inline std::ostream &operator<<(std::ostream &os, const Task &task) {
    return os << task.name << " (key=" << task.key << ",type=" << task.type << ")";
}

/// @brief Stream output operator for Command.
/// @param os The output stream.
/// @param cmd The command to output.
/// @returns The output stream.
inline std::ostream &operator<<(std::ostream &os, const Command &cmd) {
    return os << cmd.type << " (task=" << cmd.task << ",key=" << cmd.key << ")";
}

/// @brief Client for managing tasks. scope_to_rack gives a client for one rack.
class Client {
public:
    Client() = default;
    /// @brief Constructs a new task client.
    /// @param task_create_client Client for creating tasks.
    /// @param task_retrieve_client Client for retrieving tasks.
    /// @param task_delete_client Client for deleting tasks.
    /// @param task_dispatch_client Client for dispatching actions to tasks.
    /// @param task_tare_client Client for changing the tares of tasks.
    Client(
        std::shared_ptr<CreateClient> task_create_client,
        std::shared_ptr<RetrieveClient> task_retrieve_client,
        std::shared_ptr<DeleteClient> task_delete_client,
        std::shared_ptr<DispatchClient> task_dispatch_client,
        std::shared_ptr<TareClient> task_tare_client
    ):
        task_create_client(std::move(task_create_client)),
        task_retrieve_client(std::move(task_retrieve_client)),
        task_delete_client(std::move(task_delete_client)),
        task_dispatch_client(std::move(task_dispatch_client)),
        task_tare_client(std::move(task_tare_client)) {}

    /// @brief Creates a task on its rack, or on the rack of the client when the task
    /// has none.
    /// @param task The task to create. Will be updated with the assigned key.
    /// @returns An error if the creation failed.
    [[nodiscard]]
    x::errors::Error create(Task &task) const;

    /// @brief retrieves the task with the given key.
    /// @param key the key of the task.
    /// @param options the options of the retrieve.
    /// @returns the task, and an error that matches NOT_FOUND when no task has the key.
    [[nodiscard]]
    std::pair<Task, x::errors::Error>
    retrieve(Key key, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the task with the given name.
    /// @param name the name of the task.
    /// @param options the options of the retrieve.
    /// @returns the task, and an error that matches NOT_FOUND when no task has the
    /// name, or MULTIPLE_RESULTS when more than one does.
    [[nodiscard]]
    std::pair<Task, x::errors::Error>
    retrieve(const std::string &name, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the tasks with the given names.
    /// @param names the names of the tasks.
    /// @param options the options of the retrieve.
    [[nodiscard]]
    std::pair<std::vector<Task>, x::errors::Error> retrieve(
        const std::vector<std::string> &names,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief retrieves the tasks that where selects, on the rack of the client when
    /// it has one.
    /// @param where the filter that the tasks match. An empty filter matches all tasks.
    /// @param options the options of the retrieve.
    [[nodiscard]]
    std::pair<std::vector<Task>, x::errors::Error>
    retrieve(const Where &where, const RetrieveOptions &options = {}) const;

    /// @brief retrieves the one task that where selects, on the rack of the client when
    /// it has one.
    /// @param where the filter that the task matches.
    /// @param options the options of the retrieve.
    /// @returns the task, and an error that matches NOT_FOUND when no task matches,
    /// MULTIPLE_RESULTS when more than one does, or VALIDATION when options set a
    /// limit or a cursor.
    [[nodiscard]]
    std::pair<Task, x::errors::Error> retrieve(
        const Where &where,
        x::filter::One,
        const RetrieveOptions &options = {}
    ) const;

    /// @brief applies the actions to the task with the given key in order, as one
    /// atomic edit.
    /// @param key the key of the task.
    /// @param actions the actions to apply.
    /// @returns an error that matches NOT_FOUND when no task has the key, or VALIDATION
    /// when the task cannot hold an action.
    [[nodiscard]]
    x::errors::Error dispatch(Key key, const std::vector<Action> &actions) const;

    /// @brief stores tares on the task with the given key and removes others.
    /// @param key the key of the task.
    /// @param tares the tares to store, each in place of the one its channel had.
    /// @param clear the channels whose tares to remove.
    /// @param deadline when to give up on the answer of the Core, if set.
    /// @returns an error that matches NOT_FOUND when no task has the key, VALIDATION
    /// when the task cannot hold a tare, or freighter::TIMEOUT at the deadline. The
    /// Core may still make the change after a timeout.
    [[nodiscard]]
    x::errors::Error tare(
        Key key,
        const std::vector<Tare> &tares,
        const std::vector<channel::Key> &clear = {},
        std::optional<std::chrono::system_clock::time_point> deadline = std::nullopt
    ) const;

    /// @brief Deletes a task by its key.
    /// @param key The key of the task to delete.
    /// @returns An error if the deletion failed.
    [[nodiscard]]
    x::errors::Error del(Key key) const;

    [[nodiscard]] Client scope_to_rack(const rack::Key &rack_key) const {
        auto c = *this;
        c.rack = rack_key;
        return c;
    }

private:
    rack::Key rack{};
    std::shared_ptr<CreateClient> task_create_client;
    std::shared_ptr<RetrieveClient> task_retrieve_client;
    std::shared_ptr<DeleteClient> task_delete_client;
    std::shared_ptr<DispatchClient> task_dispatch_client;
    std::shared_ptr<TareClient> task_tare_client;
};
}
