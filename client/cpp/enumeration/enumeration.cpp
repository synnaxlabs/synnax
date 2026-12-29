// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <utility>
#include <vector>

#include "client/cpp/enumeration/enumeration.h"
#include "client/cpp/enumeration/proto.gen.h"
#include "client/cpp/errors/errors.h"

#include "core/pkg/api/enumeration/pb/enumeration.pb.h"

namespace synnax::enumeration {
std::pair<Enumeration, x::errors::Error> Client::retrieve(const Key &key) const {
    const Where where{.key = key};
    auto [enums, err] = this->retrieve(where);
    if (err) return {Enumeration{}, err};
    if (const auto one_err = errors::check_one(
            "enumeration",
            where.to_json(),
            "",
            enums.size()
        ))
        return {Enumeration{}, one_err};
    return {std::move(enums[0]), x::errors::NIL};
}

std::pair<std::vector<Enumeration>, x::errors::Error>
Client::retrieve(const std::vector<Key> &keys) const {
    if (keys.empty()) return {std::vector<Enumeration>(), x::errors::NIL};
    return this->retrieve(Where{.key = keys});
}

std::pair<std::vector<Enumeration>, x::errors::Error>
Client::retrieve(const Where &where) const {
    auto [req, req_err] = RetrieveRequest::from(where).to_proto();
    if (req_err) return {std::vector<Enumeration>(), req_err};
    auto [res, err] = this->retrieve_client->send("/enumeration/retrieve", req);
    if (err) return {std::vector<Enumeration>(), err};
    auto [decoded, decode_err] = RetrieveResponse::from_proto(res);
    if (decode_err) return {std::vector<Enumeration>(), decode_err};
    return {std::move(decoded.enumerations), x::errors::NIL};
}
}
