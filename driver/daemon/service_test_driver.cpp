// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Stands in for the Driver in test_driver_service.sh. It installs the real units of the
// Driver service, and trusts the throwaway keys of driver/update/testdata. When RESTART
// exists, it crashes in its first starts, and then its Core asks for restarts.

#include <algorithm>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <iterator>
#include <latch>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/daemon/daemon.h"
#include "driver/daemon/handoff.h"
#include "driver/daemon/update_units.h"
#include "driver/update/updater.h"

namespace fs = std::filesystem;

namespace {
/// @brief holds a release file and its signatures, as a download would leave them.
const fs::path RELEASE_DIR = "/opt/driver-release";
const std::string NAME = "synnax-driver-v0.63.0-linux";
/// @brief the last line is the outcome of the update.
const fs::path RESULT = "/var/lib/synnax-driver/data/result";
/// @brief makes the Driver test its restarts. Without it, the Driver updates.
const fs::path RESTART = RELEASE_DIR / "restart";
constexpr int CRASHES = 2;
constexpr int RESTARTS = 2;
/// @brief one line for each start.
const fs::path STARTS = "/var/lib/synnax-driver/data/starts";

std::string read(const fs::path &path) {
    std::ifstream f(path, std::ios::binary);
    std::string text{std::istreambuf_iterator<char>(f), {}};
    if (text.ends_with('\n')) text.pop_back();
    return text;
}

/// @brief copies the release to the update directory, and asks root to install it.
x::errors::Error update() {
    if (auto err = driver::daemon::can_update()) return err;
    if (auto err = driver::daemon::clear_update()) return err;
    const auto dir = driver::daemon::update_dir();
    fs::copy(RELEASE_DIR, dir);
    x::breaker::Breaker breaker{x::breaker::Config{.name = "update"}};
    breaker.start();
    auto err = driver::daemon::install_update(dir / NAME, breaker);
    breaker.stop();
    return err;
}

/// @brief crashes CRASHES times, then does the RESTARTS that the Core asks for, with
/// the real wait before each.
int restart() {
    std::ofstream(STARTS, std::ios::app) << "start\n";
    std::ifstream f(STARTS);
    const auto starts = std::count(
        std::istreambuf_iterator<char>(f),
        std::istreambuf_iterator<char>(),
        '\n'
    );
    if (starts <= CRASHES) return EXIT_FAILURE;
    if (starts > CRASHES + RESTARTS) return EXIT_SUCCESS;
    const driver::update::Request request{
        .key = x::uuid::create(),
        .version = "0.63.0",
    };
    std::latch restarted{1};
    driver::update::Updater updater({
        .self = {.version = request.version, .updatable = true},
        .check = [&](const driver::update::Check &, x::telem::TimeSpan)
            -> std::pair<driver::update::Answer, x::errors::Error> {
            return {{.request = request}, x::errors::NIL};
        },
        .running_tasks = [] { return std::vector<driver::update::RunningTask>{}; },
        .restart = [&] { restarted.count_down(); },
    });
    restarted.wait();
    updater.stop();
    return EXIT_FAILURE;
}

/// @brief does the part of root, with the throwaway keys.
x::errors::Error serve() {
    driver::update::Keys keys;
    keys.ed25519["1"] = read(RELEASE_DIR / "ed25519.pub");
    keys.mldsa["1"] = read(RELEASE_DIR / "mldsa.pub");
    return driver::daemon::handoff::serve(
        {
            .staged = driver::daemon::update_dir(),
            .trigger = fs::path(driver::daemon::RUNTIME_DIR) /
                       driver::daemon::handoff::TRIGGER_FILE,
            .answer = fs::path(driver::daemon::UPDATE_RUNTIME_DIR) / "answer",
            .binary = "/var/lib/synnax-driver/bin/synnax-driver",
        },
        keys
    );
}

int report(const x::errors::Error &err) {
    if (!err) return EXIT_SUCCESS;
    std::cerr << err << '\n';
    return EXIT_FAILURE;
}
}

int main(const int argc, char **argv) {
    const std::string command = argc > 1 ? argv[1] : "";
    if (command == "install") return report(driver::daemon::install_service());
    if (command == "internal-update") return report(serve());
    if (command == "internal-start")
        return driver::daemon::run({.callback = [] {
            if (fs::exists(RESTART)) return restart();
            const auto err = update();
            std::ofstream(RESULT) << (err ? err.data() : "installed") << '\n';
            return EXIT_SUCCESS;
        }});
    std::cerr << "unknown command: " << command << '\n';
    return EXIT_FAILURE;
}
