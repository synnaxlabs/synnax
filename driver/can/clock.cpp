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
#include <cstddef>
#include <cstdint>
#include <vector>

#include "x/cpp/telem/telem.h"

#include "driver/can/clock.h"

namespace driver::can {
namespace {
/// @brief HISTORY is the number of windows that the line of an AdapterClock fits. The
/// drift of a CANable 2 changes by 100 ppm in 10 s, so a longer history lags behind it.
constexpr std::size_t HISTORY = 12;
/// @brief MIN_HISTORY is the least number of windows that give a drift. The pairs of
/// two windows can lie so close that the delay of the host decides the line.
constexpr std::size_t MIN_HISTORY = 3;
/// @brief MAX_DRIFT is the fastest drift between an adapter and the host that an
/// AdapterClock follows. ISO 11898-1 lets the clock of a CAN controller be off by 1.58%
/// at most, and a CANable 2 drifts by 2,300 ppm.
constexpr double MAX_DRIFT = 2e-2;
/// @brief MAX_SLEW is the largest error that an AdapterClock removes in one window.
const x::telem::TimeSpan MAX_SLEW = 10 * x::telem::MILLISECOND;
/// @brief MAX_STALL is the longest delay of a slow host. A longer one is a clock that
/// jumped or stopped.
const x::telem::TimeSpan MAX_STALL = 10 * x::telem::SECOND;
}

std::int64_t AdapterClock::offset(const std::int64_t adapter) const {
    const auto since = static_cast<double>(adapter - this->anchor.adapter);
    const auto window = static_cast<double>(CLOCK_WINDOW.nanoseconds());
    const double moved = this->slew * std::clamp(since / window, 0.0, 1.0);
    return this->anchor.offset + std::llround(this->drift * since + moved);
}

std::int64_t AdapterClock::delay(const Pair &p) const {
    return p.offset - this->offset(p.adapter);
}

void AdapterClock::restart(const Pair &p) {
    this->reset();
    this->anchor = p;
    this->opened = p.adapter;
    this->latest = p.adapter;
    this->low = p;
}

void AdapterClock::fit(const Pair &low, const std::int64_t now) {
    this->lows.push_back(low);
    if (this->lows.size() > HISTORY) this->lows.pop_front();
    const Pair from{.adapter = now, .offset = this->offset(now)};
    // Offsets near 2^60 lose precision as doubles, so the math is relative to from.
    const auto x = [&from](const Pair &p) {
        return static_cast<double>(p.adapter - from.adapter);
    };
    const auto y = [&from](const Pair &p) {
        return static_cast<double>(p.offset - from.offset);
    };
    const auto slope = [&](const Pair &a, const Pair &b) {
        return (y(b) - y(a)) / (x(b) - x(a));
    };
    // The lower hull of the pairs. No late pair is on it.
    std::vector<Pair> hull;
    double mean = 0;
    for (const auto &p: this->lows) {
        while (hull.size() > 1 &&
               slope(hull[hull.size() - 2], hull.back()) >= slope(hull.back(), p))
            hull.pop_back();
        hull.push_back(p);
        mean += x(p) / static_cast<double>(this->lows.size());
    }
    // The edge over the mean time is the line under every pair that is closest to them.
    this->drift = 0;
    if (this->lows.size() >= MIN_HISTORY)
        for (std::size_t i = 1; i < hull.size(); i++) {
            this->drift = slope(hull[i - 1], hull[i]);
            if (x(hull[i]) >= mean) break;
        }
    this->drift = std::clamp(this->drift, -MAX_DRIFT, MAX_DRIFT);
    double error = y(hull.front()) - this->drift * x(hull.front());
    for (const auto &p: hull)
        error = std::min(error, y(p) - this->drift * x(p));
    const auto limit = static_cast<double>(MAX_SLEW.nanoseconds());
    this->slew = std::clamp(error, -limit, limit);
    this->anchor = from;
    this->opened = now;
    this->low.reset();
}

void AdapterClock::observe(const Pair &p) {
    const auto jump = CLOCK_JUMP.nanoseconds();
    const auto window = CLOCK_WINDOW.nanoseconds();
    if (!this->opened.has_value() || p.adapter < this->latest - jump ||
        this->delay(p) < -jump) {
        this->restart(p);
        return;
    }
    // Late frames that the host receives at once are a slow host, unless the estimate
    // is old. Late frames for a whole window of host time are a clock that jumped or
    // stopped.
    const auto host = p.adapter + p.offset;
    const bool old = p.adapter - this->latest >= window;
    if (this->delay(p) <= jump)
        this->late.reset();
    else if (
        old || this->delay(p) > MAX_STALL.nanoseconds() ||
        host - this->late.value_or(host) >= window
    ) {
        this->restart(p);
        return;
    } else if (!this->late.has_value())
        this->late = host;
    // A frame that the adapter gives out of order says nothing about its clock.
    if (p.adapter <= this->latest) return;
    this->latest = p.adapter;
    auto low = this->low.value_or(p);
    if (this->delay(p) < this->delay(low)) low = p;
    this->low = low;
    // A window with only late frames stays open until a frame is on time.
    if (p.adapter - *this->opened >= window && this->delay(low) <= jump)
        this->fit(low, p.adapter);
}

x::telem::Timestamp
AdapterClock::align(const x::telem::Timestamp adapter, const x::telem::Timestamp host) {
    this->observe(
        {.adapter = adapter.nanoseconds(), .offset = (host - adapter).nanoseconds()}
    );
    auto time = adapter + x::telem::TimeSpan(this->offset(adapter.nanoseconds()));
    if (time < this->last && this->last - time <= CLOCK_JUMP) time = this->last;
    this->last = time;
    return time;
}

void AdapterClock::reset() {
    this->lows.clear();
    this->low.reset();
    this->opened.reset();
    this->late.reset();
    this->drift = 0;
    this->slew = 0;
}
}
