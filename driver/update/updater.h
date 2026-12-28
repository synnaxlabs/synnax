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
#include <filesystem>
#include <functional>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "client/cpp/rack/update/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

namespace driver::update {
using synnax::rack::update::Answer;
using synnax::rack::update::Check;
using synnax::rack::update::Failure;
using synnax::rack::update::Request;

/// @brief an install did not answer, so the new binary can be in place or not.
inline const x::errors::Error UNKNOWN_OUTCOME = x::errors::SY.sub("driver").sub(
    "update.unknown_outcome"
);

/// @brief a task that runs now.
struct RunningTask {
    x::uuid::UUID key;
    std::string name;
};

/// @returns whether a Driver of version mine replaces itself with version core, the
/// Driver release of its Core: it runs another minor, or an older patch or candidate of
/// the same minor. A 0.0 version is a development build, which never updates.
[[nodiscard]] bool outdated(const std::string &mine, const std::string &core);

/// @brief what an Updater calls.
struct Config {
    /// @brief what each check says of this Driver.
    Check self;
    /// @brief sends a check to the Core, and gives up after timeout.
    std::function<std::pair<Answer, x::errors::Error>(
        const Check &check,
        x::telem::TimeSpan timeout
    )>
        check;
    /// @brief downloads a release, checks its signatures, and starts it once to prove
    /// that it runs here. It gives up when the breaker stops.
    /// @returns the path of the binary.
    std::function<std::pair<std::filesystem::path, x::errors::Error>(
        const std::string &version,
        x::breaker::Breaker &breaker
    )>
        prepare;
    /// @returns the tasks that run now.
    std::function<std::vector<RunningTask>()> running_tasks;
    /// @brief puts the binary in the place of this Driver's. It gives up when the
    /// breaker stops. After UNKNOWN_OUTCOME, the new binary can be in place. After any
    /// other error, the old one is.
    std::function<x::errors::Error(
        const std::filesystem::path &binary,
        x::breaker::Breaker &breaker
    )>
        install;
    /// @brief makes the process stop its tasks and exit, so its service starts it
    /// again. It must not wait for the Updater.
    std::function<void()> restart;
    /// @brief the time between two checks.
    x::telem::TimeSpan interval = x::telem::SECOND * 5;
    /// @brief how long a check waits for the Core.
    x::telem::TimeSpan timeout = x::telem::SECOND * 10;
    /// @brief how long connect waits for a release of the same minor to be ready. The
    /// Core can need long to get it, and the tasks work without it. The time of the
    /// install comes on top.
    x::telem::TimeSpan patience = x::telem::SECOND * 30;
    /// @brief how long this Updater must run before it does the request of a person.
    /// systemd and the init script of NI Linux refuse a fourth start in 60 s, so after
    /// this time no earlier start counts. The reset period in daemon_windows.cpp must
    /// stay below this time plus its first wait.
    x::telem::TimeSpan min_uptime = x::telem::MINUTE;
};

/// @brief updates this Driver from a thread of its own: when a person asks the Core for
/// it, and at a connect to a Core with another release. No task stops before the new
/// release is ready and the Core confirms that the request still stands.
class Updater {
    using TimePoint = std::chrono::steady_clock::time_point;

    const Config cfg;
    const TimePoint started = std::chrono::steady_clock::now();
    x::breaker::Breaker breaker;
    /// @brief guards wake, connecting, connected_at, and failure.
    std::mutex mu;
    std::condition_variable cv;
    /// @brief true when the next check must not wait.
    bool wake = false;
    /// @brief true while connect waits.
    bool connecting = false;
    /// @brief when connect began to wait.
    TimePoint connected_at;
    /// @brief the failure that connect returns.
    std::optional<Failure> failure;
    std::thread thread;

    void run();
    /// @brief waits for the time of the next check, or for limit if it comes first.
    void wait(const std::optional<TimePoint> &limit);
    /// @returns when an update to version that nobody asked for must end.
    std::optional<TimePoint> own_limit(const std::string &version);
    [[nodiscard]] bool is_connecting();
    /// @returns whether this Updater ran for min_uptime.
    [[nodiscard]] bool settled() const;
    /// @brief lets connect return with failure.
    void end_connect(std::optional<Failure> failure);
    /// @brief does the last checks of an update, then installs and restarts.
    /// @param request the request of a person, or nullopt for an update at a connect.
    /// @param binary the new release, or nullopt for a restart.
    /// @returns the failure that ends the update, or nullopt when the Driver restarts
    /// or the request no longer stands.
    std::optional<Failure> finish(
        const std::optional<Request> &request,
        const std::string &version,
        const std::optional<std::filesystem::path> &binary
    );
    /// @returns the failure when a task runs that is not in agreed.
    [[nodiscard]] std::optional<Failure>
    check_tasks(const std::vector<x::uuid::UUID> &agreed) const;

public:
    /// @brief starts the updater.
    explicit Updater(Config cfg);
    ~Updater();

    Updater(const Updater &) = delete;
    Updater &operator=(const Updater &) = delete;

    /// @brief updates this Driver when no task runs and it is outdated. Call it at each
    /// connect to the Core, before any task starts. It returns once the Driver can go
    /// on with its version, or once breaker stops, as it does when the Driver restarts.
    /// It gives up a release of the same minor that is not ready in time.
    /// @returns why the update failed, or nullopt when there was none.
    [[nodiscard]] std::optional<Failure> connect(x::breaker::Breaker &breaker);

    /// @returns whether this Driver can replace itself.
    [[nodiscard]] bool updatable() const { return this->cfg.self.updatable; }

    /// @brief stops the updater, and gives up an update in progress. Idempotent.
    void stop();
};
}
