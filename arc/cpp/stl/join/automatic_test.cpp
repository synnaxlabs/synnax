// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <fstream>
#include <limits>
#include <optional>
#include <random>
#include <span>
#include <string>
#include <utility>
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
constexpr std::int64_t FOREVER = std::numeric_limits<std::int64_t>::max();

/// @brief the samples of one input, each with the value of its position.
struct Samples {
    std::vector<std::int64_t> stamps;
    std::vector<std::uint32_t> clocks;
    std::vector<std::uint64_t> numbers;
};

/// @brief one output: its stamp, the position of the sample of each input, and its
/// alignment.
struct Joined {
    std::int64_t stamp;
    std::vector<int> samples;
    std::uint64_t number;

    bool operator==(const Joined &) const = default;
};

std::int64_t parse_stamp(const nlohmann::json &j) {
    return std::stoll(j.get<std::string>());
}

std::uint64_t parse_number(const nlohmann::json &j) {
    return std::stoull(j.get<std::string>());
}

/// @brief returns samples whose alignments follow start.
Samples numbered(
    const std::uint32_t clock,
    const std::uint64_t start,
    std::vector<std::int64_t> stamps
) {
    Samples s{.stamps = std::move(stamps), .clocks = {}, .numbers = {}};
    for (size_t k = 0; k < s.stamps.size(); k++) {
        s.clocks.push_back(clock);
        s.numbers.push_back(start + k);
    }
    return s;
}

struct Fixture {
    std::int64_t now = 0;
    std::unique_ptr<Join> join;

    explicit Fixture(const size_t n, const std::vector<bool> &arrival = {}) {
        Config cfg{
            .inputs = {},
            .primary = AUTOMATIC,
            .now = [this] { return this->now; },
        };
        for (size_t i = 0; i < n; i++)
            cfg.inputs.push_back({
                .data_type = x::telem::FLOAT64_T,
                .arrival_timed = i < arrival.size() && arrival[i],
            });
        this->join = ASSERT_NIL_P(Join::create(cfg));
    }

    Fixture(const Fixture &) = delete;
    Fixture &operator=(const Fixture &) = delete;

    /// @brief pushes the samples of s from from to to, in a push for each stretch of
    /// alignments on one clock.
    void push(
        const size_t i,
        const Samples &s,
        size_t from,
        const size_t to,
        const bool load = false
    ) const {
        while (from < to) {
            auto end = from + 1;
            while (end < to && s.numbers[end] == s.numbers[end - 1] + 1 &&
                   s.clocks[end] == s.clocks[from])
                end++;
            std::vector<double> values;
            std::vector<x::telem::Timestamp> stamps;
            for (auto k = from; k < end; k++) {
                values.push_back(static_cast<double>(k));
                stamps.emplace_back(s.stamps[k]);
            }
            const x::telem::Series data(values);
            x::telem::Series time(stamps);
            time.alignment = x::telem::Alignment(s.numbers[from]);
            time.clock = s.clocks[from];
            EXPECT_NIL(
                load ? this->join->load(i, data, time) : this->join->push(i, data, time)
            );
            from = end;
        }
    }

    /// @brief calls next at each wake before t.
    void wake_until(const std::int64_t t, Output &out) {
        while (true) {
            const auto wake = this->join->wake();
            if (!wake.has_value() || *wake >= t) return;
            ASSERT_GT(*wake, this->now);
            this->now = *wake;
            this->join->next(FOREVER, out);
        }
    }
};

/// @brief returns the samples of out, and checks that the time range of each run spans
/// its own samples.
std::vector<Joined> joined(const Output &out) {
    std::vector<Joined> all;
    for (size_t r = 0; r < out.count; r++) {
        const auto &run = out.runs[r];
        EXPECT_EQ(run.time_range.start.nanoseconds(), run.stamps.front());
        EXPECT_EQ(run.time_range.end.nanoseconds(), run.stamps.back() + 1);
        for (size_t k = 0; k < run.stamps.size(); k++) {
            Joined o{
                .stamp = run.stamps[k],
                .samples = {},
                .number = run.alignment.uint64() + k
            };
            for (const auto &v: run.values) {
                double value = 0;
                std::memcpy(&value, v.data() + k * sizeof(double), sizeof(double));
                o.samples.push_back(static_cast<int>(value));
            }
            all.push_back(o);
        }
    }
    return all;
}

std::vector<Joined> parse_outputs(const nlohmann::json &j) {
    std::vector<Joined> all;
    for (const auto &o: j)
        all.push_back({
            .stamp = parse_stamp(o["stamp"]),
            .samples = o["samples"].get<std::vector<int>>(),
            .number = parse_number(o["number"]),
        });
    return all;
}

/// @brief fails at the first output that differs, as a diff of all is too long.
void expect_outputs(const std::vector<Joined> &got, const std::vector<Joined> &want) {
    for (size_t k = 0; k < std::min(got.size(), want.size()); k++) {
        ASSERT_EQ(got[k].stamp, want[k].stamp) << "output " << k;
        ASSERT_EQ(got[k].samples, want[k].samples) << "output " << k;
        ASSERT_EQ(got[k].number, want[k].number) << "output " << k;
    }
    ASSERT_EQ(got.size(), want.size());
}

nlohmann::json cases(const std::string &path) {
    std::ifstream file(path);
    EXPECT_TRUE(file.is_open()) << path;
    return nlohmann::json::parse(file)["cases"];
}

/// @brief the shared cases that start at the first sample, which a live join can take.
struct LeadCase {
    std::string name;
    std::vector<Samples> inputs;
    std::vector<Joined> outputs;
    /// @brief the stamps of all inputs in order.
    std::vector<std::int64_t> stamps;
};

std::vector<LeadCase> lead_cases() {
    std::vector<LeadCase> all;
    for (const auto &c: cases("x/testdata/hold/lead.json")) {
        if (!c.value("from", "").empty()) continue;
        LeadCase lead{
            .name = c["name"],
            .inputs = {},
            .outputs = parse_outputs(c["outputs"]),
            .stamps = {},
        };
        for (const auto &in: c["inputs"]) {
            Samples s{
                .stamps = {},
                .clocks = in["clocks"].get<std::vector<std::uint32_t>>(),
                .numbers = {},
            };
            for (const auto &t: in["stamps"])
                s.stamps.push_back(parse_stamp(t));
            for (const auto &n: in["numbers"])
                s.numbers.push_back(parse_number(n));
            lead.stamps.insert(lead.stamps.end(), s.stamps.begin(), s.stamps.end());
            lead.inputs.push_back(std::move(s));
        }
        std::ranges::sort(lead.stamps);
        const auto rest = std::ranges::unique(lead.stamps);
        lead.stamps.erase(rest.begin(), rest.end());
        all.push_back(std::move(lead));
    }
    EXPECT_FALSE(all.empty());
    return all;
}
}

/// @brief it should make the outputs of each case that the Go join shares, when each
/// sample arrives at its stamp.
TEST(AutomaticConformance, StreamsEachLeadCase) {
    for (const auto &c: lead_cases()) {
        SCOPED_TRACE(c.name);
        Fixture f(c.inputs.size());
        f.now = c.stamps.front();
        std::vector<size_t> next(c.inputs.size(), 0);
        Output out;
        for (const auto t: c.stamps) {
            f.wake_until(t, out);
            f.now = t;
            for (size_t i = 0; i < c.inputs.size(); i++) {
                const auto &s = c.inputs[i];
                auto to = next[i];
                while (to < s.stamps.size() && s.stamps[to] == t)
                    to++;
                f.push(i, s, next[i], to);
                next[i] = to;
            }
            f.join->next(FOREVER, out);
        }
        f.wake_until(FOREVER, out);
        expect_outputs(joined(out), c.outputs);
    }
}

/// @brief it should make the outputs of each case that the Go join shares, when the
/// samples of all inputs arrive in frames.
TEST(AutomaticConformance, JoinsTheFramesOfEachLeadCase) {
    for (const auto &c: lead_cases())
        for (const size_t size: {7, 300}) {
            SCOPED_TRACE(c.name + " in frames of " + std::to_string(size));
            Fixture f(c.inputs.size());
            std::vector<size_t> next(c.inputs.size(), 0);
            Output out;
            for (size_t k = 0; k < c.stamps.size(); k += size) {
                const auto last = c.stamps[std::min(k + size, c.stamps.size()) - 1];
                for (size_t i = 0; i < c.inputs.size(); i++) {
                    const auto &s = c.inputs[i];
                    auto to = next[i];
                    while (to < s.stamps.size() && s.stamps[to] <= last)
                        to++;
                    f.push(i, s, next[i], to);
                    next[i] = to;
                }
                f.join->next(FOREVER, out);
            }
            f.wake_until(FOREVER, out);
            expect_outputs(joined(out), c.outputs);
        }
}

/// @brief it should give the answer of each live case that the Go join shares.
TEST(AutomaticConformance, GivesTheAnswerOfEachLiveCase) {
    for (const auto &c: cases("x/testdata/hold/lead_live.json")) {
        SCOPED_TRACE(c["name"].get<std::string>());
        const auto &starts = c["starts"];
        Fixture f(starts.size());
        std::vector pushed(starts.size(), numbered(0, 0, {}));
        for (size_t s = 0; s < c["steps"].size(); s++) {
            SCOPED_TRACE("step " + std::to_string(s));
            const auto &step = c["steps"][s];
            const auto load = step.contains("load");
            if (load || step.contains("push")) {
                const auto &p = step[load ? "load" : "push"];
                if (!load) f.now = parse_stamp(p["at"]);
                const auto i = p["input"].get<size_t>();
                auto stamps = pushed[i].stamps;
                const auto from = stamps.size();
                for (const auto &t: p["stamps"])
                    stamps.push_back(parse_stamp(t));
                pushed[i] = numbered(
                    static_cast<std::uint32_t>(i + 1),
                    parse_number(starts[i]),
                    stamps
                );
                f.push(i, pushed[i], from, stamps.size(), load);
                continue;
            }
            const auto &want = step["next"];
            f.now = parse_stamp(want["at"]);
            Output out;
            f.join->next(FOREVER, out);
            expect_outputs(joined(out), parse_outputs(want["outputs"]));
            std::vector<size_t> missing;
            if (want.contains("missing"))
                missing = want["missing"].get<std::vector<size_t>>();
            EXPECT_EQ(out.missing, missing);
            const auto wake = f.join->wake();
            const auto at = want.value("wake", "");
            ASSERT_EQ(wake.has_value(), !at.empty());
            if (wake.has_value()) { EXPECT_EQ(wake.value(), std::stoll(at)); }
        }
    }
}

/// @brief sends samples that arrive one by one, each at its stamp plus a delay.
struct Feed {
    Fixture f;
    std::vector<Samples> sent;
    Output out;

    explicit Feed(const size_t n): f(n), sent(n) {}

    /// @brief lets the clock reach at, and wakes the join where it asks for it.
    void reach(const std::int64_t at) {
        this->f.wake_until(at, this->out);
        this->f.now = at;
    }

    /// @brief sends a sample of input i with the given stamp at at.
    void send(const size_t i, const std::int64_t stamp, const std::int64_t at) {
        this->reach(at);
        auto &s = this->sent[i];
        s.stamps.push_back(stamp);
        s.clocks.push_back(static_cast<std::uint32_t>(i + 1));
        s.numbers.push_back((std::uint64_t{i + 1} << 32) + s.stamps.size());
        this->f.push(i, s, s.stamps.size() - 1, s.stamps.size());
        this->f.join->next(FOREVER, this->out);
    }

    /// @brief returns the stamps of the outputs since the last call.
    std::vector<std::int64_t> take() {
        std::vector<std::int64_t> stamps;
        for (const auto &o: joined(this->out))
            stamps.push_back(o.stamp);
        this->out.reset();
        return stamps;
    }
};

constexpr auto STEP = SECOND / 10;

/// @brief sends 20 samples of inputs 0 and 1, STEP apart, those of input 1 half a STEP
/// after those of input 0, and returns the stamp of the last one of input 0.
std::int64_t send_both(Feed &feed) {
    for (std::int64_t k = 1; k <= 20; k++) {
        feed.send(0, k * STEP, k * STEP);
        feed.send(1, k * STEP + STEP / 2, k * STEP + STEP / 2);
    }
    feed.take();
    return 20 * STEP;
}

/// @brief it should give the outputs of the leading input after a pause of all inputs,
/// whichever sends first, when the stamps go on and when they have the gap too.
TEST(AutomaticPause, WaitsForTheLeadAfterAPauseOfAllInputs) {
    for (const bool lead_first: {false, true})
        for (const bool gap: {false, true})
            for (const auto pause: {16 * STEP, 100 * STEP}) {
                SCOPED_TRACE(
                    std::to_string(lead_first) + std::to_string(gap) + " " +
                    std::to_string(pause)
                );
                Feed feed(2);
                const auto last = send_both(feed);
                const auto back = last + STEP / 2 + pause;
                const auto from = gap ? back : last + STEP;
                feed.reach(back);
                // The end of the pause gives at most the last sample of input 1.
                EXPECT_LE(feed.take().size(), 1U);
                std::vector<std::int64_t> want;
                for (std::int64_t k = 0; k < 5; k++) {
                    const auto at = back + k * STEP;
                    const auto stamp = from + k * STEP;
                    if (lead_first) feed.send(0, stamp, at);
                    feed.send(1, stamp + STEP / 2, at + STEP / 4);
                    if (!lead_first) feed.send(0, stamp, at + STEP / 2);
                    want.push_back(stamp);
                }
                EXPECT_EQ(feed.take(), want);
            }
}

/// @brief it should give the samples of the other input late, and lose none, when the
/// leading input stopped in the pause.
TEST(AutomaticPause, GivesTheSamplesAfterALeadThatStoppedInThePause) {
    Feed feed(2);
    const auto last = send_both(feed);
    const auto back = last + 100 * STEP;
    feed.reach(back);
    feed.take();
    std::vector<std::int64_t> want;
    for (std::int64_t k = 0; k < 14; k++) {
        feed.send(1, back + k * STEP, back + k * STEP);
        want.push_back(back + k * STEP);
    }
    EXPECT_TRUE(feed.take().empty());
    feed.reach(back + 16 * STEP);
    EXPECT_EQ(feed.take(), want);
}

/// @brief it should not wait after a pause for an input that stopped before it.
TEST(AutomaticPause, WaitsForNoInputThatStoppedBeforeThePause) {
    Feed feed(2);
    const auto last = send_both(feed);
    for (std::int64_t k = 1; k <= 20; k++)
        feed.send(1, last + k * STEP, last + k * STEP);
    const auto back = last + 200 * STEP;
    feed.reach(back);
    feed.take();
    feed.send(1, back, back);
    EXPECT_EQ(feed.take(), (std::vector{back}));
}

/// @brief it should let an input stop while only a slow input sends.
TEST(AutomaticPause, CountsNoPauseBetweenTheSamplesOfASlowInput) {
    Feed feed(2);
    feed.send(1, 0, 0);
    for (std::int64_t k = 1; k <= 20; k++)
        feed.send(0, k * STEP, k * STEP);
    feed.take();
    for (std::int64_t k = 2; k <= 5; k++) {
        const auto at = 2 * k * SECOND;
        feed.send(1, at, at);
        EXPECT_EQ(feed.take(), (std::vector{at}));
    }
}

/// @brief it should give the output for one press of a button when the fast input has
/// stopped, with no other sample.
TEST(AutomaticPause, GivesAPressAfterTheFastInputStopped) {
    for (const auto after: {5 * STEP, 20 * STEP}) {
        SCOPED_TRACE(after);
        Feed feed(2);
        feed.send(1, 0, 0);
        for (std::int64_t k = 1; k <= 20; k++)
            feed.send(0, k * STEP, k * STEP);
        feed.take();
        const auto press = 20 * STEP + after;
        feed.send(1, press, press);
        feed.reach(std::max(press, 20 * STEP + STOP) + 2);
        EXPECT_EQ(feed.take(), (std::vector{press}));
    }
}

/// @brief it should give the output for a press in a pause of the fast inputs at once,
/// and still wait for the leading input after the pause.
TEST(AutomaticPause, TakesAPressInThePauseForNoEndOfIt) {
    Feed feed(3);
    feed.send(2, 0, 0);
    const auto last = send_both(feed);
    const auto press = last + 20 * STEP;
    feed.reach(press);
    feed.take();
    feed.send(2, press, press);
    EXPECT_EQ(feed.take(), (std::vector{press}));
    const auto back = last + 100 * STEP;
    feed.send(1, back + STEP / 2, back);
    EXPECT_TRUE(feed.take().empty());
    feed.send(0, back, back + STEP / 2);
    EXPECT_EQ(feed.take(), (std::vector{back}));
}

/// @brief it should start a new domain at sample 0 where the numbers of inputs on one
/// clock pass the last sample index.
TEST(Automatic, StartsANewDomainPastTheLastSampleIndex) {
    std::vector<std::int64_t> stamps;
    for (std::int64_t k = 1; k <= 2000; k++)
        stamps.push_back(k * x::telem::MILLISECOND.nanoseconds());
    const auto domain = std::uint64_t{7} << 32;
    Fixture probe(2);
    const auto one = numbered(1, domain, {1});
    probe.push(0, one, 0, 1);
    probe.push(1, one, 0, 1);
    Output first;
    probe.join->next(FOREVER, first);
    const auto index = joined(first)[0].number & 0xffffffff;
    const auto in = numbered(1, domain | (0x100000000 - index - 1000), stamps);
    Fixture f(2);
    f.push(0, in, 0, stamps.size());
    f.push(1, in, 0, stamps.size());
    Output out;
    f.join->next(FOREVER, out);
    const auto got = joined(out);
    ASSERT_EQ(got.size(), 2000);
    ASSERT_EQ(out.count, 2);
    EXPECT_EQ(got[999].number & 0xffffffff, 0xffffffff);
    EXPECT_EQ(got[1000].number & 0xffffffff, 0);
    EXPECT_NE(got[1000].number >> 32, got[999].number >> 32);
}

/// @brief it should not hold more than MOST samples behind a lead that stopped.
TEST(Automatic, HoldsNoMoreThanMostBehindALeadThatStopped) {
    std::vector<std::int64_t> lead;
    std::vector<std::int64_t> other;
    for (std::int64_t k = 0; k < 100'000; k++) {
        if (k < 1000) lead.push_back(SECOND + k * 1000);
        other.push_back(SECOND + k * 1000 + 1);
    }
    const auto a = numbered(1, 0, lead);
    const auto b = numbered(2, 0, other);
    Fixture f(2);
    f.now = SECOND;
    f.push(0, a, 0, 1000);
    f.push(1, b, 0, 1000);
    Output out;
    f.join->next(FOREVER, out);
    // The first input leads from its third sample on, and before that each sample of
    // both from the first of the second input on makes an output.
    EXPECT_EQ(joined(out).size(), 3 + 998);
    out.reset();
    f.push(1, b, 1000, 60'000);
    f.join->next(FOREVER, out);
    EXPECT_EQ(out.count, 0);
    f.push(1, b, 60'000, 100'000);
    f.join->next(FOREVER, out);
    EXPECT_GT(joined(out).size(), 100'000 - 1000 - MOST - 2);
}

/// @brief it should wait for a lead however many samples of an input share a stamp.
TEST(Automatic, WaitsForALeadBesideALongStretchAtOneStamp) {
    constexpr auto TENTH = SECOND / 10;
    const auto lead = numbered(1, 0, {TENTH, 2 * TENTH, 3 * TENTH});
    std::vector<std::int64_t> still(100'000, TENTH * 7 / 2);
    // The second sample waits, as the first input leads if it goes on.
    still[0] = TENTH / 2;
    still[1] = TENTH * 16 / 5;
    const auto other = numbered(2, 0, still);
    Fixture f(2);
    f.push(1, other, 0, 1);
    f.now = 3 * TENTH;
    f.push(0, lead, 0, 3);
    Output out;
    f.join->next(FOREVER, out);
    out.reset();
    f.now = TENTH * 7 / 2;
    for (size_t from = 1; from < still.size(); from += 1000) {
        f.push(1, other, from, std::min(still.size(), from + 1000));
        f.join->next(FOREVER, out);
    }
    EXPECT_EQ(out.count, 0U);
    const auto wake = f.join->wake();
    ASSERT_TRUE(wake.has_value());
    f.now = wake.value();
    f.join->next(FOREVER, out);
    const auto got = joined(out);
    ASSERT_EQ(got.size(), 2U);
    EXPECT_EQ(got[0].stamp, TENTH * 16 / 5);
    EXPECT_EQ(got[0].samples, (std::vector{2, 1}));
    EXPECT_EQ(got[1].stamp, TENTH * 7 / 2);
    EXPECT_EQ(got[1].samples, (std::vector{2, 99'999}));
}

/// @brief it should give the last text of a long stretch at one stamp, and the text
/// after it.
TEST(Automatic, GivesTheLastTextOfALongStretchAtOneStamp) {
    const Config cfg{
        .inputs = {{.data_type = x::telem::STRING_T}},
        .primary = AUTOMATIC,
        .now = [] { return 10 * SECOND; },
    };
    const auto j = ASSERT_NIL_P(Join::create(cfg));
    const auto push = [&j](
                          const std::uint64_t alignment,
                          const std::vector<std::string> &texts,
                          const std::int64_t second
                      ) {
        const std::vector stamps(texts.size(), x::telem::Timestamp(second * SECOND));
        x::telem::Series t(stamps);
        t.clock = 1;
        t.alignment = x::telem::Alignment(alignment);
        ASSERT_NIL(j->push(0, x::telem::Series(texts), t));
    };
    std::vector<std::string> still;
    still.reserve(30);
    for (size_t k = 0; k < 30; k++)
        still.emplace_back(k, 's');
    push(0, {"a"}, 1);
    push(1, still, 2);
    push(31, {"", "end"}, 2);
    push(33, {"next"}, 4);
    Output out;
    j->next(FOREVER, out);
    std::vector<std::byte> bytes;
    for (size_t r = 0; r < out.count; r++) {
        const auto &values = out.runs[r].values[0];
        bytes.insert(bytes.end(), values.begin(), values.end());
    }
    const auto text = x::telem::Series::from_bytes(
        x::telem::STRING_T,
        bytes.size(),
        std::span(reinterpret_cast<const std::uint8_t *>(bytes.data()), bytes.size())
    );
    EXPECT_EQ(text.strings(), (std::vector<std::string>{"a", "end", "next"}));
}

/// @brief it should give the newest value of an arrival-timed input, which makes no
/// output.
TEST(Automatic, GivesTheNewestValueOfAnArrivalTimedInput) {
    Fixture f(3, {false, true, false});
    const auto in = numbered(4, std::uint64_t{1} << 32, {SECOND, SECOND + 1});
    f.push(0, in, 0, 1);
    f.push(2, in, 0, 1);
    Output out;
    f.join->next(FOREVER, out);
    EXPECT_EQ(out.count, 0);
    EXPECT_EQ(out.missing, std::vector<size_t>{1});
    out.reset();
    f.push(1, numbered(0, 0, {0, 0}), 1, 2);
    f.join->next(FOREVER, out);
    EXPECT_EQ(out.count, 0);
    f.push(0, in, 1, 2);
    f.push(2, in, 1, 2);
    f.join->next(FOREVER, out);
    const auto got = joined(out);
    ASSERT_EQ(got.size(), 1);
    EXPECT_EQ(got[0].stamp, SECOND + 1);
    EXPECT_EQ(got[0].samples, (std::vector{1, 1, 1}));
}

/// @brief it should give no output to a stored sample that loads after a push.
TEST(Automatic, GivesNoOutputToASampleThatLoadsAfterAPush) {
    Fixture f(2);
    f.now = 10 * SECOND;
    const auto in = numbered(2, 0, {5 * SECOND, 7 * SECOND, 10 * SECOND});
    f.push(1, in, 2, 3);
    f.push(1, in, 0, 2, true);
    f.push(0, numbered(1, 0, {6 * SECOND, 11 * SECOND}), 0, 2);
    Output out;
    f.join->next(FOREVER, out);
    const auto got = joined(out);
    ASSERT_EQ(got.size(), 3);
    EXPECT_EQ(got[0].stamp, 6 * SECOND);
    EXPECT_EQ(got[0].samples, (std::vector{0, 0}));
    EXPECT_EQ(got[1].stamp, 10 * SECOND);
    EXPECT_EQ(got[1].samples, (std::vector{0, 2}));
    EXPECT_EQ(got[2].stamp, 11 * SECOND);
    EXPECT_EQ(got[2].samples, (std::vector{1, 2}));
}

/// @brief it should give one output for each stamp of two live inputs of one task.
TEST(Automatic, GivesOneOutputForEachStampOfOneTask) {
    constexpr int COUNT = 400;
    constexpr int FRAME = 40;
    std::vector<std::int64_t> stamps(COUNT);
    for (int k = 0; k < COUNT; k++)
        stamps[k] = (1 + k) * x::telem::MILLISECOND.nanoseconds();
    const auto in = numbered(1, 0, stamps);
    Fixture f(2);
    Output out;
    for (int from = 0; from < COUNT; from += FRAME) {
        f.now = stamps[from + FRAME - 1];
        f.push(0, in, from, from + FRAME);
        f.push(1, in, from, from + FRAME);
        f.join->next(FOREVER, out);
    }
    const auto got = joined(out);
    ASSERT_EQ(got.size(), COUNT);
    for (int k = 0; k < COUNT; k++) {
        EXPECT_EQ(got[k].stamp, stamps[k]);
        EXPECT_EQ(got[k].samples, (std::vector{k, k}));
    }
}

/// @brief it should take the median of the last 16 intervals of an input, whatever
/// their order, as a sort of them gives it.
TEST(Automatic, TakesTheMedianOfTheLastRandomIntervals) {
    constexpr std::int64_t MS = x::telem::MILLISECOND.nanoseconds();
    // NOLINTNEXTLINE(bugprone-random-generator-seed): the rounds must repeat.
    std::mt19937_64 random(16);
    for (int round = 0; round < 20; round++) {
        SCOPED_TRACE("round " + std::to_string(round));
        // The first input leads while its median is at most 140 ms, 1.4 times that of
        // the second, and its intervals are on both sides of that.
        std::vector<std::int64_t> uneven, even;
        for (auto t = SECOND; uneven.size() < 300;
             t += 100 * MS + static_cast<std::int64_t>(random() % (80 * MS)))
            uneven.push_back(t);
        for (std::int64_t k = 0; k < 420; k++)
            even.push_back(SECOND + 1 + k * 100 * MS);
        const std::vector inputs{numbered(1, 0, uneven), numbered(2, 0, even)};
        auto stamps = uneven;
        stamps.insert(stamps.end(), even.begin(), even.end());
        std::ranges::sort(stamps);
        const auto last = std::min(uneven.back(), even.back());
        // Past its last sample at or before last, an input has stopped.
        const auto end = std::min(
            *std::prev(std::ranges::upper_bound(uneven, last)),
            *std::prev(std::ranges::upper_bound(even, last))
        );

        Fixture f(2);
        f.now = SECOND;
        Output out;
        std::vector<size_t> next(2, 0);
        std::vector<std::int64_t> want;
        int first_leads = 0;
        for (const auto t: stamps) {
            if (t > last) break;
            f.wake_until(t, out);
            f.now = t;
            for (size_t i = 0; i < 2; i++)
                if (next[i] < inputs[i].stamps.size() &&
                    inputs[i].stamps[next[i]] == t) {
                    f.push(i, inputs[i], next[i], next[i] + 1);
                    next[i]++;
                }
            f.join->next(FOREVER, out);

            // From 2 intervals of each input on, the rule gives one lead.
            if (next[0] < 3 || next[1] < 3) continue;
            std::vector<std::int64_t> gaps;
            for (auto k = next[0] - 1; k > 0 && gaps.size() < 16; k--)
                gaps.push_back(uneven[k] - uneven[k - 1]);
            std::ranges::sort(gaps);
            const auto low = gaps[(gaps.size() - 1) / 2];
            const auto median = low + (gaps[gaps.size() / 2] - low) / 2;
            const bool leads = 5 * median <= 700 * MS;
            first_leads += leads;
            if (t == (leads ? uneven[next[0] - 1] : even[next[1] - 1]))
                want.push_back(t);
        }
        f.wake_until(FOREVER, out);
        ASSERT_GT(first_leads, 0);
        ASSERT_FALSE(want.empty());
        std::vector<std::int64_t> got;
        for (const auto &o: joined(out))
            if (o.stamp >= want.front() && o.stamp < end) got.push_back(o.stamp);
        while (want.back() >= end)
            want.pop_back();
        EXPECT_EQ(got, want);
    }
}

/// @brief it should put the parts that load after a push in their order before it.
TEST(Automatic, PutsPartsThatLoadAfterAPushInOrder) {
    constexpr auto HALF = SECOND / 2;
    Fixture f(2);
    f.now = 10 * SECOND;
    const auto in = numbered(2, 0, {2 * HALF, 3 * HALF, 4 * HALF, 5 * HALF, 6 * HALF});
    f.push(1, in, 4, 5);
    f.push(1, in, 0, 2, true);
    f.push(1, in, 2, 4, true);
    f.push(0, numbered(1, 0, {11 * HALF / 2}), 0, 1);
    Output out;
    f.join->next(FOREVER, out);
    // The intervals of one part are too few for input 1 to lead at 2.75 s.
    const auto got = joined(out);
    ASSERT_EQ(got.size(), 1);
    EXPECT_EQ(got[0].stamp, 6 * HALF);
    EXPECT_EQ(got[0].samples, (std::vector{0, 4}));
}

/// @brief it should count the last sample at a stamp that two loads repeat.
TEST(Automatic, CountsTheLastSampleAtAStampThatTwoLoadsRepeat) {
    Fixture f(2);
    f.now = 10 * SECOND;
    const auto in = numbered(2, 0, {5 * SECOND, 5 * SECOND, 5 * SECOND, 8 * SECOND});
    f.push(1, in, 0, 2, true);
    f.push(1, in, 2, 3, true);
    f.push(0, numbered(1, 0, {11 * SECOND / 2}), 0, 1);
    f.push(1, in, 3, 4);
    Output out;
    f.join->next(FOREVER, out);
    const auto got = joined(out);
    ASSERT_EQ(got.size(), 2);
    EXPECT_EQ(got[0].samples, (std::vector{0, 2}));
    EXPECT_EQ(got[1].samples, (std::vector{0, 3}));
}

/// @brief the stamp and the samples of each output.
using Stamped = std::vector<std::pair<std::int64_t, std::vector<int>>>;

/// @brief returns the stamp and the samples of each output.
Stamped stamped(const Output &out) {
    Stamped all;
    for (auto &o: joined(out))
        all.emplace_back(o.stamp, std::move(o.samples));
    return all;
}

/// @brief joins samples at 6, 8, and 12 s with an input that loads the first loaded of
/// stored, then pushes all but its first. passed is true when the join passes 8 s
/// before those pushes.
Stamped repeat_after_load(
    const std::vector<std::int64_t> &stored,
    const size_t loaded,
    const bool passed
) {
    Fixture f(2);
    f.now = 10 * SECOND;
    const auto first = numbered(1, 0, {6 * SECOND, 8 * SECOND, 12 * SECOND});
    const auto second = numbered(2, 0, stored);
    Output out;
    f.push(0, first, 0, 1);
    f.push(1, second, 0, loaded, true);
    f.join->next(FOREVER, out);
    if (passed) {
        f.push(0, first, 1, 2);
        f.join->next(FOREVER, out);
    }
    f.push(1, second, 1, 2);
    f.push(1, second, 2, 4);
    f.join->next(FOREVER, out);
    f.push(0, first, 2, 3);
    f.join->next(FOREVER, out);
    return stamped(out);
}

/// @brief it should give an output to each sample that a push repeats after its load,
/// when the join did not pass it.
TEST(Automatic, GivesAnOutputToEachSampleThatAPushRepeatsAfterItsLoad) {
    EXPECT_EQ(
        repeat_after_load({5 * SECOND, 7 * SECOND, 9 * SECOND, 11 * SECOND}, 3, false),
        (Stamped{
            {6 * SECOND, {0, 0}},
            {7 * SECOND, {0, 1}},
            {9 * SECOND, {0, 2}},
            {11 * SECOND, {0, 3}},
            {12 * SECOND, {2, 3}},
        })
    );
}

/// @brief it should give no output to a repeated sample that an output already held.
TEST(Automatic, GivesNoOutputToARepeatedSampleThatAnOutputHeld) {
    EXPECT_EQ(
        repeat_after_load({5 * SECOND, 7 * SECOND, 9 * SECOND, 11 * SECOND}, 3, true),
        (Stamped{
            {6 * SECOND, {0, 0}},
            {8 * SECOND, {1, 1}},
            {9 * SECOND, {1, 2}},
            {11 * SECOND, {1, 3}},
            {12 * SECOND, {2, 3}},
        })
    );
}

/// @brief it should give one output to two samples at one stamp that pushes repeat
/// after their load.
TEST(Automatic, GivesOneOutputToTwoRepeatedSamplesAtOneStamp) {
    EXPECT_EQ(
        repeat_after_load({5 * SECOND, 7 * SECOND, 7 * SECOND, 11 * SECOND}, 3, false),
        (Stamped{
            {6 * SECOND, {0, 0}},
            {7 * SECOND, {0, 2}},
            {11 * SECOND, {0, 3}},
            {12 * SECOND, {2, 3}},
        })
    );
}

/// @brief it should give one output to a late sample that the load did not have.
TEST(Automatic, GivesOneOutputToALateSampleThatTheLoadDidNotHave) {
    EXPECT_EQ(
        repeat_after_load(
            {5 * SECOND, 7 * SECOND, 15 * SECOND / 2, 11 * SECOND},
            2,
            true
        ),
        (Stamped{
            {6 * SECOND, {0, 0}},
            {8 * SECOND, {1, 1}},
            {8 * SECOND + 1, {1, 2}},
            {11 * SECOND, {1, 3}},
            {12 * SECOND, {2, 3}},
        })
    );
}

/// @brief it should take the pushed text samples in place of the loaded ones.
TEST(Automatic, TakesPushedTextInPlaceOfLoadedText) {
    const Config cfg{
        .inputs =
            {
                {.data_type = x::telem::FLOAT64_T},
                {.data_type = x::telem::STRING_T},
            },
        .primary = AUTOMATIC,
        .now = [] { return 10 * SECOND; },
    };
    const auto j = ASSERT_NIL_P(Join::create(cfg));
    const auto time = [](const std::uint32_t clock,
                         const std::uint64_t alignment,
                         const std::vector<x::telem::Timestamp> &stamps) {
        x::telem::Series t(stamps);
        t.clock = clock;
        t.alignment = x::telem::Alignment(alignment);
        return t;
    };
    const auto at = [](const std::int64_t s) {
        return x::telem::Timestamp(s * SECOND);
    };
    ASSERT_NIL(
        j->push(0, x::telem::Series(std::vector<double>{1}), time(1, 0, {at(6)}))
    );
    ASSERT_NIL(j->load(
        1,
        x::telem::Series(std::vector<std::string>{"a", "", "ccc"}),
        time(2, 0, {at(5), at(7), at(9)})
    ));
    Output out;
    j->next(FOREVER, out);
    ASSERT_NIL(j->push(
        1,
        x::telem::Series(std::vector<std::string>{"bb"}),
        time(2, 1, {at(7)})
    ));
    ASSERT_NIL(j->push(
        1,
        x::telem::Series(std::vector<std::string>{"ccc", "d"}),
        time(2, 2, {at(9), at(11)})
    ));
    j->next(FOREVER, out);
    std::vector<std::int64_t> stamps;
    std::vector<std::byte> bytes;
    for (size_t r = 0; r < out.count; r++) {
        const auto &run = out.runs[r];
        stamps.insert(stamps.end(), run.stamps.begin(), run.stamps.end());
        bytes.insert(bytes.end(), run.values[1].begin(), run.values[1].end());
    }
    EXPECT_EQ(stamps, (std::vector{6 * SECOND, 7 * SECOND, 9 * SECOND, 11 * SECOND}));
    const auto text = x::telem::Series::from_bytes(
        x::telem::STRING_T,
        bytes.size(),
        std::span(reinterpret_cast<const std::uint8_t *>(bytes.data()), bytes.size())
    );
    EXPECT_EQ(text.strings(), (std::vector<std::string>{"a", "bb", "ccc", "d"}));
}

/// @brief two inputs of one local task: they load samples on the stored clock, and push
/// from the third on again on the clock of the task.
struct LocalFixture : Fixture {
    Samples stored = numbered(
        2,
        0,
        {5 * SECOND, 6 * SECOND, 7 * SECOND, 8 * SECOND, 9 * SECOND}
    );
    Samples live = numbered(9, 0, stored.stamps);

    LocalFixture(): Fixture(2) {
        this->now = 10 * SECOND;
        for (const auto i: {size_t{0}, size_t{1}})
            this->push(i, this->stored, 0, 4, true);
    }
};

/// @brief it should pair two inputs that change from the stored clock to the clock of
/// their task in one pass.
TEST(Automatic, PairsTwoInputsThatChangeTheirClockTogether) {
    LocalFixture f;
    Output out;
    f.push(0, f.live, 2, 5);
    f.push(1, f.live, 2, 5);
    f.join->next(FOREVER, out);
    EXPECT_EQ(
        stamped(out),
        (Stamped{
            {7 * SECOND, {2, 2}},
            {8 * SECOND, {3, 3}},
            {9 * SECOND, {4, 4}},
        })
    );
}

/// @brief it should use the loaded samples of an input that did not push yet, and give
/// each stamp once.
TEST(Automatic, PairsAPushedInputWithOneThatOnlyLoaded) {
    LocalFixture f;
    Output out;
    f.push(0, f.live, 2, 5);
    f.join->next(FOREVER, out);
    f.push(1, f.live, 2, 5);
    f.join->next(FOREVER, out);
    EXPECT_EQ(
        stamped(out),
        (Stamped{
            {7 * SECOND, {2, 2}},
            {8 * SECOND, {3, 3}},
            {9 * SECOND, {4, 3}},
            {9 * SECOND + 1, {4, 4}},
        })
    );
}

/// @brief it should wait for a loaded sample between two stamps of an input on its
/// clock, as the first push of its input can still bring it.
TEST(Automatic, WaitsForALoadedSampleBetweenTwoStampsOfAnInputOnItsClock) {
    constexpr std::int64_t TENTH = SECOND / 10;
    const auto first = numbered(1, 100, {181 * TENTH, 183 * TENTH, 185 * TENTH});
    const auto stored = numbered(
        1,
        97,
        {178 * TENTH, 179 * TENTH, 180 * TENTH, 182 * TENTH, 184 * TENTH}
    );
    const auto sent = numbered(1, 100, {182 * TENTH, 184 * TENTH});
    Fixture f(2);
    f.push(0, first, 0, 3);
    f.push(1, stored, 0, 5, true);
    Output out;
    f.join->next(FOREVER, out);
    EXPECT_EQ(stamped(out), (Stamped{{181 * TENTH, {0, 2}}}));
    EXPECT_EQ(f.join->wake(), std::optional(STOP + 1));
    f.push(1, sent, 0, 2);
    f.join->next(FOREVER, out);
    EXPECT_EQ(
        stamped(out),
        (Stamped{
            {181 * TENTH, {0, 2}},
            {182 * TENTH, {0, 0}},
            {183 * TENTH, {1, 0}},
            {184 * TENTH, {1, 1}},
            {185 * TENTH, {2, 1}},
        })
    );
}

/// @brief it should refuse a join with no primary that has no clock, or only
/// arrival-timed inputs.
TEST(Automatic, RefusesAConfigThatIsNotComplete) {
    Config cfg{
        .inputs = {{.data_type = x::telem::FLOAT64_T}},
        .primary = AUTOMATIC,
        .now = nullptr,
    };
    ASSERT_OCCURRED_AS_P(Join::create(cfg), x::errors::VALIDATION);
    cfg.now = [] { return std::int64_t{0}; };
    cfg.inputs[0].arrival_timed = true;
    ASSERT_OCCURRED_AS_P(Join::create(cfg), x::errors::VALIDATION);
}
}
