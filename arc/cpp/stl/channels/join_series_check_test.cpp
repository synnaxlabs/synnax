// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <memory>
#include <random>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/runtime/testutil/stamps.h"
#include "arc/cpp/stl/channels/channels.h"

namespace arc::stl::channels {
namespace {
constexpr std::uint32_t DATA = 10, CLOCK = 11;

/// @brief says where the time of a part travels.
enum class Place : std::uint8_t { Beside, Channel, Earlier };

/// @brief a series of DATA whose value at each sample equals its timestamp.
struct Part {
    std::uint64_t alignment = 0;
    std::vector<std::int64_t> stamps;
    Place place = Place::Beside;
    bool wide = false;
};

using Sample = std::pair<std::int64_t, std::int64_t>;

::x::telem::Series time_of(const Part &p) {
    ::x::telem::Series time(p.stamps);
    time.alignment = ::x::telem::Alignment(p.alignment);
    time.clock = CLOCK;
    return time;
}

::x::telem::Series data_of(const Part &p) {
    auto data = p.wide ? ::x::telem::Series(
                             std::vector<double>(p.stamps.begin(), p.stamps.end())
                         )
                       : ::x::telem::Series(
                             std::vector<float>(p.stamps.begin(), p.stamps.end())
                         );
    data.alignment = ::x::telem::Alignment(p.alignment);
    data.clock = CLOCK;
    return data;
}

/// @brief returns each value and stamp that an on node over channel key gives for
/// frames. With a join, it must give all samples of a frame in the first cycle after
/// the frame. Without one, it gives each series in a cycle of its own.
std::vector<Sample> fired(
    const std::vector<std::vector<Part>> &frames,
    const bool join,
    const bool named,
    const std::uint32_t key = DATA
) {
    types::Param output, channel;
    output.name = ir::default_output_param;
    output.type.kind = key == DATA ? types::Kind::F32 : types::Kind::I64;
    channel.name = "channel";
    channel.type.kind = types::Kind::U32;
    channel.value = key;
    ir::Node n;
    n.key = "source";
    n.type = "on";
    n.outputs.push_back(output);
    n.inputs.push_back(channel);
    ir::IR ir;
    ir.nodes.push_back(n);
    runtime::state::Config cfg{
        .ir = ir,
        .channels = {{DATA, ::x::telem::FLOAT32_T, named ? CLOCK : 0}},
    };
    if (named) cfg.channels.push_back({CLOCK, ::x::telem::TIMESTAMP_T, CLOCK});
    auto s = ASSERT_NIL_P(
        runtime::state::State::open(cfg, runtime::errors::noop_handler)
    );
    Module module(nullptr, nullptr);
    auto node = ASSERT_NIL_P(module.create(
        runtime::node::Config(ir, ir.nodes[0], ASSERT_NIL_P(s->node("source")))
    ));
    auto view = ASSERT_NIL_P(s->node("source"));
    std::vector<Sample> samples;
    for (const auto &parts: frames) {
        ::x::telem::Frame frame(2 * parts.size());
        for (const auto &p: parts)
            if (p.place == Place::Earlier) {
                ::x::telem::Frame early(1);
                early.emplace(CLOCK, time_of(p));
                s->ingest(early);
            }
        for (const auto &p: parts) {
            frame.emplace(DATA, data_of(p));
            if (p.place == Place::Beside)
                frame.emplace_time(::x::telem::NO_GROUP, time_of(p));
            if (p.place == Place::Channel) frame.emplace(CLOCK, time_of(p));
        }
        s->ingest(frame);
        if (join) s->join_series();
        int cycles = 0;
        for (bool changed = true; changed; cycles++) {
            changed = false;
            runtime::node::Context ctx{
                .cycle = {.elapsed = ::x::telem::SECOND},
                .mark_changed = [&changed](size_t) { changed = true; },
                .report_error = [](const x::errors::Error &) {},
                .reserve_stamps = runtime::testutil::reserve_stamps(),
            };
            EXPECT_NIL(node->next(ctx));
            if (!changed) break;
            EXPECT_FALSE(join && cycles > 0) << "a second cycle gives samples";
            const auto stamps = view.output_time(0)->values<std::int64_t>();
            EXPECT_EQ(view.output(0)->size(), stamps.size());
            for (size_t i = 0; i < stamps.size(); i++) {
                const auto at = static_cast<int>(i);
                const auto value = key == DATA ? static_cast<std::int64_t>(
                                                     view.output(0)->at<float>(at)
                                                 )
                                               : view.output(0)->at<std::int64_t>(at);
                samples.emplace_back(value, stamps[i]);
            }
        }
        ::x::telem::Frame out;
        s->flush_into(out, ::x::telem::Timestamp(1000LL * 1000 * 1000 * 1000));
    }
    return samples;
}
}

/// @brief it should give each value with its own time, and each sample once, for any
/// mix of data types and of places of the time.
TEST(JoinSeriesCheck, KeepsEachValueWithItsTimeForAnyMixOfSeries) {
    // NOLINTNEXTLINE(bugprone-random-generator-seed): the trials must repeat.
    std::mt19937 rng(20261223);
    const auto pick = [&rng](const int n) {
        return std::uniform_int_distribution(0, n - 1)(rng);
    };
    size_t joined_more = 0;
    for (int trial = 0; trial < 3000; trial++) {
        const bool named = pick(2) == 0;
        // A trial has one place and one data type in every second case.
        const bool even = pick(2) == 0;
        const auto place = static_cast<Place>(pick(3));
        std::vector<std::vector<Part>> frames(3);
        std::uint64_t alignment = 0;
        std::int64_t stamp = 1;
        std::vector<Sample> want;
        for (auto &parts: frames)
            for (int i = pick(4); i >= 0; i--) {
                Part p{
                    .alignment = alignment,
                    .place = even ? place : static_cast<Place>(pick(3)),
                    .wide = !even && pick(4) == 0,
                };
                for (int j = pick(3); j >= 0; j--) {
                    p.stamps.push_back(stamp);
                    want.emplace_back(stamp, stamp);
                    stamp += 1 + pick(3);
                }
                alignment += p.stamps.size() + pick(3);
                parts.push_back(p);
            }
        SCOPED_TRACE(testing::Message() << "trial " << trial << " named " << named);
        ASSERT_EQ(fired(frames, false, named), want) << "without a join";
        ASSERT_EQ(fired(frames, true, named), want) << "with a join";
        if (named) {
            ASSERT_EQ(
                fired(frames, true, named, CLOCK),
                fired(frames, false, named, CLOCK)
            ) << "on the index";
        }
        if (frames[0].size() > 1 && even && place == Place::Beside) joined_more++;
    }
    EXPECT_GT(joined_more, 100);
}

/// @brief it should give the samples that it gives without a join, when one index has
/// the sessions of several writers and a writer repeats series that came before.
TEST(JoinSeriesCheck, GivesTheSameSamplesForSessionsAndRepeats) {
    // NOLINTNEXTLINE(bugprone-random-generator-seed): the trials must repeat.
    std::mt19937 rng(20261224);
    const auto pick = [&rng](const int n) {
        return std::uniform_int_distribution(0, n - 1)(rng);
    };
    int wrong = 0;
    for (int trial = 0; trial < 5000 && wrong < 5; trial++) {
        const bool named = pick(2) == 0;
        const bool repeats = pick(2) == 0;
        const auto place = static_cast<Place>(pick(2));
        const int sessions = 1 + pick(3);
        std::vector<std::uint64_t> next;
        next.reserve(sessions);
        for (int i = 0; i < sessions; i++)
            next.push_back(::x::telem::Alignment(5 + i, 0).uint64());
        std::vector<Part> sent;
        std::vector<std::vector<Part>> frames(4);
        std::int64_t stamp = 1;
        for (auto &parts: frames)
            for (int i = pick(4); i >= 0; i--) {
                if (repeats && !sent.empty() && pick(4) == 0) {
                    parts.push_back(sent[pick(static_cast<int>(sent.size()))]);
                    continue;
                }
                auto &at = next[pick(sessions)];
                Part p{.alignment = at, .place = place};
                for (int j = pick(3); j >= 0; j--)
                    p.stamps.push_back(stamp++);
                at += p.stamps.size() + pick(3);
                sent.push_back(p);
                parts.push_back(p);
            }
        const auto text = [&frames] {
            std::string out;
            for (const auto &parts: frames) {
                out += "frame";
                for (const auto &p: parts) {
                    const auto a = ::x::telem::Alignment(p.alignment);
                    out += " " + std::to_string(a.domain_index()) + ":" +
                           std::to_string(a.uint64() & 0xffffffff) + "[" +
                           std::to_string(p.stamps.front()) + ".." +
                           std::to_string(p.stamps.back()) + "]";
                }
                out += '\n';
            }
            return out;
        };
        for (const auto key: {DATA, CLOCK}) {
            if (key == CLOCK && !named) continue;
            const auto apart = fired(frames, false, named, key);
            const auto joined = fired(frames, true, named, key);
            if (apart == joined) continue;
            wrong++;
            ADD_FAILURE() << "trial " << trial << (named ? ", named" : "")
                          << (place == Place::Beside ? ", beside" : ", as a channel")
                          << (key == DATA ? ", data" : ", index") << "\n"
                          << text() << "apart  " << testing::PrintToString(apart)
                          << "\njoined " << testing::PrintToString(joined);
        }
    }
}

/// @brief it should give a new sample that comes in one frame with a repeat.
TEST(JoinSeriesCheck, KeepsANewSampleThatComesWithARepeat) {
    const std::vector<std::vector<Part>> frames{
        {{.alignment = 4, .stamps = {1}}},
        {{.alignment = 4, .stamps = {1}}, {.alignment = 6, .stamps = {2}}},
    };
    const std::vector<Sample> want{{1, 1}, {2, 2}};
    EXPECT_EQ(fired(frames, false, false), want) << "without a join";
    EXPECT_EQ(fired(frames, true, false), want) << "with a join";
}

/// @brief it should not give a sample again that a later frame repeats.
TEST(JoinSeriesCheck, GivesASampleThatALaterFrameRepeatsOnce) {
    const std::vector<std::vector<Part>> frames{
        {{.alignment = 0, .stamps = {1}}, {.alignment = 2, .stamps = {2}}},
        {{.alignment = 2, .stamps = {2}}, {.alignment = 4, .stamps = {3}}},
    };
    const std::vector<Sample> want{{1, 1}, {2, 2}, {3, 3}};
    EXPECT_EQ(fired(frames, false, false), want) << "without a join";
    EXPECT_EQ(fired(frames, true, false), want) << "with a join";
}

/// @brief it should give an Arc that reads a channel and its index by name each value
/// in the step of its own time, as without a join.
TEST(JoinSeriesCheck, GivesAValueAndItsNamedIndexInOneStep) {
    using Step = std::pair<std::vector<std::int64_t>, std::vector<std::int64_t>>;
    /// @brief says which copies of the time the frame holds.
    enum class Copies : std::uint8_t { Channel, Both, Beside };
    const auto steps = [](const Copies copies, const bool join) {
        ir::IR ir;
        for (const auto &[name, key, kind]:
             {std::tuple{"temp", DATA, types::Kind::F32},
              std::tuple{"temp_time", CLOCK, types::Kind::I64}}) {
            types::Param output, channel;
            output.name = ir::default_output_param;
            output.type.kind = kind;
            channel.name = "channel";
            channel.type.kind = types::Kind::U32;
            channel.value = key;
            ir::Node n;
            n.key = name;
            n.type = "on";
            n.outputs.push_back(output);
            n.inputs.push_back(channel);
            ir.nodes.push_back(n);
        }
        const runtime::state::Config cfg{
            .ir = ir,
            .channels = {
                {DATA, ::x::telem::FLOAT32_T, CLOCK},
                {CLOCK, ::x::telem::TIMESTAMP_T, CLOCK},
            },
        };
        auto s = ASSERT_NIL_P(
            runtime::state::State::open(cfg, runtime::errors::noop_handler)
        );
        Module module(nullptr, nullptr);
        std::vector<std::unique_ptr<runtime::node::Node>> nodes;
        for (const auto &n: ir.nodes)
            nodes.push_back(ASSERT_NIL_P(module.create(
                runtime::node::Config(ir, n, ASSERT_NIL_P(s->node(n.key)))
            )));
        auto temp = ASSERT_NIL_P(s->node("temp"));
        auto temp_time = ASSERT_NIL_P(s->node("temp_time"));
        std::vector<Step> out;
        for (const std::int64_t first: {1, 4}) {
            ::x::telem::Frame frame(6);
            for (auto i = first; i < first + 3; i++) {
                const Part p{
                    .alignment = static_cast<std::uint64_t>(2 * i),
                    .stamps = {i},
                };
                frame.emplace(DATA, data_of(p));
                if (copies != Copies::Beside) frame.emplace(CLOCK, time_of(p));
                if (copies != Copies::Channel)
                    frame.emplace_time(::x::telem::NO_GROUP, time_of(p));
            }
            s->ingest(frame);
            if (join) s->join_series();
            while (true) {
                bool changed[2] = {false, false};
                for (int i = 0; i < 2; i++) {
                    runtime::node::Context ctx{
                        .cycle = {.elapsed = ::x::telem::SECOND},
                        .mark_changed = [&changed, i](size_t) { changed[i] = true; },
                        .report_error = [](const x::errors::Error &) {},
                        .reserve_stamps = runtime::testutil::reserve_stamps(),
                    };
                    EXPECT_NIL(nodes[i]->next(ctx));
                }
                if (!changed[0] && !changed[1]) break;
                Step step;
                if (changed[0])
                    for (const auto v: temp.output(0)->values<float>())
                        step.first.push_back(static_cast<std::int64_t>(v));
                if (changed[1])
                    step.second = temp_time.output(0)->values<std::int64_t>();
                out.push_back(step);
            }
            ::x::telem::Frame flushed;
            s->flush_into(flushed, ::x::telem::Timestamp(1000LL * 1000 * 1000 * 1000));
        }
        return out;
    };
    const std::vector<Step>
        apart{{{1}, {1}}, {{2}, {2}}, {{3}, {3}}, {{4}, {4}}, {{5}, {5}}, {{6}, {6}}};
    for (const auto copies: {Copies::Channel, Copies::Both}) {
        SCOPED_TRACE(copies == Copies::Channel ? "as a channel" : "both");
        EXPECT_EQ(steps(copies, false), apart) << "without a join";
        for (const auto &[values, stamps]: steps(copies, true))
            EXPECT_EQ(values, stamps) << "with a join";
    }
    // A frame that does not bring the index gives its values alone.
    const std::vector<Step> alone{{{1, 2, 3}, {}}, {{4, 5, 6}, {}}};
    EXPECT_EQ(steps(Copies::Beside, true), alone);
}
}
