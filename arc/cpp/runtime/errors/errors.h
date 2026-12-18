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
#include <optional>
#include <string>

#include "x/cpp/errors/errors.h"

#include "arc/cpp/errors/errors.h"

namespace arc::runtime::errors {
/// @brief Callback invoked when a runtime error or warning occurs.
using Handler = std::function<void(const x::errors::Error &)>;
/// @brief No-op error handler for testing.
inline const Handler noop_handler = [](const x::errors::Error &) {};
/// @brief Base error type for all arc runtime errors.
inline const auto BASE = arc::errors::BASE.sub("runtime");
/// @brief Queue capacity exceeded, data will be lost.
inline const auto QUEUE_FULL = BASE.sub("queue_full");
/// @brief Input queue capacity exceeded.
inline const auto QUEUE_FULL_INPUT = QUEUE_FULL.sub("input");
/// @brief Output queue capacity exceeded.
inline const auto QUEUE_FULL_OUTPUT = QUEUE_FULL.sub("output");
/// @brief WASM code called panic(), execution cannot continue.
inline const auto WASM_PANIC = BASE.sub("wasm_panic");
/// @brief WASM execution trapped.
inline const auto WASM_TRAP = BASE.sub("wasm_trap");
/// @brief WASM execution used its whole loop budget in one cycle.
inline const auto LOOP_BUDGET = WASM_TRAP.sub("loop_budget");
/// @brief a node divided an integer by zero.
inline const auto DIVIDE_BY_ZERO = BASE.sub("divide_by_zero");
/// @brief the runtime stopped a WASM call that was still running.
inline const auto INTERRUPTED = BASE.sub("interrupted");
/// @brief the runtime was closed and accepts no more input.
inline const auto CLOSED = BASE.sub("closed");
/// @brief Non-fatal warning base type - execution continues.
inline const auto WARNING = BASE.sub("warning");
/// @brief Multiple frames arrived for same channel in one cycle, older data discarded.
inline const auto DATA_DROPPED = WARNING.sub("data_dropped");
/// @brief A filter cutoff is near the Nyquist frequency of its samples.
inline const auto NEAR_NYQUIST = WARNING.sub("near_nyquist");

/// @brief returns the status message of a warning that has its own, or nothing. The
/// data of the warning is the status description.
inline std::optional<std::string> warning_message(const x::errors::Error &err) {
    if (err.matches(NEAR_NYQUIST)) return "Cutoff is near the Nyquist limit";
    return std::nullopt;
}
}
