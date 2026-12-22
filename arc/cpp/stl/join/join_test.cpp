// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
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

std::unique_ptr<Join> live(const size_t n, const std::vector<bool> &arrival = {}) {
    Config cfg{.inputs = {}, .primary = 0};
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

/// @brief it should hold each vector that the Go join and Pluto share, with the
/// look-back loaded and every sample pushed before next.
TEST(JoinConformance, HoldsEachVector) {
    std::ifstream file("x/testdata/hold/vectors.json");
    ASSERT_TRUE(file.is_open());
    const auto doc = nlohmann::json::parse(file);
    ASSERT_FALSE(doc["cases"].empty());
    for (const auto &c: doc["cases"]) {
        SCOPED_TRACE(c["name"].get<std::string>());
        const auto y = doubles(c["y"]);
        const auto x_values = doubles(c["x"]["values"]);
        const auto x_seconds = doubles(c["x"]["seconds"]);
        const auto back = c.contains("back") ? c["back"] : nlohmann::json::object();
        auto j = live(2);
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
        for (size_t k = 0; k < y.size(); k++) {
            const auto &want = c["held"][k];
            if (want.is_null())
                EXPECT_FALSE(held.contains(k)) << "stamp " << y[k];
            else {
                ASSERT_TRUE(held.contains(k)) << "stamp " << y[k];
                EXPECT_EQ(held[k], want.get<double>()) << "stamp " << y[k];
            }
        }
    }
}

/// @brief it should give the answer of each live case that the Go join shares. Each
/// step loads, pushes, or calls next. A refused load or push fails with a validation
/// error. An answer holds only what its own next gives.
TEST(JoinConformance, GivesTheAnswerOfEachLiveCase) {
    std::ifstream file("x/testdata/hold/live.json");
    ASSERT_TRUE(file.is_open());
    const auto doc = nlohmann::json::parse(file);
    ASSERT_FALSE(doc["cases"].empty());
    for (const auto &c: doc["cases"]) {
        SCOPED_TRACE(c["name"].get<std::string>());
        Config cfg{
            .inputs = {},
            .primary = c["primary"].get<size_t>(),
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
                std::vector<size_t> missing;
                if (want.contains("missing"))
                    missing = want["missing"].get<std::vector<size_t>>();
                EXPECT_EQ(out.missing, missing);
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

/// @brief it should hold the last sample of an input that stops, for each later frame
/// of the primary. Two 1 kHz inputs in frames of 40 samples; the other input's stamps
/// lie half a sample after the primary's, and its frames arrive after them.
TEST(Join, HoldsTheLastSampleOfAnInputThatStops) {
    constexpr size_t frame = 40;
    constexpr size_t frames = 9;
    constexpr size_t stop = 4;
    auto j = live(2);
    for (size_t f = 0; f < frames; f++) {
        std::vector<double> primary(frame);
        std::vector<double> other(frame);
        std::vector<double> vs(frame);
        for (size_t k = 0; k < frame; k++) {
            primary[k] = static_cast<double>(f * frame + k) / 1000;
            other[k] = primary[k] + 0.0005;
            vs[k] = static_cast<double>(f * frame + k);
        }
        ASSERT_NIL(j->push(0, values(vs), stamps(f * frame, primary)));
        Output out;
        j->next(secs(primary.back()), out);
        std::vector<double> held;
        for (const auto &s: samples(out))
            held.push_back(s.values[1]);
        if (f == 0)
            EXPECT_TRUE(held.empty());
        else
            EXPECT_EQ(
                held,
                std::vector<double>(
                    frame,
                    static_cast<double>(std::min(f, stop) * frame - 1)
                )
            ) << "frame "
              << f;
        if (f < stop) ASSERT_NIL(j->push(1, values(vs), stamps(0, other)));
    }
}

/// @brief it should join each sample of two inputs on one clock in one run, the last
/// of each push included.
TEST(Join, JoinsTwoInputsOnOneClockInOneRun) {
    constexpr size_t n = 300;
    auto j = live(2);
    std::vector<double> at(n);
    std::vector<double> other(n);
    for (size_t k = 0; k < n; k++) {
        at[k] = static_cast<double>(k);
        other[k] = -at[k];
    }
    ASSERT_NIL(j->push(0, values(at), stamps(0, at)));
    ASSERT_NIL(j->push(1, values(other), stamps(0, at)));
    Output out;
    j->next(secs(at.back()), out);
    EXPECT_EQ(out.count, 1U);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), n);
    for (size_t k = 0; k < n; k++)
        EXPECT_EQ(got[k].values, (std::vector<double>{at[k], other[k]}));
}

/// @brief it should keep a bounded number of samples of an input while the primary is
/// silent. A primary stamp before the oldest one that it keeps gets no output and
/// names the input.
TEST(Join, BoundsTheSamplesThatItKeepsWhileThePrimaryIsSilent) {
    constexpr size_t extra = 10;
    auto j = live(2);
    std::vector<double> at(MOST + extra);
    for (size_t k = 0; k < at.size(); k++)
        at[k] = static_cast<double>(k);
    ASSERT_NIL(j->push(1, values(at), stamps(0, at)));
    Output out;
    j->next(x::telem::Timestamp::max().nanoseconds(), out);
    constexpr double oldest = extra - 1;
    ASSERT_NIL(j->push(
        0,
        values({1, 2, 3}),
        stamps(0, {oldest - 1, oldest, static_cast<double>(at.size())})
    ));
    j->next(secs(static_cast<double>(at.size())), out);
    EXPECT_EQ(out.missing, std::vector<size_t>{1});
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 2U);
    EXPECT_EQ(got[0].values, (std::vector<double>{2, oldest}));
    EXPECT_EQ(got[1].values, (std::vector<double>{3, at.back()}));
}

/// @brief it should add the samples of a load after a push that come before the first
/// pushed one, and drop the others.
TEST(Join, TakesALoadUpToTheInputsFirstPush) {
    auto j = live(2);
    ASSERT_NIL(j->push(1, values({50, 60}), stamps(0, {5, 6})));
    ASSERT_NIL(j->push(0, values({1}), stamps(0, {2})));
    Output out;
    j->next(secs(2), out);
    EXPECT_EQ(out.missing, std::vector<size_t>{1});
    out.reset();
    ASSERT_NIL(j->load(1, values({10, 30, 40, 99}), stamps(0, {1, 3, 4, 5})));
    ASSERT_NIL(j->push(0, values({2, 3, 4, 5}), stamps(1, {2.5, 3.5, 5, 6})));
    j->next(secs(6), out);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 4U);
    EXPECT_EQ(got[0].values, (std::vector<double>{2, 10}));
    EXPECT_EQ(got[1].values, (std::vector<double>{3, 30}));
    EXPECT_EQ(got[2].values, (std::vector<double>{4, 50}));
    EXPECT_EQ(got[3].values, (std::vector<double>{5, 60}));
}

/// @brief it should add the samples of two loads, one before and one after a push, in
/// the order of their stamps.
TEST(Join, TakesALoadBetweenALoadAndAPush) {
    auto j = live(2);
    ASSERT_NIL(j->load(1, values({10}), stamps(0, {1})));
    ASSERT_NIL(j->push(1, values({50}), stamps(0, {5})));
    ASSERT_NIL(j->load(1, values({99, 30}), stamps(0, {1, 3})));
    ASSERT_NIL(j->push(0, values({1, 2, 3}), stamps(0, {2, 4, 6})));
    Output out;
    j->next(secs(6), out);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 3U);
    EXPECT_EQ(got[0].values[1], 99);
    EXPECT_EQ(got[1].values[1], 30);
    EXPECT_EQ(got[2].values[1], 50);
}

/// @brief it should add the samples of two loads after a push, in the order of their
/// stamps.
TEST(Join, TakesTwoLoadsAfterAPush) {
    auto j = live(2);
    ASSERT_NIL(j->push(1, values({50}), stamps(0, {5})));
    ASSERT_NIL(j->load(1, values({10}), stamps(0, {1})));
    ASSERT_NIL(j->load(1, values({30}), stamps(1, {3})));
    ASSERT_NIL(j->push(0, values({1, 2, 3}), stamps(0, {2, 4, 6})));
    Output out;
    j->next(secs(6), out);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 3U);
    EXPECT_EQ(got[0].values, (std::vector<double>{1, 10}));
    EXPECT_EQ(got[1].values, (std::vector<double>{2, 30}));
    EXPECT_EQ(got[2].values, (std::vector<double>{3, 50}));
}

/// @brief it should do nothing for a load once the join passed the first pushed sample.
TEST(Join, DropsALoadAfterItPassedTheInputsFirstPush) {
    auto j = live(2);
    ASSERT_NIL(j->push(1, values({50}), stamps(0, {5})));
    ASSERT_NIL(j->push(0, values({1}), stamps(0, {5})));
    Output out;
    j->next(secs(5), out);
    out.reset();
    ASSERT_NIL(j->load(1, values({10}), stamps(0, {1})));
    ASSERT_NIL(j->push(0, values({2}), stamps(1, {6})));
    j->next(secs(6), out);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 1U);
    EXPECT_EQ(got[0].values, (std::vector<double>{2, 50}));
}

/// @brief it should refuse a load of the primary after its first push.
TEST(Join, RefusesALoadOfThePrimaryAfterItsFirstPush) {
    auto j = live(2);
    ASSERT_NIL(j->push(0, values({1}), stamps(0, {10})));
    ASSERT_OCCURRED_AS(j->load(0, values({2}), stamps(0, {9})), x::errors::VALIDATION);
}

/// @brief it should refuse a load of an arrival-timed input.
TEST(Join, RefusesALoadOfAnArrivalTimedInput) {
    auto j = live(2, {false, true});
    ASSERT_OCCURRED_AS(j->load(1, values({2}), stamps(0, {9})), x::errors::VALIDATION);
}

/// @brief it should skip each pushed stamp that does not follow the input's last
/// stamp.
TEST(Join, SkipsEachPushedStampThatDoesNotFollowTheInputsLast) {
    auto j = live(2);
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

/// @brief it should skip each loaded stamp before the input's last stamp.
TEST(Join, SkipsEachLoadedStampBeforeTheInputsLast) {
    auto j = live(2);
    ASSERT_NIL(j->load(1, values({10, 20, 15, 30}), stamps(0, {1, 2, 1.5, 3})));
    ASSERT_NIL(j->push(0, values({1, 2, 3}), stamps(0, {1.6, 2, 3})));
    Output out;
    j->next(secs(3), out);
    const auto got = samples(out);
    ASSERT_EQ(got.size(), 3U);
    EXPECT_EQ(got[0].values[1], 10);
    EXPECT_EQ(got[1].values[1], 20);
    EXPECT_EQ(got[2].values[1], 30);
}

/// @brief it should hold the last sample of a stamp that two loads after the input's
/// first push repeat, also when a stamp falls between them.
TEST(Join, HoldsTheLastSampleOfAStampThatTwoLoadsRepeatAfterAPush) {
    for (const double second: {5.0, 4.0}) {
        SCOPED_TRACE(second);
        auto j = live(2);
        ASSERT_NIL(j->push(1, values({99}), stamps(9, {7})));
        ASSERT_NIL(j->load(1, values({10, 20}), stamps(0, {5, second})));
        ASSERT_NIL(j->load(1, values({30, 40}), stamps(2, {5, 6})));
        ASSERT_NIL(j->push(0, values({1, 2}), stamps(0, {5, 6})));
        Output out;
        j->next(secs(6), out);
        const auto got = samples(out);
        ASSERT_EQ(got.size(), 2U);
        EXPECT_EQ(got[0].values, (std::vector<double>{1, 30}));
        EXPECT_EQ(got[1].values, (std::vector<double>{2, 40}));
    }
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
        auto j = live(2);
        ASSERT_OCCURRED_AS(j->push(c.input, c.data, c.time), x::errors::VALIDATION);
    }
}

/// @brief it should refuse a config with an arrival-timed primary, an input of an
/// unknown density, or a primary that is not an input.
TEST(Join, RefusesAnArrivalTimedPrimaryAndAnUnknownDensity) {
    ASSERT_OCCURRED_AS_P(
        Join::create({
            .inputs = {{.data_type = x::telem::FLOAT64_T, .arrival_timed = true}},
            .primary = 0,
        }),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(
        Join::create({
            .inputs = {{.data_type = x::telem::DataType("unknown")}},
            .primary = 0,
        }),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(
        Join::create({
            .inputs = {{.data_type = x::telem::FLOAT64_T}},
            .primary = 1,
        }),
        x::errors::VALIDATION
    );
}

/// @brief it should hold the newest sample of an arrival-timed input for each stamp.
TEST(Join, HoldsTheNewestSampleOfAnArrivalTimedInput) {
    auto j = live(2, {false, true});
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

/// @brief it should start a new run at a gap in the primary's alignments.
TEST(Join, StartsANewRunAtAGapInThePrimarysAlignments) {
    auto j = live(2);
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
    Config cfg{
        .inputs =
            {
                {.data_type = x::telem::FLOAT64_T},
                {.data_type = x::telem::STRING_T},
            },
        .primary = 0,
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

/// @brief it should put the loaded samples of a variable-density input before its
/// pushed ones.
TEST(Join, TakesALoadOfAVariableDensityInputUpToItsFirstPush) {
    Config cfg{
        .inputs =
            {
                {.data_type = x::telem::FLOAT64_T},
                {.data_type = x::telem::STRING_T},
            },
        .primary = 0,
    };
    const auto j = ASSERT_NIL_P(Join::create(cfg));
    ASSERT_NIL(j->push(
        1,
        x::telem::Series(std::vector<std::string>{"live", "last"}),
        stamps(0, {3, 4})
    ));
    ASSERT_NIL(j->load(
        1,
        x::telem::Series(std::vector<std::string>{"a", "bb", "cut"}),
        stamps(0, {1, 2, 3})
    ));
    ASSERT_NIL(j->push(0, values({1, 2, 3, 4}), stamps(0, {1, 2, 3, 4})));
    Output out;
    j->next(secs(4), out);
    ASSERT_EQ(out.count, 1U);
    const auto &bytes = out.runs[0].values[1];
    const auto s = x::telem::Series::from_bytes(
        x::telem::STRING_T,
        bytes.size(),
        std::span(reinterpret_cast<const std::uint8_t *>(bytes.data()), bytes.size())
    );
    EXPECT_EQ(s.strings(), (std::vector<std::string>{"a", "bb", "live", "last"}));
}

}
