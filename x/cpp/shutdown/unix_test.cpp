// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <csignal>
#include <cstdlib>
#include <mutex>
#include <thread>

#include "gtest/gtest.h"
#include <pthread.h>
#include <unistd.h>

#include "x/cpp/shutdown/shutdown.h"

namespace x::shutdown {
/// @brief it should stop on a signal that arrives while its thread holds the shutdown
/// mutex.
TEST(ListenDeathTest, SignalWhileMutexHeldStops) {
    EXPECT_EXIT(
        {
            // A deadlock ends the child with SIGALRM in place of exit code 0.
            alarm(5);
            details::listen_signal();
            {
                std::lock_guard lock(details::shutdown_mutex);
                pthread_kill(pthread_self(), SIGINT);
            }
            listen(true, false);
            std::exit(0);
        },
        ::testing::ExitedWithCode(0),
        ""
    );
}

/// @brief it should return from listen when a signal arrives during the wait.
TEST(ListenDeathTest, SignalDuringWaitReturns) {
    EXPECT_EXIT(
        {
            alarm(5);
            std::thread sender([] {
                std::this_thread::sleep_for(std::chrono::milliseconds(50));
                kill(getpid(), SIGTERM);
            });
            sender.detach();
            listen(true, false);
            std::exit(0);
        },
        ::testing::ExitedWithCode(0),
        ""
    );
}

/// @brief it should return from listen when signal_shutdown is called.
TEST(ListenDeathTest, SignalShutdownReturns) {
    EXPECT_EXIT(
        {
            alarm(5);
            std::thread stopper([] {
                std::this_thread::sleep_for(std::chrono::milliseconds(50));
                signal_shutdown();
            });
            stopper.detach();
            listen(false, false);
            std::exit(0);
        },
        ::testing::ExitedWithCode(0),
        ""
    );
}

/// @brief it should return from listen on a signal while it polls stdin.
TEST(ListenDeathTest, SignalWhileListeningToStdinReturns) {
    EXPECT_EXIT(
        {
            alarm(5);
            int fds[2];
            if (pipe(fds) != 0) std::exit(2);
            // The write end stays open, so stdin never reaches EOF.
            if (dup2(fds[0], STDIN_FILENO) < 0) std::exit(3);
            std::thread sender([] {
                std::this_thread::sleep_for(std::chrono::milliseconds(50));
                kill(getpid(), SIGINT);
            });
            sender.detach();
            listen(true, true);
            std::exit(0);
        },
        ::testing::ExitedWithCode(0),
        ""
    );
}

/// @brief it should return from listen when the writer of a stdin pipe closes, as when
/// the parent process dies.
TEST(ListenDeathTest, StdinPipeHangupReturns) {
    EXPECT_EXIT(
        {
            alarm(5);
            int fds[2];
            if (pipe(fds) != 0) std::exit(2);
            if (dup2(fds[0], STDIN_FILENO) < 0) std::exit(3);
            close(fds[1]);
            listen(false, true);
            std::exit(0);
        },
        ::testing::ExitedWithCode(0),
        ""
    );
}
}
