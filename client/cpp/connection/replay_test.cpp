// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/connection/checker.h"
#include "client/cpp/connection/replay.h"
#include "client/cpp/errors/errors.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/connectivity/connectivity.pb.h"

namespace synnax::connection {
namespace {
const std::unordered_map<std::string, std::string> NO_PARAMS;
const std::unordered_map<std::string, std::string> KEY = {
    {"idempotency-key", "\"8e03978e-40d5-43e8-bc93-6e0a2d1b6d4b\""},
};

google::protobuf::RepeatedPtrField<grpc::connectivity::Route> routes() {
    google::protobuf::RepeatedPtrField<grpc::connectivity::Route> rs;
    auto *create = rs.Add();
    create->set_path("/label/create");
    create->set_keyed(true);
    rs.Add()->set_path("/label/retrieve");
    return rs;
}

/// @brief a check response with hash, and with routes when listed is true.
grpc::connectivity::CheckResponse
answer(const std::string &hash, const bool listed = true) {
    grpc::connectivity::CheckResponse res;
    res.set_node_version("0.0.0");
    res.set_node_time(x::telem::Timestamp::now().nanoseconds());
    res.set_replayable_hash(hash);
    if (listed) *res.mutable_replayable_routes() = routes();
    return res;
}

const std::string HASH = "aaaaaaaaaaaaaaaa";

std::shared_ptr<Replayable> listing() {
    auto r = std::make_shared<Replayable>();
    r->update(answer(HASH));
    return r;
}

using Client = freighter::testutil::UnaryClient<int, int>;

struct Replay {
    std::unique_ptr<Client> client;
    std::vector<x::telem::TimeSpan> waits;
};

/// @brief a mock client that fails with errs in order, behind a replay middleware
/// that records each wait.
std::unique_ptr<Replay> open(const std::vector<x::errors::Error> &errs) {
    auto r = std::make_unique<Replay>();
    r->client = std::make_unique<Client>(std::vector<int>(errs.size(), 1), errs);
    r->client->use(
        std::make_shared<ReplayMiddleware>(
            listing(),
            x::breaker::Config{
                .name = "test",
                .base_interval = 100 * x::telem::MILLISECOND,
                .max_retries = 3,
                .scale = 2,
                .max_interval = x::telem::SECOND,
            },
            [waits = &r->waits](const x::telem::TimeSpan span) {
                waits->push_back(span);
            }
        )
    );
    return r;
}
}

/// @brief it should allow no request before the routes are set.
TEST(ReplayableTest, AllowsNoneBeforeRoutes) {
    const Replayable r;
    EXPECT_FALSE(r.allows("/label/retrieve", NO_PARAMS));
}

/// @brief it should allow a listed read and refuse a route off the list.
TEST(ReplayableTest, FollowsTheRoutes) {
    const auto r = listing();
    EXPECT_TRUE(r->allows("/label/retrieve", NO_PARAMS));
    EXPECT_FALSE(r->allows("/label/delete", KEY));
}

/// @brief it should allow a keyed route only with an idempotency key.
TEST(ReplayableTest, KeyedRouteNeedsKey) {
    const auto r = listing();
    EXPECT_FALSE(r->allows("/label/create", NO_PARAMS));
    EXPECT_TRUE(r->allows("/label/create", KEY));
    EXPECT_TRUE(r->allows("/label/create", {{"Idempotency-Key", "\"k\""}}));
}

/// @brief it should send a listed request again until it succeeds.
TEST(ReplayMiddlewareTest, ResendsListedRequest) {
    const auto r = open({freighter::UNREACHABLE, x::errors::NIL});
    int req = 1;
    ASSERT_NIL_P(r->client->send("localhost:9090/label/retrieve", req));
    EXPECT_EQ(r->client->params.size(), 2);
    EXPECT_EQ(r->waits, std::vector{100 * x::telem::MILLISECOND});
}

/// @brief it should not send a request off the list again.
TEST(ReplayMiddlewareTest, KeepsRequestOffTheList) {
    const auto r = open({freighter::UNREACHABLE, x::errors::NIL});
    int req = 1;
    const auto err = r->client->send("localhost:9090/label/delete", req).second;
    EXPECT_TRUE(err.matches(freighter::UNREACHABLE));
    EXPECT_EQ(r->client->params.size(), 1);
    EXPECT_TRUE(r->waits.empty());
}

/// @brief it should not send an unkeyed create again.
TEST(ReplayMiddlewareTest, KeepsUnkeyedCreate) {
    const auto r = open({freighter::UNREACHABLE, x::errors::NIL});
    int req = 1;
    const auto err = r->client->send("localhost:9090/label/create", req).second;
    EXPECT_TRUE(err.matches(freighter::UNREACHABLE));
    EXPECT_EQ(r->client->params.size(), 1);
}

/// @brief it should send a keyed create again.
TEST(ReplayMiddlewareTest, ResendsKeyedCreate) {
    const auto r = open({freighter::UNREACHABLE, x::errors::NIL});
    int req = 1;
    const auto err = r->client
                         ->send_with(
                             "localhost:9090/label/create",
                             req,
                             freighter::SendOptions{.params = KEY}
                         )
                         .second;
    ASSERT_NIL(err);
    EXPECT_EQ(r->client->params.size(), 2);
}

/// @brief it should send a keyed create again while an earlier send still runs.
TEST(ReplayMiddlewareTest, ResendsKeyedCreateInProgress) {
    const auto r = open({errors::IN_PROGRESS, x::errors::NIL});
    int req = 1;
    ASSERT_NIL_P(r->client->send_with(
        "localhost:9090/label/create",
        req,
        freighter::SendOptions{.params = KEY}
    ));
    EXPECT_EQ(r->client->params.size(), 2);
}

/// @brief it should not send a request again after an error from the Core.
TEST(ReplayMiddlewareTest, KeepsRequestAfterCoreError) {
    const auto r = open({x::errors::VALIDATION, x::errors::NIL});
    int req = 1;
    const auto err = r->client->send("localhost:9090/label/retrieve", req).second;
    EXPECT_TRUE(err.matches(x::errors::VALIDATION));
    EXPECT_EQ(r->client->params.size(), 1);
}

/// @brief it should back off on a growing interval and stop after max_retries.
TEST(ReplayMiddlewareTest, BoundedBackoff) {
    const auto r = open(std::vector(5, freighter::UNREACHABLE));
    int req = 1;
    const auto err = r->client->send("localhost:9090/label/retrieve", req).second;
    EXPECT_TRUE(err.matches(freighter::UNREACHABLE));
    EXPECT_EQ(r->client->params.size(), 4);
    EXPECT_EQ(
        r->waits,
        (std::vector{
            100 * x::telem::MILLISECOND,
            200 * x::telem::MILLISECOND,
            400 * x::telem::MILLISECOND,
        })
    );
}

/// @brief it should not wait out a backoff that ends after the call's deadline.
TEST(ReplayMiddlewareTest, StopsAtTheDeadline) {
    const auto r = open(std::vector(2, freighter::UNREACHABLE));
    int req = 1;
    const auto err = r->client
                         ->send_with(
                             "localhost:9090/label/retrieve",
                             req,
                             freighter::SendOptions{
                                 .deadline = std::chrono::system_clock::now() +
                                             std::chrono::milliseconds(50),
                             }
                         )
                         .second;
    EXPECT_TRUE(err.matches(freighter::UNREACHABLE));
    EXPECT_EQ(r->client->params.size(), 1);
    EXPECT_TRUE(r->waits.empty());
}

/// @brief cancels canceler once the call it passes fails.
class CancelAfter final : public freighter::Middleware {
    std::shared_ptr<freighter::Canceler> canceler;

public:
    explicit CancelAfter(std::shared_ptr<freighter::Canceler> canceler):
        canceler(std::move(canceler)) {}

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        auto res = next(context);
        this->canceler->cancel();
        return res;
    }
};

/// @brief it should not send a call again once its canceler is cancelled.
TEST(ReplayMiddlewareTest, StopsWhenCancelled) {
    const auto r = open(std::vector(2, freighter::UNREACHABLE));
    const auto canceler = std::make_shared<freighter::Canceler>();
    r->client->use(std::make_shared<CancelAfter>(canceler));
    int req = 1;
    const auto err = r->client
                         ->send_with(
                             "localhost:9090/label/retrieve",
                             req,
                             freighter::SendOptions{.canceler = canceler}
                         )
                         .second;
    ASSERT_OCCURRED_AS(err, freighter::UNREACHABLE);
    EXPECT_EQ(r->client->params.size(), 1);
    EXPECT_TRUE(r->waits.empty());
}

using MockCheckClient = freighter::testutil::
    UnaryClient<grpc::connectivity::CheckRequest, grpc::connectivity::CheckResponse>;

/// @brief it should allow no request when the Core leaves out the routes.
TEST(CheckerReplayTest, OldCoreAllowsNone) {
    grpc::connectivity::CheckResponse res;
    res.set_node_version("0.0.0");
    res.set_node_time(x::telem::Timestamp::now().nanoseconds());
    Checker checker(
        std::make_unique<MockCheckClient>(
            std::vector(2, res),
            std::vector(2, x::errors::NIL)
        ),
        x::telem::HOUR,
        std::make_shared<Versions>("0.0.0")
    );
    EXPECT_FALSE(checker.routes()->allows("/label/retrieve", NO_PARAMS));
}

/// @brief it should take the routes of the check response.
TEST(CheckerReplayTest, TakesTheRoutes) {
    const auto res = answer(HASH);
    Checker checker(
        std::make_unique<MockCheckClient>(
            std::vector(2, res),
            std::vector(2, x::errors::NIL)
        ),
        x::telem::HOUR,
        std::make_shared<Versions>("0.0.0")
    );
    EXPECT_TRUE(checker.routes()->allows("/label/retrieve", NO_PARAMS));
    EXPECT_TRUE(checker.routes()->allows("/label/create", KEY));
}

/// @brief it should send the hash it holds and keep its routes when the Core leaves
/// them out.
TEST(CheckerReplayTest, KeepsTheRoutesOnAHit) {
    auto client = std::make_unique<MockCheckClient>(
        std::vector{answer(HASH), answer(HASH, false)},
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
    EXPECT_EQ(requests[1].replayable_hash(), HASH);
    EXPECT_TRUE(checker.routes()->allows("/label/retrieve", NO_PARAMS));
}

/// @brief it should take the routes of a Core whose hash differs.
TEST(ReplayableTest, TakesTheRoutesOnAMiss) {
    Replayable r;
    r.update(answer(HASH));
    auto other = answer("bbbbbbbbbbbbbbbb", false);
    other.add_replayable_routes()->set_path("/label/delete");
    r.update(other);
    EXPECT_EQ(r.hash(), "bbbbbbbbbbbbbbbb");
    EXPECT_TRUE(r.allows("/label/delete", NO_PARAMS));
    EXPECT_FALSE(r.allows("/label/retrieve", NO_PARAMS));
}

/// @brief it should drop its routes when a Core sends no hash.
TEST(ReplayableTest, DropsTheRoutesWithoutAHash) {
    Replayable r;
    r.update(answer(HASH));
    r.update(answer("", false));
    EXPECT_EQ(r.hash(), "");
    EXPECT_FALSE(r.allows("/label/retrieve", NO_PARAMS));
}

/// @brief it should drop its routes when a Core sends another hash and no routes.
TEST(ReplayableTest, DropsTheRoutesOnAnUnlistedMiss) {
    Replayable r;
    r.update(answer(HASH));
    r.update(answer("bbbbbbbbbbbbbbbb", false));
    EXPECT_FALSE(r.allows("/label/retrieve", NO_PARAMS));
}
}
