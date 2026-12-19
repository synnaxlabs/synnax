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
#include <future>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/can/frame.h"
#include "driver/can/port.h"
#include "driver/can/session.h"
#include "driver/can/status.h"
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

/// @brief Statuses keeps the statuses that sessions report. It is safe for concurrent
/// use.
class Statuses {
    struct State {
        std::mutex mu;
        std::vector<synnax::can::bus::Status> all;
    };
    std::shared_ptr<State> state = std::make_shared<State>();

public:
    /// @returns the report that keeps each status.
    [[nodiscard]] Report report() const {
        return [state = this->state](const synnax::can::bus::Status &status) {
            const std::lock_guard lock(state->mu);
            state->all.push_back(status);
        };
    }

    /// @returns the number of reports.
    [[nodiscard]] std::size_t count() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->all.size();
    }

    /// @returns the last status, or an empty one before the first.
    [[nodiscard]] synnax::can::bus::Status last() const {
        const std::lock_guard lock(this->state->mu);
        if (this->state->all.empty()) return {};
        return this->state->all.back();
    }
};

/// @returns the health of a controller in state.
Health in(const ErrorState state) {
    return {.state = state};
}

/// @brief SessionsTest opens sessions on a fake backend with a clock that only the spec
/// moves.
class SessionsTest : public ::testing::Test {
protected:
    Statuses statuses;
    std::shared_ptr<testutil::Backend> backend = std::make_shared<testutil::Backend>();
    Clock clock;
    Sessions sessions{Session::Config{
        .backend = this->backend,
        .now = this->clock.now(),
    }};
    synnax::can::bus::Bus bus = props();

    /// @returns the session of bus.
    std::shared_ptr<Session> acquire() { return ASSERT_NIL_P(this->open(this->bus)); }

    /// @returns the session of b, which reports to statuses.
    std::pair<std::shared_ptr<Session>, x::errors::Error>
    open(const synnax::can::bus::Bus &b) {
        return this->sessions.acquire(b, this->statuses.report());
    }

    /// @brief waits until the receive loop of session finishes what it does now, and
    /// one whole turn after it.
    void settle(const std::shared_ptr<Session> &session) {
        const auto sub = session->subscribe({standard(0x7FF)});
        std::vector<Frame> got;
        for (int i = 0; i < 2; i++) {
            this->backend->push({testutil::data_frame(0x7FF, {})});
            ASSERT_EVENTUALLY_TRUE(
                (sub->read(got, 10 * x::telem::MILLISECOND, 1), !got.empty())
            );
        }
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
    const auto err = this->open(other).second;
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
    ASSERT_EQ(ASSERT_NIL_P(this->open(renamed)), session);
}

/// @brief it should refuse a second bus on an interface that a bus has open, naming
/// that bus, and accept it once that bus closes.
TEST_F(SessionsTest, RefusesSecondBusOnInterface) {
    auto session = this->acquire();
    const auto other = props("brakes");
    const auto err = this->open(other).second;
    ASSERT_OCCURRED_AS(err, transport::CONFIG_ERROR);
    ASSERT_EQ(
        err.data(),
        "The CAN bus 'engine' has interface can0 open. Two buses cannot share one "
        "interface. Change the interface of one of them."
    );
    session.reset();
    ASSERT_NIL_P(this->open(other));
}

/// @brief it should open buses on other interfaces at once.
TEST_F(SessionsTest, OpensBusesOnOtherInterfaces) {
    const auto session = this->acquire();
    const auto other = ASSERT_NIL_P(this->open(props("brakes", "can1")));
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
/// reopening cannot fix, and report the bus as closed, because no task holds it.
TEST_F(SessionsTest, FailsAcquireWithConfigError) {
    this->backend->fail(
        x::errors::Error(transport::CONFIG_ERROR, "can0 runs at 250000 bit/s")
    );
    ASSERT_OCCURRED_AS_P(this->open(this->bus), transport::CONFIG_ERROR);
    ASSERT_EQ(this->statuses.last().message, "Bus not connected");
}

/// @brief it should give the frames before the failure of a port, then its error,
/// and reopen the port with the filters of the subscriptions after the backoff.
TEST_F(SessionsTest, ReopensFailedPortAfterBackoff) {
    const auto session = this->acquire();
    const auto sub = session->subscribe({standard(0x100)});
    const x::errors::Error off(transport::UNREACHABLE_ERROR, "can0 went down.");
    this->backend->push({.frames = {testutil::data_frame(0x100, {1})}, .err = off});
    std::vector<Frame> got;
    ASSERT_NIL_P(read(*sub, got));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {1})});
    const auto err = read(*sub, got).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    ASSERT_EQ(err.data(), "can0 went down.");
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
        {.err = x::errors::Error(transport::UNREACHABLE_ERROR, "can0 went down.")}
    );
    ASSERT_EVENTUALLY_EQ(this->backend->closes(), 1U);
    const auto err = session->send(testutil::data_frame(0x100, {1}), WAIT);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    ASSERT_EQ(err.data(), "can0 went down.");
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

/// @brief it should report each state of the controller as the status of the bus, with
/// its error counters, and as connected unless the controller left the bus.
TEST_F(SessionsTest, ReportsEachStateOfController) {
    const auto session = this->acquire();
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Connected");
    ASSERT_EQ(this->statuses.last().name, "engine");
    for (const auto &[state, name]: std::vector<std::pair<ErrorState, std::string>>{
             {ErrorState::WARNING, synnax::can::bus::STATE_ERROR_WARNING},
             {ErrorState::PASSIVE, synnax::can::bus::STATE_ERROR_PASSIVE},
             {ErrorState::BUS_OFF, synnax::can::bus::STATE_BUS_OFF},
             {ErrorState::ACTIVE, synnax::can::bus::STATE_ERROR_ACTIVE},
         }) {
        this->backend->push(
            {.health = Health{
                 .state = state,
                 .errors = ErrorCounters{.tx = 130, .rx = 12},
             }}
        );
        ASSERT_EVENTUALLY_EQ(this->statuses.last().details.state, name);
        ASSERT_EQ(this->statuses.last().details.tx_errors, 130);
        ASSERT_EQ(this->statuses.last().details.rx_errors, 12);
        ASSERT_EQ(
            this->statuses.last().details.connected,
            state != ErrorState::BUS_OFF
        );
    }
}

/// @brief it should count the error frames, the frames that the host dropped, and the
/// frames that the adapter lost apart, and report them at most once a second while the
/// state stays the same.
TEST_F(SessionsTest, ReportsCountsOncePerSecond) {
    const auto session = this->acquire();
    this->settle(session);
    const auto reports = this->statuses.count();
    for (int i = 0; i < 3; i++)
        this->backend->push({.dropped = 4, .overruns = 1, .error_frames = 10});
    this->settle(session);
    ASSERT_EQ(this->statuses.count(), reports);
    this->clock.advance(x::telem::SECOND);
    ASSERT_EVENTUALLY_EQ(this->statuses.count(), reports + 1);
    const auto details = this->statuses.last().details;
    ASSERT_EQ(details.dropped, 12U);
    ASSERT_EQ(details.overruns, 3U);
    ASSERT_EQ(details.error_frames, 30U);
}

/// @brief it should report the bus as closed when the last task releases it, with the
/// counts of the session and no error counters.
TEST_F(SessionsTest, ReportsClosedBusWhenLastTaskReleases) {
    auto session = this->acquire();
    auto other = this->acquire();
    this->backend->push(
        {.dropped = 4,
         .health = Health{
             .state = ErrorState::WARNING,
             .errors = ErrorCounters{.tx = 100},
         }}
    );
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Bus errors");
    session.reset();
    ASSERT_EQ(this->statuses.last().message, "Bus errors");
    other.reset();
    const auto last = this->statuses.last();
    ASSERT_EQ(last.message, "Bus not connected");
    ASSERT_EQ(last.details.state, synnax::can::bus::STATE_CLOSED);
    ASSERT_FALSE(last.details.connected);
    ASSERT_EQ(last.details.dropped, 4U);
    ASSERT_EQ(last.details.tx_errors, std::nullopt);
}

/// @brief it should drop the closed report of a session that comes after the reports of
/// the next session of the bus.
TEST_F(SessionsTest, DropsReportOfReleasedSessionAfterNextOpens) {
    auto session = this->acquire();
    this->settle(session);
    std::promise<void> close;
    this->backend->on_close([closing = close.get_future().share()] { closing.wait(); });
    std::thread release([&session] { session.reset(); });
    ASSERT_EVENTUALLY_EQ(this->backend->closes(), 1U);
    const auto reports = this->statuses.count();
    const auto next = this->acquire();
    ASSERT_EVENTUALLY_EQ(this->statuses.count(), reports + 1);
    this->backend->on_close(nullptr);
    close.set_value();
    release.join();
    ASSERT_EQ(this->statuses.count(), reports + 1);
    ASSERT_EQ(this->statuses.last().message, "Connected");
}

/// @brief it should report an adapter that is missing while it retries, and the bus as
/// connected once the adapter is back.
TEST_F(SessionsTest, ReportsMissingAdapterUntilItIsBack) {
    this->backend->fail(x::errors::Error(MISSING_ERROR, "There is no can0."));
    this->backend->set_interfaces({{
        .adapter = synnax::can::bus::SocketcanAdapter{.interface = "vcan0"},
    }});
    const auto session = this->acquire();
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Adapter not found");
    ASSERT_EQ(
        this->statuses.last().description,
        "There is no can0. The Driver finds these CAN interfaces: vcan0."
    );
    this->backend->fail(x::errors::NIL);
    this->clock.advance(250 * x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Connected");
    this->backend->push({.err = x::errors::Error(MISSING_ERROR, "can0 is gone.")});
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Adapter not found");
    ASSERT_EQ(
        this->statuses.last().description,
        "can0 is gone. The Driver finds these CAN interfaces: vcan0."
    );
}

/// @brief it should return an error from each read and send while the controller is
/// bus-off, after the frames that came before, and carry frames again once it is back.
TEST_F(SessionsTest, FailsReadsAndSendsWhileBusOff) {
    const auto session = this->acquire();
    const auto sub = session->subscribe({standard(0x100)});
    this->backend->push(
        {.frames = {testutil::data_frame(0x100, {1})},
         .health = in(ErrorState::BUS_OFF)}
    );
    std::vector<Frame> got;
    ASSERT_NIL_P(read(*sub, got));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {1})});
    const auto err = read(*sub, got).second;
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    ASSERT_EQ(err.data(), bus_off(this->bus, x::errors::NIL).data());
    ASSERT_OCCURRED_AS(
        session->send(testutil::data_frame(0x200, {2}), WAIT),
        transport::UNREACHABLE_ERROR
    );
    ASSERT_TRUE(this->backend->sent().empty());
    ASSERT_EQ(this->backend->closes(), 0U);
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Bus off");
    this->clock.advance(100 * x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Connected");
    ASSERT_NIL(session->send(testutil::data_frame(0x200, {3}), WAIT));
    this->backend->push({testutil::data_frame(0x100, {4})});
    ASSERT_NIL_P(read(*sub, got));
    ASSERT_EQ(got, std::vector{testutil::data_frame(0x100, {4})});
}

/// @brief it should restart a controller that stays bus-off after 100 ms, and double
/// the wait before each restart, up to 5 s.
TEST_F(SessionsTest, DoublesWaitBeforeEachRestart) {
    this->backend->fail_restarts(x::errors::Error(transport::CONFIG_ERROR, "no"));
    const auto session = this->acquire();
    this->backend->push({.health = in(ErrorState::BUS_OFF)});
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Bus off");
    std::size_t restarts = 0;
    for (const std::int64_t wait: {100, 200, 400, 800, 1600, 3200, 5000, 5000}) {
        this->clock.advance((wait - 1) * x::telem::MILLISECOND);
        this->settle(session);
        ASSERT_EQ(this->backend->restarts(), restarts);
        this->clock.advance(x::telem::MILLISECOND);
        ASSERT_EVENTUALLY_EQ(this->backend->restarts(), ++restarts);
        this->settle(session);
    }
}

/// @brief it should keep doubling the wait while the controller leaves the bus soon
/// after each restart, and start again at 100 ms once it stays on the bus for 5 s.
TEST_F(SessionsTest, ResetsWaitOnceControllerStaysOnBus) {
    const auto session = this->acquire();
    const auto expect_wait = [&](const std::int64_t wait) {
        const auto restarts = this->backend->restarts();
        this->backend->push({.health = in(ErrorState::BUS_OFF)});
        ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Bus off");
        this->clock.advance((wait - 1) * x::telem::MILLISECOND);
        this->settle(session);
        ASSERT_EQ(this->backend->restarts(), restarts);
        this->clock.advance(x::telem::MILLISECOND);
        ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Connected");
        ASSERT_EQ(this->backend->restarts(), restarts + 1);
    };
    expect_wait(100);
    this->clock.advance(x::telem::SECOND);
    expect_wait(200);
    this->clock.advance(4 * x::telem::SECOND);
    expect_wait(400);
    this->clock.advance(5 * x::telem::SECOND);
    expect_wait(100);
}

/// @brief it should give the error of a restart that the Driver may not do in the
/// status of the bus and in the error of its tasks.
TEST_F(SessionsTest, GivesErrorOfRefusedRestart) {
    const x::errors::Error refused(transport::CONFIG_ERROR, "Restart it by hand.");
    this->backend->fail_restarts(refused);
    const auto session = this->acquire();
    this->backend->push({.health = in(ErrorState::BUS_OFF)});
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Bus off");
    this->clock.advance(100 * x::telem::MILLISECOND);
    const auto text = bus_off(this->bus, refused).data();
    ASSERT_EVENTUALLY_EQ(this->statuses.last().description, text);
    ASSERT_EQ(session->send(testutil::data_frame(0x100, {1}), WAIT).data(), text);
}

/// @brief it should close the port of an adapter that is removed while its controller
/// is bus-off, and open it again after the backoff.
TEST_F(SessionsTest, ReopensPortWhenRestartFindsNoAdapter) {
    const auto session = this->acquire();
    this->backend->fail_restarts(x::errors::Error(MISSING_ERROR, "can0 is gone."));
    this->backend->push({.health = in(ErrorState::BUS_OFF)});
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Bus off");
    this->clock.advance(100 * x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Adapter not found");
    ASSERT_EQ(this->backend->closes(), 1U);
    this->clock.advance(250 * x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_EQ(this->backend->opens(), 2U);
}

/// @brief it should give each frame its time on the clock of the adapter, in host time,
/// and name that clock in the status. A frame with no adapter time keeps its host time,
/// and the status keeps the clock.
TEST_F(SessionsTest, TakesTimeOfAdapter) {
    const auto session = this->acquire();
    const auto sub = session->subscribe({standard(0x100)});
    const auto start = 1000 * x::telem::SECOND;
    const auto timed =
        [&start](const x::telem::TimeSpan at, const x::telem::TimeSpan late) {
            auto f = testutil::data_frame(
                0x100,
                {},
                x::telem::Timestamp(start + at + late)
            );
            f.adapter_time = x::telem::Timestamp(x::telem::SECOND + at);
            return f;
        };
    const auto ms = x::telem::MILLISECOND;
    this->backend->push({timed(0 * ms, 0 * ms), timed(10 * ms, 3 * ms)});
    std::vector<Frame> got;
    ASSERT_NIL_P(read(*sub, got));
    ASSERT_EQ(got.size(), 2U);
    ASSERT_EQ(got[0].time, x::telem::Timestamp(start));
    ASSERT_EQ(got[1].time, x::telem::Timestamp(start + 10 * ms));
    const std::string adapter = "Frame times come from the clock of the adapter.";
    ASSERT_EVENTUALLY_TRUE(this->statuses.last().description.ends_with(adapter));
    const x::telem::Timestamp host(start + 15 * ms);
    this->backend->push({testutil::data_frame(0x100, {}, host)});
    ASSERT_NIL_P(read(*sub, got));
    ASSERT_EQ(got[0].time, host);
    this->settle(session);
    ASSERT_TRUE(this->statuses.last().description.ends_with(adapter));
}

/// @brief it should align the clock of the adapter again when the port opens again.
TEST_F(SessionsTest, AlignsClockAgainAfterReopen) {
    const auto session = this->acquire();
    const auto sub = session->subscribe({standard(0x100)});
    const auto push = [this](const std::int64_t host, const std::int64_t adapter) {
        auto f = testutil::data_frame(0x100, {}, x::telem::Timestamp(host));
        f.adapter_time = x::telem::Timestamp(adapter);
        this->backend->push({f});
    };
    std::vector<Frame> got;
    push(1000, 10);
    ASSERT_NIL_P(read(*sub, got));
    this->backend->push({.err = x::errors::Error(MISSING_ERROR, "can0 is gone.")});
    ASSERT_OCCURRED_AS_P(read(*sub, got), MISSING_ERROR);
    this->clock.advance(250 * x::telem::MILLISECOND);
    ASSERT_EVENTUALLY_EQ(this->backend->opens(), 2U);
    push(5000, 20);
    ASSERT_EVENTUALLY_TRUE(
        (sub->read(got, 10 * x::telem::MILLISECOND, 1), !got.empty())
    );
    ASSERT_EQ(got[0].time, x::telem::Timestamp(5000));
}

/// @brief it should align the clock of the adapter again after a restart, which starts
/// the clock of some adapters again.
TEST_F(SessionsTest, AlignsClockAgainAfterRestart) {
    const auto session = this->acquire();
    const auto sub = session->subscribe({standard(0x100)});
    const auto ms = x::telem::MILLISECOND;
    const auto push = [&](const x::telem::TimeSpan host, const x::telem::TimeSpan at) {
        auto f = testutil::data_frame(0x100, {}, x::telem::Timestamp(host));
        f.adapter_time = x::telem::Timestamp(at);
        this->backend->push({f});
    };
    std::vector<Frame> got;
    push(1000 * ms, 500 * ms);
    ASSERT_NIL_P(read(*sub, got));
    this->backend->push({.health = in(ErrorState::BUS_OFF)});
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Bus off");
    this->clock.advance(100 * ms);
    ASSERT_EVENTUALLY_EQ(this->statuses.last().message, "Connected");
    push(2000 * ms, 1450 * ms);
    ASSERT_NIL_P(read(*sub, got));
    ASSERT_EQ(got[0].time, x::telem::Timestamp(2000 * ms));
}

/// @brief it should say that frames take the time of the host when the adapter gives
/// none.
TEST_F(SessionsTest, TakesTimeOfHost) {
    const auto session = this->acquire();
    this->settle(session);
    ASSERT_TRUE(this->statuses.last().description.ends_with(
        "Frame times come from the clock of the host."
    ));
}
}
