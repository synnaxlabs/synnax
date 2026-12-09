// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "client/cpp/errors/errors.h"
#include "client/cpp/opcua/server/proto.gen.h"
#include "client/cpp/opcua/server/server.h"

namespace synnax::opcua::server {
Client::Client(
    std::unique_ptr<CreateClient> create_client,
    std::unique_ptr<RetrieveClient> retrieve_client,
    std::unique_ptr<DispatchClient> dispatch_client,
    std::unique_ptr<DeleteClient> delete_client,
    std::shared_ptr<const connection::Versions> versions
):
    create_client(std::move(create_client)),
    retrieve_client(std::move(retrieve_client)),
    dispatch_client(std::move(dispatch_client)),
    delete_client(std::move(delete_client)),
    versions(std::move(versions)) {}

x::errors::Error Client::create(Server &server) const {
    ::grpc::opcua_server::CreateRequest req;
    auto [pb, pb_err] = server.to_proto();
    if (pb_err) return pb_err;
    *req.add_servers() = std::move(pb);
    auto [res, err] = this->create_client->send("/opcua/server/create", req);
    if (err) return err;
    if (res.servers_size() != 1)
        return errors::unexpected_missing_error("OPC UA server");
    auto [key, key_err] = Key::parse(res.servers(0).key());
    if (key_err) return key_err;
    server.key = key;
    return x::errors::NIL;
}

std::pair<std::vector<Action>, x::errors::Error>
Client::dispatch(const Key &key, const std::vector<Action> &actions) const {
    ::grpc::opcua_server::DispatchRequest req;
    req.set_key(key.to_string());
    for (const auto &action: actions)
        req.add_actions(to_json(action).dump());
    auto [res, err] = this->dispatch_client->send("/opcua/server/dispatch", req);
    if (err) return {{}, err};
    std::vector<Action> added;
    added.reserve(res.actions_size());
    for (const auto &encoded: res.actions()) {
        const x::json::Parser parser(encoded);
        added.push_back(parse_action(parser));
        if (const auto parse_err = parser.error()) return {{}, parse_err};
    }
    return {std::move(added), x::errors::NIL};
}

std::pair<Server, x::errors::Error>
Client::retrieve(const Key &key, const RetrieveOptions &options) const {
    return this->retrieve(Where{.key = key}, x::filter::one, options);
}

std::pair<std::vector<Server>, x::errors::Error>
Client::retrieve(const Where &where, const RetrieveOptions &options) const {
    auto [req, req_err] = RetrieveRequest::from(where, options).to_proto();
    if (req_err) return {{}, req_err};
    auto [res, err] = this->retrieve_client->send("/opcua/server/retrieve", req);
    if (err) return {{}, err};
    auto [decoded, decode_err] = RetrieveResponse::from_proto(res);
    if (decode_err) return {{}, this->versions->decode_error(decode_err)};
    return {std::move(decoded.servers), x::errors::NIL};
}

std::pair<Server, x::errors::Error> Client::retrieve(
    const Where &where,
    x::filter::One,
    const RetrieveOptions &options
) const {
    if (options.limit.has_value() || options.after.has_value())
        return {Server{}, errors::paged_one_error()};
    auto [servers, err] = this->retrieve(where, options);
    if (err) return {Server{}, err};
    if (const auto one_err = errors::check_one(
            "OPC UA server",
            where.to_json(),
            options.search_term,
            servers.size()
        ))
        return {Server{}, one_err};
    return {std::move(servers[0]), x::errors::NIL};
}

x::errors::Error Client::del(const std::vector<Key> &keys) const {
    ::grpc::opcua_server::DeleteRequest req;
    for (const auto &key: keys)
        req.add_keys(key.to_string());
    return this->delete_client->send("/opcua/server/delete", req).second;
}
}
