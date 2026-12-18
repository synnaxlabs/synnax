// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <optional>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/command_log.h"
#include "driver/common/testutil.h"
#include "driver/errors/errors.h"

namespace driver::common {
namespace {
/// @brief a command log of the task "heater (1)" that reads its time from now.
CommandLog create_log(const x::telem::Timestamp &now) {
    return {"heater (1)", {{1, "valve"}}, [&now] { return now; }};
}
}

/// @brief it should show each command after the name of its channel, or after the key
/// of a channel with no name.
TEST(CommandLog, DescribeNamesEachCommand) {
    const CommandLog log("heater (1)", {{1, "valve"}});
    x::telem::Frame frame(2);
    frame.emplace(1, x::telem::Series(static_cast<std::uint8_t>(1)));
    frame.emplace(2, x::telem::Series(20.5));
    EXPECT_EQ(log.describe(frame), "valve=1, channel 2=20.5");
}

/// @brief it should show each command of a channel that has several, up to MAX_VALUES.
TEST(CommandLog, DescribeShowsSeveralCommandsOfAChannel) {
    const CommandLog log("heater (1)", {{1, "valve"}});
    x::telem::Frame two(1);
    two.emplace(1, x::telem::Series(std::vector<std::int64_t>{1, 0}));
    EXPECT_EQ(log.describe(two), "valve=[1, 0]");
    x::telem::Frame many(1);
    many.emplace(1, x::telem::Series(std::vector<std::int64_t>(10, 3)));
    EXPECT_EQ(log.describe(many), "valve=[3, 3, 3, 3, 3, 3, 3, 3, ...]");
}

/// @brief it should end the line of a good write with ok, and add each answer of the
/// device.
TEST(CommandLog, WriteLineOfAGoodWrite) {
    EXPECT_EQ(
        CommandLog::write_line("valve=1", true, x::errors::NIL, {}, {}),
        "sent valve=1: ok"
    );
    EXPECT_EQ(
        CommandLog::write_line(
            "valve=1",
            true,
            x::errors::NIL,
            {},
            {"POST /a 200 ok", "x"}
        ),
        "sent valve=1: ok; device answered: POST /a 200 ok; x"
    );
}

/// @brief it should end the line of a failed write with the error.
TEST(CommandLog, WriteLineOfAFailedWrite) {
    const x::errors::Error err(errors::CRITICAL_HARDWARE_ERROR, "device lost");
    EXPECT_EQ(
        CommandLog::write_line("valve=1", true, err, {}, {}),
        "sent valve=1: failed: " + err.message()
    );
}

/// @brief it should say that a write sent nothing when the sink marked it unsent.
TEST(CommandLog, WriteLineOfAnUnsentWrite) {
    const x::errors::Error err(errors::CRITICAL_HARDWARE_ERROR, "earlier retry failed");
    EXPECT_EQ(
        CommandLog::write_line("valve=1", false, err, {}, {}),
        "did not send valve=1: failed: " + err.message()
    );
}

/// @brief it should end the line of a write that warned with the warning.
TEST(CommandLog, WriteLineOfAWriteThatWarned) {
    EXPECT_EQ(
        CommandLog::write_line(
            "valve=1",
            true,
            x::errors::NIL,
            {.message = "Failed to write commands", .description = "Bad node."},
            {}
        ),
        "sent valve=1: Failed to write commands: Bad node."
    );
}

/// @brief it should log at most MAX_LINES_PER_SECOND lines in one second, and count the
/// lines it skips on the next line it logs.
TEST(CommandLog, RateLimitCountsSkippedLines) {
    auto now = x::telem::Timestamp(x::telem::SECOND * 100);
    auto log = create_log(now);
    for (std::size_t i = 0; i < CommandLog::MAX_LINES_PER_SECOND; i++)
        EXPECT_EQ(log.take(), std::optional<std::size_t>(0));
    EXPECT_EQ(log.take(), std::nullopt);
    EXPECT_EQ(log.take(), std::nullopt);
    now = now + x::telem::SECOND - x::telem::NANOSECOND;
    EXPECT_EQ(log.take(), std::nullopt);
    now = now + x::telem::NANOSECOND;
    EXPECT_EQ(log.take(), std::optional<std::size_t>(3));
    EXPECT_EQ(log.take(), std::optional<std::size_t>(0));
}

/// @brief it should start a new window when the wall clock steps back, so that the
/// limit does not skip each line until the clock catches up.
TEST(CommandLog, RateLimitResetsWhenClockStepsBack) {
    auto now = x::telem::Timestamp(x::telem::SECOND * 100);
    auto log = create_log(now);
    for (std::size_t i = 0; i < CommandLog::MAX_LINES_PER_SECOND; i++)
        ASSERT_TRUE(log.take().has_value());
    EXPECT_EQ(log.take(), std::nullopt);
    now = x::telem::Timestamp(x::telem::SECOND * 10);
    EXPECT_EQ(log.take(), std::optional<std::size_t>(1));
}

/// @brief it should log a line with the task and the number of lines skipped before
/// it.
TEST(CommandLog, LogShowsTaskAndSkippedLines) {
    auto now = x::telem::Timestamp(x::telem::SECOND * 100);
    auto log = create_log(now);
    InfoSink lines;
    for (std::size_t i = 0; i < CommandLog::MAX_LINES_PER_SECOND + 2; i++)
        log.log("retried a command");
    EXPECT_EQ(lines.count("heater (1): retried a command"), 10);
    now = now + x::telem::SECOND;
    log.log("dropped a command");
    EXPECT_EQ(lines.count("heater (1): dropped a command (2 lines skipped)"), 1);
}
}
