// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <sstream>

#include "gtest/gtest.h"

#include "x/cpp/telem/file_constants.h"
#include "x/cpp/telem/rate.h"

namespace x::telem {
/// @brief it should calculate the period from a rate.
TEST(RateTests, testPeriod) {
    const auto r = Rate(1);
    ASSERT_EQ(r.period(), SECOND);
    const auto r2 = Rate(2);
    ASSERT_EQ(r2.period(), SECOND / 2);
}

/// @brief it should initialize a rate from a frequency.
TEST(RateTests, testContructor) {
    const auto r = Rate(5);
    ASSERT_EQ(r.hz(), 5);
}

/// @brief it should define each unit at compile time.
TEST(RateTests, testUnits) {
    static_assert(HERTZ.hz() == 1);
    static_assert(KILOHERTZ.hz() == 1'000);
    static_assert(MEGAHERTZ.hz() == 1'000'000);
}

/// @brief it should keep the value of a file constant made from a unit.
TEST(RateTests, testFileConstant) {
    ASSERT_EQ(file_constants::rate().hz(), 2'000);
}

/// @brief it should hold a rate with double precision.
TEST(RateTests, testDoublePrecision) {
    ASSERT_EQ(Rate(0.1).hz(), 0.1);
    ASSERT_EQ(Rate(16777217.0).hz(), 16777217.0);
    x::json::json j = Rate(0.1);
    ASSERT_EQ(j.get<double>(), 0.1);
    ASSERT_EQ(j.get<Rate>().hz(), 0.1);
}

/// @brief it should add two rates together.
TEST(RateTests, testAddition) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    const auto r3 = r + r2;
    ASSERT_EQ(r3.hz(), 10);
}

/// @brief it should subtract two rates.
TEST(RateTests, testSubtraction) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    const auto r3 = r - r2;
    ASSERT_EQ(r3.hz(), 0);
}

/// @brief it should multiply two rates.
TEST(RateTests, testMultiplication) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    const auto r3 = r * r2;
    ASSERT_EQ(r3.hz(), 25);

    const auto r4 = Rate(5);
    const auto r5 = r4 * 5;
    ASSERT_EQ(r5.hz(), 25);

    const auto r6 = Rate(5);
    const auto r7 = 5 * r6;
    ASSERT_EQ(r7.hz(), 25);

    const auto r8 = Rate(5);
    const auto r9 = r8 * 5.0;
    ASSERT_EQ(r9.hz(), 25);

    const auto r10 = Rate(5);
    const auto r11 = r10 * 5.0f;
    ASSERT_EQ(r11.hz(), 25);

    const auto r12 = Rate(5);
    const auto r13 = r12 * 5.0l;
    ASSERT_EQ(r13.hz(), 25);
}

/// @brief it should divide two rates.
TEST(RateTests, testDivision) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    const auto multiple = r / r2;
    ASSERT_EQ(multiple, 1);

    const auto r4 = Rate(5);
    const auto r5 = r4 / 5;
    ASSERT_EQ(r5.hz(), 1);
}

/// @brief it should compare two rates for equality.
TEST(RateTests, testEquality) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    ASSERT_TRUE(r == r2);
}

/// @brief it should compare two rates for inequality.
TEST(RateTests, testInequality) {
    const auto r = Rate(5);
    const auto r2 = Rate(6);
    ASSERT_TRUE(r != r2);
}

/// @brief it should compare two rates with less than.
TEST(RateTests, testLessThan) {
    const auto r = Rate(5);
    const auto r2 = Rate(6);
    ASSERT_TRUE(r < r2);
}

/// @brief it should compare two rates with less than or equal.
TEST(RateTests, testLessThanEqual) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    ASSERT_TRUE(r <= r2);
}

/// @brief it should compare two rates with greater than.
TEST(RateTests, testGreaterThan) {
    const auto r = Rate(6);
    const auto r2 = Rate(5);
    ASSERT_TRUE(r > r2);
}

/// @brief it should compare two rates with greater than or equal.
TEST(RateTests, testGreaterThanEqual) {
    const auto r = Rate(5);
    const auto r2 = Rate(5);
    ASSERT_TRUE(r >= r2);
}

/// @brief it should calculate periods for various frequencies.
TEST(RateTests, testPeriodVariousFrequencies) {
    ASSERT_EQ(Rate(1).period(), SECOND); // 1 Hz = 1s
    ASSERT_EQ(Rate(2).period(), SECOND / 2); // 2 Hz = 500ms
    ASSERT_EQ(Rate(5).period(), SECOND / 5); // 5 Hz = 200ms
    ASSERT_EQ(Rate(10).period(), SECOND / 10); // 10 Hz = 100ms
    ASSERT_EQ(Rate(20).period(), SECOND / 20); // 20 Hz = 50ms
    ASSERT_EQ(Rate(50).period(), SECOND / 50); // 50 Hz = 20ms
    ASSERT_EQ(Rate(100).period(), SECOND / 100); // 100 Hz = 10ms
    ASSERT_EQ(Rate(1000).period(), SECOND / 1000); // 1kHz = 1ms

    ASSERT_EQ(Rate(20).period().milliseconds(), 50); // 20 Hz should be 50ms
    ASSERT_EQ(Rate(50).period().milliseconds(), 20); // 50 Hz should be 20ms
    ASSERT_EQ(Rate(100).period().milliseconds(), 10); // 100 Hz should be 10ms
    ASSERT_EQ(Rate(1000).period().milliseconds(), 1); // 1kHz should be 1ms
}

/// @brief Test that Rate can be streamed with << operator
TEST(RateTests, testRateStreamOperator) {
    Rate rate_25(25.0);
    std::ostringstream oss;
    oss << rate_25;
    EXPECT_EQ(oss.str(), "25 Hz");

    Rate rate_100(100.5);
    std::ostringstream oss2;
    oss2 << rate_100;
    EXPECT_EQ(oss2.str(), "100.5 Hz");

    Rate rate_zero(0.0);
    std::ostringstream oss3;
    oss3 << rate_zero;
    EXPECT_EQ(oss3.str(), "0 Hz");
}

/// @brief Test that Rate operator<< works in error messages
TEST(RateTests, testRateInErrorMessage) {
    const Rate configured_rate(25.0);
    std::ostringstream msg;
    msg << "configured sample rate (" << configured_rate << ") is below device minimum";
    EXPECT_TRUE(msg.str().contains("25 Hz"));
    EXPECT_FALSE(msg.str().contains(".hz()"));
}

/// @brief it should serialize to a plain JSON number and round-trip back.
TEST(RateTests, testJSON) {
    const Rate r(50);
    const x::json::json j = r;
    EXPECT_TRUE(j.is_number());
    EXPECT_EQ(j.get<double>(), 50.0);
    EXPECT_EQ(j.get<Rate>(), r);
}

/// @brief it should convert to a protobuf double in Hz and round-trip back.
TEST(RateTests, testProto) {
    const Rate r(50);
    EXPECT_EQ(r.to_proto(), 50.0);
    EXPECT_EQ(Rate::from_proto(r.to_proto()), r);
}
}
