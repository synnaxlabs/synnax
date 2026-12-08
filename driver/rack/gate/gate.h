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
#include <utility>

#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"

namespace driver::rack::gate {
/// @brief the error of each call that a closed gate holds.
const x::errors::Error HELD = x::errors::Error(
    freighter::UNREACHABLE,
    "the Driver holds calls to the Core until it checks the Core again"
);

/// @brief middleware that fails each call with HELD while it is closed, so that callers
/// treat the Core as unreachable. Safe for concurrent use. A call that started before
/// close keeps running.
class Gate final : public freighter::Middleware {
    std::atomic<bool> is_closed = false;

public:
    /// @brief makes each later call fail with HELD.
    void close() { this->is_closed = true; }

    /// @brief lets later calls reach the Core.
    void open() { this->is_closed = false; }

    /// @returns true while the gate holds calls.
    [[nodiscard]] bool closed() const { return this->is_closed; }

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        if (this->is_closed) return {std::move(context), HELD};
        return next(std::move(context));
    }
};
}
