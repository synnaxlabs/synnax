// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <filesystem>
#include <functional>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

namespace driver::update {
/// @brief an install did not answer, so the new binary can be in place or not.
inline const x::errors::Error UNKNOWN_OUTCOME = x::errors::SY.sub("driver").sub(
    "update.unknown_outcome"
);

/// @brief a request of a person to update or restart this Driver.
struct Request {
    /// @brief identifies the request.
    std::string key;
    /// @brief the release to update to. The version of this Driver restarts it.
    std::string version;
    /// @brief the tasks that the person agreed to stop.
    std::vector<x::uuid::UUID> tasks;
};

/// @brief a task that runs now.
struct RunningTask {
    x::uuid::UUID key;
    std::string name;
};

/// @brief why a request ended without an update.
struct Failure {
    /// @brief what failed, in one short line.
    std::string message;
    /// @brief the cause, and what to do now.
    std::string description;
};

/// @brief the Driver downloads and checks the release. Its tasks go on.
const std::string STAGE_DOWNLOADING = "downloading";
/// @brief the Driver stops its tasks once the Core confirms the request.
const std::string STAGE_STOPPING = "stopping";

/// @brief how far the Driver is with a request.
struct Progress {
    /// @brief the key of the request, or empty for none.
    std::string request;
    /// @brief STAGE_DOWNLOADING, STAGE_STOPPING, or empty for none.
    std::string stage;
    /// @brief ends the request.
    std::optional<Failure> failure;
};

/// @brief what an Updater calls.
struct Config {
    /// @brief the release of this Driver.
    std::string version;
    /// @brief tells the Core the progress.
    /// @returns the request that the Driver must do, if any.
    std::function<
        std::pair<std::optional<Request>, x::errors::Error>(const Progress &progress)>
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
};

/// @brief asks the Core for requests to update this Driver, and does them, from a
/// thread of its own. No task stops before the new release is ready and the Core
/// confirms that the request still stands.
class Updater {
    const Config cfg;
    x::breaker::Breaker breaker;
    std::thread thread;

    void run();
    /// @brief does the last checks of a request, then installs and restarts.
    /// @returns the failure that ends the request, or none when the request is done or
    /// no longer stands.
    std::optional<Failure>
    finish(const Request &request, const std::optional<std::filesystem::path> &binary);
    /// @returns the failure when a task runs that the person did not agree to stop.
    [[nodiscard]] std::optional<Failure> check_tasks(const Request &request) const;

public:
    /// @brief starts the updater.
    explicit Updater(Config cfg);
    ~Updater();

    Updater(const Updater &) = delete;
    Updater &operator=(const Updater &) = delete;

    /// @brief stops the updater, and gives up a request in progress. Idempotent.
    void stop();
};
}
