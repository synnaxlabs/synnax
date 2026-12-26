// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/errors/errors.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/uuid/uuid.h"

namespace synnax::common {
/// @brief encodes the request to Protobuf, sends it to the target through the client,
/// and decodes the response.
template<typename Response, typename Client, typename Request>
std::pair<Response, x::errors::Error>
send(Client &client, const std::string &target, const Request &request) {
    auto [req, req_err] = request.to_proto();
    if (req_err) return {Response{}, req_err};
    auto [res, err] = client.send(target, req);
    if (err) return {Response{}, err};
    return Response::from_proto(res);
}

/// @brief encodes each action to JSON and adds it to the actions of the request.
template<typename Request, typename Action>
x::errors::Error add_actions(Request &request, const std::vector<Action> &actions) {
    for (const auto &action: actions) {
        auto [encoded, err] = x::json::encode(to_json(action));
        if (err) return err;
        request.add_actions(std::move(encoded));
    }
    return x::errors::NIL;
}

/// @brief sets the key of each record to the key of the record the Core created for
/// it, in order.
/// @param name the name of the record kind, used in the error message.
template<typename Record, typename Created>
x::errors::Error set_keys(
    const std::string &name,
    std::vector<Record> &records,
    const Created &created
) {
    if (static_cast<std::size_t>(created.size()) != records.size())
        return errors::unexpected_missing_error(name);
    for (std::size_t i = 0; i < records.size(); i++) {
        auto [key, err] = x::uuid::UUID::parse(created[static_cast<int>(i)].key());
        if (err) return err;
        records[i].key = key;
    }
    return x::errors::NIL;
}
}
