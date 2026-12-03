// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/control/control.h"

#include "driver/arc/blocked.h"
#include "driver/control/state.h"

namespace driver::arc {
/// @brief it should report each change of the holders of its channels once, only
/// between start and stop.
TEST(ArcBlockedWrites, TrackerReportsEachChangeWhileStarted) {
    const x::control::Subject arc{.key = "arc", .name = "Arc"};
    const x::control::Subject first{.key = "first", .name = "First"};
    const x::control::Subject second{.key = "second", .name = "Second"};
    auto states = std::make_shared<control::States>();
    states->set({{.subject = first, .resource = 1, .authority = 100}});
    std::vector<std::vector<blocked::State>> changes;
    blocked::Tracker tracker(states, arc, {1, 2}, [&changes](const auto &b) {
        changes.push_back(b);
    });
    const std::vector<blocked::State> both{
        {.subject = first, .resource = 1, .authority = 100},
        {.subject = second, .resource = 2, .authority = 50},
    };
    states->set(both);
    EXPECT_TRUE(changes.empty());

    tracker.start();
    ASSERT_EQ(changes.size(), 1);
    ASSERT_EQ(changes[0].size(), 2);
    EXPECT_EQ(changes[0][1].subject.name, "Second");
    states->set(both);
    EXPECT_EQ(changes.size(), 1);

    states->set(
        {{.subject = first, .resource = 1, .authority = 150},
         {.subject = second, .resource = 2, .authority = 50}}
    );
    ASSERT_EQ(changes.size(), 2);
    EXPECT_EQ(changes[1][0].authority, 150);

    states->apply_increase(arc, 2, 60);
    ASSERT_EQ(changes.size(), 3);
    ASSERT_EQ(changes[2].size(), 1);
    EXPECT_EQ(changes[2][0].resource, 1);

    tracker.stop();
    ASSERT_EQ(changes.size(), 4);
    EXPECT_TRUE(changes[3].empty());
    states->set({{.subject = second, .resource = 1, .authority = 1}});
    EXPECT_EQ(changes.size(), 4);
}

/// @brief it should name each holder with its channels and their authorities, and fall
/// back to "Another writer" for a holder with no name.
TEST(ArcBlockedWrites, WarningNamesTheHolders) {
    const auto w = blocked::warning(
        {{.subject = {.key = "a", .name = "Schematic 1"},
          .resource = 1,
          .authority = 100},
         {.subject = {.key = "b"}, .resource = 2, .authority = 255},
         {.subject = {.key = "a", .name = "Schematic 1"},
          .resource = 3,
          .authority = 150}},
        {{1, "valve"}, {2, "vent"}, {3, "press"}}
    );
    EXPECT_EQ(w.message, "Writes blocked");
    EXPECT_EQ(
        w.description,
        "Schematic 1 controls valve[100], press[150]. Another writer controls "
        "vent[255]. Release these channels or raise the authority of the task."
    );
    EXPECT_TRUE(blocked::warning({}, {}).empty());
}
}
