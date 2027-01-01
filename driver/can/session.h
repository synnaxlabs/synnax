// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/clock.h"
#include "driver/can/frame.h"
#include "driver/can/joiner.h"
#include "driver/can/port.h"
#include "driver/can/status.h"
#include "driver/common/holders.h"
#include "driver/transport/connection.h"

namespace driver::can {
/// @brief QUEUE_SIZE is the most messages that a subscription holds. The session drops
/// the messages that come after.
constexpr std::size_t QUEUE_SIZE = 8192;

/// @brief RECEIVE_TIMEOUT is the longest that the receive loop of a session waits on
/// its port before it sets new filters or stops.
inline constexpr x::telem::TimeSpan RECEIVE_TIMEOUT = 20 * x::telem::MILLISECOND;

class Session;

/// @brief Drops counts what a subscription lost since its last read.
struct Drops {
    /// @brief queue is the number of messages that the subscription selects, and that
    /// the session dropped because its queue was full.
    std::size_t queue = 0;
    /// @brief host is the number of frames that the host dropped on the port of the
    /// session. The subscription may or may not select them.
    std::size_t host = 0;
    /// @brief transfers is the number of messages of several frames that the
    /// subscription selects, and that did not arrive whole.
    std::size_t transfers = 0;
};

/// @brief Subscription gets the messages of a session that it selects, through a queue
/// of its own that holds at most its capacity. It holds the session open until it is
/// destroyed. It is not safe for concurrent use.
class Subscription {
    friend class Session;
    std::shared_ptr<Session> held;
    std::vector<Selector> selectors;
    /// @brief filters selects the frames that are a whole message.
    std::vector<Filter> filters;
    /// @brief joins selects the messages that a Joiner joins.
    std::vector<Selector> joins;
    std::size_t capacity;
    /// @brief queue holds the messages that the subscription did not read yet. It
    /// requires the mu of the session, as do dropped, broken, lost, and cv.
    std::deque<Message> queue;
    /// @brief dropped counts the messages that a full queue dropped since the last
    /// read.
    std::size_t dropped = 0;
    /// @brief broken counts the messages that did not arrive whole since the last read.
    std::size_t broken = 0;
    /// @brief lost is the count of frames that the host dropped on the session, at the
    /// last read.
    std::uint64_t lost = 0;
    /// @brief cv wakes a read when messages arrive or the port fails.
    std::condition_variable cv;

    Subscription(
        std::shared_ptr<Session> session,
        std::vector<Selector> selectors,
        std::size_t capacity
    );

public:
    /// @brief removes the selectors of the subscription from its session, and closes
    /// the session when no other task holds it.
    ~Subscription();
    Subscription(const Subscription &) = delete;
    Subscription &operator=(const Subscription &) = delete;

    /// @brief replaces the contents of out with up to max messages of the queue, in the
    /// order they arrived. A message of several frames arrives with its last one. When
    /// the queue is empty, it waits up to timeout for messages.
    /// @returns what the subscription lost since the last read. The error of the
    /// session while the queue is empty and the bus cannot carry frames: the error of
    /// the read that failed or of the last open while the port is closed, or the error
    /// of bus_off while the controller is bus-off.
    std::pair<Drops, x::errors::Error>
    read(std::vector<Message> &out, x::telem::TimeSpan timeout, std::size_t max);

    /// @returns the session that the subscription reads, which sends the frames of
    /// the task that holds the subscription.
    [[nodiscard]] Session &session() const;
};

/// @brief Session is the one open port of a CAN bus, which every task on the bus
/// shares. A receive loop on a thread of its own reads the port, joins the messages of
/// several frames, and gives each message to every subscription that selects it. It
/// never waits on a subscription. The port reads only the frames that a subscription
/// needs. Sends run one at a time, beside the receive loop. When the port fails, the
/// session closes it and opens it again after a backoff. When the controller goes
/// bus-off, the session restarts it after a wait. The session gives each frame its time
/// on the clock of the adapter, in host time, when the adapter has one. It is the one
/// writer of the status of its bus. Sessions creates each session. It is safe for
/// concurrent use.
class Session : public std::enable_shared_from_this<Session> {
public:
    /// @brief Config sets how a session opens and reopens its port.
    struct Config {
        /// @brief backend opens the port. Required.
        std::shared_ptr<Backend> backend;
        /// @brief min_backoff is the wait before the first open after a failure. Each
        /// failure in a row doubles it, up to max_backoff. A read that does not fail
        /// resets it. The longest wait is short, so a write task gets several tries
        /// before its command is too old.
        x::telem::TimeSpan min_backoff = 250 * x::telem::MILLISECOND;
        x::telem::TimeSpan max_backoff = x::telem::SECOND;
        /// @brief min_restart is the wait before the first restart after the controller
        /// goes bus-off. Each restart that does not hold doubles it, up to max_restart.
        /// A controller that stays on the bus for max_restart resets it.
        x::telem::TimeSpan min_restart = 100 * x::telem::MILLISECOND;
        x::telem::TimeSpan max_restart = 5 * x::telem::SECOND;
        /// @brief now gives the time that times the backoff, the restarts, and the
        /// reports.
        transport::Clock now = std::chrono::steady_clock::now;
    };

    /// @brief creates the session of bus. Its receive loop starts with start.
    /// @param claim holds the interface of bus for the session until it is destroyed.
    /// @param report sets the status of bus. The receive loop calls it.
    Session(
        Config cfg,
        synnax::can::bus::Bus bus,
        std::unique_ptr<common::Holders::Claim> claim,
        Report report
    );
    /// @brief stops the receive loop, closes the port, and reports that the bus is
    /// closed.
    ~Session();
    Session(const Session &) = delete;
    Session &operator=(const Session &) = delete;

    /// @brief subscribes to the messages that one of selectors selects. When the port
    /// is open, it returns after the port takes their filters.
    /// @param capacity the most messages that the queue of the subscription holds.
    [[nodiscard]] std::unique_ptr<Subscription>
    subscribe(std::vector<Selector> selectors, std::size_t capacity = QUEUE_SIZE);

    /// @brief sends frame on the port, after the sends that the same thread called
    /// before. A send that fails leaves the port open.
    /// @returns the error of Port::write, or the error that Subscription::read returns
    /// while the bus cannot carry frames.
    x::errors::Error send(const Frame &frame, x::telem::TimeSpan timeout);

private:
    friend class Subscription;
    friend class Sessions;

    const Config cfg;
    const synnax::can::bus::Bus bus;
    const std::unique_ptr<common::Holders::Claim> claim;

    /// @brief mu guards the fields below it, and the queues of the subscriptions.
    std::mutex mu;
    /// @brief cv wakes the receive loop and the callers that wait on its state.
    std::condition_variable cv;
    std::vector<Subscription *> subs;
    /// @brief changes counts the changes to the subscriptions, and applied is the
    /// value of changes that the filters of the port hold.
    std::uint64_t changes = 0;
    std::uint64_t applied = 0;
    /// @brief ready is true after the first open of the port succeeds or fails.
    bool ready = false;
    bool open = false;
    bool stopping = false;
    /// @brief err is why the bus cannot carry frames, or NIL while it can.
    x::errors::Error err;
    /// @brief lost counts the frames that the host dropped on the port.
    std::uint64_t lost = 0;

    /// @brief send_mu orders the sends. The receive loop holds it to open or close the
    /// port.
    std::mutex send_mu;
    /// @brief port is the open port, or nullptr. Only the receive loop changes it.
    std::unique_ptr<Port> port;

    /// @brief next_open and backoff time the next open. Only the receive loop uses
    /// them.
    std::chrono::steady_clock::time_point
        next_open = std::chrono::steady_clock::time_point::min();
    x::telem::TimeSpan backoff;

    /// @brief state is the state of the controller at the last read of the open port,
    /// or nothing before its first read. Only the receive loop uses it and the fields
    /// below it.
    std::optional<ErrorState> state;
    /// @brief source is where the times of the frames come from, or nothing before the
    /// first frame of the open port. It stays ADAPTER after the first adapter time,
    /// because some kernel drivers give none to the frames that the port sent.
    std::optional<TimeSource> source;
    AdapterClock clock;
    /// @brief joiner joins the messages that the subscriptions select.
    Joiner joiner;
    /// @brief next_restart is when a bus-off controller restarts next.
    std::chrono::steady_clock::time_point next_restart;
    /// @brief last_restart is when the controller restarted last, or nothing before its
    /// first restart.
    std::optional<std::chrono::steady_clock::time_point> last_restart;
    /// @brief restart_wait is the wait before next_restart.
    x::telem::TimeSpan restart_wait;
    /// @brief restart_err is the error of the last restart.
    x::errors::Error restart_err;
    /// @brief status is the status of the bus, with the counts of the session.
    synnax::can::bus::Status status;
    Reporter reporter;

    std::thread loop;

    /// @brief starts the receive loop, which opens the port with the filters of the
    /// subscriptions.
    void start();
    /// @brief reads the port and gives its frames to the subscriptions until the
    /// session stops.
    void run();
    /// @brief opens the port with the filters of the subscriptions once the backoff
    /// passes.
    void reopen();
    /// @brief sets the filters of the port and the selectors of the joiner when the
    /// subscriptions changed.
    x::errors::Error apply();
    /// @brief restarts a controller that is bus-off once its wait passes.
    /// @returns MISSING_ERROR when the adapter is removed.
    x::errors::Error restart();
    /// @brief gives each frame of batch that has an adapter time its host time.
    void align(Batch &batch);
    /// @brief gives each frame of batch, and each message that its frames completed, to
    /// each subscription that selects it.
    void dispatch(const Batch &batch);
    /// @brief records the health and the counts of batch, and reports them.
    void observe(const Batch &batch);
    /// @brief sets the status and the error of the bus for a controller in state.
    void refresh(ErrorState state);
    /// @brief sets the status of the bus to next, and keeps the counts of the session.
    void describe(synnax::can::bus::Status next);
    /// @brief closes the port if it is open, records err as its error, and schedules
    /// the next open.
    void fail(const x::errors::Error &err);
    /// @returns the union of the selectors of the subscriptions, and the value of
    /// changes that it holds. Requires mu.
    [[nodiscard]] std::pair<std::vector<Selector>, std::uint64_t> selectors() const;
    /// @brief waits until the first open of the port succeeds or fails.
    /// @returns the error of the port while it is closed.
    x::errors::Error wait_ready();
};

/// @brief Sessions holds the session of each CAN bus of an integration, which every
/// task on the bus shares. A session closes when the last task releases it. Each
/// session claims the interface of its bus, so two buses cannot open one interface.
/// It is safe for concurrent use.
class Sessions {
    /// @brief Reports orders the reports of the sessions of one bus.
    struct Reports {
        std::mutex mu;
        /// @brief created counts the sessions of the bus. Requires Sessions::mu.
        std::uint64_t created = 0;
        /// @brief latest is the newest session that reported. Requires mu.
        std::uint64_t latest = 0;
    };

    struct Entry {
        std::weak_ptr<Session> session;
        /// @brief settings is how the session opens its port.
        x::json::json settings;
        std::shared_ptr<Reports> reports = std::make_shared<Reports>();
    };

    Session::Config cfg;
    /// @brief interfaces holds each interface for the bus whose session has it.
    std::shared_ptr<common::Holders> interfaces = std::make_shared<common::Holders>();
    std::mutex mu;
    std::unordered_map<std::string, Entry> entries;

    /// @returns the claim of bus on its interface, or transport::CONFIG_ERROR naming
    /// the bus that has the interface open.
    std::pair<std::unique_ptr<common::Holders::Claim>, x::errors::Error>
    claim(const synnax::can::bus::Bus &bus);

    /// @returns the session of bus, or a new one whose receive loop has not started,
    /// and true when it is new. The errors are those of acquire.
    std::tuple<std::shared_ptr<Session>, bool, x::errors::Error>
    find(const synnax::can::bus::Bus &bus, const Report &report);

    /// @brief starts the receive loop of session when it is new, and waits for the
    /// first open of its port.
    /// @returns the error of an open that reopening cannot fix.
    static x::errors::Error ready(Session &session, bool created);

public:
    /// @param cfg how each session opens and reopens its port.
    explicit Sessions(Session::Config cfg);

    /// @brief returns the session of bus, or creates one and waits for the first open
    /// of its port. An interface that cannot be reached does not fail, since the
    /// session opens it again.
    /// @param report sets the status of bus. A new session uses it until it closes. A
    /// report of a session that comes after a report of a newer session is dropped.
    /// @returns transport::CONFIG_ERROR when another task has bus open with another
    /// adapter, bitrate, CAN FD, or listen-only setting, or when another bus has its
    /// interface open, naming that bus. The error of an open that reopening cannot
    /// fix.
    std::pair<std::shared_ptr<Session>, x::errors::Error>
    acquire(const synnax::can::bus::Bus &bus, const Report &report);

    /// @brief checks that a task on bus can open its interface, as Backend::verify
    /// does, so it never joins the bus.
    /// @returns the errors of Backend::verify, or transport::CONFIG_ERROR when another
    /// bus has the interface open, naming that bus.
    x::errors::Error verify(const synnax::can::bus::Bus &bus);

    /// @brief subscribes to the messages of bus that one of selectors selects, as
    /// acquire and Session::subscribe do. A new session opens its port with their
    /// filters, so the subscription gets each frame from the moment that the port
    /// joins the bus.
    /// @param capacity the most messages that the queue of the subscription holds.
    /// @returns the errors of acquire.
    std::pair<std::unique_ptr<Subscription>, x::errors::Error> subscribe(
        const synnax::can::bus::Bus &bus,
        const Report &report,
        std::vector<Selector> selectors,
        std::size_t capacity = QUEUE_SIZE
    );
};
}
