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
#include <iterator>
#include <string>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/update/process.h"

namespace driver::update {
namespace {
/// @brief a shell script to start, and the file that gets its output.
class ProcessTest : public testing::Test {
protected:
    std::filesystem::path dir;
    std::filesystem::path script;
    std::filesystem::path output;
    x::breaker::Breaker breaker{x::breaker::Config{.name = "process_test"}};

    void SetUp() override {
        this->dir = std::filesystem::path(testing::TempDir()) /
                    testing::UnitTest::GetInstance()->current_test_info()->name();
        std::filesystem::remove_all(this->dir);
        std::filesystem::create_directories(this->dir);
        this->script = this->dir / "script";
        this->output = this->dir / "output";
        this->breaker.start();
    }

    void TearDown() override { this->breaker.stop(); }

    void write(const std::string &body) const {
        std::ofstream(this->script) << "#!/bin/sh\n" << body << "\n";
        std::filesystem::permissions(
            this->script,
            std::filesystem::perms::owner_exec,
            std::filesystem::perm_options::add
        );
    }

    std::pair<int, x::errors::Error>
    run(const std::chrono::milliseconds timeout = std::chrono::seconds(30)) {
        return run_program(
            this->script,
            {"one", "two"},
            this->output,
            timeout,
            this->breaker
        );
    }

    std::string printed() const {
        std::ifstream file(this->output);
        return {std::istreambuf_iterator<char>(file), {}};
    }
};
}

/// @brief it should pass the arguments, and keep both outputs.
TEST_F(ProcessTest, KeepsOutput) {
    this->write("echo \"$1 $2\"; echo problem >&2");
    ASSERT_EQ(ASSERT_NIL_P(this->run()), 0);
    ASSERT_EQ(this->printed(), "one two\nproblem\n");
}

/// @brief it should return the exit code of a program that fails.
TEST_F(ProcessTest, ReturnsExitCode) {
    this->write("exit 3");
    ASSERT_EQ(ASSERT_NIL_P(this->run()), 3);
}

/// @brief it should not report a program that a signal ended as one that succeeded.
TEST_F(ProcessTest, ReportsSignal) {
    this->write("kill -9 $$");
    ASSERT_NE(ASSERT_NIL_P(this->run()), 0);
}

/// @brief it should fail for a file that is not a program.
TEST_F(ProcessTest, FailsWithoutProgram) {
    const auto [code, err] = this->run();
    ASSERT_OCCURRED_AS(err, x::errors::UNEXPECTED);
    ASSERT_TRUE(err.data().contains(this->script.string()));
}

/// @brief it should kill a program that hangs.
TEST_F(ProcessTest, KillsAfterTimeout) {
    this->write("exec sleep 600");
    const auto [code, err] = this->run(std::chrono::milliseconds(50));
    ASSERT_OCCURRED_AS(err, x::errors::UNEXPECTED);
    ASSERT_TRUE(err.data().ends_with("it hangs"));
}

/// @brief it should kill the program when the Driver stops.
TEST_F(ProcessTest, KillsOnStop) {
    this->write("exec sleep 600");
    this->breaker.stop();
    const auto [code, err] = this->run();
    ASSERT_OCCURRED_AS(err, x::errors::UNEXPECTED);
    ASSERT_TRUE(err.data().ends_with("the Driver stops"));
}
}
