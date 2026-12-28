// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Stands in for the Driver in test_driver_service.sh. It installs the real units of the
// Driver service, and trusts the throwaway keys of driver/update/testdata.

#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <iterator>
#include <string>

#include "x/cpp/breaker/breaker.h"

#include "driver/daemon/daemon.h"
#include "driver/daemon/handoff.h"
#include "driver/daemon/update_units.h"

namespace fs = std::filesystem;

namespace {
/// @brief holds a release file and its signatures, as a download would leave them.
const fs::path RELEASE_DIR = "/opt/driver-release";
const std::string NAME = "synnax-driver-v0.63.0-linux";
/// @brief the last line is the outcome of the update.
const fs::path RESULT = "/var/lib/synnax-driver/data/result";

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
            const auto err = update();
            std::ofstream(RESULT) << (err ? err.data() : "installed") << '\n';
            return EXIT_SUCCESS;
        }});
    std::cerr << "unknown command: " << command << '\n';
    return EXIT_FAILURE;
}
