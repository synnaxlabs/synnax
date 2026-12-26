// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <thread>

#include "gtest/gtest.h"

#include "driver/logix/connection/batch.h"

namespace driver::logix::connection {
namespace {
using std::chrono::milliseconds;
/// @brief a timeout that no spec reaches unless a wait hangs.
constexpr milliseconds LONG{10000};
}

/// @brief it should not wait when no request is in flight.
TEST(Batch, Empty) {
    Batch batch;
    EXPECT_EQ(batch.wait(LONG), Wait::DONE);
}

/// @brief it should wait for the last request to end.
TEST(Batch, WaitsForAll) {
    Batch batch;
    batch.add();
    batch.add();
    std::atomic<bool> ended = false;
    batch.done();
    std::thread other([&] {
        std::this_thread::sleep_for(milliseconds(20));
        ended = true;
        batch.done();
    });
    EXPECT_EQ(batch.wait(LONG), Wait::DONE);
    EXPECT_TRUE(ended);
    other.join();
}

/// @brief it should give up when no request ends for the timeout, and keep counting.
TEST(Batch, TimesOut) {
    Batch batch;
    batch.add();
    EXPECT_EQ(batch.wait(milliseconds(5)), Wait::TIMED_OUT);
    EXPECT_EQ(batch.wait(milliseconds(5)), Wait::TIMED_OUT);
    batch.done();
    EXPECT_EQ(batch.wait(milliseconds(5)), Wait::DONE);
}

/// @brief it should not time out while requests keep ending, however long they take
/// together.
TEST(Batch, ProgressRestartsTimeout) {
    constexpr int COUNT = 10;
    constexpr milliseconds TIMEOUT{400};
    Batch batch;
    for (int i = 0; i < COUNT; i++)
        batch.add();
    std::thread other([&] {
        for (int i = 0; i < COUNT; i++) {
            std::this_thread::sleep_for(TIMEOUT / 5);
            batch.done();
        }
    });
    EXPECT_EQ(batch.wait(TIMEOUT), Wait::DONE);
    other.join();
}

/// @brief it should end each wait after an interrupt until it resumes.
TEST(Batch, Interrupt) {
    Batch batch;
    batch.add();
    std::thread other([&] { batch.interrupt(); });
    EXPECT_EQ(batch.wait(LONG), Wait::INTERRUPTED);
    other.join();
    EXPECT_EQ(batch.wait(LONG), Wait::INTERRUPTED);
    batch.resume();
    EXPECT_EQ(batch.wait(milliseconds(5)), Wait::TIMED_OUT);
    batch.done();
}
}
