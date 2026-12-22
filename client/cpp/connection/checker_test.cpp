// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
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

/// @brief answers each check after delay with the time at its start, as a Core does
/// when the network stalls the response. The clock of the host is ahead of the Core by
/// skew.
class StalledClient final : public CheckClient {
public:
    std::chrono::milliseconds delay;
    x::telem::TimeSpan skew;

    explicit StalledClient(
        const std::chrono::milliseconds delay = std::chrono::milliseconds(0),
        const x::telem::TimeSpan skew = x::telem::TimeSpan::ZERO()
    ):
        delay(delay), skew(skew) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::connectivity::CheckResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::connectivity::CheckRequest &,
        const freighter::SendOptions &
    ) override {
        const auto node_time = x::telem::Timestamp::now() - this->skew;
        std::this_thread::sleep_for(this->delay);
        return {
            make_response("test-cluster", "0.54.0", node_time.nanoseconds()),
            x::errors::NIL
        };
    }
};

/// @brief a delay that puts the skew of a check in doubt by 100 ms, twice
/// SKEW_THRESHOLD.
constexpr auto STALL = std::chrono::milliseconds(200);
const auto SKEW_THRESHOLD = 50 * x::telem::MILLISECOND;

/// @brief returns a checker that runs no check on its own after the first.
std::unique_ptr<Checker> skew_checker(
    std::unique_ptr<CheckClient> client,
    const x::telem::TimeSpan threshold = SKEW_THRESHOLD
) {
    return std::make_unique<Checker>(
        std::move(client),
        x::telem::HOUR,
        std::make_shared<Versions>("0.54.0"),
        "",
        threshold
    );
}

/// @brief it should keep the last skew when a stalled check cannot tell skew from
/// delay.
TEST(TestChecker, IgnoresTheSkewOfAStalledCheck) {
    auto client = std::make_unique<StalledClient>();
    auto *raw = client.get();
    const auto checker = skew_checker(std::move(client));
    raw->delay = STALL;
    const auto s = checker->check();
    EXPECT_EQ(s.status, Status::CONNECTED);
    EXPECT_FALSE(s.clock_skew_exceeded);
    EXPECT_LT(s.clock_skew.abs(), SKEW_THRESHOLD);
}

/// @brief it should report no skew when the first check stalls.
TEST(TestChecker, IgnoresTheSkewOfAStalledFirstCheck) {
    const auto checker = skew_checker(std::make_unique<StalledClient>(STALL));
    const auto s = checker->state();
    EXPECT_FALSE(s.clock_skew_exceeded);
    EXPECT_EQ(s.clock_skew, x::telem::TimeSpan::ZERO());
}

/// @brief it should report a skew that the delay of a slow check cannot explain, and
/// clear it when a later slow check shows that the clocks agree.
TEST(TestChecker, MeasuresALargeSkewOnASlowLink) {
    auto client = std::make_unique<StalledClient>(STALL, x::telem::HOUR);
    auto *raw = client.get();
    const auto checker = skew_checker(std::move(client));
    const auto skewed = checker->state();
    EXPECT_TRUE(skewed.clock_skew_exceeded);
    EXPECT_GE(skewed.clock_skew, x::telem::HOUR);
    raw->skew = x::telem::TimeSpan::ZERO();
    EXPECT_FALSE(checker->check().clock_skew_exceeded);
}

/// @brief it should keep an excessive skew when the delay of a stalled check hides it.
TEST(TestChecker, KeepsAnExcessiveSkewAfterAStalledCheck) {
    auto client = std::make_unique<StalledClient>(
        std::chrono::milliseconds(0),
        -200 * x::telem::MILLISECOND
    );
    auto *raw = client.get();
    const auto checker = skew_checker(std::move(client));
    const auto last = checker->state();
    ASSERT_TRUE(last.clock_skew_exceeded);
    raw->delay = STALL;
    const auto s = checker->check();
    EXPECT_TRUE(s.clock_skew_exceeded);
    EXPECT_EQ(s.clock_skew, last.clock_skew);
}

/// @brief it should report only a skew beyond the delay when the threshold is zero.
TEST(TestChecker, MeasuresSkewWithAZeroThreshold) {
    auto client = std::make_unique<StalledClient>(std::chrono::milliseconds(20));
    auto *raw = client.get();
    const auto checker = skew_checker(std::move(client), x::telem::TimeSpan::ZERO());
    EXPECT_FALSE(checker->state().clock_skew_exceeded);
    raw->skew = x::telem::HOUR;
    EXPECT_TRUE(checker->check().clock_skew_exceeded);
    raw->skew = x::telem::TimeSpan::ZERO();
    EXPECT_FALSE(checker->check().clock_skew_exceeded);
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
/// run at once. The threshold is above the delay, so each check stores its own skew.
TEST(TestChecker, ConcurrentChecksMeasureTheirOwnSkew) {
    auto client = std::make_unique<InSyncClient>();
    auto *raw = client.get();
    auto checker = Checker(
        std::move(client),
        30 * x::telem::SECOND,
        std::make_shared<Versions>("0.54.0")
    );
    State slow;
    std::thread slow_check([&] { slow = checker.check(); });
    raw->wait_second_entered();
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    const auto fast = checker.check();
    slow_check.join();
    EXPECT_LT(fast.clock_skew.abs(), 50 * x::telem::MILLISECOND);
    EXPECT_LT(slow.clock_skew.abs(), 50 * x::telem::MILLISECOND);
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

/// @brief a handler that registers while a check runs the handlers must not move the
/// handlers that the check still runs.
TEST(TestChecker, RegistersAHandlerWhileACheckRunsTheHandlers) {
    Checker checker(
        mock_client(make_response(), {x::errors::NIL, freighter::UNREACHABLE}),
        x::telem::HOUR,
        std::make_shared<Versions>("0.54.0")
    );
    std::mutex mu;
    std::condition_variable cv;
    bool entered = false;
    bool released = false;
    std::atomic<int> second_calls = 0;
    checker.on_change([&](const State &) {
        std::unique_lock lock(mu);
        entered = true;
        cv.notify_all();
        cv.wait(lock, [&] { return released; });
    });
    checker.on_change([&](const State &) { ++second_calls; });
    std::thread check([&] { checker.check(); });
    {
        std::unique_lock lock(mu);
        cv.wait(lock, [&] { return entered; });
    }
    for (int i = 0; i < 64; i++)
        checker.on_change([](const State &) {});
    {
        std::lock_guard lock(mu);
        released = true;
    }
    cv.notify_all();
    check.join();
    EXPECT_EQ(second_calls, 1);
}
}
