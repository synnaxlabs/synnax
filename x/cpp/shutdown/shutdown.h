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
#include <chrono>
#include <condition_variable>
#include <mutex>

/// @brief shutdown implements a utility for listening to various shutdown signals
/// in order to gracefully exit a program. By default, it listens to SIGINT, SIGTERM,
/// and for the user to type STOP into stdin. These can be enabled or disabled as
/// needed.
namespace x::shutdown {
/// @brief internal namespace. do not use directly.
namespace details {
// These need to be declared as extern and defined in os-specific cpp files
// so that we don't cause internal linkage issues.
// NOLINTBEGIN(cppcoreguidelines-avoid-non-const-global-variables): signal handlers can
// only reach global state.
extern std::mutex shutdown_mutex;
extern std::condition_variable shutdown_cv;
extern bool should_stop;
/// @brief set by a signal handler, which cannot lock shutdown_mutex.
extern std::atomic<bool> signaled;
static_assert(std::atomic<bool>::is_always_lock_free);
// NOLINTEND(cppcoreguidelines-avoid-non-const-global-variables)

/// @brief platform specific implementation that registers relevant signal
/// handlers.
void listen_signal();

/// @brief platform specific implementation that listens for stdin input. This
/// function should block as polls inputs until the user types STOP or the
/// should_shutdown function returns true.
void listen_stdin();

/// @brief returns true if the shutdown condition has been signaled.
inline bool should_shutdown() {
    std::lock_guard lock(shutdown_mutex);
    return should_stop || signaled.load();
}
}

/// @brief signals the shutdown condition to all listeners.
inline void signal_shutdown() {
    {
        std::lock_guard lock(details::shutdown_mutex);
        details::should_stop = true;
    }
    details::shutdown_cv.notify_all();
}

/// @brief listens for shutdown signals from SIGINT, SIGTERM, and stdin.
/// @param sig_enabled whether to listen for SIGINT and SIGTERM signals. Default is
/// true.
/// @param stdin_enabled whether to listen for stdin input. Default is true. On Windows,
/// a broken stdin pipe ends the process at once.
inline void listen(const bool sig_enabled = true, const bool stdin_enabled = true) {
    if (sig_enabled) details::listen_signal();
    if (stdin_enabled) {
        details::listen_stdin();
        return;
    }
    std::unique_lock lock(details::shutdown_mutex);
    // A signal handler cannot notify the condition variable, so the wait polls.
    while (!details::should_stop && !details::signaled.load())
        details::shutdown_cv.wait_for(lock, std::chrono::milliseconds(100));
}
}
