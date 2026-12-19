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
#include <cstddef>
#include <cstdint>
#include <memory>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/can/frame.h"
#include "driver/can/session.h"
#include "driver/can/testutil.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
const x::telem::TimeSpan WAIT = 5 * x::telem::SECOND;

/// @brief Clock is a steady clock that a spec moves by hand. It is safe for
/// concurrent use.
struct Clock {
    std::shared_ptr<std::atomic<std::int64_t>>
        offset = std::make_shared<std::atomic<std::int64_t>>(0);

    [[nodiscard]] transport::Clock now() const {
        return [offset = this->offset] {
            return std::chrono::steady_clock::time_point(
                std::chrono::nanoseconds(offset->load())
            );
        };
    }

    void advance(const x::telem::TimeSpan span) const {
        this->offset->fetch_add(span.nanoseconds());
    }
};

/// @returns a classic CAN bus named name on interface.
synnax::can::bus::Bus
props(const std::string &name = "engine", const std::string &interface = "can0") {
    synnax::can::bus::Bus p;
    p.key = x::uuid::create();
    p.name = name;
    p.adapter = synnax::can::bus::SocketcanAdapter{.interface = interface};
    return p;
}

/// @returns the filter of the standard data frames with id.
Filter standard(const std::uint32_t id) {
    return filter(synnax::icd::CANIdentifier{.id = id});
}

/// @returns the first read of sub that gives frames or an error, within WAIT.
std::pair<Drops, x::errors::Error>
read(Subscription &sub, std::vector<Frame> &out, const std::size_t max = 1024) {
    const auto deadline = std::chrono::steady_clock::now() + WAIT.chrono();
    while (true) {
        auto res = sub.read(out, 10 * x::telem::MILLISECOND, max);
        if (res.second || !out.empty() || std::chrono::steady_clock::now() > deadline)
            return res;
    }
}

/// @brief SessionsTest opens sessions on a fake backend with a clock that only the spec
/// moves.
class SessionsTest : public ::testing::Test {
protected:
    std::shared_ptr<testutil::Backend> backend = std::make_shared<testutil::Backend>();
    Clock clock;
    Sessions sessions{Session::Config{
        .backend = this->backend,
        .now = this->clock.now(),
    }};
    synnax::can::bus::Bus bus = props();

    /// @returns the session of bus.
    std::shared_ptr<Session> acquire() {
        return ASSERT_NIL_P(this->sessions.acquire(this->bus));
    }
};
}

/// @brief it should open one port for the read tasks and the write task of one bus,
/// and send the frames of the write task on it.
TEST_F(SessionsTest, SharesOnePortBetweenTasksOfBus) {
    const auto first = this->acquire();
    const auto second = this->acquire();
    const auto writer = this->acquire();
    ASSERT_EQ(first, second);
    ASSERT_EQ(first, writer);
    const auto a = first->subscribe({standard(0x100)});
    const auto b = second->subscribe({standard(0x200)});
    ASSERT_NIL(writer->send(testutil::data_frame(0x300, {1}), WAIT));
    ASSERT_EQ(this->backend->opens(), 1U);
    ASSERT_EQ(this->backend->sent(), std::vector{testutil::data_frame(0x300, {1})});
}

/// @brief it should give each subscription only the frames that its filters match.
TEST_F(SessionsTest, GivesEachSubscriptionOnlyFramesItsFiltersMatch) {
    const auto session = this->acquire();
    const auto a = session->subscribe({standard(0x100)});
    const auto b = session->subscribe({standard(0x200), standard(0x100)});
    this->backend->push(
        {testutil::data_frame(0x100, {1}),
         testutil::data_frame(0x200, {2}),
         testutil::data_frame(0x300, {3})}
    );
    std::vector<Frame> got;
    ASSERT_NIL_P(read(*a, got));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {1})});
    ASSERT_NIL_P(read(*b, got));
    ASSERT_EQ(
        got,
        (std::vector{
            testutil::data_frame(0x100, {1}),
            testutil::data_frame(0x200, {2})
        })
    );
}

/// @brief it should give no remote frame to a subscription with the filter of a
/// message.
TEST_F(SessionsTest, GivesNoRemoteFrameToMessageFilter) {
    const auto session = this->acquire();
    const auto sub = session->subscribe({standard(0x100)});
    auto remote = testutil::data_frame(0x100, {});
    remote.remote = true;
    this->backend->push({remote, testutil::data_frame(0x100, {1})});
    std::vector<Frame> got;
    ASSERT_NIL_P(read(*sub, got));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {1})});
}

/// @brief it should drop the frames of a full queue, count them on the next read, and
/// give the other subscriptions every frame.
TEST_F(SessionsTest, DropsOnlyFramesOfFullQueue) {
    const auto session = this->acquire();
    const auto full = session->subscribe({standard(0x100)}, 2);
    const auto other = session->subscribe({standard(0x100)});
    std::vector<Frame> frames;
    frames.reserve(5);
    for (std::uint8_t i = 0; i < 5; i++)
        frames.push_back(testutil::data_frame(0x100, {i}));
    this->backend->push(frames);
    std::vector<Frame> got;
    ASSERT_EQ(ASSERT_NIL_P(read(*full, got)).queue, 3U);
    ASSERT_EQ(got, (std::vector{frames[0], frames[1]}));
    ASSERT_EQ(ASSERT_NIL_P(read(*other, got)).queue, 0U);
    ASSERT_EQ(got, frames);
}

/// @brief it should give each subscription the number of frames that the host dropped
/// since its last read, once.
TEST_F(SessionsTest, CountsFramesThatHostDropped) {
    const auto session = this->acquire();
    const auto a = session->subscribe({standard(0x100)});
    const auto b = session->subscribe({standard(0x100)});
    this->backend->push({.frames = {testutil::data_frame(0x100, {1})}, .dropped = 4});
    std::vector<Frame> got;
    ASSERT_EQ(ASSERT_NIL_P(read(*a, got)).host, 4U);
    ASSERT_EQ(ASSERT_NIL_P(read(*b, got)).host, 4U);
    this->backend->push({testutil::data_frame(0x100, {2})});
    ASSERT_EQ(ASSERT_NIL_P(read(*a, got)).host, 0U);
}

/// @brief it should read at most max frames, and keep the rest for the next read.
TEST_F(SessionsTest, ReadsAtMostMaxFrames) {
    const auto session = this->acquire();
    const auto sub = session->subscribe({standard(0x100)});
    this->backend->push(
        {testutil::data_frame(0x100, {1}), testutil::data_frame(0x100, {2})}
    );
    std::vector<Frame> got;
    ASSERT_NIL_P(read(*sub, got, 1));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {1})});
    ASSERT_NIL_P(read(*sub, got, 1));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {2})});
}

/// @brief it should set the filters of the port to the union of the filters of the
/// subscriptions, and set them again when a subscription ends.
TEST_F(SessionsTest, SetsUnionOfFiltersOnPort) {
    const auto session = this->acquire();
    ASSERT_EQ(this->backend->current_filters(), std::vector<Filter>{});
    const auto a = session->subscribe({standard(0x100)});
    auto b = session->subscribe({standard(0x200), standard(0x100)});
    ASSERT_EQ(
        this->backend->current_filters(),
        (std::vector{standard(0x100), standard(0x200)})
    );
    b.reset();
    ASSERT_EVENTUALLY_TRUE(
        this->backend->current_filters() == std::vector{standard(0x100)}
    );
}

/// @brief it should close the port when the last task releases the session, and open
/// a new port for the next task.
TEST_F(SessionsTest, ClosesPortWhenLastTaskReleases) {
    auto session = this->acquire();
    auto sub = session->subscribe({standard(0x100)});
    auto writer = this->acquire();
    session.reset();
    writer.reset();
    ASSERT_EQ(this->backend->closes(), 0U);
    sub.reset();
    ASSERT_EQ(this->backend->closes(), 1U);
    const auto next = this->acquire();
    ASSERT_EQ(this->backend->opens(), 2U);
}

/// @brief it should refuse a bus whose settings differ from those of the open
/// session of the bus.
TEST_F(SessionsTest, RefusesBusWithOtherSettings) {
    const auto session = this->acquire();
    auto other = this->bus;
    other.bitrate = 250000;
    const auto err = this->sessions.acquire(other).second;
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    ASSERT_EQ(
        err.data(),
        "Another task has the CAN bus 'engine' open with other settings. Stop the "
        "tasks on the bus, then start them again."
    );
}

/// @brief it should share the session of a bus whose name changed.
TEST_F(SessionsTest, SharesSessionOfRenamedBus) {
    const auto session = this->acquire();
    auto renamed = this->bus;
    renamed.name = "motor";
    ASSERT_EQ(ASSERT_NIL_P(this->sessions.acquire(renamed)), session);
}

/// @brief it should refuse a second bus on an interface that a bus has open, naming
/// that bus, and accept it once that bus closes.
TEST_F(SessionsTest, RefusesSecondBusOnInterface) {
    auto session = this->acquire();
    const auto other = props("brakes");
    const auto err = this->sessions.acquire(other).second;
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    ASSERT_EQ(
        err.data(),
        "The CAN bus 'engine' has interface can0 open. Two buses cannot share one "
        "interface. Change the interface of one of them."
    );
    session.reset();
    ASSERT_NIL_P(this->sessions.acquire(other));
}

/// @brief it should open buses on other interfaces at once.
TEST_F(SessionsTest, OpensBusesOnOtherInterfaces) {
    const auto session = this->acquire();
    const auto other = ASSERT_NIL_P(this->sessions.acquire(props("brakes", "can1")));
    ASSERT_NE(session, other);
    ASSERT_EQ(this->backend->opens(), 2U);
}

/// @brief it should give the session of a bus whose interface cannot be reached, and
/// return the error of the open on each read and send.
TEST_F(SessionsTest, GivesSessionOfUnreachableInterface) {
    const x::errors::Error down(transport::UNREACHABLE_ERROR, "can0 is down");
    this->backend->fail(down);
    const auto session = this->acquire();
    const auto sub = session->subscribe({standard(0x100)});
    std::vector<Frame> got;
    ASSERT_OCCURRED_AS_P(read(*sub, got), transport::UNREACHABLE_ERROR);
    const auto err = session->send(testutil::data_frame(0x100, {1}), WAIT);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    ASSERT_EQ(err.data(), "can0 is down");
}

/// @brief it should fail to acquire a bus whose first open fails with an error that
/// reopening cannot fix.
TEST_F(SessionsTest, FailsAcquireWithConfigError) {
    this->backend->fail(
        x::errors::Error(transport::CONFIG_ERROR, "can0 runs at 250000 bit/s")
    );
    ASSERT_OCCURRED_AS_P(this->sessions.acquire(this->bus), transport::CONFIG_ERROR);
}

/// @brief it should give the frames before the failure of a port, then its error,
/// and reopen the port with the filters of the subscriptions after the backoff.
TEST_F(SessionsTest, ReopensFailedPortAfterBackoff) {
    const auto session = this->acquire();
    const auto sub = session->subscribe({standard(0x100)});
    const x::errors::Error off(transport::UNREACHABLE_ERROR, "can0 is bus-off");
    this->backend->push({.frames = {testutil::data_frame(0x100, {1})}, .err = off});
    std::vector<Frame> got;
    ASSERT_NIL_P(read(*sub, got));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {1})});
    const auto err = read(*sub, got).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    ASSERT_EQ(err.data(), "can0 is bus-off");
    ASSERT_EQ(this->backend->closes(), 1U);
    ASSERT_OCCURRED_AS(
        session->send(testutil::data_frame(0x100, {2}), WAIT),
        transport::UNREACHABLE_ERROR
    );
    this->clock.advance(250 * x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_EQ(this->backend->filters().size(), 3U);
    ASSERT_EQ(this->backend->opens(), 2U);
    ASSERT_EQ(this->backend->current_filters(), std::vector{standard(0x100)});
    this->backend->push({testutil::data_frame(0x100, {3})});
    ASSERT_EVENTUALLY_TRUE(
        sub->read(got, 10 * x::telem::MILLISECOND, 1024).second.ok() && !got.empty()
    );
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {3})});
    ASSERT_NIL(session->send(testutil::data_frame(0x100, {4}), WAIT));
}

/// @brief it should reopen the failed port of a bus that only sends, and send again.
TEST_F(SessionsTest, ReopensFailedPortWithNoSubscription) {
    const auto session = this->acquire();
    this->backend->push(
        {.err = x::errors::Error(transport::UNREACHABLE_ERROR, "can0 is bus-off")}
    );
    ASSERT_EVENTUALLY_EQ(this->backend->closes(), 1U);
    const auto err = session->send(testutil::data_frame(0x100, {1}), WAIT);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    ASSERT_EQ(err.data(), "can0 is bus-off");
    this->clock.advance(250 * x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_TRUE(session->send(testutil::data_frame(0x100, {2}), WAIT).ok());
    ASSERT_EQ(this->backend->opens(), 2U);
    ASSERT_EQ(this->backend->sent(), std::vector{testutil::data_frame(0x100, {2})});
}

/// @brief it should give a sent frame to the subscriptions whose filters match it.
TEST_F(SessionsTest, GivesSentFrameToMatchingSubscriptions) {
    const auto session = this->acquire();
    const auto match = session->subscribe({standard(0x100)});
    const auto other = session->subscribe({standard(0x200)});
    ASSERT_NIL(session->send(testutil::data_frame(0x100, {1}), WAIT));
    ASSERT_NIL(session->send(testutil::data_frame(0x200, {2}), WAIT));
    std::vector<Frame> got;
    ASSERT_NIL_P(read(*match, got));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {1})});
    ASSERT_NIL_P(read(*other, got));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x200, {2})});
}

/// @brief it should double the wait before each open after a failed open, up to the
/// longest backoff.
TEST_F(SessionsTest, DoublesBackoffAfterEachFailedOpen) {
    this->backend->fail(x::errors::Error(transport::UNREACHABLE_ERROR, "can0 is down"));
    const auto session = this->acquire();
    ASSERT_EQ(this->backend->buses().size(), 1U);
    this->clock.advance(250 * x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_EQ(this->backend->buses().size(), 2U);
    this->clock.advance(250 * x::telem::MILLISECOND);
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    ASSERT_EQ(this->backend->buses().size(), 2U);
    this->clock.advance(250 * x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_EQ(this->backend->buses().size(), 3U);
}
}
