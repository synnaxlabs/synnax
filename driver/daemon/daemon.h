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
#include <functional>
#include <string>

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"

namespace driver::daemon {
/// @brief the application's main logic. Returns the process exit code.
using ApplicationCallback = std::function<int()>;

/// @brief status codes reported to the system service manager.
enum class Status {
    INITIALIZING,
    READY,
    RUNNING,
    STOPPING,
    ERROR_ // ERROR is already a reserved macro in <winerror.h>
};

struct Config {
    /// @brief how often to send watchdog notifications, in seconds.
    int watchdog_interval = 10;
    /// @brief the application's main logic callback.
    ApplicationCallback callback;
};

/// @brief returns true when the Driver service is installed on this computer.
bool installed();

x::errors::Error install_service();

x::errors::Error uninstall_service();

x::errors::Error start_service();

x::errors::Error stop_service();

x::errors::Error restart_service();

x::errors::Error view_logs();

x::errors::Error status();

/// @brief sets the variables in the Driver's environment file into the process
/// environment, so login reads the same variables as the service. A variable already in
/// the environment is kept. Does nothing where the service reads no environment file:
/// on Windows, and on macOS while the service is not installed.
x::errors::Error load_env();

/// @brief tells if this process can replace its own binary and come back.
/// @returns NIL, or why it cannot and what to do about it.
x::errors::Error can_update();

/// @returns the platform in the name of this Driver's release file, such as linux.
std::string platform();

/// @brief the directory in which this process puts a release file to install, with its
/// two signature files beside it.
std::filesystem::path update_dir();

/// @brief deletes all that an update which did not finish left behind. The Driver calls
/// it when it starts.
x::errors::Error clear_update();

/// @brief puts a release file from update_dir in the place of the binary of the
/// service. The caller checked its signatures. The process then exits with an error, so
/// its service starts the new binary. If another task started, it goes on, and a later
/// call can install again.
/// @returns NIL when the new binary is in place, update::UNKNOWN_OUTCOME when it can be
/// in place, or else why the old one still is.
x::errors::Error
install_update(const std::filesystem::path &release, x::breaker::Breaker &breaker);

/// @brief does the part of an update that needs root, for the service manager. Only
/// Linux needs it.
x::errors::Error serve_update();

/// @brief runs the application as a daemon with the given configuration. Returns the
/// exit code of the callback, or 1 when it throws or the daemon cannot start.
int run(const Config &config);
}
