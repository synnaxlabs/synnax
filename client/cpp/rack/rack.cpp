// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <utility>

#include "google/protobuf/empty.pb.h"

#include "client/cpp/errors/errors.h"
#include "client/cpp/installation/proto.gen.h"
#include "client/cpp/rack/proto.gen.h"
#include "client/cpp/rack/rack.h"
#include "client/cpp/rack/update/proto.gen.h"
#include "client/cpp/task/task.h"
#include "x/cpp/errors/errors.h"

#include "core/pkg/api/rack/pb/rack.pb.h"
#include "core/pkg/service/rack/update/pb/rack_update.pb.h"
#include "core/pkg/transport/grpc/rack/rack.pb.h"

namespace synnax::rack {
Client::Client(
    std::unique_ptr<CreateClient> rack_create_client,
    std::unique_ptr<RetrieveClient> rack_retrieve_client,
    std::unique_ptr<DeleteClient> rack_delete_client,
    std::unique_ptr<DispatchClient> rack_dispatch_client,
    std::unique_ptr<WriteLogClient> rack_write_log_client,
    std::unique_ptr<CheckUpdateClient> rack_check_update_client,
    task::Client tasks
):
    rack_create_client(std::move(rack_create_client)),
    rack_retrieve_client(std::move(rack_retrieve_client)),
    rack_delete_client(std::move(rack_delete_client)),
    rack_dispatch_client(std::move(rack_dispatch_client)),
    rack_write_log_client(std::move(rack_write_log_client)),
    rack_check_update_client(std::move(rack_check_update_client)),
    tasks(std::move(tasks)) {}

std::pair<Rack, x::errors::Error>
Client::retrieve(const Key key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<Rack, x::errors::Error>
Client::retrieve(const std::string &name, const RetrieveOptions &options) const {
    return this->retrieve(Where{.name = name}, x::filter::one, options);
}

std::pair<std::vector<Rack>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto [pb_req, pb_err] = RetrieveRequest::from(where, options).to_proto();
    if (pb_err) return {std::vector<Rack>(), pb_err};
    grpc::rack::RetrieveRequest grpc_req;
    *grpc_req.mutable_request() = pb_req;
    auto [res, err] = rack_retrieve_client->send("/rack/retrieve", grpc_req);
    if (err) return {std::vector<Rack>(), err};
    auto [decoded, proto_err] = RetrieveResponse::from_proto(res);
    if (proto_err) return {std::vector<Rack>(), proto_err};
    for (auto &rack: decoded.racks)
        rack.tasks = this->tasks.scope_to_rack(rack.key);
    return {std::move(decoded.racks), x::errors::NIL};
}

std::pair<Rack, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    return errors::retrieve_one("rack", where, options, [&] {
        return this->retrieve(where, options);
    });
}

x::errors::Error Client::create(Rack &rack) const {
    auto req = grpc::rack::CreateRequest();
    auto [pb, pb_err] = rack.to_proto();
    if (pb_err) return pb_err;
    *req.add_racks() = pb;
    auto [res, err] = rack_create_client->send("/rack/create", req);
    if (err) return err;
    if (res.racks_size() == 0) return errors::unexpected_missing_error("rack");
    rack.key = res.racks().at(0).key();
    rack.tasks = this->tasks.scope_to_rack(rack.key);
    return x::errors::NIL;
}

std::pair<Rack, x::errors::Error> Client::create(const std::string &name) const {
    auto rack = Rack{.name = name};
    auto err = create(rack);
    return {rack, err};
}

x::errors::Error
Client::dispatch(const Key key, const std::vector<Action> &actions) const {
    grpc::rack::DispatchRequest req;
    req.set_key(key);
    for (const auto &action: actions) {
        auto [encoded, err] = x::json::encode(to_json(action));
        if (err) return err;
        req.add_actions(std::move(encoded));
    }
    return this->rack_dispatch_client->send("/rack/dispatch", req).second;
}

x::errors::Error Client::del(const Key key) const {
    auto req = grpc::rack::DeleteRequest();
    req.add_keys(key);
    return rack_delete_client->send("/rack/delete", req).second;
}

x::errors::Error
Client::write_log(const std::vector<installation::LogEntry> &entries) const {
    grpc::rack::WriteLogRequest req;
    for (const auto &entry: entries) {
        auto [pb, err] = entry.to_proto();
        if (err) return err;
        *req.add_entries() = std::move(pb);
    }
    return this->rack_write_log_client->send("/rack/log/write", req).second;
}

std::pair<update::Answer, x::errors::Error> Client::check_update(
    const update::Check &check,
    const std::chrono::system_clock::time_point deadline
) const {
    auto [req, req_err] = check.to_proto();
    if (req_err) return {{}, req_err};
    auto [res, err] = this->rack_check_update_client
                          ->send_until("/rack/update/check", req, deadline);
    if (err) return {{}, err};
    return update::Answer::from_proto(res);
}
}
