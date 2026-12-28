// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <functional>
#include <mutex>
#include <thread>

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
        .key = x::uuid::create(),
        .version = "0.64.0",
        .tasks = {AGREED.key},
    };
    /// @brief the Driver release that the Core serves.
    std::optional<std::string> release;
    std::vector<std::string> calls;
    std::vector<RunningTask> running = {AGREED};
    std::optional<Failure> failure;
    x::errors::Error prepare_err, install_err;
    /// @brief runs in each check, with the lock held.
    std::function<x::errors::Error(const Check &)> on_check = [](const Check &) {
        return x::errors::NIL;
    };
    /// @brief the preparation waits until its breaker stops.
    bool prepare_hangs = false;

    Config config() {
        return {
            .self = {.version = "0.63.0", .updatable = true},
            .check = [this](const Check &check, const x::telem::TimeSpan)
                -> std::pair<Answer, x::errors::Error> {
                const std::lock_guard lock{this->mu};
                if (const auto err = this->on_check(check)) return {{}, err};
                if (check.stopping && !check.failure)
                    this->calls.emplace_back("confirm");
                if (check.failure.has_value()) {
                    this->failure = check.failure;
                    this->request.reset();
                }
                return {
                    {.version = this->release, .request = this->request},
                    x::errors::NIL
                };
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
            .min_uptime = x::telem::TimeSpan::ZERO(),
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
        return this->failure.has_value() ? this->failure.value().message : "";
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
    this->request.value().version = "0.63.0";
    Updater updater(this->config());
    ASSERT_EVENTUALLY_TRUE(this->has_restarted());
    updater.stop();
    const std::vector<std::string> want = {"confirm", "restart"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should get the release ready at once, but restart only after min_uptime,
/// so the service manager does not count too many starts.
TEST_F(UpdaterTest, WaitsForUptime) {
    auto cfg = this->config();
    cfg.min_uptime = 100 * x::telem::MILLISECOND;
    int waiting = 0;
    this->on_check = [&waiting](const Check &check) {
        if (check.request.has_value() && !check.stopping) waiting++;
        return x::errors::NIL;
    };
    const auto start = std::chrono::steady_clock::now();
    Updater updater(std::move(cfg));
    ASSERT_EVENTUALLY_TRUE(this->has_restarted());
    EXPECT_GE(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(100));
    updater.stop();
    // The checks go on, so the Core keeps the request.
    EXPECT_GT(waiting, 1);
    const std::vector<std::string> want =
        {"prepare 0.64.0", "confirm", "install new", "restart"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should report a release that cannot start here without the wait.
TEST_F(UpdaterTest, FailsBeforeUptime) {
    auto cfg = this->config();
    cfg.min_uptime = x::telem::HOUR;
    this->prepare_err = x::errors::Error("test", "it does not start");
    Updater updater(std::move(cfg));
    ASSERT_EVENTUALLY_EQ(this->failure_message(), "Could not get version 0.64.0 ready");
}

/// @brief it should stop no task when the release cannot start here.
TEST_F(UpdaterTest, PrepareFails) {
    this->prepare_err = x::errors::Error("test", "it does not start");
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(this->failure_message(), "Could not get version 0.64.0 ready");
    updater.stop();
    EXPECT_EQ(
        this->failure.value().description,
        "it does not start. No task was stopped."
    );
    const std::vector<std::string> want = {"prepare 0.64.0"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should stop no task when the binary stays the old one.
TEST_F(UpdaterTest, InstallFails) {
    this->install_err = x::errors::Error("test", "The disk is full.");
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(this->failure_message(), "Could not install version 0.64.0");
    updater.stop();
    EXPECT_EQ(
        this->failure.value().description,
        "The disk is full. No task was stopped."
    );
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
    EXPECT_NE(this->failure.value().description.find("next start"), std::string::npos);
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should name a task that the person did not agree to stop, and stop none.
TEST_F(UpdaterTest, UnknownTask) {
    this->running = {AGREED, LATE};
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(this->failure_message(), "A task started before the update");
    updater.stop();
    EXPECT_NE(
        this->failure.value().description.find(LATE.name + "."),
        std::string::npos
    );
    EXPECT_EQ(this->failure.value().description.find(AGREED.name), std::string::npos);
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should stop no task when one starts during the last check.
TEST_F(UpdaterTest, UnknownTaskInLastCheck) {
    this->on_check = [this](const Check &check) {
        if (check.stopping) this->running = {AGREED, LATE};
        return x::errors::NIL;
    };
    Updater updater(this->config());
    ASSERT_EVENTUALLY_EQ(this->failure_message(), "A task started before the update");
    updater.stop();
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should stop no task when one starts during the install.
TEST_F(UpdaterTest, UnknownTaskDuringInstall) {
    auto cfg = this->config();
    cfg.install = [this](const std::filesystem::path &, x::breaker::Breaker &) {
        const std::lock_guard lock{this->mu};
        this->running = {AGREED, LATE};
        return x::errors::NIL;
    };
    Updater updater(std::move(cfg));
    ASSERT_EVENTUALLY_EQ(this->failure_message(), "A task started before the update");
    updater.stop();
    EXPECT_NE(
        this->failure.value().description.find("Version 0.64.0 is in place"),
        std::string::npos
    );
    EXPECT_FALSE(this->has_restarted());
}

/// @brief it should end the request when the answer to its last check is lost, so it
/// does not act on it once it reaches the Core again.
TEST_F(UpdaterTest, LostLastAnswer) {
    this->on_check = [](const Check &check) {
        if (check.stopping && !check.failure)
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
    this->on_check = [this, &after](const Check &check) {
        if (check.stopping) this->request.reset();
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
    this->on_check = [this, &checks](const Check &check) {
        if (check.request.has_value() && ++checks > 3) this->request.reset();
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

/// @brief a Core with no request, and a rack that connects to it.
class UpdaterConnectTest : public UpdaterTest {
protected:
    x::breaker::Breaker breaker{x::breaker::Config{.name = "rack"}};

    void SetUp() override {
        this->request.reset();
        this->running.clear();
        this->release = "0.63.1";
        this->breaker.start();
    }

    void TearDown() override { this->breaker.stop(); }

    /// @returns a config that stops the rack at a restart, as the Driver does.
    Config connect_config() {
        auto cfg = this->config();
        cfg.restart = [this] {
            this->call("restart");
            this->breaker.stop();
        };
        return cfg;
    }
};

/// @brief it should update before the rack goes on when the Core has a newer patch.
TEST_F(UpdaterConnectTest, UpdatesAtConnect) {
    Updater updater(this->connect_config());
    EXPECT_FALSE(updater.connect(this->breaker).has_value());
    EXPECT_FALSE(this->breaker.running());
    const std::vector<std::string> want = {"prepare 0.63.1", "install new", "restart"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should not hold back the tasks for min_uptime at a connect.
TEST_F(UpdaterConnectTest, UpdatesAtConnectBeforeUptime) {
    auto cfg = this->connect_config();
    cfg.min_uptime = x::telem::HOUR;
    Updater updater(std::move(cfg));
    EXPECT_FALSE(updater.connect(this->breaker).has_value());
    EXPECT_TRUE(this->has_restarted());
}

/// @brief it should not update by itself while a task runs.
TEST_F(UpdaterConnectTest, RunningTask) {
    this->running = {AGREED};
    Updater updater(this->connect_config());
    EXPECT_FALSE(updater.connect(this->breaker).has_value());
    EXPECT_TRUE(this->breaker.running());
    EXPECT_TRUE(this->get_calls().empty());
}

/// @brief it should stay on its release when no service can start it again.
TEST_F(UpdaterConnectTest, NotUpdatable) {
    auto cfg = this->connect_config();
    cfg.self.updatable = false;
    Updater updater(std::move(cfg));
    EXPECT_FALSE(updater.connect(this->breaker).has_value());
    EXPECT_TRUE(this->breaker.running());
    EXPECT_TRUE(this->get_calls().empty());
}

/// @brief it should let the rack go on when the Core does not answer.
TEST_F(UpdaterConnectTest, CheckFails) {
    this->on_check = [](const Check &) { return x::errors::Error("test", "no route"); };
    Updater updater(this->connect_config());
    EXPECT_FALSE(updater.connect(this->breaker).has_value());
    EXPECT_TRUE(this->breaker.running());
}

/// @brief it should let the rack go on after a failure, and try again only at the next
/// connect.
TEST_F(UpdaterConnectTest, FailsOnceForEachConnect) {
    this->prepare_err = x::errors::Error("test", "the Core does not have it");
    int checks = 0;
    this->on_check = [&checks](const Check &) {
        checks++;
        return x::errors::NIL;
    };
    Updater updater(this->connect_config());
    const auto failure = updater.connect(this->breaker);
    EXPECT_EQ(failure.value().message, "Could not get version 0.63.1 ready");
    EXPECT_TRUE(this->breaker.running());
    int seen = 0;
    {
        const std::lock_guard lock{this->mu};
        seen = checks;
    }
    ASSERT_EVENTUALLY_TRUE([&] {
        const std::lock_guard lock{this->mu};
        return checks > seen + 3;
    }());
    EXPECT_EQ(this->get_calls().size(), 1);
    EXPECT_TRUE(updater.connect(this->breaker).has_value());
    EXPECT_EQ(this->get_calls().size(), 2);
}

/// @brief it should let the tasks start when a release of the same minor is not ready
/// in time, and try again at the next connect.
TEST_F(UpdaterConnectTest, GivesUpLateRelease) {
    this->prepare_hangs = true;
    auto cfg = this->connect_config();
    cfg.patience = 20 * x::telem::MILLISECOND;
    Updater updater(std::move(cfg));
    EXPECT_EQ(
        updater.connect(this->breaker).value().message,
        "Version 0.63.1 was not ready in time"
    );
    EXPECT_TRUE(this->breaker.running());
    // The preparation is over before the tasks start.
    const std::vector<std::string> once = {"prepare 0.63.1", "give up"};
    EXPECT_EQ(this->get_calls(), once);
    EXPECT_TRUE(updater.connect(this->breaker).has_value());
    EXPECT_EQ(this->get_calls().size(), 4);
}

/// @brief it should install nothing when the release gets ready just after the limit.
TEST_F(UpdaterConnectTest, ReadyAfterLimit) {
    auto cfg = this->connect_config();
    cfg.patience = 20 * x::telem::MILLISECOND;
    // It ignores its breaker, so it ends with a release that is good to install.
    cfg.prepare = [this](const std::string &version, x::breaker::Breaker &breaker)
        -> std::pair<std::filesystem::path, x::errors::Error> {
        this->call("prepare " + version);
        while (breaker.running())
            breaker.wait_for(x::telem::SECOND);
        return {"new", x::errors::NIL};
    };
    Updater updater(std::move(cfg));
    EXPECT_TRUE(updater.connect(this->breaker).has_value());
    int checks = 0;
    {
        const std::lock_guard lock{this->mu};
        this->on_check = [&checks](const Check &) {
            checks++;
            return x::errors::NIL;
        };
    }
    ASSERT_EVENTUALLY_TRUE([&] {
        const std::lock_guard lock{this->mu};
        return checks > 3;
    }());
    EXPECT_TRUE(this->breaker.running());
    const std::vector<std::string> want = {"prepare 0.63.1"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should wait without a limit for a release of another minor, because no
/// task can start before it.
TEST_F(UpdaterConnectTest, WaitsForAnotherMinor) {
    this->release = "0.64.0";
    this->prepare_hangs = true;
    auto cfg = this->connect_config();
    cfg.patience = x::telem::MILLISECOND;
    int checks = 0;
    this->on_check = [&checks](const Check &) {
        checks++;
        return x::errors::NIL;
    };
    Updater updater(std::move(cfg));
    std::thread stop([&] {
        // Each check is a millisecond or more after the one before.
        EXPECT_EVENTUALLY_TRUE([&] {
            const std::lock_guard lock{this->mu};
            return checks > 20;
        }());
        const std::vector<std::string> want = {"prepare 0.64.0"};
        EXPECT_EQ(this->get_calls(), want);
        this->breaker.stop();
    });
    EXPECT_FALSE(updater.connect(this->breaker).has_value());
    stop.join();
}

/// @brief it should count the first check in the limit, and end each check by it.
TEST_F(UpdaterConnectTest, LimitsChecks) {
    this->prepare_hangs = true;
    auto cfg = this->connect_config();
    cfg.patience = 50 * x::telem::MILLISECOND;
    std::vector<x::telem::TimeSpan> timeouts;
    cfg.check = [&,
                 check = cfg.check](const Check &c, const x::telem::TimeSpan timeout) {
        {
            const std::lock_guard lock{this->mu};
            timeouts.push_back(timeout);
        }
        return check(c, timeout);
    };
    Updater updater(std::move(cfg));
    EXPECT_TRUE(updater.connect(this->breaker).has_value());
    const std::lock_guard lock{this->mu};
    EXPECT_TRUE(std::ranges::any_of(timeouts, [](const x::telem::TimeSpan timeout) {
        return timeout <= 50 * x::telem::MILLISECOND;
    }));
}

/// @brief it should let the tasks start when the install fails.
TEST_F(UpdaterConnectTest, InstallFails) {
    this->install_err = x::errors::Error("test", "the disk is full");
    Updater updater(this->connect_config());
    EXPECT_EQ(
        updater.connect(this->breaker).value().message,
        "Could not install version 0.63.1"
    );
    EXPECT_TRUE(this->breaker.running());
    const std::vector<std::string> want = {"prepare 0.63.1", "install new"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should let the tasks reach the Core while it does a person's request.
TEST_F(UpdaterConnectTest, RequestInProgress) {
    this->request = Request{.key = x::uuid::create(), .version = "0.64.0"};
    this->prepare_hangs = true;
    Updater updater(this->connect_config());
    EXPECT_FALSE(updater.connect(this->breaker).has_value());
    EXPECT_TRUE(this->breaker.running());
}

/// @brief it should give up the download and return on a stop of the rack.
TEST_F(UpdaterConnectTest, StopsDuringDownload) {
    this->prepare_hangs = true;
    Updater updater(this->connect_config());
    std::thread stop([this] {
        EXPECT_EVENTUALLY_TRUE(!this->get_calls().empty());
        this->breaker.stop();
    });
    EXPECT_FALSE(updater.connect(this->breaker).has_value());
    stop.join();
    updater.stop();
    const std::vector<std::string> want = {"prepare 0.63.1", "give up"};
    EXPECT_EQ(this->get_calls(), want);
}

/// @brief it should replace another minor and an older patch or candidate, and keep a
/// newer patch and every development build.
TEST(OutdatedTest, ComparesReleases) {
    EXPECT_TRUE(outdated("0.63.0", "0.63.1"));
    EXPECT_TRUE(outdated("0.63.4", "0.64.0"));
    EXPECT_TRUE(outdated("0.64.0", "0.63.4"));
    EXPECT_TRUE(outdated("1.0.0", "0.63.4"));
    EXPECT_TRUE(outdated("0.64.0-rc.2", "0.64.0-rc.10"));
    EXPECT_TRUE(outdated("0.64.0-rc.2", "0.64.0"));
    EXPECT_FALSE(outdated("0.64.0", "0.64.0-rc.2"));
    EXPECT_FALSE(outdated("0.63.1", "0.63.1"));
    EXPECT_FALSE(outdated("0.63.2", "0.63.1"));
    EXPECT_FALSE(outdated("0.0.0", "0.63.1"));
    EXPECT_FALSE(outdated("0.63.1", "0.0.0"));
    EXPECT_FALSE(outdated("0.63.1", "next"));
}
}
