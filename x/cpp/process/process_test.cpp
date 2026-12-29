// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <filesystem>
#include <string>

#ifndef _WIN32
#include <csignal>

#include <sys/resource.h>
#endif

#include "gtest/gtest.h"

#include "x/cpp/env/env.h"
#include "x/cpp/process/process.h"
#include "x/cpp/testutil/testutil.h"

namespace x::process {
namespace {
std::filesystem::path program() {
    return std::filesystem::absolute(env::load<std::string>("PRINT_PROGRAM", ""));
}
}

/// @brief it should pass each argument unchanged.
TEST(ProcessTest, PassesArguments) {
    const auto result = ASSERT_NIL_P(run({
        .program = program(),
        .args = {"0", "a b", "", R"(C:\dir\)", R"(say "hi" \"there\\)", "$HOME *"},
    }));
    EXPECT_EQ(result.code, 0);
    auto output = result.output;
    std::erase(output, '\r');
    EXPECT_TRUE(output.starts_with(
        "[a b]\n[]\n[C:\\dir\\]\n[say \"hi\" \\\"there\\\\]\n[$HOME *]\n"
    )) << output;
}

/// @brief it should return the exit code of a program that fails.
TEST(ProcessTest, ReturnsExitCode) {
    const auto result = ASSERT_NIL_P(run({.program = program(), .args = {"3"}}));
    EXPECT_EQ(result.code, 3);
}

/// @brief it should set and remove variables, and return stderr.
TEST(ProcessTest, ChangesEnvironment) {
    env::set("PROCESS_TEST_REMOVED", "still here");
    const auto result = ASSERT_NIL_P(run({
        .program = program(),
        .env = {
            {"PROCESS_TEST_SET", "a value"},
            {"PROCESS_TEST_REMOVED", std::nullopt},
        },
    }));
    EXPECT_NE(result.output.find("PROCESS_TEST_SET=a value"), std::string::npos);
    EXPECT_NE(result.output.find("PROCESS_TEST_REMOVED=none"), std::string::npos);
}

/// @brief it should start the program in the working directory.
TEST(ProcessTest, SetsWorkingDirectory) {
    const auto dir = std::filesystem::path(testing::TempDir()) / "process test";
    std::filesystem::create_directories(dir);
    const auto result = ASSERT_NIL_P(run({.program = program(), .dir = dir}));
    EXPECT_NE(result.output.find("dir=process test"), std::string::npos);
}

/// @brief it should return an error for a program that does not exist.
TEST(ProcessTest, RefusesMissingProgram) {
    const auto missing = std::filesystem::path(testing::TempDir()) / "missing";
    ASSERT_OCCURRED_AS_P(run({.program = missing}), PROCESS_ERROR);
}

#ifndef _WIN32
/// @brief it should return 128 plus the signal that ended the program.
TEST(ProcessTest, ReturnsSignal) {
    const auto result = ASSERT_NIL_P(
        run({.program = "/bin/sh", .args = {"-c", "kill -TERM $$"}})
    );
    EXPECT_EQ(result.code, 128 + SIGTERM);
}

/// @brief it should return an error when the process has no free file descriptor.
TEST(ProcessTest, ReturnsPipeFailure) {
    rlimit prev{};
    ASSERT_EQ(getrlimit(RLIMIT_NOFILE, &prev), 0);
    const rlimit none{.rlim_cur = 0, .rlim_max = prev.rlim_max};
    ASSERT_EQ(setrlimit(RLIMIT_NOFILE, &none), 0);
    const auto result = run({.program = "/bin/sh"});
    ASSERT_EQ(setrlimit(RLIMIT_NOFILE, &prev), 0);
    ASSERT_OCCURRED_AS_P(result, PROCESS_ERROR);
}

/// @brief it should return an error when the system drops the exit code, as it does for
/// a process that ignores SIGCHLD.
TEST(ProcessTest, ReturnsLostExitCode) {
    auto *const prev = std::signal(SIGCHLD, SIG_IGN);
    const auto result = run({.program = program(), .args = {"0"}});
    std::signal(SIGCHLD, prev);
    ASSERT_OCCURRED_AS_P(result, PROCESS_ERROR);
}
#endif

/// @brief it should return the program of this process.
TEST(ProcessTest, FindsExecutable) {
    const auto path = ASSERT_NIL_P(executable());
    EXPECT_TRUE(path.is_absolute());
    EXPECT_EQ(std::filesystem::canonical(path).stem().string(), "process_test");
}
}
