// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "client/cpp/ranger/kv/kv.h"
#include "x/cpp/errors/errors.h"

namespace synnax::ranger::kv {
std::pair<std::string, x::errors::Error> Client::get(const std::string &key) const {
    auto req = grpc::kv::RetrieveRequest();
    req.add_keys(key);
    req.set_range(this->range_key.to_string());
    auto [res, err] = this->retrieve_client->send("/range/kv/retrieve", req);
    if (err) return {"", err};
    return {res.pairs().at(0).value(), err};
}

x::errors::Error
Client::create(const std::string &key, const std::string &value) const {
    auto req = grpc::kv::CreateRequest();
    auto *const pair = req.add_pairs();
    pair->set_key(key);
    pair->set_value(value);
    pair->set_range(this->range_key.to_string());
    auto [res, err] = this->create_client->send("/range/kv/create", req);
    return err;
}

x::errors::Error Client::del(const std::string &key) const {
    auto req = grpc::kv::DeleteRequest();
    req.set_range(this->range_key.to_string());
    req.add_keys(key);
    auto [res, err] = this->delete_client->send("/range/kv/delete", req);
    return err;
}
}
