// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <utility>
#include <vector>

#include "client/cpp/auth/session/session.h"

#include "core/pkg/transport/grpc/auth/auth.pb.h"

namespace synnax::auth::session {
Client::Client(std::unique_ptr<SessionDeleteClient> delete_client):
    delete_client(std::move(delete_client)) {}

x::errors::Error Client::del(const std::vector<SessionKey> &keys) const {
    grpc::auth::SessionDeleteRequest req;
    for (const auto &key: keys)
        req.add_keys(key.to_string());
    return this->delete_client->send("/auth/session/delete", req).second;
}
}
