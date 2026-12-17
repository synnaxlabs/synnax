// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "google/protobuf/empty.pb.h"

#include "client/cpp/errors/errors.h"
#include "client/cpp/status/proto.gen.h"
#include "client/cpp/status/status.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "core/pkg/api/status/pb/status.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"

namespace synnax::status {
x::errors::Error Client::set_json(Status<x::json::json> &status) const {
    grpc::status::SetRequest req;
    auto [pb, pb_err] = status.to_proto();
    if (pb_err) return pb_err;
    *req.add_statuses() = pb;
    auto [res, err] = this->set_client->send("/status/set", req);
    if (err) return err;
    if (res.statuses_size() == 0) return errors::unexpected_missing_error("status");
    auto [decoded, decode_err] = Status<x::json::json>::from_proto(res.statuses(0));
    if (decode_err) return decode_err;
    status = std::move(decoded);
    return x::errors::NIL;
}

std::pair<std::size_t, x::errors::Error>
Client::set_json(std::vector<Status<x::json::json>> &statuses) const {
    grpc::status::SetRequest req;
    req.mutable_statuses()->Reserve(static_cast<int>(statuses.size()));
    for (const auto &s: statuses) {
        auto [pb, pb_err] = s.to_proto();
        if (pb_err) return {0, {pb_err, "status " + s.key + ": " + pb_err.data()}};
        *req.add_statuses() = pb;
    }
    auto [res, err] = this->set_client->send("/status/set", req);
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
Client::retrieve_json(const Where &where, const RetrieveOptions &options) const {
    auto [pb_req, pb_err] = RetrieveRequest::from(where, options).to_proto();
    if (pb_err) return {{}, pb_err};
    grpc::status::RetrieveRequest grpc_req;
    *grpc_req.mutable_request() = pb_req;
    auto [res, err] = this->retrieve_client->send("/status/retrieve", grpc_req);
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

x::errors::Error Client::del(const std::vector<std::string> &keys) const {
    grpc::status::DeleteRequest req;
    req.mutable_keys()->Add(keys.begin(), keys.end());
    return this->delete_client->send("/status/delete", req).second;
}

std::pair<SetByKeyOrNameResult, x::errors::Error> Client::set_by_key_or_name(
    const std::string &key_or_name,
    const std::string &message,
    const std::string &variant,
    const x::telem::Timestamp time,
    const std::optional<x::telem::TimeSpan> timeout
) const {
    grpc::status::SetByKeyOrNameRequest req;
    req.set_key_or_name(key_or_name);
    req.set_message(message);
    req.set_variant(variant);
    req.set_time(time.nanoseconds());
    const std::string target = "/status/set_by_key_or_name";
    auto [res, err] = timeout.has_value()
                        ? this->set_by_key_or_name_client->send_until(
                              target,
                              req,
                              std::chrono::time_point_cast<
                                  std::chrono::system_clock::duration>(
                                  std::chrono::system_clock::now() + timeout->chrono()
                              )
                          )
                        : this->set_by_key_or_name_client->send(target, req);
    if (err) return {SetByKeyOrNameResult{}, err};
    return {SetByKeyOrNameResult{res.key(), res.multiple_matches()}, x::errors::NIL};
}
}
