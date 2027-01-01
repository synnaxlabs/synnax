// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <utility>
#include <vector>

#include "client/cpp/auth/auth.h"
#include "x/cpp/errors/errors.h"

namespace synnax::auth::session {
/// @brief ends sessions.
class Client {
    std::unique_ptr<SessionDeleteClient> delete_client;

public:
    explicit Client(std::unique_ptr<SessionDeleteClient> delete_client);

    /// @brief ends the given sessions. Unknown keys are ignored. Returns an
    /// access-denied error when the client may not end another subject's sessions.
    /// Ending the client's own session makes the next request log in again.
    [[nodiscard]] x::errors::Error del(const std::vector<SessionKey> &keys) const;
};
}
