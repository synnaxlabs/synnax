// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/auth/apikey/apikey.h"
#include "client/cpp/auth/subject.h"

#include "core/pkg/transport/grpc/auth/auth.pb.h"

namespace synnax::auth::apikey {
std::pair<APIKey, x::errors::Error> from_pb(const grpc::auth::APIKey &pb) {
    auto [key, err] = Key::parse(pb.key());
    if (err) return {{}, err};
    APIKey api_key{
        .key = key,
        .subject = subject_from_pb(pb.subject()),
        .name = pb.name(),
        .created = x::telem::Timestamp(pb.created()),
        .expires = x::telem::Timestamp(pb.expires()),
        .rotated = x::telem::Timestamp(pb.rotated()),
    };
    if (pb.has_last_used()) api_key.last_used = x::telem::Timestamp(pb.last_used());
    if (pb.has_created_by()) api_key.created_by = subject_from_pb(pb.created_by());
    return {api_key, x::errors::NIL};
}

std::pair<New, x::errors::Error>
new_from_pb(const grpc::auth::APIKeyCreateResponse &res) {
    auto [key, err] = from_pb(res.key());
    if (err) return {{}, err};
    return {New{res.token(), key}, x::errors::NIL};
}

Client::Client(
    std::unique_ptr<CreateClient> create_client,
    std::unique_ptr<RetrieveClient> retrieve_client,
    std::unique_ptr<DeleteClient> delete_client
):
    create_client(std::move(create_client)),
    retrieve_client(std::move(retrieve_client)),
    delete_client(std::move(delete_client)) {}

std::pair<New, x::errors::Error> Client::create(
    const std::string &name,
    const resource::ID &subject,
    const Expiry &expiry
) const {
    grpc::auth::APIKeyCreateRequest req;
    req.set_name(name);
    if (!subject.is_zero()) subject_to_pb(subject, req.mutable_subject());
    if (const auto *lifetime = std::get_if<x::telem::TimeSpan>(&expiry))
        req.set_lifetime(lifetime->nanoseconds());
    else if (const auto *at = std::get_if<x::telem::Timestamp>(&expiry))
        req.set_at(at->nanoseconds());
    else
        req.mutable_longest();
    auto [res, err] = this->create_client->send("/auth/api-key/create", req);
    if (err) return {{}, err};
    return new_from_pb(res);
}

std::pair<std::vector<APIKey>, x::errors::Error>
Client::retrieve(const std::vector<resource::ID> &subjects) const {
    grpc::auth::APIKeyRetrieveRequest req;
    for (const auto &s: subjects)
        subject_to_pb(s, req.add_subjects());
    auto [res, err] = this->retrieve_client->send("/auth/api-key/retrieve", req);
    if (err) return {{}, err};
    std::vector<APIKey> keys;
    keys.reserve(res.keys_size());
    for (const auto &k: res.keys()) {
        auto [key, key_err] = from_pb(k);
        if (key_err) return {{}, key_err};
        keys.push_back(key);
    }
    return {keys, x::errors::NIL};
}

x::errors::Error Client::del(const std::vector<Key> &keys) const {
    grpc::auth::APIKeyDeleteRequest req;
    for (const auto &k: keys)
        req.add_keys(k.to_string());
    return this->delete_client->send("/auth/api-key/delete", req).second;
}
}
