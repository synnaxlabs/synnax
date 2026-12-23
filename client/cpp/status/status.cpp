// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "google/protobuf/empty.pb.h"

#include "client/cpp/status/status.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "core/pkg/transport/grpc/status/status.pb.h"

namespace synnax::status {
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
    req.set_message(x::json::display_text(message));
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
