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
#include <fstream>
#include <string>

#include "gtest/gtest.h"
#include <sys/wait.h>
#include <unistd.h>

#include "driver/daemon/init_script.h"
#include "driver/daemon/supervisor.h"

namespace fs = std::filesystem;

namespace driver::daemon {
namespace {
void replace(std::string &s, const std::string &from, const std::string &to) {
    const auto pos = s.find(from);
    ASSERT_NE(pos, std::string::npos) << from;
    s.replace(pos, from.size(), to);
}

/// @brief writes the init script to a temporary folder, with its PID file and log file
/// in that folder and a Driver binary that does nothing.
class InitScriptTest : public ::testing::Test {
protected:
    fs::path dir;
    fs::path script;
    fs::path pid_file;

    void SetUp() override {
        this->dir = fs::temp_directory_path() /
                    ("init_script_test_" + std::to_string(getpid()));
        fs::remove_all(this->dir);
        fs::create_directories(this->dir);
        this->script = this->dir / "synnax-driver";
        this->pid_file = this->dir / "run" / "synnax-driver.pid";
        std::string s = INIT_SCRIPT_TEMPLATE;
        replace(s, "(pid_file)", this->pid_file.string());
        replace(s, R"(DAEMON="/usr/local/bin/$NAME")", R"(DAEMON="/bin/true")");
        replace(s, "HEALTH_CHECK_DELAY_SECONDS=2", "HEALTH_CHECK_DELAY_SECONDS=0");
        replace(
            s,
            R"(LOGFILE="/var/log/$NAME.log")",
            "LOGFILE=\"" + (this->dir / "driver.log").string() + "\""
        );
        replace(s, R"("/etc/init.d/$NAME")", "\"" + this->script.string() + "\"");
        std::ofstream(this->script) << s;
    }

    void TearDown() override { fs::remove_all(this->dir); }

    void write_pid(const std::string &pid) const {
        fs::create_directories(this->pid_file.parent_path());
        std::ofstream(this->pid_file) << pid;
    }

    void write_pid(const pid_t pid) const { this->write_pid(std::to_string(pid)); }

    /// @returns the exit code of the script with the command.
    [[nodiscard]] int run(const std::string &command) const {
        const auto cmd = "PATH=/usr/sbin:/sbin:$PATH sh " + this->script.string() +
                         " " + command + " >/dev/null 2>&1";
        // NOLINTNEXTLINE(bugprone-command-processor): runs the script under test.
        const int result = std::system(cmd.c_str());
        return WIFEXITED(result) ? WEXITSTATUS(result) : -1;
    }
};
}

/// @brief it should exit with 0 for status while the Driver runs.
TEST_F(InitScriptTest, StatusRunning) {
    this->write_pid(getpid());
    EXPECT_EQ(this->run("status"), 0);
}

/// @brief it should exit with 3 for status when no PID file exists.
TEST_F(InitScriptTest, StatusNotRunning) {
    EXPECT_EQ(this->run("status"), 3);
}

/// @brief it should exit with 1 for status when the process in the PID file is gone.
TEST_F(InitScriptTest, StatusStalePIDFile) {
    this->write_pid(999999999);
    EXPECT_EQ(this->run("status"), 1);
}

/// @brief it should exit with 3 for status when the PID file is empty, as the installer
/// leaves it.
TEST_F(InitScriptTest, StatusEmptyPIDFile) {
    this->write_pid("");
    EXPECT_EQ(this->run("status"), 3);
}

/// @brief it should exit with 0 for stop when no PID file exists.
TEST_F(InitScriptTest, StopNotRunning) {
    EXPECT_EQ(this->run("stop"), 0);
}

/// @brief it should remove a stale PID file and exit with 0 for stop.
TEST_F(InitScriptTest, StopStalePIDFile) {
    this->write_pid(999999999);
    EXPECT_EQ(this->run("stop"), 0);
    EXPECT_FALSE(fs::exists(this->pid_file));
}

/// @brief it should exit with 0 for start while the Driver already runs.
TEST_F(InitScriptTest, StartAlreadyRunning) {
    this->write_pid(getpid());
    EXPECT_EQ(this->run("start"), 0);
}

/// @brief it should exit with a nonzero code when the Driver fails to start.
TEST_F(InitScriptTest, StartFailed) {
    EXPECT_NE(this->run("start"), 0);
}

/// @brief it should exit with a nonzero code for restart when the Driver fails to
/// start.
TEST_F(InitScriptTest, RestartFailed) {
    EXPECT_NE(this->run("restart"), 0);
}

/// @brief it should find the Driver supervised only when its parent is the process in
/// the PID file. A start by hand and an init script with no supervisor are not.
TEST_F(InitScriptTest, Supervised) {
    EXPECT_FALSE(supervised(getpid(), this->pid_file));
    this->write_pid("");
    EXPECT_FALSE(supervised(getpid(), this->pid_file));
    this->write_pid(getpid());
    EXPECT_FALSE(supervised(getpid(), this->pid_file));
    this->write_pid(getppid());
    EXPECT_TRUE(supervised(getpid(), this->pid_file));
}
}
