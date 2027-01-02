// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <cstdint>
#include <future>
#include <optional>
#include <string>
#include <vector>

#include "absl/log/log_entry.h"
#include "absl/log/log_sink.h"
#include "absl/log/log_sink_registry.h"
#include "absl/synchronization/mutex.h"
#include "absl/time/clock.h"
#include "absl/time/time.h"
#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/common/command_log.h"
#include "driver/common/testutil.h"
#include "driver/errors/errors.h"

namespace driver::common {
namespace {
/// @brief a command log of the task "heater (1)" that reads its time from now.
CommandLog create_log(const x::telem::Timestamp &now) {
    return {"heater (1)", {{1, "valve"}}, [&now] { return now; }};
}

/// @brief a log sink that holds each line of the task "heater (1)" until release().
class BlockingSink final : public absl::LogSink {
    /// @brief not a std::mutex, whose end TSan does not see. TSan then takes a later
    /// mutex at the same stack address for this one, and reports a false deadlock.
    absl::Mutex mu;
    bool released = false;
    std::vector<absl::Time> times;

public:
    /// @brief the lines that the sink took.
    std::atomic<std::size_t> held{0};

    BlockingSink() { absl::AddLogSink(this); }

    ~BlockingSink() override {
        this->release();
        absl::RemoveLogSink(this);
    }

    void Send(const absl::LogEntry &entry) override {
        if (!entry.text_message().contains("heater (1)")) return;
        absl::MutexLock lock(this->mu);
        this->times.push_back(entry.timestamp());
        ++this->held;
        this->mu.Await(absl::Condition(&this->released));
    }

    /// @brief returns the time that each line of the task shows, in order.
    std::vector<absl::Time> line_times() {
        absl::MutexLock lock(this->mu);
        return this->times;
    }

    /// @brief lets each held line and each later line through.
    void release() {
        absl::MutexLock lock(this->mu);
        this->released = true;
    }
};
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
    ASSERT_EVENTUALLY_EQ(lines.count("heater (1): retried a command"), 10);
    now = now + x::telem::SECOND;
    log.log("dropped a command");
    ASSERT_EVENTUALLY_EQ(
        lines.count("heater (1): dropped a command (2 lines skipped)"),
        1
    );
}

/// @brief it should return from a log before the log writes the line, so a slow log
/// does not hold up the write of a command.
TEST(CommandLog, LogDoesNotWaitForTheLogToWrite) {
    auto now = x::telem::Timestamp(x::telem::SECOND * 100);
    auto log = create_log(now);
    InfoSink lines;
    BlockingSink slow;
    auto logged = std::async(std::launch::async, [&log] {
        log.log("sent valve=1: ok");
    });
    EXPECT_EQ(logged.wait_for(std::chrono::seconds(5)), std::future_status::ready);
    ASSERT_EVENTUALLY_EQ(slow.held.load(), 1);
    slow.release();
    ASSERT_EVENTUALLY_EQ(lines.count("heater (1): sent valve=1: ok"), 1);
}

/// @brief it should show the time of the log call on a line, not the later time that
/// the log writes it.
TEST(CommandLog, LineShowsTheTimeOfItsLogCall) {
    auto now = x::telem::Timestamp(x::telem::SECOND * 100);
    auto log = create_log(now);
    BlockingSink slow;
    log.log("sent valve=1: ok");
    ASSERT_EVENTUALLY_EQ(slow.held.load(), 1);
    const auto before = absl::Now();
    log.log("sent valve=0: ok");
    const auto after = absl::Now();
    slow.release();
    ASSERT_EVENTUALLY_EQ(slow.held.load(), 2);
    const auto time = slow.line_times().at(1);
    EXPECT_GE(time, before);
    EXPECT_LE(time, after);
}

/// @brief it should skip a line when MAX_PENDING lines wait, and count it on the next
/// line it logs.
TEST(CommandLog, FullQueueCountsSkippedLines) {
    auto now = x::telem::Timestamp(x::telem::SECOND * 100);
    auto log = create_log(now);
    InfoSink lines;
    BlockingSink slow;
    log.log("sent valve=1: ok", 0);
    ASSERT_EVENTUALLY_EQ(slow.held.load(), 1);
    for (std::size_t i = 0; i < CommandLog::MAX_PENDING + 2; i++)
        log.log("sent valve=0: ok", 0);
    slow.release();
    ASSERT_EVENTUALLY_EQ(
        lines.count("heater (1): sent valve=0: ok"),
        CommandLog::MAX_PENDING
    );
    log.log("dropped a command");
    ASSERT_EVENTUALLY_EQ(
        lines.count("heater (1): dropped a command (2 lines skipped)"),
        1
    );
}

/// @brief it should write the lines that wait for the log before it closes.
TEST(CommandLog, CloseWritesPendingLines) {
    InfoSink lines;
    {
        auto now = x::telem::Timestamp(x::telem::SECOND * 100);
        auto log = create_log(now);
        log.log("sent valve=1: ok");
        log.log("sent valve=0: ok");
    }
    EXPECT_EQ(lines.count("heater (1): sent valve="), 2);
}
}
