// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <filesystem>

#include <sys/types.h>

namespace driver::daemon {
/// @returns whether the parent of pid is the supervisor of the Driver service on NI
/// Linux Real-Time, whose PID the init script writes to pid_file.
bool supervised(pid_t pid, const std::filesystem::path &pid_file);
}
