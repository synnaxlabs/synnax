// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <utility>

#include "client/cpp/errors/errors.h"
#include "client/cpp/task/proto.gen.h"
#include "client/cpp/task/task.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/struct.h"

#include "core/pkg/api/task/pb/task.pb.h"
#include "core/pkg/transport/grpc/task/task.pb.h"

namespace synnax::task {
std::pair<Task, x::errors::Error>
Client::retrieve(const Key key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<Task, x::errors::Error>
Client::retrieve(const std::string &name, const RetrieveOptions &options) const {
    return this->retrieve(Where{.name = name}, x::filter::one, options);
}

std::pair<std::vector<Task>, x::errors::Error> Client::retrieve(
    const std::vector<std::string> &names,
    const RetrieveOptions &options
) const {
    return this->retrieve(Where{.name = names}, options);
}

std::pair<std::vector<Task>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto scoped = where;
    if (this->rack != 0) scoped = std::move(scoped) && Where{.rack = this->rack};
    auto [pb_req, pb_err] = RetrieveRequest::from(std::move(scoped), options)
                                .to_proto();
    if (pb_err) return {std::vector<Task>(), pb_err};
    grpc::task::RetrieveRequest grpc_req;
    *grpc_req.mutable_request() = pb_req;
    auto [res, err] = task_retrieve_client->send("/task/retrieve", grpc_req);
    if (err) return {std::vector<Task>(), err};
    auto [decoded, proto_err] = RetrieveResponse::from_proto(res);
    if (proto_err) return {std::vector<Task>(), proto_err};
    return {std::move(decoded.tasks), x::errors::NIL};
}

std::pair<Task, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    return errors::retrieve_one("task", where, options, [&] {
        return this->retrieve(where, options);
    });
}

x::errors::Error Client::create(Task &task) const {
    if (!task.rack.has_value() && this->rack != 0) task.rack = this->rack;
    auto req = grpc::task::CreateRequest();
    auto [pb, pb_err] = task.to_proto();
    if (pb_err) return pb_err;
    *req.add_tasks() = pb;
    auto [res, err] = task_create_client->send("/task/create", req);
    if (err) return err;
    if (res.tasks_size() == 0) return errors::unexpected_missing_error("task");
    auto [key, key_err] = x::uuid::UUID::parse(res.tasks().at(0).key());
    if (key_err) return key_err;
    task.key = key;
    task.config_hash = res.tasks().at(0).config_hash();
    return x::errors::NIL;
}

x::errors::Error
Client::dispatch(const Key key, const std::vector<Action> &actions) const {
    grpc::task::DispatchRequest req;
    req.set_key(key.to_string());
    for (const auto &action: actions) {
        auto [encoded, err] = x::json::encode(to_json(action));
        if (err) return err;
        req.add_actions(std::move(encoded));
    }
    return this->task_dispatch_client->send("/task/dispatch", req).second;
}

x::errors::Error Client::tare(
    const Key key,
    const std::vector<Tare> &tares,
    const std::vector<channel::Key> &clear,
    const std::optional<std::chrono::system_clock::time_point> deadline
) const {
    grpc::task::TareRequest req;
    req.set_key(key.to_string());
    for (const auto &tare: tares) {
        auto [encoded, err] = tare.to_proto();
        if (err) return err;
        *req.add_tares() = std::move(encoded);
    }
    req.mutable_clear()->Add(clear.begin(), clear.end());
    return this->task_tare_client->send_with("/task/tare", req, {.deadline = deadline})
        .second;
}

x::errors::Error Client::del(const Key key) const {
    auto req = grpc::task::DeleteRequest();
    req.add_keys(key.to_string());
    auto [res, err] = task_delete_client->send("/task/delete", req);
    return err;
}
}
