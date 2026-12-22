// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <limits>

#include "gtest/gtest.h"

#include "driver/labjack/device/restart.h"

namespace driver::labjack::device {
using std::chrono::hours;
using std::chrono::milliseconds;
using std::chrono::nanoseconds;
using std::chrono::seconds;

/// @brief returns a reading whose request starts at the host time and takes latency.
TimerReading reading(
    const std::uint32_t ticks,
    const nanoseconds at,
    const nanoseconds latency = milliseconds(1)
) {
    const auto sent = x::loop::hs_clock::time_point(at);
    return {.ticks = ticks, .sent = sent, .received = sent + latency};
}

/// @brief it should report no restart on the first reading, or on the first reading
/// after a reset.
TEST(RestartDetectorTest, testFirstReading) {
    RestartDetector detector;
    EXPECT_FALSE(detector.update(reading(1000, seconds(0))));
    detector.reset();
    EXPECT_FALSE(detector.update(reading(3, seconds(10))));
}

/// @brief it should report no restart while the timer keeps up with the host clock,
/// within one tick.
TEST(RestartDetectorTest, testSteadyTimer) {
    RestartDetector detector;
    EXPECT_FALSE(detector.update(reading(1000, seconds(0))));
    EXPECT_FALSE(detector.update(reading(1000, milliseconds(49))));
    EXPECT_FALSE(detector.update(reading(1002, milliseconds(100))));
    EXPECT_FALSE(detector.update(reading(1021, milliseconds(1100))));
}

/// @brief it should report a restart once when the timer falls back.
TEST(RestartDetectorTest, testLowerCount) {
    RestartDetector detector;
    EXPECT_FALSE(detector.update(reading(31'117'847, seconds(0))));
    EXPECT_TRUE(detector.update(reading(10, seconds(2))));
    EXPECT_FALSE(detector.update(reading(30, seconds(3))));
}

/// @brief it should report a restart when the timer already passed its old count.
TEST(RestartDetectorTest, testCountPassedTheOldOne) {
    RestartDetector detector;
    EXPECT_FALSE(detector.update(reading(40, seconds(0))));
    EXPECT_TRUE(detector.update(reading(1180, seconds(60))));
}

/// @brief it should report a restart of a device that had just booted, when only the
/// boot time separates the timer from the host clock.
TEST(RestartDetectorTest, testRestartJustAfterBoot) {
    RestartDetector detector;
    EXPECT_FALSE(detector.update(reading(0, seconds(0))));
    EXPECT_TRUE(detector.update(reading(188, seconds(10))));
}

/// @brief it should report no restart after a gap of 30 days with 100 ppm of drift in
/// either direction.
TEST(RestartDetectorTest, testLongGapWithDrift) {
    constexpr std::uint32_t TICKS = 30 * 24 * 3600 * 20;
    for (const auto ticks: {TICKS - TICKS / 10'000, TICKS + TICKS / 10'000}) {
        RestartDetector detector;
        EXPECT_FALSE(detector.update(reading(1000, seconds(0))));
        EXPECT_FALSE(detector.update(reading(1000 + ticks, hours(30 * 24))));
    }
}

/// @brief it should report no restart when a response comes late, whichever end of the
/// request the device read its timer at.
TEST(RestartDetectorTest, testSlowResponse) {
    for (const std::uint32_t ticks: {1020, 1080}) {
        RestartDetector detector;
        EXPECT_FALSE(detector.update(reading(1000, seconds(0))));
        EXPECT_FALSE(detector.update(reading(ticks, seconds(1), seconds(3))));
    }
}

/// @brief it should report no restart when the timer wraps.
TEST(RestartDetectorTest, testWrap) {
    constexpr auto MAX = std::numeric_limits<std::uint32_t>::max();
    RestartDetector detector;
    EXPECT_FALSE(detector.update(reading(MAX - 9, seconds(0))));
    EXPECT_FALSE(detector.update(reading(10, seconds(1))));
    EXPECT_FALSE(detector.update(reading(30, seconds(2))));
}

/// @brief it should report a restart just before the timer would wrap.
TEST(RestartDetectorTest, testRestartNearWrap) {
    constexpr auto MAX = std::numeric_limits<std::uint32_t>::max();
    RestartDetector detector;
    EXPECT_FALSE(detector.update(reading(MAX - 9, seconds(0))));
    EXPECT_TRUE(detector.update(reading(70, seconds(5))));
}

/// @brief it should report no restart when the host clock stands still while the host
/// sleeps.
TEST(RestartDetectorTest, testHostSleep) {
    RestartDetector detector;
    EXPECT_FALSE(detector.update(reading(1000, seconds(0))));
    EXPECT_FALSE(detector.update(reading(73'000, seconds(1))));
}
}
