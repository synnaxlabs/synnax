// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/framer/framer.h"
#include "x/cpp/telem/telem.h"

#include "driver/arc/late.h"
#include "driver/common/common.h"

namespace driver::arc {
namespace {
constexpr auto LEFT_OUT = synnax::framer::LateOutcome::LeftOut;
constexpr auto OLD = synnax::framer::LateOutcome::Old;
}

/// @brief it should name each channel that lost samples with its count since the
/// start, and the times of the last loss.
TEST(ArcLateSamples, NamesEachChannelWithItsCount) {
    std::vector<common::Warning> warnings;
    late::Counter counter(
        LEFT_OUT,
        true,
        {{1, "valve"}, {2, "pump"}},
        [&warnings](const auto &w) { warnings.push_back(w); }
    );
    counter.add(
        {.clock = 9,
         .keys = {2, 1},
         .samples = 2,
         .stamp = x::telem::Timestamp(x::telem::SECOND),
         .last = x::telem::Timestamp(2 * x::telem::SECOND)}
    );
    counter.add(
        {.clock = 9,
         .keys = {1},
         .samples = 1,
         .stamp = x::telem::Timestamp(3 * x::telem::SECOND),
         .last = x::telem::Timestamp(4 * x::telem::SECOND)}
    );
    ASSERT_EQ(warnings.size(), 2);
    EXPECT_EQ(warnings[1].message, "Core left out samples");
    EXPECT_EQ(
        warnings[1].description,
        "The Core left out samples of these channels since the start: valve (3), pump "
        "(2). A sample must have a later time than the one stored before it. The last "
        "one left out has the time 1970-01-01T00:00:03Z, and the stored one "
        "1970-01-01T00:00:04Z. The automation still runs."
    );
}

/// @brief it should count a write that holds only the time for the clock.
TEST(ArcLateSamples, CountsAWriteWithNoDataForTheClock) {
    common::Warning warning;
    late::Counter counter(
        LEFT_OUT,
        true,
        {{9, "valve_time"}},
        [&warning](const auto &w) { warning = w; }
    );
    counter.add({.clock = 9, .samples = 4});
    EXPECT_TRUE(warning.description.contains("valve_time (4)."));
}

/// @brief it should clear the warning on reset and count from zero after it.
TEST(ArcLateSamples, ResetClearsTheWarningAndTheCounts) {
    std::vector<common::Warning> warnings;
    late::Counter counter(LEFT_OUT, true, {{1, "valve"}}, [&warnings](const auto &w) {
        warnings.push_back(w);
    });
    counter.reset();
    EXPECT_TRUE(warnings.empty());
    counter.add({.clock = 9, .keys = {1}, .samples = 5});
    counter.reset();
    ASSERT_EQ(warnings.size(), 2);
    EXPECT_TRUE(warnings[1].empty());
    counter.add({.clock = 9, .keys = {1}, .samples = 1});
    ASSERT_EQ(warnings.size(), 3);
    EXPECT_TRUE(warnings[2].description.contains("valve (1)."));
}

/// @brief it should name each channel with old commands, the clock of the last one, and
/// how much older it was than the other command.
TEST(ArcLateSamples, NamesTheClockOfAnOldCommand) {
    common::Warning warning;
    late::Counter counter(
        OLD,
        true,
        {{1, "valve"}, {9, "valve_time"}},
        [&](const auto &w) { warning = w; }
    );
    // One write can hold an entry for each other command of a clock.
    counter.add({.clock = 9, .keys = {1}, .samples = 2, .outcome = OLD});
    counter.add(
        {.clock = 9,
         .keys = {1},
         .samples = 1,
         .stamp = x::telem::Timestamp(x::telem::SECOND),
         .last = x::telem::Timestamp(3 * x::telem::SECOND),
         .outcome = OLD}
    );
    EXPECT_EQ(warning.message, "Old commands stored, not sent on");
    EXPECT_EQ(
        warning.description,
        "The Core stored old commands to these channels since the start, but did not "
        "send them on: valve (3). Each one was more than 1 s older than a command from "
        "another source. The last one has the time 1970-01-01T00:00:01Z on the clock "
        "`valve_time`, 2s before the other command (1970-01-01T00:00:03Z). If it was "
        "not old, that clock is behind: check the clocks of the Driver and its devices. "
        "Hardware on the same Driver as the automation can have acted on them already. "
        "The automation still runs."
    );
}

/// @brief it should count no samples with an outcome that only a newer Core knows.
TEST(ArcLateSamples, CountsNoUnknownOutcome) {
    std::vector<common::Warning> warnings;
    const auto keep = [&warnings](const auto &w) { warnings.push_back(w); };
    late::Counter left_out(LEFT_OUT, true, {{1, "valve"}}, keep);
    late::Counter old(OLD, true, {{1, "valve"}}, keep);
    const auto newer = static_cast<synnax::framer::LateOutcome>(2);
    for (auto *counter: {&left_out, &old})
        EXPECT_FALSE(
            counter->add({.clock = 9, .keys = {1}, .samples = 1, .outcome = newer})
        );
    EXPECT_TRUE(warnings.empty());
}

/// @brief it should say that the Core stored nothing when the task stores no data.
TEST(ArcLateSamples, SaysThatOldCommandsAreNotStoredWithDataSavingOff) {
    common::Warning warning;
    late::Counter counter(OLD, false, {{1, "valve"}}, [&warning](const auto &w) {
        warning = w;
    });
    counter.add({.clock = 9, .keys = {1}, .samples = 2, .outcome = OLD});
    EXPECT_EQ(warning.message, "Old commands not sent on");
    EXPECT_TRUE(warning.description.starts_with(
        "The Core did not store or send on old commands to these channels since the "
        "start: valve (2). Each one was more than 1 s older"
    )) << warning.description;
}

/// @brief it should give a warning for each outcome when one reply holds both.
TEST(ArcLateSamples, WarnsForEachOutcomeOfAReply) {
    std::vector<std::string> messages;
    const auto keep = [&messages](const auto &w) { messages.push_back(w.message); };
    late::Counter left_out(LEFT_OUT, true, {{1, "valve"}}, keep);
    late::Counter old(OLD, true, {{1, "valve"}}, keep);
    for (const auto outcome: {LEFT_OUT, OLD})
        for (auto *counter: {&left_out, &old})
            counter->add({.clock = 9, .keys = {1}, .samples = 1, .outcome = outcome});
    EXPECT_EQ(
        messages,
        (std::vector<std::string>{
            "Core left out samples",
            "Old commands stored, not sent on"
        })
    );
}
}
