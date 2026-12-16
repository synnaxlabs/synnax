// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <condition_variable>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <unordered_map>
#include <vector>

#include "absl/base/log_severity.h"
#include "absl/log/scoped_mock_log.h"
#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "client/cpp/connection/checker.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/connectivity/connectivity.pb.h"

namespace synnax::connection {
grpc::connectivity::CheckResponse make_response(
    const std::string &cluster_key = "test-cluster",
    const std::string &node_version = "0.54.0",
    const int64_t node_time = 0
) {
    grpc::connectivity::CheckResponse res;
    res.set_cluster_key(cluster_key);
    res.set_node_version(node_version);
    res.set_node_time(
        node_time != 0 ? node_time : x::telem::Timestamp::now().nanoseconds()
    );
    return res;
}

using MockClient = freighter::testutil::
    UnaryClient<grpc::connectivity::CheckRequest, grpc::connectivity::CheckResponse>;

/// @brief returns a client that answers each check with res and the matching error in
/// errs.
std::unique_ptr<MockClient> mock_client(
    const grpc::connectivity::CheckResponse &res,
    std::vector<x::errors::Error> errs = {x::errors::NIL, x::errors::NIL}
) {
    return std::make_unique<MockClient>(std::vector(errs.size(), res), std::move(errs));
}

TEST(TestVersionsCompatible, EqualMinor) {
    EXPECT_TRUE(versions_compatible("0.59.2", "0.59.0"));
    EXPECT_FALSE(versions_compatible("0.59.2", "0.60.0"));
}

TEST(TestVersionsCompatible, MalformedVersion) {
    EXPECT_FALSE(versions_compatible("", "0.59.0"));
    EXPECT_FALSE(versions_compatible("0.59.0", "nightly"));
    EXPECT_FALSE(versions_compatible("", ""));
}

TEST(TestVersionsCompatible, DevBuild) {
    EXPECT_TRUE(versions_compatible("0.0.0-dev", "0.59.0"));
    EXPECT_TRUE(versions_compatible("0.59.0", "0.0.0-abc1234"));
}

TEST(TestChecker, ConnectedOnValidResponse) {
    auto res = make_response();
    auto mock = mock_client(res);
    auto checker = Checker(
        std::move(mock),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0")
    );
    auto s = checker.state();
    EXPECT_EQ(s.status, Status::CONNECTED);
    EXPECT_EQ(s.cluster_key, "test-cluster");
    checker.stop();
}

TEST(TestChecker, FailedOnError) {
    auto res = make_response();
    auto mock = mock_client(res, {freighter::UNREACHABLE});
    auto checker = Checker(
        std::move(mock),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0")
    );
    auto s = checker.state();
    EXPECT_EQ(s.status, Status::FAILED);
    checker.stop();
}

TEST(TestChecker, ClockSkewExceeded) {
    auto far_future = x::telem::Timestamp::now() + x::telem::HOUR;
    auto res = make_response("test-cluster", "0.54.0", far_future.nanoseconds());
    auto mock = mock_client(res);
    auto checker = Checker(
        std::move(mock),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0"),
        "",
        x::telem::SECOND
    );
    auto s = checker.state();
    EXPECT_TRUE(s.clock_skew_exceeded);
    checker.stop();
}

TEST(TestChecker, StopHaltsThread) {
    auto res = make_response();
    auto mock = mock_client(
        res,
        {x::errors::NIL, x::errors::NIL, x::errors::NIL, x::errors::NIL, x::errors::NIL}
    );
    auto checker = Checker(
        std::move(mock),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0")
    );
    checker.stop();
}

TEST(TestChecker, VersionIncompatible) {
    auto res = make_response("test-cluster", "99.0.0");
    auto mock = mock_client(res);
    auto checker = Checker(
        std::move(mock),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0")
    );
    auto s = checker.state();
    EXPECT_FALSE(s.client_server_compatible);
    checker.stop();
}

TEST(TestChecker, VersionCompatible) {
    auto res = make_response("test-cluster", "0.54.1");
    auto mock = mock_client(res);
    auto checker = Checker(
        std::move(mock),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0")
    );
    auto s = checker.state();
    EXPECT_TRUE(s.client_server_compatible);
    checker.stop();
}

/// @brief it should clear the error of a failed check once a later check connects.
TEST(TestChecker, ClearsErrorOnReconnect) {
    auto res = make_response();
    auto mock = mock_client(res, {freighter::UNREACHABLE, x::errors::NIL});
    auto checker = Checker(
        std::move(mock),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0")
    );
    ASSERT_EQ(checker.state().status, Status::FAILED);
    const auto s = checker.check();
    EXPECT_EQ(s.status, Status::CONNECTED);
    EXPECT_NIL(s.error);
    checker.stop();
}

/// @brief answers each check with the midpoint of its own call, as a Core with a clock
/// in sync with the host would. The second call blocks until the third call ends.
class InSyncClient final : public CheckClient {
    std::mutex mu;
    std::condition_variable cv;
    int calls = 0;
    bool third_done = false;

public:
    bool second_entered = false;

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::connectivity::CheckResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::connectivity::CheckRequest &,
        const freighter::SendOptions &
    ) override {
        const auto start = x::telem::Timestamp::now();
        std::unique_lock lock(this->mu);
        const auto call = ++this->calls;
        if (call == 2) {
            this->second_entered = true;
            this->cv.notify_all();
            this->cv.wait(lock, [this] { return this->third_done; });
        }
        lock.unlock();
        const auto end = x::telem::Timestamp::now();
        auto res = make_response("test-cluster", "0.54.0", 0);
        res.set_node_time((start + (end - start) / 2).nanoseconds());
        if (call == 3) {
            std::lock_guard done_lock(this->mu);
            this->third_done = true;
            this->cv.notify_all();
        }
        return {res, x::errors::NIL};
    }

    void wait_second_entered() {
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [this] { return this->second_entered; });
    }
};

/// @brief it should measure the skew of each check from its own start when two checks
/// run at once.
TEST(TestChecker, ConcurrentChecksMeasureTheirOwnSkew) {
    auto client = std::make_unique<InSyncClient>();
    auto *raw = client.get();
    auto checker = Checker(
        std::move(client),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0"),
        "",
        100 * x::telem::MILLISECOND
    );
    State slow;
    std::thread slow_check([&] { slow = checker.check(); });
    raw->wait_second_entered();
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    const auto fast = checker.check();
    slow_check.join();
    EXPECT_LT(fast.clock_skew.abs(), 50 * x::telem::MILLISECOND);
    EXPECT_LT(slow.clock_skew.abs(), 50 * x::telem::MILLISECOND);
    EXPECT_FALSE(slow.clock_skew_exceeded);
    checker.stop();
}

/// @brief it should give up at the timeout of a check, and set no deadline without one.
TEST(TestChecker, ChecksWithTimeout) {
    auto mock = mock_client(make_response());
    const auto *raw = mock.get();
    auto checker = Checker(
        std::move(mock),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0")
    );
    const auto before = std::chrono::system_clock::now();
    ASSERT_NIL(checker.check(5 * x::telem::SECOND).error);
    const auto after = std::chrono::system_clock::now();
    ASSERT_EQ(raw->deadlines.size(), 2);
    EXPECT_FALSE(raw->deadlines[0].has_value());
    ASSERT_TRUE(raw->deadlines[1].has_value());
    EXPECT_GE(raw->deadlines[1].value(), before + std::chrono::seconds(5));
    EXPECT_LE(raw->deadlines[1].value(), after + std::chrono::seconds(5));
    checker.stop();
}

/// @brief it should log a clock skew once while it lasts, since a caller can check
/// before each call.
TEST(TestChecker, LogsALastingClockSkewOnce) {
    const auto late = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto res = make_response("test-cluster", "0.54.0", late.nanoseconds());
    absl::ScopedMockLog log(absl::MockLogDefault::kIgnoreUnexpected);
    EXPECT_CALL(
        log,
        Log(absl::LogSeverity::kWarning,
            ::testing::_,
            ::testing::HasSubstr("Measured excessive clock skew"))
    )
        .Times(1);
    log.StartCapturingLogs();
    auto checker = Checker(
        mock_client(res),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0")
    );
    EXPECT_TRUE(checker.check().clock_skew_exceeded);
    log.StopCapturingLogs();
    checker.stop();
}

/// @brief it should set the version of the Core in its versions on each check.
TEST(TestChecker, SetsTheCoreVersion) {
    auto res = make_response("test-cluster", "0.61.2");
    auto mock = mock_client(res);
    const auto versions = std::make_shared<Versions>("0.63.0");
    auto checker = Checker(std::move(mock), 30 * x::telem::SECOND, versions);
    const auto err = versions->decode_error(x::errors::DECODE);
    EXPECT_EQ(err.data(), "the Core is at 0.61.2 and this client is at 0.63.0");
    checker.stop();
}

/// @brief it should forget the version of the Core when a check fails, since the Core
/// can come back at another version.
TEST(TestChecker, ForgetsTheCoreVersionOnAFailedCheck) {
    auto res = make_response("test-cluster", "0.63.0");
    auto mock = mock_client(res, {x::errors::NIL, freighter::UNREACHABLE});
    const auto versions = std::make_shared<Versions>("0.63.0");
    auto checker = Checker(std::move(mock), 30 * x::telem::SECOND, versions);
    ASSERT_FALSE(versions->skewed());
    checker.check();
    EXPECT_TRUE(versions->skewed());
    checker.stop();
}

/// @brief returns a check response with hash that lists a keyed create and a read
/// when listed is true.
grpc::connectivity::CheckResponse
replay_response(const std::string &hash, const bool listed = true) {
    auto res = make_response();
    res.set_replayable_hash(hash);
    if (!listed) return res;
    auto *create = res.add_replayable_routes();
    create->set_path("/label/create");
    create->set_keyed(true);
    res.add_replayable_routes()->set_path("/label/retrieve");
    return res;
}

const std::unordered_map<std::string, std::string> NO_REPLAY_PARAMS;
const std::string REPLAY_HASH = "aaaaaaaaaaaaaaaa";

/// @brief it should allow no request when the Core leaves out the routes.
TEST(TestChecker, OldCoreAllowsNoReplay) {
    Checker checker(
        mock_client(make_response()),
        x::telem::HOUR,
        std::make_shared<Versions>("0.0.0")
    );
    EXPECT_FALSE(checker.routes()->allows("/label/retrieve", NO_REPLAY_PARAMS));
}

/// @brief it should take the routes of the check response.
TEST(TestChecker, TakesTheReplayRoutes) {
    Checker checker(
        mock_client(replay_response(REPLAY_HASH)),
        x::telem::HOUR,
        std::make_shared<Versions>("0.0.0")
    );
    EXPECT_TRUE(checker.routes()->allows("/label/retrieve", NO_REPLAY_PARAMS));
    EXPECT_TRUE(checker.routes()->allows(
        "/label/create",
        {{"idempotency-key", "\"8e03978e-40d5-43e8-bc93-6e0a2d1b6d4b\""}}
    ));
}

/// @brief it should send the hash it holds and keep its routes when the Core leaves
/// them out.
TEST(TestChecker, KeepsTheReplayRoutesOnAHit) {
    auto client = std::make_unique<MockClient>(
        std::vector{replay_response(REPLAY_HASH), replay_response(REPLAY_HASH, false)},
        std::vector(2, x::errors::NIL)
    );
    const auto *sent = client.get();
    Checker checker(
        std::move(client),
        x::telem::HOUR,
        std::make_shared<Versions>("0.0.0")
    );
    checker.check();
    const auto requests = sent->sent();
    ASSERT_EQ(requests.size(), 2);
    EXPECT_EQ(requests[0].replayable_hash(), "");
    EXPECT_EQ(requests[1].replayable_hash(), REPLAY_HASH);
    EXPECT_TRUE(checker.routes()->allows("/label/retrieve", NO_REPLAY_PARAMS));
}
}
