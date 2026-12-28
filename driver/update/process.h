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
#include <vector>

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"

namespace driver::update {
/// @brief starts a program, waits until it exits, and kills it when it is still there
/// after timeout or when the breaker stops.
/// @param args the arguments after the name of the program. None may need quotes.
/// @param output the file that gets all that the program prints.
/// @returns the exit code, which is not 0 when a signal ended the program.
[[nodiscard]] std::pair<int, x::errors::Error> run_program(
    const std::filesystem::path &program,
    const std::vector<std::string> &args,
    const std::filesystem::path &output,
    std::chrono::milliseconds timeout,
    x::breaker::Breaker &breaker
);
}
