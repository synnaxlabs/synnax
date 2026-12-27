// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <deque>
#include <functional>
#include <future>
#include <optional>
#include <tuple>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/time_span.h"

/// @brief measures how long the messages of a stream were on their way. The Core has
/// the same rule for its side in core/pkg/transport/grpc/framer/link.
namespace synnax::framer::link {
/// @brief a message, or the error that ended the stream.
template<typename M>
struct Arrival {
    M msg;
    x::errors::Error err;
    /// @brief the uptime of this host when the message arrived.
    x::telem::TimeSpan at = x::telem::TimeSpan(0);
    /// @brief the uptime of this host when the sender sent the message. Zero when the
    /// sender did not tell.
    x::telem::TimeSpan sent = x::telem::TimeSpan(0);
};

/// @brief configures a Receiver. Every function is required.
template<typename M>
struct Config {
    /// @brief returns the next message of the stream, and blocks until it arrives. Once
    /// the stream has ended, each call returns its error.
    std::function<std::pair<M, x::errors::Error>()> receive;
    /// @brief asks the sender for an echo message with its uptime at once.
    std::function<void()> request_echo;
    /// @brief ends the stream, so that a blocked receive returns.
    std::function<void()> cancel;
    /// @brief the uptime of this host.
    std::function<x::telem::TimeSpan()> uptime;
    /// @brief true if the sender answers request_echo. If false, each message counts
    /// from its arrival, and none is held.
    bool answers_echoes = false;
    /// @brief the least delay that the receiver looks into. It does not report a
    /// shorter one.
    x::telem::TimeSpan min_delay = x::telem::SECOND;
    /// @brief the longest time that the receiver holds a message.
    x::telem::TimeSpan max_hold = 2 * x::telem::SECOND;
    /// @brief the most messages that the receiver holds. When one more comes, it
    /// returns the oldest with the delay that the others prove.
    std::size_t max_held = 4096;
    /// @brief waits for next until deadline.
    /// @returns whether next is ready.
    std::function<bool(
        const std::future<Arrival<M>> &next,
        std::chrono::steady_clock::time_point deadline
    )>
        wait = [](const auto &next, const auto deadline) {
            return next.wait_until(deadline) == std::future_status::ready;
        };
};

/// @brief receives the messages of a stream in order, each with the time that the
/// sender sent it. It never compares the clocks of the two hosts.
///
/// A message that took much longer than the fastest one before was late, or the clock
/// of the sender stopped, as in a paused virtual machine. To tell, the receiver holds
/// the message and those after it until an echo arrives. When the sender sent a later
/// message S after this one by its own clock, and it arrived R after this one, this one
/// took at least S-R. A stopped clock only makes S smaller, so the delay is never too
/// high. It is too low when no later message arrives fast before max_hold.
///
/// M has sent() and echo(), as grpc::framer::StreamerResponse does.
///
/// @note a receiver is not safe for concurrent use.
template<typename M>
class Receiver {
    Config<M> cfg;
    /// @brief the smallest difference of the two clocks since the last hold.
    std::optional<x::telem::TimeSpan> fastest;
    /// @brief true while the sender has not answered an echo request.
    bool asked = false;
    /// @brief the messages to return before the next one of the stream.
    std::deque<Arrival<M>> held;
    /// @brief ends the open hold. Unset when none is open.
    std::optional<std::chrono::steady_clock::time_point> deadline;
    /// @brief a receive that a hold did not wait for.
    std::future<Arrival<M>> next;

    [[nodiscard]] Arrival<M> read() const {
        Arrival<M> a;
        std::tie(a.msg, a.err) = this->cfg.receive();
        if (!a.err && a.msg.sent() != 0) a.at = this->cfg.uptime();
        return a;
    }

    /// @returns true if a is an echo, and records it.
    bool take(const Arrival<M> &a) {
        const bool echo = !a.err && a.msg.echo();
        if (echo) this->asked = false;
        return echo;
    }

    static bool timed(const Arrival<M> &a) { return !a.err && a.msg.sent() != 0; }

    static x::telem::TimeSpan offset(const Arrival<M> &a) {
        return a.at - x::telem::TimeSpan(a.msg.sent());
    }

    /// @brief receives one more message into the open hold. An echo, an error, or the
    /// deadline ends the hold.
    void hold() {
        if (!this->next.valid())
            this->next = std::async(std::launch::async, [this] {
                return this->read();
            });
        if (this->cfg.wait(this->next, *this->deadline)) {
            this->held.push_back(this->next.get());
            if (!this->held.back().err && !this->take(this->held.back())) return;
        }
        this->deadline.reset();
        this->prove();
    }

    /// @brief sets when the sender sent each held message, from the delay that the
    /// messages after it prove. The fastest of those gives the best bound. The messages
    /// before the hold no longer count, since the clock of the sender can have stopped
    /// after them.
    void prove() {
        this->fastest.reset();
        for (auto it = this->held.rbegin(); it != this->held.rend(); ++it) {
            if (!timed(*it)) continue;
            this->observe(*it);
            it->sent = x::telem::TimeSpan(it->msg.sent()) + *this->fastest;
        }
    }

    /// @returns how much longer a took than the fastest message since the last hold.
    x::telem::TimeSpan observe(const Arrival<M> &a) {
        this->fastest = std::min(this->fastest.value_or(offset(a)), offset(a));
        return offset(a) - *this->fastest;
    }

public:
    /// @param cfg the configuration.
    /// @param first the message that opened the stream, which sets the usual delay when
    /// it holds the time that the sender sent it.
    Receiver(Config<M> cfg, const M &first): cfg(std::move(cfg)) {
        Arrival<M> a;
        a.msg = first;
        if (!timed(a)) return;
        a.at = this->cfg.uptime();
        this->observe(a);
    }

    Receiver(const Receiver &) = delete;
    Receiver &operator=(const Receiver &) = delete;

    ~Receiver() {
        // The future waits for its receive.
        if (this->next.valid()) this->cfg.cancel();
    }

    /// @returns the next message that is not an echo, or the error of the stream.
    Arrival<M> receive() {
        while (true) {
            if (this->deadline.has_value() && this->held.size() < this->cfg.max_held) {
                this->hold();
                continue;
            }
            if (!this->held.empty()) {
                if (this->deadline.has_value()) this->prove();
                auto a = std::move(this->held.front());
                this->held.pop_front();
                if (!a.err && a.msg.echo()) continue;
                return a;
            }
            auto a = this->next.valid() ? this->next.get() : this->read();
            const bool echo = this->take(a);
            a.sent = a.at;
            if (!this->cfg.answers_echoes || !timed(a)) return a;
            const bool late = this->observe(a) >= this->cfg.min_delay;
            if (echo) continue;
            if (!late) return a;
            if (this->asked) {
                this->fastest = offset(a);
                return a;
            }
            this->asked = true;
            this->held.push_back(std::move(a));
            this->cfg.request_echo();
            this->deadline = std::chrono::steady_clock::now() +
                             this->cfg.max_hold.chrono();
        }
    }

    /// @brief drops each message until the stream ends.
    /// @returns the error of the stream.
    x::errors::Error drain() {
        if (this->next.valid())
            if (const auto a = this->next.get(); a.err) return a.err;
        while (true)
            if (const auto [_, err] = this->cfg.receive(); err) return err;
    }
};
}
