// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <mutex>
#include <string>
#include <thread>

#include "absl/log/log.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/thread/thread.h"

namespace driver::pipeline {
class Base {
    /// @brief the primary thread that runs the pipeline.
    std::thread thread;
    /// @brief guards thread while start() assigns it, as the new thread can read it in
    /// stop() before the assignment completes.
    std::mutex thread_mu;
    /// @brief serializes joins of thread, as two stops can run at once.
    std::mutex join_mu;
    /// @brief the name to assign to the pipeline thread.
    std::string thread_name;
    /// @brief guards opening, so that stop cancels an open that start_open began.
    std::mutex open_mu;
    /// @brief the canceler of the open in progress, or null between opens.
    std::shared_ptr<freighter::Canceler> opening;

    void join() {
        std::lock_guard lock(this->join_mu);
        if (this->thread.joinable()) this->thread.join();
    }

    void run_internal() {
        if (!this->thread_name.empty()) x::thread::set_name(this->thread_name.c_str());
        try {
            this->run();
        } catch (const std::exception &e) {
            LOG(ERROR) << "[pipeline] unhandled exception: " << e.what();
            this->stopped_with_err(x::errors::Error(x::errors::INTERNAL, e.what()));
        } catch (...) {
            LOG(ERROR) << "[pipeline] unhandled unknown exception";
            this->stopped_with_err(
                x::errors::Error(x::errors::INTERNAL, "unknown exception")
            );
        }
        // A breaker left running makes start() a permanent no-op.
        this->breaker.stop();
    }

protected:
    /// @brief a breaker for managing the lifecycle of the pipeline thread.
    x::breaker::Breaker breaker;
    /// @brief when the current wait for the Core began, or zero when not waiting.
    x::telem::TimeStamp waiting_since = x::telem::TimeStamp(0);

    explicit Base(
        const x::breaker::Config &breaker_config,
        std::string thread_name = ""
    ):
        thread_name(std::move(thread_name)), breaker(breaker_config) {}

    /// @brief backs off after a request to the Core fails with err. Waits with no
    /// retry limit for a transient error, and for an interrupted one when resendable.
    /// @param resendable whether the retry is safe to send twice. A streamer reopen is,
    /// but an acquisition pipeline writes the failed frame again.
    /// @returns true if the pipeline should retry, false if it should stop.
    bool wait_for_core(const x::errors::Error &err, const bool resendable = false) {
        const auto kind = synnax::errors::classify(err);
        const bool retries = kind == synnax::errors::Kind::TRANSIENT ||
                             (resendable && kind == synnax::errors::Kind::INTERRUPTED);
        if (!retries) return false;
        const auto now = x::telem::TimeStamp::now();
        if (this->waiting_since == x::telem::TimeStamp(0)) this->waiting_since = now;
        this->waiting(err, now - this->waiting_since);
        return this->breaker.wait_unlimited(err);
    }

    /// @brief returns the canceler for one open. A stop cancels it until end_open runs,
    /// and it starts cancelled when the pipeline already stopped.
    std::shared_ptr<freighter::Canceler> start_open() {
        std::lock_guard lock(this->open_mu);
        this->opening = std::make_shared<freighter::Canceler>();
        if (!this->breaker.running()) this->opening->cancel();
        return this->opening;
    }

    /// @brief ends the open that start_open began.
    /// @returns true if a stop cancelled the open.
    bool end_open() {
        std::lock_guard lock(this->open_mu);
        const auto cancelled = this->opening->is_cancelled();
        this->opening.reset();
        return cancelled;
    }

    /// @brief records that a request to the Core succeeded, ending any wait.
    void reached_core() {
        this->breaker.reset_unlimited();
        this->waiting_since = x::telem::TimeStamp(0);
    }

    /// @brief called by wait_for_core before each wait. waited is how long the
    /// pipeline has waited since it last reached the Core.
    virtual void
    waiting(const x::errors::Error &err, const x::telem::TimeSpan &waited) {}

    /// @brief unblocks a pipeline thread that waits in a call the breaker cannot wake,
    /// such as a hardware read. Called by a stop() from another thread that stops the
    /// breaker, before it joins the pipeline thread.
    virtual void interrupt() {}

public:
    virtual ~Base() = default;

    /// @brief the main run loop for the pipeline.
    virtual void run() = 0;

    /// @brief reports an error that stopped the pipeline, such as an exception thrown
    /// by run().
    virtual void stopped_with_err(const x::errors::Error &err) = 0;

    /// @brief starts the pipeline. This method is idempotent.
    /// @returns true if this is the first call to start() ever or the first call to
    /// start() since the pipeline was last stopped.
    /// @returns false otherwise.
    virtual bool start() {
        if (!this->breaker.running()) this->join();
        if (!this->breaker.start()) return false;
        std::lock_guard lock(this->thread_mu);
        this->thread = std::thread(&Base::run_internal, this);
        return true;
    }

    /// @brief stops the pipeline. This method is idempotent.
    /// @returns true if this is the first call to stop() since the last call to
    /// start().
    /// @returns false if this is an N+1 call to stop() since the last call to
    /// start().
    /// @details this function is safe to call from within the pipeline operation thread
    /// itself. If done so, the pipeline breaker will be stopped, but the thread will
    /// not be joined. If calling stop() from within the pipeline itself, it's important
    /// that stop() be called again before the pipeline is destructed to properly join
    /// the thread.
    virtual bool stop() {
        const auto stopped = this->breaker.stop();
        {
            std::lock_guard lock(this->thread_mu);
            if (this->thread.get_id() == std::this_thread::get_id() ||
                !this->thread.joinable())
                return stopped;
        }
        if (stopped) {
            {
                std::lock_guard lock(this->open_mu);
                if (this->opening != nullptr) this->opening->cancel();
            }
            this->interrupt();
        }
        this->join();
        return stopped;
    }

    /// @brief returns true if the pipeline is currently running. This method may return
    /// true if the pipeline is in a transient state, i.e., start has been called, but
    /// the pipeline has not started or failed yet or if stop has been called, but the
    /// pipeline has not stopped yet.
    bool running() const { return this->breaker.running(); }
};
}
