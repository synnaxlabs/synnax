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
#include <future>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/bypass/outage.h"

namespace driver::bypass {
/// @brief it should wake a waiter once a release frees the bytes it needs, and not
/// before.
TEST(BudgetTest, WakesAWaiterOnceItsBytesFit) {
    Budget budget(10);
    ASSERT_TRUE(budget.reserve(10));
    std::atomic<size_t> checks = 0;
    auto waiter = std::async(std::launch::async, [&] {
        budget.wait(3, [&] {
            checks++;
            return budget.reserve(3);
        });
    });
    ASSERT_EVENTUALLY_EQ(checks.load(), 1);
    ASSERT_EQ(budget.waiting(), 1);
    budget.release(2);
    ASSERT_EQ(
        waiter.wait_for(std::chrono::milliseconds(50)),
        std::future_status::timeout
    );
    ASSERT_EQ(checks.load(), 1);
    budget.release(1);
    ASSERT_EQ(waiter.wait_for(std::chrono::seconds(5)), std::future_status::ready);
    ASSERT_EQ(budget.used(), 10);
    ASSERT_EQ(budget.waiting(), 0);
}
}
