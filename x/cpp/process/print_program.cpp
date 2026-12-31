// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdlib>
#include <filesystem>
#include <iostream>

/// Prints the arguments after the first one, the folder name of the working directory,
/// and to stderr two variables. Exits with the first argument.
int main(const int argc, char *argv[]) {
    for (int i = 2; i < argc; i++)
        std::cout << "[" << argv[i] << "]" << std::endl;
    std::cout << "dir=" << std::filesystem::current_path().filename().string()
              << std::endl;
    for (const char *name: {"PROCESS_TEST_SET", "PROCESS_TEST_REMOVED"}) {
        const char *value = std::getenv(name);
        std::cerr << name << "=" << (value == nullptr ? "none" : value) << std::endl;
    }
    return argc > 1 ? static_cast<int>(std::strtol(argv[1], nullptr, 10)) : 0;
}
