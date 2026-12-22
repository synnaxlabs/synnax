// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <cstdint>
#include <thread>
#include <vector>

#include "gtest/gtest-spi.h"
#include "gtest/gtest.h"

#include "x/cpp/defer/defer.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

namespace x::testutil {
constexpr std::chrono::milliseconds SHORT{10};
constexpr std::chrono::milliseconds TICK{1};
constexpr std::chrono::milliseconds LONG = std::chrono::minutes(1);

int one() {
    return 1;
}

class XTestTest : public ::testing::Test {
protected:
    std::atomic<int> counter{0};

    void inc_counter() { ++this->counter; }

    /// @brief counts a poll and returns the count so far.
    int poll() { return ++this->counter; }

    void SetUp() override { this->counter = 0; }
};

/// @brief it should return the bytes of text, in order.
TEST(Bytes, ReturnsTheBytesOfText) {
    const auto b = bytes("ab\n");
    ASSERT_EQ(
        std::vector(b.begin(), b.end()),
        std::vector<std::uint8_t>({'a', 'b', '\n'})
    );
}

/// @brief it should poll until the value is equal, then stop.
TEST_F(XTestTest, TestEventuallyEQ) {
    ASSERT_EVENTUALLY_EQ(poll(), 3);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the value is greater than or equal, then stop.
TEST_F(XTestTest, TestEventuallyGE) {
    ASSERT_EVENTUALLY_GE(poll(), 3);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the value is less than or equal, then stop.
TEST_F(XTestTest, TestEventuallyLE) {
    ASSERT_EVENTUALLY_LE(10 - poll(), 7);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the error is nil, then stop.
TEST_F(XTestTest, TestEventuallyNIL) {
    ASSERT_EVENTUALLY_NIL(poll() == 3 ? errors::NIL : errors::VALIDATION);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the condition is true, then stop.
TEST_F(XTestTest, TestEventuallyTrue) {
    ASSERT_EVENTUALLY_TRUE(poll() == 3);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the condition is false, then stop.
TEST_F(XTestTest, TestEventuallyFalse) {
    ASSERT_EVENTUALLY_FALSE(poll() < 3);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the value is equal with a custom timeout.
TEST_F(XTestTest, TestEventuallyEQWithCustomTimeout) {
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(poll(), 3, LONG, TICK);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the value is greater than or equal with a custom
/// timeout.
TEST_F(XTestTest, TestEventuallyGEWithCustomTimeout) {
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(poll(), 3, LONG, TICK);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the value is less than or equal with a custom
/// timeout.
TEST_F(XTestTest, TestEventuallyLEWithCustomTimeout) {
    ASSERT_EVENTUALLY_LE_WITH_TIMEOUT(10 - poll(), 7, LONG, TICK);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the error is nil with a custom timeout.
TEST_F(XTestTest, TestEventuallyNILWithCustomTimeout) {
    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        poll() == 3 ? errors::NIL : errors::VALIDATION,
        LONG,
        TICK
    );
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the condition is true with a custom timeout.
TEST_F(XTestTest, TestEventuallyTrueWithCustomTimeout) {
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(poll() == 3, LONG, TICK);
    ASSERT_EQ(counter, 3);
}

/// @brief it should poll until the condition is false with a custom timeout.
TEST_F(XTestTest, TestEventuallyFalseWithCustomTimeout) {
    ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(poll() < 3, LONG, TICK);
    ASSERT_EQ(counter, 3);
}

/// @brief it should unwrap successful results with ASSERT_NIL_P.
TEST_F(XTestTest, TestMustSucceedSuccess) {
    auto successful_op = []() -> std::pair<int, errors::Error> {
        return {42, errors::NIL};
    };
    EXPECT_EQ(ASSERT_NIL_P(successful_op()), 42);
}

/// @brief it should end the test before the next line after a timed-out
/// ASSERT_EVENTUALLY_TRUE.
TEST(Eventually, AssertEndsTestOnTimeout) {
    static bool next_line_ran = false;
    EXPECT_FATAL_FAILURE(
        {
            ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(false, SHORT, TICK);
            next_line_ran = true;
        },
        "EVENTUALLY_TRUE timed out after 10ms"
    );
    ASSERT_FALSE(next_line_ran);
}

/// @brief it should run deferred cleanup of a running thread after a timed-out
/// ASSERT_EVENTUALLY_TRUE, so the test fails without std::terminate.
TEST(Eventually, AssertTimeoutRunsDeferredCleanup) {
    static std::atomic<bool> running{true};
    static bool joined = false;
    EXPECT_FATAL_FAILURE(
        {
            std::thread t([] {
                while (running)
                    std::this_thread::sleep_for(TICK);
            });
            x::defer::defer join([&t] {
                running = false;
                t.join();
                joined = true;
            });
            ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(false, SHORT, TICK);
        },
        "EVENTUALLY_TRUE timed out after 10ms"
    );
    ASSERT_TRUE(joined);
}

/// @brief it should let the test go on after a timed-out EXPECT_EVENTUALLY_TRUE.
TEST(Eventually, ExpectContinuesTestOnTimeout) {
    static bool next_line_ran = false;
    EXPECT_NONFATAL_FAILURE(
        {
            EXPECT_EVENTUALLY_TRUE_WITH_TIMEOUT(false, SHORT, TICK);
            next_line_ran = true;
        },
        "EVENTUALLY_TRUE timed out after 10ms"
    );
    ASSERT_TRUE(next_line_ran);
}

/// @brief it should wait DEFAULT_TIMEOUT in the forms that take no timeout.
TEST(Eventually, DefaultFormWaitsDefaultTimeout) {
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_TRUE(false),
        "TRUE timed out after 1000ms"
    );
}

/// @brief it should fail the EQ_WITH_TIMEOUT forms when the value never matches.
TEST(Eventually, EQFailsOnTimeout) {
    EXPECT_FATAL_FAILURE(
        ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(1, 2, SHORT, TICK),
        "EQ timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_EQ_WITH_TIMEOUT(1, 2, SHORT, TICK),
        "EQ timed out after 10ms"
    );
}

/// @brief it should fail the LE_WITH_TIMEOUT forms when the value stays greater.
TEST(Eventually, LEFailsOnTimeout) {
    EXPECT_FATAL_FAILURE(
        ASSERT_EVENTUALLY_LE_WITH_TIMEOUT(2, 1, SHORT, TICK),
        "LE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_LE_WITH_TIMEOUT(2, 1, SHORT, TICK),
        "LE timed out after 10ms"
    );
}

/// @brief it should fail the GE_WITH_TIMEOUT forms when the value stays less.
TEST(Eventually, GEFailsOnTimeout) {
    EXPECT_FATAL_FAILURE(
        ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(1, 2, SHORT, TICK),
        "GE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_GE_WITH_TIMEOUT(1, 2, SHORT, TICK),
        "GE timed out after 10ms"
    );
}

/// @brief it should fail the EQ_F_WITH_TIMEOUT forms when the function never returns
/// the value.
TEST(Eventually, EQFFailsOnTimeout) {
    EXPECT_FATAL_FAILURE(
        ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(one, 2, SHORT, TICK),
        "EQ timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_EQ_F_WITH_TIMEOUT(one, 2, SHORT, TICK),
        "EQ timed out after 10ms"
    );
}

/// @brief it should fail the LE_F_WITH_TIMEOUT forms when the function return stays
/// greater.
TEST(Eventually, LEFFailsOnTimeout) {
    EXPECT_FATAL_FAILURE(
        ASSERT_EVENTUALLY_LE_F_WITH_TIMEOUT(one, 0, SHORT, TICK),
        "LE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_LE_F_WITH_TIMEOUT(one, 0, SHORT, TICK),
        "LE timed out after 10ms"
    );
}

/// @brief it should fail the GE_F_WITH_TIMEOUT forms when the function return stays
/// less.
TEST(Eventually, GEFFailsOnTimeout) {
    EXPECT_FATAL_FAILURE(
        ASSERT_EVENTUALLY_GE_F_WITH_TIMEOUT(one, 2, SHORT, TICK),
        "GE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_GE_F_WITH_TIMEOUT(one, 2, SHORT, TICK),
        "GE timed out after 10ms"
    );
}

/// @brief it should fail the NIL_WITH_TIMEOUT forms when the error stays set.
TEST(Eventually, NILFailsOnTimeout) {
    EXPECT_FATAL_FAILURE(
        ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(errors::VALIDATION, SHORT, TICK),
        "NIL timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_NIL_WITH_TIMEOUT(errors::VALIDATION, SHORT, TICK),
        "NIL timed out after 10ms"
    );
}

/// @brief it should fail the TRUE_WITH_TIMEOUT forms when the condition stays false.
TEST(Eventually, TrueFailsOnTimeout) {
    EXPECT_FATAL_FAILURE(
        ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(false, SHORT, TICK),
        "TRUE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_TRUE_WITH_TIMEOUT(false, SHORT, TICK),
        "TRUE timed out after 10ms"
    );
}

/// @brief it should fail the FALSE_WITH_TIMEOUT forms when the condition stays true.
TEST(Eventually, FalseFailsOnTimeout) {
    EXPECT_FATAL_FAILURE(
        ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(true, SHORT, TICK),
        "FALSE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_FALSE_WITH_TIMEOUT(true, SHORT, TICK),
        "FALSE timed out after 10ms"
    );
}

/// @brief a clock whose time moves only when an eventual assertion sleeps on it, or
/// when a spec calls advance.
class FakeClock {
public:
    std::chrono::steady_clock::time_point time;
    /// @brief the time that the next sleep takes in place of its interval.
    std::chrono::milliseconds next_stall{0};

    void advance(const std::chrono::milliseconds d) { this->time += d; }

    [[nodiscard]] Clock clock() {
        return Clock{
            .now = [this] { return this->time; },
            .sleep =
                [this](const std::chrono::milliseconds d) {
                    this->advance(this->next_stall > d ? this->next_stall : d);
                    this->next_stall = std::chrono::milliseconds{0};
                },
        };
    }
};

constexpr std::chrono::milliseconds TIMEOUT{100};
constexpr std::chrono::milliseconds STALL = std::chrono::seconds(2);

/// @brief it should pass when the condition holds a few polls after the process
/// stalled past the timeout.
TEST(Eventually, IgnoresTimeStalledInASleep) {
    FakeClock fake;
    int polls = 0;
    const auto result = eventually(
        [&] {
            ++polls;
            if (polls == 10) fake.next_stall = STALL;
            return polls == 13;
        },
        [] { return "timed out"; },
        TIMEOUT,
        TICK,
        fake.clock()
    );
    EXPECT_TRUE(result) << result.message();
    EXPECT_EQ(polls, 13);
}

/// @brief it should still fail near the timeout after a stall when the condition
/// never holds.
TEST(Eventually, FailsAfterAStallWhenConditionNeverHolds) {
    FakeClock fake;
    const auto start = fake.time;
    int polls = 0;
    const auto result = eventually(
        [&] {
            if (++polls == 10) fake.next_stall = STALL;
            return false;
        },
        [] { return "timed out"; },
        TIMEOUT,
        TICK,
        fake.clock()
    );
    EXPECT_FALSE(result);
    EXPECT_EQ(std::string(result.message()), "timed out");
    EXPECT_GE(fake.time - start, STALL + TIMEOUT - MAX_SLEEP_OVERSHOOT - TICK);
    EXPECT_LE(fake.time - start, STALL + TIMEOUT);
}

/// @brief it should count all the time that a slow condition takes.
TEST(Eventually, CountsTimeInSlowCondition) {
    FakeClock fake;
    int polls = 0;
    const auto result = eventually(
        [&] {
            ++polls;
            fake.advance(STALL);
            return false;
        },
        [] { return "timed out"; },
        TIMEOUT,
        TICK,
        fake.clock()
    );
    EXPECT_FALSE(result);
    EXPECT_EQ(polls, 1);
}

/// @brief ASSERT_NIL should only evaluate its expression once.
/// Regression test for double-evaluation bug.
TEST_F(XTestTest, TestAssertNilSingleEvaluation) {
    auto nil_with_side_effect = [this]() -> errors::Error {
        inc_counter();
        return errors::NIL;
    };
    ASSERT_NIL(nil_with_side_effect());
    EXPECT_EQ(this->counter, 1)
        << "ASSERT_NIL evaluated expression " << this->counter << " times instead of 1";
}

/// @brief ASSERT_OCCURRED_AS should only evaluate its expression once.
/// Regression test for double-evaluation bug.
TEST_F(XTestTest, TestAssertOccurredAsSingleEvaluation) {
    const auto expected = errors::Error("test.error", "");
    auto error_with_side_effect = [this, &expected]() -> errors::Error {
        inc_counter();
        return expected;
    };
    ASSERT_OCCURRED_AS(error_with_side_effect(), errors::Error("test.error", ""));
    EXPECT_EQ(this->counter, 1) << "ASSERT_OCCURRED_AS evaluated expression "
                                << this->counter << " times instead of 1";
}
}
