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
#include <condition_variable>
#include <cstddef>
#include <deque>
#include <future>
#include <memory>
#include <mutex>
#include <optional>
#include <stdexcept>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/auth/auth.h"
#include "client/cpp/rack/types.gen.h"
#include "client/cpp/status/status.h"
#include "client/cpp/task/proto.gen.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "core/pkg/transport/grpc/status/status.pb.h"
#include "driver/task/status_cache.h"

namespace driver::task {
/// @brief a status set transport that holds each write that carries one status owner
/// until released, and echoes every write. The first passes such writes are not held.
class HoldingSetClient final : public synnax::status::SetClient {
    const synnax::resource::ID held_owner;
    size_t passes;
    std::mutex mu;
    std::condition_variable cv;
    bool released = false;
    x::errors::Error held_err = x::errors::NIL;
    x::errors::Error next_err = x::errors::NIL;
    std::vector<std::vector<synnax::task::Status>> requests;

public:
    std::atomic<bool> holding = false;

    explicit HoldingSetClient(synnax::resource::ID held_owner, const size_t passes = 0):
        held_owner(std::move(held_owner)), passes(passes) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::status::SetRequest &req,
        const freighter::SendOptions &
    ) override {
        std::unique_lock lock{this->mu};
        auto &statuses = this->requests.emplace_back();
        bool held = false;
        for (const auto &pb: req.statuses()) {
            auto [status, err] = synnax::task::Status::from_proto(pb);
            if (err) return {{}, err};
            held = held || status.owner == this->held_owner;
            statuses.push_back(std::move(status));
        }
        if (!held || this->released)
            if (const auto err = std::exchange(this->next_err, x::errors::NIL); err)
                return {{}, err};
        if (held && this->passes > 0)
            this->passes--;
        else if (held) {
            this->holding = true;
            this->cv.wait(lock, [this] { return this->released; });
            if (const auto err = std::exchange(this->held_err, x::errors::NIL); err)
                return {{}, err};
        }
        grpc::status::SetResponse res;
        *res.mutable_statuses() = req.statuses();
        return {res, x::errors::NIL};
    }

    /// @brief returns the statuses of each request, in order.
    std::vector<std::vector<synnax::task::Status>> sent() {
        std::lock_guard lock{this->mu};
        return this->requests;
    }

    /// @brief returns the number of requests that carry exactly one status, owned by
    /// owner.
    size_t count(const synnax::resource::ID &owner) {
        std::lock_guard lock{this->mu};
        return std::ranges::count_if(this->requests, [&](const auto &statuses) {
            return statuses.size() == 1 && statuses[0].owner == owner;
        });
    }

    /// @brief fails the next write that is not held with err.
    void fail_next(const x::errors::Error &err) {
        std::lock_guard lock{this->mu};
        this->next_err = err;
    }

    /// @brief lets held writes go on. The first one fails with err.
    void release(const x::errors::Error &err = x::errors::NIL) {
        {
            std::lock_guard lock{this->mu};
            this->released = true;
            this->held_err = err;
        }
        this->cv.notify_all();
    }
};

/// @brief a status set transport that fails each write as cancelled.
class CancelledSetClient final : public synnax::status::SetClient {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::status::SetRequest &,
        const freighter::SendOptions &
    ) override {
        return {{}, x::errors::CANCELLED};
    }
};

/// @returns a transport that holds the writes of the statuses of task after passes
/// writes.
std::shared_ptr<HoldingSetClient>
holding(const synnax::task::Task &task, const size_t passes = 0) {
    return std::make_shared<HoldingSetClient>(
        synnax::task::resource_id(task.key),
        passes
    );
}

/// @returns a cache that writes through transport.
std::unique_ptr<StatusCache>
cache_with(const std::shared_ptr<synnax::status::SetClient> &transport) {
    return std::make_unique<StatusCache>(
        synnax::status::Client(nullptr, transport, nullptr, nullptr)
    );
}

/// @returns a status of task with message, which answers cmd when it is not empty.
synnax::task::Status message_status(
    const synnax::task::Task &task,
    const std::string &message,
    const std::string &cmd = ""
) {
    return {
        .variant = synnax::status::VARIANT_SUCCESS,
        .message = message,
        .time = x::telem::Timestamp(1),
        .details = {.cmd = cmd},
        .owner = synnax::task::resource_id(task.key),
    };
}

/// @returns the message of each status that transport got, in order, such as "a, b".
std::string messages(HoldingSetClient &transport) {
    std::string out;
    for (const auto &statuses: transport.sent())
        for (const auto &status: statuses)
            out += (out.empty() ? "" : ", ") + status.message;
    return out;
}

/// @returns a new task called name.
synnax::task::Task new_task(const std::string &name) {
    return {.key = x::uuid::create(), .name = name};
}

/// @brief it should start the description with a capital.
TEST(StatusCacheTest, StartsTheDescriptionWithACapital) {
    const auto task = new_task("refused");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    auto status = message_status(task, "Failed to start task");
    status.description = "failed to open serial port COM3";
    cache->set(status);
    const auto latest = cache->latest(task.key);
    EXPECT_EQ(latest.value().description, "Failed to open serial port COM3");
}

/// @brief it should return from set, and read the latest status, while the Core does
/// not answer a write.
TEST(StatusCacheTest, SetDoesNotWaitOnTheCore) {
    const auto task = new_task("stalled");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    // Declared before the guard, so the guard releases the write before the future
    // waits for its task.
    std::future<std::string> set;
    x::defer::defer release([&] { transport->release(); });
    set = std::async(std::launch::async, [&] {
        cache->set(message_status(task, "first"));
        EXPECT_EVENTUALLY_TRUE(transport->holding.load());
        cache->set(message_status(task, "second"));
        return cache->latest(task.key).value_or(synnax::task::Status{}).message;
    });
    ASSERT_EQ(set.wait_for(std::chrono::seconds(2)), std::future_status::ready);
    EXPECT_EQ(set.get(), "second");
}

/// @brief it should write only the newest of the statuses set during a write.
TEST(StatusCacheTest, WritesOnlyTheNewestWaitingStatus) {
    const auto task = new_task("busy");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(task, "first"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "second"));
    cache->set(message_status(task, "third"));
    transport->release();
    ASSERT_EVENTUALLY_EQ(messages(*transport), "first, third");
}

/// @brief it should write each answer to a command, in order and with its command key,
/// before the newest status.
TEST(StatusCacheTest, WritesEachWaitingAnswer) {
    const auto task = new_task("answers");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(task, "first"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "starting", "start"));
    cache->set(message_status(task, "replaced"));
    cache->set(message_status(task, "started", "start"));
    cache->set(message_status(task, "running"));
    transport->release();
    ASSERT_EVENTUALLY_EQ(messages(*transport), "first, starting, started, running");
    EXPECT_EQ(transport->sent()[1][0].details.cmd, "start");
    EXPECT_EQ(transport->sent()[2][0].details.cmd, "start");
}

/// @brief it should never write a status again after its write fails when the task has
/// a newer one, which goes out alone, stamped at the send and with no command key.
TEST(StatusCacheTest, FailedWriteNeverReplacesANewerStatus) {
    const auto task = new_task("outage");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(task, "old"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "answer", "start"));
    cache->set(message_status(task, "newest", "stop"));
    const auto before = x::telem::Timestamp::now();
    transport->release(freighter::UNREACHABLE);
    ASSERT_EVENTUALLY_EQ(messages(*transport), "old, newest");
    ASSERT_NIL(cache->resend());
    EXPECT_EQ(messages(*transport), "old, newest, newest");
    const auto sent = transport->sent()[1][0];
    EXPECT_TRUE(sent.details.cmd.empty());
    EXPECT_GE(sent.time, before);
}

/// @brief it should write only the latest status of the other tasks too after a write
/// fails because the Core is out of reach.
TEST(StatusCacheTest, OutageLeavesTheLatestStatusOfEachTask) {
    const auto held = new_task("held");
    const auto other = new_task("other");
    const auto transport = holding(held);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(held, "held"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(other, "answer", "start"));
    cache->set(message_status(other, "latest"));
    transport->release(freighter::UNREACHABLE);
    ASSERT_EVENTUALLY_EQ(messages(*transport), "held, latest");
}

/// @brief it should keep the latest status of each task when the Core refuses the
/// login.
TEST(StatusCacheTest, RefusedLoginLeavesTheLatestStatusOfEachTask) {
    const auto held = new_task("held");
    const auto other = new_task("other");
    const auto transport = holding(held);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(held, "held"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(other, "answer", "start"));
    cache->set(message_status(other, "latest"));
    transport->release(synnax::auth::ERR_SESSION_REVOKED);
    ASSERT_EVENTUALLY_EQ(messages(*transport), "held, latest");
}

/// @brief it should still write each waiting answer after the Core refuses one status.
TEST(StatusCacheTest, RefusedWriteKeepsTheWaitingAnswers) {
    const auto task = new_task("refused");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(task, "refused"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "answer", "start"));
    cache->set(message_status(task, "latest"));
    transport->release(x::errors::VALIDATION);
    ASSERT_EVENTUALLY_EQ(messages(*transport), "refused, answer, latest");
    EXPECT_EQ(transport->sent()[1][0].details.cmd, "start");
}

/// @brief it should wait for a write of a task's own status in progress, then send the
/// status again, so a write that failed is repaired.
TEST(StatusCacheTest, ResendRepairsAWriteInProgress) {
    const auto held = new_task("held");
    const auto free = new_task("free");
    const auto transport = holding(held);
    const auto cache = cache_with(transport);
    cache->set(message_status(free, "free"));
    ASSERT_EVENTUALLY_EQ(messages(*transport), "free");
    // Declared before the guard, so the guard releases the hung write before the future
    // waits for the re-send.
    std::future<x::errors::Error> resent;
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(held, "held"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    resent = std::async(std::launch::async, [&] { return cache->resend(); });
    ASSERT_EQ(
        resent.wait_for(std::chrono::milliseconds(200)),
        std::future_status::timeout
    );
    transport->release(freighter::UNREACHABLE);
    ASSERT_EQ(resent.wait_for(std::chrono::seconds(2)), std::future_status::ready);
    ASSERT_NIL(resent.get());
    EXPECT_EQ(transport->count(synnax::task::resource_id(held.key)), 2);
}

/// @brief it should keep a status whose write failed, report the cache as stale, and
/// send the status on the re-send, stamped at the send and with no command key.
TEST(StatusCacheTest, FailedWriteIsStaleUntilResend) {
    const auto task = new_task("lost");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    EXPECT_FALSE(cache->stale());
    transport->release(freighter::UNREACHABLE);
    cache->set(message_status(task, "lost", "start"));
    ASSERT_EVENTUALLY_TRUE(cache->stale());
    const auto before = x::telem::Timestamp::now();
    ASSERT_NIL(cache->resend());
    EXPECT_FALSE(cache->stale());
    const auto sent = transport->sent();
    ASSERT_EQ(sent.size(), 2);
    EXPECT_EQ(sent[1][0].message, "lost");
    EXPECT_TRUE(sent[1][0].details.cmd.empty());
    EXPECT_GE(sent[1][0].time, before);
}

/// @brief it should stay stale after a failed re-send, until a re-send succeeds.
TEST(StatusCacheTest, FailedResendStaysStale) {
    const auto task = new_task("lost");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    transport->release(freighter::UNREACHABLE);
    cache->set(message_status(task, "lost"));
    ASSERT_EVENTUALLY_TRUE(cache->stale());
    transport->release(freighter::UNREACHABLE);
    ASSERT_OCCURRED_AS(cache->resend(), freighter::UNREACHABLE);
    EXPECT_TRUE(cache->stale());
    ASSERT_NIL(cache->resend());
    EXPECT_FALSE(cache->stale());
    EXPECT_EQ(transport->sent().size(), 3);
}

/// @brief it should write the status of a task while the re-send of another task's
/// status hangs.
TEST(StatusCacheTest, WriteDoesNotWaitOnResendOfAnotherTask) {
    const auto held = new_task("held");
    const auto free = new_task("free");
    const auto transport = holding(held, 1);
    const auto cache = cache_with(transport);
    cache->set(message_status(held, "held"));
    ASSERT_EVENTUALLY_EQ(messages(*transport), "held");
    // Declared before the guard, so the guard releases the hung re-send before the
    // future waits for it.
    std::future<x::errors::Error> resent;
    x::defer::defer release([&] { transport->release(); });
    resent = std::async(std::launch::async, [&] { return cache->resend(); });
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(free, "free"));
    ASSERT_EVENTUALLY_EQ(messages(*transport), "held, held, free");
    transport->release();
    ASSERT_NIL(resent.get());
}

/// @brief it should write the statuses that a cancel cut as they were, in order and
/// with their command keys, through the client it is given, and only once.
TEST(StatusCacheTest, FinishSendsTheStatusesThatACancelCut) {
    const auto task = new_task("cut");
    const auto cache = cache_with(std::make_shared<CancelledSetClient>());
    cache->set(message_status(task, "Failed to start task", "start"));
    ASSERT_EVENTUALLY_TRUE(cache->stale());
    cache->set(message_status(task, "Stopped"));
    const auto closing = holding(task);
    closing->release();
    const synnax::status::Client client(nullptr, closing, nullptr, nullptr);
    cache->finish(client);
    cache->finish(client);
    ASSERT_EQ(messages(*closing), "Failed to start task, Stopped");
    const auto sent = closing->sent();
    EXPECT_EQ(sent[0][0].details.cmd, "start");
    EXPECT_EQ(sent[0][0].time, x::telem::Timestamp(1));
}

/// @brief it should send the statuses that wait behind a write in progress at a stop,
/// and the latest status of a task whose write failed.
TEST(StatusCacheTest, FinishSendsWaitingAndFailedStatuses) {
    const auto lost = new_task("lost");
    const auto held = new_task("held");
    const auto waits = new_task("waits");
    const auto transport = holding(held);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    transport->fail_next(freighter::UNREACHABLE);
    cache->set(message_status(lost, "lost"));
    ASSERT_EVENTUALLY_TRUE(cache->stale());
    cache->set(message_status(held, "held"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(waits, "answer", "stop"));
    cache->set(message_status(waits, "Stopped"));
    const auto closing = holding(held);
    closing->release();
    // finish waits for the write in progress, which the cancel of a stop ends.
    auto finished = std::async(std::launch::async, [&] {
        cache->finish(synnax::status::Client(nullptr, closing, nullptr, nullptr));
    });
    transport->release(x::errors::CANCELLED);
    ASSERT_EQ(finished.wait_for(std::chrono::seconds(2)), std::future_status::ready);
    // The writer can take a waiting status before finish stops it.
    const auto owner = synnax::task::resource_id(waits.key);
    EXPECT_EQ(transport->count(owner) + closing->count(owner), 2);
    EXPECT_EQ(closing->count(synnax::task::resource_id(lost.key)), 1);
    EXPECT_EQ(closing->count(synnax::task::resource_id(held.key)), 1);
}

/// @brief it should end the last writes at the first error that is not a refusal, so an
/// unreachable Core does not cost one wait per task.
TEST(StatusCacheTest, FinishGivesUpWhenTheCoreIsOutOfReach) {
    for (const auto &[err, writes]:
         {std::pair{freighter::UNREACHABLE, 1}, std::pair{x::errors::VALIDATION, 2}}) {
        const auto cache = cache_with(std::make_shared<CancelledSetClient>());
        cache->set(message_status(new_task("a"), "Stopped"));
        cache->set(message_status(new_task("b"), "Stopped"));
        const auto closing = std::make_shared<HoldingSetClient>(synnax::resource::ID{});
        closing->fail_next(err);
        cache->finish(synnax::status::Client(nullptr, closing, nullptr, nullptr));
        EXPECT_EQ(closing->sent().size(), writes) << err;
    }
}

/// @brief it should neither write nor keep a status of a task that left this Driver.
TEST(StatusCacheTest, DropDiscardsLaterStatuses) {
    const auto task = new_task("released");
    const auto transport = std::make_shared<HoldingSetClient>(synnax::resource::ID{});
    const auto cache = cache_with(transport);
    cache->drop(task.key, Departure::MOVED);
    cache->set(message_status(task, "late"));
    ASSERT_NIL(cache->resend());
    EXPECT_TRUE(transport->sent().empty());
}

/// @brief it should write no plain status between the answers that wait, since the
/// newest status replaces it.
TEST(StatusCacheTest, WritesNoReplacedStatusBetweenAnswers) {
    const auto task = new_task("answers");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(task, "first"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "starting", "start"));
    cache->set(message_status(task, "replaced"));
    cache->set(message_status(task, "started", "start"));
    auto resent = std::async(std::launch::async, [&] { return cache->resend(); });
    transport->release();
    ASSERT_NIL(resent.get());
    ASSERT_EVENTUALLY_TRUE(
        messages(*transport).ends_with("starting, started, started")
    );
    EXPECT_FALSE(messages(*transport).contains("replaced"));
}

/// @brief it should try once to write each answer of a deleted task that waits behind
/// the write of another task, and no other status of it.
TEST(StatusCacheTest, DropOfADeletedTaskWritesOnlyItsAnswers) {
    const auto held = new_task("held");
    const auto task = new_task("deleted");
    const auto transport = holding(held);
    const auto cache = cache_with(transport);
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(held, "held"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "failed", "start"));
    cache->set(message_status(task, "plain"));
    cache->drop(task.key, Departure::DELETED);
    ASSERT_EQ(messages(*transport), "held, failed");
    EXPECT_EQ(transport->sent()[1][0].details.cmd, "start");
}

/// @brief it should write no plain status of a deleted task when the write in progress
/// fails because the Core is out of reach.
TEST(StatusCacheTest, DropOfADeletedTaskInAnOutageWritesNothing) {
    const auto task = new_task("deleted");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    std::future<void> dropped;
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(task, "written"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "answer", "stop"));
    dropped = std::async(std::launch::async, [&] {
        cache->drop(task.key, Departure::DELETED);
    });
    ASSERT_EVENTUALLY_FALSE(cache->latest(task.key).has_value());
    transport->release(freighter::UNREACHABLE);
    ASSERT_EQ(dropped.wait_for(std::chrono::seconds(2)), std::future_status::ready);
    EXPECT_EQ(messages(*transport), "written");
}

/// @brief it should wait for a write of the task in progress before a drop returns, so
/// no write of a deleted task's status follows the drop.
TEST(StatusCacheTest, DropOfADeletedTaskWaitsForItsWrite) {
    const auto task = new_task("deleted");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    // Declared before the guard, so the guard releases the hung write before the future
    // waits for the drop.
    std::future<void> dropped;
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(task, "written"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "discarded"));
    dropped = std::async(std::launch::async, [&] {
        cache->drop(task.key, Departure::DELETED);
    });
    ASSERT_EQ(
        dropped.wait_for(std::chrono::milliseconds(200)),
        std::future_status::timeout
    );
    EXPECT_FALSE(cache->latest(task.key).has_value());
    transport->release();
    ASSERT_EQ(dropped.wait_for(std::chrono::seconds(2)), std::future_status::ready);
    ASSERT_NIL(cache->resend());
    EXPECT_EQ(messages(*transport), "written");
}

/// @brief it should write each status of a moved task that had no attempt before a drop
/// returns, and none after it.
TEST(StatusCacheTest, DropOfAMovedTaskWritesItsWaitingStatuses) {
    const auto task = new_task("moved");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    std::future<void> dropped;
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(task, "written"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "answer", "start"));
    cache->set(message_status(task, "last"));
    dropped = std::async(std::launch::async, [&] {
        cache->drop(task.key, Departure::MOVED);
    });
    ASSERT_EVENTUALLY_FALSE(cache->latest(task.key).has_value());
    transport->release();
    ASSERT_EQ(dropped.wait_for(std::chrono::seconds(2)), std::future_status::ready);
    EXPECT_EQ(messages(*transport), "written, answer, last");
    cache->set(message_status(task, "late"));
    ASSERT_NIL(cache->resend());
    EXPECT_EQ(transport->sent().size(), 3);
}

/// @brief it should not write a status of a moved task again after its write failed, so
/// it cannot replace a status from the new rack.
TEST(StatusCacheTest, DropOfAMovedTaskWritesNoFailedStatusAgain) {
    const auto task = new_task("moved");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    transport->release(freighter::UNREACHABLE);
    cache->set(message_status(task, "failed"));
    ASSERT_EVENTUALLY_TRUE(cache->stale());
    cache->drop(task.key, Departure::MOVED);
    EXPECT_EQ(transport->sent().size(), 1);
}

/// @brief it should try the last status of a moved task only once.
TEST(StatusCacheTest, DropOfAMovedTaskTriesOnce) {
    const auto task = new_task("moved");
    const auto transport = holding(task);
    const auto cache = cache_with(transport);
    std::future<void> dropped;
    x::defer::defer release([&] { transport->release(); });
    cache->set(message_status(task, "written"));
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    cache->set(message_status(task, "answer", "start"));
    cache->set(message_status(task, "last"));
    transport->fail_next(freighter::UNREACHABLE);
    dropped = std::async(std::launch::async, [&] {
        cache->drop(task.key, Departure::MOVED);
    });
    ASSERT_EVENTUALLY_FALSE(cache->latest(task.key).has_value());
    transport->release();
    ASSERT_EQ(dropped.wait_for(std::chrono::seconds(2)), std::future_status::ready);
    ASSERT_NIL(cache->resend());
    EXPECT_EQ(messages(*transport), "written, answer");
}

/// @brief it should write and keep the statuses of a task claimed again after a drop.
TEST(StatusCacheTest, ClaimWritesStatusesAgain) {
    const auto task = new_task("returned");
    const auto transport = std::make_shared<HoldingSetClient>(synnax::resource::ID{});
    const auto cache = cache_with(transport);
    cache->drop(task.key, Departure::MOVED);
    cache->claim(task.key);
    cache->set(message_status(task, "configured"));
    ASSERT_EVENTUALLY_EQ(messages(*transport), "configured");
    ASSERT_NIL(cache->resend());
    EXPECT_EQ(messages(*transport), "configured, configured");
}

/// @brief it should keep one status per owner and send the latest one again.
TEST(StatusCacheTest, ResendSendsLatestStatusOfOwner) {
    const auto task = new_task("task");
    const auto transport = std::make_shared<HoldingSetClient>(synnax::resource::ID{});
    const auto cache = cache_with(transport);
    cache->set(message_status(task, "configured"));
    ASSERT_EVENTUALLY_EQ(transport->sent().size(), 1);
    cache->set(message_status(task, "started"));
    ASSERT_EVENTUALLY_EQ(transport->sent().size(), 2);
    ASSERT_NIL(cache->resend());
    EXPECT_EQ(messages(*transport), "configured, started, started");
    EXPECT_TRUE(transport->sent()[2][0].key.empty());
}

/// @brief it should refuse a status that names no owner.
TEST(StatusCacheTest, SetRequiresOwner) {
    const auto transport = std::make_shared<HoldingSetClient>(synnax::resource::ID{});
    StatusCache cache(synnax::status::Client(nullptr, transport, nullptr, nullptr));
    synnax::task::Status ownerless{.variant = synnax::status::VARIANT_SUCCESS};
    EXPECT_THROW(cache.set(ownerless), std::bad_optional_access);
    EXPECT_TRUE(transport->sent().empty());
}

/// @brief it should return the latest status of a task without its command key.
TEST(StatusCacheTest, LatestReturnsTheLatestStatusWithNoCommandKey) {
    const auto task = synnax::task::Task{.key = x::uuid::create(), .name = "failed"};
    const auto transport = std::make_shared<HoldingSetClient>(synnax::resource::ID{});
    StatusCache cache(synnax::status::Client(nullptr, transport, nullptr, nullptr));
    synnax::task::Status configured{
        .variant = synnax::status::VARIANT_SUCCESS,
        .message = "Task configured",
        .owner = synnax::task::resource_id(task.key),
    };
    synnax::task::Status failed{
        .variant = synnax::status::VARIANT_ERROR,
        .message = "Failed to configure task",
        .details = {.cmd = "start-cmd"},
        .owner = synnax::task::resource_id(task.key),
    };
    cache.set(configured);
    cache.set(failed);
    const auto latest = cache.latest(task.key);
    ASSERT_TRUE(latest.has_value());
    EXPECT_EQ(latest.value().message, "Failed to configure task");
    EXPECT_TRUE(latest.value().details.cmd.empty());
}

/// @brief it should return no status for a task that left this Driver or never had one.
TEST(StatusCacheTest, LatestReturnsNothingForADroppedOrUnknownTask) {
    const auto task = synnax::task::Task{.key = x::uuid::create(), .name = "released"};
    const auto transport = std::make_shared<HoldingSetClient>(synnax::resource::ID{});
    StatusCache cache(synnax::status::Client(nullptr, transport, nullptr, nullptr));
    synnax::task::Status configured{
        .variant = synnax::status::VARIANT_SUCCESS,
        .message = "Task configured",
        .owner = synnax::task::resource_id(task.key),
    };
    cache.set(configured);
    cache.drop(task.key, Departure::MOVED);
    EXPECT_FALSE(cache.latest(task.key).has_value());
    EXPECT_FALSE(cache.latest(x::uuid::create()).has_value());
}

/// @brief a status set transport for device statuses that keeps each status it gets,
/// holds each write while hold is in force, and fails the next writes with the errors
/// that fail queues.
class DeviceSetClient final : public synnax::status::SetClient {
    std::mutex mu;
    std::condition_variable cv;
    bool held = false;
    std::deque<x::errors::Error> failures;
    std::vector<synnax::status::Status<x::json::json>> written;
    std::vector<int> sizes;

public:
    std::atomic<bool> holding = false;

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::status::SetRequest &req,
        const freighter::SendOptions &
    ) override {
        std::unique_lock lock{this->mu};
        this->sizes.push_back(req.statuses_size());
        for (const auto &pb: req.statuses()) {
            auto [status, err] = synnax::status::Status<x::json::json>::from_proto(pb);
            if (err) return {{}, err};
            this->written.push_back(std::move(status));
        }
        this->holding = this->held;
        this->cv.wait(lock, [this] { return !this->held; });
        this->holding = false;
        if (!this->failures.empty()) {
            const auto err = this->failures.front();
            this->failures.pop_front();
            return {{}, err};
        }
        grpc::status::SetResponse res;
        *res.mutable_statuses() = req.statuses();
        return {res, x::errors::NIL};
    }

    void hold() {
        std::lock_guard lock{this->mu};
        this->held = true;
    }

    void release() {
        {
            std::lock_guard lock{this->mu};
            this->held = false;
        }
        this->cv.notify_all();
    }

    void fail(const x::errors::Error &err) {
        std::lock_guard lock{this->mu};
        this->failures.push_back(err);
    }

    /// @returns each status that the transport got, in order.
    std::vector<synnax::status::Status<x::json::json>> sent() {
        std::lock_guard lock{this->mu};
        return this->written;
    }

    /// @returns the number of statuses of each request, in order.
    std::vector<int> requests() {
        std::lock_guard lock{this->mu};
        return this->sizes;
    }
};

/// @brief the type of the devices that HeldDevices holds.
const std::string PORT_TYPE = "serial_port";

/// @brief the names and racks of the devices of one type that a double of the Core
/// holds. Its lookup fails the next reads with the errors that fail queues, and counts
/// the reads.
class HeldDevices {
    std::mutex mu;
    std::unordered_map<std::string, StatusOwner> held;
    std::deque<x::errors::Error> failures;

public:
    std::atomic<std::size_t> reads = 0;

    /// @brief holds the device with key, in place of the device it held with key.
    void
    put(const std::string &key,
        const std::string &name = "boiler",
        const synnax::rack::Key rack = 1) {
        std::lock_guard lock{this->mu};
        this->held[key] = StatusOwner{.name = name, .rack = rack};
    }

    void remove(const std::string &key) {
        std::lock_guard lock{this->mu};
        this->held.erase(key);
    }

    void fail(const x::errors::Error &err) {
        std::lock_guard lock{this->mu};
        this->failures.push_back(err);
    }

    /// @returns the lookup that reads the devices that held holds.
    static StatusOwnerLookup lookup(std::shared_ptr<HeldDevices> held) {
        return [held = std::move(held)](const std::vector<std::string> &keys) {
            ++held->reads;
            std::lock_guard lock{held->mu};
            std::unordered_map<std::string, StatusOwner> found;
            if (!held->failures.empty()) {
                const auto err = held->failures.front();
                held->failures.pop_front();
                return std::pair{found, err};
            }
            for (const auto &key: keys)
                if (const auto it = held->held.find(key); it != held->held.end())
                    found[key] = it->second;
            return std::pair{found, x::errors::NIL};
        };
    }
};

/// @returns a status of the device with key, with message.
synnax::status::Status<x::json::json>
device_status(const std::string &key, const std::string &message) {
    return synnax::status::Status<x::json::json>{
        .variant = synnax::status::VARIANT_SUCCESS,
        .message = message,
        .details = {{"connected", true}},
        .owner = synnax::resource::ID{.type = PORT_TYPE, .key = key},
    };
}

/// @brief a device status cache of rack 1 over doubles of the Core that hold devices a
/// and b on rack 1.
class DeviceStatusCacheTest : public ::testing::Test {
protected:
    std::shared_ptr<DeviceSetClient> transport = std::make_shared<DeviceSetClient>();
    std::shared_ptr<HeldDevices> devices = std::make_shared<HeldDevices>();
    std::unique_ptr<DeviceStatusCache> cache;

    void SetUp() override {
        this->devices->put("a");
        this->devices->put("b");
        this->cache = std::make_unique<DeviceStatusCache>(
            synnax::status::Client(nullptr, this->transport, nullptr, nullptr),
            std::unordered_map<std::string, StatusOwnerLookup>{
                {PORT_TYPE, HeldDevices::lookup(this->devices)},
            },
            1
        );
    }
};

/// @brief it should start the description with a capital.
TEST_F(DeviceStatusCacheTest, StartsTheDescriptionWithACapital) {
    auto status = device_status("a", "Failed to reach device");
    status.description = "failed to connect";
    this->cache->set(status);
    ASSERT_NIL(this->cache->flush());
    const auto sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 1);
    EXPECT_EQ(sent[0].description, "Failed to connect");
}

/// @brief it should keep a status while a flush waits for the Core to answer a write.
TEST_F(DeviceStatusCacheTest, SetDoesNotWaitOnAFlush) {
    this->cache->set(device_status("a", "Device connected"));
    this->transport->hold();
    // Declared before the guard, so the guard releases the hung write before the future
    // waits for its task.
    std::future<void> set;
    std::thread flushing([&] { ASSERT_NIL(this->cache->flush()); });
    x::defer::defer release([&] {
        this->transport->release();
        flushing.join();
    });
    ASSERT_EVENTUALLY_TRUE(this->transport->holding.load());
    set = std::async(std::launch::async, [&] {
        this->cache->set(device_status("a", "Failed to reach device"));
    });
    ASSERT_EQ(set.wait_for(std::chrono::seconds(2)), std::future_status::ready);
}

/// @brief it should write only the statuses that changed since their last write.
TEST_F(DeviceStatusCacheTest, FlushWritesOnlyNewStatuses) {
    this->cache->set(device_status("a", "Device connected"));
    this->cache->set(device_status("b", "Device connected"));
    ASSERT_NIL(this->cache->flush());
    this->cache->set(device_status("a", "Failed to reach device"));
    ASSERT_NIL(this->cache->flush());
    ASSERT_NIL(this->cache->flush());
    const auto sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 3);
    EXPECT_EQ(sent[2].owner, (synnax::resource::ID{.type = PORT_TYPE, .key = "a"}));
    EXPECT_EQ(sent[2].message, "Failed to reach device");
}

/// @returns a status of the device with key, with message, set at time.
synnax::status::Status<x::json::json> device_status(
    const std::string &key,
    const std::string &message,
    const x::telem::Timestamp time
) {
    auto status = device_status(key, message);
    status.time = time;
    return status;
}

/// @brief it should write each status of another text that came between two flushes,
/// in order, each with its own time and in a call of its own, so that a short state
/// of a device reaches the Core.
TEST_F(DeviceStatusCacheTest, FlushWritesEachTextSinceLastFlush) {
    const auto start = x::telem::Timestamp::now();
    this->cache->set(device_status("a", "Device connected", start));
    ASSERT_NIL(this->cache->flush());
    this->cache->set(
        device_status("a", "Failed to reach device", start + x::telem::MILLISECOND)
    );
    this->cache->set(
        device_status("a", "Failed to reach device", start + 2 * x::telem::MILLISECOND)
    );
    this->cache->set(
        device_status("a", "Device connected", start + 3 * x::telem::MILLISECOND)
    );
    ASSERT_NIL(this->cache->flush());
    ASSERT_NIL(this->cache->flush());
    std::vector<std::pair<std::string, x::telem::Timestamp>> got;
    for (const auto &status: this->transport->sent())
        got.emplace_back(status.message, status.time);
    EXPECT_EQ(
        got,
        (std::vector<std::pair<std::string, x::telem::Timestamp>>{
            {"Device connected", start},
            {"Failed to reach device", start + 2 * x::telem::MILLISECOND},
            {"Device connected", start + 3 * x::telem::MILLISECOND},
        })
    );
    EXPECT_EQ(this->transport->requests(), (std::vector{1, 1, 1}));
}

/// @brief it should write a failed status, and the statuses of its device after it,
/// on the next flush.
TEST_F(DeviceStatusCacheTest, FlushWritesFailedEarlierStatusesAgain) {
    this->cache->set(device_status("a", "Device connected"));
    ASSERT_NIL(this->cache->flush());
    this->cache->set(device_status("a", "Failed to reach device"));
    this->cache->set(device_status("a", "Device connected"));
    this->transport->fail(freighter::UNREACHABLE);
    ASSERT_OCCURRED_AS(this->cache->flush(), freighter::UNREACHABLE);
    ASSERT_NIL(this->cache->flush());
    ASSERT_NIL(this->cache->flush());
    std::vector<std::string> messages;
    for (const auto &status: this->transport->sent())
        messages.push_back(status.message);
    EXPECT_EQ(
        messages,
        (std::vector<std::string>{
            "Device connected",
            "Failed to reach device",
            "Failed to reach device",
            "Device connected",
        })
    );
}

/// @brief it should keep the statuses of a device when it cannot read the devices.
TEST_F(DeviceStatusCacheTest, FailedDeviceReadKeepsEarlierStatuses) {
    this->cache->set(device_status("a", "Device connected"));
    this->cache->set(device_status("a", "Failed to reach device"));
    this->devices->fail(freighter::UNREACHABLE);
    ASSERT_OCCURRED_AS(this->cache->flush(), freighter::UNREACHABLE);
    this->cache->set(device_status("a", "Device connected"));
    ASSERT_NIL(this->cache->flush());
    std::vector<std::string> messages;
    for (const auto &status: this->transport->sent())
        messages.push_back(status.message);
    EXPECT_EQ(
        messages,
        (std::vector<std::string>{
            "Device connected",
            "Failed to reach device",
            "Device connected",
        })
    );
}

/// @brief it should write at most nine statuses of a device in one flush, the latest
/// last.
TEST_F(DeviceStatusCacheTest, FlushWritesNoMoreThanNineStatusesOfDevice) {
    for (int i = 0; i < 20; i++)
        this->cache->set(device_status("a", "Change " + std::to_string(i)));
    ASSERT_NIL(this->cache->flush());
    const auto sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 9);
    EXPECT_EQ(sent.front().message, "Change 11");
    EXPECT_EQ(sent.back().message, "Change 19");
}

/// @brief it should not call the Core on a flush with no new status.
TEST_F(DeviceStatusCacheTest, FlushWithNoNewStatusCallsNothing) {
    ASSERT_NIL(this->cache->flush());
    EXPECT_EQ(this->devices->reads.load(), 0);
    this->cache->set(device_status("a", "Device connected"));
    ASSERT_NIL(this->cache->flush());
    ASSERT_NIL(this->cache->flush());
    EXPECT_EQ(this->devices->reads.load(), 1);
    EXPECT_EQ(this->transport->sent().size(), 1);
}

/// @brief it should write each status with the current name and rack of its device.
TEST_F(DeviceStatusCacheTest, WritesTheCurrentNameAndRack) {
    this->devices->put("a", "kettle");
    auto status = device_status("a", "Device connected");
    status.name = "boiler";
    this->cache->set(status);
    ASSERT_NIL(this->cache->flush());
    const auto sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 1);
    EXPECT_EQ(sent[0].name, "kettle");
    EXPECT_EQ(sent[0].details["rack"], 1);
}

/// @brief it should write a status again on the next flush after its write fails.
TEST_F(DeviceStatusCacheTest, FlushWritesAFailedStatusAgain) {
    this->cache->set(device_status("a", "Device connected"));
    this->transport->fail(freighter::UNREACHABLE);
    ASSERT_OCCURRED_AS(this->cache->flush(), freighter::UNREACHABLE);
    ASSERT_NIL(this->cache->flush());
    ASSERT_NIL(this->cache->flush());
    const auto sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 2);
    EXPECT_EQ(sent[1].message, "Device connected");
}

/// @brief it should write no status when it cannot read the devices, and write them all
/// on the next flush.
TEST_F(DeviceStatusCacheTest, FailedDeviceReadWritesNothing) {
    this->cache->set(device_status("a", "Device connected"));
    this->cache->set(device_status("b", "Device connected"));
    this->devices->fail(freighter::UNREACHABLE);
    ASSERT_OCCURRED_AS(this->cache->flush(), freighter::UNREACHABLE);
    EXPECT_TRUE(this->transport->sent().empty());
    ASSERT_NIL(this->cache->flush());
    EXPECT_EQ(this->transport->sent().size(), 2);
}

/// @brief it should forget a device that the Core no longer holds.
TEST_F(DeviceStatusCacheTest, ForgetsADeviceTheCoreDoesNotHold) {
    this->devices->remove("a");
    this->cache->set(device_status("a", "Device connected"));
    ASSERT_NIL(this->cache->flush());
    this->devices->put("a");
    ASSERT_NIL(this->cache->resend());
    EXPECT_TRUE(this->transport->sent().empty());
}

/// @brief it should forget a device that moved to another rack, so a re-send does not
/// write over the status that the other rack writes.
TEST_F(DeviceStatusCacheTest, ForgetsADeviceOnAnotherRack) {
    this->devices->put("a", "boiler", 2);
    this->cache->set(device_status("a", "Device not connected"));
    ASSERT_NIL(this->cache->flush());
    EXPECT_TRUE(this->transport->sent().empty());
    this->devices->put("a");
    ASSERT_NIL(this->cache->resend());
    EXPECT_TRUE(this->transport->sent().empty());
}

/// @brief it should write the latest status of each device again, stamped now, a
/// released device's included.
TEST_F(DeviceStatusCacheTest, ResendWritesEveryDevice) {
    this->cache->set(device_status("a", "Device connected"));
    auto released = device_status("b", "Device not connected");
    released.variant = synnax::status::VARIANT_DISABLED;
    released.details["connected"] = false;
    this->cache->set(released);
    ASSERT_NIL(this->cache->flush());
    const auto before = x::telem::Timestamp::now();
    ASSERT_NIL(this->cache->resend());
    auto sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 4);
    std::vector<std::string> messages;
    for (std::size_t i = 2; i < sent.size(); i++) {
        EXPECT_GE(sent[i].time, before);
        messages.push_back(sent[i].message);
    }
    std::ranges::sort(messages);
    EXPECT_EQ(
        messages,
        (std::vector<std::string>{"Device connected", "Device not connected"})
    );
}

/// @brief a device status cache of rack 1 over doubles of the Core that hold serial
/// port a and TCP server feed on rack 1.
class TypedStatusCacheTest : public ::testing::Test {
protected:
    std::shared_ptr<DeviceSetClient> transport = std::make_shared<DeviceSetClient>();
    std::shared_ptr<std::vector<std::vector<std::string>>>
        looked_up = std::make_shared<std::vector<std::vector<std::string>>>();
    /// @brief errors that the next lookups of TCP servers return, in order.
    std::shared_ptr<std::deque<x::errors::Error>>
        lookup_failures = std::make_shared<std::deque<x::errors::Error>>();
    std::unique_ptr<DeviceStatusCache> cache;

    void SetUp() override {
        auto ports = std::make_shared<HeldDevices>();
        ports->put("a");
        this->cache = std::make_unique<DeviceStatusCache>(
            synnax::status::Client(nullptr, this->transport, nullptr, nullptr),
            std::unordered_map<std::string, StatusOwnerLookup>{
                {PORT_TYPE, HeldDevices::lookup(ports)},
                {"tcp_server",
                 [looked_up = this->looked_up, failures = this->lookup_failures](
                     const std::vector<std::string> &keys
                 ) {
                     looked_up->push_back(keys);
                     std::unordered_map<std::string, StatusOwner> found;
                     if (!failures->empty()) {
                         const auto err = failures->front();
                         failures->pop_front();
                         return std::pair{found, err};
                     }
                     for (const auto &key: keys)
                         if (key == "feed")
                             found[key] = {.name = "Telemetry feed", .rack = 1};
                     return std::pair{found, x::errors::NIL};
                 }},
            },
            1
        );
    }

    /// @returns a status of the TCP server with key.
    static synnax::status::Status<x::json::json> server_status(const std::string &key) {
        return synnax::status::Status<x::json::json>{
            .variant = synnax::status::VARIANT_SUCCESS,
            .message = "Server connected",
            .details = {{"server", key}},
            .owner = synnax::resource::ID{.type = "tcp_server", .key = key},
        };
    }
};

/// @brief it should write the status of a typed device with the name and rack that the
/// lookup of its type reads.
TEST_F(TypedStatusCacheTest, WritesATypedStatusWithTheNameOfItsLookup) {
    this->cache->set(server_status("feed"));
    ASSERT_NIL(this->cache->flush());
    const auto sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 1);
    EXPECT_EQ(sent[0].name, "Telemetry feed");
    EXPECT_EQ(sent[0].details["rack"], 1);
    EXPECT_EQ(sent[0].details["server"], "feed");
    EXPECT_EQ(*this->looked_up, (std::vector<std::vector<std::string>>{{"feed"}}));
}

/// @brief it should read each type of device through its own lookup in one flush.
TEST_F(TypedStatusCacheTest, FlushWritesEachTypeThroughItsLookup) {
    this->cache->set(server_status("feed"));
    this->cache->set(device_status("a", "Device connected"));
    ASSERT_NIL(this->cache->flush());
    std::vector<std::string> owners;
    for (const auto &status: this->transport->sent())
        owners.push_back(status.owner.value().type);
    std::ranges::sort(owners);
    EXPECT_EQ(owners, (std::vector<std::string>{PORT_TYPE, "tcp_server"}));
}

/// @brief it should forget a typed device that its lookup does not find.
TEST_F(TypedStatusCacheTest, ForgetsATypedDeviceItsLookupDoesNotFind) {
    this->cache->set(server_status("gone"));
    ASSERT_NIL(this->cache->flush());
    ASSERT_NIL(this->cache->resend());
    EXPECT_TRUE(this->transport->sent().empty());
}

/// @brief it should write the statuses of other types when the lookup of one type
/// fails, and write the statuses of that type on the next flush.
TEST_F(TypedStatusCacheTest, LookupFailureOfOneTypeLeavesTheOthers) {
    this->lookup_failures->push_back(freighter::UNREACHABLE);
    this->cache->set(server_status("feed"));
    this->cache->set(device_status("a", "Device connected"));
    ASSERT_OCCURRED_AS(this->cache->flush(), freighter::UNREACHABLE);
    auto sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 1);
    EXPECT_EQ(sent[0].owner.value().type, PORT_TYPE);
    ASSERT_NIL(this->cache->flush());
    sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 2);
    EXPECT_EQ(sent[1].owner.value().type, "tcp_server");
    EXPECT_EQ(sent[1].name, "Telemetry feed");
}

/// @brief it should refuse a status whose details are not an object.
TEST_F(TypedStatusCacheTest, RefusesDetailsThatAreNotAnObject) {
    auto status = server_status("feed");
    status.details = x::json::json::array({1, 2});
    EXPECT_THROW(this->cache->set(status), std::invalid_argument);
}

/// @brief it should write a typed status with no details and the rack added.
TEST_F(TypedStatusCacheTest, WritesATypedStatusWithNoDetails) {
    auto status = server_status("feed");
    status.details = nullptr;
    this->cache->set(status);
    ASSERT_NIL(this->cache->flush());
    const auto sent = this->transport->sent();
    ASSERT_EQ(sent.size(), 1);
    EXPECT_EQ(sent[0].details["rack"], 1);
}

/// @brief it should refuse a status whose owner has a type with no lookup.
TEST_F(TypedStatusCacheTest, RefusesAnOwnerTypeWithNoLookup) {
    auto status = server_status("feed");
    status.owner = synnax::resource::ID{.type = "udp_socket", .key = "feed"};
    EXPECT_THROW(this->cache->set(status), std::invalid_argument);
}
}
