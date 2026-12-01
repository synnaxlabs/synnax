// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "client/cpp/errors/errors.h"
#include "client/cpp/ethercat/slave/slave.h"

namespace synnax::ethercat::slave {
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

x::errors::Error Client::create(std::vector<Slave> &slaves) const {
    grpc::ethercat_slave::CreateRequest req;
    for (const auto &s: slaves) {
        auto [pb, err] = s.to_proto();
        if (err) return err;
        *req.add_slaves() = pb;
    }
    auto [res, err] = this->create_client->send("/ethercat/slave/create", req);
    if (err) return err;
    if (res.slaves_size() != static_cast<int>(slaves.size()))
        return errors::unexpected_missing_error("slave");
    for (std::size_t i = 0; i < slaves.size(); i++) {
        auto [key, key_err] = x::uuid::UUID::parse(res.slaves(i).key());
        if (key_err) return key_err;
        slaves[i].key = key;
    }
    return x::errors::NIL;
}

x::errors::Error Client::create(Slave &slave) const {
    std::vector list{slave};
    if (const auto err = this->create(list)) return err;
    slave.key = list[0].key;
    return x::errors::NIL;
}

std::pair<Slave, x::errors::Error>
Client::retrieve(const Key &key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<std::vector<Slave>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto [req, req_err] = RetrieveRequest::from(where, options).to_proto();
    if (req_err) return {{}, req_err};
    auto [res, err] = this->retrieve_client->send("/ethercat/slave/retrieve", req);
    if (err) return {{}, err};
    auto [decoded, decode_err] = RetrieveResponse::from_proto(res);
    if (decode_err) return {{}, decode_err};
    return {std::move(decoded.slaves), x::errors::NIL};
}

std::pair<Slave, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    if (options.limit.has_value() || options.after.has_value())
        return {Slave{}, errors::paged_one_error()};
    auto [slaves, err] = this->retrieve(where, options);
    if (err) return {Slave{}, err};
    if (const auto one_err = errors::check_one(
            "slave",
            where.to_json(),
            options.search_term,
            slaves.size()
        ))
        return {Slave{}, one_err};
    return {std::move(slaves[0]), x::errors::NIL};
}

x::errors::Error
Client::dispatch(const Key &key, const std::vector<Action> &actions) const {
    grpc::ethercat_slave::DispatchRequest req;
    req.set_key(key.to_string());
    for (const auto &action: actions)
        req.add_actions(to_json(action).dump());
    return this->dispatch_client->send("/ethercat/slave/dispatch", req).second;
}

x::errors::Error Client::del(const std::vector<Key> &keys) const {
    grpc::ethercat_slave::DeleteRequest req;
    for (const auto &key: keys)
        req.add_keys(key.to_string());
    return this->delete_client->send("/ethercat/slave/delete", req).second;
}
}
