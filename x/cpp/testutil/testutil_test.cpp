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
#include <vector>

#include "gtest/gtest-spi.h"
#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

namespace x::testutil {
constexpr std::chrono::milliseconds SHORT{10};
constexpr std::chrono::milliseconds TICK{1};

int one() {
    return 1;
}

class XTestTest : public ::testing::Test {
protected:
    std::atomic<int> counter{0};

    void inc_counter() { ++this->counter; }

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

/// @brief it should eventually reach an equal value across threads.
TEST_F(XTestTest, TestEventuallyEQ) {
    std::thread t([this] {
        for (int i = 0; i < 5; i++) {
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
            inc_counter();
        }
    });
    ASSERT_EVENTUALLY_EQ(counter.load(), 5);
    t.join();
}

/// @brief it should eventually reach a greater-than-or-equal value.
TEST_F(XTestTest, TestEventuallyGE) {
    std::thread t([this] {
        for (int i = 0; i < 10; i++) {
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
            inc_counter();
        }
    });
    ASSERT_EVENTUALLY_GE(counter.load(), 5);
    t.join();
}

/// @brief it should eventually reach a less-than-or-equal value.
TEST_F(XTestTest, TestEventuallyLE) {
    counter = 10;
    std::thread t([this] {
        for (int i = 0; i < 5; i++) {
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
            --this->counter;
        }
    });
    ASSERT_EVENTUALLY_LE(counter.load(), 5);
    t.join();
}

/// @brief it should eventually reach an equal value with custom timeout.
TEST_F(XTestTest, TestEventuallyEQWithCustomTimeout) {
    std::thread t([this] {
        std::this_thread::sleep_for(std::chrono::milliseconds(150));
        counter = 5;
    });

    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        counter.load(),
        5,
        std::chrono::milliseconds(200),
        std::chrono::milliseconds(10)
    );
    t.join();
}

/// @brief it should eventually reach a greater-than-or-equal value with custom timeout.
TEST_F(XTestTest, TestEventuallyGEWithCustomTimeout) {
    std::thread t([this] {
        std::this_thread::sleep_for(std::chrono::milliseconds(150));
        counter = 10;
    });

    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        counter.load(),
        5,
        std::chrono::milliseconds(200),
        std::chrono::milliseconds(10)
    );
    t.join();
}

/// @brief it should eventually reach a less-than-or-equal value with custom timeout.
TEST_F(XTestTest, TestEventuallyLEWithCustomTimeout) {
    counter = 10;
    std::thread t([this] {
        std::this_thread::sleep_for(std::chrono::milliseconds(150));
        counter = 3;
    });

    ASSERT_EVENTUALLY_LE_WITH_TIMEOUT(
        counter.load(),
        5,
        std::chrono::milliseconds(200),
        std::chrono::milliseconds(10)
    );
    t.join();
}

/// @brief it should eventually return a nil error with custom timeout.
TEST_F(XTestTest, TestEventuallyNILWithCustomTimeout) {
    std::thread t([this] {
        std::this_thread::sleep_for(std::chrono::milliseconds(150));
        counter = 1;
    });

    ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
        counter.load() == 1 ? errors::NIL : errors::VALIDATION,
        std::chrono::milliseconds(200),
        std::chrono::milliseconds(10)
    );
    t.join();
}

/// @brief it should unwrap successful results with ASSERT_NIL_P.
TEST_F(XTestTest, TestMustSucceedSuccess) {
    auto successful_op = []() -> std::pair<int, errors::Error> {
        return {42, errors::NIL};
    };
    EXPECT_EQ(ASSERT_NIL_P(successful_op()), 42);
}

/// @brief it should eventually become true.
TEST_F(XTestTest, TestEventuallyTrue) {
    std::atomic<bool> flag{false};
    std::thread t([&flag] {
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
        flag = true;
    });
    ASSERT_EVENTUALLY_TRUE(flag.load());
    t.join();
}

/// @brief it should eventually become false.
TEST_F(XTestTest, TestEventuallyFalse) {
    std::atomic<bool> flag{true};
    std::thread t([&flag] {
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
        flag = false;
    });
    ASSERT_EVENTUALLY_FALSE(flag.load());
    t.join();
}

/// @brief it should eventually become true with custom timeout.
TEST_F(XTestTest, TestEventuallyTrueWithCustomTimeout) {
    std::atomic<bool> flag{false};
    std::thread t([&flag] {
        std::this_thread::sleep_for(std::chrono::milliseconds(150));
        flag = true;
    });
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        flag.load(),
        std::chrono::milliseconds(200),
        std::chrono::milliseconds(10)
    );
    t.join();
}

/// @brief it should eventually become false with custom timeout.
TEST_F(XTestTest, TestEventuallyFalseWithCustomTimeout) {
    std::atomic<bool> flag{true};
    std::thread t([&flag] {
        std::this_thread::sleep_for(std::chrono::milliseconds(150));
        flag = false;
    });
    ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(
        flag.load(),
        std::chrono::milliseconds(200),
        std::chrono::milliseconds(10)
    );
    t.join();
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

/// @brief it should fail each EQ form when the value never matches.
TEST(Eventually, EQFailsOnTimeout) {
    EXPECT_NONFATAL_FAILURE(ASSERT_EVENTUALLY_EQ(1, 2), "EQ timed out after 1000ms");
    EXPECT_NONFATAL_FAILURE(EXPECT_EVENTUALLY_EQ(1, 2), "EQ timed out after 1000ms");
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(1, 2, SHORT, TICK),
        "EQ timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_EQ_WITH_TIMEOUT(1, 2, SHORT, TICK),
        "EQ timed out after 10ms"
    );
}

/// @brief it should fail each LE form when the value stays greater.
TEST(Eventually, LEFailsOnTimeout) {
    EXPECT_NONFATAL_FAILURE(ASSERT_EVENTUALLY_LE(2, 1), "LE timed out after 1000ms");
    EXPECT_NONFATAL_FAILURE(EXPECT_EVENTUALLY_LE(2, 1), "LE timed out after 1000ms");
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_LE_WITH_TIMEOUT(2, 1, SHORT, TICK),
        "LE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_LE_WITH_TIMEOUT(2, 1, SHORT, TICK),
        "LE timed out after 10ms"
    );
}

/// @brief it should fail each GE form when the value stays less.
TEST(Eventually, GEFailsOnTimeout) {
    EXPECT_NONFATAL_FAILURE(ASSERT_EVENTUALLY_GE(1, 2), "GE timed out after 1000ms");
    EXPECT_NONFATAL_FAILURE(EXPECT_EVENTUALLY_GE(1, 2), "GE timed out after 1000ms");
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(1, 2, SHORT, TICK),
        "GE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_GE_WITH_TIMEOUT(1, 2, SHORT, TICK),
        "GE timed out after 10ms"
    );
}

/// @brief it should fail each EQ_F form when the function never returns the value.
TEST(Eventually, EQFFailsOnTimeout) {
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_EQ_F(one, 2),
        "EQ timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_EQ_F(one, 2),
        "EQ timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(one, 2, SHORT, TICK),
        "EQ timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_EQ_F_WITH_TIMEOUT(one, 2, SHORT, TICK),
        "EQ timed out after 10ms"
    );
}

/// @brief it should fail each LE_F form when the function return stays greater.
TEST(Eventually, LEFFailsOnTimeout) {
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_LE_F(one, 0),
        "LE timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_LE_F(one, 0),
        "LE timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_LE_F_WITH_TIMEOUT(one, 0, SHORT, TICK),
        "LE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_LE_F_WITH_TIMEOUT(one, 0, SHORT, TICK),
        "LE timed out after 10ms"
    );
}

/// @brief it should fail each GE_F form when the function return stays less.
TEST(Eventually, GEFFailsOnTimeout) {
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_GE_F(one, 2),
        "GE timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_GE_F(one, 2),
        "GE timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_GE_F_WITH_TIMEOUT(one, 2, SHORT, TICK),
        "GE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_GE_F_WITH_TIMEOUT(one, 2, SHORT, TICK),
        "GE timed out after 10ms"
    );
}

/// @brief it should fail each NIL form when the error stays set.
TEST(Eventually, NILFailsOnTimeout) {
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_NIL(errors::VALIDATION),
        "NIL timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_NIL(errors::VALIDATION),
        "NIL timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(errors::VALIDATION, SHORT, TICK),
        "NIL timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_NIL_WITH_TIMEOUT(errors::VALIDATION, SHORT, TICK),
        "NIL timed out after 10ms"
    );
}

/// @brief it should fail each TRUE form when the condition stays false.
TEST(Eventually, TrueFailsOnTimeout) {
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_TRUE(false),
        "TRUE timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_TRUE(false),
        "TRUE timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(false, SHORT, TICK),
        "TRUE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_TRUE_WITH_TIMEOUT(false, SHORT, TICK),
        "TRUE timed out after 10ms"
    );
}

/// @brief it should fail each FALSE form when the condition stays true.
TEST(Eventually, FalseFailsOnTimeout) {
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_FALSE(true),
        "FALSE timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_FALSE(true),
        "FALSE timed out after 1000ms"
    );
    EXPECT_NONFATAL_FAILURE(
        ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(true, SHORT, TICK),
        "FALSE timed out after 10ms"
    );
    EXPECT_NONFATAL_FAILURE(
        EXPECT_EVENTUALLY_FALSE_WITH_TIMEOUT(true, SHORT, TICK),
        "FALSE timed out after 10ms"
    );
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
