// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <bit>
#include <cassert>
#include <cmath>
#include <condition_variable>
#include <cstddef>
#include <format>
#include <utility>

#include "absl/log/log.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

namespace x::breaker {
/// @brief tells the breaker to retry infinitely.
constexpr int RETRY_INFINITELY = -1;

/// @brief struct for configuring a breaker.
struct Config {
    /// @brief the name of the breaker.
    std::string name;
    /// @brief the interval that will be used by the breaker on the first trigger. This
    /// interval will be scaled on each successive retry based on the value of scale.
    telem::TimeSpan base_interval = 1 * telem::SECOND;
    /// @brief sets the maximum number of retries before the wait() method returns
    /// false.
    int max_retries = 50;
    /// @brief sets the rate at which the base_interval will scale on each successive
    /// call to wait(). Do not set this factor lower than 1.
    float scale = 1.1f;
    /// @brief the maximum amount of time to wait for a retry.
    telem::TimeSpan max_interval = 1 * telem::MINUTE;
    /// @brief logs only the retries that SparseLog picks. For a short interval and a
    /// failure that can last for days.
    bool sparse_logs = false;

    /// @brief returns the wait before the retry that follows the given number of
    /// failures: base_interval after the first, then scale times as long after each
    /// next one, at most max_interval.
    [[nodiscard]] telem::TimeSpan interval(const size_t failures) const {
        if (failures <= 1) return this->base_interval;
        const auto scaled = static_cast<double>(this->base_interval.nanoseconds()) *
                            std::pow(static_cast<double>(this->scale), failures - 1);
        if (scaled >= static_cast<double>(this->max_interval.nanoseconds()))
            return this->max_interval;
        return telem::TimeSpan(static_cast<int64_t>(scaled));
    }

    [[nodiscard]] Config child(const std::string &name) const {
        return Config{
            this->name + "." + name,
            base_interval,
            max_retries,
            scale,
            max_interval,
            sparse_logs
        };
    }
};

/// @brief picks which failures in a row to log, so that a failure that lasts for days
/// does not fill the log: failures 1, 2, 4, 8, and so on, and each one whose error has
/// another type than the last one. Not safe for concurrent use.
class SparseLog {
    /// @brief the type of the error of the last failure.
    std::string last_type;

public:
    /// @brief call it for each failure, logged or not.
    /// @param failure the number of the failure in its row, from 1.
    /// @param type the type of its error.
    /// @returns whether to log the failure.
    [[nodiscard]] bool should_log(const size_t failure, const std::string &type) {
        const bool changed = std::exchange(this->last_type, type) != type;
        return changed || std::has_single_bit(failure);
    }
};

/// @brief implements a general purpose circuit breaker that allows for retry at a
/// scaled interval, with a set number of maximum retries before giving up.
/// @see breaker::Config for information on configuring the breaker.
class Breaker {
    Config config;
    /// @brief the current number of retries. Guarded by mu.
    size_t retries;
    /// @brief the current number of unlimited retries. Guarded by mu.
    size_t unlimited_retries = 0;
    /// @brief picks the retries to log when sparse_logs is set. Guarded by mu.
    SparseLog sparse_log;
    std::atomic<bool> is_running;
    /// @brief a condition variable used to notify the breaker to shut down immediately.
    std::condition_variable shutdown_cv;
    /// @brief protects the retry state and the condition variable.
    mutable std::mutex mu;

    /// @brief requires mu to be held. @see next_retry().
    [[nodiscard]] std::string next_retry_locked() const {
        const auto next = this->retries + 1;
        if (this->config.max_retries != RETRY_INFINITELY &&
            std::cmp_greater(next, this->config.max_retries))
            return "";
        return std::format(
            "retry {}/{} in {:.1f} s",
            next,
            this->config.max_retries == RETRY_INFINITELY
                ? std::string("∞")
                : std::to_string(this->config.max_retries),
            this->config.interval(next).seconds()
        );
    }

    /// @brief requires mu to be held. Describes the next call to wait_unlimited().
    [[nodiscard]] std::string next_unlimited_retry_locked() const {
        const auto next = this->unlimited_retries + 1;
        return std::format(
            "retry {} in {:.1f} s",
            next,
            this->config.interval(next).seconds()
        );
    }

    /// @brief requires mu to be held. @see reset().
    void reset_locked() {
        this->retries = 0;
        this->unlimited_retries = 0;
    }

    bool
    trigger(const std::string &message, const std::string &type, const bool limited) {
        std::unique_lock lock(this->mu);
        if (!this->running()) {
            LOG(ERROR) << "[" << this->config.name << "] breaker not started. Exiting.";
            return false;
        }
        const auto next = limited ? this->next_retry_locked()
                                  : this->next_unlimited_retry_locked();
        if (next.empty()) {
            LOG(ERROR) << "[" << this->config.name
                       << "] exceeded the maximum retry count of "
                       << this->config.max_retries << ". Exiting. Error: " << message
                       << ".";
            this->reset_locked();
            return false;
        }
        auto &count = limited ? this->retries : this->unlimited_retries;
        count++;
        if (!this->config.sparse_logs || this->sparse_log.should_log(count, type))
            LOG(ERROR) << "[" << this->config.name << "] " << next
                       << ". Error: " << message;
        if (this->shutdown_cv.wait_for(
                lock,
                this->config.interval(count).chrono(),
                [this] { return !this->running(); }
            )) {
            LOG(INFO) << "[" << this->config.name << "] is shutting down. Exiting.";
            this->reset_locked();
            return false;
        }
        return true;
    }

public:
    explicit Breaker(Config config):
        config(std::move(config)), retries(0), is_running(false) {}

    Breaker():
        Breaker(
            Config{
                "default",
                telem::TimeSpan(1 * telem::SECOND),
                10,
                1.1f,
                telem::TimeSpan(1 * telem::MINUTE)
            }
        ) {}

    ~Breaker() {
        if (!this->running()) return;
        // Never log here: destructors can run after the logging machinery is torn down.
        std::cerr << "breaker " << this->config.name
                  << " was not stopped before destruction" << std::endl;
        assert(false && "breaker was not stopped before destruction");
    }

    /// @brief marks the breaker as stopped.
    bool mark_stopped() { return this->is_running.exchange(false); }

    /// @brief triggers the breaker. If the maximum number of retries has been exceeded,
    /// immediately returns false. Otherwise, sleeps the current thread for the current
    /// retry interval and returns true. Also Logs information about the breaker
    /// trigger.
    bool wait() { return wait(""); }

    /// @brief triggers the breaker and logs the provided error as its message.
    /// @see wait() for more information.
    bool wait(const errors::Error &err) {
        return this->trigger(err.message(), err.type(), true);
    }

    /// @brief triggers the breaker. If the maximum number of retries has been exceeded,
    /// immediately returns false. Otherwise, sleeps the current thread for the current
    /// retry interval and returns true.
    /// @param message a message to inject additional information into the logs about
    /// what error occurred to trigger the breaker.
    bool wait(const std::string &message) { return this->trigger(message, "", true); }

    /// @brief triggers the breaker like wait(), but never exceeds the maximum retry
    /// count. Use it for a failure that has no limit on how long it may last, such as
    /// an unreachable Core. Its retries count and back off apart from those of wait(),
    /// so they never use up the retry limit of wait().
    /// @returns false only if the breaker is not running or stops during the wait.
    bool wait_unlimited(const errors::Error &err) {
        return this->trigger(err.message(), err.type(), false);
    }

    /// @brief waits for the given time duration. If the breaker stopped before the
    /// specified time, the method will return immediately to ensure graceful exit of
    /// objects using the breaker.
    /// @param time the time to wait (supports multiple time units).
    void wait_for(const telem::TimeSpan &time) { this->wait_for(time.chrono()); }

    /// @brief waits for the given time duration. If the breaker stopped before the
    /// specified time, the method will return immediately to ensure graceful exit of
    /// objects using the breaker.
    /// @note this implementation is not efficient, as it relies on a condition
    /// variable to wake up the thread. Use it for longer sleeps that a shutdown may
    /// need to interrupt.
    /// @param time the time to wait for in nanoseconds.
    void wait_for(const std::chrono::nanoseconds &time) {
        std::unique_lock lock(this->mu);
        this->shutdown_cv.wait_for(lock, time, [this] { return !this->running(); });
    }

    /// @brief starts the breaker, using it as a signaling mechanism for a thread to
    /// operate. A breaker that is started must be stopped before it is destroyed.
    /// @returns true if the breaker was not already started, and false if it was.
    bool start() { return !this->is_running.exchange(true); }

    /// @brief shuts down the breaker, preventing any further retries.
    /// @returns true if the breaker was running and is now stopped, and false if it was
    /// already stopped.
    bool stop() {
        if (!this->mark_stopped()) return false;
        std::lock_guard lock(this->mu);
        this->shutdown_cv.notify_all();
        return true;
    }

    /// @brief returns the number of times wait() has been called since the last reset.
    [[nodiscard]] size_t retry_count() const {
        std::lock_guard lock(this->mu);
        return this->retries;
    }

    /// @brief describes the next call to wait(), such as "retry 3/50 in 1.2 s". Returns
    /// an empty string when that call exceeds the maximum retry count.
    [[nodiscard]] std::string next_retry() const {
        std::lock_guard lock(this->mu);
        return this->next_retry_locked();
    }

    /// @brief returns true if the breaker is currently running (i.e. start() has been
    /// called, but stop() has not been called yet.
    [[nodiscard]] bool running() const { return this->is_running; }

    /// @brief resets the retry count and the retry interval of wait_unlimited(), and
    /// keeps those of wait(). Call it once the failure that wait_unlimited() waits out
    /// has cleared.
    void reset_unlimited() {
        std::lock_guard lock(this->mu);
        this->unlimited_retries = 0;
    }

    /// @brief resets the retry count and the retry interval on the breaker. Call it
    /// after a request that triggered the breaker succeeds.
    void reset() {
        std::lock_guard lock(this->mu);
        this->reset_locked();
    }
};

inline Config default_config(const std::string &name) {
    return Config{.name = name};
}
}
