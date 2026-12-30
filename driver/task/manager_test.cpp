// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <functional>
#include <future>
#include <latch>
#include <mutex>
#include <new>
#include <optional>
#include <set>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/can/bus/bus.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/status/status.h"
#include "client/cpp/tcp/server/types.gen.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "core/pkg/transport/grpc/control/control.pb.h"
#include "core/pkg/transport/grpc/framer/framer.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/task/task.h"

namespace driver::task {
class MockEchoTask final : public Task {
    const std::shared_ptr<Context> ctx;
    const synnax::task::Task sy_task;

public:
    /// @param quiet true for a task that writes no status when built, as a real task
    /// that does not start on its own.
    MockEchoTask(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const bool quiet = false
    ):
        ctx(ctx), sy_task(task) {
        if (quiet) return;
        synnax::task::Status status{
            .variant = synnax::status::VARIANT_SUCCESS,
            .message = "configured",
            .details = {.config_hash = task.config_hash},
            .owner = synnax::task::resource_id(task.key),
        };
        ctx->set_status(status);
    }

    [[nodiscard]] std::string name() const override { return "echo"; }

    void exec(synnax::task::Command &cmd, x::breaker::Breaker &) override {
        synnax::task::Status status{
            .variant = synnax::status::VARIANT_SUCCESS,
            .details =
                {.running = true,
                 .cmd = cmd.key,
                 .config_hash = sy_task.config_hash,
                 .data = cmd.args},
            .owner = synnax::task::resource_id(sy_task.key),
        };
        ctx->set_status(status);
    }

    /// @brief reports the stop unless will_reconfigure, as a real task does.
    void stop(const bool will_reconfigure) override {
        if (will_reconfigure) return;
        synnax::task::Status status{
            .variant = synnax::status::VARIANT_SUCCESS,
            .message = "stopped",
            .details = {.running = false, .config_hash = sy_task.config_hash},
            .owner = synnax::task::resource_id(sy_task.key),
        };
        ctx->set_status(status);
    }
};

class EchoTaskFactory final : public Factory {
public:
    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        return {std::make_unique<MockEchoTask>(ctx, task), true};
    }
};

/// @brief builds echo tasks that write no status when built, as a real task does.
class QuietEchoTaskFactory final : public Factory {
public:
    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        return {std::make_unique<MockEchoTask>(ctx, task, true), true};
    }
};

class BlockingTask final : public Task {
public:
    BlockingTask(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        std::atomic<bool> &started,
        std::atomic<bool> &done,
        std::condition_variable &cv,
        std::mutex &mu
    ) {
        started = true;
        cv.notify_all();
        std::unique_lock lock(mu);
        cv.wait(lock, [&] { return done.load(); });
        synnax::task::Status status{
            .variant = synnax::status::VARIANT_SUCCESS,
            .message = "configured",
            .owner = synnax::task::resource_id(task.key),
        };
        ctx->set_status(status);
    }

    [[nodiscard]] std::string name() const override { return "blocking"; }
    void exec(synnax::task::Command &, x::breaker::Breaker &) override {}
    void stop(bool) override {}
};

/// @brief a factory whose first configure blocks until released. It counts the
/// instances that live at once.
class StuckTaskFactory final : public Factory {
    class Instance final : public Task {
        StuckTaskFactory &factory;
        const std::shared_ptr<Context> ctx;
        const synnax::task::Key key;

    public:
        Instance(
            StuckTaskFactory &factory,
            std::shared_ptr<Context> ctx,
            const synnax::task::Key &key
        ):
            factory(factory), ctx(std::move(ctx)), key(key) {
            const int live = ++factory.live;
            int max = factory.max_live;
            while (live > max && !factory.max_live.compare_exchange_weak(max, live)) {}
        }

        ~Instance() override { --this->factory.live; }

        [[nodiscard]] std::string name() const override { return "stuck"; }

        void exec(synnax::task::Command &cmd, x::breaker::Breaker &) override {
            synnax::task::Status status{
                .variant = synnax::status::VARIANT_SUCCESS,
                .message = "started",
                .details = {.running = true, .cmd = cmd.key},
                .owner = synnax::task::resource_id(this->key),
            };
            this->ctx->set_status(status);
        }

        void stop(bool) override {}
    };

public:
    std::atomic<bool> stuck{false};
    std::atomic<bool> released{false};
    std::atomic<int> configures{0};
    std::atomic<int> live{0};
    std::atomic<int> max_live{0};
    std::mutex mu;
    /// @brief the keys of the configured tasks, in configure order.
    std::vector<synnax::task::Key> keys;

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        {
            std::lock_guard lock(this->mu);
            this->keys.push_back(task.key);
        }
        if (++this->configures == 1) {
            this->stuck = true;
            while (!this->released)
                std::this_thread::sleep_for((10 * x::telem::MILLISECOND).chrono());
        }
        return {std::make_unique<Instance>(*this, ctx, task.key), true};
    }
};

class BlockingTaskFactory final : public Factory {
public:
    std::atomic<bool> started{false};
    std::atomic<bool> done{false};
    std::condition_variable cv;
    std::mutex mu;

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) override {
        if (task.type == ALT_SYNTHETIC_TASK_TYPE)
            return {
                std::make_unique<BlockingTask>(ctx, task, started, done, cv, mu),
                true
            };
        if (task.type == SYNTHETIC_TASK_TYPE)
            return {std::make_unique<MockEchoTask>(ctx, task), true};
        return {nullptr, false};
    }

    void release() {
        done = true;
        cv.notify_all();
    }
};

struct TrackingTaskState {
    std::atomic<int> exec_count{0};
    std::vector<std::string> cmd_order;
    std::mutex cmd_order_mu;
    std::atomic<bool> stopped{false};
    std::atomic<bool> stop_will_reconfigure{false};
    /// @brief the number of installed calls.
    std::atomic<int> installed_count{0};
    /// @brief whether the last installed call said that a live instance was replaced.
    std::atomic<bool> replaced{false};
    /// @brief the number of commands that the instance ran before its last installed
    /// call.
    std::atomic<int> execs_at_installed{0};
    /// @brief the number of instances that were not stopped at the last installed call.
    std::atomic<size_t> live_at_installed{0};
    /// @brief the number of instances that were not stopped when this one started.
    std::atomic<size_t> live_at_start{0};
    /// @brief the context of the instance.
    std::weak_ptr<Context> ctx;
};

class TrackingTask final : public Task {
public:
    synnax::task::Task sy_task;
    std::shared_ptr<TrackingTaskState> state;

    TrackingTask(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        std::shared_ptr<TrackingTaskState> state
    ):
        sy_task(task), state(std::move(state)) {
        this->state->ctx = ctx;
        synnax::task::Status status{
            .variant = synnax::status::VARIANT_SUCCESS,
            .message = "configured",
            .owner = synnax::task::resource_id(task.key),
        };
        ctx->set_status(status);
    }

    [[nodiscard]] std::string name() const override { return "tracking"; }

    void exec(synnax::task::Command &cmd, x::breaker::Breaker &) override {
        state->exec_count++;
        std::lock_guard lock(state->cmd_order_mu);
        state->cmd_order.push_back(cmd.key);
    }

    void stop(bool will_reconfigure) override {
        state->stopped = true;
        state->stop_will_reconfigure = will_reconfigure;
    }

    [[nodiscard]] std::vector<std::string> get_cmd_order() const {
        std::lock_guard lock(state->cmd_order_mu);
        return state->cmd_order;
    }
};

class TrackingTaskFactory final : public Factory {
public:
    std::vector<std::shared_ptr<TrackingTaskState>> task_states;
    std::mutex mu;

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) override {
        if (task.type == SYNTHETIC_TASK_TYPE) {
            auto state = std::make_shared<TrackingTaskState>();
            {
                std::lock_guard lock(mu);
                task_states.push_back(state);
            }
            // The task writes its "configured" status on construction, so its state
            // must be visible to a test that waits on that status.
            return {std::make_unique<TrackingTask>(ctx, task, state), true};
        }
        return {nullptr, false};
    }
};

/// @brief raises the rate in the stored config of task, which moves its config hash.
void bump_rate(const std::shared_ptr<Context> &ctx, const synnax::task::Task &task) {
    EXPECT_NIL(ctx->client->tasks.dispatch(
        task.key,
        {synnax::task::set(
            {.path = {"config", "rate"}, .value = task.config.at("rate").get<int>() + 1}
        )}
    ));
}

/// @brief builds tracking tasks, then runs race during each of the first races
/// configures, as a save of the task or of a record that its hash covers would. A gated
/// factory holds its first configure until released.
class RacingTaskFactory final : public Factory {
public:
    using Race = std::function<
        void(const std::shared_ptr<Context> &, const synnax::task::Task &)>;

    std::vector<std::shared_ptr<TrackingTaskState>> task_states;
    /// @brief hashes holds the config hash of the revision each task was built from.
    std::vector<std::string> hashes;
    std::mutex mu;
    std::atomic<bool> stuck{false};
    std::atomic<bool> released;

    RacingTaskFactory(Race race, const int races, const bool gated = false):
        released(!gated), race(std::move(race)), races(races) {}

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        if (!this->released) {
            this->stuck = true;
            while (!this->released)
                std::this_thread::sleep_for((10 * x::telem::MILLISECOND).chrono());
        }
        std::lock_guard lock(this->mu);
        auto state = std::make_shared<TrackingTaskState>();
        auto built = std::make_unique<TrackingTask>(ctx, task, state);
        this->task_states.push_back(state);
        this->hashes.push_back(task.config_hash);
        if (this->races > 0) {
            this->races--;
            this->race(ctx, task);
        }
        return {std::move(built), true};
    }

private:
    Race race;
    int races;
};

/// @brief a task whose start blocks until released or cancelled, then answers.
class SlowStartTask final : public Task {
    const std::shared_ptr<Context> ctx;
    const synnax::task::Task sy_task;
    std::atomic<bool> &release;
    std::atomic<int> &starts;
    const x::telem::TimeSpan step_limit;
    const bool silent;

public:
    SlowStartTask(
        std::shared_ptr<Context> ctx,
        synnax::task::Task task,
        std::atomic<bool> &release,
        std::atomic<int> &starts,
        const x::telem::TimeSpan step_limit,
        const bool silent
    ):
        ctx(std::move(ctx)),
        sy_task(std::move(task)),
        release(release),
        starts(starts),
        step_limit(step_limit),
        silent(silent) {}

    [[nodiscard]] std::string name() const override { return "slow start"; }

    void exec(synnax::task::Command &cmd, x::breaker::Breaker &cancel) override {
        synnax::task::Status status{
            .variant = synnax::status::VARIANT_LOADING,
            .message = "Starting bus",
            .details = {.cmd = cmd.key, .config_hash = sy_task.config_hash},
            .owner = synnax::task::resource_id(sy_task.key),
        };
        if (cmd.type == synnax::task::STOP_CMD_TYPE) {
            status.variant = synnax::status::VARIANT_SUCCESS;
            status.message = "stopped";
            this->ctx->set_status(status);
            return;
        }
        ++this->starts;
        if (this->step_limit != x::telem::TimeSpan(0))
            this->ctx->step(status, this->step_limit);
        while (!this->release && cancel.running())
            cancel.wait_for(10 * x::telem::MILLISECOND);
        if (this->silent) return;
        if (!cancel.running()) {
            status.variant = synnax::status::VARIANT_ERROR;
            status.message = "start cancelled";
        } else {
            status.variant = synnax::status::VARIANT_SUCCESS;
            status.message = "started";
            status.details.running = true;
        }
        this->ctx->set_status(status);
    }

    void stop(bool) override {}
};

class SlowStartTaskFactory final : public Factory {
public:
    std::atomic<bool> release{false};
    /// @brief the number of starts the tasks of this factory ran.
    std::atomic<int> starts{0};
    std::atomic<int> configures{0};
    /// @brief the limit of the task's own step. Zero sends no step of its own.
    x::telem::TimeSpan step_limit = x::telem::TimeSpan(0);
    /// @brief true when a start sends no final status.
    bool silent = false;
    /// @brief true when a boot configure starts the task, as an auto-start does.
    bool auto_start = false;
    /// @brief the context of the last configured task.
    std::shared_ptr<Context> ctx;

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        ++configures;
        this->ctx = ctx;
        auto slow = std::make_unique<SlowStartTask>(
            ctx,
            task,
            release,
            starts,
            step_limit,
            silent
        );
        if (this->auto_start && cmd_key == NO_COMMAND) {
            synnax::task::Command start{.task = task.key, .type = "start"};
            slow->exec(start, cancel);
        }
        return {std::move(slow), true};
    }

    void release_all() { release = true; }
};

/// @brief a factory whose configure blocks until cancelled. It then returns with no
/// status, as a configure that its cancel ended does, or fails with its own error.
class CancelledConfigureFactory final : public Factory {
public:
    /// @brief the description of the configure's own error, or empty for none.
    std::string error;
    /// @brief true once a configure started to wait for its cancel.
    std::atomic<bool> waiting{false};

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        this->waiting = true;
        while (cancel.running())
            cancel.wait_for(10 * x::telem::MILLISECOND);
        if (this->error.empty()) return {nullptr, true};
        synnax::task::Status status{
            .variant = synnax::status::VARIANT_ERROR,
            .message = "Failed to configure task",
            .details = {.cmd = cmd_key},
            .owner = synnax::task::resource_id(task.key),
        };
        status.description = this->error;
        ctx->set_status(status);
        return {nullptr, true};
    }
};

/// @brief a factory whose configure throws, as a failed allocation does.
class ThrowingConfigureFactory final : public Factory {
public:
    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        throw std::bad_alloc();
    }
};

/// @brief a task that answers each command twice.
class DoubleAnswerTask final : public Task {
    const std::shared_ptr<Context> ctx;
    const synnax::task::Task sy_task;

public:
    DoubleAnswerTask(std::shared_ptr<Context> ctx, synnax::task::Task task):
        ctx(std::move(ctx)), sy_task(std::move(task)) {}

    [[nodiscard]] std::string name() const override { return "double answer"; }

    void exec(synnax::task::Command &cmd, x::breaker::Breaker &) override {
        synnax::task::Status status{
            .variant = synnax::status::VARIANT_SUCCESS,
            .message = "started",
            .details = {.running = true, .cmd = cmd.key},
            .owner = synnax::task::resource_id(sy_task.key),
        };
        this->ctx->set_status(status);
        status.variant = synnax::status::VARIANT_ERROR;
        status.message = "failed after start";
        status.details.running = false;
        this->ctx->set_status(status);
    }

    void stop(bool) override {}
};

class DoubleAnswerTaskFactory final : public Factory {
public:
    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        return {std::make_unique<DoubleAnswerTask>(ctx, task), true};
    }
};

/// @brief returns name with a suffix unique to this process. A task manager keeps the
/// operation of each command it sees by key alone, so spec processes that share a Core
/// must never send the same key.
std::string unique_key(const std::string &name) {
    static const std::string suffix = x::uuid::create().to_string();
    return name + "-" + suffix;
}

void send_cmd(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::task::Command &cmd
) {
    auto cmd_ch = ASSERT_NIL_P(client->channels.retrieve(synnax::task::CMD_CHANNEL));
    auto writer = ASSERT_NIL_P(client->telem.open_writer(
        {.channels = {cmd_ch.key}, .start = x::telem::Timestamp::now()}
    ));
    ASSERT_NIL(
        writer.write(x::telem::Frame(cmd_ch.key, x::telem::Series(cmd.to_json())))
    );
    ASSERT_NIL(writer.close());
}

void send_start(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::task::Task &task,
    const std::string &cmd_key = unique_key("start-cmd"),
    const std::string &config_hash = ""
) {
    send_cmd(
        client,
        {.task = task.key,
         .type = synnax::task::START_CMD_TYPE,
         .key = cmd_key,
         .config_hash = config_hash}
    );
}

void send_stop(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::task::Task &task,
    const std::string &cmd_key = unique_key("stop-cmd")
) {
    send_cmd(
        client,
        {.task = task.key, .type = synnax::task::STOP_CMD_TYPE, .key = cmd_key}
    );
}

/// @brief sends a start of task that the Driver runs only at the config hash of task.
void send_pinned_start(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::task::Task &task,
    const std::string &cmd_key
) {
    send_cmd(
        client,
        {.task = task.key,
         .type = synnax::task::START_CMD_TYPE,
         .key = cmd_key,
         .config_hash = task.config_hash,
         .pinned = true}
    );
}

/// @brief creates a task on rack with a unique name that starts with name, and writes
/// it to task. Call it in ASSERT_NO_FATAL_FAILURE so a failed create stops the test.
void create_task(
    synnax::task::Task &task,
    const synnax::rack::Rack &rack,
    const std::string &name = "t",
    const std::string &type = SYNTHETIC_TASK_TYPE,
    x::json::json::object_t config = {}
) {
    task = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name(name),
        .type = type,
        .config = std::move(config),
    };
    ASSERT_NIL(rack.tasks.create(task));
}

/// @brief applies the actions to the stored task, then reads task back from the Core.
void edit_task(
    const std::shared_ptr<synnax::Synnax> &client,
    synnax::task::Task &task,
    const std::vector<synnax::task::Action> &actions
) {
    ASSERT_NIL(client->tasks.dispatch(task.key, actions));
    task = ASSERT_NIL_P(client->tasks.retrieve(task.key));
}

/// @brief reads frames from streamer until found returns true for one, for at most
/// timeout. read has no deadline, so at the timeout this closes the sending side of
/// streamer, which ends a read that waits for a frame that never comes. streamer
/// then reads nothing more.
/// @returns true if found returned true before the timeout.
bool read_until(
    synnax::framer::Streamer &streamer,
    const std::function<bool(const x::telem::Frame &)> &found,
    const std::chrono::milliseconds timeout
) {
    auto read = std::async(std::launch::async, [&] {
        while (true) {
            auto [frame, err] = streamer.read();
            if (err) return false;
            if (found(frame)) return true;
        }
    });
    if (read.wait_for(timeout) == std::future_status::ready) return read.get();
    streamer.close_send();
    read.wait();
    return false;
}

synnax::task::Status wait_for_task_status(
    synnax::framer::Streamer &streamer,
    const synnax::task::Task &task,
    const std::function<bool(const synnax::task::Status &)> &pred,
    const char *file,
    const int line,
    x::telem::TimeSpan timeout = 5 * x::telem::SECOND
) {
    synnax::task::Status result;
    const auto found = read_until(
        streamer,
        [&](const x::telem::Frame &frame) {
            for (const auto &j: frame.series->at(0).json_values()) {
                auto parser = x::json::Parser(j);
                auto s = synnax::task::Status::parse(parser);
                if (s.owner == synnax::task::resource_id(task.key) && pred(s)) {
                    result = s;
                    return true;
                }
            }
            return false;
        },
        std::chrono::duration_cast<std::chrono::milliseconds>(timeout.chrono())
    );
    if (!found)
        ADD_FAILURE_AT(file, line)
            << "Timed out waiting for a status of task " << task.key;
    return result;
}

#define WAIT_FOR_TASK_STATUS(streamer, task, predicate, ...)                           \
    wait_for_task_status(                                                              \
        streamer,                                                                      \
        task,                                                                          \
        predicate,                                                                     \
        __FILE__,                                                                      \
        __LINE__ __VA_OPT__(, ) __VA_ARGS__                                            \
    )

#define EVENTUALLY(condition, failure_message, ...)                                    \
    GTEST_ASSERT_(                                                                     \
        ::x::testutil::eventually(                                                     \
            condition,                                                                 \
            failure_message __VA_OPT__(, ) __VA_ARGS__                                 \
        ),                                                                             \
        GTEST_NONFATAL_FAILURE_                                                        \
    )

class TaskManagerTest : public testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client;
    std::unique_ptr<Manager> manager;
    synnax::rack::Rack rack;
    std::thread thread;
    synnax::framer::Streamer streamer;
    bool setup_succeeded = false;
    std::unique_ptr<CorePipe> pipe;
    std::mutex runs_mu;
    std::condition_variable runs_cv;
    int runs = 0;

    /// @brief creates a manager that reaches the Core through pipe.
    void
    create_piped_manager(std::unique_ptr<Factory> factory, ManagerConfig cfg = {}) {
        pipe = std::make_unique<CorePipe>(test_client_config().port);
        auto conn = test_client_config();
        conn.host = "127.0.0.1";
        conn.port = pipe->port;
        const auto piped = std::make_shared<synnax::Synnax>(conn);
        const auto piped_rack = ASSERT_NIL_P(piped->racks.retrieve(rack.key));
        manager = std::make_unique<Manager>(
            piped_rack,
            piped,
            std::move(factory),
            std::pair{
                ::driver::outbox::testutil::open(piped->statuses),
                x::errors::NIL
            },
            cfg
        );
    }

    /// @brief starts a manager that reaches the Core through pipe, and runs it again
    /// after each error, as the rack does. A paused pipe fails each run until resume.
    void start_piped_manager(
        std::unique_ptr<Factory> factory,
        ManagerConfig cfg = {},
        const bool paused = false
    ) {
        create_piped_manager(std::move(factory), cfg);
        if (paused) pipe->pause();
        start_runs();
    }

    /// @brief runs the manager on a thread, and runs it again after each error, as the
    /// rack does.
    void start_runs() {
        thread = std::thread([this] {
            const auto started = [this] {
                {
                    std::lock_guard lock{this->runs_mu};
                    this->runs++;
                }
                this->runs_cv.notify_all();
            };
            while (this->manager->run(started))
                std::this_thread::sleep_for((100 * x::telem::MILLISECOND).chrono());
        });
    }

    /// @returns true once n runs of the manager have started.
    bool wait_for_run(const int n) {
        std::unique_lock lock{this->runs_mu};
        return this->runs_cv.wait_for(lock, (10 * x::telem::SECOND).chrono(), [&] {
            return this->runs >= n;
        });
    }

    void SetUp() override {
        client = std::make_shared<synnax::Synnax>(new_test_client());
        rack = ASSERT_NIL_P(client->racks.create("test_rack"));
        auto ch = ASSERT_NIL_P(
            client->channels.retrieve(synnax::status::STATUS_SET_CHANNEL_NAME)
        );
        streamer = ASSERT_NIL_P(client->telem.open_streamer({.channels = {ch.key}}));
        setup_succeeded = true;
    }

    /// @brief creates a synthetic task at rate 50, starts it, and waits for the first
    /// run of its one deployed instance.
    void deploy_tracked_task(
        TrackingTaskFactory &f,
        synnax::task::Task &task,
        std::shared_ptr<TrackingTaskState> &state
    ) {
        task = synnax::task::Task{
            .rack = rack.key,
            .name = make_unique_channel_name("t"),
            .type = SYNTHETIC_TASK_TYPE,
            .config = x::json::json{{"rate", 50}},
        };
        ASSERT_NIL(rack.tasks.create(task));
        send_start(client, task, unique_key("s1"));
        EVENTUALLY(
            [&] {
                std::lock_guard lock(f.mu);
                return f.task_states.size() == 1;
            },
            [] { return "task not deployed"; }
        );
        state = f.task_states[0];
        ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);
    }

    /// @brief starts a manager and waits for its run to start. With via set, the
    /// manager reaches the Core through via instead of client.
    void start_manager(
        std::unique_ptr<Factory> factory,
        ManagerConfig cfg = {},
        const std::shared_ptr<synnax::Synnax> &via = nullptr
    ) {
        auto c = client;
        auto r = rack;
        if (via != nullptr) {
            c = via;
            r = ASSERT_NIL_P(via->racks.retrieve(rack.key));
        }
        manager = std::make_unique<Manager>(
            r,
            c,
            std::move(factory),
            std::pair{::driver::outbox::testutil::open(c->statuses), x::errors::NIL},
            cfg
        );
        std::promise<void> started;
        thread = std::thread([&] {
            ASSERT_NIL(manager->run([&] { started.set_value(); }));
        });
        ASSERT_EQ(
            started.get_future().wait_for((5 * x::telem::SECOND).chrono()),
            std::future_status::ready
        );
    }

    /// @brief starts a manager as start_manager does, with a factory of type F made
    /// from args, and returns the factory.
    template<typename F, typename... Args>
    F *start_manager_with(Args &&...args) {
        auto factory = std::make_unique<F>(std::forward<Args>(args)...);
        auto *f = factory.get();
        start_manager(std::move(factory));
        return f;
    }

    /// @brief starts a manager as start_piped_manager does, with a factory of type F
    /// made from args, and returns the factory.
    template<typename F, typename... Args>
    F *start_piped_manager_with(Args &&...args) {
        auto factory = std::make_unique<F>(std::forward<Args>(args)...);
        auto *f = factory.get();
        start_piped_manager(std::move(factory));
        return f;
    }

    /// @brief asserts that no status for task is reported by a driver on this rack.
    /// The Core writes placeholder statuses on create with no rack stamped, so the
    /// rack key is what separates them from driver reports. Pass any_rack = true for
    /// a task never created, where every status is a defect. Watches for wait, and
    /// counts only statuses stamped at or after since.
    void expect_no_driver_status(
        const synnax::task::Task &task,
        const bool any_rack = false,
        const x::telem::Timestamp since = x::telem::Timestamp(0),
        const x::telem::TimeSpan wait = 300 * x::telem::MILLISECOND
    ) {
        std::atomic<bool> received = false;
        std::thread reader([&] {
            while (true) {
                auto [frame, err] = streamer.read();
                if (err) return;
                for (const auto &j: frame.series->at(0).json_values()) {
                    auto parser = x::json::Parser(j);
                    auto s = synnax::task::Status::parse(parser);
                    if (s.owner == synnax::task::resource_id(task.key) &&
                        (any_rack || s.details.rack == rack.key) && s.time >= since)
                        received = true;
                }
            }
        });
        std::this_thread::sleep_for(wait.chrono());
        streamer.close_send();
        reader.join();
        ASSERT_FALSE(received);
    }

    /// @brief reads the statuses that a Driver on this rack stamped at or after since,
    /// keyed by owner, until done returns true for them. Fails the spec after 5
    /// seconds.
    std::unordered_map<synnax::resource::ID, synnax::task::Status> read_statuses_since(
        const x::telem::Timestamp since,
        const std::function<bool(
            const std::unordered_map<synnax::resource::ID, synnax::task::Status> &
        )> &done
    ) {
        std::unordered_map<synnax::resource::ID, synnax::task::Status> statuses;
        const auto read_all = read_until(
            streamer,
            [&](const x::telem::Frame &frame) {
                for (const auto &j: frame.series->at(0).json_values()) {
                    auto parser = x::json::Parser(j);
                    auto s = synnax::task::Status::parse(parser);
                    if (s.details.rack == rack.key && s.time >= since)
                        statuses[s.owner.value()] = s;
                }
                return done(statuses);
            },
            std::chrono::seconds(5)
        );
        if (!read_all) ADD_FAILURE() << "Timed out waiting for task statuses";
        return statuses;
    }

    /// @brief returns the statuses of task up to the answer of a command sent now. The
    /// Manager runs the command after every earlier op of the task.
    std::vector<synnax::task::Status>
    statuses_until_command(const synnax::task::Task &task) {
        send_cmd(
            client,
            {.task = task.key, .type = "test", .key = unique_key("marker")}
        );
        std::vector<synnax::task::Status> got;
        WAIT_FOR_TASK_STATUS(streamer, task, [&](const synnax::task::Status &s) {
            got.push_back(s);
            return s.details.cmd == unique_key("marker");
        });
        return got;
    }

    void TearDown() override {
        if (manager) {
            manager->stop();
            if (thread.joinable()) thread.join();
            // Only close stops the workers that a failed run left running, as in
            // Rack::run.
            manager->close();
        }
        if (setup_succeeded) { ASSERT_NIL(streamer.close()); }
    }
};

/// @brief it should deploy a task on its first start and report the deployed hash.
TEST_F(TaskManagerTest, DeployOnStart) {
    start_manager(std::make_unique<EchoTaskFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.running;
    });
    ASSERT_EQ(s.owner, synnax::task::resource_id(task.key));
    ASSERT_FALSE(task.config_hash.empty());
    ASSERT_EQ(s.details.config_hash, task.config_hash);
    ASSERT_EQ(s.details.rack, rack.key);
}

/// @brief it should answer a start with a loading status before the task starts, so
/// the sender waits for the result.
TEST_F(TaskManagerTest, StartAnswersWithALoadingStatusFirst) {
    start_manager(std::make_unique<EchoTaskFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("start-cmd");
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_LOADING);
    EXPECT_EQ(s.message, "Starting task");
    EXPECT_EQ(s.name, task.name);
    EXPECT_FALSE(s.details.running);
    EXPECT_EQ(s.details.config_hash, task.config_hash);
}

/// @brief it should answer a start of a live task with a loading status too.
TEST_F(TaskManagerTest, StartOfALiveTaskAnswersWithALoadingStatus) {
    auto *f = start_manager_with<TrackingTaskFactory>();
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("s1"));
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() == 1;
        },
        [] { return "task not deployed"; }
    );
    ASSERT_EVENTUALLY_EQ(f->task_states[0]->exec_count.load(), 1);
    send_start(client, task, unique_key("s2"));
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s2");
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_LOADING);
    EXPECT_EQ(s.message, "Starting task");
}

/// @brief it should fail a start that a previous Driver run left loading, so the
/// Console does not keep Start and Stop disabled.
TEST_F(TaskManagerTest, BootFailsAStartLeftLoading) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    synnax::task::Status loading;
    loading.key = "boot-loading-" + task.key.to_string();
    loading.owner = synnax::task::resource_id(task.key);
    loading.name = task.name;
    loading.variant = synnax::status::VARIANT_LOADING;
    loading.message = "Starting task";
    loading.time = x::telem::Timestamp::now();
    loading.details.cmd = unique_key("start-cmd");
    loading.details.rack = rack.key;
    loading.details.config_hash = task.config_hash;
    ASSERT_NIL(client->statuses.set(loading));
    start_manager(std::make_unique<QuietEchoTaskFactory>());
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Failed to start task";
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(
        s.description,
        "The Driver restarted while the task was starting. Start the task again."
    );
    EXPECT_FALSE(s.details.running);
    EXPECT_EQ(s.details.cmd, unique_key("start-cmd"));
    EXPECT_EQ(s.details.config_hash, task.config_hash);
}

/// @brief it should fail a start that a previous Driver run left loading with no
/// config hash when the boot deploy builds no instance.
TEST_F(TaskManagerTest, BootFailsAStartLeftLoadingWithNoInstance) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack, "t", ALT_SYNTHETIC_TASK_TYPE));
    synnax::task::Status loading;
    loading.key = "boot-loading-unhandled-" + task.key.to_string();
    loading.owner = synnax::task::resource_id(task.key);
    loading.name = task.name;
    loading.variant = synnax::status::VARIANT_LOADING;
    loading.message = "Starting task";
    loading.time = x::telem::Timestamp::now();
    loading.details.rack = rack.key;
    loading.details.config_hash = task.config_hash;
    ASSERT_NIL(client->statuses.set(loading));
    start_manager(std::make_unique<QuietEchoTaskFactory>());
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Failed to start task";
    });
    EXPECT_FALSE(s.details.running);
    EXPECT_TRUE(s.details.config_hash.empty());
}

/// @brief stores a status of task as an earlier Driver run left it, with "stored" as
/// its description.
void store_status(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::task::Task &task,
    const std::string &variant,
    const std::string &message,
    const bool running
) {
    synnax::task::Status status;
    status.key = "stored-" + task.key.to_string();
    status.owner = synnax::task::resource_id(task.key);
    status.name = task.name;
    status.variant = variant;
    status.message = message;
    status.description = "stored";
    status.time = x::telem::Timestamp::now();
    status.details.running = running;
    status.details.rack = task.rack;
    status.details.config_hash = task.config_hash;
    ASSERT_NIL(client->statuses.set(status));
}

/// @brief it should take a stop step that a previous Driver run left stored as a stop
/// that ended, not as a failed start.
TEST_F(TaskManagerTest, BootEndsAStopLeftLoading) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_LOADING, "Stopping task", false);
    start_manager(std::make_unique<QuietEchoTaskFactory>());
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) { return s.message == "Stopped task"; }
    );
    EXPECT_EQ(s.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(s.message, "Stopped task");
    EXPECT_EQ(s.description, "The Driver restarted while the task was stopping.");
    EXPECT_FALSE(s.details.running);
}

/// @brief it should stop a task that a previous Driver run left running, so the
/// Console does not show it as running with no data.
TEST_F(TaskManagerTest, BootStopsATaskLeftRunning) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_SUCCESS, "Started task", true);
    start_manager(std::make_unique<QuietEchoTaskFactory>());
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) { return s.message == "Task stopped"; }
    );
    EXPECT_EQ(s.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        s.description,
        "The Driver restarted while the task was running. Start the task again."
    );
    EXPECT_FALSE(s.details.running);
}

/// @brief it should stop a running task that the Core marked as stopped responding
/// while the Driver was down, so the status of the outage does not stay.
TEST_F(TaskManagerTest, BootStopsATaskTheCoreMarkedAsStoppedResponding) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(
        client,
        task,
        synnax::status::VARIANT_WARNING,
        "Task stopped responding",
        false
    );
    start_manager(std::make_unique<QuietEchoTaskFactory>());
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) { return s.message == "Task stopped"; }
    );
    EXPECT_EQ(s.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(
        s.description,
        "The Driver restarted while the task was running. Start the task again."
    );
    EXPECT_FALSE(s.details.running);
}

/// @brief a factory whose tasks start at boot, as an auto-start task does.
class AutoStartTaskFactory final : public Factory {
public:
    /// @brief true to block the first configure until released.
    std::atomic<bool> held{false};
    std::atomic<bool> released{false};
    std::atomic<int> configures{0};
    std::atomic<bool> stuck{false};
    /// @brief the task whose configure blocks. Read it once stuck is true.
    synnax::task::Key stuck_key;

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        if (this->held && ++this->configures == 1) {
            this->stuck_key = task.key;
            this->stuck = true;
            while (!this->released)
                std::this_thread::sleep_for((10 * x::telem::MILLISECOND).chrono());
        }
        auto echo = std::make_unique<MockEchoTask>(ctx, task);
        if (cmd_key == NO_COMMAND) {
            synnax::task::Status status;
            status.owner = synnax::task::resource_id(task.key);
            status.name = task.name;
            status.variant = synnax::status::VARIANT_SUCCESS;
            status.message = "Started task";
            status.details.running = true;
            status.details.config_hash = task.config_hash;
            ctx->set_status(status);
        }
        return {std::move(echo), true};
    }
};

/// @brief it should leave an auto-start task on its own "Started task", and never show
/// it as stopped.
TEST_F(TaskManagerTest, BootLeavesAnAutoStartTaskOnItsOwnStatus) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_SUCCESS, "Started task", true);
    start_manager(std::make_unique<AutoStartTaskFactory>());
    // Read before the command, whose answer can replace a status that still waits.
    std::vector<synnax::task::Status> got;
    WAIT_FOR_TASK_STATUS(streamer, task, [&](const synnax::task::Status &s) {
        got.push_back(s);
        return s.message == "Started task" && s.description != "stored";
    });
    const auto after = statuses_until_command(task);
    got.insert(got.end(), after.begin(), after.end());
    for (const auto &s: got)
        EXPECT_NE(s.message, "Task stopped");
}

/// @brief it should leave a stored stopped status alone.
TEST_F(TaskManagerTest, BootLeavesAStoppedStatusAlone) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_SUCCESS, "Task stopped", false);
    start_manager(std::make_unique<QuietEchoTaskFactory>());
    for (const auto &s: statuses_until_command(task))
        EXPECT_NE(s.variant, synnax::status::VARIANT_WARNING);
}

/// @brief it should leave a stored failed status alone.
TEST_F(TaskManagerTest, BootLeavesAFailedStatusAlone) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(
        client,
        task,
        synnax::status::VARIANT_ERROR,
        "Failed to start task",
        false
    );
    start_manager(std::make_unique<QuietEchoTaskFactory>());
    for (const auto &s: statuses_until_command(task)) {
        EXPECT_NE(s.variant, synnax::status::VARIANT_WARNING);
        if (s.description != "stored") { EXPECT_NE(s.message, "Failed to start task"); }
    }
}

/// @brief it should leave a running status that another rack wrote alone, since a task
/// moved here runs on its old Driver until a start arrives.
TEST_F(TaskManagerTest, BootLeavesARunningStatusOfAnotherRackAlone) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    synnax::task::Status moved;
    moved.key = "moved-" + task.key.to_string();
    moved.owner = synnax::task::resource_id(task.key);
    moved.name = task.name;
    moved.variant = synnax::status::VARIANT_SUCCESS;
    moved.message = "Started task";
    moved.time = x::telem::Timestamp::now();
    moved.details.running = true;
    moved.details.rack = rack.key + 1;
    moved.details.config_hash = task.config_hash;
    ASSERT_NIL(client->statuses.set(moved));
    start_manager(std::make_unique<QuietEchoTaskFactory>());
    for (const auto &s: statuses_until_command(task))
        EXPECT_NE(s.message, "Task stopped");
}

/// @brief it should deploy its tasks and answer commands again when it runs again
/// after the connection to the Core drops.
TEST_F(TaskManagerTest, RunsAgainAfterTheCoreConnectionDrops) {
    start_piped_manager(std::make_unique<EchoTaskFactory>());
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("start-1"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("start-1");
    });
    pipe->cut();
    ASSERT_TRUE(wait_for_run(2));
    send_start(client, task, unique_key("start-2"));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-2") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(s.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(s.details.running);
}

/// @brief it should fail a start of a task with no live instance left loading when the
/// Core connection dropped, and say that the connection dropped, not that the Driver
/// restarted.
TEST_F(TaskManagerTest, RunAfterACoreOutageFailsAStartLeftLoading) {
    start_piped_manager(std::make_unique<QuietEchoTaskFactory>());
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    pipe->pause();
    synnax::task::Status loading;
    loading.key = "outage-loading-" + task.key.to_string();
    loading.owner = synnax::task::resource_id(task.key);
    loading.name = task.name;
    loading.variant = synnax::status::VARIANT_LOADING;
    loading.message = "Starting task";
    loading.time = x::telem::Timestamp::now();
    loading.details.cmd = unique_key("start-cmd");
    loading.details.rack = rack.key;
    loading.details.config_hash = task.config_hash;
    ASSERT_NIL(client->statuses.set(loading));
    pipe->cut();
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.message == "Failed to start task";
        }
    );
    EXPECT_EQ(
        s.description,
        "The Driver lost its connection to the Core while the task was starting. Start "
        "the task again."
    );
    EXPECT_EQ(s.details.cmd, unique_key("start-cmd"));
}

/// @brief it should say that the Driver restarted when its first runs fail before they
/// deploy, not that the connection dropped.
TEST_F(TaskManagerTest, BootAfterFailedRunsSaysTheDriverRestarted) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_LOADING, "Starting task", false);
    start_piped_manager(std::make_unique<QuietEchoTaskFactory>(), {}, true);
    std::this_thread::sleep_for((500 * x::telem::MILLISECOND).chrono());
    pipe->resume();
    ASSERT_TRUE(wait_for_run(1));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.message == "Failed to start task";
        }
    );
    EXPECT_EQ(
        s.description,
        "The Driver restarted while the task was starting. Start the task again."
    );
}

/// @brief a factory whose boot waits until every factory of its group boots.
class MeetingFactory final : public Factory {
    std::latch &boots;
    std::string task_name;

public:
    std::atomic<bool> met{false};

    MeetingFactory(std::latch &boots, std::string task_name):
        boots(boots), task_name(std::move(task_name)) {}

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &,
        const synnax::rack::Rack &,
        x::breaker::Breaker &
    ) override {
        this->boots.count_down();
        const auto deadline = std::chrono::steady_clock::now() +
                              std::chrono::seconds(10);
        while (!this->boots.try_wait() && std::chrono::steady_clock::now() < deadline)
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
        this->met = this->boots.try_wait();
        std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>> tasks;
        tasks.emplace_back(synnax::task::Task{.name = this->task_name}, nullptr);
        return tasks;
    }

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &,
        const synnax::task::Task &,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        return {nullptr, false};
    }
};

/// @brief it should configure the initial tasks of every factory at the same time, and
/// return them in the order of the factories.
TEST(MultiFactoryTest, ConfiguresInitialTasksAtTheSameTime) {
    std::latch boots(3);
    std::vector<std::unique_ptr<Factory>> factories;
    std::vector<MeetingFactory *> members;
    for (const auto *name: {"a", "b", "c"}) {
        auto factory = std::make_unique<MeetingFactory>(boots, name);
        members.push_back(factory.get());
        factories.push_back(std::move(factory));
    }
    MultiFactory multi(std::move(factories));
    x::breaker::Breaker cancel;
    const auto tasks = multi.configure_initial_tasks(
        nullptr,
        synnax::rack::Rack(),
        cancel
    );
    for (const auto *member: members)
        EXPECT_TRUE(member->met);
    ASSERT_EQ(tasks.size(), 3);
    EXPECT_EQ(tasks[0].first.name, "a");
    EXPECT_EQ(tasks[1].first.name, "b");
    EXPECT_EQ(tasks[2].first.name, "c");
}

/// @brief cuts the Core connection in the first run, during the boot of the factories,
/// after the stream opens and the task retrieve. A configure waits for the cut.
class CutAtBootFactory final : public Factory {
    std::unique_ptr<CorePipe> &pipe;

public:
    std::atomic<bool> cut{false};

    explicit CutAtBootFactory(std::unique_ptr<CorePipe> &pipe): pipe(pipe) {}

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &,
        const synnax::rack::Rack &,
        x::breaker::Breaker &
    ) override {
        if (!this->cut) {
            this->pipe->pause();
            this->pipe->cut();
            this->cut = true;
        }
        return {};
    }

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        while (!this->cut)
            std::this_thread::sleep_for((10 * x::telem::MILLISECOND).chrono());
        return {std::make_unique<MockEchoTask>(ctx, task, true), true};
    }
};

/// @brief it should say that the Driver restarted when its first run lost the Core
/// during the boot of the factories.
TEST_F(TaskManagerTest, CutDuringTheFactoryBootSaysTheDriverRestarted) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_LOADING, "Starting task", false);
    auto *f = start_piped_manager_with<CutAtBootFactory>(this->pipe);
    EVENTUALLY([&] { return f->cut.load(); }, [] { return "the first run never cut"; });
    std::this_thread::sleep_for((500 * x::telem::MILLISECOND).chrono());
    pipe->resume();
    ASSERT_TRUE(wait_for_run(1));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.message == "Failed to start task";
        }
    );
    EXPECT_EQ(
        s.description,
        "The Driver restarted while the task was starting. Start the task again."
    );
}

/// @brief it should end a run whose task read fails after the stream opened with the
/// error of the read, and say that the Driver restarted when a later run deploys.
TEST_F(TaskManagerTest, BootAfterAFailedTaskReadSaysTheDriverRestarted) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_LOADING, "Starting task", false);
    // Only the task read goes through the pipe, so the stream opens.
    pipe = std::make_unique<CorePipe>(test_client_config().port);
    auto conn = test_client_config();
    conn.host = "127.0.0.1";
    conn.port = pipe->port;
    const auto piped = std::make_shared<synnax::Synnax>(conn);
    auto piped_rack = rack;
    piped_rack.tasks = ASSERT_NIL_P(piped->racks.retrieve(rack.key)).tasks;
    pipe->pause();
    manager = std::make_unique<Manager>(
        piped_rack,
        client,
        std::make_unique<QuietEchoTaskFactory>(),
        std::pair{::driver::outbox::testutil::open(client->statuses), x::errors::NIL}
    );
    bool served = false;
    ASSERT_OCCURRED_AS(manager->run([&] { served = true; }), freighter::UNREACHABLE);
    EXPECT_FALSE(served);
    pipe->resume();
    // The failed read leaves the connection to the Core in a backoff, so a run soon
    // after can fail the same way.
    start_runs();
    ASSERT_TRUE(wait_for_run(1));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.message == "Failed to start task";
        }
    );
    EXPECT_EQ(
        s.description,
        "The Driver restarted while the task was starting. Start the task again."
    );
}

/// @brief it should end the run unserved when the task read fails and the stream close
/// also fails.
TEST_F(TaskManagerTest, EndsARunWhoseStreamAndTaskReadFail) {
    // The task read goes through its own pipe, so it waits while the stream breaks.
    CorePipe tasks_pipe(test_client_config().port);
    auto conn = test_client_config();
    conn.host = "127.0.0.1";
    conn.port = tasks_pipe.port;
    const auto held = std::make_shared<synnax::Synnax>(conn);
    auto piped_rack = rack;
    piped_rack.tasks = ASSERT_NIL_P(held->racks.retrieve(rack.key)).tasks;
    tasks_pipe.stall();
    pipe = std::make_unique<CorePipe>(test_client_config().port);
    conn.port = pipe->port;
    const auto piped = std::make_shared<synnax::Synnax>(conn);
    manager = std::make_unique<Manager>(
        piped_rack,
        piped,
        std::make_unique<QuietEchoTaskFactory>(),
        std::pair{::driver::outbox::testutil::open(piped->statuses), x::errors::NIL}
    );
    bool served = false;
    // A std::async future would wait for the run when the spec ends early, while the
    // read is still held. This future does not wait: TearDown stops and joins the run.
    std::packaged_task<x::errors::Error()> serve([&] {
        return manager->run([&] { served = true; });
    });
    auto run = serve.get_future();
    thread = std::thread(std::move(serve));
    EVENTUALLY(
        [&] { return tasks_pipe.lost() > 0; },
        [] { return "the task read never started"; }
    );
    pipe->cut();
    tasks_pipe.pause();
    ASSERT_OCCURRED_AS(run.get(), freighter::UNREACHABLE);
    EXPECT_FALSE(served);
}

/// @brief sends a start for a task from the boot of the factories, after the task
/// manager read the tasks.
class StartAtBootFactory final : public Factory {
    const std::shared_ptr<synnax::Synnax> client;
    const synnax::task::Task task;

public:
    StartAtBootFactory(std::shared_ptr<synnax::Synnax> client, synnax::task::Task task):
        client(std::move(client)), task(std::move(task)) {}

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &,
        const synnax::rack::Rack &,
        x::breaker::Breaker &
    ) override {
        send_start(this->client, this->task, unique_key("boot-start"));
        return {};
    }

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        return {std::make_unique<MockEchoTask>(ctx, task, true), true};
    }
};

/// @brief it should answer a start sent after it read the tasks and before it served.
TEST_F(TaskManagerTest, AnswersAStartSentWhileItBoots) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    start_manager(std::make_unique<StartAtBootFactory>(client, task));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("boot-start") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(s.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(s.details.running);
}

/// @brief a task that writes no status and records its stop.
class StopFlagTask final : public Task {
    const std::shared_ptr<std::atomic<bool>> stopped;

public:
    explicit StopFlagTask(std::shared_ptr<std::atomic<bool>> stopped):
        stopped(std::move(stopped)) {}

    [[nodiscard]] std::string name() const override { return "stop flag"; }

    void exec(synnax::task::Command &, x::breaker::Breaker &) override {}

    void stop(bool) override { *this->stopped = true; }
};

/// @brief builds stop flag tasks, and runs at_boot from the boot of the factories,
/// after the task manager read the tasks.
class BootHookFactory final : public Factory {
    const std::function<void()> at_boot;

public:
    const std::shared_ptr<std::atomic<bool>>
        stopped = std::make_shared<std::atomic<bool>>(false);

    explicit BootHookFactory(std::function<void()> at_boot):
        at_boot(std::move(at_boot)) {}

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &,
        const synnax::rack::Rack &,
        x::breaker::Breaker &
    ) override {
        this->at_boot();
        return {};
    }

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        return {std::make_unique<StopFlagTask>(this->stopped), true};
    }
};

/// @brief it should remove a task deleted after it read the tasks and before it
/// served.
TEST_F(TaskManagerTest, RemovesATaskDeletedWhileItBoots) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_SUCCESS, "Started task", true);
    auto factory = std::make_unique<BootHookFactory>([&] {
        // The boot deploy writes this status after it checks the stored config, so a
        // delete after it reaches the task manager only through the stream.
        WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
            return s.message == "Task stopped";
        });
        ASSERT_NIL(rack.tasks.del(task.key));
    });
    const auto stopped = factory->stopped;
    start_manager(std::move(factory));
    ASSERT_EVENTUALLY_TRUE(stopped->load());
}

/// @brief it should stop a task with no live instance left running when the Core
/// connection dropped, and say that the connection dropped, not that the Driver
/// restarted.
TEST_F(TaskManagerTest, RunAfterACoreOutageStopsATaskLeftRunning) {
    start_piped_manager(std::make_unique<QuietEchoTaskFactory>());
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    pipe->pause();
    store_status(client, task, synnax::status::VARIANT_SUCCESS, "Started task", true);
    pipe->cut();
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) { return s.message == "Task stopped"; }
    );
    EXPECT_EQ(
        s.description,
        "The Driver lost its connection to the Core while the task was running. Start "
        "the task again."
    );
}

/// @brief it should keep the instance that a worker stuck across runs builds, so the
/// task never has two instances.
TEST_F(TaskManagerTest, StuckWorkerKeepsItsTaskAcrossARun) {
    auto factory = std::make_unique<StuckTaskFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->released = true; });
    start_piped_manager(std::move(factory));
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    ASSERT_EVENTUALLY_TRUE(f->stuck.load());
    pipe->cut();
    ASSERT_TRUE(wait_for_run(2));
    EXPECT_EQ(f->configures.load(), 1);
    f->released = true;
    statuses_until_command(task);
    EXPECT_EQ(f->configures.load(), 1);
    EXPECT_EQ(f->live.load(), 1);
    EXPECT_EQ(f->max_live.load(), 1);
}

/// @brief it should remove a task moved to another rack during an outage once the
/// worker stuck on it returns, and write no status that the worker sends for it.
TEST_F(TaskManagerTest, TaskMovedDuringAnOutageIsRemovedAfterItsStuckWorker) {
    auto factory = std::make_unique<StuckTaskFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->released = true; });
    start_piped_manager(std::move(factory));
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    ASSERT_EVENTUALLY_TRUE(f->stuck.load());
    const auto other = ASSERT_NIL_P(client->racks.create("move_target"));
    pipe->pause();
    const auto moved_at = x::telem::Timestamp::now();
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"rack"}, .value = other.key})}
    );
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    f->released = true;
    ASSERT_EVENTUALLY_EQ(f->max_live.load(), 1);
    ASSERT_EVENTUALLY_EQ(f->live.load(), 0);
    EXPECT_EQ(f->configures.load(), 1);
    expect_no_driver_status(task, false, moved_at);
}

/// @brief it should never run an op that an earlier run queued for a task deleted
/// during a Core outage, such as a deploy left behind a busy worker.
TEST_F(TaskManagerTest, TaskDeletedDuringAnOutageSkipsItsQueuedDeploy) {
    std::vector<synnax::task::Task> tasks;
    for (const auto &name: {"a", "b"}) {
        synnax::task::Task task;
        ASSERT_NO_FATAL_FAILURE(create_task(task, rack, name));
        tasks.push_back(task);
    }
    auto factory = std::make_unique<StuckTaskFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->released = true; });
    start_piped_manager(std::move(factory), {.worker_count = 1});
    ASSERT_TRUE(wait_for_run(1));
    ASSERT_EVENTUALLY_TRUE(f->stuck.load());
    synnax::task::Key stuck_key;
    {
        std::lock_guard lock(f->mu);
        stuck_key = f->keys[0];
    }
    const auto &stuck = tasks[0].key == stuck_key ? tasks[0] : tasks[1];
    const auto &queued = tasks[0].key == stuck_key ? tasks[1] : tasks[0];
    pipe->pause();
    ASSERT_NIL(rack.tasks.del(queued.key));
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    f->released = true;
    statuses_until_command(stuck);
    EXPECT_EQ(f->configures.load(), 1);
}

/// @returns the states of the instances that f built, in build order.
template<typename F>
std::vector<std::shared_ptr<TrackingTaskState>> built(F &f) {
    std::lock_guard lock(f.mu);
    return f.task_states;
}

/// @brief writes a status of task as the task does, answering cmd when it is set.
void report(
    const std::shared_ptr<Context> &ctx,
    const synnax::task::Key &task,
    const bool running,
    const std::string &cmd = "",
    const std::string &variant = synnax::status::VARIANT_SUCCESS,
    const std::string &message = "",
    const std::string &config_hash = ""
) {
    synnax::task::Status status{
        .variant = variant,
        .message = message,
        .details = {.running = running, .cmd = cmd, .config_hash = config_hash},
        .owner = synnax::task::resource_id(task),
    };
    ctx->set_status(status);
}

/// @brief a rate that RunningTaskFactory fails to build.
constexpr int BROKEN_RATE = 13;

/// @brief builds tasks that report running when they start and stopped when they stop,
/// as a real task does. Each command answers with the running state.
class RunningTaskFactory final : public Factory {
    class Instance final : public Task {
        const std::shared_ptr<Context> ctx;
        const synnax::task::Task task;
        const std::shared_ptr<TrackingTaskState> state;
        /// @brief the number of instances of the factory that were not stopped.
        const std::shared_ptr<std::atomic<size_t>> live;
        bool running = false;

    public:
        Instance(
            std::shared_ptr<Context> ctx,
            synnax::task::Task task,
            std::shared_ptr<TrackingTaskState> state,
            std::shared_ptr<std::atomic<size_t>> live,
            const bool auto_start
        ):
            ctx(std::move(ctx)),
            task(std::move(task)),
            state(std::move(state)),
            live(std::move(live)) {
            ++*this->live;
            if (!auto_start) return;
            this->running = true;
            report(
                this->ctx,
                this->task.key,
                true,
                "",
                synnax::status::VARIANT_SUCCESS,
                "Started task",
                this->task.config_hash
            );
        }

        void installed(const bool replaced) override {
            this->state->replaced = replaced;
            this->state->live_at_installed = this->live->load();
            this->state->execs_at_installed = this->state->exec_count.load();
            ++this->state->installed_count;
        }

        void exec(synnax::task::Command &cmd, x::breaker::Breaker &) override {
            ++this->state->exec_count;
            if (cmd.type == synnax::task::START_CMD_TYPE) {
                this->running = true;
                this->state->live_at_start = this->live->load();
            }
            if (cmd.type == synnax::task::STOP_CMD_TYPE) this->running = false;
            report(
                this->ctx,
                this->task.key,
                this->running,
                cmd.key,
                synnax::status::VARIANT_SUCCESS,
                "",
                this->task.config_hash
            );
        }

        void stop(const bool will_reconfigure) override {
            this->state->stop_will_reconfigure = will_reconfigure;
            if (!this->state->stopped.exchange(true)) --*this->live;
        }
    };

    const bool auto_start;
    const std::shared_ptr<std::atomic<size_t>>
        live = std::make_shared<std::atomic<size_t>>(0);

public:
    /// @brief what one configure received.
    struct Build {
        std::string cmd_key;
        std::optional<synnax::task::Status> status;
        /// @brief the latest status of the task that the Driver sent.
        std::optional<synnax::task::Status> latest;
        /// @brief the number of instances built before that were not stopped.
        size_t live = 0;
    };

    std::mutex mu;
    std::vector<std::shared_ptr<TrackingTaskState>> task_states;
    std::vector<Build> builds;
    /// @brief the context of the last build.
    std::shared_ptr<Context> ctx;
    /// @brief runs during each configure, as a save would.
    std::function<void(const synnax::task::Task &)> during;

    /// @param auto_start true for tasks that start when built with no command.
    explicit RunningTaskFactory(const bool auto_start = false):
        auto_start(auto_start) {}

    /// @returns the context of the last build.
    std::shared_ptr<Context> last_context() {
        std::lock_guard lock(this->mu);
        return this->ctx;
    }

    /// @brief fails the configure of a task with BROKEN_RATE.
    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        std::lock_guard lock(this->mu);
        this->builds.push_back({
            .cmd_key = cmd_key,
            .status = task.status,
            .latest = ctx->latest_status(task.key),
            .live = static_cast<size_t>(
                std::ranges::count_if(this->task_states, [](const auto &state) {
                    return !state->stopped.load();
                })
            ),
        });
        this->ctx = ctx;
        if (this->during) this->during(task);
        if (task.config.contains("rate") && task.config.at("rate") == BROKEN_RATE) {
            synnax::task::Status status{
                .name = task.name,
                .variant = synnax::status::VARIANT_ERROR,
                .message = "Failed to configure task",
                .details = {.cmd = cmd_key, .config_hash = task.config_hash},
                .owner = synnax::task::resource_id(task.key),
            };
            ctx->set_status(status);
            return {nullptr, true};
        }
        auto state = std::make_shared<TrackingTaskState>();
        this->task_states.push_back(state);
        return {
            std::make_unique<Instance>(
                ctx,
                task,
                state,
                this->live,
                this->auto_start && cmd_key == NO_COMMAND
            ),
            true
        };
    }
};

/// @brief returns what each configure of f received.
std::vector<RunningTaskFactory::Build> builds(RunningTaskFactory &f) {
    std::lock_guard lock(f.mu);
    return f.builds;
}

/// @brief it should keep a running task alive through a lost Core connection, with no
/// stop and no second configure.
TEST_F(TaskManagerTest, RunningTaskKeepsItsInstanceAcrossALostConnection) {
    auto *f = start_piped_manager_with<RunningTaskFactory>();
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("start-1"));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);
    pipe->cut();
    ASSERT_TRUE(wait_for_run(2));
    // The start runs after the reconcile of the task.
    send_start(client, task, unique_key("start-2"));
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 2);
    EXPECT_EQ(built(*f).size(), 1);
    EXPECT_FALSE(state->stopped.load());
}

/// @brief it should name a task from the start command until its stop, and no internal
/// task.
TEST_F(TaskManagerTest, RunningTasksNamesStartingAndRunningTasks) {
    // The Driver has its internal tasks when it starts.
    synnax::task::Task internal{
        .rack = rack.key,
        .name = "internal",
        .type = SYNTHETIC_TASK_TYPE,
        .internal = true,
    };
    ASSERT_NIL(rack.tasks.create(internal));
    auto *f = start_manager_with<SlowStartTaskFactory>();
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    EXPECT_TRUE(manager->running_tasks().empty());
    send_start(client, internal);
    send_start(client, task);
    using Tasks = std::vector<std::pair<synnax::task::Key, std::string>>;
    const Tasks want = {{task.key, task.name}};
    ASSERT_EVENTUALLY_EQ(f->starts.load(), 2);
    EXPECT_EQ(manager->running_tasks(), want);
    f->release_all();
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.running;
    });
    EXPECT_EQ(manager->running_tasks(), want);
    send_stop(client, task);
    ASSERT_EVENTUALLY_TRUE(manager->running_tasks().empty());
}

/// @brief it should configure a task again when it failed on its own during a Core
/// outage, as a task whose pipeline gave up does.
TEST_F(TaskManagerTest, TaskStoppedDuringAnOutageIsConfiguredAgain) {
    auto *f = start_piped_manager_with<RunningTaskFactory>();
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    // The start answers with the status of the task, so the failure must come after
    // it, or the start's answer replaces it.
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("start-cmd") && s.details.running;
    });
    pipe->pause();
    const auto ctx = f->last_context();
    report(
        ctx,
        task.key,
        false,
        "",
        synnax::status::VARIANT_ERROR,
        "Failed to read data"
    );
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 2);
    EXPECT_TRUE(state->stopped.load());
    EXPECT_TRUE(state->stop_will_reconfigure.load());
}

/// @brief it should keep a task that an operator stopped stopped through a lost Core
/// connection, even one that starts when built.
TEST_F(TaskManagerTest, OperatorStoppedTaskStaysStoppedAcrossALostConnection) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    auto *f = start_piped_manager_with<RunningTaskFactory>(true);
    ASSERT_TRUE(wait_for_run(1));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    send_stop(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("stop-cmd") &&
               s.variant != synnax::status::VARIANT_LOADING;
    });
    pipe->cut();
    ASSERT_TRUE(wait_for_run(2));
    for (const auto &s: statuses_until_command(task))
        EXPECT_FALSE(s.details.running);
    EXPECT_EQ(built(*f).size(), 1);
    EXPECT_FALSE(built(*f)[0]->stopped.load());
}

/// @brief it should keep a task that never started through a lost Core connection,
/// configured once.
TEST_F(TaskManagerTest, UnstartedTaskKeepsItsInstanceAcrossALostConnection) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    auto *f = start_piped_manager_with<RunningTaskFactory>();
    ASSERT_TRUE(wait_for_run(1));
    // The manager runs the command only once it has configured the task.
    statuses_until_command(task);
    pipe->cut();
    ASSERT_TRUE(wait_for_run(2));
    statuses_until_command(task);
    EXPECT_EQ(built(*f).size(), 1);
    EXPECT_FALSE(built(*f)[0]->stopped.load());
}

/// @brief it should keep a running task whose last command failed through a lost Core
/// connection, as a failed manual scan leaves a scanner running.
TEST_F(TaskManagerTest, TaskWithAFailedCommandKeepsItsInstanceAcrossALostConnection) {
    auto *f = start_piped_manager_with<RunningTaskFactory>();
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);
    const auto ctx = f->last_context();
    report(ctx, task.key, true, "", synnax::status::VARIANT_ERROR, "Failed to scan");
    pipe->cut();
    ASSERT_TRUE(wait_for_run(2));
    statuses_until_command(task);
    EXPECT_EQ(built(*f).size(), 1);
    EXPECT_FALSE(state->stopped.load());
}

/// @brief it should stop the tasks that a run which lost the Core left running on
/// close, and end its workers.
TEST_F(TaskManagerTest, CloseStopsTheTasksOfARunThatLostTheCore) {
    auto factory = std::make_unique<RunningTaskFactory>();
    auto *f = factory.get();
    create_piped_manager(std::move(factory));
    std::promise<void> started;
    thread = std::thread([&] { manager->run([&] { started.set_value(); }); });
    ASSERT_EQ(
        started.get_future().wait_for((5 * x::telem::SECOND).chrono()),
        std::future_status::ready
    );
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);
    pipe->cut();
    thread.join();
    EXPECT_FALSE(state->stopped.load());
    manager->close();
    EXPECT_TRUE(state->stopped.load());
    EXPECT_FALSE(state->stop_will_reconfigure.load());
    EXPECT_FALSE(manager->detached_worker_running());
}

/// @brief it should keep a running task on its deployed config when an edit was saved
/// during a Core outage, and deploy the edit at the next start. The Core marks the task
/// as stopped responding meanwhile, so only the Driver knows that it runs.
TEST_F(TaskManagerTest, RunningTaskChangedDuringAnOutageKeepsItsDeployedConfig) {
    auto *f = start_piped_manager_with<RunningTaskFactory>();
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("start-1"));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);
    const auto deployed = task.config_hash;
    pipe->pause();
    store_status(
        client,
        task,
        synnax::status::VARIANT_WARNING,
        "Task stopped responding",
        false
    );
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    ASSERT_NE(task.config_hash, deployed);
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    const auto last = statuses_until_command(task).back();
    EXPECT_TRUE(last.details.running);
    EXPECT_EQ(last.details.config_hash, deployed);
    EXPECT_EQ(built(*f).size(), 1);
    EXPECT_FALSE(state->stopped.load());
    send_start(client, task, unique_key("start-2"));
    const auto redeployed = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-2") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_TRUE(redeployed.details.running);
    EXPECT_EQ(redeployed.details.config_hash, task.config_hash);
    EXPECT_EQ(built(*f).size(), 2);
    EXPECT_TRUE(state->stopped.load());
}

/// @brief it should keep a running task on its deployed config over a lost Core
/// connection when the task last reported a warning.
TEST_F(TaskManagerTest, RunningTaskWithAWarningKeepsItsDeployedConfig) {
    auto *f = start_piped_manager_with<RunningTaskFactory>();
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);
    const auto ctx = f->last_context();
    report(
        ctx,
        task.key,
        true,
        "",
        synnax::status::VARIANT_WARNING,
        "Failed to reach a device",
        task.config_hash
    );
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    pipe->cut();
    ASSERT_TRUE(wait_for_run(2));
    EXPECT_TRUE(statuses_until_command(task).back().details.running);
    EXPECT_EQ(built(*f).size(), 1);
    EXPECT_FALSE(state->stopped.load());
}

/// @brief it should leave the replacement of a stopped task stopped when its config
/// changed during a Core outage, even for a task that starts when built.
TEST_F(TaskManagerTest, StoppedTaskChangedDuringAnOutageIsReplacedStopped) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    auto *f = start_piped_manager_with<RunningTaskFactory>(true);
    ASSERT_TRUE(wait_for_run(1));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    send_stop(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("stop-cmd") &&
               s.variant != synnax::status::VARIANT_LOADING;
    });
    pipe->pause();
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 2);
    for (const auto &s: statuses_until_command(task))
        EXPECT_FALSE(s.details.running);
    const auto states = built(*f);
    EXPECT_TRUE(states[0]->stopped.load());
    EXPECT_FALSE(states[0]->stop_will_reconfigure.load());
    EXPECT_EQ(builds(*f).at(1).cmd_key, REDEPLOY);
}

/// @brief it should build a running task whose config changed before it stops the live
/// instance, show the task running on its old config during the build, then stop the
/// live instance, tell the new one that it replaced it, and start it.
TEST_F(TaskManagerTest, StartOfAChangedTaskBuildsBeforeItStopsTheLiveInstance) {
    auto *f = start_manager_with<RunningTaskFactory>();
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("start-1"));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    ASSERT_EVENTUALLY_EQ(built(*f)[0]->exec_count.load(), 1);
    const auto deployed = task.config_hash;
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    send_start(client, task, unique_key("start-2"));
    const auto loading = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-2") &&
                   s.variant == synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(loading.message, "Starting task");
    EXPECT_TRUE(loading.details.running);
    EXPECT_EQ(loading.details.config_hash, deployed);
    const auto answer = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-2") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_TRUE(answer.details.running);
    EXPECT_EQ(answer.details.config_hash, task.config_hash);
    const auto states = built(*f);
    ASSERT_EQ(states.size(), 2);
    EXPECT_EQ(states[1]->exec_count.load(), 1);
    EXPECT_EQ(states[1]->live_at_start.load(), 1);
    EXPECT_EQ(states[0]->installed_count.load(), 1);
    EXPECT_FALSE(states[0]->replaced.load());
    EXPECT_EQ(states[1]->installed_count.load(), 1);
    EXPECT_TRUE(states[1]->replaced.load());
    EXPECT_EQ(states[1]->live_at_installed.load(), 1);
    EXPECT_EQ(states[1]->execs_at_installed.load(), 0);
    EXPECT_TRUE(states[0]->stopped.load());
    EXPECT_TRUE(states[0]->stop_will_reconfigure.load());
    const auto replacement = builds(*f).at(1);
    EXPECT_EQ(replacement.cmd_key, unique_key("start-2"));
    EXPECT_EQ(replacement.live, 1);
}

/// @brief it should keep a running task running on its last deployed config when a
/// start with a changed config fails to build, so a start of that config runs it again,
/// and install nothing.
TEST_F(TaskManagerTest, StartWhoseBuildFailsKeepsTheLiveInstance) {
    auto *f = start_manager_with<RunningTaskFactory>();
    synnax::task::Task task;
    const x::json::json::object_t config = {{"rate", 50}};
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, config));
    send_start(client, task, unique_key("start-1"));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);
    const auto deployed = task.config_hash;
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = BROKEN_RATE})}
    );
    send_start(client, task, unique_key("start-2"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("start-2") &&
               s.variant != synnax::status::VARIANT_LOADING;
    });
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 50})}
    );
    ASSERT_EQ(task.config_hash, deployed);
    send_start(client, task, unique_key("start-3"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("start-3") &&
               s.variant != synnax::status::VARIANT_LOADING;
    });
    EXPECT_EQ(state->exec_count.load(), 2);
    EXPECT_FALSE(state->stopped.load());
    EXPECT_EQ(state->installed_count.load(), 1);
    EXPECT_EQ(built(*f).size(), 1);
    const auto got = builds(*f);
    ASSERT_EQ(got.size(), 2);
    EXPECT_EQ(got[1].live, 1);
    ASSERT_TRUE(got[1].latest.has_value());
    EXPECT_TRUE(got[1].latest.value().details.running);
    EXPECT_EQ(got[1].latest.value().details.config_hash, deployed);
}

/// @brief it should give the factory no status for a start with no live instance, even
/// when the stored status shows the task running.
TEST_F(TaskManagerTest, StartWithNoLiveInstanceGivesTheFactoryNoStatus) {
    auto *f = start_manager_with<RunningTaskFactory>();
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_SUCCESS, "Started task", true);
    send_start(client, task, unique_key("start-1"));
    ASSERT_EVENTUALLY_EQ(builds(*f).size(), 1);
    const auto first = builds(*f).at(0);
    EXPECT_FALSE(first.status.has_value());
    ASSERT_TRUE(first.latest.has_value());
    EXPECT_FALSE(first.latest.value().details.running);
}

/// @brief it should stop the live instance of a task that a save moved to another rack
/// while the Driver built its replacement.
TEST_F(TaskManagerTest, TaskMovedDuringARedeployStopsItsLiveInstance) {
    const auto other = ASSERT_NIL_P(client->racks.create("move_target"));
    auto *f = start_manager_with<RunningTaskFactory>();
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("start-1"));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);
    {
        std::lock_guard lock(f->mu);
        f->during = [this, target = other.key](const synnax::task::Task &t) {
            EXPECT_NIL(client->tasks.dispatch(
                t.key,
                {synnax::task::set({.path = {"rack"}, .value = target}),
                 synnax::task::set({.path = {"config", "rate"}, .value = 200})}
            ));
        };
    }
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    send_start(client, task, unique_key("start-2"));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-2") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(s.message, "Task moved to another rack");
    EXPECT_FALSE(s.details.running);
    EXPECT_TRUE(state->stopped.load());
    EXPECT_TRUE(state->stop_will_reconfigure.load());
}

/// @brief it should keep a running task running on its last deployed config when its
/// config moves during the build of a pinned start.
TEST_F(TaskManagerTest, RefusedRedeployOfARunningTaskKeepsItRunning) {
    auto *f = start_manager_with<RunningTaskFactory>();
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("start-1"));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);
    const auto deployed = task.config_hash;
    {
        std::lock_guard lock(f->mu);
        f->during = [this](const synnax::task::Task &t) {
            EXPECT_NIL(client->tasks.dispatch(
                t.key,
                {synnax::task::set({.path = {"config", "rate"}, .value = 200})}
            ));
        };
    }
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    send_pinned_start(client, task, unique_key("start-2"));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-2") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(s.message, "Config changed");
    EXPECT_TRUE(s.details.running);
    EXPECT_EQ(s.details.config_hash, deployed);
    EXPECT_FALSE(state->stopped.load());
}

/// @brief it should report a task as stopped when its instance stops during the build
/// of a start that the Driver refuses.
TEST_F(TaskManagerTest, RefusedRedeployReportsATaskThatStoppedDuringTheBuild) {
    auto *f = start_manager_with<RunningTaskFactory>();
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("start-1"));
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    ASSERT_EVENTUALLY_EQ(built(*f)[0]->exec_count.load(), 1);
    {
        std::lock_guard lock(f->mu);
        f->during = [this, f](const synnax::task::Task &t) {
            report(
                f->ctx,
                t.key,
                false,
                "",
                synnax::status::VARIANT_ERROR,
                "Failed to read data"
            );
            EXPECT_NIL(client->tasks.dispatch(
                t.key,
                {synnax::task::set({.path = {"config", "rate"}, .value = 200})}
            ));
        };
    }
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    send_pinned_start(client, task, unique_key("start-2"));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-2") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(s.message, "Config changed");
    EXPECT_FALSE(s.details.running);
}

/// @brief it should stop a task deleted during a Core outage silently, so no status
/// recreates the one the delete removed.
TEST_F(TaskManagerTest, TaskDeletedDuringAnOutageIsRemoved) {
    auto *f = start_piped_manager_with<TrackingTaskFactory>();
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 1);
    const auto state = built(*f)[0];
    pipe->pause();
    const auto deleted_at = x::telem::Timestamp::now();
    ASSERT_NIL(rack.tasks.del(task.key));
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    ASSERT_EVENTUALLY_TRUE(state->stopped.load());
    EXPECT_TRUE(state->stop_will_reconfigure.load());
    EXPECT_EQ(built(*f).size(), 1);
    expect_no_driver_status(task, true, deleted_at);
}

/// @brief it should send the status of a task that ran on through a Core outage again,
/// so a stop that the Core wrote during the outage does not stay.
TEST_F(TaskManagerTest, RunAfterACoreOutageSendsCachedStatusesAgain) {
    start_piped_manager(std::make_unique<EchoTaskFactory>());
    ASSERT_TRUE(wait_for_run(1));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.running;
    });
    pipe->pause();
    store_status(
        client,
        task,
        synnax::status::VARIANT_WARNING,
        "Task stopped responding",
        false
    );
    const auto since = x::telem::Timestamp::now();
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [&](const synnax::task::Status &s) {
            return s.details.rack == rack.key && s.time >= since;
        }
    );
    EXPECT_EQ(s.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(s.details.running);
    EXPECT_TRUE(s.details.cmd.empty());
    for (const auto &later: statuses_until_command(task))
        EXPECT_TRUE(later.details.running);
}

/// @brief a factory that creates one task on its rack at its first boot, as the factory
/// of the Rack Status task does. The task reports running once built. The factory
/// counts the instances that live at once.
class InitialTaskFactory final : public Factory {
    class Instance final : public Task {
        InitialTaskFactory &factory;
        const std::shared_ptr<Context> ctx;
        const synnax::task::Key key;

    public:
        Instance(
            InitialTaskFactory &factory,
            std::shared_ptr<Context> ctx,
            const synnax::task::Key &key
        ):
            factory(factory), ctx(std::move(ctx)), key(key) {
            ++factory.live;
            report(
                this->ctx,
                this->key,
                true,
                "",
                synnax::status::VARIANT_SUCCESS,
                "Started"
            );
        }

        ~Instance() override { --this->factory.live; }

        void exec(synnax::task::Command &cmd, x::breaker::Breaker &) override {
            report(this->ctx, this->key, true, cmd.key);
        }

        void stop(bool) override {}
    };

    std::atomic<bool> created{false};

public:
    std::atomic<int> configures{0};
    std::atomic<int> live{0};

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) override {
        if (this->created.exchange(true)) return {};
        synnax::task::Task task{
            .rack = rack.key,
            .name = "initial",
            .type = ALT_SYNTHETIC_TASK_TYPE,
            .internal = true,
        };
        EXPECT_NIL(rack.tasks.create(task));
        auto [instance, _] = this->configure_task(ctx, task, NO_COMMAND, cancel);
        std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>> tasks;
        tasks.emplace_back(task, std::move(instance));
        return tasks;
    }

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != ALT_SYNTHETIC_TASK_TYPE) return {nullptr, false};
        ++this->configures;
        return {std::make_unique<Instance>(*this, ctx, task.key), true};
    }
};

/// @brief it should keep the one instance of a task that a factory created at boot
/// through a lost Core connection.
TEST_F(TaskManagerTest, InitialTaskKeepsOneInstanceAcrossALostConnection) {
    auto *f = start_piped_manager_with<InitialTaskFactory>();
    ASSERT_TRUE(wait_for_run(1));
    const auto tasks = ASSERT_NIL_P(
        rack.tasks.retrieve(synnax::task::Where{.type = ALT_SYNTHETIC_TASK_TYPE})
    );
    ASSERT_EQ(tasks.size(), 1);
    pipe->cut();
    ASSERT_TRUE(wait_for_run(2));
    statuses_until_command(tasks[0]);
    EXPECT_EQ(f->configures.load(), 1);
    EXPECT_EQ(f->live.load(), 1);
}

/// @brief it should not deploy a task that is created but never started.
TEST_F(TaskManagerTest, NoConfigureOnCreate) {
    start_manager(std::make_unique<EchoTaskFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    expect_no_driver_status(task);
}

/// @brief it should stop a deleted task without writing a status for it.
TEST_F(TaskManagerTest, Delete) {
    auto *f = start_manager_with<TrackingTaskFactory>();
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "configured";
    });
    ASSERT_NIL(rack.tasks.del(task.key));
    std::shared_ptr<TrackingTaskState> state;
    {
        std::lock_guard lock(f->mu);
        state = f->task_states[0];
    }
    EVENTUALLY([&] { return state->stopped.load(); }, [] { return "not stopped"; });
    // The delete teardown is silent: a status written now would recreate the
    // one the delete removed.
    ASSERT_TRUE(state->stop_will_reconfigure.load());
    expect_no_driver_status(task, true);
}

/// @brief it should stop the live instance of a task moved to another rack when the new
/// rack starts it, without a status.
TEST_F(TaskManagerTest, RackMoveStopsLiveInstanceSilently) {
    auto *f = start_manager_with<TrackingTaskFactory>();

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("s1"));
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() == 1;
        },
        [] { return "task not deployed"; }
    );
    auto state = f->task_states[0];
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 1);

    auto other = ASSERT_NIL_P(client->racks.create("move_target"));
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"rack"}, .value = other.key})}
    );
    // The redeploy start lands on the new rack; here it silently frees the
    // instance this driver still holds.
    send_start(client, task, unique_key("s2"));
    EVENTUALLY([&] { return state->stopped.load(); }, [] { return "not stopped"; });
    ASSERT_TRUE(state->stop_will_reconfigure.load());
}

/// @brief it should run a command on a deployed task and answer with the command key.
TEST_F(TaskManagerTest, Command) {
    start_manager(std::make_unique<EchoTaskFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.running;
    });

    send_cmd(
        client,
        {.task = task.key,
         .type = "test",
         .key = unique_key("cmd1"),
         .args = x::json::json{{"msg", "hi"}}}
    );

    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("cmd1");
    });
    ASSERT_EQ((s.details.data.value())["msg"], "hi");
}

/// @brief it should write no status for a start of a task on another rack.
TEST_F(TaskManagerTest, IgnoresForeignRack) {
    start_manager(std::make_unique<EchoTaskFactory>());
    auto other = ASSERT_NIL_P(client->racks.create("other"));
    auto task = synnax::task::Task{
        .rack = other.key,
        .name = make_unique_channel_name("t"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(other.tasks.create(task));
    send_start(client, task);
    expect_no_driver_status(task);
}

/// @brief it should write no status for a start of a task that does not exist.
TEST_F(TaskManagerTest, StartForNonexistentTaskStaysSilent) {
    start_manager(std::make_unique<EchoTaskFactory>());
    // Never created: the deploy fetch fails with NOT_FOUND, which must stay
    // silent so the driver cannot recreate a status the delete removed.
    const auto task = synnax::task::Task{
        .key = x::uuid::create(),
        .rack = rack.key,
        .name = "t",
        .type = "echo",
    };
    send_start(client, task);
    expect_no_driver_status(task, true);
}

/// @brief it should answer a start for a task type no integration runs with an error.
TEST_F(TaskManagerTest, StartForUnhandledTypeAnswersWithError) {
    start_manager(std::make_unique<EchoTaskFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack, "t", ALT_SYNTHETIC_TASK_TYPE));
    send_start(client, task);
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.variant == synnax::status::VARIANT_ERROR;
    });
    EXPECT_EQ(s.name, task.name);
    EXPECT_EQ(s.message, "Failed to configure task");
    EXPECT_EQ(
        s.description,
        "No integration on this Driver runs '" + ALT_SYNTHETIC_TASK_TYPE +
            "' tasks. Check that the Driver and the Core run the same version."
    );
    EXPECT_EQ(s.details.cmd, unique_key("start-cmd"));
    EXPECT_TRUE(s.details.config_hash.empty());
}

/// @brief it should answer a start with an error when the configure throws.
TEST_F(TaskManagerTest, StartAnswersWithErrorWhenConfigureThrows) {
    start_manager(std::make_unique<ThrowingConfigureFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.variant == synnax::status::VARIANT_ERROR;
    });
    EXPECT_EQ(s.message, "Failed to configure task");
    EXPECT_EQ(
        s.description,
        "The Driver could not configure the task: " +
            std::string(std::bad_alloc().what()) + ". Check the task configuration."
    );
    EXPECT_EQ(s.details.cmd, unique_key("start-cmd"));
    EXPECT_FALSE(s.details.running);
}

/// @brief it should set an error status when the configure of a boot deploy throws.
TEST_F(TaskManagerTest, BootSetsAnErrorWhenConfigureThrows) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    start_manager(std::make_unique<ThrowingConfigureFactory>());
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.variant == synnax::status::VARIANT_ERROR;
    });
    EXPECT_EQ(s.message, "Failed to configure task");
    EXPECT_EQ(
        s.description,
        "The Driver could not configure the task: " +
            std::string(std::bad_alloc().what()) + ". Check the task configuration."
    );
    EXPECT_TRUE(s.details.cmd.empty());
    EXPECT_FALSE(s.details.running);
}

/// @brief it should stop each running task when the manager stops.
TEST_F(TaskManagerTest, StopOnShutdown) {
    start_manager(std::make_unique<EchoTaskFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.running;
    });
    manager->stop();
    thread.join();
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "stopped";
    });
    ASSERT_EQ(s.owner, synnax::task::resource_id(task.key));
}

/// @brief it should deploy a task while the deploy of another task is blocked.
TEST_F(TaskManagerTest, ParallelConfig) {
    auto factory = std::make_unique<BlockingTaskFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->release(); });
    start_manager(std::move(factory));

    synnax::task::Task blocking;
    ASSERT_NO_FATAL_FAILURE(create_task(blocking, rack, "b", ALT_SYNTHETIC_TASK_TYPE));
    send_start(client, blocking, unique_key("start-b"));
    EVENTUALLY([&] { return f->started.load(); }, [] { return "not started"; });

    synnax::task::Task echo;
    ASSERT_NO_FATAL_FAILURE(create_task(echo, rack, "e"));
    send_start(client, echo, unique_key("start-e"));
    auto s = WAIT_FOR_TASK_STATUS(streamer, echo, [](const synnax::task::Status &s) {
        return s.details.running;
    });
    ASSERT_EQ(s.owner, synnax::task::resource_id(echo.key));

    f->release();
    WAIT_FOR_TASK_STATUS(streamer, blocking, [](const synnax::task::Status &s) {
        return s.message == "configured";
    });
}

/// @brief it should ignore a command for an unknown task and still deploy tasks.
TEST_F(TaskManagerTest, CommandForUnconfigured) {
    start_manager(std::make_unique<EchoTaskFactory>());

    auto fake_key = x::uuid::create();
    send_cmd(client, {.task = fake_key, .type = "test"});
    std::this_thread::sleep_for((200 * x::telem::MILLISECOND).chrono());

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.running;
    });
}

/// @brief fails the configure of every synthetic task and reports the failure with an
/// error status. At boot it creates a synthetic task on the rack, as a scanner does.
class FailingConfigureFactory final : public Factory {
public:
    synnax::task::Task initial;
    /// @brief while true, the configure for a command holds its worker after the
    /// configure error answers the command.
    std::atomic<bool> held{false};

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) override {
        this->initial = {
            .rack = rack.key,
            .name = make_unique_channel_name("scanner"),
            .type = SYNTHETIC_TASK_TYPE
        };
        if (const auto err = rack.tasks.create(this->initial)) {
            ADD_FAILURE() << err;
            return {};
        }
        auto [tsk, _] = this->configure_task(ctx, this->initial, NO_COMMAND, cancel);
        std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>> tasks;
        tasks.emplace_back(this->initial, std::move(tsk));
        return tasks;
    }

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        synnax::task::Status status{
            .name = task.name,
            .variant = synnax::status::VARIANT_ERROR,
            .message = "Failed to configure task",
            .description = "Npcap is not installed",
            .details = {.cmd = cmd_key},
            .owner = synnax::task::resource_id(task.key),
        };
        ctx->set_status(status);
        while (this->held && cmd_key != NO_COMMAND)
            std::this_thread::sleep_for((10 * x::telem::MILLISECOND).chrono());
        return {nullptr, true};
    }
};

/// @brief it should answer a command for a task that failed to configure with the
/// error of the configure.
TEST_F(TaskManagerTest, CommandForFailedConfigureAnswersWithConfigureError) {
    start_manager(std::make_unique<FailingConfigureFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    send_cmd(client, {.task = task.key, .type = "scan", .key = unique_key("scan-cmd")});
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("scan-cmd");
    });
    EXPECT_EQ(s.name, task.name);
    EXPECT_EQ(s.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(s.message, "Failed to configure task");
    EXPECT_EQ(s.description, "Npcap is not installed");
    EXPECT_FALSE(s.details.running);
    EXPECT_EQ(s.details.rack, rack.key);
}

/// @brief it should answer that a task is not running when a refused pinned start
/// replaced its configure error.
TEST_F(TaskManagerTest, CommandAfterRefusedPinnedStartAnswersNotRunning) {
    start_manager(std::make_unique<FailingConfigureFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    send_cmd(
        client,
        {.task = task.key,
         .type = synnax::task::START_CMD_TYPE,
         .key = unique_key("pinned-cmd"),
         .config_hash = "stale",
         .pinned = true}
    );
    // A stop removes a pinned start that is still in the queue, so the stop goes after
    // the refusal.
    const auto refused = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("pinned-cmd");
        }
    );
    EXPECT_EQ(refused.message, "Config changed");
    send_stop(client, task);
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("stop-cmd");
    });
    EXPECT_EQ(s.name, task.name);
    EXPECT_EQ(s.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(s.message, "Task is not running");
    EXPECT_EQ(
        s.description,
        "The task did not start on this Driver. Deploy the task again, then retry."
    );
    EXPECT_FALSE(s.details.running);
}

/// @brief it should answer a stop after every queued start that it removed, when the
/// worker frees before the last of those answers is written.
TEST_F(TaskManagerTest, StopAnswersAfterEveryQueuedStartItRemoved) {
    constexpr int QUEUED = 100;
    auto factory = std::make_unique<FailingConfigureFactory>();
    auto *f = factory.get();
    f->held = true;
    x::defer::defer release([f] { f->held = false; });
    start_manager(std::move(factory));
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("start-cmd") &&
               s.variant == synnax::status::VARIANT_ERROR;
    });
    for (int i = 0; i < QUEUED; i++)
        send_start(client, task, unique_key("queued-" + std::to_string(i)));
    send_stop(client, task);
    std::set<std::string> answered;
    const auto removed = [&answered](const synnax::task::Status &s) {
        if (!s.details.cmd.starts_with("queued-")) return false;
        answered.insert(s.details.cmd);
        return true;
    };
    WAIT_FOR_TASK_STATUS(streamer, task, removed);
    // The worker frees while the stop still writes the other answers.
    f->held = false;
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [&removed](const synnax::task::Status &s) {
            removed(s);
            return s.details.cmd == unique_key("stop-cmd");
        }
    );
    EXPECT_EQ(answered.size(), QUEUED);
    EXPECT_EQ(s.message, "Task is not running");
}

/// @brief it should answer a command for a task that a factory created at boot and
/// failed to configure with the error of the configure.
TEST_F(TaskManagerTest, CommandForFailedInitialTaskAnswersWithConfigureError) {
    auto factory = std::make_unique<FailingConfigureFactory>();
    const auto *f = factory.get();
    start_manager(std::move(factory));
    send_cmd(
        client,
        {.task = f->initial.key, .type = "scan", .key = unique_key("scan-cmd")}
    );
    auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        f->initial,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("scan-cmd");
        }
    );
    EXPECT_EQ(s.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(s.message, "Failed to configure task");
    EXPECT_EQ(s.description, "Npcap is not installed");
    EXPECT_FALSE(s.details.running);
}

/// @brief it should not answer a command for a task that this Driver never deployed,
/// since another Driver may still run it after a rack move.
TEST_F(TaskManagerTest, CommandForUndeployedTaskStaysSilent) {
    start_manager(std::make_unique<EchoTaskFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_cmd(client, {.task = task.key, .type = "tare", .key = unique_key("tare-cmd")});
    expect_no_driver_status(task);
}

/// @brief it should answer commands after a fast series of config edits and starts.
TEST_F(TaskManagerTest, RapidReconfigure) {
    start_manager(std::make_unique<EchoTaskFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("start-0"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.running;
    });

    for (int i = 0; i < 5; i++) {
        edit_task(
            client,
            task,
            {synnax::task::set({.path = {"config", "rate"}, .value = i + 1})}
        );
        send_start(client, task, unique_key("start-" + std::to_string(i + 1)));
    }
    std::this_thread::sleep_for((500 * x::telem::MILLISECOND).chrono());

    send_cmd(client, {.task = task.key, .type = "test", .key = unique_key("final")});
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("final");
    });
}

/// @brief it should run the live instance for a start with an unchanged config, and
/// rebuild it after the config changes.
TEST_F(TaskManagerTest, StartWithUnchangedConfigDoesNotReconfigure) {
    auto *f = start_manager_with<TrackingTaskFactory>();

    synnax::task::Task task;
    std::shared_ptr<TrackingTaskState> state;
    ASSERT_NO_FATAL_FAILURE(deploy_tracked_task(*f, task, state));

    // Same stored config: the second start runs the live instance as-is.
    send_start(client, task, unique_key("s2"));
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 2);
    {
        std::lock_guard lock(f->mu);
        ASSERT_EQ(f->task_states.size(), 1);
    }
    ASSERT_FALSE(state->stopped.load());

    // Changed config: the third start rebuilds the task first.
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    send_start(client, task, unique_key("s3"));
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() == 2;
        },
        [] { return "task not redeployed"; }
    );
    ASSERT_EVENTUALLY_TRUE(state->stopped.load());
    ASSERT_TRUE(state->stop_will_reconfigure.load());
    ASSERT_EVENTUALLY_EQ(f->task_states[1]->exec_count.load(), 1);
}

/// @brief it should deploy the stored config for a start that names an older hash.
TEST_F(TaskManagerTest, StartWithStaleCommandHashRedeploys) {
    auto *f = start_manager_with<TrackingTaskFactory>();

    synnax::task::Task task;
    std::shared_ptr<TrackingTaskState> state;
    ASSERT_NO_FATAL_FAILURE(deploy_tracked_task(*f, task, state));
    const auto deployed_hash = task.config_hash;

    // A start naming the deployed hash cannot hold the fast path once the
    // stored config has moved on: the new revision deploys.
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    ASSERT_NE(task.config_hash, deployed_hash);
    send_start(client, task, unique_key("s2"), deployed_hash);
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() == 2;
        },
        [] { return "task not redeployed"; }
    );
    ASSERT_EVENTUALLY_TRUE(state->stopped.load());
    ASSERT_EVENTUALLY_EQ(f->task_states[1]->exec_count.load(), 1);
}

/// @brief it should run the live instance for a start with an unknown hash when the
/// deployed config is current.
TEST_F(TaskManagerTest, StaleCommandHashOnCurrentDeployRunsLiveInstance) {
    auto *f = start_manager_with<TrackingTaskFactory>();

    synnax::task::Task task;
    std::shared_ptr<TrackingTaskState> state;
    ASSERT_NO_FATAL_FAILURE(deploy_tracked_task(*f, task, state));

    // A disagreeing hash forces the retrieve, and the retrieve proves the
    // deployed config is current: the live instance runs, no rebuild.
    send_start(client, task, unique_key("s2"), "hash-nobody-has");
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 2);
    {
        std::lock_guard lock(f->mu);
        ASSERT_EQ(f->task_states.size(), 1);
    }
    ASSERT_FALSE(state->stopped.load());
}

/// @brief it should deploy a task for a pinned start that matches the stored hash.
TEST_F(TaskManagerTest, PinnedStartWithStoredHashDeploys) {
    auto *f = start_manager_with<TrackingTaskFactory>();

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(
        create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, {{"rate", 50}})
    );
    send_pinned_start(client, task, unique_key("s1"));
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() == 1;
        },
        [] { return "task not deployed"; }
    );
    ASSERT_EVENTUALLY_EQ(f->task_states[0]->exec_count.load(), 1);
}

/// @brief it should refuse a pinned start whose hash is stale, and leave the live
/// instance untouched.
TEST_F(TaskManagerTest, PinnedStartWithStaleHashIsRefused) {
    auto *f = start_manager_with<TrackingTaskFactory>();

    synnax::task::Task task;
    std::shared_ptr<TrackingTaskState> state;
    ASSERT_NO_FATAL_FAILURE(deploy_tracked_task(*f, task, state));
    const auto seen_hash = task.config_hash;

    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    ASSERT_NE(task.config_hash, seen_hash);
    send_cmd(
        client,
        {.task = task.key,
         .type = synnax::task::START_CMD_TYPE,
         .key = unique_key("s2"),
         .config_hash = seen_hash,
         .pinned = true}
    );
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s2");
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(s.message, "Config changed");
    EXPECT_EQ(
        s.description,
        "The task config changed after you saw it. Review the task, then start it "
        "again."
    );
    EXPECT_EQ(state->exec_count.load(), 1);
    EXPECT_FALSE(state->stopped.load());
    std::lock_guard lock(f->mu);
    EXPECT_EQ(f->task_states.size(), 1);
}

/// @brief it should configure a task again when its config hash moves during the
/// configure, and run the start on the newer revision.
TEST_F(TaskManagerTest, ConfiguresAgainWhenHashMovesDuringConfigure) {
    auto *f = start_manager_with<RacingTaskFactory>(bump_rate, 1);

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(
        create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, {{"rate", 50}})
    );
    send_start(client, task, unique_key("s1"));
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() == 2 &&
                   f->task_states[1]->exec_count.load() == 1;
        },
        [] { return "task not configured again"; }
    );
    const auto stored = ASSERT_NIL_P(client->tasks.retrieve(task.key));
    std::lock_guard lock(f->mu);
    EXPECT_EQ(f->hashes[0], task.config_hash);
    EXPECT_EQ(f->hashes[1], stored.config_hash);
    EXPECT_TRUE(f->task_states[0]->stopped.load());
    EXPECT_EQ(f->task_states[0]->exec_count.load(), 0);
}

/// @brief it should refuse a pinned start when the config hash moves during the
/// configure, and run no instance built from the newer revision.
TEST_F(TaskManagerTest, PinnedStartIsRefusedWhenHashMovesDuringConfigure) {
    auto *f = start_manager_with<RacingTaskFactory>(bump_rate, 1);

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(
        create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, {{"rate", 50}})
    );
    send_pinned_start(client, task, unique_key("s1"));
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s1") &&
               s.variant != synnax::status::VARIANT_LOADING;
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(s.message, "Config changed");
    EXPECT_EQ(
        s.description,
        "The task config changed while the Driver configured it. Review the task, "
        "then start it again."
    );
    EXPECT_FALSE(s.details.running);
    std::lock_guard lock(f->mu);
    EXPECT_TRUE(f->task_states[0]->stopped.load());
    for (const auto &state: f->task_states)
        EXPECT_EQ(state->exec_count.load(), 0);
}

/// @brief it should fail a start when the config hash moves during each of three
/// configures.
TEST_F(TaskManagerTest, StartFailsWhenHashKeepsMovingDuringConfigure) {
    auto *f = start_manager_with<RacingTaskFactory>(bump_rate, 3);

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(
        create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, {{"rate", 50}})
    );
    send_start(client, task, unique_key("s1"));
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s1") &&
               s.variant != synnax::status::VARIANT_LOADING;
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(s.message, "Failed to configure task");
    EXPECT_EQ(
        s.description,
        "The task config kept changing while the Driver configured it. Start the "
        "task again."
    );
    EXPECT_FALSE(s.details.running);
    EXPECT_TRUE(s.details.config_hash.empty());
    std::lock_guard lock(f->mu);
    ASSERT_GE(f->task_states.size(), 3);
    for (std::size_t i = 0; i < 3; i++) {
        EXPECT_TRUE(f->task_states[i]->stopped.load());
        EXPECT_EQ(f->task_states[i]->exec_count.load(), 0);
    }
}

/// @brief it should stop a task deleted during its configure, run nothing on it, and
/// write no status that would recreate the one the delete removed.
TEST_F(TaskManagerTest, StopsTaskDeletedDuringConfigure) {
    x::telem::Timestamp deleted_at;
    auto factory = std::make_unique<RacingTaskFactory>(
        [&](const std::shared_ptr<Context> &ctx, const synnax::task::Task &task) {
            deleted_at = x::telem::Timestamp::now();
            EXPECT_NIL(ctx->client->tasks.del(task.key));
        },
        1
    );
    auto *f = factory.get();
    start_manager(std::move(factory));

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("s1"));
    std::shared_ptr<TrackingTaskState> state;
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            if (f->task_states.empty()) return false;
            state = f->task_states[0];
            return state->stopped.load();
        },
        [] { return "task not stopped"; }
    );
    EXPECT_TRUE(state->stop_will_reconfigure.load());
    EXPECT_EQ(state->exec_count.load(), 0);
    expect_no_driver_status(task, true, deleted_at);
    std::lock_guard lock(f->mu);
    EXPECT_EQ(f->task_states.size(), 1);
}

/// @brief builds a tracking task in its first configure, then cuts the Core connection,
/// so the config hash check fails. Later configures build quiet tasks.
class CutAtConfigureFactory final : public Factory {
    std::unique_ptr<CorePipe> &pipe;
    std::atomic<bool> cut{false};

public:
    const std::shared_ptr<TrackingTaskState>
        state = std::make_shared<TrackingTaskState>();

    explicit CutAtConfigureFactory(std::unique_ptr<CorePipe> &pipe): pipe(pipe) {}

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        if (this->cut) return {std::make_unique<MockEchoTask>(ctx, task, true), true};
        auto built = std::make_unique<TrackingTask>(ctx, task, this->state);
        this->pipe->pause();
        this->pipe->cut();
        this->cut = true;
        return {std::move(built), true};
    }
};

/// @brief it should fail a start whose config hash check fails, and stop the task it
/// configured.
TEST_F(TaskManagerTest, StartFailsWhenTheHashCheckFails) {
    auto factory = std::make_unique<CutAtConfigureFactory>(this->pipe);
    const auto state = factory->state;
    start_piped_manager(std::move(factory));
    ASSERT_TRUE(wait_for_run(1));

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("s1"));
    ASSERT_EVENTUALLY_TRUE(state->stopped.load());
    pipe->resume();
    ASSERT_TRUE(wait_for_run(2));
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        // The run that lost the Core sends its status again, without the command.
        [](const synnax::task::Status &s) {
            return s.message == "Failed to configure task";
        }
    );
    EXPECT_EQ(s.variant, synnax::status::VARIANT_ERROR);
    EXPECT_FALSE(s.details.running);
    EXPECT_EQ(state->exec_count.load(), 0);
}

/// @brief it should release a task that one save moves to another rack and changes
/// during its configure, without configuring it again, and warn the start.
TEST_F(TaskManagerTest, ReleasesTaskMovedToAnotherRackDuringConfigure) {
    const auto other = ASSERT_NIL_P(client->racks.create("move_target"));
    auto factory = std::make_unique<RacingTaskFactory>(
        [&](const std::shared_ptr<Context> &ctx, const synnax::task::Task &task) {
            EXPECT_NIL(ctx->client->tasks.dispatch(
                task.key,
                {synnax::task::set({.path = {"rack"}, .value = other.key}),
                 synnax::task::set({.path = {"config", "rate"}, .value = 100})}
            ));
        },
        1
    );
    auto *f = factory.get();
    start_manager(std::move(factory));

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(
        create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, {{"rate", 50}})
    );
    send_start(client, task, unique_key("s1"));
    std::shared_ptr<TrackingTaskState> state;
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            if (f->task_states.empty()) return false;
            state = f->task_states[0];
            return state->stopped.load();
        },
        [] { return "task not stopped"; }
    );
    EXPECT_TRUE(state->stop_will_reconfigure.load());
    EXPECT_EQ(state->exec_count.load(), 0);
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("s1") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(s.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(s.message, "Task moved to another rack");
    EXPECT_EQ(
        s.description,
        "A save moved the task to another rack while the Driver configured it. Start "
        "the task again."
    );
    EXPECT_FALSE(s.details.running);
    std::lock_guard lock(f->mu);
    EXPECT_EQ(f->task_states.size(), 1);
}

/// @brief it should refuse a start pinned to the older config that joined a start whose
/// config hash moved during the configure, and run only the start it joined.
TEST_F(TaskManagerTest, JoinedPinnedStartIsRefusedWhenHashMovesDuringConfigure) {
    auto factory = std::make_unique<RacingTaskFactory>(nullptr, 0, true);
    auto *f = factory.get();
    x::defer::defer release([f] { f->released = true; });
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(
        create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, {{"rate", 50}})
    );
    send_start(client, task, unique_key("s1"));
    ASSERT_EVENTUALLY_TRUE(f->stuck.load());
    send_pinned_start(client, task, unique_key("s2"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s2") && s.message == "Starting task";
    });
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    f->released = true;
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s2") &&
               s.variant != synnax::status::VARIANT_LOADING;
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(s.message, "Config changed");
    EXPECT_EQ(
        s.description,
        "The task config changed after you saw it. Review the task, then start it "
        "again."
    );
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() == 2 &&
                   f->task_states[1]->exec_count.load() == 1;
        },
        [] { return "task not configured again"; }
    );
    std::lock_guard lock(f->mu);
    EXPECT_EQ(f->hashes[1], task.config_hash);
    EXPECT_EQ(f->task_states[0]->exec_count.load(), 0);
    std::lock_guard order_lock(f->task_states[1]->cmd_order_mu);
    EXPECT_EQ(f->task_states[1]->cmd_order, std::vector<std::string>{unique_key("s1")});
}

/// @brief it should run a start that joined a pinned start on the newer config, when
/// the config hash moves during the configure and the pinned start is refused.
TEST_F(TaskManagerTest, JoinedStartDeploysNewerConfigWhenPinnedStartIsRefused) {
    auto factory = std::make_unique<RacingTaskFactory>(nullptr, 0, true);
    auto *f = factory.get();
    x::defer::defer release([f] { f->released = true; });
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(
        create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, {{"rate", 50}})
    );
    send_pinned_start(client, task, unique_key("s1"));
    ASSERT_EVENTUALLY_TRUE(f->stuck.load());
    send_start(client, task, unique_key("s2"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s2") && s.message == "Starting task";
    });
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    f->released = true;
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s1") &&
               s.variant != synnax::status::VARIANT_LOADING;
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(s.message, "Config changed");
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() == 2 &&
                   f->task_states[1]->exec_count.load() == 1;
        },
        [] { return "joined start not deployed"; }
    );
    std::lock_guard lock(f->mu);
    EXPECT_EQ(f->hashes[1], task.config_hash);
    EXPECT_EQ(f->task_states[0]->exec_count.load(), 0);
    std::lock_guard order_lock(f->task_states[1]->cmd_order_mu);
    EXPECT_EQ(f->task_states[1]->cmd_order, std::vector<std::string>{unique_key("s2")});
}

/// @brief it should keep the running state and config hash of the live instance after
/// it refuses a pinned start, so the task still shows its deployed config.
TEST_F(TaskManagerTest, PinnedStartWithStaleHashKeepsRunningStatus) {
    start_manager(std::make_unique<EchoTaskFactory>());

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(
        create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, {{"rate", 50}})
    );
    send_start(client, task, unique_key("s1"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s1") && s.details.running;
    });
    const auto deployed_hash = task.config_hash;

    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 100})}
    );
    ASSERT_NE(task.config_hash, deployed_hash);
    send_cmd(
        client,
        {.task = task.key,
         .type = synnax::task::START_CMD_TYPE,
         .key = unique_key("s2"),
         .config_hash = deployed_hash,
         .pinned = true}
    );
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s2");
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(s.details.running);
    EXPECT_EQ(s.details.config_hash, deployed_hash);
}

/// @brief it should claim neither a running instance nor a config hash when it refuses
/// a pinned start for a task with no stored status.
TEST_F(TaskManagerTest, PinnedStartWithStaleHashAndNoStatusClaimsNothing) {
    start_manager(std::make_unique<EchoTaskFactory>());

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(
        create_task(task, rack, "t", SYNTHETIC_TASK_TYPE, {{"rate", 50}})
    );
    const auto created = ASSERT_NIL_P(
        rack.tasks.retrieve(task.key, {.include_status = true})
    );
    ASSERT_NIL(client->statuses.del(created.status.value().key));
    send_cmd(
        client,
        {.task = task.key,
         .type = synnax::task::START_CMD_TYPE,
         .key = unique_key("s1"),
         .config_hash = "stale",
         .pinned = true}
    );
    auto s = WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("s1");
    });
    EXPECT_EQ(s.variant, synnax::status::VARIANT_WARNING);
    EXPECT_FALSE(s.details.running);
    EXPECT_TRUE(s.details.config_hash.empty());
}

/// @brief it should fetch the stored config for a pinned start, even when the live
/// instance was built from the pinned hash.
TEST_F(TaskManagerTest, PinnedStartOnCurrentDeployRunsLiveInstance) {
    auto *f = start_manager_with<TrackingTaskFactory>();

    synnax::task::Task task;
    std::shared_ptr<TrackingTaskState> state;
    ASSERT_NO_FATAL_FAILURE(deploy_tracked_task(*f, task, state));

    send_pinned_start(client, task, unique_key("s2"));
    ASSERT_EVENTUALLY_EQ(state->exec_count.load(), 2);
    std::lock_guard lock(f->mu);
    ASSERT_EQ(f->task_states.size(), 1);
}

/// @brief it should warn, with a status that is not final, when the start step runs
/// past its limit, then send the real final status.
TEST_F(TaskManagerTest, StartPastItsLimitWarnsWithoutAFinal) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    auto *f = factory.get();
    start_manager(
        std::move(factory),
        {.op_timeout = 500 * x::telem::MILLISECOND,
         .poll_interval = 100 * x::telem::MILLISECOND}
    );
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    std::vector<synnax::task::Status> answers;
    const auto warning = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [&](const synnax::task::Status &s) {
            if (s.details.cmd == unique_key("start-cmd")) answers.push_back(s);
            return !s.description.empty() && s.details.cmd == unique_key("start-cmd");
        }
    );
    EXPECT_EQ(warning.variant, synnax::status::VARIANT_LOADING);
    EXPECT_EQ(warning.message, "Starting task");
    EXPECT_EQ(
        warning.description,
        "Still working after " + (500 * x::telem::MILLISECOND).to_string() + "."
    );
    EXPECT_EQ(warning.name, task.name);
    EXPECT_EQ(warning.details.config_hash, task.config_hash);
    EXPECT_FALSE(warning.details.running);
    f->release_all();
    const auto final = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [&](const synnax::task::Status &s) {
            if (s.details.cmd == unique_key("start-cmd")) answers.push_back(s);
            return s.details.cmd == unique_key("start-cmd") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(final.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(final.message, "started");
    const auto finals = std::ranges::count_if(answers, [](const auto &s) {
        return s.variant != synnax::status::VARIANT_LOADING;
    });
    EXPECT_EQ(finals, 1);
}

/// @brief it should hold a step that the task reports to the limit the task gives.
TEST_F(TaskManagerTest, TaskOwnsTheLimitOfItsStep) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    factory->step_limit = 300 * x::telem::MILLISECOND;
    auto *f = factory.get();
    start_manager(
        std::move(factory),
        {.op_timeout = 60 * x::telem::SECOND,
         .poll_interval = 100 * x::telem::MILLISECOND}
    );
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    const auto warning = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return !s.description.empty() && s.details.cmd == unique_key("start-cmd");
        }
    );
    EXPECT_EQ(warning.variant, synnax::status::VARIANT_LOADING);
    EXPECT_EQ(warning.message, "Starting bus");
    EXPECT_EQ(
        warning.description,
        "Still working after " + (300 * x::telem::MILLISECOND).to_string() + "."
    );
    f->release_all();
}

/// @brief it should warn nothing about a slow start of a task moved to another rack.
TEST_F(TaskManagerTest, SlowStartMovedToAnotherRackWarnsNothing) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    auto *f = factory.get();
    const auto op_timeout = 3 * x::telem::SECOND;
    start_manager(
        std::move(factory),
        {.op_timeout = op_timeout, .poll_interval = 100 * x::telem::MILLISECOND}
    );
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    ASSERT_EVENTUALLY_EQ(f->configures.load(), 1);
    auto other = ASSERT_NIL_P(client->racks.create("move_target"));
    const auto moved_at = x::telem::Timestamp::now();
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"rack"}, .value = other.key})}
    );
    expect_no_driver_status(
        task,
        false,
        moved_at,
        op_timeout + 500 * x::telem::MILLISECOND
    );
    f->release_all();
}

/// @brief it should send a second answer to one command with no command key, so the
/// command gets exactly one final status.
TEST_F(TaskManagerTest, SecondAnswerAnswersNoCommand) {
    start_manager(std::make_unique<DoubleAnswerTaskFactory>());
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    const auto first = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) { return s.message == "started"; }
    );
    EXPECT_EQ(first.details.cmd, unique_key("start-cmd"));
    const auto second = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) { return s.message == "failed after start"; }
    );
    EXPECT_EQ(second.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(second.details.cmd, "");
}

/// @brief it should cancel a running start when a stop arrives, tell the stop that it
/// arrived, and then run the stop.
TEST_F(TaskManagerTest, StopCancelsARunningStart) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    auto *f = factory.get();
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" && s.details.cmd == unique_key("start-cmd");
    });
    send_stop(client, task);
    std::vector<synnax::task::Status> stop_answers;
    std::vector<synnax::task::Status> start_answers;
    WAIT_FOR_TASK_STATUS(streamer, task, [&](const synnax::task::Status &s) {
        if (s.details.cmd == unique_key("start-cmd")) start_answers.push_back(s);
        if (s.details.cmd != unique_key("stop-cmd")) return false;
        stop_answers.push_back(s);
        return s.variant != synnax::status::VARIANT_LOADING;
    });
    // The stop gets "Stopping task" only when the start outlives a check.
    for (size_t i = 0; i + 1 < stop_answers.size(); i++)
        EXPECT_EQ(stop_answers[i].message, "Stopping task");
    EXPECT_EQ(stop_answers.back().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_answers.back().message, "stopped");
    ASSERT_EQ(start_answers.size(), 1);
    EXPECT_EQ(start_answers[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(start_answers[0].message, "start cancelled");
    EXPECT_EQ(f->starts.load(), 1);
}

/// @returns the statuses in got with a final variant, by the key of their command.
std::unordered_map<std::string, int>
count_finals(const std::vector<synnax::task::Status> &got) {
    std::unordered_map<std::string, int> finals;
    for (const auto &s: got)
        if (!s.details.cmd.empty() && s.variant != synnax::status::VARIANT_LOADING)
            finals[s.details.cmd]++;
    return finals;
}

/// @brief it should answer a start that waits for a busy worker, and the stop that
/// takes it out of the queue, at once. The start never runs.
TEST_F(TaskManagerTest, StopAnswersAStartQueuedBehindABusyWorker) {
    auto factory = std::make_unique<StuckTaskFactory>();
    auto *f = factory.get();
    start_manager(std::move(factory), {.worker_count = 1});
    auto busy = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("busy"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(busy));
    auto queued = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("queued"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(queued));
    send_start(client, busy, unique_key("busy-start"));
    EVENTUALLY([&] { return f->stuck.load(); }, [] { return "configure never ran"; });
    send_start(client, queued, unique_key("queued-start"));
    send_stop(client, queued, unique_key("queued-stop"));
    std::vector<synnax::task::Status> got;
    WAIT_FOR_TASK_STATUS(streamer, queued, [&](const synnax::task::Status &s) {
        got.push_back(s);
        const auto finals = count_finals(got);
        return finals.contains(unique_key("queued-start")) &&
               finals.contains(unique_key("queued-stop"));
    });
    f->released = true;
    for (const auto &s: got) {
        if (s.details.cmd != unique_key("queued-start") &&
            s.details.cmd != unique_key("queued-stop"))
            continue;
        EXPECT_EQ(s.variant, synnax::status::VARIANT_SUCCESS);
        EXPECT_EQ(s.message, "Stopped task");
        EXPECT_EQ(s.description, "The stop cancelled the start.");
        EXPECT_FALSE(s.details.running);
    }
    WAIT_FOR_TASK_STATUS(streamer, busy, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("busy-start") && s.message == "started";
    });
    const auto after = statuses_until_command(queued);
    got.insert(got.end(), after.begin(), after.end());
    const auto finals = count_finals(got);
    EXPECT_EQ(finals.at(unique_key("queued-start")), 1);
    EXPECT_EQ(finals.at(unique_key("queued-stop")), 1);
    EXPECT_EQ(f->configures.load(), 1);
}

/// @brief it should run a stop after the boot deploy that waits in the queue, so a task
/// that starts at boot does not run after the stop is answered.
TEST_F(TaskManagerTest, StopRunsAfterAQueuedBootDeploy) {
    auto factory = std::make_unique<AutoStartTaskFactory>();
    auto *f = factory.get();
    f->held = true;
    auto a = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("a"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(a));
    auto b = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("b"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(b));
    x::defer::defer release([f] { f->released = true; });
    start_manager(std::move(factory), {.worker_count = 1});
    EVENTUALLY([&] { return f->stuck.load(); }, [] { return "configure never ran"; });
    // Boot deploys run in no set order, so the task whose deploy waits is found here.
    const auto queued = f->stuck_key == a.key ? b : a;
    send_start(client, queued, unique_key("queued-start"));
    send_stop(client, queued, unique_key("queued-stop"));
    const auto start = WAIT_FOR_TASK_STATUS(
        streamer,
        queued,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("queued-start");
        }
    );
    EXPECT_EQ(start.message, "Stopped task");
    f->released = true;
    const auto stop = WAIT_FOR_TASK_STATUS(
        streamer,
        queued,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("queued-stop");
        }
    );
    // The instance that the deploy built answers the stop.
    EXPECT_EQ(f->configures.load(), 2);
    EXPECT_EQ(stop.details.config_hash, queued.config_hash);
    EXPECT_NE(stop.description, "The stop cancelled the start.");
}

/// @brief it should cancel the start that a worker runs and answer a second start of
/// the task that waits in the queue. Each command gets one final status.
TEST_F(TaskManagerTest, StopCancelsTheRunningStartAndAnswersTheQueuedOne) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    auto *f = factory.get();
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("running-start"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" &&
               s.details.cmd == unique_key("running-start");
    });
    // A start of another config does not join the running one.
    send_start(client, task, unique_key("queued-start"), "other");
    send_stop(client, task);
    std::vector<synnax::task::Status> got;
    WAIT_FOR_TASK_STATUS(streamer, task, [&](const synnax::task::Status &s) {
        got.push_back(s);
        const auto finals = count_finals(got);
        return finals.contains(unique_key("running-start")) &&
               finals.contains(unique_key("queued-start")) &&
               finals.contains(unique_key("stop-cmd"));
    });
    f->release_all();
    const auto after = statuses_until_command(task);
    got.insert(got.end(), after.begin(), after.end());
    std::unordered_map<std::string, synnax::task::Status> last;
    for (const auto &s: got)
        if (s.variant != synnax::status::VARIANT_LOADING) last[s.details.cmd] = s;
    EXPECT_EQ(last[unique_key("running-start")].message, "start cancelled");
    EXPECT_EQ(last[unique_key("queued-start")].message, "Stopped task");
    EXPECT_EQ(last[unique_key("stop-cmd")].message, "stopped");
    const auto finals = count_finals(got);
    EXPECT_EQ(finals.at(unique_key("running-start")), 1);
    EXPECT_EQ(finals.at(unique_key("queued-start")), 1);
    EXPECT_EQ(finals.at(unique_key("stop-cmd")), 1);
    // The marker is the only start after the cancelled one.
    EXPECT_EQ(f->starts.load(), 2);
    EXPECT_EQ(f->configures.load(), 1);
}

/// @brief it should answer a stop that cancelled a configure as a stop, not as a task
/// that is not running.
TEST_F(TaskManagerTest, StopOfACancelledConfigureAnswersStopped) {
    start_manager(
        std::make_unique<CancelledConfigureFactory>(),
        {.poll_interval = 100 * x::telem::MILLISECOND}
    );
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" && s.details.cmd == unique_key("start-cmd");
    });
    send_stop(client, task);
    const auto stopped = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("stop-cmd") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(stopped.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stopped.message, "Stopped task");
    EXPECT_EQ(stopped.description, "The stop cancelled the start.");
    EXPECT_FALSE(stopped.details.running);
}

/// @brief it should end a start that a stop cancelled during its configure with no
/// config hash, since the configure built no instance.
TEST_F(TaskManagerTest, StopOfACancelledConfigureEndsTheStartWithNoHash) {
    start_manager(
        std::make_unique<CancelledConfigureFactory>(),
        {.poll_interval = 100 * x::telem::MILLISECOND}
    );
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" && s.details.cmd == unique_key("start-cmd");
    });
    send_stop(client, task);
    const auto ended = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-cmd") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(ended.message, "Stopped task");
    EXPECT_TRUE(ended.details.config_hash.empty());
}

/// @brief it should answer a stop with the error of a start that failed on its own
/// while the stop waited, since that error says what to fix.
TEST_F(TaskManagerTest, StopKeepsTheErrorOfAStartThatFailedOnItsOwn) {
    auto factory = std::make_unique<CancelledConfigureFactory>();
    factory->error = "Npcap is not installed";
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" && s.details.cmd == unique_key("start-cmd");
    });
    send_stop(client, task);
    const auto stopped = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("stop-cmd") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(stopped.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stopped.message, "Failed to configure task");
    EXPECT_EQ(stopped.description, "Npcap is not installed");
    EXPECT_FALSE(stopped.details.running);
}

/// @brief it should cancel a slow auto-start at boot when a stop arrives, and then run
/// the stop.
TEST_F(TaskManagerTest, StopCancelsASlowAutoStartAtBoot) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    auto factory = std::make_unique<SlowStartTaskFactory>();
    factory->auto_start = true;
    auto *f = factory.get();
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    ASSERT_EVENTUALLY_EQ(f->starts.load(), 1);
    send_stop(client, task);
    const auto stopped = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("stop-cmd") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(stopped.message, "stopped");
    EXPECT_EQ(f->starts.load(), 1);
}

/// @brief it should answer a stop that cancelled a boot configure as a stop, even over
/// a start that the last run left loading.
TEST_F(TaskManagerTest, StopOfACancelledBootConfigureAnswersStopped) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    store_status(client, task, synnax::status::VARIANT_LOADING, "Starting task", false);
    auto factory = std::make_unique<CancelledConfigureFactory>();
    auto *f = factory.get();
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    ASSERT_EVENTUALLY_TRUE(f->waiting.load());
    send_stop(client, task);
    const auto stopped = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("stop-cmd") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(stopped.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stopped.message, "Stopped task");
    EXPECT_EQ(stopped.description, "The stop cancelled the start.");
}

/// @brief it should answer a stop with the error of a boot configure that failed on its
/// own while the stop waited.
TEST_F(TaskManagerTest, StopKeepsTheErrorOfABootConfigureThatFailedOnItsOwn) {
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    auto factory = std::make_unique<CancelledConfigureFactory>();
    factory->error = "Npcap is not installed";
    auto *f = factory.get();
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    ASSERT_EVENTUALLY_TRUE(f->waiting.load());
    send_stop(client, task);
    const auto stopped = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("stop-cmd") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(stopped.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(stopped.message, "Failed to configure task");
    EXPECT_EQ(stopped.description, "Npcap is not installed");
}

/// @brief it should join a second start of the same config to the running start, so
/// the task starts once and both starts get its answer.
TEST_F(TaskManagerTest, RepeatedStartJoinsTheRunningStart) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    auto *f = factory.get();
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" && s.details.cmd == unique_key("start-cmd");
    });
    send_start(client, task, unique_key("start-2"));
    const auto ack = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-2");
        }
    );
    EXPECT_EQ(ack.variant, synnax::status::VARIANT_LOADING);
    EXPECT_EQ(ack.message, "Starting task");
    f->release_all();
    std::set<std::string> answered;
    WAIT_FOR_TASK_STATUS(streamer, task, [&](const synnax::task::Status &s) {
        if (s.message == "started") answered.insert(s.details.cmd);
        return answered.size() == 2;
    });
    EXPECT_TRUE(answered.contains(unique_key("start-cmd")));
    EXPECT_TRUE(answered.contains(unique_key("start-2")));
    EXPECT_EQ(f->starts.load(), 1);
}

/// @brief it should join a repeated pinned start of the same config, as the Console
/// sends, to the running start.
TEST_F(TaskManagerTest, RepeatedPinnedStartJoinsTheRunningStart) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    auto *f = factory.get();
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    const auto send_pinned = [&](const std::string &key) {
        send_pinned_start(client, task, key);
    };
    send_pinned(unique_key("start-cmd"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" && s.details.cmd == unique_key("start-cmd");
    });
    send_pinned(unique_key("start-2"));
    const auto ack = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-2");
        }
    );
    EXPECT_EQ(ack.message, "Starting task");
    f->release_all();
    std::set<std::string> answered;
    WAIT_FOR_TASK_STATUS(streamer, task, [&](const synnax::task::Status &s) {
        if (s.message == "started") answered.insert(s.details.cmd);
        return answered.size() == 2;
    });
    EXPECT_EQ(f->starts.load(), 1);
}

/// @brief it should run a joined start as its own command when the start that it
/// joined ends with no final status.
TEST_F(TaskManagerTest, JoinedStartRunsAloneWhenItsStartGivesNoAnswer) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    factory->silent = true;
    auto *f = factory.get();
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    // The configure runs after "Starting task", and the task counts a start only when
    // the start runs.
    ASSERT_EVENTUALLY_EQ(f->starts.load(), 1);
    send_start(client, task, unique_key("start-2"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("start-2");
    });
    EXPECT_EQ(f->starts.load(), 1);
    f->release_all();
    ASSERT_EVENTUALLY_EQ(f->starts.load(), 2);
}

/// @brief it should cancel a running start when the task manager stops, so that its
/// worker does not wait out the shutdown timeout.
TEST_F(TaskManagerTest, ManagerStopCancelsARunningStart) {
    start_manager(
        std::make_unique<SlowStartTaskFactory>(),
        {.shutdown_timeout = 10 * x::telem::SECOND}
    );
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" && s.details.cmd == unique_key("start-cmd");
    });
    const auto stopping = x::telem::Timestamp::now();
    manager->stop();
    thread.join();
    EXPECT_LT(x::telem::Timestamp::now() - stopping, 5 * x::telem::SECOND);
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) {
            return s.details.cmd == unique_key("start-cmd") &&
                   s.variant != synnax::status::VARIANT_LOADING;
        }
    );
    EXPECT_EQ(s.message, "start cancelled");
}

/// @brief it should fail a start that ends with no final status when the task manager
/// stops, and each start that joined it, without running the joined start again.
TEST_F(TaskManagerTest, ManagerStopFailsASilentStartAndItsJoin) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    factory->silent = true;
    auto *f = factory.get();
    start_manager(std::move(factory), {.shutdown_timeout = 10 * x::telem::SECOND});
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" && s.details.cmd == unique_key("start-cmd");
    });
    send_start(client, task, unique_key("start-2"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("start-2");
    });
    const auto stopping = x::telem::Timestamp::now();
    manager->stop();
    thread.join();
    EXPECT_LT(x::telem::Timestamp::now() - stopping, 5 * x::telem::SECOND);
    EXPECT_EQ(f->starts.load(), 1);
    std::unordered_map<std::string, synnax::task::Status> finals;
    WAIT_FOR_TASK_STATUS(streamer, task, [&](const synnax::task::Status &s) {
        if (s.variant != synnax::status::VARIANT_LOADING) finals[s.details.cmd] = s;
        return finals.contains(unique_key("start-cmd")) &&
               finals.contains(unique_key("start-2"));
    });
    for (const auto &key: {unique_key("start-cmd"), unique_key("start-2")}) {
        EXPECT_EQ(finals[key].variant, synnax::status::VARIANT_ERROR);
        EXPECT_EQ(finals[key].message, "Failed to start task");
    }
}

/// @brief it should answer a start that a stop cancelled, and each start that joined
/// it, once, when the start ends with no final status. A late answer from the task
/// answers nothing.
TEST_F(TaskManagerTest, StopAnswersASilentStartAndItsJoinOnce) {
    auto factory = std::make_unique<SlowStartTaskFactory>();
    factory->silent = true;
    auto *f = factory.get();
    start_manager(std::move(factory), {.poll_interval = 100 * x::telem::MILLISECOND});
    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.message == "Starting task" && s.details.cmd == unique_key("start-cmd");
    });
    send_start(client, task, unique_key("start-2"));
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.cmd == unique_key("start-2");
    });
    send_stop(client, task);
    std::unordered_map<std::string, synnax::task::Status> finals;
    WAIT_FOR_TASK_STATUS(streamer, task, [&](const synnax::task::Status &s) {
        if (s.variant != synnax::status::VARIANT_LOADING) finals[s.details.cmd] = s;
        return finals.contains(unique_key("start-cmd")) &&
               finals.contains(unique_key("start-2")) &&
               finals.contains(unique_key("stop-cmd"));
    });
    for (const auto &key: {unique_key("start-cmd"), unique_key("start-2")}) {
        EXPECT_EQ(finals[key].variant, synnax::status::VARIANT_SUCCESS);
        EXPECT_EQ(finals[key].message, "Stopped task");
        EXPECT_EQ(
            finals[key].description,
            "A stop ended the start before it finished."
        );
        EXPECT_EQ(finals[key].details.config_hash, task.config_hash);
    }
    EXPECT_EQ(finals[unique_key("stop-cmd")].message, "stopped");
    EXPECT_EQ(f->starts.load(), 1);
    synnax::task::Status late{
        .variant = synnax::status::VARIANT_SUCCESS,
        .message = "started late",
        .details = {.cmd = unique_key("start-cmd"), .config_hash = task.config_hash},
        .owner = synnax::task::resource_id(task.key),
    };
    f->ctx->set_status(late);
    const auto s = WAIT_FOR_TASK_STATUS(
        streamer,
        task,
        [](const synnax::task::Status &s) { return s.message == "started late"; }
    );
    EXPECT_EQ(s.details.cmd, "");
}

/// @brief it should run the commands for a task in the order they arrive.
TEST_F(TaskManagerTest, CommandFIFO) {
    auto *f = start_manager_with<TrackingTaskFactory>();

    auto cmd_ch = ASSERT_NIL_P(client->channels.retrieve("sy_task_cmd"));
    auto writer = ASSERT_NIL_P(client->telem.open_writer(
        {.channels = {cmd_ch.key}, .start = x::telem::Timestamp::now()}
    ));

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("c0"));
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return !f->task_states.empty();
        },
        [] { return "task not created"; }
    );

    for (const auto &k:
         {unique_key("c1"),
          unique_key("c2"),
          unique_key("c3"),
          unique_key("c4"),
          unique_key("c5")}) {
        auto cmd = synnax::task::Command{.task = task.key, .type = "test", .key = k};
        ASSERT_NIL(
            writer.write(x::telem::Frame(cmd_ch.key, x::telem::Series(cmd.to_json())))
        );
    }
    ASSERT_NIL(writer.close());

    const std::vector<std::string> expected = {
        unique_key("c0"),
        unique_key("c1"),
        unique_key("c2"),
        unique_key("c3"),
        unique_key("c4"),
        unique_key("c5")
    };
    auto state = f->task_states[0];
    ASSERT_EVENTUALLY_GE(state->exec_count.load(), 6);
    std::lock_guard lock(state->cmd_order_mu);
    ASSERT_EQ(state->cmd_order, expected);
}

/// @brief it should stop the old instance before it deploys a changed config.
TEST_F(TaskManagerTest, ReconfigureStopsOld) {
    auto *f = start_manager_with<TrackingTaskFactory>();

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("s1"));

    std::shared_ptr<TrackingTaskState> first_state;
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            if (f->task_states.empty()) return false;
            first_state = f->task_states[0];
            return true;
        },
        [] { return "first not created"; },
    );

    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 2})}
    );
    send_start(client, task, unique_key("s2"));

    ASSERT_EVENTUALLY_TRUE(first_state->stopped.load());
    ASSERT_TRUE(first_state->stop_will_reconfigure.load());

    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() >= 2;
        },
        [] { return "second not created"; }
    );
}

class DestructorTrackingTask final : public Task {
public:
    synnax::task::Task sy_task;
    std::atomic<bool> *destroyed;
    std::atomic<bool> stopped{false};

    DestructorTrackingTask(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        std::atomic<bool> *destroyed
    ):
        sy_task(task), destroyed(destroyed) {
        synnax::task::Status status{
            .variant = synnax::status::VARIANT_SUCCESS,
            .message = "configured",
            .owner = synnax::task::resource_id(task.key),
        };
        ctx->set_status(status);
    }

    ~DestructorTrackingTask() override {
        if (destroyed != nullptr) *destroyed = true;
    }

    [[nodiscard]] std::string name() const override { return "destructor_tracking"; }

    void exec(synnax::task::Command &, x::breaker::Breaker &) override {}

    void stop(bool) override { stopped = true; }
};

class DestructorTrackingFactory final : public Factory {
public:
    std::atomic<bool> first_destroyed{false};
    std::atomic<bool> second_destroyed{false};
    std::atomic<int> configure_count{0};

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        int count = configure_count.fetch_add(1);
        std::atomic<bool> *destroyed = (count == 0) ? &first_destroyed
                                                    : &second_destroyed;
        return {std::make_unique<DestructorTrackingTask>(ctx, task, destroyed), true};
    }
};

/// @brief it should destroy the old instance when it deploys a changed config.
TEST_F(TaskManagerTest, ReconfigureCallsDestructor) {
    auto *f = start_manager_with<DestructorTrackingFactory>();

    synnax::task::Task task;
    ASSERT_NO_FATAL_FAILURE(create_task(task, rack));
    send_start(client, task, unique_key("s1"));

    WAIT_FOR_TASK_STATUS(streamer, task, [](auto &s) {
        return s.message == "configured";
    });

    ASSERT_EQ(f->configure_count.load(), 1);
    ASSERT_FALSE(f->first_destroyed.load());

    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"config", "rate"}, .value = 2})}
    );
    send_start(client, task, unique_key("s2"));

    ASSERT_EVENTUALLY_GE(f->configure_count.load(), 2);

    ASSERT_EVENTUALLY_TRUE(f->first_destroyed.load());

    ASSERT_FALSE(f->second_destroyed.load());
}

class ShutdownTest : public testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client;
    synnax::rack::Rack rack;
    std::unique_ptr<Manager> manager;
    std::thread thread;

    void SetUp() override {
        client = std::make_shared<synnax::Synnax>(new_test_client());
        rack = ASSERT_NIL_P(client->racks.create("shutdown_rack"));
    }

    /// @brief creates the manager on factory and runs it, waiting up to 5 seconds for
    /// it to start.
    void
    start_manager(std::unique_ptr<Factory> factory, const ManagerConfig &cfg = {}) {
        manager = std::make_unique<Manager>(
            rack,
            client,
            std::move(factory),
            std::pair{
                ::driver::outbox::testutil::open(client->statuses),
                x::errors::NIL
            },
            cfg
        );
        auto started = std::make_shared<std::promise<void>>();
        thread = std::thread([this, started] {
            manager->run([started] { started->set_value(); });
        });
        started->get_future().wait_for((5 * x::telem::SECOND).chrono());
    }

    void TearDown() override {
        if (!manager) return;
        manager->stop();
        if (thread.joinable()) thread.join();
        manager->close();
        // A detached worker that is still running uses the manager, so the manager
        // must outlive it.
        x::defer::defer keep([this] {
            if (manager->detached_worker_running()) {
                [[maybe_unused]] const auto *const leaked = manager.release();
            }
        });
        // Each test releases its stuck task when it ends, so a detached worker returns.
        ASSERT_EVENTUALLY_FALSE(manager->detached_worker_running());
    }
};

/// @brief it should shut down while a task deploy is blocked.
TEST_F(ShutdownTest, DuringConfiguration) {
    auto factory = std::make_unique<BlockingTaskFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->release(); });
    start_manager(std::move(factory));

    auto task = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("t"),
        .type = ALT_SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(task));
    send_start(client, task);
    EVENTUALLY([&] { return f->started.load(); }, [] { return "not started"; });

    manager->stop();
    f->release();

    auto join = std::async(std::launch::async, [&] { thread.join(); });
    ASSERT_EQ(
        join.wait_for((5 * x::telem::SECOND).chrono()),
        std::future_status::ready
    );
}

/// @brief it should shut down with queued operations and detach no worker.
TEST_F(ShutdownTest, WithPendingOps) {
    auto factory = std::make_unique<BlockingTaskFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->release(); });
    start_manager(std::move(factory));

    for (int i = 0; i < 3; i++) {
        auto task = synnax::task::Task{
            .rack = rack.key,
            .name = make_unique_channel_name("t" + std::to_string(i)),
            .type = ALT_SYNTHETIC_TASK_TYPE,
        };
        ASSERT_NIL(rack.tasks.create(task));
        send_start(client, task, unique_key("s" + std::to_string(i)));
    }
    std::this_thread::sleep_for((50 * x::telem::MILLISECOND).chrono());

    manager->stop();
    f->release();

    auto join = std::async(std::launch::async, [&] { thread.join(); });
    ASSERT_EQ(
        join.wait_for((5 * x::telem::SECOND).chrono()),
        std::future_status::ready
    );
    EXPECT_FALSE(manager->detached_worker_running());
}

/// @brief Task that blocks forever on stop() - used to test shutdown timeout.
class BlockingStopTask final : public Task {
    std::atomic<bool> &stop_called;
    std::atomic<bool> &release;
    std::condition_variable &cv;
    std::mutex &mu;

public:
    BlockingStopTask(
        std::atomic<bool> &stop_called,
        std::atomic<bool> &release,
        std::condition_variable &cv,
        std::mutex &mu
    ):
        stop_called(stop_called), release(release), cv(cv), mu(mu) {}

    [[nodiscard]] std::string name() const override { return "blocking_stop"; }
    void exec(synnax::task::Command &, x::breaker::Breaker &) override {}

    void stop(bool) override {
        stop_called = true;
        std::unique_lock lock(mu);
        cv.wait(lock, [&] { return release.load(); });
    }
};

class BlockingStopFactory final : public Factory {
public:
    std::atomic<bool> stop_called{false};
    std::atomic<bool> release{false};
    std::condition_variable cv;
    std::mutex mu;

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type == SYNTHETIC_TASK_TYPE)
            return {
                std::make_unique<BlockingStopTask>(stop_called, release, cv, mu),
                true
            };
        return {nullptr, false};
    }

    void release_all() {
        release = true;
        cv.notify_all();
    }
};

/// @brief it should detach a worker whose task stop blocks past the shutdown timeout.
TEST_F(ShutdownTest, TimeoutDetachesStuckWorkers) {
    auto factory = std::make_unique<BlockingStopFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->release_all(); });
    // Very short shutdown timeout (500ms) for fast test
    start_manager(
        std::move(factory),
        {.op_timeout = 60 * x::telem::SECOND,
         .poll_interval = 1 * x::telem::SECOND,
         .shutdown_timeout = 500 * x::telem::MILLISECOND}
    );

    auto task = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("t"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(task));
    send_start(client, task);
    std::this_thread::sleep_for((100 * x::telem::MILLISECOND).chrono());

    manager->stop();

    // Manager should shut down within ~1s even though stop() blocks forever
    auto join = std::async(std::launch::async, [&] { thread.join(); });
    ASSERT_EQ(
        join.wait_for((3 * x::telem::SECOND).chrono()),
        std::future_status::ready
    );
    EXPECT_TRUE(manager->detached_worker_running());
}

/// @brief Task that takes a fixed time to stop - used to test parallel stopping.
class SlowStopTask final : public Task {
    x::telem::TimeSpan stop_duration;
    std::atomic<bool> &stopped;

public:
    SlowStopTask(x::telem::TimeSpan duration, std::atomic<bool> &stopped):
        stop_duration(duration), stopped(stopped) {}

    [[nodiscard]] std::string name() const override { return "slow_stop"; }
    void exec(synnax::task::Command &, x::breaker::Breaker &) override {}

    void stop(bool) override {
        std::this_thread::sleep_for(stop_duration.chrono());
        stopped = true;
    }
};

class SlowStopFactory final : public Factory {
public:
    std::vector<std::atomic<bool> *> stopped_flags;
    std::mutex mu;
    x::telem::TimeSpan stop_duration;

    explicit SlowStopFactory(x::telem::TimeSpan duration): stop_duration(duration) {}

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type == SYNTHETIC_TASK_TYPE) {
            auto *flag = new std::atomic<bool>(false);
            std::lock_guard lock(mu);
            stopped_flags.push_back(flag);
            return {std::make_unique<SlowStopTask>(stop_duration, *flag), true};
        }
        return {nullptr, false};
    }

    ~SlowStopFactory() override {
        for (auto *f: stopped_flags)
            delete f;
    }
};

/// @brief it should stop tasks in parallel on shutdown.
TEST_F(ShutdownTest, ParallelTaskStop) {
    // Each task takes 200ms to stop
    auto factory = std::make_unique<SlowStopFactory>(200 * x::telem::MILLISECOND);
    start_manager(std::move(factory));

    // Create 4 tasks that each take 200ms to stop
    for (int i = 0; i < 4; i++) {
        auto task = synnax::task::Task{
            .rack = rack.key,
            .name = make_unique_channel_name("t" + std::to_string(i)),
            .type = SYNTHETIC_TASK_TYPE,
        };
        ASSERT_NIL(rack.tasks.create(task));
        send_start(client, task, unique_key("s" + std::to_string(i)));
    }
    std::this_thread::sleep_for((200 * x::telem::MILLISECOND).chrono());

    auto before = x::telem::Timestamp::now();
    manager->stop();
    thread.join();
    auto elapsed = x::telem::Timestamp::now() - before;

    // With parallel stopping, 4 tasks × 200ms should take ~200-400ms, not 800ms
    // Allow some overhead but it should definitely be under 700ms
    ASSERT_LT(elapsed.milliseconds(), 700);
}

/// @brief builds tasks whose stop waits until the stop of each task has begun.
class JointStopFactory final : public Factory {
    class Instance final : public Task {
        JointStopFactory &factory;

    public:
        explicit Instance(JointStopFactory &factory): factory(factory) {}

        [[nodiscard]] std::string name() const override { return "joint_stop"; }
        void exec(synnax::task::Command &, x::breaker::Breaker &) override {}

        void stop(bool) override {
            std::unique_lock lock(this->factory.mu);
            this->factory.stopping++;
            this->factory.cv.notify_all();
            this->factory.cv.wait_for(lock, std::chrono::seconds(5), [this] {
                return this->factory.stopping >= this->factory.tasks;
            });
        }
    };

public:
    const int tasks;
    std::atomic<int> configures{0};
    std::mutex mu;
    std::condition_variable cv;
    int stopping = 0;

    explicit JointStopFactory(const int tasks): tasks(tasks) {}

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        ++this->configures;
        return {std::make_unique<Instance>(*this), true};
    }
};

/// @brief it should begin the stop of each task at once when it has more tasks than
/// workers.
TEST_F(ShutdownTest, StopsMoreTasksThanWorkersAtOnce) {
    constexpr int TASKS = 6;
    for (int i = 0; i < TASKS; i++) {
        auto task = synnax::task::Task{
            .rack = rack.key,
            .name = make_unique_channel_name("t" + std::to_string(i)),
            .type = SYNTHETIC_TASK_TYPE,
        };
        ASSERT_NIL(rack.tasks.create(task));
    }
    auto factory = std::make_unique<JointStopFactory>(TASKS);
    const auto *f = factory.get();
    manager = std::make_unique<Manager>(
        rack,
        client,
        std::move(factory),
        std::pair{::driver::outbox::testutil::open(client->statuses), x::errors::NIL},
        ManagerConfig{.worker_count = 2}
    );
    thread = std::thread([&] { manager->run(); });
    ASSERT_EVENTUALLY_EQ(f->configures.load(), TASKS);
    const auto before = x::telem::Timestamp::now();
    manager->stop();
    thread.join();
    EXPECT_LT(x::telem::Timestamp::now() - before, 5 * x::telem::SECOND);
}

/// @brief a manager whose Core calls end with the canceler that its stop cancels.
class StopCutTest : public ShutdownTest {
protected:
    const std::shared_ptr<freighter::Canceler>
        canceler = std::make_shared<freighter::Canceler>();
    CorePipe pipe{test_client_config().port};

    /// @returns a client that canceler cancels, through pipe when piped.
    [[nodiscard]] std::shared_ptr<synnax::Synnax>
    cancellable_client(const bool piped) const {
        auto conn = test_client_config();
        conn.canceler = this->canceler;
        if (piped) {
            conn.host = "127.0.0.1";
            conn.port = this->pipe.port;
        }
        return std::make_shared<synnax::Synnax>(conn);
    }

    /// @brief runs a manager until it serves.
    void run_manager(
        const synnax::rack::Rack &rack,
        const std::shared_ptr<synnax::Synnax> &client,
        std::unique_ptr<Factory> factory
    ) {
        this->manager = std::make_unique<Manager>(
            rack,
            client,
            std::move(factory),
            std::pair{
                ::driver::outbox::testutil::open(this->client->statuses),
                x::errors::NIL
            }
        );
        std::promise<void> started;
        auto served = started.get_future();
        this->thread = std::thread([this, started = std::move(started)]() mutable {
            this->manager->run([&] { started.set_value(); });
        });
        ASSERT_EQ(served.wait_for(std::chrono::seconds(10)), std::future_status::ready);
    }

    /// @brief starts a new task, stops the manager once a call of the start waits for
    /// the Core, and expects the start to be answered as stopped.
    void expect_stopped_start(const std::function<void()> &before_start = [] {}) {
        auto task = synnax::task::Task{
            .rack = this->rack.key,
            .name = make_unique_channel_name("cut"),
            .type = SYNTHETIC_TASK_TYPE,
        };
        const auto set_ch = ASSERT_NIL_P(
            this->client->channels.retrieve(synnax::task::SET_CHANNEL)
        );
        auto sets = ASSERT_NIL_P(
            this->client->telem.open_streamer({.channels = {set_ch.key}})
        );
        ASSERT_NIL(this->rack.tasks.create(task));
        // The Driver answers a cut start only for a task that it knows is on its rack,
        // and the Core can send the set of a task after its create returns. Every
        // streamer gets the frames in one order, so the start reaches the Driver after
        // the set.
        const auto set = read_until(
            sets,
            [&](const x::telem::Frame &frame) {
                return std::ranges::any_of(
                    frame.series->at(0).strings(),
                    [&](const std::string &meta) {
                        return x::json::Parser(meta).field<synnax::task::Key>("key") ==
                               task.key;
                    }
                );
            },
            x::testutil::DEFAULT_TIMEOUT
        );
        ASSERT_NIL(sets.close());
        ASSERT_TRUE(set) << "The Core sent no set of task " << task.key;
        before_start();
        send_start(this->client, task);
        ASSERT_EVENTUALLY_GE(this->pipe.lost(), 1);
        this->manager->stop(this->canceler);
        EXPECT_TRUE(this->canceler->is_cancelled());
        auto join = std::async(std::launch::async, [&] { this->thread.join(); });
        ASSERT_EQ(join.wait_for(std::chrono::seconds(5)), std::future_status::ready);
        this->manager->finish_statuses(this->client->statuses);
        const auto tasks = ASSERT_NIL_P(this->rack.tasks.retrieve(
            synnax::task::Where{},
            synnax::task::RetrieveOptions{.include_status = true}
        ));
        ASSERT_EQ(tasks.size(), 1);
        const auto &status = tasks[0].status;
        ASSERT_TRUE(status.has_value());
        EXPECT_EQ(status.value().message, "Failed to start task");
        EXPECT_EQ(
            status.value().description,
            "The Driver stopped while the task was starting. Start the task again."
        );
    }
};

/// @brief it should answer a start as stopped when the stop cuts the read of its task.
TEST_F(StopCutTest, AnswersAStartWhoseTaskReadItCut) {
    const auto piped = cancellable_client(true);
    auto piped_rack = rack;
    piped_rack.tasks = ASSERT_NIL_P(piped->racks.retrieve(rack.key)).tasks;
    ASSERT_NO_FATAL_FAILURE(run_manager(
        piped_rack,
        cancellable_client(false),
        std::make_unique<QuietEchoTaskFactory>()
    ));
    expect_stopped_start([this] { pipe.stall(); });
}

/// @brief stalls the Core connection as it configures a task, so the check of the
/// config that follows waits.
class StallAtConfigureFactory final : public Factory {
    CorePipe &pipe;

public:
    explicit StallAtConfigureFactory(CorePipe &pipe): pipe(pipe) {}

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        this->pipe.stall();
        return {std::make_unique<MockEchoTask>(ctx, task, true), true};
    }
};

/// @brief it should answer a start as stopped when the stop cuts the check of the
/// config that its deploy built.
TEST_F(StopCutTest, AnswersAStartWhoseConfigCheckItCut) {
    ASSERT_NO_FATAL_FAILURE(run_manager(
        rack,
        cancellable_client(true),
        std::make_unique<StallAtConfigureFactory>(pipe)
    ));
    expect_stopped_start();
}

/// @brief holds its first configure until released, and the boot until the second one,
/// and records whether the operation of each configure still runs.
class LateClaimFactory final : public Factory {
public:
    std::promise<void> release;
    std::promise<void> second;
    std::atomic<int> configures{0};
    std::array<std::atomic<bool>, 2> running{true, true};

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &,
        const synnax::rack::Rack &,
        x::breaker::Breaker &
    ) override {
        this->second.get_future().wait_for(std::chrono::seconds(5));
        return {};
    }

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &,
        const synnax::task::Task &,
        const std::string &,
        x::breaker::Breaker &token
    ) override {
        const int i = this->configures++;
        if (i == 0) this->release.get_future().wait_for(std::chrono::seconds(5));
        this->running.at(i) = token.running();
        if (i == 1) this->second.set_value();
        return {nullptr, true};
    }
};

/// @brief it should cancel an operation that a worker claims after the stop.
TEST_F(ShutdownTest, CancelsAnOperationClaimedAfterTheStop) {
    for (const auto *const name: {"first", "second"}) {
        auto task = synnax::task::Task{
            .rack = rack.key,
            .name = make_unique_channel_name(name),
            .type = SYNTHETIC_TASK_TYPE,
        };
        ASSERT_NIL(rack.tasks.create(task));
    }
    auto factory = std::make_unique<LateClaimFactory>();
    auto *f = factory.get();
    manager = std::make_unique<Manager>(
        rack,
        client,
        std::move(factory),
        std::pair{::driver::outbox::testutil::open(client->statuses), x::errors::NIL},
        ManagerConfig{.worker_count = 1}
    );
    thread = std::thread([&] { manager->run(); });
    ASSERT_EVENTUALLY_EQ(f->configures.load(), 1);
    manager->stop();
    f->release.set_value();
    thread.join();
    ASSERT_EQ(f->configures.load(), 2);
    EXPECT_FALSE(f->running[1].load());
}

/// @brief Factory where configure_task blocks forever, simulating a stuck hardware
/// call. This does NOT respond to breaker.stop() or cv.notify_all() - it only unblocks
/// when explicitly released. This tests that stop_workers() properly detaches stuck
/// workers.
class StuckWorkerFactory final : public Factory {
public:
    std::atomic<bool> configure_started{false};
    std::atomic<bool> release{false};
    std::condition_variable cv;
    std::mutex mu;

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type == SYNTHETIC_TASK_TYPE) {
            configure_started = true;
            std::unique_lock lock(mu);
            cv.wait(lock, [&] { return release.load(); });
            return {nullptr, true};
        }
        return {nullptr, false};
    }

    void release_all() {
        release = true;
        cv.notify_all();
    }
};

/// @brief it should shut down soon after the shutdown timeout while a deploy is stuck.
TEST_F(ShutdownTest, StuckWorkerDetach) {
    auto factory = std::make_unique<StuckWorkerFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->release_all(); });
    start_manager(
        std::move(factory),
        {.op_timeout = 60 * x::telem::SECOND,
         .poll_interval = 1 * x::telem::SECOND,
         .shutdown_timeout = 500 * x::telem::MILLISECOND}
    );

    auto task = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("t"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(task));
    send_start(client, task);

    EVENTUALLY(
        [&] { return f->configure_started.load(); },
        [] { return "configure not started"; }
    );

    auto before = x::telem::Timestamp::now();
    manager->stop();
    thread.join();
    auto elapsed = x::telem::Timestamp::now() - before;

    // Should shut down within ~1s (500ms timeout + overhead), not hang forever
    ASSERT_LT(elapsed.milliseconds(), 2000);
}

/// @brief builds tasks whose delete teardown blocks until released, and tasks that
/// record their shutdown.
class GatedDeleteFactory final : public Factory {
    class Instance final : public Task {
        GatedDeleteFactory &factory;
        const bool gated;

    public:
        Instance(GatedDeleteFactory &factory, const bool gated):
            factory(factory), gated(gated) {}

        void stop(const bool will_reconfigure) override {
            if (!this->gated) {
                if (!will_reconfigure) this->factory.shut_down = true;
                return;
            }
            this->factory.deleting = true;
            std::unique_lock lock{this->factory.mu};
            this->factory.cv.wait(lock, [this] { return this->factory.released; });
        }
    };

public:
    std::atomic<int> built{0};
    std::atomic<bool> deleting{false};
    std::atomic<bool> shut_down{false};
    std::mutex mu;
    std::condition_variable cv;
    bool released = false;

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &,
        const synnax::task::Task &task,
        const std::string &,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE && task.type != ALT_SYNTHETIC_TASK_TYPE)
            return {nullptr, false};
        ++this->built;
        return {
            std::make_unique<Instance>(*this, task.type == SYNTHETIC_TASK_TYPE),
            true
        };
    }

    void release() {
        {
            std::lock_guard lock{this->mu};
            this->released = true;
        }
        this->cv.notify_all();
    }
};

/// @brief it should not wait out the shutdown timeout for a task deleted while the
/// Driver shuts down.
TEST_F(ShutdownTest, DeleteDuringShutdownDoesNotWaitOutTheTimeout) {
    auto factory = std::make_unique<GatedDeleteFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->release(); });
    manager = std::make_unique<Manager>(
        rack,
        client,
        std::move(factory),
        std::pair{::driver::outbox::testutil::open(client->statuses), x::errors::NIL},
        ManagerConfig{.shutdown_timeout = 10 * x::telem::SECOND}
    );
    std::promise<void> started;
    thread = std::thread([&] { manager->run([&] { started.set_value(); }); });
    ASSERT_EQ(
        started.get_future().wait_for((5 * x::telem::SECOND).chrono()),
        std::future_status::ready
    );
    auto deleted = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("deleted"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(deleted));
    auto kept = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("kept"),
        .type = ALT_SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(kept));
    send_start(client, deleted);
    send_start(client, kept);
    ASSERT_EVENTUALLY_EQ(f->built.load(), 2);
    ASSERT_NIL(rack.tasks.del(deleted.key));
    ASSERT_EVENTUALLY_TRUE(f->deleting.load());
    manager->stop();
    // The shutdown of the kept task shows that the shutdown of each task is queued.
    ASSERT_EVENTUALLY_TRUE(f->shut_down.load());
    const auto before = x::telem::Timestamp::now();
    f->release();
    thread.join();
    EXPECT_LT((x::telem::Timestamp::now() - before).milliseconds(), 3000);
}

class ContextCaptureFactory final : public Factory {
public:
    std::shared_ptr<Context> captured_ctx;

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) override {
        if (task.type != SYNTHETIC_TASK_TYPE) return {nullptr, false};
        this->captured_ctx = ctx;
        return {std::make_unique<MockEchoTask>(ctx, task), true};
    }

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &ctx,
        const synnax::rack::Rack &,
        x::breaker::Breaker &
    ) override {
        this->captured_ctx = ctx;
        return {};
    }
};

/// @brief it should give tasks the rack's new name after the rack is renamed.
TEST_F(TaskManagerTest, RackRenameUpdatesContext) {
    auto *f = start_manager_with<ContextCaptureFactory>();
    ASSERT_NE(f->captured_ctx, nullptr);
    ASSERT_EQ(f->captured_ctx->rack_name(), "test_rack");
    ASSERT_NIL(client->racks.dispatch(
        rack.key,
        {synnax::rack::set({.path = {"name"}, .value = "renamed_rack"})}
    ));
    ASSERT_EVENTUALLY_EQ(f->captured_ctx->rack_name(), "renamed_rack");
}

/// @brief it should keep the control states in the task context current as control
/// transfers on the Core.
TEST_F(TaskManagerTest, ControlStateUpdatesPropagate) {
    auto f = std::make_unique<ContextCaptureFactory>();
    auto *factory_ptr = f.get();
    start_manager(std::move(f));

    auto task = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("capture_task"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(task));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.running;
    });

    auto states = factory_ptr->captured_ctx->control_states();
    ASSERT_NE(states, nullptr);

    auto data_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("ctrl_test_data"),
        x::telem::FLOAT32_T
    ));

    const x::control::Subject other_sub{"other", "other-1"};
    auto writer = ASSERT_NIL_P(client->telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = {data_ch.key},
            .start = x::telem::Timestamp::now(),
            .authorities = {200},
            .subject = {.name = "test_writer"},
            .time_groups = {{data_ch.key}},
        }
    ));

    EVENTUALLY(
        [&]() { return !states->is_authorized(data_ch.key, other_sub); },
        [&]() {
            return "control state did not propagate: expected test_writer "
                   "to hold authority on channel";
        }
    );
    ASSERT_TRUE(states->is_authorized(data_ch.key, {.key = writer.subject_key()}));

    ASSERT_NIL(writer.close());
}

/// @brief it should give the task context the control states that writers held before
/// the manager started.
TEST_F(TaskManagerTest, RetrievesInitialControlStateOnStart) {
    auto data_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("initial_state_data"),
        x::telem::FLOAT32_T
    ));

    const x::control::Subject other_sub{"other", "other-2"};
    // Opened before the manager starts, so the transfer never crosses the stream and
    // only the initial retrieve can put it in the mirror.
    auto writer = ASSERT_NIL_P(client->telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = {data_ch.key},
            .start = x::telem::Timestamp::now(),
            .authorities = {200},
            .subject = {.name = "initial_writer"},
            .time_groups = {{data_ch.key}},
        }
    ));

    auto f = std::make_unique<ContextCaptureFactory>();
    auto *factory_ptr = f.get();
    start_manager(std::move(f));

    auto task = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("initial_state_capture_task"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(task));
    send_start(client, task);
    WAIT_FOR_TASK_STATUS(streamer, task, [](const synnax::task::Status &s) {
        return s.details.running;
    });

    auto states = factory_ptr->captured_ctx->control_states();
    ASSERT_NE(states, nullptr);
    ASSERT_FALSE(states->is_authorized(data_ch.key, other_sub));
    ASSERT_TRUE(states->is_authorized(data_ch.key, {.key = writer.subject_key()}));

    ASSERT_NIL(writer.close());
}

using SynnaxContextTest = TaskManagerTest;

/// @brief opens a context for rack with an outbox on the statuses of client.
std::shared_ptr<SynnaxContext> open_context(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::rack::Rack &rack
) {
    return std::make_shared<SynnaxContext>(
        client,
        std::make_shared<StatusCache>(client->statuses),
        std::make_shared<DeviceStatusCache>(client, rack.key),
        std::pair{::driver::outbox::testutil::open(client->statuses), x::errors::NIL},
        nullptr,
        nullptr,
        rack.key
    );
}

/// @brief it should give tasks the outbox it was built with.
TEST_F(SynnaxContextTest, ReturnsInjectedOutbox) {
    const auto outbox = ::driver::outbox::testutil::open(client->statuses);
    const auto ctx = std::make_shared<SynnaxContext>(
        client,
        std::make_shared<StatusCache>(client->statuses),
        std::make_shared<DeviceStatusCache>(client, rack.key),
        std::pair{outbox, x::errors::NIL}
    );
    ASSERT_EQ(ASSERT_NIL_P(ctx->outbox()), outbox);
}

/// @brief it should give tasks the error that kept the outbox from opening.
TEST_F(SynnaxContextTest, ReturnsOutboxError) {
    const auto ctx = std::make_shared<SynnaxContext>(
        client,
        std::make_shared<StatusCache>(client->statuses),
        std::make_shared<DeviceStatusCache>(client, rack.key),
        std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error>{
            nullptr,
            ::driver::outbox::CORRUPT
        }
    );
    ASSERT_OCCURRED_AS_P(ctx->outbox(), ::driver::outbox::CORRUPT);
}

/// @brief it should send the latest status of each task again, with no command key.
TEST_F(SynnaxContextTest, ResendsLatestStatuses) {
    const auto ctx = open_context(client, rack);
    auto running = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("running"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    auto failed = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("failed"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(running));
    ASSERT_NIL(rack.tasks.create(failed));
    synnax::task::Status configured{
        .variant = synnax::status::VARIANT_SUCCESS,
        .message = "Task configured",
        .owner = synnax::task::resource_id(running.key),
    };
    ctx->set_status(configured);
    synnax::task::Status started{
        .variant = synnax::status::VARIANT_SUCCESS,
        .message = "Task started",
        .details = {.running = true, .cmd = unique_key("start-cmd")},
        .owner = synnax::task::resource_id(running.key),
    };
    ctx->set_status(started);
    synnax::task::Status error{
        .variant = synnax::status::VARIANT_ERROR,
        .message = "Failed to start task",
        .details = {.cmd = unique_key("start-cmd")},
        .owner = synnax::task::resource_id(failed.key),
    };
    ctx->set_status(error);

    const auto since = x::telem::Timestamp::now();
    ASSERT_NIL(ctx->resend_statuses());
    auto statuses = read_statuses_since(since, [](const auto &s) {
        return s.size() == 2;
    });
    const auto &resent_running = statuses.at(synnax::task::resource_id(running.key));
    EXPECT_EQ(resent_running.message, "Task started");
    EXPECT_TRUE(resent_running.details.running);
    EXPECT_EQ(resent_running.details.cmd, NO_COMMAND);
    const auto &resent_failed = statuses.at(synnax::task::resource_id(failed.key));
    EXPECT_EQ(resent_failed.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(resent_failed.message, "Failed to start task");
    EXPECT_EQ(resent_failed.details.cmd, NO_COMMAND);
}

/// @returns a status of server with message, which says whether the Driver reaches
/// server.
synnax::status::Status<x::json::json> server_status(
    const synnax::tcp::server::Server &server,
    const std::string &message,
    const bool connected
) {
    return synnax::status::Status<x::json::json>{
        .name = server.name,
        .variant = connected ? synnax::status::VARIANT_SUCCESS
                             : synnax::status::VARIANT_WARNING,
        .message = message,
        .time = x::telem::Timestamp::now(),
        .details = {{"connected", connected}},
        .owner = synnax::tcp::server::resource_id(server.key),
    };
}

/// @returns a TCP server on rack that it creates, whose name starts with name.
synnax::tcp::server::Server create_server(
    const synnax::Synnax &client,
    const synnax::rack::Key rack,
    const std::string &name
) {
    synnax::tcp::server::Server server{
        .rack = rack,
        .name = make_unique_name(name),
        .address = {.host = "127.0.0.1", .port = 9},
    };
    EXPECT_NIL(client.tcp.servers.create(server));
    return server;
}

/// @brief it should write the latest status of each device again, a released device's
/// included, over the status that the Core set while the Driver was gone.
TEST_F(SynnaxContextTest, ResendsDeviceStatuses) {
    const auto ctx = open_context(client, rack);
    std::vector<synnax::tcp::server::Server> servers;
    for (const auto *name: {"held", "released"})
        servers.push_back(create_server(*client, rack.key, name));
    ctx->set_device_status(server_status(servers[0], "Device connected", true));
    ctx->set_device_status(server_status(servers[1], "Device not connected", false));
    ASSERT_NIL(ctx->flush_device_statuses());
    for (const auto &server: servers) {
        auto lost = server_status(server, "Driver not running", false);
        ASSERT_NIL(client->statuses.set(lost));
    }
    ASSERT_NIL(ctx->resend_statuses());
    for (const auto &[key, message]:
         std::vector<std::pair<synnax::tcp::server::Key, std::string>>{
             {servers[0].key, "Device connected"},
             {servers[1].key, "Device not connected"},
         }) {
        const auto stored = ASSERT_NIL_P(
            client->tcp.servers.retrieve(key, {.include_status = true})
        );
        ASSERT_TRUE(stored.status.has_value());
        EXPECT_EQ(stored.status.value().message, message);
    }
}

/// @brief it should write the status of a device with the name and rack of the device.
TEST_F(SynnaxContextTest, WritesADeviceStatusWithItsNameAndRack) {
    const auto ctx = open_context(client, rack);
    const auto server = create_server(*client, rack.key, "typed");
    auto status = server_status(server, "Device connected", true);
    status.name = "stale";
    ctx->set_device_status(status);
    ASSERT_NIL(ctx->flush_device_statuses());
    const auto stored = ASSERT_NIL_P(
        client->tcp.servers.retrieve(server.key, {.include_status = true})
    );
    ASSERT_TRUE(stored.status.has_value());
    EXPECT_EQ(stored.status.value().message, "Device connected");
    EXPECT_EQ(stored.status.value().name, server.name);
    EXPECT_EQ(stored.status.value().details.rack, rack.key);
}

/// @brief it should write the status of a CAN bus with the name and rack of the bus.
TEST_F(SynnaxContextTest, WritesTheStatusOfACANBus) {
    const auto ctx = open_context(client, rack);
    synnax::can::bus::Bus bus{
        .rack = rack.key,
        .name = make_unique_name("engine"),
        .adapter = synnax::can::bus::SocketcanAdapter{.interface = "can0"},
    };
    ASSERT_NIL(client->can.buses.create(bus));
    const synnax::can::bus::Status status{
        .variant = synnax::status::VARIANT_ERROR,
        .message = "Bus off",
        .time = x::telem::Timestamp::now(),
        .details =
            {
                .bus = bus.key,
                .connected = true,
                .state = synnax::can::bus::STATE_BUS_OFF,
                .error_frames = 5,
            },
        .owner = synnax::can::bus::resource_id(bus.key),
    };
    ctx->set_device_status(
        synnax::status::Status<x::json::json>::parse(x::json::Parser(status.to_json()))
    );
    ASSERT_NIL(ctx->flush_device_statuses());
    const auto stored = ASSERT_NIL_P(
        client->can.buses.retrieve(bus.key, {.include_status = true})
    );
    ASSERT_TRUE(stored.status.has_value());
    EXPECT_EQ(stored.status.value().message, "Bus off");
    EXPECT_EQ(stored.status.value().name, bus.name);
    EXPECT_EQ(stored.status.value().details.rack, rack.key);
    EXPECT_EQ(stored.status.value().details.state, synnax::can::bus::STATE_BUS_OFF);
    EXPECT_EQ(stored.status.value().details.error_frames, 5);
}

/// @brief it should keep each device status that a task reports until cleared.
TEST(MockContextTest, KeepsDeviceStatuses) {
    MockContext ctx(nullptr);
    ctx.set_device_status(
        synnax::status::Status<x::json::json>{
            .message = "Server connected",
            .owner = synnax::resource::ID{.type = "tcp_server", .key = "feed"},
        }
    );
    const auto statuses = ctx.device_snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].message, "Server connected");
    ctx.clear();
    EXPECT_TRUE(ctx.device_snapshot().empty());
}

/// @brief it should not send the status of a task moved to another rack again.
TEST_F(TaskManagerTest, RackMoveDropsStatusFromResend) {
    auto *f = start_manager_with<ContextCaptureFactory>();
    auto kept = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("kept"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    auto moved = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("moved"),
        .type = ALT_SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(kept));
    ASSERT_NIL(rack.tasks.create(moved));
    send_start(client, kept);
    WAIT_FOR_TASK_STATUS(streamer, kept, [](const synnax::task::Status &s) {
        return s.details.running;
    });
    send_start(client, moved);
    WAIT_FOR_TASK_STATUS(streamer, moved, [](const synnax::task::Status &s) {
        return s.message == "Failed to configure task";
    });

    ASSERT_TRUE(f->captured_ctx->latest_status(moved.key).has_value());
    auto other = ASSERT_NIL_P(client->racks.create("move_target"));
    edit_task(
        client,
        moved,
        {synnax::task::set({.path = {"rack"}, .value = other.key})}
    );
    // The manager drops the status of a task once it handles the move.
    ASSERT_EVENTUALLY_FALSE(f->captured_ctx->latest_status(moved.key).has_value());

    const auto since = x::telem::Timestamp::now();
    ASSERT_NIL(f->captured_ctx->resend_statuses());
    const auto kept_owner = synnax::task::resource_id(kept.key);
    const auto statuses = read_statuses_since(since, [&](const auto &s) {
        return s.contains(kept_owner);
    });
    EXPECT_TRUE(statuses.at(kept_owner).details.running);
    EXPECT_FALSE(statuses.contains(synnax::task::resource_id(moved.key)));
    expect_no_driver_status(moved);
}

/// @brief A factory that blocks the configure of an alternate synthetic task until
/// released, then finds no integration for it.
class BlockingUnhandledFactory final : public Factory {
public:
    std::shared_ptr<Context> captured_ctx;
    std::atomic<bool> started{false};
    std::atomic<bool> released{false};

    std::pair<std::unique_ptr<Task>, bool> configure_task(
        const std::shared_ptr<Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &
    ) override {
        if (task.type == SYNTHETIC_TASK_TYPE)
            return {std::make_unique<MockEchoTask>(ctx, task), true};
        this->started = true;
        while (!this->released)
            std::this_thread::sleep_for((10 * x::telem::MILLISECOND).chrono());
        return {nullptr, false};
    }

    std::vector<std::pair<synnax::task::Task, std::unique_ptr<Task>>>
    configure_initial_tasks(
        const std::shared_ptr<Context> &ctx,
        const synnax::rack::Rack &,
        x::breaker::Breaker &
    ) override {
        this->captured_ctx = ctx;
        return {};
    }
};

/// @brief it should drop the status of a task moved while a worker holds it.
TEST_F(TaskManagerTest, RackMoveDuringDeployDropsStatusFromResend) {
    auto factory = std::make_unique<BlockingUnhandledFactory>();
    auto *f = factory.get();
    x::defer::defer release([f] { f->released = true; });
    start_manager(std::move(factory));
    auto moved = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("moved"),
        .type = ALT_SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(moved));
    send_start(client, moved);
    EVENTUALLY([&] { return f->started.load(); }, [] { return "not started"; });

    auto other = ASSERT_NIL_P(client->racks.create("move_during_deploy_target"));
    edit_task(
        client,
        moved,
        {synnax::task::set({.path = {"rack"}, .value = other.key})}
    );
    // The set event finds the entry claimed and keeps it.
    std::this_thread::sleep_for((200 * x::telem::MILLISECOND).chrono());
    f->released = true;
    WAIT_FOR_TASK_STATUS(streamer, moved, [](const synnax::task::Status &s) {
        return s.message == "Failed to configure task";
    });
    ASSERT_EVENTUALLY_FALSE(f->captured_ctx->latest_status(moved.key).has_value());

    const auto since = x::telem::Timestamp::now();
    ASSERT_NIL(f->captured_ctx->resend_statuses());
    expect_no_driver_status(moved, false, since);
}

/// @brief it should write the statuses of a task that moves back to this rack.
TEST_F(TaskManagerTest, RackMoveBackWritesStatusesAgain) {
    auto *f = start_manager_with<TrackingTaskFactory>();
    auto task = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("t"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(task));
    send_start(client, task, unique_key("s1"));
    EVENTUALLY(
        [&] {
            std::lock_guard lock(f->mu);
            return f->task_states.size() == 1;
        },
        [] { return "task not deployed"; }
    );
    const auto first = f->task_states[0];

    auto other = ASSERT_NIL_P(client->racks.create("move_target"));
    edit_task(
        client,
        task,
        {synnax::task::set({.path = {"rack"}, .value = other.key})}
    );
    send_start(client, task, unique_key("s2"));
    EVENTUALLY([&] { return first->stopped.load(); }, [] { return "not stopped"; });
    // The worker drops the status after the instance stops and is destroyed.
    const auto ctx = first->ctx.lock();
    ASSERT_NE(ctx, nullptr);
    ASSERT_EVENTUALLY_FALSE(ctx->latest_status(task.key).has_value());

    edit_task(client, task, {synnax::task::set({.path = {"rack"}, .value = rack.key})});
    const auto since = x::telem::Timestamp::now();
    send_start(client, task, unique_key("s3"));
    WAIT_FOR_TASK_STATUS(streamer, task, [&](const synnax::task::Status &s) {
        return s.message == "configured" && s.details.rack == rack.key &&
               s.time >= since;
    });
}

namespace {
/// @brief a status set transport that holds the writes of one task until released,
/// and echoes and records the others.
class HoldTaskSetClient final : public synnax::status::SetClient {
    std::mutex mu;
    std::condition_variable cv;
    bool released = false;
    std::vector<synnax::task::Status> statuses;

public:
    /// @brief the owner whose writes wait. Set it before the first status.
    synnax::resource::ID held;
    std::atomic<bool> holding = false;

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<::grpc::status::SetResponse, x::errors::Error> send_with(
        const std::string &,
        ::grpc::status::SetRequest &req,
        const freighter::SendOptions &
    ) override {
        std::unique_lock lock{this->mu};
        for (const auto &pb: req.statuses()) {
            auto [status, err] = synnax::task::Status::from_proto(pb);
            if (err) return {{}, err};
            if (status.owner == this->held) {
                this->holding = true;
                this->cv.wait(lock, [this] { return this->released; });
            }
            this->statuses.push_back(std::move(status));
        }
        ::grpc::status::SetResponse res;
        *res.mutable_statuses() = req.statuses();
        return {res, x::errors::NIL};
    }

    /// @returns the statuses of owner that arrived, in order.
    std::vector<synnax::task::Status> of(const synnax::resource::ID &owner) {
        std::lock_guard lock{this->mu};
        std::vector<synnax::task::Status> out;
        std::ranges::copy_if(this->statuses, std::back_inserter(out), [&](auto &s) {
            return s.owner == owner;
        });
        return out;
    }

    void release() {
        {
            std::lock_guard lock{this->mu};
            this->released = true;
        }
        this->cv.notify_all();
    }
};
}

/// @brief it should write the answer to a start that still waits when the manager
/// handles the delete of the task, and no status that answers nothing.
TEST_F(TaskManagerTest, DeleteWritesAWaitingAnswer) {
    auto held = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("held"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    auto deleted = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("deleted"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    const auto transport = std::make_shared<HoldTaskSetClient>();
    const auto held_client = std::make_shared<synnax::Synnax>(new_test_client());
    held_client
        ->statuses = synnax::status::Client(nullptr, transport, nullptr, nullptr);
    auto factory = std::make_unique<ContextCaptureFactory>();
    auto *f = factory.get();
    manager = std::make_unique<Manager>(
        rack,
        held_client,
        std::move(factory),
        std::pair{::driver::outbox::testutil::open(client->statuses), x::errors::NIL}
    );
    x::defer::defer release([&] { transport->release(); });
    std::promise<void> started;
    thread = std::thread([&] { manager->run([&] { started.set_value(); }); });
    ASSERT_EQ(
        started.get_future().wait_for(std::chrono::seconds(10)),
        std::future_status::ready
    );
    ASSERT_NIL(rack.tasks.create(held));
    ASSERT_NIL(rack.tasks.create(deleted));
    transport->held = synnax::task::resource_id(held.key);
    send_start(client, held);
    ASSERT_EVENTUALLY_TRUE(transport->holding.load());
    const auto ctx = f->captured_ctx;
    send_start(client, deleted, unique_key("s1"));
    ASSERT_EVENTUALLY_TRUE(
        ctx->latest_status(deleted.key).value_or(synnax::task::Status{}).details.running
    );
    const auto owner = synnax::task::resource_id(deleted.key);
    ASSERT_TRUE(transport->of(owner).empty());
    ASSERT_NIL(rack.tasks.del(deleted.key));
    ASSERT_EVENTUALLY_TRUE(std::ranges::any_of(transport->of(owner), [](auto &s) {
        return s.details.cmd == unique_key("s1") && s.details.running;
    }));
    for (const auto &s: transport->of(owner))
        EXPECT_EQ(s.details.cmd, unique_key("s1"));
}

/// @brief it should not send the status of a deleted task again.
TEST_F(TaskManagerTest, DeleteDropsStatusFromResend) {
    auto *f = start_manager_with<ContextCaptureFactory>();
    auto kept = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("kept"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    auto deleted = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("deleted"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(kept));
    ASSERT_NIL(rack.tasks.create(deleted));
    const auto is_running = [](const synnax::task::Status &s) {
        return s.details.running;
    };
    send_start(client, kept);
    WAIT_FOR_TASK_STATUS(streamer, kept, is_running);
    send_start(client, deleted);
    WAIT_FOR_TASK_STATUS(streamer, deleted, is_running);

    ASSERT_TRUE(f->captured_ctx->latest_status(deleted.key).has_value());
    ASSERT_NIL(rack.tasks.del(deleted.key));
    // The manager drops the status of a task once it handles the delete.
    ASSERT_EVENTUALLY_FALSE(f->captured_ctx->latest_status(deleted.key).has_value());

    const auto since = x::telem::Timestamp::now();
    ASSERT_NIL(f->captured_ctx->resend_statuses());
    const auto kept_owner = synnax::task::resource_id(kept.key);
    const auto statuses = read_statuses_since(since, [&](const auto &s) {
        return s.contains(kept_owner);
    });
    EXPECT_TRUE(statuses.at(kept_owner).details.running);
    EXPECT_FALSE(statuses.contains(synnax::task::resource_id(deleted.key)));
    expect_no_driver_status(deleted, true);
}

namespace {
/// @brief a stream of responses that a spec pushes, in place of the Core's.
class ScriptedStream final : public synnax::framer::StreamerStream {
    std::mutex mu;
    std::condition_variable cv;
    std::vector<grpc::framer::StreamerResponse> responses;
    bool closed = false;
    /// @brief encodes frames of the channels that the open request names. Null before
    /// that request.
    std::unique_ptr<synnax::framer::Codec> codec;

public:
    /// @brief pushes a frame, once the stream is open.
    void push_frame(const x::telem::Frame &fr) {
        std::vector<std::uint8_t> bytes;
        {
            std::unique_lock lock(this->mu);
            this->cv.wait(lock, [this] { return this->codec != nullptr; });
            EXPECT_NIL(this->codec->encode(fr, bytes));
        }
        grpc::framer::StreamerResponse res;
        res.set_buffer(bytes.data(), bytes.size());
        this->push(std::move(res));
    }

    void push(grpc::framer::StreamerResponse res) {
        {
            std::lock_guard lock(this->mu);
            this->responses.push_back(std::move(res));
        }
        this->cv.notify_all();
    }

    std::pair<grpc::framer::StreamerResponse, x::errors::Error> receive() override {
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [this] {
            return this->closed || !this->responses.empty();
        });
        if (this->responses.empty()) return {{}, freighter::ERR_EOF};
        auto res = std::move(this->responses.front());
        this->responses.erase(this->responses.begin());
        return {std::move(res), x::errors::NIL};
    }

    bool read(grpc::framer::StreamerResponse &res) override {
        auto [next, err] = this->receive();
        if (err) return false;
        res = std::move(next);
        return true;
    }

    /// @brief opens the stream for the channels of req.
    void open(const grpc::framer::StreamerRequest &req) {
        const std::vector<synnax::channel::Key> keys(
            req.keys().begin(),
            req.keys().end()
        );
        const std::vector types(keys.size(), x::telem::JSON_T);
        {
            std::lock_guard lock(this->mu);
            this->codec = std::make_unique<synnax::framer::Codec>(keys, types);
        }
        this->cv.notify_all();
    }

    x::errors::Error send(grpc::framer::StreamerRequest &) const override {
        return x::errors::NIL;
    }

    void close_send() override {
        {
            std::lock_guard lock(this->mu);
            this->closed = true;
        }
        this->cv.notify_all();
    }

    void cancel() override { this->close_send(); }

    /// @returns true once the stream was closed.
    bool is_closed() {
        std::lock_guard lock(this->mu);
        return this->closed;
    }

    /// @brief opens a closed stream again, for the next run.
    void reopen() {
        std::lock_guard lock(this->mu);
        this->closed = false;
        this->codec = nullptr;
    }
};

/// @brief opens the one scripted stream.
class ScriptedStreamerClient final : public synnax::framer::StreamerClient {
    std::shared_ptr<ScriptedStream> scripted;

public:
    explicit ScriptedStreamerClient(std::shared_ptr<ScriptedStream> stream):
        scripted(std::move(stream)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<synnax::framer::StreamerStream>, x::errors::Error>
    stream(const std::string &) override {
        class Handle final : public synnax::framer::StreamerStream {
            std::shared_ptr<ScriptedStream> s;

        public:
            explicit Handle(std::shared_ptr<ScriptedStream> s): s(std::move(s)) {}
            std::pair<grpc::framer::StreamerResponse, x::errors::Error>
            receive() override {
                return this->s->receive();
            }
            bool read(grpc::framer::StreamerResponse &res) override {
                return this->s->read(res);
            }
            x::errors::Error send(grpc::framer::StreamerRequest &req) const override {
                this->s->open(req);
                return x::errors::NIL;
            }
            void close_send() override { this->s->close_send(); }
            void cancel() override { this->s->cancel(); }
        };
        return {std::make_unique<Handle>(this->scripted), x::errors::NIL};
    }
};

/// @brief returns a client whose streamer reads from stream, and queues the open ack.
std::shared_ptr<synnax::Synnax> scripted_client(
    const std::shared_ptr<ScriptedStream> &stream,
    const synnax::Config &conn = test_client_config()
) {
    const auto c = std::make_shared<synnax::Synnax>(conn);
    c->telem = synnax::framer::Client(
        std::make_unique<ScriptedStreamerClient>(stream),
        nullptr,
        nullptr,
        c->channels
    );
    stream->push({});
    return c;
}
}

/// @brief it should apply a command that arrived before a missed marker, remove a task
/// the Core deleted, and keep a task with an unchanged config running.
TEST_F(TaskManagerTest, MissedTaskChangesSyncTasksInPlace) {
    auto kept = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("kept"),
        .type = SYNTHETIC_TASK_TYPE
    };
    ASSERT_NIL(rack.tasks.create(kept));
    auto deleted = synnax::task::Task{
        .rack = rack.key,
        .name = make_unique_channel_name("deleted"),
        .type = SYNTHETIC_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(deleted));
    auto factory = std::make_unique<RunningTaskFactory>();
    auto *f = factory.get();
    const auto stream = std::make_shared<ScriptedStream>();
    ASSERT_NO_FATAL_FAILURE(
        start_manager(std::move(factory), {}, scripted_client(stream))
    );
    ASSERT_EVENTUALLY_EQ(built(*f).size(), 2);
    // The stream never delivers this delete.
    ASSERT_NIL(rack.tasks.del(deleted.key));
    const auto cmd_ch = ASSERT_NIL_P(
        client->channels.retrieve(synnax::task::CMD_CHANNEL)
    );
    const synnax::task::Command cmd{
        .task = kept.key,
        .type = "test",
        .key = unique_key("before")
    };
    stream->push_frame(x::telem::Frame(cmd_ch.key, x::telem::Series(cmd.to_json())));
    grpc::framer::StreamerResponse missed;
    missed.set_missed(true);
    stream->push(missed);
    const auto stopped = [&] {
        const auto states = built(*f);
        return std::ranges::count_if(states, [](const auto &st) {
            return st->stopped.load();
        });
    };
    ASSERT_EVENTUALLY_EQ(stopped(), 1);
    const auto states = built(*f);
    ASSERT_EQ(states.size(), 2);
    const auto running = std::ranges::find_if(states, [](const auto &st) {
        return !st->stopped.load();
    });
    ASSERT_NE(running, states.end());
    ASSERT_EVENTUALLY_EQ((*running)->exec_count.load(), 1);
    EXPECT_EQ(built(*f).size(), 2);
}

/// @brief it should read the control state and the rack name again after a missed
/// marker, so a transfer and a rename that the stream dropped still apply.
TEST_F(TaskManagerTest, MissedChangesReadControlStateAndRackNameAgain) {
    auto data_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("missed_ctrl_data"),
        x::telem::FLOAT32_T
    ));
    auto factory = std::make_unique<ContextCaptureFactory>();
    auto *f = factory.get();
    const auto stream = std::make_shared<ScriptedStream>();
    ASSERT_NO_FATAL_FAILURE(
        start_manager(std::move(factory), {}, scripted_client(stream))
    );
    ASSERT_NE(f->captured_ctx, nullptr);
    const auto states = f->captured_ctx->control_states();
    // The scripted stream never delivers this transfer or this rename.
    auto writer = ASSERT_NIL_P(client->telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = {data_ch.key},
            .start = x::telem::Timestamp::now(),
            .authorities = {200},
            .subject = {.name = "missed_writer"},
            .time_groups = {{data_ch.key}},
        }
    ));
    ASSERT_NIL(client->racks.dispatch(
        rack.key,
        {synnax::rack::set({.path = {"name"}, .value = "missed_rack"})}
    ));
    // The mirror still treats the channel as uncontrolled.
    ASSERT_TRUE(states->is_authorized(data_ch.key, {"other", "other-3"}));
    grpc::framer::StreamerResponse missed;
    missed.set_missed(true);
    stream->push(missed);
    ASSERT_EVENTUALLY_EQ(f->captured_ctx->rack_name(), "missed_rack");
    ASSERT_TRUE(states->is_authorized(data_ch.key, {.key = writer.subject_key()}));
    ASSERT_FALSE(states->is_authorized(data_ch.key, {"other", "other-3"}));
    ASSERT_NIL(writer.close());
}

/// @brief it should keep the control state mirror when the read of control state
/// after a missed marker fails, and end the run with no error when the task sync after
/// it fails too, so the rack starts another run.
TEST_F(TaskManagerTest, FailedControlReadOnAMissKeepsTheMirror) {
    auto data_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("missed_fail_data"),
        x::telem::FLOAT32_T
    ));
    const x::control::Subject other_sub{"other", "other-4"};
    // Opened before the manager starts, so the initial read puts it in the mirror.
    auto writer = ASSERT_NIL_P(client->telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = {data_ch.key},
            .start = x::telem::Timestamp::now(),
            .authorities = {200},
            .subject = {.name = "held_writer"},
            .time_groups = {{data_ch.key}},
        }
    ));
    pipe = std::make_unique<CorePipe>(test_client_config().port);
    auto conn = test_client_config();
    conn.host = "127.0.0.1";
    conn.port = pipe->port;
    const auto stream = std::make_shared<ScriptedStream>();
    const auto managed = scripted_client(stream, conn);
    auto factory = std::make_unique<ContextCaptureFactory>();
    auto *f = factory.get();
    const auto managed_rack = ASSERT_NIL_P(managed->racks.retrieve(rack.key));
    manager = std::make_unique<Manager>(
        managed_rack,
        managed,
        std::move(factory),
        std::pair{::driver::outbox::testutil::open(managed->statuses), x::errors::NIL}
    );
    std::promise<void> started;
    std::promise<x::errors::Error> ended;
    thread = std::thread([&] {
        ended.set_value(manager->run([&] { started.set_value(); }));
    });
    ASSERT_EQ(
        started.get_future().wait_for((5 * x::telem::SECOND).chrono()),
        std::future_status::ready
    );
    const auto states = f->captured_ctx->control_states();
    ASSERT_FALSE(states->is_authorized(data_ch.key, other_sub));
    pipe->pause();
    grpc::framer::StreamerResponse missed;
    missed.set_missed(true);
    const auto missed_at = std::chrono::steady_clock::now();
    stream->push(missed);
    auto end = ended.get_future();
    ASSERT_EQ(
        end.wait_for((10 * x::telem::SECOND).chrono()),
        std::future_status::ready
    );
    // The failed task sync waits one poll interval before the run ends, so the rack
    // does not start runs in a tight loop.
    ASSERT_GE(
        std::chrono::steady_clock::now() - missed_at,
        ManagerConfig{}.poll_interval.chrono()
    );
    // The paused pipe fails the task sync too, which ends the run with no error, so
    // the rack starts another run and the Driver keeps running.
    ASSERT_NIL(end.get());
    ASSERT_FALSE(states->is_authorized(data_ch.key, other_sub));
    ASSERT_TRUE(states->is_authorized(data_ch.key, {.key = writer.subject_key()}));
    pipe->resume();
    ASSERT_NIL(writer.close());
}
namespace {
/// @brief answers control state reads with the replies a spec gives it, one per read,
/// and blocks a read until its reply comes.
class ScriptedControl final : public synnax::control::RetrieveClient {
    using Reply = std::pair<grpc::control::RetrieveResponse, x::errors::Error>;
    std::mutex mu;
    std::condition_variable cv;
    std::vector<Reply> replies;
    std::unordered_map<int, Reply> targeted;
    int waiting = 0;
    int reads = 0;
    bool closed = false;

    static Reply encode(
        const std::vector<synnax::control::State> &states,
        const x::errors::Error &err
    ) {
        grpc::control::RetrieveResponse res;
        for (const auto &st: states) {
            auto *pb = res.add_states();
            *pb->mutable_subject() = st.subject.to_proto().first;
            pb->set_resource(st.resource);
            pb->set_authority(st.authority);
        }
        return {std::move(res), err};
    }

public:
    /// @brief answers the next read with states, or with err when it is set.
    void reply(
        const std::vector<synnax::control::State> &states,
        const x::errors::Error &err = x::errors::NIL
    ) {
        {
            std::lock_guard lock(this->mu);
            this->replies.push_back(encode(states, err));
        }
        this->cv.notify_all();
    }

    /// @brief answers read n, counted from 1, with states, or with err when it is set.
    void reply_to(
        const int n,
        const std::vector<synnax::control::State> &states,
        const x::errors::Error &err = x::errors::NIL
    ) {
        {
            std::lock_guard lock(this->mu);
            this->targeted[n] = encode(states, err);
        }
        this->cv.notify_all();
    }

    /// @returns true once a read waits for its reply.
    bool wait_for_read() {
        std::unique_lock lock(this->mu);
        return this->cv.wait_for(lock, std::chrono::seconds(5), [this] {
            return this->waiting > 0;
        });
    }

    /// @returns true once n reads have started.
    bool wait_for_reads(const int n) {
        std::unique_lock lock(this->mu);
        return this->cv.wait_for(lock, std::chrono::seconds(5), [&] {
            return this->reads >= n;
        });
    }

    /// @returns the number of reads that have started.
    int read_count() {
        std::lock_guard lock(this->mu);
        return this->reads;
    }

    /// @brief fails every read from now on, so no read blocks a stop.
    void close() {
        {
            std::lock_guard lock(this->mu);
            this->closed = true;
        }
        this->cv.notify_all();
    }

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<grpc::control::RetrieveResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::control::RetrieveRequest &,
        const freighter::SendOptions &
    ) override {
        std::unique_lock lock(this->mu);
        ++this->waiting;
        const int n = ++this->reads;
        this->cv.notify_all();
        this->cv.wait(lock, [&] {
            return this->closed || this->targeted.contains(n) || !this->replies.empty();
        });
        --this->waiting;
        if (const auto it = this->targeted.find(n); it != this->targeted.end()) {
            auto r = std::move(it->second);
            this->targeted.erase(it);
            return r;
        }
        if (this->replies.empty()) return {{}, freighter::UNREACHABLE};
        auto r = std::move(this->replies.front());
        this->replies.erase(this->replies.begin());
        return r;
    }
};

/// @brief a manager on a scripted stream and scripted control state reads.
struct ScriptedManager {
    std::shared_ptr<ScriptedStream> stream = std::make_shared<ScriptedStream>();
    std::shared_ptr<ScriptedControl> control = std::make_shared<ScriptedControl>();
    ContextCaptureFactory *factory = nullptr;
};
}

/// @brief the channel that the scripted control state specs route frames on.
constexpr synnax::channel::Key BUS_KEY = 4242;

/// @brief a frame of one sample on BUS_KEY.
x::telem::Frame bus_frame(const double v) {
    return x::telem::Frame(BUS_KEY, x::telem::Series(v));
}

/// @returns true when subject holds key in the mirror of st. Unlike is_authorized,
/// it is false for a channel that no subject holds.
bool held_by(
    const control::States &st,
    const synnax::channel::Key key,
    const x::control::Subject &subject
) {
    const auto holder = st.holder(key);
    return holder.has_value() && holder->subject.key == subject.key;
}

class ScriptedControlTest : public TaskManagerTest {
protected:
    ScriptedManager scripted;
    std::vector<double> published;
    std::mutex published_mu;
    control::Publish publish = [this](const x::telem::Frame &fr, auto) {
        std::lock_guard lock(this->published_mu);
        this->published.push_back(fr.at<double>(BUS_KEY, 0));
    };

    std::vector<double> got() {
        std::lock_guard lock(this->published_mu);
        return this->published;
    }

    /// @brief starts a manager whose first control read gets first. With piped set,
    /// the manager reaches the Core through pipe.
    void start(
        const std::function<void()> &first,
        const bool piped = false,
        const x::telem::TimeSpan poll_interval = 50 * x::telem::MILLISECOND
    ) {
        auto conn = test_client_config();
        if (piped) {
            pipe = std::make_unique<CorePipe>(conn.port);
            conn.host = "127.0.0.1";
            conn.port = pipe->port;
        }
        const auto managed = scripted_client(this->scripted.stream, conn);
        managed->control = synnax::control::Client(this->scripted.control);
        first();
        auto factory = std::make_unique<ContextCaptureFactory>();
        this->scripted.factory = factory.get();
        start_manager(
            std::move(factory),
            ManagerConfig{.poll_interval = poll_interval},
            managed
        );
    }

    [[nodiscard]] std::shared_ptr<control::States> states() const {
        return this->scripted.factory->captured_ctx->control_states();
    }

    void miss() const {
        grpc::framer::StreamerResponse missed;
        missed.set_missed(true);
        this->scripted.stream->push(missed);
    }

    void TearDown() override {
        this->scripted.control->close();
        TaskManagerTest::TearDown();
    }
};

const x::control::Subject OWNER{"owner", "owner-1"};
const x::control::Subject OTHER{"other", "other-5"};

/// @brief it should hold the bus while the control read after a miss is in flight,
/// then publish the held frames of the writer with authority in order.
TEST_F(ScriptedControlTest, MissHoldsTheBusUntilTheReadLands) {
    start([this] {
        this->scripted.control->reply(
            {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
        );
    });
    const auto st = this->states();
    miss();
    ASSERT_TRUE(this->scripted.control->wait_for_read());
    st->route(bus_frame(1), OWNER, this->publish);
    st->route(bus_frame(2), OTHER, this->publish);
    st->route(bus_frame(3), OWNER, this->publish);
    ASSERT_TRUE(got().empty());
    this->scripted.control->reply(
        {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
    );
    const std::vector<double> want{1, 3};
    ASSERT_EVENTUALLY_EQ_F([&] { return got() == want; }, true);
}

/// @brief it should publish the held frames filtered against the last mirror when the
/// read after a miss fails, keep forwarding with that mirror, and keep the run going.
TEST_F(ScriptedControlTest, FailedReadOnAMissReleasesWithTheLastMirror) {
    start([this] {
        this->scripted.control->reply(
            {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
        );
    });
    const auto st = this->states();
    miss();
    ASSERT_TRUE(this->scripted.control->wait_for_read());
    st->route(bus_frame(1), OWNER, this->publish);
    st->route(bus_frame(2), OTHER, this->publish);
    st->route(bus_frame(3), OWNER, this->publish);
    ASSERT_TRUE(got().empty());
    this->scripted.control->reply({}, freighter::UNREACHABLE);
    const std::vector<double> released{1, 3};
    ASSERT_EVENTUALLY_EQ_F([&] { return got() == released; }, true);
    st->route(bus_frame(4), OWNER, this->publish);
    st->route(bus_frame(5), OTHER, this->publish);
    const std::vector<double> forwarded{1, 3, 4};
    ASSERT_EQ(got(), forwarded);
    // The monitor loop reads the control state again.
    ASSERT_TRUE(this->scripted.control->wait_for_read());
    this->scripted.control->reply(
        {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
    );
}

/// @returns a frame on the control channel that gives key to subject.
x::telem::Frame transfer_frame(
    const synnax::channel::Key control_ch,
    const synnax::channel::Key key,
    const x::control::Subject &subject
) {
    const x::control::Update<synnax::channel::Key> update{
        .transfers = {{
            .from = std::nullopt,
            .to = x::control::State<synnax::channel::Key>{
                .subject = subject,
                .resource = key,
                .authority = 220,
            },
        }},
    };
    return x::telem::Frame(control_ch, x::telem::Series(update.to_json()));
}

/// @brief it should apply the monitor loop's read and keep a transfer that the stream
/// applied while the read was in flight.
TEST_F(ScriptedControlTest, TransferDuringAMonitorReadIsKept) {
    const auto control_ch = ASSERT_NIL_P(
        client->channels.retrieve(synnax::control::CHANNEL_NAME)
    );
    start([this] {
        this->scripted.control->reply(
            {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
        );
    });
    const auto st = this->states();
    // The read after the miss fails, so the monitor loop reads again.
    this->scripted.control->reply({}, freighter::UNREACHABLE);
    miss();
    ASSERT_TRUE(this->scripted.control->wait_for_reads(3));
    this->scripted.stream->push_frame(transfer_frame(control_ch.key, BUS_KEY, OTHER));
    ASSERT_EVENTUALLY_EQ_F([&] { return st->is_authorized(BUS_KEY, OTHER); }, true);
    // The monitor read started before the transfer.
    this->scripted.control->reply(
        {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
    );
    // The read applied, so the monitor loop reads no more.
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    ASSERT_EQ(this->scripted.control->read_count(), 3);
    ASSERT_TRUE(st->is_authorized(BUS_KEY, OTHER));
    ASSERT_FALSE(st->is_authorized(BUS_KEY, OWNER));
}

/// @brief it should open a bus that the first read left closed once the monitor
/// loop's read lands, even with transfers landing all through that read.
TEST_F(ScriptedControlTest, SteadyTransfersDuringARetryLetItApply) {
    const auto control_ch = ASSERT_NIL_P(
        client->channels.retrieve(synnax::control::CHANNEL_NAME)
    );
    start([this] { this->scripted.control->reply({}, freighter::UNREACHABLE); });
    const auto st = this->states();
    ASSERT_TRUE(this->scripted.control->wait_for_reads(2));
    for (synnax::channel::Key key = 1; key <= 5; key++)
        this->scripted.stream->push_frame(transfer_frame(control_ch.key, key, OTHER));
    ASSERT_EVENTUALLY_EQ_F([&] { return held_by(*st, 5, OTHER); }, true);
    this->scripted.control->reply(
        {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
    );
    ASSERT_EVENTUALLY_EQ_F(
        [&] {
            st->route(bus_frame(1), OWNER, this->publish);
            return !got().empty();
        },
        true
    );
    ASSERT_TRUE(held_by(*st, 5, OTHER));
}

/// @brief it should stop promptly while the monitor loop's read waits on a Core that
/// does not answer.
TEST_F(ScriptedControlTest, StopIsPromptWhileAReadWaits) {
    start([this] { this->scripted.control->reply({}, freighter::UNREACHABLE); });
    ASSERT_TRUE(this->scripted.control->wait_for_reads(2));
    const auto began = std::chrono::steady_clock::now();
    manager->stop();
    thread.join();
    ASSERT_LT(std::chrono::steady_clock::now() - began, std::chrono::seconds(5));
}

/// @brief it should keep the last mirror in force through an outage that spans a run
/// restart, so local frames of the writer with authority still reach the bus.
TEST_F(ScriptedControlTest, OutageAcrossARunRestartKeepsTheLastMirror) {
    start(
        [this] {
            this->scripted.control->reply(
                {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
            );
        },
        true
    );
    const auto st = this->states();
    pipe->pause();
    // The read after the miss fails too, and the failed task sync ends the run.
    this->scripted.control->reply({}, freighter::UNREACHABLE);
    miss();
    thread.join();
    st->route(bus_frame(1), OWNER, this->publish);
    st->route(bus_frame(2), OTHER, this->publish);
    // The next run cannot reach the Core either.
    ASSERT_OCCURRED_AS(manager->run(), freighter::UNREACHABLE);
    st->route(bus_frame(3), OWNER, this->publish);
    st->route(bus_frame(4), OTHER, this->publish);
    const std::vector<double> want{1, 3};
    ASSERT_EQ(got(), want);
    pipe->resume();
}

/// @brief it should hand a channel between local writers by the local rule once a run
/// ends because the Core is unreachable.
TEST_F(ScriptedControlTest, UnreachableCoreHandsOffLocally) {
    start([this] { this->scripted.control->reply({}); }, true);
    const auto st = this->states();
    const x::control::Subject high{"high", "high-1"};
    const x::control::Subject low{"low", "low-1"};
    st->opened_on_core(high, 1001);
    st->open_gate(high, 1001, {BUS_KEY}, {200});
    st->open_gate(low, 1002, {BUS_KEY}, {150});
    // The Core decides for a writer open on it, so the decrease waits for it.
    st->set_authority(high, 1001, BUS_KEY, 100);
    ASSERT_TRUE(st->is_authorized(BUS_KEY, high));
    pipe->pause();
    this->scripted.control->reply({}, freighter::UNREACHABLE);
    miss();
    thread.join();
    ASSERT_OCCURRED_AS(manager->run(), freighter::UNREACHABLE);
    ASSERT_TRUE(st->is_authorized(BUS_KEY, low));
    ASSERT_FALSE(st->is_authorized(BUS_KEY, high));
    pipe->resume();
    // Unblock the detached monitor read, which still waits for a reply.
    this->scripted.control->close();
    manager->close();
}

/// @brief it should start with the bus closed when the first control read fails, keep
/// the run going, and open the bus once a later read succeeds.
TEST_F(ScriptedControlTest, FailedFirstReadKeepsTheRunAndOpensLater) {
    start([this] { this->scripted.control->reply({}, freighter::UNREACHABLE); });
    const auto st = this->states();
    st->route(bus_frame(1), OWNER, this->publish);
    ASSERT_TRUE(this->scripted.control->wait_for_read());
    ASSERT_TRUE(got().empty());
    this->scripted.control->reply(
        {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
    );
    ASSERT_EVENTUALLY_EQ_F(
        [&] {
            st->route(bus_frame(2), OWNER, this->publish);
            return !got().empty();
        },
        true
    );
    for (const auto v: got())
        EXPECT_EQ(v, 2);
}

/// @brief it should read again from the monitor loop when a read after a miss fails
/// just after a monitor read applied.
TEST_F(ScriptedControlTest, FailedReadAfterAMonitorReadIsRetried) {
    start([this] { this->scripted.control->reply({}, freighter::UNREACHABLE); });
    const auto st = this->states();
    ASSERT_TRUE(this->scripted.control->wait_for_reads(2));
    this->scripted.control->reply_to(
        2,
        {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
    );
    ASSERT_EVENTUALLY_EQ_F([&] { return !st->stale(); }, true);
    miss();
    ASSERT_TRUE(this->scripted.control->wait_for_reads(3));
    this->scripted.control->reply_to(3, {}, freighter::UNREACHABLE);
    ASSERT_TRUE(this->scripted.control->wait_for_reads(4));
    this->scripted.control->reply_to(
        4,
        {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
    );
    ASSERT_EVENTUALLY_EQ_F([&] { return !st->stale(); }, true);
}

/// @brief it should ignore a monitor read that began before a run restart, since it
/// can miss the transfers made while no stream ran.
TEST_F(ScriptedControlTest, MonitorReadFromAnEarlierRunIsIgnored) {
    start([this] { this->scripted.control->reply({}, freighter::UNREACHABLE); });
    const auto st = this->states();
    ASSERT_TRUE(this->scripted.control->wait_for_reads(2));
    this->scripted.stream->close_send();
    thread.join();
    this->scripted.stream->reopen();
    // The open ack.
    this->scripted.stream->push({});
    thread = std::thread([this] { ASSERT_NIL(manager->run()); });
    ASSERT_TRUE(this->scripted.control->wait_for_reads(3));
    this->scripted.control->reply_to(
        3,
        {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
    );
    ASSERT_EVENTUALLY_EQ_F([&] { return held_by(*st, BUS_KEY, OWNER); }, true);
    // The thread of the old read holds a reference to the mirror until it ends.
    const auto refs = st.use_count();
    this->scripted.control->reply_to(
        2,
        {{.subject = OTHER, .resource = BUS_KEY, .authority = 200}}
    );
    ASSERT_EVENTUALLY_EQ_F([&] { return st.use_count(); }, refs - 1);
    ASSERT_TRUE(held_by(*st, BUS_KEY, OWNER));
}

/// @brief it should stop promptly during the wait that follows a failed task sync.
TEST_F(ScriptedControlTest, StopIsPromptAfterAFailedSync) {
    start(
        [this] {
            this->scripted.control->reply(
                {{.subject = OWNER, .resource = BUS_KEY, .authority = 200}}
            );
        },
        true,
        30 * x::telem::SECOND
    );
    pipe->pause();
    this->scripted.control->reply({}, freighter::UNREACHABLE);
    miss();
    // The run closes the stream just before the wait.
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return this->scripted.stream->is_closed(); },
        true,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    const auto began = std::chrono::steady_clock::now();
    manager->stop();
    thread.join();
    ASSERT_LT(std::chrono::steady_clock::now() - began, std::chrono::seconds(5));
    pipe->resume();
}

/// @brief it should show the rack warning until its clear time.
TEST(RackWarningTest, ShowsUntilItClears) {
    SynnaxContext ctx(nullptr, nullptr, nullptr, {nullptr, x::errors::NIL});
    ASSERT_TRUE(ctx.rack_warning().empty());
    ctx.set_rack_warning({.message = "Failed to reach the Core"});
    ASSERT_EQ(ctx.rack_warning().message, "Failed to reach the Core");
    ctx.set_rack_warning({
        .message = "Failed to reach the Core",
        .clears_at = x::telem::Timestamp::now() - x::telem::SECOND,
    });
    ASSERT_TRUE(ctx.rack_warning().empty());
}

/// @brief it should run one worker when the config sets a negative worker count.
TEST(ManagerConfigTest, ClampNegativeWorkerCount) {
    ManagerConfig cfg;
    x::json::Parser parser(x::json::json{{"worker_count", -1}});
    cfg.override(parser);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(cfg.worker_count, 1);
}
}
