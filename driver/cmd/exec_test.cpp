// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>
#include <vector>

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "driver/cmd/cmd.h"

namespace driver::cmd {
namespace {
/// @brief runs a command line.
/// @returns its exit code and what it logged.
std::pair<int, std::string> run(std::vector<std::string> command) {
    command.insert(command.begin(), "synnax-driver");
    std::vector<char *> argv;
    argv.reserve(command.size());
    for (auto &arg: command)
        argv.push_back(arg.data());
    testing::internal::CaptureStderr();
    const int code = exec(static_cast<int>(argv.size()), argv.data());
    return {code, testing::internal::GetCapturedStderr()};
}
}

/// @brief it should run a command with only the options that it has.
TEST(ExecTest, AcceptsKnownOptions) {
    EXPECT_EQ(run({"version"}).first, 0);
    EXPECT_EQ(run({"version", "--no-color"}).first, 0);
}

/// @brief it should stop before the command runs when it gets an option that the
/// command does not have.
TEST(ExecTest, RejectsUnknownOptions) {
    const std::vector<std::pair<std::vector<std::string>, std::string>> cases = {
        {{"version", "--nope"}, "--nope: unknown option"},
        {{"version", "-no-color"}, "-no-color: unknown option, use --no-color"},
        {{"version", "--state-file", "a"}, "--state-file: unknown option"},
        {{"start", "-standalone"}, "-standalone: unknown option, use --standalone"},
        {{"login", "--ca-cert", "a", "--state-file", "b", "--nope"},
         "--nope: unknown option"},
        {{"login", "--state-file"}, "--state-file: needs a value"},
        // install adds a hidden flag, which must not become the value.
        {{"install", "--state-file"}, "--state-file: needs a value"},
        {{"clear", "--state-file", "a", "--nope"}, "--nope: unknown option"},
    };
    for (const auto &[command, expected]: cases) {
        const auto [code, logs] = run(command);
        EXPECT_EQ(code, 1) << expected;
        EXPECT_THAT(logs, testing::HasSubstr(expected));
    }
}

/// @brief it should name --standalone when start gets an option of the Driver without
/// it.
TEST(ExecTest, StartNamesStandalone) {
    const auto [code, logs] = run({"start", "--host", "a"});
    EXPECT_EQ(code, 1);
    EXPECT_THAT(logs, testing::HasSubstr("--host: unknown option"));
    EXPECT_THAT(logs, testing::HasSubstr("need --standalone"));
}
}
