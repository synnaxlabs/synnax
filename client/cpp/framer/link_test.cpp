// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <condition_variable>
#include <deque>
#include <mutex>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/framer/link.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::framer::link {
namespace {
using x::telem::MILLISECOND;
using x::telem::SECOND;
using x::telem::TimeSpan;

const x::errors::Error ENDED("ended");

struct Message {
    int id = 0;
    TimeSpan sent_at = TimeSpan(0);
    bool is_echo = false;
    /// @brief the uptime of the receiver when the message arrives.
    TimeSpan arrives = TimeSpan(0);

    [[nodiscard]] std::int64_t sent() const { return this->sent_at.nanoseconds(); }

    [[nodiscard]] bool echo() const { return this->is_echo; }
};

/// @brief the clocks of the hosts differ by 1000 s, and a message takes 10 ms.
const TimeSpan OFFSET = 1000 * SECOND + 10 * MILLISECOND;

/// @returns a message that arrives delay later than usual.
Message message(const int id, const TimeSpan sent, const TimeSpan delay = TimeSpan(0)) {
    return {.id = id, .sent_at = sent, .arrives = sent + OFFSET + delay};
}

Message echo(const TimeSpan sent, const TimeSpan delay = TimeSpan(0)) {
    auto m = message(0, sent, delay);
    m.is_echo = true;
    return m;
}

/// @brief a stream whose messages carry the time that they arrive.
class Link {
    std::mutex mu;
    std::condition_variable cv;
    std::deque<Message> messages;
    bool ended = false;
    TimeSpan now = TimeSpan(0);

public:
    int echo_requests = 0;

    void push(const Message &m) {
        {
            std::lock_guard lock(this->mu);
            this->messages.push_back(m);
        }
        this->cv.notify_all();
    }

    void end() {
        {
            std::lock_guard lock(this->mu);
            this->ended = true;
        }
        this->cv.notify_all();
    }

    Config<Message> config(const TimeSpan max_hold = x::telem::MINUTE) {
        return {
            .receive = [this]() -> std::pair<Message, x::errors::Error> {
                std::unique_lock lock(this->mu);
                this->cv.wait(lock, [this] {
                    return !this->messages.empty() || this->ended;
                });
                if (this->messages.empty()) return {Message{}, ENDED};
                auto m = this->messages.front();
                this->messages.pop_front();
                this->now = m.arrives;
                return {m, x::errors::NIL};
            },
            .request_echo = [this] { this->echo_requests++; },
            .cancel = [this] { this->end(); },
            .uptime =
                [this] {
                    std::lock_guard lock(this->mu);
                    return this->now;
                },
            .answers_echoes = true,
            .max_hold = max_hold,
            .max_held = 100,
        };
    }
};

using Received = std::vector<std::pair<int, TimeSpan>>;

Received receive(Receiver<Message> &receiver, const size_t count) {
    Received got;
    while (got.size() < count) {
        const auto a = receiver.receive();
        if (a.err) break;
        got.emplace_back(a.msg.id, a.sent);
    }
    return got;
}
}

/// @brief it should ask for nothing while the messages are fast.
TEST(LinkReceiver, AsksNothingOfAFastLink) {
    Link link;
    Receiver<Message> receiver(link.config(), Message{});
    link.push(message(1, 1 * SECOND));
    link.push(message(2, 2 * SECOND, 999 * MILLISECOND));
    link.push(message(3, 3 * SECOND));
    const Received want{
        {1, 1 * SECOND + OFFSET},
        {2, 2 * SECOND + OFFSET + 999 * MILLISECOND},
        {3, 3 * SECOND + OFFSET},
    };
    EXPECT_EQ(receive(receiver, 3), want);
    EXPECT_EQ(link.echo_requests, 0);
}

/// @brief it should count the delay of the messages that a hang held, in order and with
/// one echo.
TEST(LinkReceiver, CountsAHang) {
    Link link;
    Receiver<Message> receiver(link.config(), Message{});
    link.push(message(1, 1 * SECOND));
    // The link hangs from 2 s to 14 s.
    link.push(message(2, 2 * SECOND, 12 * SECOND));
    link.push(message(3, 8 * SECOND, 6 * SECOND));
    link.push(echo(14 * SECOND));
    link.push(message(4, 15 * SECOND));
    const Received want{
        {1, 1 * SECOND + OFFSET},
        {2, 2 * SECOND + OFFSET},
        {3, 8 * SECOND + OFFSET},
        {4, 15 * SECOND + OFFSET},
    };
    EXPECT_EQ(receive(receiver, 4), want);
    EXPECT_EQ(link.echo_requests, 1);
}

/// @brief it should count no delay when the clock of the sender stopped.
TEST(LinkReceiver, CountsNoStoppedClock) {
    Link link;
    Receiver<Message> receiver(link.config(), Message{});
    link.push(message(1, 1 * SECOND));
    // The clock of the sender stops at 2 s for 12 s, so its messages look late.
    link.push(message(2, 2 * SECOND, 12 * SECOND));
    link.push(echo(2 * SECOND + 30 * MILLISECOND, 12 * SECOND));
    link.push(message(3, 3 * SECOND, 12 * SECOND));
    const Received want{
        {1, 1 * SECOND + OFFSET},
        {2, 14 * SECOND + OFFSET},
        {3, 15 * SECOND + OFFSET},
    };
    EXPECT_EQ(receive(receiver, 3), want);
    EXPECT_EQ(link.echo_requests, 1);
}

/// @brief it should know the usual delay from the message that opened the stream.
TEST(LinkReceiver, CountsAHangOfTheFirstMessage) {
    Link link;
    auto cfg = link.config();
    const auto now = 100 * SECOND + OFFSET;
    cfg.uptime = [now] { return now; };
    Receiver<Message> receiver(cfg, message(0, 100 * SECOND));
    link.push(message(1, 90 * SECOND));
    link.push(echo(100 * SECOND));
    const Received want{{1, 90 * SECOND + OFFSET}};
    EXPECT_EQ(receive(receiver, 1), want);
    EXPECT_EQ(link.echo_requests, 1);
}

/// @brief it should end a hold after max_hold, and then neither ask nor hold until the
/// sender answers.
TEST(LinkReceiver, EndsAHoldWithNoEcho) {
    Link link;
    Receiver<Message> receiver(link.config(20 * MILLISECOND), Message{});
    link.push(message(1, 1 * SECOND));
    link.push(message(2, 2 * SECOND, 12 * SECOND));
    link.push(message(3, 6 * SECOND, 8 * SECOND));
    const Received held{
        {1, 1 * SECOND + OFFSET},
        // The second message was 4 s before the third, and nothing is after that.
        {2, 10 * SECOND + OFFSET},
        {3, 14 * SECOND + OFFSET},
    };
    EXPECT_EQ(receive(receiver, 3), held);
    link.push(message(4, 15 * SECOND));
    link.push(message(5, 16 * SECOND, 12 * SECOND));
    const Received arrived{{4, 15 * SECOND + OFFSET}, {5, 28 * SECOND + OFFSET}};
    EXPECT_EQ(receive(receiver, 2), arrived);
    EXPECT_EQ(link.echo_requests, 1);
    link.push(echo(29 * SECOND));
    link.push(message(6, 30 * SECOND, 12 * SECOND));
    link.push(echo(42 * SECOND));
    const Received again{{6, 30 * SECOND + OFFSET}};
    EXPECT_EQ(receive(receiver, 1), again);
    EXPECT_EQ(link.echo_requests, 2);
}

/// @brief it should count a message from its arrival when the sender answers no echoes.
TEST(LinkReceiver, AsksNothingOfASenderThatDoesNotAnswer) {
    Link link;
    auto cfg = link.config();
    cfg.answers_echoes = false;
    Receiver<Message> receiver(cfg, Message{});
    link.push(message(1, 1 * SECOND));
    link.push(message(2, 2 * SECOND, 12 * SECOND));
    const Received want{{1, 1 * SECOND + OFFSET}, {2, 14 * SECOND + OFFSET}};
    EXPECT_EQ(receive(receiver, 2), want);
    EXPECT_EQ(link.echo_requests, 0);
}

/// @brief it should return the held messages before the error of the stream.
TEST(LinkReceiver, ReturnsTheHeldMessagesBeforeTheEnd) {
    Link link;
    Receiver<Message> receiver(link.config(), Message{});
    link.push(message(1, 1 * SECOND));
    link.push(message(2, 2 * SECOND, 12 * SECOND));
    link.end();
    const Received want{{1, 1 * SECOND + OFFSET}, {2, 14 * SECOND + OFFSET}};
    EXPECT_EQ(receive(receiver, 3), want);
    ASSERT_OCCURRED_AS(receiver.receive().err, ENDED);
    ASSERT_OCCURRED_AS(receiver.drain(), ENDED);
}

/// @brief it should end the receive that a hold did not wait for, in a drain and when
/// it goes.
TEST(LinkReceiver, LeavesNoReceiveBehind) {
    for (const bool drains: {true, false}) {
        SCOPED_TRACE(drains);
        Link link;
        Receiver<Message> receiver(link.config(MILLISECOND), Message{});
        link.push(message(1, 1 * SECOND));
        link.push(message(2, 2 * SECOND, 12 * SECOND));
        EXPECT_EQ(receive(receiver, 2).size(), 2);
        if (!drains) continue;
        link.push(message(3, 15 * SECOND));
        link.end();
        ASSERT_OCCURRED_AS(receiver.drain(), ENDED);
    }
}
}
