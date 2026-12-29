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
}
