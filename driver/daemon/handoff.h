// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <filesystem>
#include <string>

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"

#include "driver/update/statement.h"

/// @brief how a Driver that does not have the right to replace its own binary asks a
/// job of root to do it. The job checks its own copy of the release, and never stops or
/// starts the Driver.
namespace driver::daemon::handoff {
/// @brief the service manager starts the job when it finds this file in the runtime
/// directory of the service. A reboot and a stop of the service delete it, so the job
/// never acts late.
const std::string TRIGGER_FILE = "update";

/// @brief the files that the Driver and the job share.
struct Paths {
    /// @brief the directory in which the Driver puts the release file, with its two
    /// signature files beside it.
    std::filesystem::path staged;
    /// @brief the file with which the Driver starts the job.
    std::filesystem::path trigger;
    /// @brief the file with which the job answers. Only root can write to its
    /// directory.
    std::filesystem::path answer;
    /// @brief the binary to replace. Only root can write to its directory.
    std::filesystem::path binary;
};

/// @brief how long the Driver waits for the job.
struct Timeouts {
    /// @brief until the job takes the trigger.
    std::chrono::milliseconds start = std::chrono::seconds(15);
    /// @brief until the job answers, once it has the trigger. The service manager ends
    /// the job before that.
    std::chrono::milliseconds answer = std::chrono::seconds(75);
};

/// @brief asks the job to install the release file called name in paths.staged, and
/// waits for its answer. The Driver calls it.
/// @returns NIL when the new binary is in place, update::UNKNOWN_OUTCOME when the job
/// took the trigger and did not answer, or else why the old binary is still in place.
[[nodiscard]] x::errors::Error install(
    const Paths &paths,
    const std::string &name,
    x::breaker::Breaker &breaker,
    const Timeouts &timeouts = {}
);

/// @brief deletes the trigger and all in paths.staged. The Driver calls it when it
/// starts, so nothing of an update that it did not finish stays.
[[nodiscard]] x::errors::Error clear(const Paths &paths);

/// @brief does what the trigger asks, then writes the answer. It refuses a trigger
/// older than a minute, and a file that does not match both of its signatures. The job
/// calls it.
/// @returns why the job installed nothing.
[[nodiscard]] x::errors::Error
serve(const Paths &paths, const update::Keys &keys = update::release_keys());
}
