// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <mutex>
#include <string>

#include "google/protobuf/message.h"

#include "x/cpp/errors/errors.h"

namespace synnax::connection {
/// @brief the version of this client and the last version that the Core reported.
/// Safe to use from many threads.
class Versions {
    const std::string client;
    mutable std::mutex mu;
    std::string core;
    std::atomic<bool> differ{true};

public:
    /// @param client the version of this client.
    explicit Versions(std::string client);

    /// @brief sets the version that the Core reported.
    void set_core(std::string version);

    /// @brief marks the version of the Core as not known, such as when the Core does
    /// not answer, since it can come back at another version. Until the next set_core,
    /// skewed returns true.
    void forget_core();

    /// @returns the version of this client.
    [[nodiscard]] const std::string &client_version() const { return this->client; }

    /// @returns true when the version of the Core is not known, or when the Core
    /// reported a version other than the version of this client.
    [[nodiscard]] bool skewed() const {
        return this->differ.load(std::memory_order_relaxed);
    }

    /// @returns a DECODE error with both versions when skewed is true and msg holds an
    /// enum value or a union variant that this client does not know, and NIL
    /// otherwise. When skewed is false, it returns NIL without reading msg.
    [[nodiscard]] x::errors::Error check(const google::protobuf::Message &msg) const;

    /// @returns err, an error from decoding a reply of the Core, with the versions of
    /// the Core and of this client after its message. The type of err does not change,
    /// so the result matches each error that err matches. Returns NIL for NIL.
    [[nodiscard]] x::errors::Error decode_error(const x::errors::Error &err) const;
};
}
