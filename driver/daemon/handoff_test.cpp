// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <filesystem>
#include <fstream>
#include <iterator>
#include <string>
#include <thread>

#include "gtest/gtest.h"
#include <unistd.h>

#include "x/cpp/testutil/testutil.h"

#include "driver/daemon/handoff.h"
#include "driver/update/updater.h"

namespace fs = std::filesystem;

namespace driver::daemon::handoff {
namespace {
const std::string NAME = "synnax-driver-v0.63.0-linux";
const std::string TESTDATA = "driver/update/testdata/";
/// @brief far above the time in which the job of a test takes the trigger.
constexpr auto START = std::chrono::milliseconds(2000);

std::string read(const fs::path &path) {
    std::ifstream f(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(f), std::istreambuf_iterator<char>()};
}

void write(const fs::path &path, const std::string &data) {
    std::ofstream f(path, std::ios::binary);
    f << data;
}

/// @brief a computer with an old binary, and with a staged release that throwaway keys
/// signed.
class HandoffTest : public ::testing::Test {
protected:
    fs::path dir;
    Paths paths;
    update::Keys keys;
    x::breaker::Breaker breaker{x::breaker::Config{.name = "handoff"}};

    void SetUp() override {
        this->dir = fs::temp_directory_path() /
                    ("handoff_test_" + std::to_string(getpid()));
        fs::remove_all(this->dir);
        this->paths = {
            .staged = this->dir / "staged",
            .trigger = this->dir / "run" / TRIGGER_FILE,
            .answer = this->dir / "answer" / "answer",
            .binary = this->dir / "bin" / "synnax-driver",
        };
        for (const auto &path:
             {this->paths.staged,
              this->paths.trigger.parent_path(),
              this->paths.answer.parent_path(),
              this->paths.binary.parent_path()})
            fs::create_directories(path);
        write(this->paths.binary, "old");
        write(this->paths.staged / NAME, "driver");
        for (const auto *ext: {".ed25519", ".mldsa"})
            fs::copy_file(TESTDATA + NAME + ext, this->paths.staged / (NAME + ext));
        this->keys.ed25519["1"] = read_key("ed25519.pub");
        this->keys.mldsa["1"] = read_key("mldsa.pub");
        this->breaker.start();
    }

    void TearDown() override {
        this->breaker.stop();
        fs::remove_all(this->dir);
    }

    static std::string read_key(const std::string &name) {
        auto key = read(TESTDATA + name);
        if (key.ends_with('\n')) key.pop_back();
        return key;
    }

    /// @brief runs the job once a trigger is there, as the service manager does, while
    /// the Driver waits for the answer.
    x::errors::Error install(const std::string &name = NAME) {
        std::thread job([this] {
            while (!fs::exists(this->paths.trigger))
                std::this_thread::yield();
            // The Driver gets the same error in the answer.
            [[maybe_unused]] const auto err = serve(this->paths, this->keys);
        });
        auto err = handoff::install(this->paths, name, this->breaker);
        job.join();
        return err;
    }
};
}

/// @brief it should replace the binary, and take the trigger.
TEST_F(HandoffTest, Installs) {
    ASSERT_NIL(this->install());
    EXPECT_EQ(read(this->paths.binary), "driver");
    EXPECT_FALSE(fs::exists(this->paths.trigger));
}

/// @brief it should keep the old binary and give the reason for a changed file.
TEST_F(HandoffTest, RefusesChangedFile) {
    write(this->paths.staged / NAME, "changed");
    const auto err = this->install();
    EXPECT_NE(err.data().find("no trusted Ed25519 statement"), std::string::npos)
        << err;
    EXPECT_EQ(read(this->paths.binary), "old");
    // No copy stays beside the binary.
    EXPECT_EQ(
        std::distance(
            fs::directory_iterator(this->paths.binary.parent_path()),
            fs::directory_iterator()
        ),
        1
    );
}

/// @brief it should refuse a signed release under the name of another version.
TEST_F(HandoffTest, RefusesOtherVersion) {
    const std::string other = "synnax-driver-v0.64.0-linux";
    for (const auto *ext: {"", ".ed25519", ".mldsa"})
        fs::rename(
            this->paths.staged / (NAME + ext),
            this->paths.staged / (other + ext)
        );
    const auto err = this->install(other);
    EXPECT_NE(err.data().find("no trusted Ed25519 statement"), std::string::npos)
        << err;
    EXPECT_EQ(read(this->paths.binary), "old");
}

/// @brief it should refuse a name that leaves the directory, or that is no Driver
/// release for Linux.
TEST_F(HandoffTest, RefusesOtherNames) {
    for (const auto *name:
         {"synnax-driver-v/../../x-linux", "synnax-v0.63.0-linux", "", "-linux"})
        EXPECT_EQ(
            this->install(name).data(),
            "the file is not a Driver release for this computer"
        ) << name;
    EXPECT_EQ(read(this->paths.binary), "old");
}

/// @brief it should refuse a trigger older than a minute, and delete it.
TEST_F(HandoffTest, RefusesOldTrigger) {
    write(this->paths.trigger, "token\n" + NAME + "\n");
    fs::last_write_time(
        this->paths.trigger,
        fs::file_time_type::clock::now() - std::chrono::seconds(62)
    );
    EXPECT_EQ(
        serve(this->paths, this->keys).data(),
        "the Driver asked for the update too long ago"
    );
    EXPECT_FALSE(fs::exists(this->paths.trigger));
    EXPECT_EQ(read(this->paths.binary), "old");
}

/// @brief it should take the trigger back when no job starts, so none installs later.
TEST_F(HandoffTest, NoJob) {
    const auto err = handoff::install(
        this->paths,
        NAME,
        this->breaker,
        {.start = std::chrono::milliseconds(1)}
    );
    EXPECT_NE(err.data().find("did not start"), std::string::npos) << err;
    EXPECT_FALSE(fs::exists(this->paths.trigger));
    ASSERT_NIL(serve(this->paths, this->keys));
    EXPECT_EQ(read(this->paths.binary), "old");
}

/// @brief it should wait for the answer of a job that took the trigger just before the
/// Driver gave up.
TEST_F(HandoffTest, WaitsForJobWithTrigger) {
    std::thread job([this] {
        std::string text;
        while (text.empty())
            text = read(this->paths.trigger);
        fs::remove(this->paths.trigger);
        // Longer than the time that the Driver gives a job to start.
        std::this_thread::sleep_for(START + std::chrono::milliseconds(300));
        write(this->paths.answer, text.substr(0, text.find('\n')) + "\ninstalled\n");
    });
    const auto
        err = handoff::install(this->paths, NAME, this->breaker, {.start = START});
    job.join();
    ASSERT_NIL(err);
}

/// @brief it should say that the outcome is not known when the job took the trigger and
/// does not answer. An earlier answer does not count.
TEST_F(HandoffTest, UnknownOutcome) {
    write(this->paths.answer, "another token\ninstalled\n");
    std::thread job([this] {
        while (!fs::remove(this->paths.trigger))
            std::this_thread::yield();
    });
    const auto err = handoff::install(
        this->paths,
        NAME,
        this->breaker,
        {.start = START, .answer = std::chrono::milliseconds(1)}
    );
    job.join();
    ASSERT_OCCURRED_AS(err, update::UNKNOWN_OUTCOME);
}

/// @brief it should give the reason when root cannot read the staged file.
TEST_F(HandoffTest, NoStagedFile) {
    fs::remove(this->paths.staged / NAME);
    const auto err = this->install();
    EXPECT_NE(err.data().find("No such file"), std::string::npos) << err;
    EXPECT_EQ(read(this->paths.binary), "old");
}

/// @brief it should delete what an unfinished update left.
TEST_F(HandoffTest, Clears) {
    write(this->paths.trigger, "token\n" + NAME + "\n");
    ASSERT_NIL(clear(this->paths));
    EXPECT_FALSE(fs::exists(this->paths.trigger));
    EXPECT_FALSE(fs::exists(this->paths.staged));
    ASSERT_NIL(clear(this->paths));
}
}
