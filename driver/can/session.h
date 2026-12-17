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
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/holders.h"
#include "driver/can/frame.h"
#include "driver/can/port.h"
#include "driver/transport/connection.h"

namespace driver::can {
/// @brief QUEUE_SIZE is the most frames that a subscription holds. The session drops
/// the frames that come after.
constexpr std::size_t QUEUE_SIZE = 8192;

/// @brief RECEIVE_TIMEOUT is the longest that the receive loop of a session waits on
/// its port before it sets new filters or stops.
const x::telem::TimeSpan RECEIVE_TIMEOUT = 20 * x::telem::MILLISECOND;

class Session;

/// @brief Drops counts the frames that a subscription lost since its last read.
struct Drops {
    /// @brief queue is the number of frames that matched the filters of the
    /// subscription, and that the session dropped because its queue was full.
    std::size_t queue = 0;
    /// @brief host is the number of frames that the host dropped on the port of the
    /// session. They may or may not have matched the filters of the subscription.
    std::size_t host = 0;
};

/// @brief Subscription gets the frames of a session that match its filters, through a
/// queue of its own that holds at most its capacity. It holds the session open until
/// it is destroyed. It is not safe for concurrent use.
class Subscription {
    friend class Session;
    std::shared_ptr<Session> session;
    std::vector<Filter> filters;
    std::size_t capacity;
    /// @brief queue holds the frames that the subscription did not read yet. It
    /// requires the mu of the session, as do dropped, lost, and cv.
    std::deque<Frame> queue;
    /// @brief dropped counts the frames that a full queue dropped since the last read.
    std::size_t dropped = 0;
    /// @brief lost is the count of frames that the host dropped on the session, at the
    /// last read.
    std::uint64_t lost = 0;
    /// @brief cv wakes a read when frames arrive or the port fails.
    std::condition_variable cv;

    Subscription(
        std::shared_ptr<Session> session,
        std::vector<Filter> filters,
        std::size_t capacity
    );

public:
    /// @brief removes the filters of the subscription from the port of its session,
    /// and closes the session when no other task holds it.
    ~Subscription();
    Subscription(const Subscription &) = delete;
    Subscription &operator=(const Subscription &) = delete;

    /// @brief replaces the contents of out with up to max frames of the queue, in the
    /// order they arrived. When the queue is empty, it waits up to timeout for frames.
    /// @returns the frames that the subscription lost since the last read. The error of
    /// the port while the port of the session is closed and the queue is empty: the
    /// error of the read that failed, or of the last open.
    std::pair<Drops, x::errors::Error>
    read(std::vector<Frame> &out, x::telem::TimeSpan timeout, std::size_t max);
};

/// @brief Session is the one open port of a CAN bus, which every task on the bus
/// shares. A receive loop on a thread of its own reads the port and gives each frame to
/// every subscription whose filters match it, and never waits on a subscription. The
/// filters of the port are the union of the filters of the subscriptions. Sends run
/// one at a time, beside the receive loop. When the port fails, the session closes it
/// and opens it again after a backoff. Sessions creates each session. It is safe for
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
        /// @brief now gives the time that times the backoff.
        transport::Clock now = std::chrono::steady_clock::now;
    };

    /// @brief starts the receive loop, which opens the port of bus.
    /// @param claim holds the interface of bus for the session until it is destroyed.
    Session(
        Config cfg,
        synnax::can::bus::Bus bus,
        std::unique_ptr<bus::Holders::Claim> claim
    );
    /// @brief stops the receive loop and closes the port.
    ~Session();
    Session(const Session &) = delete;
    Session &operator=(const Session &) = delete;

    /// @brief subscribes to the frames that match one of filters. When the port is
    /// open, it returns after the port takes the filters.
    /// @param capacity the most frames that the queue of the subscription holds.
    [[nodiscard]] std::unique_ptr<Subscription>
    subscribe(std::vector<Filter> filters, std::size_t capacity = QUEUE_SIZE);

    /// @brief sends frame on the port, after the sends that the same thread called
    /// before. A send that fails leaves the port open.
    /// @returns the error of Port::write, or the error of the port while it is closed.
    x::errors::Error send(const Frame &frame, x::telem::TimeSpan timeout);

private:
    friend class Subscription;
    friend class Sessions;

    const Config cfg;
    const synnax::can::bus::Bus bus;
    const std::unique_ptr<bus::Holders::Claim> claim;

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
    /// @brief err is the error of the port while it is closed.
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

    /// @brief loop runs the receive loop. It is the last member, so it starts after the
    /// others.
    std::thread loop;

    /// @brief reads the port and gives its frames to the subscriptions until the
    /// session stops.
    void run();
    /// @brief opens the port and sets its filters once the backoff passes.
    void reopen();
    /// @brief sets the filters of the port when the subscriptions changed.
    x::errors::Error apply();
    /// @brief gives each frame of batch to each subscription whose filters match it.
    void dispatch(const Batch &batch);
    /// @brief closes the open port after it failed with err.
    void fail(const x::errors::Error &err);
    /// @brief records err as the error of the closed port, and schedules the next
    /// open.
    void failed(const x::errors::Error &err);
    /// @returns the union of the filters of the subscriptions, and the value of
    /// changes that it holds. Requires mu.
    [[nodiscard]] std::pair<std::vector<Filter>, std::uint64_t> filters() const;
    /// @brief waits until the first open of the port succeeds or fails.
    /// @returns the error of the port while it is closed.
    x::errors::Error wait_ready();
};

/// @brief Sessions holds the session of each CAN bus of an integration, which every
/// task on the bus shares. A session closes when the last task releases it. Each
/// session claims the interface of its bus, so two buses cannot open one interface.
/// It is safe for concurrent use.
class Sessions {
    struct Entry {
        std::weak_ptr<Session> session;
        /// @brief settings is how the session opens its port.
        x::json::json settings;
    };

    Session::Config cfg;
    /// @brief interfaces holds each interface for the bus whose session has it.
    std::shared_ptr<bus::Holders> interfaces = std::make_shared<bus::Holders>();
    std::mutex mu;
    std::unordered_map<std::string, Entry> entries;

public:
    /// @param cfg how each session opens and reopens its port.
    explicit Sessions(Session::Config cfg);

    /// @brief returns the session of bus, or creates one and waits for the first open
    /// of its port. An interface that cannot be reached does not fail, since the
    /// session opens it again.
    /// @returns transport::CONFIG_ERROR when another task has bus open with another
    /// adapter, bitrate, CAN FD, or listen-only setting, or when another bus has its
    /// interface open, naming that bus. The error of an open that reopening cannot
    /// fix.
    std::pair<std::shared_ptr<Session>, x::errors::Error>
    acquire(const synnax::can::bus::Bus &bus);
};
}
