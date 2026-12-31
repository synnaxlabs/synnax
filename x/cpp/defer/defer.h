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

namespace x::defer {
/// @brief runs a function when it goes out of scope, through normal exit, return, or
/// exception, like Go's defer. It cannot change return values.
class defer {
    std::function<void()> fn;

public:
    ~defer() { fn(); }

    /// @brief creates a defer that runs fn when it is destroyed.
    [[nodiscard]] explicit defer(const std::function<void()> &fn): fn(fn) {}

    // Prevent copying to avoid multiple executions of the deferred function
    defer(const defer &) = delete;
    defer &operator=(const defer &) = delete;
};
}
