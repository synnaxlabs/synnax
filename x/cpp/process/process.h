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
#include <map>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"

namespace x::process {
/// @brief the system failed to start a process or to read from it.
inline const errors::Error PROCESS_ERROR = errors::Error("process", "");

struct Config {
    /// @brief the absolute path of the program.
    std::filesystem::path program;
    /// @brief the arguments after the program name, in UTF-8 on Windows. No shell reads
    /// them.
    std::vector<std::string> args;
    /// @brief the working directory. Empty for that of this process.
    std::filesystem::path dir;
    /// @brief the changes to the environment of this process, in UTF-8 on Windows. No
    /// value removes the variable.
    std::map<std::string, std::optional<std::string>> env;
};

struct Result {
    /// @brief the exit code, or 128 plus the signal that ended the process.
    int code = 0;
    /// @brief what the process wrote to stdout and stderr.
    std::string output;
};

/// @brief runs a program with no input, and returns after it ends.
/// @returns PROCESS_ERROR when the program does not start, or when the system does not
/// give its exit code, such as in a process that ignores SIGCHLD. A program that starts
/// and then fails is not an error: read its exit code.
std::pair<Result, errors::Error> run(const Config &cfg);

/// @brief returns the absolute path of the program of this process. On Linux, the path
/// means another program in another process.
std::pair<std::filesystem::path, errors::Error> executable();
}
