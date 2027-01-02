// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <random>
#include <string>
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

/// @brief a series of DATA on clock whose value at each sample equals its timestamp.
struct Part {
    std::uint64_t alignment = 0;
    std::vector<std::int64_t> stamps;
    std::uint32_t clock = CLOCK;
    bool wide = false;
};

using Sample = std::pair<std::int64_t, std::int64_t>;

::x::telem::Series time_of(const Part &p) {
    ::x::telem::Series time(p.stamps);
    time.alignment = ::x::telem::Alignment(p.alignment);
    time.clock = p.clock;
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
    data.clock = p.clock;
    return data;
}

/// @brief returns each value and stamp that an on node over DATA gives for frames,
/// which hold the time beside the channels. With a join, it must give all samples of a
/// frame in the first cycle after the frame. Without one, it gives each series in a
/// cycle of its own.
std::vector<Sample>
fired(const std::vector<std::vector<Part>> &frames, const bool join) {
    types::Param output, channel;
    output.name = ir::default_output_param;
    output.type.kind = types::Kind::F32;
    channel.name = "channel";
    channel.type.kind = types::Kind::U32;
    channel.value = DATA;
    ir::Node n;
    n.key = "source";
    n.type = "on";
    n.outputs.push_back(output);
    n.inputs.push_back(channel);
    ir::IR ir;
    ir.nodes.push_back(n);
    auto s = ASSERT_NIL_P(runtime::state::State::open(ir));
    const auto channels = std::make_shared<State>(
        std::vector<Digest>{{DATA, ::x::telem::FLOAT32_T}},
        std::vector<Group>{}
    );
    Module module(channels, nullptr, nullptr);
    auto node = ASSERT_NIL_P(module.create(
        runtime::node::Config(ir, ir.nodes[0], ASSERT_NIL_P(s->node("source")))
    ));
    auto view = ASSERT_NIL_P(s->node("source"));
    std::vector<Sample> samples;
    for (const auto &parts: frames) {
        ::x::telem::Frame frame(2 * parts.size());
        for (const auto &p: parts) {
            frame.emplace(DATA, data_of(p));
            frame.emplace_time(::x::telem::NO_GROUP, time_of(p));
        }
        channels->ingest(frame);
        if (join) channels->join_series();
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
                const auto value = static_cast<std::int64_t>(
                    view.output(0)->at<float>(at)
                );
                samples.emplace_back(value, stamps[i]);
            }
        }
        ::x::telem::Frame out;
        channels->flush_into(out, ::x::telem::Timestamp(1000LL * 1000 * 1000 * 1000));
    }
    return samples;
}
}

/// @brief it should give each value with its own time, and each sample once, for any
/// mix of data types and of clocks.
TEST(JoinSeriesCheck, KeepsEachValueWithItsTimeForAnyMixOfSeries) {
    // NOLINTNEXTLINE(bugprone-random-generator-seed): the trials must repeat.
    std::mt19937 rng(20261223);
    const auto pick = [&rng](const int n) {
        return std::uniform_int_distribution(0, n - 1)(rng);
    };
    size_t joined_more = 0;
    for (int trial = 0; trial < 3000; trial++) {
        // A trial has one clock and one data type in every second case.
        const bool even = pick(2) == 0;
        std::vector<std::vector<Part>> frames(3);
        // Alignments on two clocks do not compare, so each clock counts its own.
        std::vector<std::uint64_t> next(3);
        std::int64_t stamp = 1;
        std::vector<Sample> want;
        for (auto &parts: frames)
            for (int i = pick(4); i >= 0; i--) {
                const int clock = even ? 0 : pick(3);
                Part p{
                    .alignment = next[clock],
                    .clock = CLOCK + static_cast<std::uint32_t>(clock),
                    .wide = !even && pick(4) == 0,
                };
                for (int j = pick(3); j >= 0; j--) {
                    p.stamps.push_back(stamp);
                    want.emplace_back(stamp, stamp);
                    stamp += 1 + pick(3);
                }
                next[clock] += p.stamps.size() + pick(3);
                parts.push_back(p);
            }
        SCOPED_TRACE(testing::Message() << "trial " << trial);
        ASSERT_EQ(fired(frames, false), want) << "without a join";
        ASSERT_EQ(fired(frames, true), want) << "with a join";
        if (frames[0].size() > 1 && even) joined_more++;
    }
    EXPECT_GT(joined_more, 100);
}

/// @brief it should give the samples that it gives without a join, when a channel has
/// the sessions of several writers, on one clock or each on its own, and a writer
/// repeats series that came before.
TEST(JoinSeriesCheck, GivesTheSameSamplesForSessionsAndRepeats) {
    // NOLINTNEXTLINE(bugprone-random-generator-seed): the trials must repeat.
    std::mt19937 rng(20261224);
    const auto pick = [&rng](const int n) {
        return std::uniform_int_distribution(0, n - 1)(rng);
    };
    int wrong = 0;
    for (int trial = 0; trial < 5000 && wrong < 5; trial++) {
        const bool own_clocks = pick(2) == 0;
        const bool repeats = pick(2) == 0;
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
                const int session = pick(sessions);
                auto &at = next[session];
                Part p{
                    .alignment = at,
                    .clock = CLOCK +
                             static_cast<std::uint32_t>(own_clocks ? session : 0),
                };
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
        const auto apart = fired(frames, false);
        const auto joined = fired(frames, true);
        if (apart == joined) continue;
        wrong++;
        ADD_FAILURE() << "trial " << trial << (own_clocks ? ", own clocks" : "") << "\n"
                      << text() << "apart  " << testing::PrintToString(apart)
                      << "\njoined " << testing::PrintToString(joined);
    }
}

/// @brief it should give a new sample that comes in one frame with a repeat.
TEST(JoinSeriesCheck, KeepsANewSampleThatComesWithARepeat) {
    const std::vector<std::vector<Part>> frames{
        {{.alignment = 4, .stamps = {1}}},
        {{.alignment = 4, .stamps = {1}}, {.alignment = 6, .stamps = {2}}},
    };
    const std::vector<Sample> want{{1, 1}, {2, 2}};
    EXPECT_EQ(fired(frames, false), want) << "without a join";
    EXPECT_EQ(fired(frames, true), want) << "with a join";
}

/// @brief it should not give a sample again that a later frame repeats.
TEST(JoinSeriesCheck, GivesASampleThatALaterFrameRepeatsOnce) {
    const std::vector<std::vector<Part>> frames{
        {{.alignment = 0, .stamps = {1}}, {.alignment = 2, .stamps = {2}}},
        {{.alignment = 2, .stamps = {2}}, {.alignment = 4, .stamps = {3}}},
    };
    const std::vector<Sample> want{{1, 1}, {2, 2}, {3, 3}};
    EXPECT_EQ(fired(frames, false), want) << "without a join";
    EXPECT_EQ(fired(frames, true), want) << "with a join";
}
}
