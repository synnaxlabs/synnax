// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <mutex>
#include <string>

#include "x/cpp/errors/errors.h"

namespace synnax::connection {
/// @brief the version of this client and the last version that the Core reported.
/// Safe to use from many threads.
class Versions {
    const std::string client;
    mutable std::mutex mu;
    std::string core;

public:
    /// @param client the version of this client.
    explicit Versions(std::string client);

    /// @brief sets the version that the Core reported.
    void set_core(std::string version);

    /// @returns the version of this client.
    [[nodiscard]] const std::string &client_version() const { return this->client; }

    /// @returns err, an error from decoding a reply of the Core, with the versions of
    /// the Core and of this client after its message. The type of err does not change,
    /// so the result matches each error that err matches. Returns NIL for NIL.
    [[nodiscard]] x::errors::Error decode_error(const x::errors::Error &err) const;
};
}
