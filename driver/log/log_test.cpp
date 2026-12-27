// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <mutex>
#include <string>
#include <utility>
#include <vector>

#include "absl/log/log.h"
#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/log/log.h"

namespace driver::log {
namespace installation = synnax::installation;

/// @brief it should return each line once, oldest first, with its level and logger.
TEST(BufferTest, TakesTheLinesInOrder) {
    Buffer buffer;
    const auto before = x::telem::Timestamp::now();
    LOG(INFO) << "[ethercat] bus started";
    LOG(WARNING) << "slow [read] of a device";
    LOG(ERROR) << "[a b] not a logger";
    const auto entries = buffer.take();
    ASSERT_EQ(entries.size(), 3);
    EXPECT_EQ(entries[0].level, installation::LOG_LEVEL_INFO);
    EXPECT_EQ(entries[0].logger, "ethercat");
    EXPECT_EQ(entries[0].message, "bus started");
    EXPECT_GE(entries[0].time, before);
    EXPECT_LE(entries[0].time, x::telem::Timestamp::now());
    EXPECT_EQ(entries[1].level, installation::LOG_LEVEL_WARN);
    EXPECT_EQ(entries[1].logger, "");
    EXPECT_EQ(entries[1].message, "slow [read] of a device");
    EXPECT_EQ(entries[2].level, installation::LOG_LEVEL_ERROR);
    EXPECT_EQ(entries[2].logger, "");
    EXPECT_EQ(entries[2].message, "[a b] not a logger");
    EXPECT_TRUE(buffer.take().empty());
}

/// @brief it should give a verbose line the debug level.
TEST(BufferTest, MarksVerboseLinesAsDebug) {
    Buffer buffer;
    LOG(INFO).WithVerbosity(1) << "detail";
    const auto entries = buffer.take();
    ASSERT_EQ(entries.size(), 1);
    EXPECT_EQ(entries[0].level, installation::LOG_LEVEL_DEBUG);
}

/// @brief it should drop the oldest lines when it is full, and say how many.
TEST(BufferTest, SaysHowManyLinesItDropped) {
    Buffer buffer(1000);
    for (int i = 0; i < 10; i++)
        LOG(INFO) << i << std::string(135, 'a');
    const auto entries = buffer.take();
    ASSERT_EQ(entries.size(), 6);
    EXPECT_EQ(entries[0].level, installation::LOG_LEVEL_WARN);
    EXPECT_EQ(
        entries[0].message,
        "dropped 5 older lines that did not reach the Core in time"
    );
    EXPECT_EQ(entries[0].time, entries[1].time);
    EXPECT_TRUE(entries[1].message.starts_with('5'));
    EXPECT_TRUE(entries[5].message.starts_with('9'));
    LOG(INFO) << "next";
    EXPECT_EQ(buffer.take().size(), 1);
}

/// @brief it should replace bytes that are not UTF-8, which protobuf refuses.
TEST(BufferTest, ReplacesBytesThatAreNotUTF8) {
    Buffer buffer;
    LOG(INFO) << "25 \xB0" << "C";
    LOG(INFO) << "25 °C";
    const auto entries = buffer.take();
    ASSERT_EQ(entries.size(), 2);
    EXPECT_EQ(entries[0].message, "25 ?C");
    EXPECT_EQ(entries[1].message, "25 °C");
}

/// @brief a Core that keeps the lines it gets, and refuses them while it is down.
class MockCore {
    std::mutex mu;
    std::vector<std::string> lines;

public:
    std::atomic<bool> down = false;
    std::atomic<int> calls = 0;

    Write write() {
        return [this](const Entries &entries) -> x::errors::Error {
            ++this->calls;
            if (this->down) return x::errors::Error("unreachable");
            std::lock_guard lock{this->mu};
            for (const auto &entry: entries)
                this->lines.push_back(entry.message);
            return x::errors::NIL;
        };
    }

    std::vector<std::string> received() {
        std::lock_guard lock{this->mu};
        return this->lines;
    }
};

using Lines = std::vector<std::string>;

/// @brief it should send the lines from before and after its start.
TEST(SenderTest, SendsTheLines) {
    Buffer buffer;
    MockCore core;
    LOG(INFO) << "one";
    Sender sender(buffer, core.write(), x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_EQ(core.received(), (Lines{"one"}));
    LOG(INFO) << "two";
    ASSERT_EVENTUALLY_EQ(core.received(), (Lines{"one", "two"}));
}

/// @brief it should make no call when there is no line to send.
TEST(SenderTest, SendsNothingWithoutLines) {
    Buffer buffer;
    MockCore core;
    { Sender sender(buffer, core.write(), x::telem::MILLISECOND); }
    EXPECT_EQ(core.calls, 0);
}

/// @brief it should send the lines of an outage in order once the Core is back.
TEST(SenderTest, SendsTheLinesOfAnOutage) {
    Buffer buffer;
    MockCore core;
    core.down = true;
    LOG(INFO) << "one";
    Sender sender(buffer, core.write(), x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_GE(core.calls.load(), 2);
    LOG(INFO) << "two";
    core.down = false;
    ASSERT_EVENTUALLY_EQ(core.received(), (Lines{"one", "two"}));
}

/// @brief it should send the lines that are left when it stops.
TEST(SenderTest, SendsTheLastLinesOnAStop) {
    Buffer buffer;
    MockCore core;
    LOG(INFO) << "one";
    Sender sender(buffer, core.write(), x::telem::HOUR);
    ASSERT_EVENTUALLY_EQ(core.received(), (Lines{"one"}));
    LOG(INFO) << "last";
    sender.stop();
    EXPECT_EQ(core.received(), (Lines{"one", "last"}));
    sender.stop();
}

/// @brief it should not wait for a Core that is out of reach when it stops.
TEST(SenderTest, StopsWithoutACallToAnUnreachableCore) {
    Buffer buffer;
    MockCore core;
    core.down = true;
    LOG(INFO) << "one";
    Sender sender(buffer, core.write(), x::telem::HOUR);
    ASSERT_EVENTUALLY_EQ(core.calls.load(), 1);
    sender.stop();
    EXPECT_EQ(core.calls, 1);
}
}
