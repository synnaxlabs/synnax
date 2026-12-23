// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstddef>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/errors/errors.h"
#include "client/cpp/status/proto.gen.h"
#include "client/cpp/status/wire.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

#include "core/pkg/api/status/pb/status.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"

namespace synnax::status::wire {
namespace {
/// @brief converts status to protobuf, with its display text as valid UTF-8, since
/// protobuf refuses a string that is not. The key and the owner stay exact.
std::pair<::service::status::pb::Status, x::errors::Error>
encode(const Status<x::json::json> &status) {
    auto [pb, err] = status.to_proto();
    if (err) return {{}, err};
    pb.set_name(x::json::display_text(status.name));
    pb.set_message(x::json::display_text(status.message));
    pb.set_description(x::json::display_text(status.description));
    return {std::move(pb), x::errors::NIL};
}
}

x::errors::Error set(SetClient &client, Status<x::json::json> &status) {
    grpc::status::SetRequest req;
    auto [pb, pb_err] = encode(status);
    if (pb_err) return pb_err;
    *req.add_statuses() = std::move(pb);
    auto [res, err] = client.send("/status/set", req);
    if (err) return err;
    if (res.statuses_size() == 0) return errors::unexpected_missing_error("status");
    auto [decoded, decode_err] = Status<x::json::json>::from_proto(res.statuses(0));
    if (decode_err) return decode_err;
    status = std::move(decoded);
    return x::errors::NIL;
}

std::pair<std::size_t, x::errors::Error>
set(SetClient &client, std::vector<Status<x::json::json>> &statuses) {
    grpc::status::SetRequest req;
    req.mutable_statuses()->Reserve(static_cast<int>(statuses.size()));
    for (const auto &s: statuses) {
        auto [pb, pb_err] = encode(s);
        if (pb_err) return {0, {pb_err, "status " + s.key + ": " + pb_err.data()}};
        *req.add_statuses() = std::move(pb);
    }
    auto [res, err] = client.send("/status/set", req);
    if (err) return {0, err};
    const auto n = std::min(
        static_cast<std::size_t>(res.statuses_size()),
        statuses.size()
    );
    for (std::size_t i = 0; i < n; i++) {
        auto [decoded, decode_err] = Status<x::json::json>::from_proto(
            res.statuses(static_cast<int>(i))
        );
        if (decode_err) return {i, decode_err};
        statuses[i] = std::move(decoded);
    }
    return {n, x::errors::NIL};
}

std::pair<std::vector<Status<x::json::json>>, x::errors::Error>
retrieve(RetrieveClient &client, const Where &where, const RetrieveOptions &options) {
    auto [pb_req, pb_err] = RetrieveRequest::from(where, options).to_proto();
    if (pb_err) return {{}, pb_err};
    grpc::status::RetrieveRequest grpc_req;
    *grpc_req.mutable_request() = std::move(pb_req);
    auto [res, err] = client.send("/status/retrieve", grpc_req);
    if (err) return {{}, err};
    std::vector<Status<x::json::json>> statuses;
    statuses.reserve(res.statuses_size());
    for (const auto &pb_status: res.statuses()) {
        auto [decoded, decode_err] = Status<x::json::json>::from_proto(pb_status);
        if (decode_err) return {{}, decode_err};
        statuses.push_back(std::move(decoded));
    }
    return {std::move(statuses), x::errors::NIL};
}
}
