// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <vector>

#ifdef _WIN32
#include <io.h>
#else
#include <unistd.h>
#endif

#include "gtest/gtest.h"

#include "driver/cmd/cmd.h"

namespace driver::cmd {
namespace {
/// @brief runs the Driver with the arguments. Sends stdout to stderr, because a death
/// test reads only stderr.
int run(std::vector<std::string> args) {
    dup2(2, 1);
    std::vector<char *> argv;
    argv.reserve(args.size() + 1);
    for (auto &arg: args)
        argv.push_back(arg.data());
    argv.push_back(nullptr);
    return exec(static_cast<int>(args.size()), argv.data());
}
}

/// @brief it should run a command of the openssl program and end the process.
TEST(OpenSSLDeathTest, RunsVersion) {
    EXPECT_EXIT(
        run({"driver", "openssl", "version"}),
        testing::ExitedWithCode(0),
        "OpenSSL 3\\."
    );
}

/// @brief it should hold the command that sets up the FIPS module.
TEST(OpenSSLDeathTest, HoldsFipsinstall) {
    EXPECT_EXIT(
        run({"driver", "openssl", "fipsinstall", "-help"}),
        testing::ExitedWithCode(0),
        "Usage: fipsinstall"
    );
}

/// @brief it should refuse a command that the openssl program does not have.
TEST(OpenSSLDeathTest, RefusesUnknownCommand) {
    EXPECT_EXIT(
        run({"driver", "openssl", "unknown"}),
        testing::ExitedWithCode(1),
        "Invalid command 'unknown'"
    );
}
}
