// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <condition_variable>
#include <functional>
#include <mutex>
#include <thread>

#include "gtest/gtest.h"

#include "client/cpp/rack/proto.gen.h"
#include "client/cpp/tcp/server/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/outbox/testutil/testutil.h"
#include "driver/rack/status/status.h"

namespace driver::rack::status {
/// @brief returns true when owner owns status.
bool owns(
    const synnax::resource::ID &owner,
    const ::service::status::pb::Status &status
) {
    return synnax::resource::ID::from_proto(status.owner()).first == owner;
}

/// @brief reads statuses until match returns true for one, a read fails, or timeout
/// passes. Other tests write statuses to the same channel, so a frame count does not
/// bound the wait. On timeout, closes the sending end of streamer to end a blocked
/// read, so the caller must not read from streamer after a false return.
bool read_until(
    synnax::framer::Streamer &streamer,
    const std::function<bool(const x::json::json &)> &match,
    const x::telem::TimeSpan timeout = 10 * x::telem::SECOND
) {
    std::mutex mu;
    std::condition_variable cv;
    bool done = false;
    std::thread watchdog([&] {
        std::unique_lock lock(mu);
        if (!cv.wait_for(lock, timeout.chrono(), [&] { return done; }))
            streamer.close_send();
    });
    x::defer::defer stop([&] {
        {
            std::lock_guard lock(mu);
            done = true;
        }
        cv.notify_one();
        watchdog.join();
    });
    while (true) {
        auto [frm, err] = streamer.read();
        if (err) return false;
        for (size_t c = 0; c < frm.size(); c++)
            for (const auto &raw: frm.series->at(c).strings())
                if (match(x::json::json::parse(raw))) return true;
    }
}

/// @brief a status set transport that fails the first rack heartbeat and the first
/// re-send of task statuses, and echoes every other write.
class ScriptedSetClient final : public synnax::status::SetClient {
    const synnax::resource::ID rack;

public:
    std::atomic<int> beats = 0;
    std::atomic<int> task_writes = 0;

    explicit ScriptedSetClient(synnax::resource::ID rack): rack(std::move(rack)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::status::SetRequest &req,
        const freighter::SendOptions &
    ) override {
        // The first task write is the started status, and the second is a re-send.
        if (owns(this->rack, req.statuses(0))) {
            if (this->beats++ == 0) return {{}, freighter::UNREACHABLE};
        } else if (this->task_writes++ == 1)
            return {{}, freighter::UNREACHABLE};
        grpc::status::SetResponse res;
        *res.mutable_statuses() = req.statuses();
        return {res, x::errors::NIL};
    }
};

/// @brief a status set transport that fails the first rack heartbeat with err, and
/// echoes every other write.
class FailedBeatSetClient final : public synnax::status::SetClient {
    const synnax::resource::ID rack;
    const x::errors::Error err;

public:
    std::atomic<int> beats = 0;
    std::atomic<int> task_writes = 0;

    FailedBeatSetClient(synnax::resource::ID rack, const x::errors::Error &err):
        rack(std::move(rack)), err(err) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::status::SetRequest &req,
        const freighter::SendOptions &
    ) override {
        if (!owns(this->rack, req.statuses(0)))
            this->task_writes++;
        else if (this->beats++ == 0)
            return {{}, this->err};
        grpc::status::SetResponse res;
        *res.mutable_statuses() = req.statuses();
        return {res, x::errors::NIL};
    }
};

/// @brief a status set transport that fails the first lost task status writes, and
/// echoes every other write.
class LostTaskWriteSetClient final : public synnax::status::SetClient {
    const synnax::resource::ID rack;
    const int lost;

public:
    std::atomic<int> beats = 0;
    std::atomic<int> task_writes = 0;

    explicit LostTaskWriteSetClient(synnax::resource::ID rack, const int lost = 1):
        rack(std::move(rack)), lost(lost) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::status::SetRequest &req,
        const freighter::SendOptions &
    ) override {
        if (owns(this->rack, req.statuses(0)))
            this->beats++;
        else if (this->task_writes++ < this->lost)
            return {{}, freighter::UNREACHABLE};
        grpc::status::SetResponse res;
        *res.mutable_statuses() = req.statuses();
        return {res, x::errors::NIL};
    }
};

/// @brief a status set transport that holds the second rack heartbeat past LATE_GAP,
/// and echoes every write.
class SlowSetClient final : public synnax::status::SetClient {
    const synnax::resource::ID rack;

public:
    std::atomic<int> beats = 0;
    std::atomic<int> task_writes = 0;

    explicit SlowSetClient(synnax::resource::ID rack): rack(std::move(rack)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::status::SetRequest &req,
        const freighter::SendOptions &
    ) override {
        if (!owns(this->rack, req.statuses(0)))
            this->task_writes++;
        else if (this->beats++ == 1)
            std::this_thread::sleep_for((LATE_GAP + x::telem::SECOND / 2).chrono());
        grpc::status::SetResponse res;
        *res.mutable_statuses() = req.statuses();
        return {res, x::errors::NIL};
    }
};

/// @brief a status set transport that keeps the last rack heartbeat and echoes every
/// write.
class BeatRecorder final : public synnax::status::SetClient {
    const synnax::resource::ID rack;
    mutable std::mutex mu;
    synnax::rack::Status last;

public:
    std::atomic<int> beats = 0;

    explicit BeatRecorder(synnax::resource::ID rack): rack(std::move(rack)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::status::SetRequest &req,
        const freighter::SendOptions &
    ) override {
        if (owns(this->rack, req.statuses(0))) {
            auto [stat, err] = synnax::rack::Status::from_proto(req.statuses(0));
            if (err) return {{}, err};
            std::lock_guard lock(this->mu);
            this->last = std::move(stat);
            this->beats++;
        }
        grpc::status::SetResponse res;
        *res.mutable_statuses() = req.statuses();
        return {res, x::errors::NIL};
    }

    [[nodiscard]] synnax::rack::Status last_beat() const {
        std::lock_guard lock(this->mu);
        return this->last;
    }
};

/// @brief a status set transport that counts the writes of the statuses that one owner
/// holds, and echoes every write.
class OwnerWriteCounter final : public synnax::status::SetClient {
    const synnax::resource::ID owner;

public:
    std::atomic<int> writes = 0;

    explicit OwnerWriteCounter(synnax::resource::ID owner): owner(std::move(owner)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::status::SetRequest &req,
        const freighter::SendOptions &
    ) override {
        if (owns(this->owner, req.statuses(0))) this->writes++;
        grpc::status::SetResponse res;
        *res.mutable_statuses() = req.statuses();
        return {res, x::errors::NIL};
    }
};

/// @brief a connectivity transport that reports a Core clock offset from this host.
class SkewedCheckClient final : public synnax::connection::CheckClient {
public:
    /// @brief how far this host is ahead of the Core.
    std::atomic<std::int64_t> skew = 0;

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::connectivity::CheckResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::connectivity::CheckRequest &,
        const freighter::SendOptions &
    ) override {
        grpc::connectivity::CheckResponse res;
        res.set_node_version("0.0.0");
        res.set_node_time((x::telem::Timestamp::now() -
                           x::telem::TimeSpan(this->skew.load()))
                              .nanoseconds());
        return {res, x::errors::NIL};
    }
};

/// @brief creates a task context on the client for the rack, with new status caches
/// and an open outbox.
std::shared_ptr<driver::task::SynnaxContext> create_context(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::rack::Key rack
) {
    return std::make_shared<driver::task::SynnaxContext>(
        client,
        std::make_shared<driver::task::StatusCache>(client->statuses),
        std::make_shared<driver::task::DeviceStatusCache>(client, rack),
        std::pair{::driver::outbox::testutil::open(client->statuses), x::errors::NIL}
    );
}

/// @brief returns a T that the status client of client writes through, as the rack.
template<typename T, typename... Args>
std::shared_ptr<T> route_statuses(
    synnax::Synnax &client,
    const synnax::rack::Key rack,
    const Args &...args
) {
    auto transport = std::make_shared<T>(synnax::rack::resource_id(rack), args...);
    client.statuses = synnax::status::Client(nullptr, transport, nullptr, nullptr);
    return transport;
}

/// @brief returns the state task of a rack.
synnax::task::Task state_task() {
    return {.name = "state", .type = TASK_TYPE, .internal = true};
}

/// @brief it should report nominal driver status via state streamer.
TEST(stateTests, Nominal) {
    x::breaker::Breaker cancel;
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));
    auto ch = ASSERT_NIL_P(
        client->channels.retrieve(synnax::status::STATUS_SET_CHANNEL_NAME)
    );
    auto ctx = create_context(client, rack.key);
    auto task = synnax::task::Task{
        .name = "state",
        .type = driver::rack::status::TASK_TYPE,
        .internal = true
    };
    ASSERT_NIL(rack.tasks.create(task));
    auto hb = driver::rack::status::Task::configure(ctx, task);
    auto cmd = synnax::task::Command{
        .task = task.key,
        .type = "start",
    };
    cancel.start();
    hb->exec(cmd, cancel);
    cancel.stop();
    x::defer::defer stop([&hb]() { hb->stop(false); });
    auto streamer = ASSERT_NIL_P(client->telem.open_streamer(
        synnax::framer::StreamerConfig{
            .channels = {ch.key},
        }
    ));
    const auto owner = synnax::rack::resource_id(rack.key).to_json();
    x::json::json j;
    ASSERT_TRUE(read_until(streamer, [&](const x::json::json &stat) {
        if (stat.value("owner", x::json::json()) != owner) return false;
        j = stat;
        return true;
    }));
    EXPECT_EQ(j["variant"], synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(j["message"], "Driver is running");
    ASSERT_NIL(streamer.close());
}

/// @brief it should send the context's current rack name in each heartbeat.
TEST(stateTests, RenamedRack) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));
    auto ch = ASSERT_NIL_P(
        client->channels.retrieve(synnax::status::STATUS_SET_CHANNEL_NAME)
    );
    auto ctx = create_context(client, rack.key);
    ctx->set_rack_name(rack.name);
    auto task = synnax::task::Task{
        .name = "state",
        .type = driver::rack::status::TASK_TYPE,
        .internal = true,
    };
    ASSERT_NIL(rack.tasks.create(task));
    auto streamer = ASSERT_NIL_P(client->telem.open_streamer(
        synnax::framer::StreamerConfig{.channels = {ch.key}}
    ));
    auto hb = driver::rack::status::Task::configure(ctx, task);
    ASSERT_NE(hb, nullptr);
    x::defer::defer stop([&hb]() { hb->stop(false); });
    const auto owner = synnax::rack::resource_id(rack.key).to_json();
    const auto next_beat_name = [&]() -> std::string {
        std::string name;
        read_until(streamer, [&](const x::json::json &j) {
            if (j.value("owner", x::json::json()) != owner) return false;
            name = j["name"];
            return true;
        });
        return name;
    };
    ASSERT_EQ(next_beat_name(), "test_rack");

    ctx->set_rack_name("renamed_rack");
    // A beat in flight during the rename may still carry the old name.
    bool renamed = false;
    for (int i = 0; i < 3 && !renamed; i++)
        renamed = next_beat_name() == "renamed_rack";
    ASSERT_TRUE(renamed);
    EXPECT_EQ(next_beat_name(), "renamed_rack");
    EXPECT_EQ(next_beat_name(), "renamed_rack");
    ASSERT_NIL(streamer.close());
}

/// @brief it should report the task as running while the heartbeat is live, and as
/// not running once it stops.
TEST(stateTests, TaskRunningTransitions) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));
    auto ch = ASSERT_NIL_P(
        client->channels.retrieve(synnax::status::STATUS_SET_CHANNEL_NAME)
    );
    auto ctx = create_context(client, rack.key);
    auto task = synnax::task::Task{
        .name = "state",
        .type = driver::rack::status::TASK_TYPE,
        .internal = true,
    };
    ASSERT_NIL(rack.tasks.create(task));
    const auto owner = synnax::task::resource_id(task.key).to_json();
    // The started status is written once, so the streamer must be open before the
    // task is configured.
    auto streamer = ASSERT_NIL_P(client->telem.open_streamer(
        synnax::framer::StreamerConfig{.channels = {ch.key}}
    ));
    auto hb = driver::rack::status::Task::configure(ctx, task);
    ASSERT_NE(hb, nullptr);

    EXPECT_TRUE(read_until(streamer, [&](const x::json::json &j) {
        if (j.value("owner", x::json::json()) != owner) return false;
        EXPECT_EQ(j["details"]["running"], true);
        return true;
    }));

    hb->stop(false);

    EXPECT_TRUE(read_until(streamer, [&](const x::json::json &j) {
        if (j.value("owner", x::json::json()) != owner ||
            j["details"]["running"] != false)
            return false;
        EXPECT_EQ(j["message"], "Stopped");
        return true;
    }));
    ASSERT_NIL(streamer.close());
}

/// @brief it should write the started status before configure returns, so the task
/// manager never keeps a status that the last run left.
TEST(stateTests, StartedBeforeConfigureReturns) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(client->racks.create("test_rack"));
    const auto statuses = std::make_shared<driver::task::StatusCache>(client->statuses);
    auto ctx = std::make_shared<driver::task::SynnaxContext>(
        client,
        statuses,
        std::make_shared<driver::task::DeviceStatusCache>(client, rack.key),
        std::pair{::driver::outbox::testutil::open(client->statuses), x::errors::NIL}
    );
    auto task = synnax::task::Task{
        .name = "state",
        .type = driver::rack::status::TASK_TYPE,
        .internal = true,
    };
    ASSERT_NIL(rack.tasks.create(task));
    auto hb = driver::rack::status::Task::configure(ctx, task);
    ASSERT_NE(hb, nullptr);
    const auto started = statuses->latest(task.key);
    hb->stop(false);
    ASSERT_TRUE(started.has_value());
    EXPECT_EQ(started.value().message, "Started");
    EXPECT_TRUE(started.value().details.running);
}

/// @brief it should send task statuses again on the first heartbeat that succeeds after
/// a failed one, try again on the next heartbeat when the re-send fails, and stop once
/// a re-send succeeds.
TEST(stateTests, ResendsTaskStatusesUntilTheyReachTheCore) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const synnax::rack::Rack rack{.key = 1, .name = "test_rack"};
    const auto transport = route_statuses<ScriptedSetClient>(*client, rack.key);
    const auto ctx = create_context(client, rack.key);
    Task hb(rack, state_task(), ctx);
    x::defer::defer stop([&hb]() { hb.stop(false); });
    // Beat 1 fails, the re-send after beat 2 fails, beat 3 re-sends, and beat 4 sends
    // nothing. Beat 5 starts once beat 4 is done.
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        transport->beats.load(),
        5,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(transport->task_writes.load(), 3);
}

/// @brief it should send task statuses again after the Core cancelled a heartbeat, and
/// not after the stop of the Driver cut one.
TEST(stateTests, ResendsTaskStatusesOnlyWhenTheCoreCancelsAHeartbeat) {
    for (const auto &[err, writes]:
         {std::pair{freighter::CANCELLED, 2}, std::pair{x::errors::CANCELLED, 1}}) {
        auto client = std::make_shared<synnax::Synnax>(new_test_client());
        const synnax::rack::Rack rack{.key = 1, .name = "test_rack"};
        const auto transport = route_statuses<FailedBeatSetClient>(
            *client,
            rack.key,
            err
        );
        const auto ctx = create_context(client, rack.key);
        Task hb(rack, state_task(), ctx);
        x::defer::defer stop([&hb]() { hb.stop(false); });
        // Beat 1 fails. Beat 3 starts once beat 2 is done.
        ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
            transport->beats.load(),
            3,
            std::chrono::seconds(10),
            std::chrono::milliseconds(10)
        );
        EXPECT_EQ(transport->task_writes.load(), writes) << err;
    }
}

/// @brief it should send task statuses again after a heartbeat that succeeds more than
/// LATE_GAP after the one before it, and only once.
TEST(stateTests, ResendsTaskStatusesAfterALateHeartbeat) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const synnax::rack::Rack rack{.key = 1, .name = "test_rack"};
    const auto transport = route_statuses<SlowSetClient>(*client, rack.key);
    const auto ctx = create_context(client, rack.key);
    Task hb(rack, state_task(), ctx);
    x::defer::defer stop([&hb]() { hb.stop(false); });
    // Beat 2 is late and re-sends, and beat 3 sends nothing. Beat 4 starts once beat 3
    // is done.
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        transport->beats.load(),
        4,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(transport->task_writes.load(), 2);
}

/// @brief it should send task statuses again, and only once, after a task status write
/// fails while every heartbeat succeeds.
TEST(stateTests, ResendsTaskStatusesAfterAFailedWrite) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const synnax::rack::Rack rack{.key = 1, .name = "test_rack"};
    const auto transport = route_statuses<LostTaskWriteSetClient>(*client, rack.key);
    const auto ctx = create_context(client, rack.key);
    Task hb(rack, state_task(), ctx);
    x::defer::defer stop([&hb]() { hb.stop(false); });
    // Beat 1 re-sends the started status, and beat 2 sends nothing. Beat 3 starts once
    // beat 2 is done.
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        transport->beats.load(),
        3,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(transport->task_writes.load(), 2);
}

/// @brief it should send task statuses again on the next heartbeat after a re-send
/// fails while every heartbeat succeeds.
TEST(stateTests, RetriesAFailedResend) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const synnax::rack::Rack rack{.key = 1, .name = "test_rack"};
    const auto transport = route_statuses<LostTaskWriteSetClient>(*client, rack.key, 2);
    const auto ctx = create_context(client, rack.key);
    Task hb(rack, state_task(), ctx);
    x::defer::defer stop([&hb]() { hb.stop(false); });
    // Beat 1 fails its re-send, beat 2 repairs it, and beat 3 sends nothing. Beat 4
    // starts once beat 3 is done.
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        transport->beats.load(),
        4,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(transport->task_writes.load(), 3);
}

/// @brief it should write a device status that a task set on the next heartbeat, and
/// only once.
TEST(stateTests, WritesDeviceStatusOnTheNextHeartbeat) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(client->racks.create("device_status_rack"));
    synnax::tcp::server::Server server{
        .rack = rack.key,
        .name = "heartbeat",
        .address = {.host = "127.0.0.1", .port = 9},
    };
    ASSERT_NIL(client->tcp.servers.create(server));
    const auto device = synnax::tcp::server::resource_id(server.key);
    const auto transport = std::make_shared<OwnerWriteCounter>(device);
    client->statuses = synnax::status::Client(nullptr, transport, nullptr, nullptr);
    const auto ctx = create_context(client, rack.key);
    ctx->set_device_status(
        synnax::status::Status<x::json::json>{
            .variant = ::synnax::status::VARIANT_SUCCESS,
            .message = "Device connected",
            .details = {{"connected", true}},
            .owner = device,
        }
    );
    Task hb(rack, state_task(), ctx);
    x::defer::defer stop([&hb]() { hb.stop(false); });
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        transport->writes.load(),
        1,
        std::chrono::seconds(3),
        std::chrono::milliseconds(10)
    );
    std::this_thread::sleep_for((EMISSION_RATE.period() * 2).chrono());
    EXPECT_EQ(transport->writes.load(), 1);
}

/// @brief it should report the variant, message, and description of its health in each
/// heartbeat.
TEST(stateTests, ReportsHealth) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const synnax::rack::Rack rack{.key = 1, .name = "test_rack"};
    const auto transport = route_statuses<BeatRecorder>(*client, rack.key);
    const auto ctx = create_context(client, rack.key);
    Task hb(
        rack,
        state_task(),
        ctx,
        Health{
            .variant = synnax::status::VARIANT_ERROR,
            .message = "Driver 0.59.3 cannot work with Core 0.60.1",
            .description = "Install the Driver release that matches the Core.",
        }
    );
    x::defer::defer stop([&hb]() { hb.stop(false); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        transport->beats.load(),
        1,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto beat = transport->last_beat();
    EXPECT_EQ(beat.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(beat.message, "Driver 0.59.3 cannot work with Core 0.60.1");
    EXPECT_EQ(beat.description, "Install the Driver release that matches the Core.");
    EXPECT_EQ(beat.owner, synnax::rack::resource_id(rack.key));
    EXPECT_TRUE(beat.details.running);
}

/// @brief it should report a raised alert over a health that is a success, and its own
/// health again once the alert clears.
TEST(stateTests, ReportsRaisedAlert) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const synnax::rack::Rack rack{.key = 1, .name = "test_rack"};
    const auto transport = route_statuses<BeatRecorder>(*client, rack.key);
    const auto ctx = create_context(client, rack.key);
    const auto alert = std::make_shared<Alert>();
    alert->raise(
        Health{
            .variant = synnax::status::VARIANT_WARNING,
            .message = "Outbox stuck",
            .description = "The Core has not taken a set.",
        }
    );
    Task hb(rack, state_task(), ctx, Health{}, {alert});
    x::defer::defer stop([&hb]() { hb.stop(false); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        transport->beats.load(),
        1,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto raised = transport->last_beat();
    EXPECT_EQ(raised.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(raised.message, "Outbox stuck");
    EXPECT_EQ(raised.description, "The Core has not taken a set.");
    alert->clear();
    const auto beats = transport->beats.load();
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        transport->beats.load(),
        beats + 2,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(transport->last_beat().message, "Driver is running");
}

/// @brief it should report a health that is not a success over raised alerts, and the
/// first raised alert over a success.
TEST(stateTests, HealthOverridesAlerts) {
    const auto first = std::make_shared<Alert>();
    const auto second = std::make_shared<Alert>();
    second->raise(Health{.variant = synnax::status::VARIANT_WARNING, .message = "b"});
    const Health error{.variant = synnax::status::VARIANT_ERROR, .message = "e"};
    EXPECT_EQ(with_alerts(error, {first, second}).message, "e");
    EXPECT_EQ(with_alerts(Health{}, {first, second}).message, "b");
    first->raise(Health{.variant = synnax::status::VARIANT_WARNING, .message = "a"});
    EXPECT_EQ(with_alerts(Health{}, {first, second}).message, "a");
    first->clear();
    second->clear();
    EXPECT_EQ(with_alerts(Health{}, {first, second}).message, "Driver is running");
}

/// @brief it should report a raised notice over a success, add its description to an
/// error, and keep a warning.
TEST(stateTests, ReportsNoticesByHealth) {
    const auto notice = std::make_shared<Alert>();
    const Health error{
        .variant = synnax::status::VARIANT_ERROR,
        .message = "e",
        .description = "Why.",
    };
    const Health warning{.variant = synnax::status::VARIANT_WARNING, .message = "w"};
    EXPECT_EQ(with_notices(error, {notice}).description, "Why.");
    notice->raise(
        Health{
            .variant = synnax::status::VARIANT_WARNING,
            .message = "n",
            .description = "Notice.",
        }
    );
    EXPECT_EQ(with_notices(Health{}, {notice}).message, "n");
    const auto added = with_notices(error, {notice});
    EXPECT_EQ(added.message, "e");
    EXPECT_EQ(added.description, "Why. Notice.");
    EXPECT_EQ(with_notices(warning, {notice}).message, "w");
    EXPECT_EQ(with_notices(warning, {notice}).description, "");
}

/// @brief it should add the description of each later notice to the first one, so that
/// one notice hides no other.
TEST(stateTests, ReportsEveryNotice) {
    const auto first = std::make_shared<Alert>();
    const auto second = std::make_shared<Alert>();
    for (const auto &[notice, text]: {std::pair{first, "one"}, {second, "two"}})
        notice->raise(
            Health{
                .variant = synnax::status::VARIANT_WARNING,
                .message = text,
                .description = std::string(text) + ".",
            }
        );
    const auto both = with_notices(Health{}, {first, second});
    EXPECT_EQ(both.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(both.message, "one");
    EXPECT_EQ(both.description, "one. two.");
    first->clear();
    EXPECT_EQ(with_notices(Health{}, {first, second}).message, "two");
}

/// @brief it should warn while the clock skew to the Core exceeds the threshold, and
/// return to its health once the skew is back under it.
TEST(stateTests, WarnsOnClockSkew) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto check_transport = std::make_unique<SkewedCheckClient>();
    auto *skewed = check_transport.get();
    skewed->skew = (3 * x::telem::SECOND).nanoseconds();
    client->connectivity = std::make_shared<synnax::connection::Checker>(
        std::move(check_transport),
        x::telem::HOUR,
        std::make_shared<synnax::connection::Versions>("0.0.0"),
        "",
        x::telem::SECOND
    );
    const synnax::rack::Rack rack{.key = 1, .name = "test_rack"};
    const auto transport = route_statuses<BeatRecorder>(*client, rack.key);
    const auto ctx = create_context(client, rack.key);
    Task hb(rack, state_task(), ctx);
    x::defer::defer stop([&hb]() { hb.stop(false); });
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        transport->beats.load(),
        1,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto warned = transport->last_beat();
    EXPECT_EQ(warned.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(warned.message, "Clock out of sync with the Core");
    EXPECT_NE(warned.description.find("ahead of the Core"), std::string::npos);
    EXPECT_NE(warned.description.find("1s limit"), std::string::npos);
    EXPECT_NE(warned.description.find("NTP"), std::string::npos);
    EXPECT_TRUE(warned.details.running);
    skewed->skew = 0;
    client->connectivity->check();
    const auto beats = transport->beats.load();
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        transport->beats.load(),
        beats + 2,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto cleared = transport->last_beat();
    EXPECT_EQ(cleared.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(cleared.message, "Driver is running");
    EXPECT_EQ(cleared.description, "");
}

/// @brief it should say the clock is behind the Core when the skew is negative, and
/// print the skew without rounding it to the limit.
TEST(stateTests, WarnsWhenClockBehind) {
    const auto health = with_clock_skew(
        Health{},
        synnax::connection::State{
            .clock_skew = x::telem::TimeSpan::ZERO() - x::telem::SECOND -
                          400 * x::telem::MICROSECOND,
            .clock_skew_exceeded = true,
            .clock_skew_threshold = x::telem::SECOND,
        }
    );
    EXPECT_EQ(health.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(health.message, "Clock out of sync with the Core");
    EXPECT_EQ(
        health.description,
        "The clock of this host is 1s 400us behind the Core, more than the 1s limit. "
        "Synchronize both clocks with NTP. See " +
            CLOCK_TROUBLESHOOTING_URL + "."
    );
}

/// @brief it should report a health that is not a success over a clock skew warning.
TEST(stateTests, HealthOverridesClockSkew) {
    const Health error{
        .variant = synnax::status::VARIANT_ERROR,
        .message = "Driver 0.59.3 cannot work with Core 0.60.1",
        .description = "Install the Driver release that matches the Core.",
    };
    const auto health = with_clock_skew(
        error,
        synnax::connection::State{
            .clock_skew = 3 * x::telem::SECOND,
            .clock_skew_exceeded = true,
            .clock_skew_threshold = x::telem::SECOND,
        }
    );
    EXPECT_EQ(health.variant, error.variant);
    EXPECT_EQ(health.message, error.message);
    EXPECT_EQ(health.description, error.description);
}

/// @brief it should show the rack warning over a healthy status.
TEST(RackStatusHealth, ShowsRackWarning) {
    const auto h = with_warning(Health{}, {"Failed to reach the Core", "why"});
    ASSERT_EQ(h.variant, ::synnax::status::VARIANT_WARNING);
    ASSERT_EQ(h.message, "Failed to reach the Core");
    ASSERT_EQ(h.description, "why");
}

/// @brief it should keep an error health over the rack warning.
TEST(RackStatusHealth, KeepsErrorOverRackWarning) {
    const Health error{.variant = ::synnax::status::VARIANT_ERROR, .message = "bad"};
    ASSERT_EQ(with_warning(error, {"Failed to reach the Core", "why"}).message, "bad");
}

/// @brief it should stop showing a rack warning once it clears.
TEST(RackStatusHealth, RackWarningClearsAtItsTime) {
    const task::RackWarning w{
        .message = "Failed to reach the Core",
        .clears_at = x::telem::Timestamp(x::telem::SECOND),
    };
    ASSERT_FALSE(w.at(x::telem::Timestamp(x::telem::MILLISECOND)).empty());
    ASSERT_TRUE(w.at(x::telem::Timestamp(x::telem::SECOND)).empty());
}

/// @brief it should write only the rack status, through the client of its hold, while
/// the gate of its hold is closed, report the raised update health over its own, and
/// send task statuses again once the gate opens.
TEST(stateTests, WritesOnlyTheRackStatusWhileHeld) {
    const synnax::rack::Rack rack{.key = 1, .name = "test_rack"};
    const auto owner = synnax::rack::resource_id(rack.key);
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto task_transport = std::make_shared<LostTaskWriteSetClient>(owner, 0);
    client
        ->statuses = synnax::status::Client(nullptr, task_transport, nullptr, nullptr);
    auto hold_client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto beats = std::make_shared<BeatRecorder>(owner);
    hold_client->statuses = synnax::status::Client(nullptr, beats, nullptr, nullptr);
    const Hold hold{.client = hold_client};
    hold.gate->close();
    hold.update->raise(
        Health{
            .variant = ::synnax::status::VARIANT_ERROR,
            .message = "Driver needs an update",
            .description = "Update the Driver.",
        }
    );
    const auto notice = std::make_shared<Alert>();
    notice->raise(Health{.description = "Tasks drop frames."});
    Task hb(
        rack,
        synnax::task::Task{.name = "state", .type = TASK_TYPE, .internal = true},
        create_context(client, rack.key),
        {},
        {},
        {notice},
        hold
    );
    x::defer::defer stop([&hb]() { hb.stop(false); });
    // Beat 3 starts once beat 2 is done.
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        beats->beats.load(),
        3,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    const auto held = beats->last_beat();
    EXPECT_EQ(held.variant, ::synnax::status::VARIANT_ERROR);
    EXPECT_EQ(held.message, "Driver needs an update");
    EXPECT_EQ(held.description, "Update the Driver. Tasks drop frames.");
    EXPECT_EQ(task_transport->beats.load(), 0);
    // The only task status write is the started status.
    EXPECT_EQ(task_transport->task_writes.load(), 1);
    hold.update->clear();
    hold.gate->open();
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        task_transport->task_writes.load(),
        2,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    notice->clear();
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        beats->last_beat().message,
        "Driver is running",
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
}

/// @brief it should refuse to configure a status task that is not on a rack, and say
/// so in an error status.
TEST(stateTests, ConfigureRefusesTaskWithoutRack) {
    const auto ctx = std::make_shared<driver::task::MockContext>(nullptr);
    const auto task = synnax::task::Task{
        .key = x::uuid::create(),
        .name = "state",
        .type = TASK_TYPE,
        .internal = true,
    };
    EXPECT_EQ(Task::configure(ctx, task), nullptr);
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(statuses[0].message, "Status task is not on a rack");
    EXPECT_EQ(statuses[0].owner, synnax::task::resource_id(task.key));
}
}
