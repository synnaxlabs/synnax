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
#include <filesystem>
#include <string>
#include <utility>

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"

#include "driver/curl/curl.h"
#include "driver/update/statement.h"

namespace driver::update {
/// @brief the Core did not give a release file.
inline const x::errors::Error DOWNLOAD_ERROR = x::errors::SY.sub("driver").sub(
    "update.download"
);
/// @brief a release does not start on this computer.
inline const x::errors::Error START_ERROR = x::errors::SY.sub("driver").sub(
    "update.start"
);

/// @brief a Driver release for one platform.
struct Release {
    /// @brief the version without a "v" prefix, such as 0.63.0.
    std::string version;
    /// @brief linux, nilinuxrt, macos, or windows.
    std::string platform;

    /// @returns the name of the file, such as synnax-driver-v0.63.0-linux.
    [[nodiscard]] std::string name() const;
};

/// @brief the Core that gives the release files.
struct Source {
    /// @brief the scheme, host, and port, such as https://localhost:9090.
    std::string url;
    /// @brief how to check the certificate of the Core.
    curl::TLSConfig tls;
    /// @brief how long the Core may take to start its answer. It can first download the
    /// file itself.
    std::chrono::milliseconds answer_timeout = std::chrono::minutes(15);
    /// @brief how long the Core may send nothing once its answer started.
    std::chrono::milliseconds stall_timeout = std::chrono::minutes(1);
};

/// @brief downloads a release and its two signature files from the Core to dir, checks
/// both signatures, and starts the release once to prove that it runs here and has the
/// version that it states. The checks do not rest on the certificate of the Core. On an
/// error, nothing of the release stays in dir.
/// @returns the path of the binary, with its signature files beside it.
[[nodiscard]] std::pair<std::filesystem::path, x::errors::Error> prepare(
    const Source &source,
    const Release &release,
    const std::filesystem::path &dir,
    x::breaker::Breaker &breaker,
    const Keys &keys = release_keys()
);

/// @brief starts binary with the version command, and compares the version it prints.
/// @returns START_ERROR when it does not start, hangs, or prints another version.
[[nodiscard]] x::errors::Error prove(
    const std::filesystem::path &binary,
    const std::string &version,
    x::breaker::Breaker &breaker,
    std::chrono::milliseconds timeout = std::chrono::seconds(30)
);
}
