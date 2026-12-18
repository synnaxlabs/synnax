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

#include "client/cpp/control/control.h"

#include "core/pkg/transport/grpc/control/control.pb.h"

namespace synnax::control {
std::pair<std::vector<State>, x::errors::Error>
Client::retrieve(const std::vector<synnax::channel::Key> &keys) const {
    grpc::control::RetrieveRequest req;
    req.mutable_keys()->Reserve(static_cast<int>(keys.size()));
    for (const auto key: keys)
        req.add_keys(key);
    auto [res, err] = this->retrieve_client->send("/control/retrieve", req);
    if (err) return {{}, err};
    std::vector<State> states;
    states.reserve(res.states_size());
    for (const auto &pb: res.states()) {
        auto [subject, subject_err] = x::control::Subject::from_proto(pb.subject());
        if (subject_err) return {{}, subject_err};
        states.push_back(
            State{
                .subject = subject,
                .resource = pb.resource(),
                .authority = static_cast<x::control::Authority>(pb.authority()),
            }
        );
    }
    return {states, x::errors::NIL};
}
}
