// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <fstream>
#include <string>

#include "gtest/gtest.h"
#include <unistd.h>

#include "driver/daemon/supervisor.h"

namespace driver::daemon {
/// @brief it should find the Driver supervised only when its parent is the process in
/// the PID file. A start by hand and an init script with no supervisor are not.
TEST(SupervisorTest, Supervised) {
    const auto pid_file = std::filesystem::path(testing::TempDir()) /
                          "supervisor_test.pid";
    const auto write = [&pid_file](const std::string &pid) {
        std::ofstream(pid_file) << pid;
    };
    std::filesystem::remove(pid_file);
    EXPECT_FALSE(supervised(getpid(), pid_file));
    write("");
    EXPECT_FALSE(supervised(getpid(), pid_file));
    write(std::to_string(getpid()));
    EXPECT_FALSE(supervised(getpid(), pid_file));
    write(std::to_string(getppid()));
    EXPECT_TRUE(supervised(getpid(), pid_file));
}
}
