// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/telem.h"

#include "driver/can/clock.h"

namespace driver::can {
namespace {
/// @brief START is the host time at which each spec starts.
const x::telem::Timestamp START(1796000000 * x::telem::SECOND);
/// @brief DELAY is the least time from the arrival of a frame at the adapter to its
/// arrival at the host.
const x::telem::TimeSpan DELAY = 200 * x::telem::MICROSECOND;

/// @brief Adapter gives frames to an AdapterClock as an adapter whose clock starts at
/// zero, drifts, and can jump.
class Adapter {
    /// @brief now is the host time since START.
    x::telem::TimeSpan now;
    /// @brief ticks is the time on the clock of the adapter, in nanoseconds.
    double ticks = 0;

public:
    AdapterClock clock;
    double drift;
    /// @brief shift is how far the clock of the adapter jumped.
    x::telem::TimeSpan shift;
    /// @brief host_shift is how far the clock of the host jumped.
    x::telem::TimeSpan host_shift;

    explicit Adapter(const double drift = 0): drift(drift) {}

    /// @returns the time that the clock gives to a frame that arrives after span, and
    /// that the host receives late after DELAY.
    x::telem::Timestamp
    frame(const x::telem::TimeSpan span, const x::telem::TimeSpan late) {
        this->now = this->now + span;
        this->ticks += static_cast<double>(span.nanoseconds()) * (1 + this->drift);
        const x::telem::TimeSpan at(std::llround(this->ticks));
        return this->clock.align(
            x::telem::Timestamp(at + this->shift),
            START + this->host_shift + this->now + DELAY + late
        );
    }

    /// @returns the host time at which the last frame arrived at the host with no
    /// extra delay.
    [[nodiscard]] x::telem::Timestamp due() const {
        return START + this->host_shift + this->now + DELAY;
    }

    /// @brief gives a frame each millisecond for span. The host receives each one late
    /// by 0 to 1 ms.
    /// @returns the largest error of the times that the clock gives, over the last
    /// second.
    x::telem::TimeSpan run(const x::telem::TimeSpan span) {
        x::telem::TimeSpan worst;
        const auto frames = span / x::telem::MILLISECOND;
        for (std::int64_t i = 0; i < frames.nanoseconds(); i++) {
            const auto late = (i * 7919 % 1000) * x::telem::MICROSECOND;
            const auto time = this->frame(x::telem::MILLISECOND, late);
            if (i >= frames.nanoseconds() - 1000)
                worst = std::max(worst, (time - this->due()).abs());
        }
        return worst;
    }
};
}

/// @brief it should give the first frame the time at which the host received it.
TEST(AdapterClock, GivesFirstFrameHostTime) {
    AdapterClock clock;
    ASSERT_EQ(clock.align(x::telem::Timestamp(42), START), START);
}

/// @brief it should remove the delay of the host from the time between two frames.
TEST(AdapterClock, KeepsTimeBetweenFramesOfAdapter) {
    Adapter adapter;
    adapter.run(5 * x::telem::SECOND);
    const auto first = adapter.frame(10 * x::telem::MILLISECOND, x::telem::TimeSpan(0));
    const auto second = adapter.frame(
        10 * x::telem::MILLISECOND,
        900 * x::telem::MICROSECOND
    );
    const auto error = (second - first) - 10 * x::telem::MILLISECOND;
    ASSERT_LT(error.abs(), 2 * x::telem::MICROSECOND);
}

/// @brief it should follow an adapter that drifts either way for ten minutes, up to the
/// 1.58% that a CAN controller may be off.
TEST(AdapterClock, FollowsDrift) {
    for (const double drift: {50e-6, -50e-6, 2.3e-3, -2.3e-3, 1.58e-2, -1.58e-2}) {
        Adapter adapter(drift);
        ASSERT_LT(adapter.run(10 * x::telem::MINUTE), 20 * x::telem::MICROSECOND)
            << drift;
    }
}

/// @brief it should follow an adapter whose drift changes, as that of an adapter with
/// no stable clock does.
TEST(AdapterClock, FollowsChangingDrift) {
    Adapter adapter(-2.3e-3);
    adapter.run(20 * x::telem::SECOND);
    for (int i = 0; i < 160; i++) {
        adapter.drift += i % 80 < 40 ? 5e-6 : -5e-6;
        ASSERT_LT(adapter.run(x::telem::SECOND), 400 * x::telem::MICROSECOND) << i;
    }
}

/// @brief it should stay near the host from the first frame, wherever the frames with
/// the least delay lie in the first windows.
TEST(AdapterClock, StaysNearHostAtStart) {
    for (int phase = 0; phase < 1000; phase++) {
        Adapter adapter(2.3e-3);
        for (int i = 0; i < 500; i++) {
            const auto late = ((i + phase) * 7919 % 1000) * x::telem::MICROSECOND;
            const auto time = adapter.frame(10 * x::telem::MILLISECOND, late);
            ASSERT_LT((time - adapter.due()).abs(), 6 * x::telem::MILLISECOND) << phase;
        }
    }
}

/// @brief it should keep its estimate when the host receives some frames late, one or a
/// burst, however late.
TEST(AdapterClock, RejectsLateHostTimes) {
    for (const auto late: {5 * x::telem::MILLISECOND, 5 * x::telem::SECOND}) {
        Adapter adapter(50e-6);
        adapter.run(30 * x::telem::SECOND);
        for (int i = 0; i < 200; i++) {
            const auto time = adapter.frame(x::telem::MILLISECOND, late);
            ASSERT_LT((time - adapter.due()).abs(), 20 * x::telem::MICROSECOND);
        }
        ASSERT_LT(adapter.run(3 * x::telem::SECOND), 20 * x::telem::MICROSECOND);
    }
}

/// @brief it should keep its estimate on a bus where every second frame is one that the
/// host sent, which comes back later than a received frame does.
TEST(AdapterClock, TakesSentFrames) {
    Adapter adapter(50e-6);
    const auto extra = 300 * x::telem::MICROSECOND;
    for (int i = 0; i < 30000; i++) {
        adapter.frame(x::telem::MILLISECOND, x::telem::TimeSpan(0));
        const auto time = adapter.frame(x::telem::MILLISECOND, extra);
        if (i < 3000) continue;
        ASSERT_LT((time - adapter.due()).abs(), 20 * x::telem::MICROSECOND);
    }
}

/// @brief it should move off a first frame that the host received late with no step,
/// and give no time before the last one.
TEST(AdapterClock, SlewsOffLateFirstFrame) {
    Adapter adapter;
    const auto late = 8 * x::telem::MILLISECOND;
    auto last = adapter.frame(x::telem::MILLISECOND, late);
    ASSERT_EQ(last, adapter.due() + late);
    for (int i = 0; i < 5000; i++) {
        const auto time = adapter.frame(x::telem::MILLISECOND, x::telem::TimeSpan(0));
        const auto step = time - last;
        ASSERT_GE(step, 980 * x::telem::MICROSECOND);
        ASSERT_LE(step, 1020 * x::telem::MICROSECOND);
        last = time;
    }
    ASSERT_LT((last - adapter.due()).abs(), 20 * x::telem::MICROSECOND);
}

/// @brief it should not move past a new estimate on a bus with a frame each 10 s.
TEST(AdapterClock, FollowsDriftOfSlowBus) {
    Adapter adapter(50e-6);
    adapter.frame(x::telem::SECOND, 3 * x::telem::MILLISECOND);
    x::telem::Timestamp time;
    for (int i = 0; i < 40; i++)
        time = adapter.frame(10 * x::telem::SECOND, x::telem::TimeSpan(0));
    ASSERT_LT((time - adapter.due()).abs(), 20 * x::telem::MICROSECOND);
}

/// @brief it should give a frame that the adapter gives out of order the time of the
/// last one.
TEST(AdapterClock, GivesNoTimeBeforeLastFrame) {
    AdapterClock clock;
    const x::telem::Timestamp ticks(10 * x::telem::SECOND);
    const auto last = clock.align(ticks, START);
    ASSERT_EQ(clock.align(ticks - 50 * x::telem::MICROSECOND, START), last);
}

/// @brief it should start again at the next frame when the clock of the adapter goes
/// back, as after a reset of its firmware, or forward.
TEST(AdapterClock, StartsAgainWhenAdapterJumps) {
    for (const auto jump: {-29 * x::telem::SECOND, 29 * x::telem::SECOND}) {
        Adapter adapter;
        adapter.run(30 * x::telem::SECOND);
        const auto last = adapter.frame(x::telem::MILLISECOND, x::telem::TimeSpan(0));
        adapter.shift = jump;
        const auto late = 300 * x::telem::MICROSECOND;
        const auto time = adapter.frame(x::telem::MILLISECOND, late);
        ASSERT_EQ(time, adapter.due() + late);
        ASSERT_GE(time, last);
        ASSERT_LT(adapter.run(3 * x::telem::SECOND), 20 * x::telem::MICROSECOND);
    }
}

/// @brief it should start again after one window when the clock of the host jumps
/// forward, and follow a clock of the host that goes back at once.
TEST(AdapterClock, StartsAgainWhenHostJumps) {
    Adapter adapter;
    adapter.run(10 * x::telem::SECOND);
    adapter.host_shift = x::telem::HOUR;
    ASSERT_LT(adapter.run(5 * x::telem::SECOND), 20 * x::telem::MICROSECOND);
    adapter.host_shift = x::telem::TimeSpan(0);
    const auto time = adapter.frame(x::telem::MILLISECOND, x::telem::TimeSpan(0));
    ASSERT_EQ(time, adapter.due());
}

/// @brief it should keep its times near the host when the clock of the adapter stops,
/// or runs far too slow or too fast.
TEST(AdapterClock, StaysNearHostWithBrokenAdapterClock) {
    for (const double drift: {-1.0, -0.999, -0.5, 0.5, 999.0}) {
        Adapter adapter(drift);
        for (int i = 0; i < 10; i++)
            ASSERT_LT(
                adapter.run(10 * x::telem::SECOND),
                CLOCK_WINDOW + CLOCK_JUMP + 10 * x::telem::MILLISECOND
            ) << drift;
    }
}

/// @brief it should keep its estimate when the host stalls for longer than a window,
/// and then receives every frame of the stall at once.
TEST(AdapterClock, KeepsEstimateAfterHostStalls) {
    Adapter adapter(50e-6);
    adapter.run(30 * x::telem::SECOND);
    const auto stall = 5 * x::telem::SECOND;
    for (auto at = x::telem::MILLISECOND; at <= stall; at += x::telem::MILLISECOND) {
        const auto time = adapter.frame(x::telem::MILLISECOND, stall - at);
        ASSERT_LT((time - adapter.due()).abs(), 20 * x::telem::MICROSECOND);
    }
    ASSERT_LT(adapter.run(3 * x::telem::SECOND), 20 * x::telem::MICROSECOND);
}

/// @brief it should give the first frame after an hour with no frames a time near the
/// host, also when the drift of the adapter changed or its clock stopped meanwhile.
TEST(AdapterClock, StaysNearHostAfterSilence) {
    const auto give = [](const double drift) {
        Adapter adapter(2.3e-3);
        adapter.run(20 * x::telem::SECOND);
        adapter.drift = drift;
        const auto time = adapter.frame(x::telem::HOUR, x::telem::TimeSpan(0));
        return (time - adapter.due()).abs();
    };
    for (const double drift: {2.1e-3, 2.5e-3, 0.0, -1.0, -0.9999})
        ASSERT_LE(give(drift), CLOCK_JUMP) << drift;
}

/// @brief it should start again at the next frame after a reset, as when the adapter
/// opens again, and give no time before the last one.
TEST(AdapterClock, StartsAgainAfterReset) {
    Adapter adapter;
    adapter.run(10 * x::telem::SECOND);
    const auto last = adapter.frame(x::telem::MILLISECOND, x::telem::TimeSpan(0));
    adapter.clock.reset();
    adapter.shift = 40 * x::telem::MILLISECOND;
    const auto late = 2 * x::telem::MILLISECOND;
    const auto time = adapter.frame(x::telem::MILLISECOND, late);
    ASSERT_EQ(time, adapter.due() + late);
    ASSERT_GE(time, last);
}
}
