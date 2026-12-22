// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstring>
#include <fstream>
#include <map>
#include <optional>
#include <string>
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/stl/join/join.h"

namespace arc::stl::join {
namespace {
constexpr std::int64_t SECOND = x::telem::SECOND.nanoseconds();
constexpr std::int64_t MS = x::telem::MILLISECOND.nanoseconds();

std::int64_t secs(const double s) {
    return static_cast<std::int64_t>(s * static_cast<double>(SECOND));
}

x::telem::Series values(const std::vector<double> &vs) {
    return x::telem::Series(vs);
}

/// @brief returns a timestamp series of seconds, with the alignment of its first
/// sample.
x::telem::Series stamps(const std::uint64_t alignment, const std::vector<double> &s) {
    std::vector<x::telem::Timestamp> ts;
    ts.reserve(s.size());
    for (const auto v: s)
        ts.emplace_back(secs(v));
    auto series = x::telem::Series(ts);
    series.alignment = x::telem::Alignment(alignment);
    return series;
}

x::telem::Series
raw_stamps(const std::uint64_t alignment, const std::vector<std::int64_t> &s) {
    std::vector<x::telem::Timestamp> ts;
    ts.reserve(s.size());
    for (const auto v: s)
        ts.emplace_back(v);
    auto series = x::telem::Series(ts);
    series.alignment = x::telem::Alignment(alignment);
    return series;
}

/// @brief one joined sample: its stamp, its alignment, and the value of each input.
struct Sample {
    std::int64_t stamp;
    std::uint64_t alignment;
    std::vector<double> values;

    bool operator==(const Sample &) const = default;
};

std::vector<Sample> samples(const Output &out) {
    std::vector<Sample> all;
    for (size_t r = 0; r < out.count; r++) {
        const auto &run = out.runs[r];
        for (size_t k = 0; k < run.stamps.size(); k++) {
            Sample s{
                .stamp = run.stamps[k],
                .alignment = run.alignment.uint64() + k,
                .values = {}
            };
            for (const auto &v: run.values) {
                double d = 0;
                std::memcpy(&d, v.data() + k * sizeof(double), sizeof(double));
                s.values.push_back(d);
            }
            all.push_back(s);
        }
    }
    return all;
}

/// @brief a clock that the specs set by hand.
struct Clock {
    std::int64_t now = 0;

    x::telem::NowFunc func() {
        return [this] { return x::telem::Timestamp(this->now); };
    }
};

std::unique_ptr<Join>
live(Clock &clock, const size_t n, const std::vector<bool> &arrival = {}) {
    Config cfg{.inputs = {}, .primary = 0, .now = clock.func()};
    for (size_t i = 0; i < n; i++)
        cfg.inputs.push_back({
            .data_type = x::telem::FLOAT64_T,
            .arrival_timed = i < arrival.size() && arrival[i],
        });
    return ASSERT_NIL_P(Join::create(cfg));
}

std::vector<double> doubles(const nlohmann::json &j) {
    std::vector<double> out;
    if (j.is_null()) return out;
    for (const auto &v: j)
        out.push_back(v.get<double>());
    return out;
}
}

/// @brief it should hold each vector that the Go join and Pluto share, live as in
/// history: one arrival for every push, and next at y's last stamp. A live join judges
/// an input's last sample by arrival, so the spec checks only the stamps of y at or
/// before x's last stamp, where an input always has a later sample and live and history
/// agree.
TEST(JoinConformance, HoldsEachVectorLiveAsInHistory) {
    std::ifstream file("x/testdata/hold/vectors.json");
    ASSERT_TRUE(file.is_open());
    const auto doc = nlohmann::json::parse(file);
    size_t checked = 0;
    for (const auto &c: doc["cases"]) {
        SCOPED_TRACE(c["name"].get<std::string>());
        const auto y = doubles(c["y"]);
        const auto x_values = doubles(c["x"]["values"]);
        const auto x_seconds = doubles(c["x"]["seconds"]);
        const auto back = c.contains("back") ? c["back"] : nlohmann::json::object();
        Clock clock;
        auto j = live(clock, 2);
        std::vector<double> index(y.size());
        for (size_t k = 0; k < index.size(); k++)
            index[k] = static_cast<double>(k);
        if (back.contains("seconds")) {
            const auto bv = doubles(back["values"]);
            const auto bs = doubles(back["seconds"]);
            ASSERT_NIL(j->load(1, values(bv), stamps(0, bs)));
        }
        ASSERT_NIL(j->push(0, values(index), stamps(0, y)));
        ASSERT_NIL(j->push(1, values(x_values), stamps(0, x_seconds)));
        Output out;
        j->next(secs(y.back()), out);
        std::map<std::uint64_t, double> held;
        for (const auto &s: samples(out))
            held[s.alignment] = s.values[1];
        if (x_seconds.empty()) continue;
        const auto x_last = x_seconds.back();
        for (size_t k = 0; k < y.size(); k++) {
            if (y[k] > x_last) break;
            const auto &want = c["held"][k];
            if (want.is_null())
                EXPECT_FALSE(held.contains(k)) << "stamp " << y[k];
            else {
                ASSERT_TRUE(held.contains(k)) << "stamp " << y[k];
                EXPECT_EQ(held[k], want.get<double>()) << "stamp " << y[k];
            }
            checked++;
        }
    }
    EXPECT_GE(checked, 18U);
}

/// @brief it should give the answer of each live case that the Go join shares. Each
/// step loads, pushes, or calls next at the arrival now, in seconds. A refused load or
/// push fails with a validation error. An answer holds only what its own next gives,
/// and dropped, settled, and stale only where the case checks them.
TEST(JoinConformance, GivesTheAnswerOfEachLiveCase) {
    std::ifstream file("x/testdata/hold/live.json");
    ASSERT_TRUE(file.is_open());
    const auto doc = nlohmann::json::parse(file);
    ASSERT_FALSE(doc["cases"].empty());
    for (const auto &c: doc["cases"]) {
        SCOPED_TRACE(c["name"].get<std::string>());
        Clock clock;
        Config cfg{
            .inputs = {},
            .primary = c["primary"].get<size_t>(),
            .now = clock.func()
        };
        for (const auto &in: c["inputs"])
            cfg.inputs.push_back({
                .data_type = x::telem::FLOAT64_T,
                .arrival_timed = in.value("arrival_timed", false),
            });
        const auto j = ASSERT_NIL_P(Join::create(cfg));
        std::vector<std::uint64_t> pushed(cfg.inputs.size(), 0);
        for (size_t s = 0; s < c["steps"].size(); s++) {
            SCOPED_TRACE("step " + std::to_string(s));
            const auto &step = c["steps"][s];
            clock.now = secs(step["now"].get<double>());
            if (step.contains("next")) {
                const auto &want = step["next"];
                Output out;
                j->next(secs(want["until"].get<double>()), out);
                std::vector<std::pair<std::int64_t, std::vector<double>>> got;
                for (const auto &g: samples(out))
                    got.emplace_back(g.stamp, g.values);
                std::vector<std::pair<std::int64_t, std::vector<double>>> expected;
                for (const auto &w: want["out"])
                    expected.emplace_back(
                        secs(w["seconds"].get<double>()),
                        doubles(w["values"])
                    );
                EXPECT_EQ(got, expected);
                if (want.contains("dropped"))
                    EXPECT_EQ(out.dropped, want["dropped"].get<size_t>());
                if (want.contains("settled"))
                    EXPECT_EQ(out.settled, want["settled"].get<bool>());
                if (want.contains("stale")) {
                    ASSERT_EQ(out.stale.size(), want["stale"].size());
                    for (size_t k = 0; k < out.stale.size(); k++) {
                        const auto &w = want["stale"][k];
                        EXPECT_EQ(out.stale[k].input, w["input"].get<size_t>());
                        EXPECT_EQ(
                            out.stale[k].limit.nanoseconds(),
                            secs(w["limit"].get<double>())
                        );
                    }
                }
                continue;
            }
            const bool load = step.contains("load");
            ASSERT_TRUE(load || step.contains("push"));
            const auto &act = step[load ? "load" : "push"];
            const auto i = act["input"].get<size_t>();
            const auto data = values(doubles(act["values"]));
            const auto time = stamps(pushed[i], doubles(act["seconds"]));
            const auto err = load ? j->load(i, data, time) : j->push(i, data, time);
            if (act.value("refused", false)) {
                ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
                continue;
            }
            ASSERT_NIL(err);
            pushed[i] += data.size();
        }
    }
}

/// @brief it should hold an input that stops for three frame gaps, then drop it. Two
/// 1 kHz inputs in frames of 40 samples. The other input's last frame arrives at
/// 180 ms, and its frames come 40 ms apart, so it holds for up to 120 ms after that:
/// the primary frames that arrive at 200 ms to 280 ms hold, and those at 320 ms and
/// 360 ms drop. Frame 0 has no other input.
TEST(Join, HoldsAnInputThatStopsForThreeFrameGapsThenDrops) {
    constexpr size_t frame = 40;
    constexpr size_t frames = 9;
    constexpr size_t stop = 4;
    Clock clock;
    auto j = live(clock, 2);
    Output out;
    std::vector<size_t> dropped;
    for (size_t f = 0; f < frames; f++) {
        std::vector<double> ps(frame);
        std::vector<double> vs(frame);
        for (size_t k = 0; k < frame; k++) {
            ps[k] = static_cast<double>(f * frame + k) / 1000;
            vs[k] = static_cast<double>(f * frame + k);
        }
        clock.now = static_cast<std::int64_t>(40 * (f + 1)) * MS;
        ASSERT_NIL(j->push(0, values(vs), stamps(f * frame, ps)));
        const auto before = out.dropped;
        j->next(secs(ps.back()), out);
        dropped.push_back(out.dropped - before);
        if (f < stop) {
            clock.now += 20 * MS;
            std::vector<double> others(frame);
            for (size_t k = 0; k < frame; k++)
                others[k] = ps[k] + 0.0005;
            ASSERT_NIL(j->push(1, values(vs), stamps(0, others)));
        }
    }
    EXPECT_EQ(dropped, (std::vector<size_t>{frame, 0, 0, 0, 0, 0, 0, frame, frame}));
}

/// @brief it should drop only the primary frame before the other input's first frame.
/// Two 1 kHz inputs on two clocks in frames of 40. At frame 1 the other input has no
/// frame gap yet, so its window comes from the primary's frame gaps.
TEST(Join, DropsOnlyThePrimaryFrameBeforeTheOtherInputsFirstFrame) {
    constexpr size_t frame = 40;
    constexpr size_t frames = 10;
    Clock clock;
    auto j = live(clock, 2);
    Output out;
    std::vector<size_t> dropped;
    for (size_t f = 0; f < frames; f++) {
        std::vector<std::int64_t> primary(frame);
        std::vector<std::int64_t> other(frame);
        std::vector<double> pv(frame);
        std::vector<double> ov(frame);
        for (size_t k = 0; k < frame; k++) {
            const auto s = static_cast<std::int64_t>(f * frame + k);
            primary[k] = s * MS;
            other[k] = s * MS + MS / 2;
            pv[k] = static_cast<double>(s);
            ov[k] = -static_cast<double>(s);
        }
        clock.now = static_cast<std::int64_t>(40 * (f + 1)) * MS;
        ASSERT_NIL(j->push(0, values(pv), raw_stamps(f * frame, primary)));
        const auto before = out.dropped;
        j->next(primary.back(), out);
        dropped.push_back(out.dropped - before);
        clock.now += 20 * MS;
        ASSERT_NIL(j->push(1, values(ov), raw_stamps(0, other)));
    }
    EXPECT_EQ(dropped, (std::vector<size_t>{frame, 0, 0, 0, 0, 0, 0, 0, 0, 0}));
}

/// @brief the span in seconds that the input's stamps lag the primary's.
class JoinLag : public ::testing::TestWithParam<double> {};

/// @brief it should hold an input whose stamps lag the primary's by a fixed span while
/// its frames arrive. Only the first primary frame, before the input's first, drops.
TEST_P(JoinLag, HoldsAnInputWhoseStampsLagThePrimarysWhileItsFramesArrive) {
    const auto lag = GetParam();
    Clock clock;
    auto j = live(clock, 2);
    constexpr size_t n = 40;
    std::vector<size_t> drops(n);
    Output out;
    for (size_t f = 0; f < n; f++) {
        clock.now = secs(10 + 0.04 * static_cast<double>(f + 1));
        std::vector<double> primary(40);
        std::vector<double> input(20);
        for (size_t k = 0; k < primary.size(); k++)
            primary[k] = 10 + 0.001 * static_cast<double>(40 * f + k);
        for (size_t k = 0; k < input.size(); k++)
            input[k] = 10 - lag + 0.002 * static_cast<double>(20 * f + k);
        ASSERT_NIL(j->push(0, values(primary), stamps(40 * f, primary)));
        const auto before = out.dropped;
        j->next(secs(primary[39]), out);
        drops[f] = out.dropped - before;
        ASSERT_NIL(j->push(1, values(input), stamps(0, input)));
    }
    std::vector<size_t> want(n);
    want[0] = 40;
    EXPECT_EQ(drops, want);
}

INSTANTIATE_TEST_SUITE_P(Lags, JoinLag, ::testing::Values(0.2, 1.0));

/// @brief it should hold a loaded sample within one hold limit of its own stamp.
TEST(Join, HoldsALoadedSampleWithinOneHoldLimitOfItsOwnStamp) {
    Clock clock;
    auto j = live(clock, 2);
    std::vector<double> stored(17);
    for (size_t i = 0; i < stored.size(); i++)
        stored[i] = static_cast<double>(i);
    ASSERT_NIL(j->load(1, values(stored), stamps(0, stored)));
    ASSERT_NIL(j->push(0, values({1, 2, 3}), stamps(0, {18, 19, 20})));
    Output out;
    j->next(secs(20), out);
    // The limit is 3 s: 18 s and 19 s hold the sample at 16 s, and 20 s drops.
    EXPECT_EQ(out.dropped, 1U);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 2U);
    EXPECT_EQ(got[0].values[1], 16);
}

/// @brief it should load an input after next ran with no push of it, as the Driver
/// loads stored samples when its read lands.
TEST(Join, LoadsAnInputAfterNextRanWithNoPushOfIt) {
    Clock clock;
    auto j = live(clock, 2);
    clock.now = secs(18);
    ASSERT_NIL(j->push(0, values({1}), stamps(0, {18})));
    Output out;
    j->next(secs(18), out);
    EXPECT_EQ(out.dropped, 1U);
    std::vector<double> stored(17);
    for (size_t i = 0; i < stored.size(); i++)
        stored[i] = static_cast<double>(i + 2);
    ASSERT_NIL(j->load(1, values(stored), stamps(0, stored)));
    clock.now = secs(19);
    ASSERT_NIL(j->push(0, values({2}), stamps(1, {19})));
    out.reset();
    j->next(secs(19), out);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 1U);
    EXPECT_EQ(got[0].values, (std::vector<double>{2, 18}));
}

/// @brief it should refuse a load of an input after its first push.
TEST(Join, RefusesALoadAfterTheInputsFirstPush) {
    Clock clock;
    auto j = live(clock, 2);
    clock.now = secs(10);
    ASSERT_NIL(j->push(1, values({1}), stamps(0, {10})));
    EXPECT_TRUE(j->pushed(1));
    ASSERT_OCCURRED_AS(j->load(1, values({2}), stamps(0, {9})), x::errors::VALIDATION);
}

/// @brief it should refuse a load of an arrival-timed input.
TEST(Join, RefusesALoadOfAnArrivalTimedInput) {
    Clock clock;
    auto j = live(clock, 2, {false, true});
    ASSERT_OCCURRED_AS(j->load(1, values({2}), stamps(0, {9})), x::errors::VALIDATION);
}

/// @brief it should not count the loaded samples as a frame when it judges whether
/// the join settled.
TEST(Join, CountsNoLoadedSamplesAsAFrameWhenItSettles) {
    Clock clock;
    auto j = live(clock, 2);
    ASSERT_NIL(j->load(1, values({1, 2, 3}), stamps(0, {1, 2, 3})));
    Output out;
    for (const double s: {100.0, 101.0, 102.0}) {
        clock.now = secs(s);
        ASSERT_NIL(j->push(0, values({s}), stamps(static_cast<std::uint64_t>(s), {s})));
        out.reset();
        j->next(secs(s), out);
    }
    // Frames at 100, 101, and 102 s: 3 times the median gap is 3 s, and only 2 s
    // have passed since the first frame.
    EXPECT_FALSE(out.settled);
    clock.now = secs(103);
    ASSERT_NIL(j->push(0, values({103}), stamps(103, {103})));
    out.reset();
    j->next(secs(103), out);
    EXPECT_TRUE(out.settled);
}

/// @brief it should skip each pushed stamp that does not follow the input's last
/// stamp.
TEST(Join, SkipsEachPushedStampThatDoesNotFollowTheInputsLast) {
    Clock clock;
    auto j = live(clock, 2);
    ASSERT_NIL(j->load(1, values({10, 20}), stamps(0, {1, 2})));
    ASSERT_NIL(j->push(1, values({20, 30, 25, 40}), stamps(0, {2, 3, 2.5, 4})));
    ASSERT_NIL(j->push(0, values({1, 2, 3, 4}), stamps(0, {1, 2, 3, 4})));
    Output out;
    j->next(secs(4), out);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 4U);
    EXPECT_EQ(got[0].values[1], 10);
    EXPECT_EQ(got[1].values[1], 20);
    EXPECT_EQ(got[2].values[1], 30);
    EXPECT_EQ(got[3].values[1], 40);
}

/// @brief it should refuse a load whose stamps do not rise, and accept a later valid
/// load.
TEST(Join, RefusesALoadWhoseStampsDoNotRise) {
    Clock clock;
    auto j = live(clock, 2);
    ASSERT_OCCURRED_AS(
        j->load(1, values({10, 20, 30}), stamps(0, {1, 2, 1.5})),
        x::errors::VALIDATION
    );
    ASSERT_NIL(j->load(1, values({40}), stamps(0, {3})));
}

struct InvalidPush {
    std::string name;
    size_t input;
    x::telem::Series data;
    x::telem::Series time;
};

/// @brief it should refuse each push that the doc of push names as invalid.
TEST(Join, RefusesEachPushThatPushDocumentsAsInvalid) {
    auto stepped = stamps(0, {1});
    stepped.alignment_multiple = 2;
    std::vector<InvalidPush> cases;
    cases.push_back({"an input that does not exist", 2, values({1}), stamps(0, {1})});
    cases.push_back({"stamps that are not timestamps", 1, values({1}), values({1})});
    cases.push_back(
        {"a data type that is not the input's",
         1,
         x::telem::Series(std::vector<std::int64_t>{1}),
         stamps(0, {1})}
    );
    cases.push_back({"more samples than stamps", 1, values({1, 2}), stamps(0, {1})});
    cases.push_back(
        {"a primary whose alignment steps by 2", 0, values({1}), std::move(stepped)}
    );
    for (const auto &c: cases) {
        SCOPED_TRACE(c.name);
        Clock clock;
        auto j = live(clock, 2);
        ASSERT_OCCURRED_AS(j->push(c.input, c.data, c.time), x::errors::VALIDATION);
    }
}

/// @brief it should refuse a config with an arrival-timed primary, an input of an
/// unknown density, a primary that is not an input, or no clock.
TEST(Join, RefusesAnArrivalTimedPrimaryAndAnUnknownDensity) {
    Clock clock;
    ASSERT_OCCURRED_AS_P(
        Join::create({
            .inputs = {{.data_type = x::telem::FLOAT64_T, .arrival_timed = true}},
            .primary = 0,
            .now = clock.func(),
        }),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(
        Join::create({
            .inputs = {{.data_type = x::telem::DataType("unknown")}},
            .primary = 0,
            .now = clock.func(),
        }),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(
        Join::create({
            .inputs = {{.data_type = x::telem::FLOAT64_T}},
            .primary = 1,
            .now = clock.func(),
        }),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(
        Join::create({.inputs = {{.data_type = x::telem::FLOAT64_T}}, .primary = 0}),
        x::errors::VALIDATION
    );
}

/// @brief it should give the arrival window of an input judged by arrival. The input
/// sends 10 samples 100 ms apart in a frame each second, so its hold limit is 300 ms
/// and its window 3 s. It stops after its frame at 9 s, and the
/// primary's stamp at 13 s arrives 4 s after the input's last frame.
TEST(Join, GivesTheArrivalWindowOfAnInputJudgedByArrival) {
    Clock clock;
    auto j = live(clock, 2);
    Output out;
    for (size_t s = 0; s < 14; s++) {
        const auto sec = static_cast<double>(s);
        clock.now = secs(sec);
        if (s < 10) {
            std::vector<double> in(10);
            for (size_t k = 0; k < in.size(); k++)
                in[k] = sec + static_cast<double>(k) / 10;
            ASSERT_NIL(j->push(1, values(in), stamps(10 * s, in)));
        }
        ASSERT_NIL(j->push(0, values({1}), stamps(s, {sec + 0.95})));
        out.reset();
        j->next(x::telem::Timestamp::max().nanoseconds(), out);
    }
    EXPECT_EQ(out.dropped, 1U);
    ASSERT_EQ(out.stale.size(), 1U);
    EXPECT_EQ(out.stale[0].input, 1U);
    EXPECT_EQ(out.stale[0].limit, 3 * x::telem::SECOND);
    EXPECT_TRUE(out.settled);
}

/// @brief it should give the arrival window of an arrival-timed input. The input
/// arrives each second until 4 s, so its window is 3 s, and the primary's frame at 8 s
/// comes 4 s after its last.
TEST(Join, GivesTheArrivalWindowOfAnArrivalTimedInput) {
    Clock clock;
    auto j = live(clock, 2, {false, true});
    Output out;
    for (size_t s = 0; s < 9; s++) {
        const auto sec = static_cast<double>(s);
        clock.now = secs(sec);
        if (s < 5)
            ASSERT_NIL(
                j->push(1, values({sec}), x::telem::Series(x::telem::TIMESTAMP_T, 0))
            );
        ASSERT_NIL(j->push(0, values({1}), stamps(s, {sec})));
        out.reset();
        j->next(x::telem::Timestamp::max().nanoseconds(), out);
    }
    ASSERT_EQ(out.stale.size(), 1U);
    EXPECT_EQ(out.stale[0].input, 1U);
    EXPECT_EQ(out.stale[0].limit, 3 * x::telem::SECOND);
}

/// @brief it should hold the newest sample of an arrival-timed input for each stamp.
TEST(Join, HoldsTheNewestSampleOfAnArrivalTimedInput) {
    Clock clock;
    auto j = live(clock, 2, {false, true});
    ASSERT_NIL(
        j->push(1, values({1, 2, 3}), x::telem::Series(x::telem::TIMESTAMP_T, 0))
    );
    ASSERT_NIL(j->push(0, values({7, 8}), stamps(0, {1, 2})));
    Output out;
    j->next(secs(2), out);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 2U);
    EXPECT_EQ(got[0].values, (std::vector<double>{7, 3}));
    EXPECT_EQ(got[1].values, (std::vector<double>{8, 3}));
}

/// @brief it should name an input past its hold limit with the limit. The input's
/// intervals are 1 s, so its limit is 3 s: 16 s and 18 s hold the sample at 16 s, and
/// 20 s drops.
TEST(Join, NamesAnInputPastItsHoldLimitWithTheLimit) {
    Clock clock;
    auto j = live(clock, 2);
    std::vector<double> held(17);
    for (size_t i = 0; i < held.size(); i++)
        held[i] = static_cast<double>(i);
    ASSERT_NIL(j->load(1, values(held), stamps(0, held)));
    ASSERT_NIL(j->push(0, values({16, 18, 20}), stamps(0, {16, 18, 20})));
    Output out;
    j->next(secs(20), out);
    EXPECT_EQ(out.dropped, 1U);
    ASSERT_EQ(out.stale.size(), 1U);
    EXPECT_EQ(out.stale[0].input, 1U);
    EXPECT_EQ(out.stale[0].limit, 3 * x::telem::SECOND);
}

/// @brief it should name each stale input once, in input order.
TEST(Join, NamesEachStaleInputOnceInInputOrder) {
    Clock clock;
    auto j = live(clock, 3);
    std::vector<double> held(17);
    for (size_t i = 0; i < held.size(); i++)
        held[i] = static_cast<double>(i);
    ASSERT_NIL(j->load(1, values(held), stamps(0, held)));
    ASSERT_NIL(j->load(2, values({30}), stamps(0, {30})));
    ASSERT_NIL(j->push(0, values({20, 21, 22}), stamps(0, {20, 21, 22})));
    Output out;
    j->next(secs(22), out);
    EXPECT_EQ(out.dropped, 3U);
    ASSERT_EQ(out.stale.size(), 2U);
    EXPECT_EQ(out.stale[0].input, 1U);
    EXPECT_EQ(out.stale[0].limit, 3 * x::telem::SECOND);
    EXPECT_EQ(out.stale[1].input, 2U);
    EXPECT_EQ(out.stale[1].limit, x::telem::TimeSpan(0));
}

/// @brief it should start a new run at a gap in the primary's alignments.
TEST(Join, StartsANewRunAtAGapInThePrimarysAlignments) {
    Clock clock;
    auto j = live(clock, 2);
    ASSERT_NIL(j->push(1, values({5, 6, 7, 8}), stamps(0, {1, 2, 3, 4})));
    ASSERT_NIL(j->push(0, values({1, 2}), stamps(0, {1, 2})));
    ASSERT_NIL(j->push(0, values({3, 4}), stamps(10, {3, 4})));
    Output out;
    j->next(secs(4), out);
    ASSERT_EQ(out.count, 2U);
    EXPECT_EQ(out.runs[0].alignment.uint64(), 0U);
    EXPECT_EQ(out.runs[0].stamps.size(), 2U);
    EXPECT_EQ(out.runs[1].alignment.uint64(), 10U);
    EXPECT_EQ(out.runs[1].time_range.start.nanoseconds(), secs(3));
    EXPECT_EQ(out.runs[1].time_range.end.nanoseconds(), secs(4) + 1);
}

/// @brief it should join a variable-density input with its length prefix kept.
TEST(Join, JoinsAVariableDensityInput) {
    Clock clock;
    Config cfg{
        .inputs =
            {
                {.data_type = x::telem::FLOAT64_T},
                {.data_type = x::telem::STRING_T},
            },
        .primary = 0,
        .now = clock.func(),
    };
    const auto j = ASSERT_NIL_P(Join::create(cfg));
    ASSERT_NIL(j->push(
        1,
        x::telem::Series(std::vector<std::string>{"a", "bb", "ccc"}),
        stamps(0, {1, 2, 3})
    ));
    ASSERT_NIL(j->push(0, values({1, 2, 3, 4}), stamps(0, {1, 2.5, 3, 4})));
    Output out;
    j->next(secs(4), out);
    ASSERT_EQ(out.count, 1U);
    const auto &bytes = out.runs[0].values[1];
    const auto s = x::telem::Series::from_bytes(
        x::telem::STRING_T,
        bytes.size(),
        std::span(reinterpret_cast<const std::uint8_t *>(bytes.data()), bytes.size())
    );
    EXPECT_EQ(s.strings(), (std::vector<std::string>{"a", "bb", "ccc", "ccc"}));
}

}
