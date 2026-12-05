// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <cstdint>
#include <filesystem>
#include <fstream>
#include <string>
#include <vector>

#include "absl/crc/crc32c.h"
#include "gtest/gtest.h"

#include "client/cpp/auth/auth.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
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

/// @brief returns arguments that point the rack at a fresh state file.
x::args::Parser fresh_args(std::vector<std::string> extra) {
    std::filesystem::remove(RACK_STATE_PATH);
    std::vector<std::string> argv{"program", "--state-file", RACK_STATE_PATH};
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
/// the rack status, and leave the outbox files in place.
TEST_F(RackTest, RunsWithoutOutbox) {
    const auto dir = outbox_dir();
    std::filesystem::remove_all(dir);
    std::filesystem::create_directories(dir);
    write_future_segment(dir / "0.calls");
    x::defer::defer cleanup([&] { std::filesystem::remove_all(dir); });
    expect_outbox_failure("Update the Driver");
    ASSERT_EQ(std::filesystem::file_size(dir / "0.calls"), journal::HEADER_SIZE);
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

/// @brief it should warn once the task manager has failed for the delay, keep the
/// warning through a run that fails again soon, and clear it after a run that lasts.
TEST(WaitWarningTest, WarnsAfterTheDelayAndClearsAfterALongRun) {
    WaitWarning w(x::telem::SECOND);
    const auto t0 = x::telem::TimeStamp(x::telem::SECOND);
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
        w.failed(synnax::errors::LICENSE_MISSING, x::telem::TimeStamp(x::telem::SECOND))
            .message,
        "Waiting for a license"
    );
}

/// @brief it should clear a license warning as soon as a run reaches the Core.
TEST(WaitWarningTest, ClearsALicenseWarningOnReach) {
    WaitWarning w(x::telem::SECOND * 30);
    const auto t0 = x::telem::TimeStamp(x::telem::SECOND);
    ASSERT_FALSE(w.failed(synnax::errors::LICENSE_MISSING, t0).empty());
    const auto reached = t0 + x::telem::MILLISECOND;
    ASSERT_TRUE(w.reached(reached).at(reached).empty());
}
}
