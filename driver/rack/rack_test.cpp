// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstdint>
#include <filesystem>
#include <fstream>
#include <string>
#include <vector>

#ifndef _WIN32
#include <unistd.h>
#endif

#include "absl/crc/crc32c.h"
#include "absl/log/log_entry.h"
#include "absl/log/log_sink.h"
#include "absl/log/log_sink_registry.h"
#include "gtest/gtest.h"

#include "client/cpp/auth/auth.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/json/json.h"
#include "x/cpp/kv/kv.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/http/scan_task.h"
#include "driver/journal/journal.h"
#include "driver/outbox/outbox.h"
#include "driver/rack/rack.h"

namespace driver::rack {
const std::string RACK_DIR = (std::filesystem::temp_directory_path() /
                              ("rack-test-" + x::uuid::create().to_string()))
                                 .string();
const std::string RACK_STATE_PATH = RACK_DIR + "/state.json";

/// @brief removes the folder of the rack state file after each spec.
class RackTest : public ::testing::Test {
protected:
    void TearDown() override { std::filesystem::remove_all(RACK_DIR); }
};

/// @brief writes a segment file start at path with format version 2, which this
/// Driver cannot read.
void write_future_segment(const std::filesystem::path &path) {
    std::string header(outbox::SEGMENT_MAGIC.data(), outbox::SEGMENT_MAGIC.size());
    header += std::string("\x02\x00", 2);
    header += std::string(journal::HEADER_SIZE - 14, '\0');
    const auto crc = static_cast<std::uint32_t>(absl::ComputeCrc32c(header));
    for (int i = 0; i < 4; i++)
        header.push_back(static_cast<char>(crc >> (8 * i)));
    std::ofstream(path, std::ios::binary) << header;
}

/// @brief returns arguments that point the rack at a fresh state file, without TLS as
/// the test Core runs.
x::args::Parser fresh_args(std::vector<std::string> extra) {
    std::filesystem::remove(RACK_STATE_PATH);
    std::vector<std::string> argv{
        "program",
        "--state-file",
        RACK_STATE_PATH,
        "--insecure",
        "true",
    };
    argv.insert(argv.end(), extra.begin(), extra.end());
    return x::args::Parser(argv);
}

/// @brief returns arguments that run the Driver of rack through pipe.
x::args::Parser piped_args(
    const synnax::Synnax &client,
    const synnax::rack::Rack &rack,
    const CorePipe &pipe
) {
    const auto conn = test_client_config();
    auto args = fresh_args({
        "--host",
        "127.0.0.1",
        "--port",
        std::to_string(pipe.port),
        "--username",
        conn.username,
        "--password",
        conn.password,
    });
    const auto kv = ASSERT_NIL_P(
        x::kv::JSONFile::open_file({
            .path = RACK_STATE_PATH,
            .dir_mode = std::filesystem::perms::owner_all,
            .file_mode = std::filesystem::perms::owner_read |
                         std::filesystem::perms::owner_write,
        })
    );
    const auto cluster_key = client.connectivity->check().cluster_key;
    EXPECT_NIL(kv->set(
        "remote_info",
        x::json::json{{"rack_key", rack.key}, {"cluster_key", cluster_key}}.dump()
    ));
    return args;
}

/// @brief a rack config that reaches the Core again within milliseconds.
const x::breaker::Config FAST_RETRY{
    .name = "driver",
    .base_interval = x::telem::MILLISECOND,
    .max_retries = 2,
    .scale = 1,
    .max_interval = x::telem::MILLISECOND,
};

/// @brief it should stop without an error while it waits to reach the Core again.
TEST_F(RackTest, StopDuringReconnectReportsNoError) {
    auto args = fresh_args({"--port", "1"});
    std::atomic shut_down = false;
    Rack r;
    r.start(args, [&] { shut_down = true; });
    // The rack creates its state file just before it first tries to reach the Core.
    ASSERT_EVENTUALLY_TRUE(std::filesystem::exists(RACK_STATE_PATH));
    ASSERT_NIL(r.stop());
    ASSERT_FALSE(shut_down);
}

/// @brief it should call on_shutdown and return the error that stopped it.
TEST_F(RackTest, FatalErrorStopsRack) {
    const auto conn = test_client_config();
    auto args = fresh_args({
        "--host",
        conn.host,
        "--port",
        std::to_string(conn.port),
        "--username",
        "rack-test-nobody",
        "--password",
        "wrong",
    });
    std::atomic shut_down = false;
    Rack r;
    r.start(args, [&] { shut_down = true; });
    ASSERT_EVENTUALLY_TRUE(shut_down.load());
    ASSERT_OCCURRED_AS(r.stop(), synnax::auth::ERR_INVALID_CREDENTIALS);
}

/// @returns whether the Core holds a running status for rack.
bool running(const synnax::Synnax &client, const synnax::rack::Rack &rack) {
    const synnax::rack::RetrieveOptions opts{.include_status = true};
    const auto [remote, err] = client.racks.retrieve(rack.key, opts);
    return !err && remote.status.has_value() && remote.status->details.running;
}

/// @brief a rack config that retries with no limit of its own every 50 ms.
const x::breaker::Config UNLIMITED_RETRY{
    .name = "driver",
    .base_interval = x::telem::MILLISECOND * 50,
    .max_retries = x::breaker::RETRY_INFINITELY,
    .scale = 1,
    .max_interval = x::telem::MILLISECOND * 50,
};

/// @returns arguments for a rack that cannot reach the Core, with retry as the retry
/// settings of its config file.
x::args::Parser unreachable_args(const std::string &retry) {
    const std::string config_path = RACK_DIR + "/config.json";
    std::filesystem::create_directories(RACK_DIR);
    std::ofstream(config_path) << R"({"retry": )" << retry << "}";
    return fresh_args({"--port", "1", "--config", config_path});
}

/// @brief it should stop once the startup timeout of its config file passes when it
/// cannot reach the Core before its first run.
TEST_F(RackTest, StopsAfterTheStartupTimeout) {
    auto args = unreachable_args(R"({"startup_timeout": 0.3})");
    std::atomic shut_down = false;
    Rack r(UNLIMITED_RETRY);
    r.start(args, [&] { shut_down = true; });
    ASSERT_EVENTUALLY_TRUE(shut_down.load());
    ASSERT_OCCURRED_AS(r.stop(), freighter::UNREACHABLE);
}

/// @brief it should keep waiting for the Core before its first run when the startup
/// timeout is zero.
TEST_F(RackTest, WaitsWithNoLimitForAZeroStartupTimeout) {
    auto args = unreachable_args(R"({"startup_timeout": 0})");
    std::atomic shut_down = false;
    Rack r(UNLIMITED_RETRY);
    r.start(args, [&] { shut_down = true; });
    std::this_thread::sleep_for(std::chrono::seconds(1));
    ASSERT_FALSE(shut_down);
    ASSERT_NIL(r.stop());
}

/// @brief it should keep waiting for an unreachable Core past its retry limit after its
/// first run.
TEST_F(RackTest, WaitsForAnUnreachableCorePastTheRetryLimit) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("outage rack"));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    std::atomic shut_down = false;
    Rack r(FAST_RETRY);
    r.start(args, [&] { shut_down = true; });
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        running(client, rack),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    pipe.pause();
    std::this_thread::sleep_for(std::chrono::seconds(1));
    ASSERT_FALSE(shut_down);
    pipe.resume();
    ASSERT_NIL(r.stop());
}

/// @brief the time within which the Driver says that it stops.
const auto STOP_LIMIT = 5 * x::telem::SECOND;

/// @brief stops r, which must report no error.
/// @returns how long the stop took.
x::telem::TimeSpan time_stop(Rack &r) {
    const auto start = x::telem::Timestamp::now();
    EXPECT_NIL(r.stop());
    const auto took = x::telem::Timestamp::now() - start;
    testing::Test::RecordProperty("stop_ms", took.milliseconds());
    return took;
}

/// @brief it should give the closing calls 3 s, and 1 s after the tasks stopped when
/// that is later.
TEST(ClosingDeadlineTest, FollowsTheStopOfTheTasks) {
    using std::chrono::milliseconds;
    const auto stop = std::chrono::steady_clock::now();
    EXPECT_EQ(closing_deadline(stop, stop), stop + milliseconds(3000));
    EXPECT_EQ(
        closing_deadline(stop, stop + milliseconds(2000)),
        stop + milliseconds(3000)
    );
    EXPECT_EQ(
        closing_deadline(stop, stop + milliseconds(2600)),
        stop + milliseconds(3600)
    );
    EXPECT_EQ(
        closing_deadline(stop, stop + milliseconds(9000)),
        stop + milliseconds(10000)
    );
}

/// @brief it should stop within its limit while it connects to a Core that does not
/// answer.
TEST_F(RackTest, StopsSoonWhileItReconnectsToASilentCore) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("silent reconnect rack"));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    Rack r(FAST_RETRY);
    r.start(args, [] {});
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        running(client, rack),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    pipe.hold();
    ASSERT_EVENTUALLY_GE(pipe.held(), 1);
    EXPECT_LT(time_stop(r), STOP_LIMIT);
}

/// @brief it should stop within its limit while the Core refuses its connections.
TEST_F(RackTest, StopsSoonAfterACoreKill) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("killed core rack"));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    Rack r(FAST_RETRY);
    r.start(args, [] {});
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        running(client, rack),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    pipe.pause();
    EXPECT_LT(time_stop(r), STOP_LIMIT);
}

/// @brief it should stop within its limit when its connections went silent and it has
/// not found the loss.
TEST_F(RackTest, StopsSoonAfterASilentLossOfTheCore) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("silent loss rack"));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    Rack r(FAST_RETRY);
    r.start(args, [] {});
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        running(client, rack),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    pipe.stall();
    // A heartbeat is now in flight with no answer.
    ASSERT_EVENTUALLY_GE(pipe.lost(), 1);
    EXPECT_LT(time_stop(r), STOP_LIMIT);
}

/// @brief it should stop within its limit while its first load waits for a Core that
/// does not answer.
TEST_F(RackTest, StopsSoonWhileItsFirstLoadWaitsForASilentCore) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("silent load rack"));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    pipe.hold();
    Rack r(FAST_RETRY);
    r.start(args, [] {});
    ASSERT_EVENTUALLY_GE(pipe.held(), 1);
    EXPECT_LT(time_stop(r), STOP_LIMIT);
}

/// @brief it should write the last status of each task when it stops while the Core
/// answers.
TEST_F(RackTest, WritesTheLastStatusesOnAStop) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("healthy stop rack"));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    Rack r(FAST_RETRY);
    r.start(args, [] {});
    const auto tasks = [&] {
        return ASSERT_NIL_P(rack.tasks.retrieve(
            synnax::task::Where{},
            synnax::task::RetrieveOptions{.include_status = true}
        ));
    };
    const auto count_running = [&] {
        return std::ranges::count_if(tasks(), [](const auto &t) {
            return t.status.has_value() && t.status->details.running;
        });
    };
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        count_running(),
        2,
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    EXPECT_LT(time_stop(r), STOP_LIMIT);
    EXPECT_EQ(count_running(), 0);
}

/// @brief it should keep running when the Core resets its streams.
TEST_F(RackTest, KeepsRunningThroughAStreamReset) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("reset rack"));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    std::atomic shut_down = false;
    Rack r(FAST_RETRY);
    r.start(args, [&] { shut_down = true; });
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        running(client, rack),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    pipe.reset();
    std::this_thread::sleep_for(std::chrono::seconds(1));
    ASSERT_FALSE(shut_down);
    ASSERT_NIL(r.stop());
}

/// @brief it should leave a scanner disabled during a Core outage stopped once the Core
/// is back, with a status that names the state.
TEST_F(RackTest, ScannerDisabledDuringAnOutageStaysStopped) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("scanner outage rack"));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    Rack r(FAST_RETRY);
    r.start(args, [] {});
    const auto scanner = [&] {
        auto tasks = ASSERT_NIL_P(rack.tasks.retrieve(
            synnax::task::Where{.type = http::SCAN_TASK_TYPE},
            synnax::task::RetrieveOptions{.include_status = true}
        ));
        EXPECT_LE(tasks.size(), 1);
        return tasks.empty() ? synnax::task::Task{} : tasks[0];
    };
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            const auto t = scanner();
            return t.status.has_value() && t.status->details.running;
        }(),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    pipe.pause();
    ASSERT_NIL(client.tasks.dispatch(
        scanner().key,
        {synnax::task::set({.path = {"config", "disabled"}, .value = true})}
    ));
    pipe.resume();
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            const auto t = scanner();
            return t.status.has_value() && t.status->message == "Scanner disabled";
        }(),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    const auto status = scanner().status.value();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_DISABLED);
    EXPECT_FALSE(status.details.running);
    ASSERT_NIL(r.stop());
}

/// @brief returns the HTTP scanner task of rack with its status, or an empty task when
/// the rack has none yet.
synnax::task::Task http_scanner(const synnax::rack::Rack &rack) {
    auto tasks = ASSERT_NIL_P(rack.tasks.retrieve(
        synnax::task::Where{.type = http::SCAN_TASK_TYPE},
        synnax::task::RetrieveOptions{.include_status = true}
    ));
    EXPECT_LE(tasks.size(), 1);
    return tasks.empty() ? synnax::task::Task{} : tasks[0];
}

/// @brief returns the message of the status of rack, or an empty string when it has
/// none.
std::string rack_message(const synnax::Synnax &client, const synnax::rack::Rack &rack) {
    const auto [remote, err] = client.racks.retrieve(
        rack.key,
        synnax::rack::RetrieveOptions{.include_status = true}
    );
    return err || !remote.status.has_value() ? "" : remote.status->message;
}

/// @brief counts the error lines that contain text while in scope.
class ErrorCounter final : public absl::LogSink {
    const std::string text;
    std::atomic<size_t> lines = 0;

public:
    explicit ErrorCounter(std::string text): text(std::move(text)) {
        absl::AddLogSink(this);
    }

    ~ErrorCounter() override { absl::RemoveLogSink(this); }

    void Send(const absl::LogEntry &entry) override {
        if (entry.log_severity() == absl::LogSeverity::kError &&
            entry.text_message().contains(this->text))
            ++this->lines;
    }

    [[nodiscard]] size_t count() const { return this->lines.load(); }
};

/// @brief it should keep a running task through a reconnect to a Core on another minor,
/// report that the Driver needs an update, and run as before once the Core is
/// compatible again.
TEST_F(RackTest, KeepsTasksRunningWhenTheCoreIsOnANewMinor) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("new minor rack"));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    std::atomic compatible = true;
    std::atomic shut_down = false;
    std::atomic<size_t> checks = 0;
    Rack r(FAST_RETRY, [&](const std::string &) {
        ++checks;
        return compatible.load();
    });
    r.start(args, [&] { shut_down = true; });
    const auto scanner_running = [&] {
        const auto t = http_scanner(rack);
        return t.status.has_value() && t.status->details.running;
    };
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        scanner_running(),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    pipe.pause();
    compatible = false;
    pipe.resume();
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        rack_message(client, rack),
        NEEDS_UPDATE_MSG,
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    // The rack waits between the checks of a Core on another minor without a log
    // line for each check.
    const ErrorCounter retries("retry");
    const auto checked = checks.load();
    ASSERT_EVENTUALLY_GE(checks.load(), checked + 5);
    ASSERT_EQ(retries.count(), 0);
    ASSERT_FALSE(shut_down);
    ASSERT_TRUE(scanner_running());
    compatible = true;
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        rack_message(client, rack),
        "Driver is running",
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    ASSERT_TRUE(scanner_running());
    ASSERT_FALSE(shut_down);
    ASSERT_NIL(r.stop());
}

/// @brief it should wait out an interrupted error only while it reconnects.
TEST_F(RackTest, WaitsOutAnInterruptedErrorOnlyWhileReconnecting) {
    ASSERT_TRUE(waits_out(freighter::UNREACHABLE, false));
    ASSERT_TRUE(waits_out(synnax::errors::INTERRUPTED, true));
    ASSERT_FALSE(waits_out(synnax::errors::INTERRUPTED, false));
    ASSERT_FALSE(waits_out(x::errors::VALIDATION, true));
}

/// @brief returns arguments that log the rack in to the test Core.
x::args::Parser core_args() {
    const auto conn = test_client_config();
    return fresh_args({
        "--host",
        conn.host,
        "--port",
        std::to_string(conn.port),
        "--username",
        conn.username,
        "--password",
        conn.password,
    });
}

/// @brief returns the outbox directory of the rack under test.
std::filesystem::path outbox_dir() {
    return std::filesystem::path(RACK_STATE_PATH).parent_path() / DATA_DIR / OUTBOX_DIR;
}

/// @brief it should open the outbox in the data directory.
TEST_F(RackTest, OpensOutbox) {
    std::filesystem::remove_all(outbox_dir());
    auto args = core_args();
    Rack r;
    r.start(args);
    ASSERT_EVENTUALLY_TRUE(std::filesystem::exists(outbox_dir()));
    ASSERT_NIL(r.stop());
}

/// @brief starts a rack on a new Core rack and waits until the rack status reports
/// that the outbox failed to open with a description that contains fix.
void expect_outbox_failure(const std::string &fix) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("outbox rack"));
    auto args = core_args();
    const auto kv = ASSERT_NIL_P(
        x::kv::JSONFile::open_file({
            .path = RACK_STATE_PATH,
            .dir_mode = std::filesystem::perms::owner_all,
            .file_mode = std::filesystem::perms::owner_read |
                         std::filesystem::perms::owner_write,
        })
    );
    ASSERT_NIL(kv->set(
        "remote_info",
        x::json::json{
            {"rack_key", rack.key},
            {"cluster_key", client.connectivity->check().cluster_key}
        }.dump()
    ));
    std::atomic shut_down = false;
    Rack r;
    r.start(args, [&] { shut_down = true; });
    const auto reported = [&] {
        const synnax::rack::RetrieveOptions opts{.include_status = true};
        const auto [remote, err] = client.racks.retrieve(rack.key, opts);
        return !err && remote.status.has_value() &&
               remote.status->message == OUTBOX_FAILURE_MSG &&
               remote.status->variant == synnax::status::VARIANT_ERROR &&
               remote.status->description.contains(fix) &&
               remote.status->description.contains("or use ranges fail to start") &&
               remote.status->details.running;
    };
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        reported(),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    ASSERT_FALSE(shut_down);
    ASSERT_NIL(r.stop());
}

/// @brief it should keep running without the outbox when it cannot open, report why in
/// the rack status, and leave the outbox and status key files in place.
TEST_F(RackTest, RunsWithoutOutbox) {
    const auto dir = outbox_dir();
    std::filesystem::remove_all(dir);
    std::filesystem::create_directories(dir);
    write_future_segment(dir / "0.calls");
    // A save of another Driver that holds the outbox can leave this temp.
    const auto keys_temp = dir.parent_path() / (arc::status::KEYS_FILE + ".tmp");
    std::ofstream(keys_temp) << "temp of another Driver";
    x::defer::defer cleanup([&] { std::filesystem::remove_all(dir); });
    expect_outbox_failure("Update the Driver");
    ASSERT_EQ(std::filesystem::file_size(dir / "0.calls"), journal::HEADER_SIZE);
    ASSERT_TRUE(std::filesystem::exists(keys_temp));
    std::filesystem::remove(keys_temp);
}

/// @brief it should keep running without the outbox when it cannot create the data
/// directory.
TEST_F(RackTest, RunsWithoutDataDirectory) {
    const auto data = outbox_dir().parent_path();
    std::filesystem::remove_all(data);
    std::filesystem::create_directories(data.parent_path());
    std::ofstream(data) << "x";
    x::defer::defer cleanup([&] { std::filesystem::remove_all(data); });
    expect_outbox_failure("Make sure that the Driver can write to");
}

/// @brief it should report the outbox calls of another cluster that it deleted in the
/// rack status.
TEST_F(RackTest, ReportsDeletedOutboxCallsOfAnotherCluster) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("other cluster rack"));
    auto args = core_args();
    const auto kv = ASSERT_NIL_P(
        x::kv::JSONFile::open_file({
            .path = RACK_STATE_PATH,
            .dir_mode = std::filesystem::perms::owner_all,
            .file_mode = std::filesystem::perms::owner_read |
                         std::filesystem::perms::owner_write,
        })
    );
    ASSERT_NIL(kv->set(
        "remote_info",
        x::json::json{
            {"rack_key", rack.key},
            {"cluster_key", client.connectivity->check().cluster_key}
        }.dump()
    ));
    const auto dir = outbox_dir();
    std::filesystem::remove_all(dir);
    x::defer::defer cleanup([&] { std::filesystem::remove_all(dir); });
    {
        const auto outbox = ASSERT_NIL_P(
            outbox::Outbox::open({
                .dir = dir,
                .cluster = x::uuid::create(),
                .check_cluster = [] { return freighter::UNREACHABLE; },
            })
        );
        ASSERT_NIL(
            outbox->end_range(x::uuid::create(), x::telem::Timestamp::now(), nullptr)
        );
    }
    Rack r;
    r.start(args, [] {});
    const auto reported = [&] {
        const synnax::rack::RetrieveOptions opts{.include_status = true};
        const auto [remote, err] = client.racks.retrieve(rack.key, opts);
        return !err && remote.status.has_value() &&
               remote.status->message == OUTBOX_LOST_MSG &&
               remote.status->description.contains("deleted 1 Arc status sets");
    };
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        reported(),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    ASSERT_NIL(r.stop());
}

/// @brief it should drain its spool to the Core, and report the spooled frames that
/// the Core refuses in the rack status.
TEST_F(RackTest, DrainsItsSpoolAndReportsRefusedFrames) {
    auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("spool rack"));
    const auto [index, data] = create_indexed_pair(client);
    const auto cluster_key = client.connectivity->check().cluster_key;
    const auto cluster = ASSERT_NIL_P(x::uuid::UUID::parse(cluster_key));
    auto args = core_args();
    const auto kv = ASSERT_NIL_P(
        x::kv::JSONFile::open_file({
            .path = RACK_STATE_PATH,
            .dir_mode = std::filesystem::perms::owner_all,
            .file_mode = std::filesystem::perms::owner_read |
                         std::filesystem::perms::owner_write,
        })
    );
    ASSERT_NIL(kv->set(
        "remote_info",
        x::json::json{{"rack_key", rack.key}, {"cluster_key", cluster_key}}.dump()
    ));
    const auto dir = std::filesystem::path(RACK_STATE_PATH).parent_path() / DATA_DIR /
                     SPOOL_DIR;
    constexpr size_t frames = 5;
    {
        std::filesystem::create_directories(dir);
        const auto spool = ASSERT_NIL_P(spool::Spool::open({.dir = dir}));
        const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
        // The Core stores the first segment and refuses the second as an overlap.
        for (int segment = 0; segment < 2; segment++) {
            const auto writer = ASSERT_NIL_P(spool->open_writer({
                .cluster = cluster,
                .channels = {index.key, data.key},
                .indexes = {index.key, index.key},
                .data_types = {x::telem::TIMESTAMP_T, x::telem::FLOAT32_T},
                .subject = {.key = "rack_test", .name = "rack_test"},
            }));
            for (size_t i = 0; i < frames; i++) {
                x::telem::Frame fr;
                fr.emplace(index.key, x::telem::Series(start + i * x::telem::SECOND));
                fr.emplace(data.key, x::telem::Series(1.5f));
                ASSERT_NIL(writer->write(fr));
            }
            ASSERT_NIL(writer->close());
        }
    }
    Rack r;
    r.start(args);
    const auto reported = [&] {
        const synnax::rack::RetrieveOptions opts{.include_status = true};
        const auto [remote, err] = client.racks.retrieve(rack.key, opts);
        return !err && remote.status.has_value() &&
               remote.status->message == "Dropped spooled frames" &&
               remote.status->description.starts_with(
                   "The Core refused " + std::to_string(frames) + " spooled frames"
               );
    };
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        reported(),
        std::chrono::seconds(30),
        std::chrono::milliseconds(100)
    );
    ASSERT_NIL(r.stop());
    for (const auto &entry: std::filesystem::directory_iterator(dir))
        ASSERT_NE(entry.path().extension(), ".seg");
}

/// @brief returns a config for the test Core and its cluster whose state directory is
/// new.
Config open_outbox_config() {
    Config cfg;
    cfg.connection = test_client_config();
    cfg.remote_info.cluster_key = ASSERT_NIL_P(
        x::uuid::UUID::parse(new_test_client().connectivity->check().cluster_key)
    );
    cfg.state_dir = std::filesystem::temp_directory_path() /
                    ("open_outbox_" + x::uuid::create().to_string());
    return cfg;
}

/// @brief it should remove the temp file of a keys save that a crash stopped.
TEST(OpenOutboxTest, RemovesAKeysTemp) {
    auto cfg = open_outbox_config();
    x::defer::defer cleanup([&] { std::filesystem::remove_all(cfg.state_dir); });
    const auto data = cfg.state_dir / DATA_DIR;
    std::filesystem::create_directories(data);
    const auto temp = data / (arc::status::KEYS_FILE + ".tmp");
    std::ofstream(temp) << "partial";
    const auto outbox = open_outbox(cfg, cfg.new_client());
    ASSERT_NE(outbox, nullptr);
    ASSERT_NE(ASSERT_NIL_P(cfg.status_keys_store), nullptr);
    ASSERT_FALSE(std::filesystem::exists(temp));
}

/// @brief it should start a damaged keys file with no keys, and warn until a key
/// saves.
TEST(OpenOutboxTest, WarnsOfADamagedKeysFile) {
    auto cfg = open_outbox_config();
    x::defer::defer cleanup([&] { std::filesystem::remove_all(cfg.state_dir); });
    const auto data = cfg.state_dir / DATA_DIR;
    std::filesystem::create_directories(data);
    const auto path = data / arc::status::KEYS_FILE;
    std::ofstream(path, std::ios::binary) << std::string(2 * journal::HEADER_SIZE, 'x');
    const auto outbox = open_outbox(cfg, cfg.new_client());
    ASSERT_NE(outbox, nullptr);
    ASSERT_NE(ASSERT_NIL_P(cfg.status_keys_store), nullptr);
    const auto health = cfg.keys_alert->get().value_or(status::Health{});
    EXPECT_EQ(health.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(health.message, KEYS_WARNING_MSG);
    EXPECT_TRUE(health.description.contains(path.string()));
    ::grpc::status::SetByKeyOrNameRequest req;
    req.set_key_or_name("open_outbox_" + x::uuid::create().to_string());
    req.set_message("msg");
    req.set_variant("info");
    req.set_time(x::telem::Timestamp::now().nanoseconds());
    ASSERT_NIL(outbox->set_status(req, nullptr));
    ASSERT_EVENTUALLY_FALSE(cfg.keys_alert->get().has_value());
    EXPECT_TRUE(std::filesystem::exists(arc::status::damaged_path(path)));
}

/// @brief it should warn once the outbox fails to write a call to its disk.
TEST(OpenOutboxTest, WarnsOfAFailedWrite) {
    auto cfg = open_outbox_config();
    x::defer::defer cleanup([&] { std::filesystem::remove_all(cfg.state_dir); });
    std::atomic<bool> failing = false;
    std::atomic<int> failed_syncs = 0;
    cfg.outbox.sync_interval = 10 * x::telem::MILLISECOND;
    cfg.outbox.on_sync = [&](const x::errors::Error &err) {
        if (!failing) return err;
        ++failed_syncs;
        return x::errors::Error(journal::BASE_ERROR, "disk failed");
    };
    const auto outbox = open_outbox(cfg, cfg.new_client());
    ASSERT_NE(outbox, nullptr);
    const auto set_of = [](const std::string &message) {
        ::grpc::status::SetByKeyOrNameRequest req;
        req.set_key_or_name("open_outbox_" + x::uuid::create().to_string());
        req.set_message(message);
        req.set_variant("info");
        req.set_time(x::telem::Timestamp::now().nanoseconds());
        return req;
    };
    failing = true;
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_EVENTUALLY_GE(failed_syncs.load(), 1);
    ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
    ASSERT_EVENTUALLY_TRUE(cfg.outbox_write_alert->get().has_value());
    const auto health = cfg.outbox_write_alert->get().value_or(status::Health{});
    EXPECT_EQ(health.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(health.message, OUTBOX_WRITE_MSG);
    EXPECT_TRUE(health.description.contains("disk failed")) << health.description;
    failing = false;
}

/// @brief it should run without an outbox when the data directory cannot exist.
TEST(OpenOutboxTest, ReportsAnUncreatableDataDirectory) {
    auto cfg = open_outbox_config();
    x::defer::defer cleanup([&] { std::filesystem::remove_all(cfg.state_dir); });
    std::filesystem::create_directories(cfg.state_dir);
    std::ofstream(cfg.state_dir / DATA_DIR) << "not a directory";
    ASSERT_EQ(open_outbox(cfg, cfg.new_client()), nullptr);
    ASSERT_MATCHES(cfg.outbox_err, STATE_ERROR);
    ASSERT_EQ(cfg.status_keys_store.first, nullptr);
    ASSERT_MATCHES(cfg.status_keys_store.second, STATE_ERROR);
}

/// @brief it should keep the outbox open and tell the user to let the Driver read a
/// keys file it cannot read.
TEST(OpenOutboxTest, ReportsAnUnreadableKeysFile) {
    auto cfg = open_outbox_config();
    x::defer::defer cleanup([&] { std::filesystem::remove_all(cfg.state_dir); });
#ifdef _WIN32
    GTEST_SKIP() << "POSIX modes do not apply on Windows";
#else
    if (geteuid() == 0) GTEST_SKIP() << "root reads any file";
    const auto path = cfg.state_dir / DATA_DIR / arc::status::KEYS_FILE;
    std::filesystem::create_directories(path.parent_path());
    std::ofstream(path) << "keys";
    std::filesystem::permissions(path, std::filesystem::perms::none);
    const auto outbox = open_outbox(cfg, cfg.new_client());
    ASSERT_NE(outbox, nullptr);
    const auto &[keys, err] = cfg.status_keys_store;
    ASSERT_EQ(keys, nullptr);
    ASSERT_TRUE(err.data().contains("can read " + path.string())) << err;
    ASSERT_FALSE(cfg.keys_alert->get().has_value());
#endif
}

/// @brief it should save the key of each set that the Core resolves.
TEST(OpenOutboxTest, SavesTheKeyOfAResolvedSet) {
    auto cfg = open_outbox_config();
    x::defer::defer cleanup([&] { std::filesystem::remove_all(cfg.state_dir); });
    const auto outbox = open_outbox(cfg, cfg.new_client());
    ASSERT_NE(outbox, nullptr);
    const auto keys = ASSERT_NIL_P(cfg.status_keys_store);
    const auto name = "open_outbox_" + x::uuid::create().to_string();
    ::grpc::status::SetByKeyOrNameRequest req;
    req.set_key_or_name(name);
    req.set_message("msg");
    req.set_variant("info");
    req.set_time(x::telem::Timestamp::now().nanoseconds());
    ASSERT_NIL(outbox->set_status(req, nullptr));
    ASSERT_EVENTUALLY_FALSE(keys->get(name).empty());
}

/// @brief it should warn once the task manager has failed for the delay, keep the
/// warning through a run that fails again soon, and clear it after a run that lasts.
TEST(WaitWarningTest, WarnsAfterTheDelayAndClearsAfterALongRun) {
    WaitWarning w(x::telem::SECOND);
    const auto t0 = x::telem::Timestamp(x::telem::SECOND);
    ASSERT_TRUE(w.failed(freighter::TRANSPORT, t0).empty());
    const auto shown = w.failed(freighter::TRANSPORT, t0 + x::telem::SECOND);
    ASSERT_EQ(shown.message, "Failed to reach the Core");
    const auto short_run = t0 + x::telem::SECOND + x::telem::MILLISECOND * 100;
    ASSERT_FALSE(w.reached(short_run).at(short_run).empty());
    ASSERT_FALSE(w.failed(freighter::TRANSPORT, short_run + x::telem::MILLISECOND)
                     .at(short_run + x::telem::SECOND * 5)
                     .empty());
    const auto long_run = short_run + x::telem::SECOND * 2;
    ASSERT_TRUE(w.reached(long_run).at(long_run + x::telem::SECOND).empty());
}

/// @brief it should warn at once for a license error.
TEST(WaitWarningTest, WarnsAtOnceForALicense) {
    WaitWarning w(x::telem::SECOND);
    ASSERT_EQ(
        w.failed(synnax::errors::LICENSE_MISSING, x::telem::Timestamp(x::telem::SECOND))
            .message,
        "Waiting for a license"
    );
}

/// @brief it should clear a license warning as soon as a run reaches the Core.
TEST(WaitWarningTest, ClearsALicenseWarningOnReach) {
    WaitWarning w(x::telem::SECOND * 30);
    const auto t0 = x::telem::Timestamp(x::telem::SECOND);
    ASSERT_FALSE(w.failed(synnax::errors::LICENSE_MISSING, t0).empty());
    const auto reached = t0 + x::telem::MILLISECOND;
    ASSERT_TRUE(w.reached(reached).at(reached).empty());
}

/// @brief returns the API key saved in the rack state file, or an empty string.
std::string saved_api_key() {
    const auto kv = ASSERT_NIL_P(
        x::kv::JSONFile::open_file({
            .path = RACK_STATE_PATH,
            .dir_mode = std::filesystem::perms::owner_all,
            .file_mode = std::filesystem::perms::owner_read |
                         std::filesystem::perms::owner_write,
        })
    );
    std::string params;
    if (kv->get("conn_params", params)) return "";
    return x::json::json::parse(params).value("api_key", "");
}

/// @brief it should save the key it rotates to its state file, and log in with it.
TEST_F(RackTest, SavesRotatedKeyToStateFile) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("rotating rack"));
    // Rotation comes halfway through the lifetime, two seconds in.
    const auto key = ASSERT_NIL_P(client.api_keys.create(
        "rotating key",
        synnax::rack::resource_id(rack.key),
        4 * x::telem::SECOND
    ));
    CorePipe pipe(test_client_config().port);
    auto args = piped_args(client, rack, pipe);
    auto conn = test_client_config();
    conn.port = pipe.port;
    conn.username.clear();
    conn.password.clear();
    conn.api_key = key.token;
    ASSERT_NIL(Config::save_api_key(args, conn));
    auto run_args = x::args::Parser(
        std::vector<std::string>{
            "program",
            "--state-file",
            RACK_STATE_PATH,
            "--renew-lead",
            "0.5",
        }
    );
    Rack r;
    r.start(run_args, [] {});
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        saved_api_key() != key.token && !saved_api_key().empty(),
        std::chrono::seconds(15),
        std::chrono::milliseconds(100)
    );
    ASSERT_NIL(r.stop());
    auto rotated_conn = test_client_config();
    rotated_conn.username.clear();
    rotated_conn.password.clear();
    rotated_conn.api_key = saved_api_key();
    const auto rotated = synnax::Synnax(rotated_conn);
    ASSERT_NIL(rotated.auth->authenticate());
}

/// @brief it should show an API key warning from the key renewer on the rack status.
TEST_F(RackTest, ShowsAPIKeyWarningOnRackStatus) {
    const auto client = new_test_client();
    const auto rack = ASSERT_NIL_P(client.racks.create("expiring rack"));
    // A key from a flag is not saved, so the renewer warns at the renew time, three
    // seconds in.
    const auto key = ASSERT_NIL_P(client.api_keys.create(
        "expiring key",
        synnax::rack::resource_id(rack.key),
        x::telem::MINUTE
    ));
    const auto conn = test_client_config();
    auto args = fresh_args({
        "--host",
        conn.host,
        "--port",
        std::to_string(conn.port),
        "--api-key",
        key.token,
        "--renew-lead",
        "0.95",
    });
    const auto kv = ASSERT_NIL_P(
        x::kv::JSONFile::open_file({
            .path = RACK_STATE_PATH,
            .dir_mode = std::filesystem::perms::owner_all,
            .file_mode = std::filesystem::perms::owner_read |
                         std::filesystem::perms::owner_write,
        })
    );
    ASSERT_NIL(kv->set(
        "remote_info",
        x::json::json{
            {"rack_key", rack.key},
            {"cluster_key", client.connectivity->check().cluster_key}
        }.dump()
    ));
    Rack r;
    r.start(args, [] {});
    const auto warned = [&] {
        const synnax::rack::RetrieveOptions opts{.include_status = true};
        const auto [remote, err] = client.racks.retrieve(rack.key, opts);
        return !err && remote.status.has_value() &&
               remote.status->variant == synnax::status::VARIANT_WARNING &&
               remote.status->message == "API key expires soon";
    };
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        warned(),
        std::chrono::seconds(15),
        std::chrono::milliseconds(100)
    );
    ASSERT_NIL(r.stop());
    ASSERT_NIL(client.api_keys.del({key.key.key}));
}
}
