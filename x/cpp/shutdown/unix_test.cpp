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
}
