// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <functional>
#include <mutex>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/update/updater.h"

namespace driver::update {
namespace {
const RunningTask AGREED{.key = x::uuid::create(), .name = "Read pressures"};
const RunningTask LATE{.key = x::uuid::create(), .name = "Write valves"};

/// @brief a Core with one request, which ends as the real one ends it, and a Driver
/// that writes down what the updater does.
class UpdaterTest : public ::testing::Test {
protected:
    std::mutex mu;
    std::optional<Request> request = Request{
        .key = "1",
        .version = "0.64.0",
        .tasks = {AGREED.key},
    };
    std::vector<std::string> calls;
    std::vector<RunningTask> running = {AGREED};
    std::optional<Failure> failure;
    x::errors::Error prepare_err, install_err;
    /// @brief runs in each check, with the lock held.
    std::function<x::errors::Error(const Progress &)> on_check = [](const Progress &) {
        return x::errors::NIL;
    };
    /// @brief the preparation waits until its breaker stops.
    bool prepare_hangs = false;

    Config config() {
        return {
            .version = "0.63.0",
            .check = [this](const Progress &progress)
                -> std::pair<std::optional<Request>, x::errors::Error> {
                const std::lock_guard lock{this->mu};
                if (const auto err = this->on_check(progress)) return {{}, err};
                if (progress.stage == STAGE_STOPPING && !progress.failure)
                    this->calls.emplace_back("confirm");
                if (progress.failure.has_value()) {
                    this->failure = progress.failure;
                    this->request.reset();
                }
                return {this->request, x::errors::NIL};
            },
            .prepare = [this](const std::string &version, x::breaker::Breaker &breaker)
                -> std::pair<std::filesystem::path, x::errors::Error> {
                this->call("prepare " + version);
                if (this->prepare_hangs) {
                    while (breaker.running())
                        breaker.wait_for(x::telem::SECOND);
                    this->call("give up");
                }
                return {"new", this->prepare_err};
            },
            .running_tasks =
                [this] {
                    const std::lock_guard lock{this->mu};
                    return this->running;
                },
            .install =
                [this](const std::filesystem::path &binary, x::breaker::Breaker &) {
                    this->call("install " + binary.string());
                    return this->install_err;
                },
            .restart = [this] { this->call("restart"); },
            .interval = x::telem::MILLISECOND,
        };
    }

    void call(const std::string &name) {
        const std::lock_guard lock{this->mu};
        this->calls.push_back(name);
    }

    std::vector<std::string> get_calls() {
        const std::lock_guard lock{this->mu};
        return this->calls;
    }

    std::string failure_message() {
        const std::lock_guard lock{this->mu};
        return this->failure.has_value() ? this->failure->message : "";
    }

    bool has_restarted() {
        const auto made = this->get_calls();
        return std::ranges::find(made, "restart") != made.end();
    }
};
}

/// @brief it should confirm the request only once the release is ready, then restart.
TEST_F(UpdaterTest, Updates) {
    Updater updater(this->config());
    ASSERT_EVENTUALLY_TRUE(this->has_restarted());
    updater.stop();
    const std::vector<std::string> want =
        {"prepare 0.64.0", "confirm", "install new", "restart"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should restart without a download when the request names its own version.
TEST_F(UpdaterTest, Restarts) {
    this->request->version = "0.63.0";
    Updater updater(this->config());
    ASSERT_EVENTUALLY_TRUE(this->has_restarted());
    updater.stop();
    const std::vector<std::string> want = {"confirm", "restart"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should stop no task when the release cannot start here.
TEST_F(UpdaterTest, PrepareFails) {
    this->prepare_err = x::errors::Error("test", "it does not start");
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(this->failure_message(), "Could not get version 0.64.0 ready");
    updater.stop();
    const std::vector<std::string> want = {"prepare 0.64.0"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should stop no task when the binary stays the old one.
TEST_F(UpdaterTest, InstallFails) {
    this->install_err = x::errors::Error("test", "the disk is full");
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(this->failure_message(), "Could not install version 0.64.0");
    updater.stop();
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should say that the outcome is not known, not that the update failed, when
/// the install did not answer.
TEST_F(UpdaterTest, InstallDoesNotAnswer) {
    this->install_err = x::errors::Error(UNKNOWN_OUTCOME, "no answer");
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(
        this->failure_message(),
        "No answer whether version 0.64.0 is installed"
    );
    updater.stop();
    EXPECT_NE(this->failure->description.find("next start"), std::string::npos);
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should name a task that the person did not agree to stop, and stop none.
TEST_F(UpdaterTest, UnknownTask) {
    this->running = {AGREED, LATE};
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(
        this->failure_message(),
        "A task started after the update was confirmed"
    );
    updater.stop();
    EXPECT_NE(this->failure->description.find(LATE.name + "."), std::string::npos);
    EXPECT_EQ(this->failure->description.find(AGREED.name), std::string::npos);
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should stop no task when one starts during the last check.
TEST_F(UpdaterTest, UnknownTaskInLastCheck) {
    this->on_check = [this](const Progress &progress) {
        if (progress.stage == STAGE_STOPPING) this->running = {AGREED, LATE};
        return x::errors::NIL;
    };
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(
        this->failure_message(),
        "A task started after the update was confirmed"
    );
    updater.stop();
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should end the request when the answer to its last check is lost, so it
/// does not act on it once it reaches the Core again.
TEST_F(UpdaterTest, LostLastAnswer) {
    this->on_check = [](const Progress &progress) {
        if (progress.stage == STAGE_STOPPING && !progress.failure)
            return x::errors::Error("test", "the connection is lost");
        return x::errors::NIL;
    };
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(this->failure_message(), "Lost the Core before the update");
    updater.stop();
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should stop no task when the request is gone in the last check.
TEST_F(UpdaterTest, GoneInLastCheck) {
    int after = 0;
    this->on_check = [this, &after](const Progress &progress) {
        if (progress.stage == STAGE_STOPPING) this->request.reset();
        if (!this->request.has_value()) after++;
        return x::errors::NIL;
    };
    Updater updater(this->config());
    ASSERT_EVENTUALLY_TRUE([&] {
        const std::lock_guard lock{this->mu};
        return after > 2;
    }());
    updater.stop();
    EXPECT_FALSE(this->has_restarted());
    EXPECT_EQ(this->failure_message(), "");
}

/// @brief it should give up the download when the request ends, and check meanwhile.
TEST_F(UpdaterTest, EndsDuringDownload) {
    this->prepare_hangs = true;
    int checks = 0;
    this->on_check = [this, &checks](const Progress &progress) {
        if (progress.stage == STAGE_DOWNLOADING && ++checks > 3) this->request.reset();
        return x::errors::NIL;
    };
    Updater updater(this->config());
    const std::vector<std::string> want = {"prepare 0.64.0", "give up"};
    ASSERT_EVENTUALLY_TRUE(this->get_calls() == want);
    updater.stop();
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should give up the download on a stop.
TEST_F(UpdaterTest, StopsDuringDownload) {
    this->prepare_hangs = true;
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(this->get_calls().size(), 1);
    updater.stop();
    const std::vector<std::string> want = {"prepare 0.64.0", "give up"};
    EXPECT_EQ(this->get_calls(), want);
}
}
