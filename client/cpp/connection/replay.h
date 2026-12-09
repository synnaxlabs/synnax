// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <functional>
#include <memory>
#include <mutex>
#include <string>
#include <unordered_map>
#include <utility>

#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "core/pkg/transport/grpc/connectivity/connectivity.pb.h"

namespace synnax::connection {
/// @brief holds the routes that the last answered check listed, and reports whether a
/// request is safe to send again after the Core may have received it. Before the first
/// answer, and against a Core that lists no routes, it allows no request. Safe to use
/// from many threads.
class Replayable {
    mutable std::mutex mu;
    /// @brief the hash of the routes held, which the next check sends.
    std::string route_hash;
    /// @brief maps the path of each route to whether it is keyed.
    std::unordered_map<std::string, bool> keyed;

public:
    /// @brief returns the hash of the routes held.
    [[nodiscard]] std::string hash() const;

    /// @brief takes the routes and hash of an answered check. The Core leaves out the
    /// routes when the check held their hash. A Core that sends no hash, or another
    /// hash with no routes, leaves no routes held.
    void update(const grpc::connectivity::CheckResponse &res);

    /// @brief reports whether a request to target is safe to send again. A keyed route
    /// also needs an idempotency key in params.
    [[nodiscard]] bool allows(
        const std::string &target,
        const std::unordered_map<std::string, std::string> &params
    ) const;
};

/// @brief sends a unary request again after the Core is unreachable, or while an
/// earlier send of a keyed create still runs, when replayable allows its target, up to
/// breaker.max_retries times on the backoff of breaker. sleep waits out each backoff.
class ReplayMiddleware final : public freighter::Middleware {
    std::shared_ptr<Replayable> replayable;
    x::breaker::Config breaker;
    std::function<void(x::telem::TimeSpan)> sleep;

public:
    ReplayMiddleware(
        std::shared_ptr<Replayable> replayable,
        x::breaker::Config breaker,
        std::function<void(x::telem::TimeSpan)> sleep
    );

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override;
};
}
