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
#include <cerrno>
#include <string>
#include <system_error>

#include "absl/log/log.h"
#include <sys/event.h>
#include <sys/time.h>
#include <sys/types.h>
#include <unistd.h>

#include "x/cpp/errors/errors.h"
#include "x/cpp/loop/loop.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/thread/rt/rt.h"

#include "arc/cpp/runtime/loop/loop.h"

namespace arc::runtime::loop {

static constexpr uintptr_t USER_EVENT_IDENT = 1;
static constexpr uintptr_t DEADLINE_EVENT_IDENT = 2;

/// @brief applies a timer change to a kqueue with the OS call.
struct KqueueArm {
    /// @brief applies kev to the kqueue kq. Returns 0, or -1 with errno set.
    static int set(const int kq, const struct kevent &kev) {
        return kevent(kq, &kev, 1, nullptr, 0, nullptr);
    }
};

/// @brief the loop of macOS, built on kqueue. Arm sets the deadline timer.
template<typename Arm = KqueueArm>
class Darwin final : public Loop {
public:
    explicit Darwin(
        Config config,
        std::shared_ptr<x::thread::rt::Handle> rt_handle = nullptr,
        Arm arm = Arm{}
    ):
        config(config), rt_handle(std::move(rt_handle)), arm(arm) {}

    Darwin(const Darwin &) = delete;
    Darwin &operator=(const Darwin &) = delete;

    ~Darwin() override { this->close_fds(); }

    WakeReason wait(
        x::breaker::Breaker &breaker,
        x::telem::TimeSpan max_timeout = x::telem::TimeSpan(0),
        x::telem::TimeSpan span = x::telem::TimeSpan::max()
    ) override {
        if (this->kqueue_fd == -1) return WakeReason::Shutdown;

        switch (this->config.mode) {
            case ExecutionMode::AUTO:
                if (span < timing::HYBRID_THRESHOLD)
                    return this->hybrid_wait(breaker, max_timeout);
                return this->event_driven_wait(breaker, max_timeout);
            case ExecutionMode::EVENT_DRIVEN:
                return this->event_driven_wait(breaker, max_timeout);
            case ExecutionMode::BUSY_WAIT:
                return this->busy_wait(breaker, max_timeout);
            case ExecutionMode::HIGH_RATE:
                return this->high_rate_wait(breaker, max_timeout);
            case ExecutionMode::HYBRID:
            case ExecutionMode::RT_EVENT:
                return this->hybrid_wait(breaker, max_timeout);
        }
        return WakeReason::Shutdown;
    }

    x::errors::Error start() override {
        // Each start runs on a new thread.
        if (!this->rt_handle) {
            x::thread::rt::apply_config(this->config.rt());
        } else {
            this->rt_handle->apply();
        }
        if (this->kqueue_fd != -1) return x::errors::NIL;

        this->kqueue_fd = kqueue();
        if (this->kqueue_fd == -1)
            return this->fail_start(
                x::errors::Error(
                    x::errors::INTERNAL,
                    "Failed to create kqueue: " + std::generic_category().message(errno)
                )
            );

        // Register user event filter for data notifications
        struct kevent kev{};
        EV_SET(&kev, USER_EVENT_IDENT, EVFILT_USER, EV_ADD | EV_CLEAR, 0, 0, nullptr);
        if (kevent(this->kqueue_fd, &kev, 1, nullptr, 0, nullptr) == -1)
            return this->fail_start(
                x::errors::Error(
                    x::errors::INTERNAL,
                    "Failed to register user event: " +
                        std::generic_category().message(errno)
                )
            );
        return x::errors::NIL;
    }

    void wake() override {
        if (this->kqueue_fd == -1) return;
        struct kevent kev{};
        EV_SET(&kev, USER_EVENT_IDENT, EVFILT_USER, 0, NOTE_TRIGGER, 0, nullptr);
        kevent(this->kqueue_fd, &kev, 1, nullptr, 0, nullptr);
    }

    bool watch(x::notify::Notifier &notifier) override {
        const int fd = notifier.fd();
        if (fd == -1 || this->kqueue_fd == -1) return false;

        struct kevent kev{};
        EV_SET(&kev, fd, EVFILT_READ, EV_ADD | EV_CLEAR, 0, 0, nullptr);

        if (kevent(this->kqueue_fd, &kev, 1, nullptr, 0, nullptr) == -1) {
            LOG(ERROR) << "[arc.loop] Failed to watch notifier fd " << fd << ": "
                       << std::generic_category().message(errno);
            return false;
        }

        return true;
    }

private:
    /// @brief closes and clears the descriptors that start opened, so a later start
    /// opens them again. Returns err.
    x::errors::Error fail_start(const x::errors::Error &err) {
        this->close_fds();
        return err;
    }

    void close_fds() {
        if (this->kqueue_fd != -1) {
            close(this->kqueue_fd);
            this->kqueue_fd = -1;
        }
    }

    /// @brief BUSY_WAIT: Non-blocking kqueue poll in tight loop.
    WakeReason busy_wait(
        const x::breaker::Breaker &breaker,
        const x::telem::TimeSpan max_timeout
    ) {
        const auto sw = x::telem::Stopwatch();
        constexpr timespec timeout = {0, 0};
        struct kevent events[8];

        while (breaker.running()) {
            const int n = kevent(this->kqueue_fd, nullptr, 0, events, 8, &timeout);
            if (n > 0) return this->classify_events(events, n);
            if (n == -1 && errno != EINTR && errno != EBADF) {
                LOG(ERROR) << "[arc.loop] kevent error: "
                           << std::generic_category().message(errno);
                return WakeReason::Shutdown;
            }
            if (max_timeout.nanoseconds() > 0 && sw.elapsed() >= max_timeout)
                return WakeReason::Timer;
        }
        return WakeReason::Shutdown;
    }

    /// @brief HIGH_RATE: Precise software sleep to the interval or the deadline,
    /// whichever is first, or until the breaker stops. Then a non-blocking kqueue
    /// drain.
    WakeReason high_rate_wait(
        const x::breaker::Breaker &breaker,
        const x::telem::TimeSpan max_timeout
    ) {
        const auto span = high_rate_span(this->config, max_timeout);
        if (!this->sleeper.precise_sleep(span, breaker)) return WakeReason::Shutdown;
        constexpr timespec timeout = {0, 0};
        struct kevent events[8];
        kevent(this->kqueue_fd, nullptr, 0, events, 8, &timeout);
        return WakeReason::Timer;
    }

    /// @brief HYBRID: Spin for configured duration, then block with timeout. It deletes
    /// a timer that an earlier event-driven wait armed, so that it does not wake this
    /// wait.
    WakeReason hybrid_wait(
        const x::breaker::Breaker &breaker,
        const x::telem::TimeSpan max_timeout
    ) {
        this->arm_deadline(x::telem::TimeSpan(0));
        const auto sw = x::telem::Stopwatch();
        struct timespec timeout = {0, 0};
        struct kevent events[8];
        auto spin = this->config.spin_duration;
        if (max_timeout.nanoseconds() > 0) spin = std::min(spin, max_timeout);
        while (sw.elapsed() < spin) {
            if (!breaker.running()) return WakeReason::Shutdown;
            const int n = kevent(this->kqueue_fd, nullptr, 0, events, 8, &timeout);
            if (n > 0) return this->classify_events(events, n);
        }
        if (max_timeout.nanoseconds() > 0)
            return this->deadline_wait(breaker, sw, max_timeout);
        timeout = ns_to_timespec(timing::HYBRID_BLOCK_TIMEOUT.nanoseconds());
        const int n = kevent(this->kqueue_fd, nullptr, 0, events, 8, &timeout);
        if (n > 0) return this->classify_events(events, n);
        return WakeReason::Timeout;
    }

    /// @brief EVENT_DRIVEN: blocks until an event or the deadline, with no spin.
    WakeReason event_driven_wait(
        const x::breaker::Breaker &breaker,
        const x::telem::TimeSpan max_timeout
    ) {
        const bool armed = this->arm_deadline(max_timeout);
        if (!armed && max_timeout.nanoseconds() > 0)
            return this->busy_wait(breaker, max_timeout);
        const auto timeout = ns_to_timespec(timing::EVENT_DRIVEN_TIMEOUT.nanoseconds());
        struct kevent events[8];
        const int n = kevent(
            this->kqueue_fd,
            nullptr,
            0,
            events,
            8,
            armed ? nullptr : &timeout
        );
        if (n == 0) return WakeReason::Timeout;
        return this->wake_reason(events, n);
    }

    /// @brief arms a one-shot timer for max_timeout and returns true. NOTE_CRITICAL
    /// removes the slack that the kernel adds to group timers, which is up to 1 ms.
    /// With no deadline, it deletes a pending timer so that it does not wake the loop,
    /// and returns false. A re-arm drops a fire that was not read.
    bool arm_deadline(const x::telem::TimeSpan max_timeout) {
        const bool deadline = max_timeout.nanoseconds() > 0;
        if (!deadline && !this->deadline_armed) return false;
        struct kevent kev{};
        EV_SET(
            &kev,
            DEADLINE_EVENT_IDENT,
            EVFILT_TIMER,
            deadline ? EV_ADD | EV_ONESHOT : EV_DELETE,
            NOTE_NSECONDS | NOTE_CRITICAL,
            deadline ? max_timeout.nanoseconds() : 0,
            nullptr
        );
        if (this->arm.set(this->kqueue_fd, kev) == -1) {
            report_arm_failure(
                this->arm_failed,
                std::generic_category().message(errno)
            );
            this->deadline_armed = false;
            return false;
        }
        this->deadline_armed = deadline;
        return deadline;
    }

    /// @brief HYBRID: blocks until the spin span ahead of deadline, then spins to it.
    /// The deadline counts from the start of sw. When the timer does not arm, it spins
    /// the whole wait.
    WakeReason deadline_wait(
        const x::breaker::Breaker &breaker,
        const x::telem::Stopwatch &sw,
        const x::telem::TimeSpan deadline
    ) {
        struct kevent events[8];
        const auto block = deadline - sw.elapsed() - timing::DARWIN_DEADLINE_SPIN;
        // A kevent timeout gets timer slack that can pass the deadline. The
        // NOTE_CRITICAL timer of arm_deadline gets none.
        if (block.nanoseconds() > 0 && this->arm_deadline(block)) {
            const int n = kevent(this->kqueue_fd, nullptr, 0, events, 8, nullptr);
            if (n < 0) return this->wake_reason(events, n);
            // The block timer fires ahead of the deadline, so it is not a Timer wake.
            int others = 0;
            for (int i = 0; i < n; i++)
                if (events[i].filter == EVFILT_TIMER &&
                    events[i].ident == DEADLINE_EVENT_IDENT)
                    this->deadline_armed = false;
                else
                    events[others++] = events[i];
            if (others > 0) return this->classify_events(events, others);
        }
        // A zero-timeout kevent sleeps about 12 us, so this spin uses about 11% CPU and
        // ends within 12 us of the deadline.
        constexpr timespec poll = {0, 0};
        while (sw.elapsed() < deadline) {
            if (!breaker.running()) return WakeReason::Shutdown;
            const int n = kevent(this->kqueue_fd, nullptr, 0, events, 8, &poll);
            if (n != 0) return this->wake_reason(events, n);
        }
        return WakeReason::Timer;
    }

    /// @brief returns the wake reason of a kevent call that returned n != 0. An
    /// error logs and returns Shutdown.
    WakeReason wake_reason(struct kevent *events, const int n) {
        if (n > 0) return this->classify_events(events, n);
        if (errno != EINTR)
            LOG(ERROR) << "[arc.loop] kevent error: "
                       << std::generic_category().message(errno);
        return WakeReason::Shutdown;
    }

    /// @brief Classifies kqueue events to determine wake reason.
    WakeReason classify_events(struct kevent *events, const int n) {
        bool timer_fired = false;
        bool input_fired = false;
        for (int i = 0; i < n; i++) {
            if (events[i].filter == EVFILT_TIMER) {
                timer_fired = true;
                if (events[i].ident == DEADLINE_EVENT_IDENT)
                    this->deadline_armed = false;
            } else if (events[i].filter == EVFILT_READ)
                input_fired = true;
            // EVFILT_USER fires when wake() is called - falls through to Shutdown
        }
        if (timer_fired) return WakeReason::Timer;
        if (input_fired) return WakeReason::Input;
        return WakeReason::Shutdown;
    }

    static constexpr timespec ns_to_timespec(const int64_t ns) {
        return {ns / 1'000'000'000, ns % 1'000'000'000};
    }

    Config config;
    std::shared_ptr<x::thread::rt::Handle> rt_handle;
    /// @brief sets the deadline timer.
    Arm arm;
    /// @brief atomic, as wake reads it from another thread while start sets it.
    std::atomic<int> kqueue_fd = -1;
    bool deadline_armed = false;
    bool arm_failed = false;
    x::loop::Timer sleeper;
};
}
