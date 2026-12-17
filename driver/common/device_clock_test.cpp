// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>
#include <string>

#include "gtest/gtest.h"

#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/device_clock.h"

namespace driver::common {
namespace {
/// @brief the first device time, and the first arrival time, which differ as the clocks
/// of a device and a Driver do.
const x::telem::Timestamp DEVICE(1'000 * x::telem::SECOND);
const x::telem::Timestamp ARRIVAL(5'000 * x::telem::SECOND);

/// @returns the bytes of a read of one value at time.
std::string read_of(const x::telem::Timestamp time, const double value) {
    std::string read;
    DeviceClock::append(read, x::telem::Series(time));
    DeviceClock::append(read, x::telem::Series(value));
    return read;
}
}

/// @brief it should stamp samples with a device time that advances, at any speed.
TEST(DeviceClock, FollowsDeviceTimeThatAdvances) {
    DeviceClock clock;
    ASSERT_EQ(clock.stamp(DEVICE, ARRIVAL), DEVICE);
    const auto next = DEVICE + x::telem::NANOSECOND;
    ASSERT_EQ(clock.stamp(next, ARRIVAL + x::telem::HOUR), next);
    const auto far = DEVICE + x::telem::HOUR;
    ASSERT_EQ(clock.stamp(far, ARRIVAL + x::telem::HOUR), far);
    ASSERT_FALSE(clock.stalled());
}

/// @brief it should follow a first device time at or before the epoch.
TEST(DeviceClock, FollowsFirstDeviceTimeBeforeEpoch) {
    DeviceClock clock;
    const x::telem::Timestamp first(-5);
    ASSERT_EQ(clock.stamp(first, ARRIVAL), first);
    ASSERT_FALSE(clock.stalled());
}

/// @brief it should keep the real spacing of samples between the steps of a coarse
/// device clock.
TEST(DeviceClock, SpacesSamplesOfCoarseClock) {
    DeviceClock clock;
    const auto step = 250 * x::telem::MILLISECOND;
    for (int i = 0; i < 400; i++) {
        const auto passed = step * i;
        const auto whole = DEVICE + x::telem::SECOND * (i / 4);
        ASSERT_EQ(clock.stamp(whole, ARRIVAL + passed), DEVICE + passed);
        ASSERT_FALSE(clock.stalled());
    }
}

/// @brief it should keep the real spacing of samples while the device clock is stopped,
/// be stalled after 10 s, and follow the device again once it passes the last stamp.
TEST(DeviceClock, SpacesSamplesOfStoppedClock) {
    DeviceClock clock;
    for (int i = 0; i <= 3600; i++) {
        const auto passed = x::telem::SECOND * i;
        ASSERT_EQ(clock.stamp(DEVICE, ARRIVAL + passed), DEVICE + passed);
        ASSERT_EQ(clock.stalled(), i > 10);
    }
    const auto moved = DEVICE + x::telem::HOUR + x::telem::SECOND;
    ASSERT_EQ(clock.stamp(moved, ARRIVAL + x::telem::HOUR + x::telem::SECOND), moved);
    ASSERT_FALSE(clock.stalled());
}

/// @brief it should stamp at half speed after the device clock goes back, until the
/// device time has caught up.
TEST(DeviceClock, CatchesUpAfterClockGoesBack) {
    DeviceClock clock;
    ASSERT_EQ(clock.stamp(DEVICE, ARRIVAL), DEVICE);
    for (int i = 1; i <= 7200; i++) {
        const auto passed = x::telem::SECOND * i;
        const auto stamp = clock.stamp(
            DEVICE - x::telem::HOUR + passed,
            ARRIVAL + passed
        );
        ASSERT_EQ(stamp, DEVICE + passed / 2);
        ASSERT_EQ(clock.stalled(), x::telem::HOUR - passed / 2 > 10 * x::telem::SECOND);
    }
    const auto passed = x::telem::SECOND * 7201;
    const auto caught_up = DEVICE - x::telem::HOUR + passed;
    ASSERT_EQ(clock.stamp(caught_up, ARRIVAL + passed), caught_up);
}

/// @brief it should stamp samples that arrive together, or before the last one, 1 ns
/// apart.
TEST(DeviceClock, StampsSamplesOfOneArrivalApart) {
    DeviceClock clock;
    ASSERT_EQ(clock.stamp(DEVICE, ARRIVAL), DEVICE);
    ASSERT_EQ(clock.stamp(DEVICE, ARRIVAL), DEVICE + x::telem::NANOSECOND);
    ASSERT_EQ(
        clock.stamp(DEVICE, ARRIVAL - x::telem::SECOND),
        DEVICE + x::telem::NANOSECOND * 2
    );
}

/// @brief it should find only a read with the same time and the same values as the last
/// read, where NaN equals NaN.
TEST(DeviceClock, FindsRepeatedRead) {
    DeviceClock clock;
    const auto repeats = [&](const x::telem::Timestamp time, const double value) {
        auto read = read_of(time, value);
        return clock.repeats(read);
    };
    ASSERT_FALSE(repeats(DEVICE, 1));
    ASSERT_TRUE(repeats(DEVICE, 1));
    ASSERT_TRUE(repeats(DEVICE, 1));
    ASSERT_FALSE(repeats(DEVICE, 2));
    ASSERT_FALSE(repeats(DEVICE, 1));
    ASSERT_FALSE(repeats(DEVICE + x::telem::NANOSECOND, 1));
    ASSERT_FALSE(repeats(DEVICE, std::nan("")));
    ASSERT_TRUE(repeats(DEVICE, std::nan("")));
}

/// @brief it should tell reads apart whose text values join to the same bytes.
TEST(DeviceClock, FindsValueThatMovedBetweenChannels) {
    DeviceClock clock;
    const auto repeats = [&](const std::string &a, const std::string &b) {
        std::string read;
        DeviceClock::append(read, x::telem::Series(a));
        DeviceClock::append(read, x::telem::Series(b));
        return clock.repeats(read);
    };
    ASSERT_FALSE(repeats("ab", "c"));
    ASSERT_FALSE(repeats("a", "bc"));
    ASSERT_TRUE(repeats("a", "bc"));
}
}
