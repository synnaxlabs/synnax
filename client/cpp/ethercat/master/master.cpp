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
#include "client/cpp/ethercat/master/master.h"
#include "client/cpp/ethercat/master/proto.gen.h"

#include "core/pkg/api/ethercat/master/pb/ethercat_master.pb.h"
#include "core/pkg/transport/grpc/ethercat/master/master.pb.h"

namespace synnax::ethercat::master {
Client::Client(
    std::unique_ptr<CreateClient> create_client,
    std::unique_ptr<RetrieveClient> retrieve_client,
    std::unique_ptr<DispatchClient> dispatch_client,
    std::unique_ptr<DeleteClient> delete_client
):
    create_client(std::move(create_client)),
    retrieve_client(std::move(retrieve_client)),
    dispatch_client(std::move(dispatch_client)),
    delete_client(std::move(delete_client)) {}

x::errors::Error
Client::create(std::vector<Master> &masters, const CreateOptions &options) const {
    grpc::ethercat_master::CreateRequest req;
    for (const auto &m: masters) {
        auto [pb, err] = m.to_proto();
        if (err) return err;
        *req.add_masters() = std::move(pb);
    }
    req.set_rename_if_taken(options.rename_if_taken);
    auto [res, err] = this->create_client->send("/ethercat/master/create", req);
    if (err) return err;
    if (res.masters_size() != static_cast<int>(masters.size()))
        return errors::unexpected_missing_error("master");
    for (std::size_t i = 0; i < masters.size(); i++) {
        auto [key, key_err] = x::uuid::UUID::parse(res.masters(i).key());
        if (key_err) return key_err;
        masters[i].key = key;
        masters[i].name = res.masters(i).name();
    }
    return x::errors::NIL;
}

x::errors::Error Client::create(Master &master, const CreateOptions &options) const {
    std::vector list{master};
    if (const auto err = this->create(list, options)) return err;
    master.key = list[0].key;
    master.name = list[0].name;
    return x::errors::NIL;
}

std::pair<Master, x::errors::Error>
Client::retrieve(const Key &key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<std::vector<Master>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto [req, req_err] = RetrieveRequest::from(where, options).to_proto();
    if (req_err) return {{}, req_err};
    auto [res, err] = this->retrieve_client->send("/ethercat/master/retrieve", req);
    if (err) return {{}, err};
    auto [decoded, decode_err] = RetrieveResponse::from_proto(res);
    if (decode_err) return {{}, decode_err};
    return {std::move(decoded.masters), x::errors::NIL};
}

std::pair<Master, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    return errors::retrieve_one("master", where, options, [&] {
        return this->retrieve(where, options);
    });
}

x::errors::Error
Client::dispatch(const Key &key, const std::vector<Action> &actions) const {
    grpc::ethercat_master::DispatchRequest req;
    req.set_key(key.to_string());
    for (const auto &action: actions) {
        auto [encoded, err] = x::json::encode(to_json(action));
        if (err) return err;
        req.add_actions(std::move(encoded));
    }
    return this->dispatch_client->send("/ethercat/master/dispatch", req).second;
}

x::errors::Error Client::del(const std::vector<Key> &keys) const {
    grpc::ethercat_master::DeleteRequest req;
    for (const auto &key: keys)
        req.add_keys(key.to_string());
    return this->delete_client->send("/ethercat/master/delete", req).second;
}
}
