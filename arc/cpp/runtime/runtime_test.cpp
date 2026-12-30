// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <functional>
#include <mutex>
#include <optional>
#include <unordered_map>

#include "gtest/gtest.h"

#include "x/cpp/defer/defer.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/ir/testutil/testutil.h"
#include "arc/cpp/runtime/runtime.h"
#include "arc/cpp/runtime/testutil/mock_loop.h"
#include "arc/cpp/runtime/testutil/module.h"

namespace arc::runtime {
/// @brief builds a time module on a throwaway strings state. These runtimes bind
/// no WASM, so nothing reads the handles.
std::shared_ptr<stl::time::Module> make_time_module() {
    return std::make_shared<stl::time::Module>(
        std::make_shared<stl::strings::State>(),
        std::make_shared<stl::channels::State>(),
        [](const std::string &, const std::string &) {}
    );
}

/// @brief returns a channel state over digests, whose outputs are in groups.
std::shared_ptr<stl::channels::State> channel_state_of(
    const std::vector<stl::channels::Digest> &digests,
    const std::vector<stl::channels::Group> &groups = {}
) {
    return std::make_shared<stl::channels::State>(digests, groups);
}

/// @brief Creates a minimal Runtime for testing queue behavior.
std::shared_ptr<Runtime> create_test_runtime(
    size_t input_capacity,
    arc::runtime::errors::Handler error_handler
) {
    Config cfg{
        .program = {},
        .breaker = x::breaker::Config{},
        .retrieve_channels = nullptr,
        .input_queue_capacity = input_capacity,
        .output_queue_capacity = 1,
        .loop = {},
    };

    return std::make_shared<Runtime>(
        cfg,
        testutil::empty_module(),
        nullptr,
        nullptr,
        nullptr,
        nullptr,
        make_time_module(),
        std::vector<arc::types::ChannelKey>{},
        std::vector<arc::types::ChannelKey>{},
        std::move(error_handler)
    );
}

/// @returns the config of a test runtime whose queues hold 256 frames.
Config runtime_config() {
    return Config{
        .program = {},
        .breaker = x::breaker::Config{},
        .retrieve_channels = nullptr,
        .input_queue_capacity = 256,
        .output_queue_capacity = 256,
        .loop = {},
    };
}

/// @brief creates a runtime that runs node_impls, the nodes of prog, on loop.
std::shared_ptr<Runtime> create_runtime(
    const arc::ir::IR &prog,
    std::unordered_map<std::string, std::unique_ptr<node::Node>> &node_impls,
    std::unique_ptr<loop::Loop> loop,
    const Config &cfg = runtime_config(),
    arc::runtime::errors::Handler error_handler = arc::runtime::errors::noop_handler
) {
    const auto state = ASSERT_NIL_P(state::State::open(prog));
    return std::make_shared<Runtime>(
        cfg,
        testutil::empty_module(),
        state,
        std::make_shared<stl::channels::State>(),
        std::make_unique<scheduler::Scheduler>(prog, node_impls),
        std::move(loop),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{},
        std::vector<arc::types::ChannelKey>{},
        std::move(error_handler)
    );
}

/// @brief runs runtime until loop has waited n times, and stops it.
void run_until_waits(Runtime &runtime, const testutil::MockLoop &loop, const int n) {
    ASSERT_TRUE(runtime.start());
    x::defer::defer stop([&] { runtime.stop(); });
    ASSERT_EVENTUALLY_GE(loop.wait_count.load(), n);
    ASSERT_TRUE(runtime.stop());
}

/// @brief Creates a Runtime for lifecycle testing with MockLoop and minimal components.
/// @param loop the loop of the runtime, a new MockLoop by default.
/// @returns Pair of (runtime, raw pointer to loop for inspection).
std::pair<std::shared_ptr<Runtime>, testutil::MockLoop *> create_lifecycle_runtime(
    std::unique_ptr<testutil::MockLoop> loop = std::make_unique<testutil::MockLoop>(),
    std::function<bool()> exited = nullptr
) {
    auto *loop_ptr = loop.get();
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    auto cfg = runtime_config();
    cfg.exited = std::move(exited);
    return {create_runtime(arc::ir::IR{}, node_impls, std::move(loop), cfg), loop_ptr};
}

/// @brief load should reject a program whose scope activation has no kind.
TEST(RuntimeTest, LoadRejectsAnActivationWithNoKind) {
    ir::Scope stage;
    stage.key = "stage";
    stage.mode = ir::ScopeMode::Parallel;
    stage.liveness = ir::Liveness::Gated;
    stage.activations = {
        {.on = ir::Handle{"trigger", "output"}, .kind = ir::EdgeKind::Unspecified}
    };
    Config cfg{.program = {}, .report = [](const std::string &, const std::string &) {
               }};
    cfg.program.root.strata.push_back({ir::scope_member(std::move(stage))});
    const auto result = load(cfg);
    ASSERT_OCCURRED_AS_P(result, x::errors::VALIDATION);
    EXPECT_EQ(result.second.data(), "scope stage has an activation with no kind");
    EXPECT_EQ(result.first, nullptr);
}

/// @brief it should reject a config with no reporter at load.
TEST(RuntimeTest, LoadRejectsAConfigWithoutAReporter) {
    const auto result = load(Config{.program = {}});
    ASSERT_OCCURRED_AS_P(result, x::errors::VALIDATION);
    EXPECT_EQ(result.second.data(), "The runtime needs a reporter.");
    EXPECT_EQ(result.first, nullptr);
}

/// @brief returns a config that loads a program with no nodes, whose authorities name
/// the channels of digests.
Config authority_config(const std::vector<stl::channels::Digest> &digests) {
    Config cfg{
        .program = {},
        .retrieve_channels = [digests](const std::vector<types::ChannelKey> &keys)
            -> std::pair<std::vector<stl::channels::Digest>, x::errors::Error> {
            std::vector<stl::channels::Digest> found;
            for (const auto key: keys)
                for (const auto &d: digests)
                    if (d.key == key) found.push_back(d);
            return {found, x::errors::NIL};
        },
        .report = [](const std::string &, const std::string &) {},
    };
    cfg.program.wasm = testutil::empty_wasm();
    for (const auto &d: digests)
        cfg.program.authorities.channels[d.key] = 100;
    return cfg;
}

/// @brief it should load a channel that only an authority names as an output.
TEST(RuntimeTest, LoadWritesAChannelThatOnlyAnAuthorityNames) {
    const auto rt = ASSERT_NIL_P(load(authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T},
        {.key = 7, .data_type = x::telem::FLOAT64_T, .is_virtual = true},
    })));
    EXPECT_EQ(rt->write_channels, std::vector<types::ChannelKey>({5, 7}));
}

/// @brief it should declare a time group for each stored output, and none for a virtual
/// one.
TEST(RuntimeTest, LoadDeclaresATimeGroupForEachStoredOutput) {
    const auto rt = ASSERT_NIL_P(load(authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T, .is_virtual = true},
        {.key = 8, .data_type = x::telem::FLOAT64_T},
        {.key = 9, .data_type = x::telem::FLOAT64_T},
    })));
    EXPECT_EQ(rt->write_channels, std::vector<types::ChannelKey>({5, 8, 9}));
    EXPECT_EQ(rt->time_groups, std::vector<std::vector<types::ChannelKey>>({{8}, {9}}));
}

/// @brief it should declare one time group for the stored outputs that a compiled time
/// group holds, and a group of its own for any other.
TEST(RuntimeTest, LoadMergesTheOutputsOfACompiledTimeGroup) {
    auto cfg = authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T},
        {.key = 8, .data_type = x::telem::FLOAT64_T},
        {.key = 9, .data_type = x::telem::FLOAT64_T},
    });
    cfg.program.time_groups = std::vector<arc::ir::TimeGroup>{{.channels = {5, 8}}};
    const auto rt = ASSERT_NIL_P(load(cfg));
    EXPECT_EQ(
        rt->time_groups,
        std::vector<std::vector<types::ChannelKey>>({{5, 8}, {9}})
    );
}

/// @brief it should ask once for a stored channel that the program reads and writes,
/// and declare it in one time group.
TEST(RuntimeTest, LoadDeclaresOneTimeGroupForAnOutputThatTheProgramReads) {
    auto cfg = authority_config({
        {.key = 8, .data_type = x::telem::FLOAT64_T},
    });
    ir::Node on;
    on.key = "source";
    on.type = "on";
    on.channels.read[8] = "heater_cmd";
    types::Param channel;
    channel.name = "channel";
    channel.type.kind = types::Kind::U32;
    channel.value = types::ChannelKey(8);
    on.inputs.push_back(channel);
    types::Param output;
    output.name = ir::default_output_param;
    output.type.kind = types::Kind::F64;
    on.outputs.push_back(output);
    cfg.program.nodes = {on};
    std::vector<types::ChannelKey> asked;
    cfg.retrieve_channels = [&asked, retrieve = cfg.retrieve_channels](
                                const std::vector<types::ChannelKey> &keys
                            ) {
        asked = keys;
        return retrieve(keys);
    };
    const auto rt = ASSERT_NIL_P(load(cfg));
    EXPECT_EQ(asked, std::vector<types::ChannelKey>({8}));
    EXPECT_EQ(rt->read_channels, std::vector<types::ChannelKey>({8}));
    EXPECT_EQ(rt->write_channels, std::vector<types::ChannelKey>({8}));
    EXPECT_EQ(rt->time_groups, std::vector<std::vector<types::ChannelKey>>({{8}}));
}

/// @brief it should name the compiled type of each output.
TEST(RuntimeTest, LoadNamesTheTypesOfTheOutputs) {
    const auto rt = ASSERT_NIL_P(load(authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T},
        {.key = 8, .data_type = x::telem::INT32_T},
    })));
    EXPECT_EQ(
        rt->data_types,
        (std::unordered_map<types::ChannelKey, x::telem::DataType>{
            {5, x::telem::FLOAT64_T},
            {8, x::telem::INT32_T},
        })
    );
}

/// @brief Test that write() calls error handler with QUEUE_FULL_INPUT when queue is
/// full.
TEST(RuntimeTest, WriteCallsErrorHandlerOnQueueFull) {
    std::vector<x::errors::Error> reported_errors;
    auto runtime = create_test_runtime(1, [&](const x::errors::Error &err) {
        reported_errors.push_back(err);
    });

    auto series1 = x::telem::Series(x::telem::FLOAT32_T, 1);
    series1.write(1.0f);
    auto series2 = x::telem::Series(x::telem::FLOAT32_T, 1);
    series2.write(2.0f);

    ASSERT_NIL(runtime->write(x::telem::Frame(1, std::move(series1))));
    ASSERT_OCCURRED_AS(
        runtime->write(x::telem::Frame(1, std::move(series2))),
        arc::runtime::errors::QUEUE_FULL_INPUT
    );

    ASSERT_EQ(reported_errors.size(), 1);
    ASSERT_MATCHES(reported_errors[0], arc::runtime::errors::QUEUE_FULL_INPUT);
}

/// @brief Test that write() returns error and calls handler for each failed write.
TEST(RuntimeTest, WriteReportsMultipleQueueFullErrors) {
    std::vector<x::errors::Error> reported_errors;
    const auto runtime = create_test_runtime(1, [&](const x::errors::Error &err) {
        reported_errors.push_back(err);
    });

    for (int i = 0; i < 5; i++) {
        auto series = x::telem::Series(x::telem::FLOAT32_T, 1);
        series.write(static_cast<float>(i));
        runtime->write(x::telem::Frame(1, std::move(series)));
    }
    ASSERT_EQ(reported_errors.size(), 4);
    for (const auto &err: reported_errors)
        ASSERT_MATCHES(err, arc::runtime::errors::QUEUE_FULL_INPUT);
}

/// @brief Test that write() succeeds when queue has capacity.
TEST(RuntimeTest, WriteSucceedsWithCapacity) {
    std::vector<x::errors::Error> reported_errors;
    const auto runtime = create_test_runtime(10, [&](const x::errors::Error &err) {
        reported_errors.push_back(err);
    });
    for (int i = 0; i < 5; i++) {
        auto series = x::telem::Series(x::telem::FLOAT32_T, 1);
        series.write(static_cast<float>(i));
        ASSERT_NIL(runtime->write(x::telem::Frame(1, std::move(series))));
    }
    ASSERT_TRUE(reported_errors.empty());
}

/// @brief Test that start() returns false if already running.
TEST(RuntimeLifecycleTest, StartReturnsFalseIfAlreadyRunning) {
    auto [runtime, loop] = create_lifecycle_runtime();
    ASSERT_TRUE(runtime->start());
    EXPECT_FALSE(runtime->start());
    ASSERT_TRUE(runtime->stop());
}

/// @brief Test that stop() returns false if not running.
TEST(RuntimeLifecycleTest, StopReturnsFalseIfNotRunning) {
    auto [runtime, loop] = create_lifecycle_runtime();
    EXPECT_FALSE(runtime->stop());
}

/// @brief Test that stop() returns true when running and calls wake().
TEST(RuntimeLifecycleTest, StopReturnsTrueWhenRunning) {
    auto [runtime, loop] = create_lifecycle_runtime();
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());
    EXPECT_EQ(loop->wake_count, 1);
}

/// @brief it should report running from a start until the stop that follows it.
TEST(RuntimeLifecycleTest, RunningFollowsStartAndStop) {
    auto [runtime, loop] = create_lifecycle_runtime();
    EXPECT_FALSE(runtime->running());
    ASSERT_TRUE(runtime->start());
    EXPECT_TRUE(runtime->running());
    ASSERT_TRUE(runtime->stop());
    EXPECT_FALSE(runtime->running());
}

/// @brief Test that runtime can be restarted after stop.
TEST(RuntimeLifecycleTest, RestartSameInstanceSucceeds) {
    auto [runtime, loop] = create_lifecycle_runtime();

    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());

    EXPECT_EQ(loop->start_count, 2);
    EXPECT_EQ(loop->wake_count, 2);
}

/// @brief Test that write() returns closed error after stop.
TEST(RuntimeLifecycleTest, WriteReturnsClosedErrorAfterStop) {
    auto [runtime, loop] = create_lifecycle_runtime();
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());

    auto series = x::telem::Series(x::telem::FLOAT32_T, 1);
    series.write(1.0f);
    auto err = runtime->write(x::telem::Frame(1, std::move(series)));
    EXPECT_TRUE(err.matches(arc::runtime::errors::CLOSED));
}

/// @brief Test that rapid start/stop cycles work without issues.
TEST(RuntimeLifecycleTest, RapidStartStopCycles) {
    auto [runtime, loop] = create_lifecycle_runtime();

    for (int i = 0; i < 10; i++) {
        ASSERT_TRUE(runtime->start()) << "Cycle " << i << " start failed";
        ASSERT_TRUE(runtime->stop()) << "Cycle " << i << " stop failed";
    }

    EXPECT_EQ(loop->start_count, 10);
    EXPECT_EQ(loop->wake_count, 10);
}

/// @brief Test that write succeeds after restart (verifies queue reopened).
TEST(RuntimeLifecycleTest, WriteSucceedsAfterRestart) {
    auto [runtime, loop] = create_lifecycle_runtime();

    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());

    auto series = x::telem::Series(x::telem::FLOAT32_T, 1);
    series.write(1.0f);
    auto err = runtime->write(x::telem::Frame(1, std::move(series)));
    EXPECT_TRUE(err.matches(arc::runtime::errors::CLOSED))
        << "Write should fail when stopped";

    ASSERT_TRUE(runtime->start());

    auto series2 = x::telem::Series(x::telem::FLOAT32_T, 1);
    series2.write(2.0f);
    ASSERT_NIL(runtime->write(x::telem::Frame(1, std::move(series2))));

    ASSERT_TRUE(runtime->stop());
}

/// @brief it should forget the samples of each channel at a stop, so that the next
/// start does not act on a value from before it.
TEST(RuntimeLifecycleTest, StopForgetsTheSamplesOfAChannel) {
    const auto prog = arc::ir::testutil::Builder().build();
    const auto channels = channel_state_of(
        {{.key = 1, .data_type = x::telem::INT64_T}}
    );
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    Runtime runtime(
        runtime_config(),
        testutil::empty_module(),
        ASSERT_NIL_P(state::State::open(prog)),
        channels,
        std::make_unique<scheduler::Scheduler>(prog, node_impls),
        std::make_unique<testutil::MockLoop>(),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{1},
        std::vector<arc::types::ChannelKey>{}
    );
    channels->ingest(x::telem::Frame(1, x::telem::Series(std::int64_t{42})));
    ASSERT_TRUE(channels->read_value(1).second);
    ASSERT_TRUE(runtime.start());
    ASSERT_TRUE(runtime.stop());
    EXPECT_FALSE(channels->read_value(1).second);
}

/// @brief Test that loop's watch() is called during run.
TEST(RuntimeLifecycleTest, LoopWatchCalled) {
    auto [runtime, loop] = create_lifecycle_runtime();
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(loop->watch_count.load(), 1);
    ASSERT_TRUE(runtime->stop());
}

/// @brief Test that loop's wait() is called during run.
TEST(RuntimeLifecycleTest, LoopWaitCalled) {
    auto [runtime, loop] = create_lifecycle_runtime();
    run_until_waits(*runtime, *loop, 1);
}

/// @brief Test that write works while runtime is running.
TEST(RuntimeLifecycleTest, WriteSucceedsWhileRunning) {
    auto [runtime, loop] = create_lifecycle_runtime();
    ASSERT_TRUE(runtime->start());

    auto series = x::telem::Series(x::telem::FLOAT32_T, 1);
    series.write(1.0f);
    ASSERT_NIL(runtime->write(x::telem::Frame(1, std::move(series))));

    ASSERT_TRUE(runtime->stop());
}

/// @brief Test that read() returns false after stop (output queue closed).
TEST(RuntimeLifecycleTest, ReadReturnsFalseAfterStop) {
    auto [runtime, loop] = create_lifecycle_runtime();
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());

    Output out;
    EXPECT_FALSE(runtime->read(out)) << "Read should return false when stopped";
}

/// @brief it should close its queues and end its thread once exited returns true,
/// and stay running until a stop.
TEST(RuntimeLifecycleTest, ExitedClosesQueuesWithoutStop) {
    std::atomic<int> calls = 0;
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>(),
        [&calls] {
            ++calls;
            return true;
        }
    );
    ASSERT_TRUE(runtime->start());
    ASSERT_EVENTUALLY_GE(calls.load(), 1);
    Output out;
    EXPECT_FALSE(runtime->read(out));
    EXPECT_TRUE(runtime->running());
    ASSERT_TRUE(runtime->stop());
    EXPECT_EQ(calls.load(), 1);
}

/// @brief Test that double stop returns false on second call.
TEST(RuntimeLifecycleTest, DoubleStopReturnsFalse) {
    auto [runtime, loop] = create_lifecycle_runtime();
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());
    EXPECT_FALSE(runtime->stop()) << "Second stop should return false";
}

TEST(RuntimeLifecycleTest, LoopStartFailureCallsErrorHandler) {
    auto mock = std::make_unique<testutil::MockLoop>();
    mock->start_error = x::errors::Error("epoll_create failed");
    auto *loop_ptr = mock.get();

    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    std::atomic<bool> error_called{false};
    x::errors::Error captured_error;
    auto runtime = create_runtime(
        arc::ir::IR{},
        node_impls,
        std::move(mock),
        runtime_config(),
        [&](const x::errors::Error &err) {
            captured_error = err;
            error_called = true;
        }
    );

    ASSERT_TRUE(runtime->start());
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    EXPECT_TRUE(error_called.load());
    EXPECT_TRUE(captured_error.matches(x::errors::Error("epoll_create failed")));
    EXPECT_EQ(loop_ptr->watch_count.load(), 0);
    runtime->stop();
}

TEST(BuildAuthoritiesTest, ReturnsEmptyWhenNoConfig) {
    arc::ir::Authorities auth;
    std::vector<arc::types::ChannelKey> write_keys = {1, 2, 3};
    auto result = build_authorities(auth, write_keys);
    EXPECT_TRUE(result.empty());
}

TEST(BuildAuthoritiesTest, DefaultAuthorityAppliesToAllKeys) {
    arc::ir::Authorities auth;
    auth.default_ = 100;
    std::vector<arc::types::ChannelKey> write_keys = {1, 2, 3};
    auto result = build_authorities(auth, write_keys);
    ASSERT_EQ(result.size(), 3);
    for (const auto &a: result)
        EXPECT_EQ(a, 100);
}

TEST(BuildAuthoritiesTest, PerChannelOverridesDefault) {
    arc::ir::Authorities auth;
    auth.default_ = 100;
    auth.channels[2] = 200;

    std::vector<arc::types::ChannelKey> write_keys = {1, 2, 3};
    auto result = build_authorities(auth, write_keys);
    ASSERT_EQ(result.size(), 3);
    EXPECT_EQ(result[0], 100);
    EXPECT_EQ(result[1], 200);
    EXPECT_EQ(result[2], 100);
}

TEST(BuildAuthoritiesTest, NoDefaultUsesAbsolute) {
    arc::ir::Authorities auth;
    auth.channels[1] = 50;

    std::vector<arc::types::ChannelKey> write_keys = {1, 2};
    auto result = build_authorities(auth, write_keys);
    ASSERT_EQ(result.size(), 2);
    EXPECT_EQ(result[0], 50);
    EXPECT_EQ(result[1], x::control::AUTHORITY_ABSOLUTE);
}

/// @brief Mock node that, like a real timer, self-marks and sets a deadline each run.
struct DeadlineNode final : public node::Node {
    std::atomic<int64_t> deadline_ns;
    /// @brief how long each run takes.
    x::telem::TimeSpan work;
    /// @brief the span of the timer that sets the deadline.
    x::telem::TimeSpan span;
    /// @brief how many times the node ran.
    std::atomic<int> runs{0};
    /// @brief how many runs were timer ticks.
    std::atomic<int> timer_ticks{0};
    /// @brief when positive, a timer tick on or after the deadline moves it this far
    /// past the tick, as a timer fire does.
    std::atomic<int64_t> advance_ns{0};

    explicit DeadlineNode(
        const x::telem::TimeSpan deadline,
        const x::telem::TimeSpan work,
        const x::telem::TimeSpan span
    ):
        deadline_ns(deadline.nanoseconds()), work(work), span(span) {}

    x::errors::Error next(node::Context &ctx) override {
        ctx.mark_self_changed();
        this->runs++;
        if (ctx.cycle.reason == node::RunReason::TimerTick) {
            this->timer_ticks++;
            const auto advance = this->advance_ns.load();
            if (advance > 0 && ctx.cycle.elapsed.nanoseconds() >= this->deadline_ns)
                this->deadline_ns = ctx.cycle.elapsed.nanoseconds() + advance;
        }
        std::this_thread::sleep_for(this->work.chrono());
        const auto d = x::telem::TimeSpan(this->deadline_ns.load());
        if (d != x::telem::TimeSpan::max()) ctx.set_deadline(d, this->span);
        return x::errors::NIL;
    }

    void reset(node::Context &) override {}

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }
};

/// @brief Creates a runtime with a DeadlineNode for testing timeout conversion.
struct DeadlineRuntimeFixture {
    std::shared_ptr<Runtime> runtime;
    testutil::MockLoop *loop;
    DeadlineNode *node;

    static DeadlineRuntimeFixture create(
        const x::telem::TimeSpan deadline,
        const x::telem::TimeSpan work = x::telem::TimeSpan(0),
        const x::telem::TimeSpan span = x::telem::SECOND
    ) {
        auto mock_loop = std::make_unique<testutil::MockLoop>();
        auto *loop_ptr = mock_loop.get();

        auto deadline_node = std::make_unique<DeadlineNode>(deadline, work, span);
        auto *node_ptr = deadline_node.get();

        auto prog = arc::ir::testutil::Builder()
                        .node("deadline")
                        .strata({{"deadline"}})
                        .build();

        std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
        node_impls["deadline"] = std::move(deadline_node);
        auto rt = create_runtime(prog, node_impls, std::move(mock_loop));

        return {rt, loop_ptr, node_ptr};
    }
};

/// @brief Mock node that reserves three stamps and records its cycle stamp each run.
struct ReserveNode final : public node::Node {
    std::mutex mu;
    std::vector<x::telem::Timestamp> cycle_stamps;

    x::errors::Error next(node::Context &ctx) override {
        ctx.mark_self_changed();
        ctx.reserve_stamps(3);
        std::lock_guard lock(this->mu);
        this->cycle_stamps.push_back(ctx.cycle.now);
        return x::errors::NIL;
    }

    void reset(node::Context &) override {}

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }

    size_t cycles() {
        std::lock_guard lock(this->mu);
        return this->cycle_stamps.size();
    }
};

/// @brief The next cycle's stamp must land above every stamp a node reserved.
TEST(RuntimeClockTest, ResumesAboveReservedStamps) {
    auto mock_loop = std::make_unique<testutil::MockLoop>();
    auto reserve_node = std::make_unique<ReserveNode>();
    auto *node_ptr = reserve_node.get();
    auto prog = arc::ir::testutil::Builder()
                    .node("reserve")
                    .strata({{"reserve"}})
                    .build();
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    node_impls["reserve"] = std::move(reserve_node);
    const auto start = x::telem::Timestamp(10 * x::telem::SECOND);
    auto cfg = runtime_config();
    cfg.now = [start] { return start; };
    auto runtime = create_runtime(prog, node_impls, std::move(mock_loop), cfg);
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(node_ptr->cycles(), 2);
    ASSERT_TRUE(runtime->stop());
    std::lock_guard lock(node_ptr->mu);
    EXPECT_EQ(node_ptr->cycle_stamps[0], start);
    EXPECT_EQ(node_ptr->cycle_stamps[1], start + int64_t{3});
}

/// @brief A due timer should fire even when every wake is an input wake.
TEST(RuntimeDeadlineTest, DueTimerFiresOnAnInputWake) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(x::telem::TimeSpan(0));
    loop->wake_reason = loop::WakeReason::Input;
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(node->timer_ticks.load(), 3);
    ASSERT_TRUE(runtime->stop());
}

/// @brief it should fire a due timer on each cycle of a frame with many series.
TEST(RuntimeDeadlineTest, DueTimerFiresInsideAFrame) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(x::telem::TimeSpan(0));
    loop->wake_reason = loop::WakeReason::Input;
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&, rt = runtime] { rt->stop(); });
    x::telem::Frame frame(100);
    for (int i = 0; i < 100; i++)
        frame.emplace(1, x::telem::Series(1.0));
    ASSERT_NIL(runtime->write(std::move(frame)));
    ASSERT_EVENTUALLY_GE(node->runs.load(), 101);
    ASSERT_TRUE(runtime->stop());
    EXPECT_EQ(node->timer_ticks.load(), node->runs.load());
}

/// @brief A due deadline should give one timer tick, not one per input cycle after it,
/// while a burst of input keeps the runtime busy.
TEST(RuntimeDeadlineTest, DueTimerTicksOncePerDeadline) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(
        50 * x::telem::MILLISECOND
    );
    node->advance_ns = x::telem::SECOND.nanoseconds();
    loop->wake_reason = loop::WakeReason::Input;
    ASSERT_TRUE(runtime->start());
    const auto sw = x::telem::Stopwatch();
    while (sw.elapsed() < 300 * x::telem::MILLISECOND)
        runtime->write(x::telem::Frame());
    ASSERT_TRUE(runtime->stop());
    EXPECT_EQ(node->timer_ticks.load(), 2);
}

/// @brief With no deadline, an input wake should never become a timer tick.
TEST(RuntimeDeadlineTest, NoDeadlineInputWakeIsNotATimerTick) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(
        x::telem::TimeSpan::max()
    );
    loop->wake_reason = loop::WakeReason::Input;
    run_until_waits(*runtime, *loop, 5);
    EXPECT_EQ(node->timer_ticks.load(), 1);
}

/// @brief When no deadline is set, runtime should pass max_timeout=0 (no constraint)
/// on every cycle.
TEST(RuntimeDeadlineTest, NoDeadlinePassesZeroTimeout) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(
        x::telem::TimeSpan::max()
    );
    run_until_waits(*runtime, *loop, 3);

    const auto timeouts = loop->get_max_timeouts();
    ASSERT_GE(timeouts.size(), 3);
    for (const auto &t: timeouts)
        EXPECT_EQ(t, x::telem::TimeSpan(0)) << "Expected 0 (no deadline constraint)";
    for (const auto &s: loop->get_spans())
        EXPECT_EQ(s, x::telem::TimeSpan::max());
}

/// @brief The runtime should pass the span of the timer that owns the deadline.
TEST(RuntimeDeadlineTest, FutureDeadlinePassesItsSpan) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(
        x::telem::SECOND * 10,
        x::telem::TimeSpan(0),
        x::telem::SECOND * 3
    );
    run_until_waits(*runtime, *loop, 3);

    const auto spans = loop->get_spans();
    ASSERT_GE(spans.size(), 3);
    for (const auto &s: spans)
        EXPECT_EQ(s, x::telem::SECOND * 3);
}

/// @brief The timeout should count from the end of the cycle, so that the work of the
/// cycle does not delay the wake.
TEST(RuntimeDeadlineTest, TimeoutExcludesTheWorkOfTheCycle) {
    const auto work = 50 * x::telem::MILLISECOND;
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(
        x::telem::SECOND * 10,
        work
    );
    run_until_waits(*runtime, *loop, 2);

    const auto timeouts = loop->get_max_timeouts();
    ASSERT_GE(timeouts.size(), 2);
    EXPECT_LE(timeouts[1], x::telem::SECOND * 10 - work);
}

/// @brief When a deadline is 10s in the future, runtime should pass a timeout close to
/// 10s that decreases as elapsed time grows. The first cycle runs before the first
/// wait, so the first wait already holds the deadline.
TEST(RuntimeDeadlineTest, FutureDeadlinePassesDecreasingTimeout) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(x::telem::SECOND * 10);
    run_until_waits(*runtime, *loop, 3);

    const auto timeouts = loop->get_max_timeouts();
    ASSERT_GE(timeouts.size(), 3);
    EXPECT_LE(timeouts[0], x::telem::SECOND * 10);
    EXPECT_GT(timeouts[1], x::telem::SECOND * 9);
    for (size_t i = 1; i < timeouts.size(); i++)
        EXPECT_LE(timeouts[i], timeouts[i - 1]);
}

/// @brief When the deadline is always in the past (1ns), runtime should pass 1ns on
/// every cycle.
TEST(RuntimeDeadlineTest, PastDeadlinePassesMinimalTimeout) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(x::telem::TimeSpan(1));
    run_until_waits(*runtime, *loop, 3);

    const auto timeouts = loop->get_max_timeouts();
    ASSERT_GE(timeouts.size(), 3);
    for (const auto &t: timeouts)
        EXPECT_EQ(t, x::telem::TimeSpan(1));
}

TEST(MockLoopTest, WakeReasonIsConfigurable) {
    testutil::MockLoop loop;
    x::breaker::Breaker breaker(x::breaker::Config{});
    breaker.start();

    loop.wake_reason = loop::WakeReason::Timer;
    ASSERT_EQ(loop.wait(breaker), loop::WakeReason::Timer);

    loop.wake_reason = loop::WakeReason::Input;
    ASSERT_EQ(loop.wait(breaker), loop::WakeReason::Input);

    loop.wake_reason = loop::WakeReason::Timeout;
    ASSERT_EQ(loop.wait(breaker), loop::WakeReason::Timeout);

    loop.wake_reason = loop::WakeReason::Shutdown;
    ASSERT_EQ(loop.wait(breaker), loop::WakeReason::Shutdown);

    breaker.stop();
}

/// @brief Mock node that writes one sample to a channel on each of its first runs.
struct WriteNode final : public node::Node {
    std::shared_ptr<stl::channels::State> channels;
    /// @brief how many runs write a sample.
    int writes;
    /// @brief how many runs call the `spin` function of mod.
    int spins;
    std::shared_ptr<wasm::Module> mod;
    int runs = 0;

    WriteNode(
        std::shared_ptr<stl::channels::State> channels,
        const int writes,
        const int spins,
        std::shared_ptr<wasm::Module> mod
    ):
        channels(std::move(channels)),
        writes(writes),
        spins(spins),
        mod(std::move(mod)) {}

    x::errors::Error next(node::Context &ctx) override {
        ctx.mark_self_changed();
        if (this->runs < this->spins) {
            auto [spin, err] = this->mod->func("spin");
            if (err) return err;
            std::vector<wasm::Module::Function::Result> results;
            std::ignore = spin.call({}, results);
        }
        if (this->runs++ >= this->writes) return x::errors::NIL;
        return this->channels->write_value(
            1,
            x::mem::make_local_shared<x::telem::Series>(1.0),
            x::mem::make_local_shared<x::telem::Series>(ctx.cycle.now)
        );
    }

    void reset(node::Context &) override {}

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }
};

/// @brief Mock node that writes one sample to channel 1 at a stamp it reserves, and on
/// its next run one at late.
struct StampNode final : public node::Node {
    std::shared_ptr<stl::channels::State> channels;
    std::optional<x::telem::Timestamp> late;
    int runs = 0;

    StampNode(
        std::shared_ptr<stl::channels::State> channels,
        const std::optional<x::telem::Timestamp> late
    ):
        channels(std::move(channels)), late(late) {}

    x::errors::Error next(node::Context &ctx) override {
        ctx.mark_self_changed();
        this->runs++;
        if (this->runs == 1) return this->write(ctx.reserve_stamps(1));
        if (this->runs == 2 && this->late.has_value())
            return this->write(this->late.value());
        return x::errors::NIL;
    }

    void reset(node::Context &) override {}

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }

private:
    [[nodiscard]] x::errors::Error write(const x::telem::Timestamp stamp) const {
        return this->channels->write_value(
            1,
            x::mem::make_local_shared<x::telem::Series>(1.0),
            x::mem::make_local_shared<x::telem::Series>(stamp)
        );
    }
};

/// @brief it should move a late stamp past two that the clock gave in one cycle.
TEST(RuntimeClockTest, MovesALateStampPastReservedStamps) {
    const auto start = x::telem::Timestamp(10 * x::telem::SECOND);
    auto prog = arc::ir::testutil::Builder()
                    .node("first")
                    .node("second")
                    .strata({{"first", "second"}})
                    .build();
    const auto state = ASSERT_NIL_P(state::State::open(prog));
    const auto channels = channel_state_of(
        {{.key = 1, .data_type = x::telem::FLOAT64_T}},
        {{1}}
    );
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    node_impls["first"] = std::make_unique<StampNode>(channels, std::nullopt);
    node_impls["second"] = std::make_unique<StampNode>(
        channels,
        start - x::telem::SECOND
    );
    auto cfg = runtime_config();
    cfg.now = [start] { return start; };
    const auto runtime = std::make_shared<Runtime>(
        cfg,
        testutil::empty_module(),
        state,
        channels,
        std::make_unique<scheduler::Scheduler>(prog, node_impls),
        std::make_unique<testutil::MockLoop>(),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{},
        std::vector<arc::types::ChannelKey>{1}
    );
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    Output first;
    ASSERT_TRUE(runtime->read(first));
    const auto *time = first.frame.time(0);
    ASSERT_NE(time, nullptr);
    EXPECT_EQ(time->at<int64_t>(0), start.nanoseconds());
    EXPECT_EQ(time->at<int64_t>(1), start.nanoseconds() + 1);
    Output second;
    ASSERT_TRUE(runtime->read(second));
    time = second.frame.time(0);
    ASSERT_NE(time, nullptr);
    EXPECT_EQ(time->at<int64_t>(0), start.nanoseconds() + 2);
}

/// @brief returns true when another series still holds the samples of witness. Takes
/// the samples from witness.
bool take_shared(x::telem::Series &witness) {
    const auto *samples = witness.data();
    // A detach keeps the buffer only when no other series holds it.
    witness.detach_buffer();
    return witness.data() != samples;
}

/// @brief it should keep the memory of a used frame until its own thread runs a cycle,
/// so the caller of reuse never frees it.
TEST(RuntimeReuseTest, FreesAUsedFrameOnItsThread) {
    // The runtime ends after its first cycle, which closes the outputs.
    const auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>(),
        [] { return true; }
    );
    x::telem::Series first(std::vector<double>{1, 2});
    x::telem::Series second(std::vector<double>{3, 4});
    auto before = first.shallow_copy();
    auto after = second.shallow_copy();
    x::telem::Frame used(1, std::move(first));
    used.emplace(2, std::move(second));
    runtime->reuse(std::move(used));
    EXPECT_TRUE(take_shared(before));
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&, rt = runtime] { rt->stop(); });
    Output out;
    ASSERT_FALSE(runtime->read(out));
    EXPECT_FALSE(take_shared(after));
}

/// @brief it should free the used frames that wait when it stops.
TEST(RuntimeReuseTest, FreesUsedFramesOnStop) {
    const auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>(),
        [] { return true; }
    );
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&, rt = runtime] { rt->stop(); });
    Output out;
    ASSERT_FALSE(runtime->read(out));
    x::telem::Series samples(std::vector<double>{1, 2});
    auto witness = samples.shallow_copy();
    runtime->reuse(x::telem::Frame(1, std::move(samples)));
    ASSERT_TRUE(runtime->stop());
    EXPECT_FALSE(take_shared(witness));
}

/// @brief it should fill a used frame with only the samples of the new cycle.
TEST(RuntimeReuseTest, WritesNoOldSamples) {
    const auto start = x::telem::Timestamp(10 * x::telem::SECOND);
    auto prog = arc::ir::testutil::Builder().node("write").strata({{"write"}}).build();
    const auto state = ASSERT_NIL_P(state::State::open(prog));
    const auto channels = channel_state_of(
        {{.key = 1, .data_type = x::telem::FLOAT64_T}},
        {{1}}
    );
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    node_impls["write"] = std::make_unique<WriteNode>(
        channels,
        2,
        0,
        testutil::empty_module()
    );
    auto cfg = runtime_config();
    cfg.now = [start] { return start; };
    const auto runtime = std::make_shared<Runtime>(
        cfg,
        testutil::empty_module(),
        state,
        channels,
        std::make_unique<scheduler::Scheduler>(prog, node_impls),
        std::make_unique<testutil::MockLoop>(),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{},
        std::vector<arc::types::ChannelKey>{1}
    );
    x::telem::Frame used(9, x::telem::Series(std::vector<double>{5, 6}));
    used.emplace_time(3, x::telem::Series(x::telem::Timestamp(1)));
    runtime->reuse(std::move(used));
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    for (int i = 0; i < 2; i++) {
        Output out;
        ASSERT_TRUE(runtime->read(out));
        EXPECT_EQ(*out.frame.channels, std::vector<types::ChannelKey>{1});
        ASSERT_EQ(out.frame.series->at(0).size(), 1);
        EXPECT_EQ(out.frame.at<double>(1, 0), 1.0);
        ASSERT_EQ(out.frame.times->size(), 1);
        EXPECT_NE(out.frame.time(0), nullptr);
        runtime->reuse(std::move(out.frame));
    }
}

/// @brief a runtime that is never started, with a WriteNode as its only node.
struct ComputeFixture {
    std::shared_ptr<Runtime> runtime;
    WriteNode *node;

    /// @param spins how many runs of the node use the whole loop budget.
    static ComputeFixture create(const int writes, const int spins = 0) {
        auto prog = arc::ir::testutil::Builder()
                        .node("write")
                        .strata({{"write"}})
                        .build();
        auto [state, open_err] = state::State::open(prog);
        if (open_err) throw std::runtime_error(open_err.message());
        const auto channels = channel_state_of(
            {{.key = 1, .data_type = x::telem::FLOAT64_T}}
        );
        auto mod = spins > 0 ? testutil::spin_module() : testutil::empty_module();
        auto write_node = std::make_unique<WriteNode>(channels, writes, spins, mod);
        auto *node_ptr = write_node.get();
        std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
        node_impls["write"] = std::move(write_node);
        auto rt = std::make_shared<Runtime>(
            Config{},
            mod,
            state,
            channels,
            std::make_unique<scheduler::Scheduler>(prog, node_impls),
            std::make_unique<testutil::MockLoop>(),
            make_time_module(),
            std::vector<arc::types::ChannelKey>{},
            std::vector<arc::types::ChannelKey>{1}
        );
        return {rt, node_ptr};
    }
};

/// @brief it should report a channel once when its samples lose their fraction.
/// @brief it should warn once of a channel whose samples lost their times.
TEST(RuntimeSkipTest, ReportsAChannelOnce) {
    std::mutex mu;
    std::vector<std::pair<std::string, std::string>> reports;
    auto cfg = runtime_config();
    cfg.report = [&](const std::string &message, const std::string &description) {
        const std::lock_guard lock(mu);
        reports.emplace_back(message, description);
    };
    const auto prog = arc::ir::testutil::Builder().build();
    const auto state = ASSERT_NIL_P(state::State::open(prog));
    const auto channels = channel_state_of(
        {{.key = 1, .data_type = x::telem::INT64_T, .name = "valve"},
         {.key = 2, .data_type = x::telem::INT64_T}}
    );
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    Runtime rt(
        cfg,
        testutil::empty_module(),
        state,
        channels,
        std::make_unique<scheduler::Scheduler>(prog, node_impls),
        std::make_unique<testutil::MockLoop>(),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{1, 2},
        std::vector<arc::types::ChannelKey>{}
    );
    const auto on_clock = [](const std::uint64_t alignment) {
        x::telem::Series series(static_cast<std::int64_t>(alignment));
        series.alignment = x::telem::Alignment(alignment);
        series.clock = 7;
        return series;
    };
    ASSERT_TRUE(rt.start());
    std::uint64_t alignment = 0;
    for (const auto key: {1U, 1U, 2U}) {
        ASSERT_NIL(rt.write(x::telem::Frame(key, on_clock(alignment))));
        x::telem::Frame passed;
        passed.emplace_time(x::telem::NO_GROUP, on_clock(alignment + 1));
        ASSERT_NIL(rt.write(std::move(passed)));
        alignment += 2;
    }
    const auto count = [&] {
        const std::lock_guard lock(mu);
        return reports.size();
    };
    ASSERT_EVENTUALLY_EQ(count(), 2);
    ASSERT_TRUE(rt.stop());
    for (const auto &[message, _]: reports)
        EXPECT_EQ(message, "Skipped samples of a channel");
    EXPECT_EQ(
        reports[0].second,
        "The automation may have left out some samples of valve (1), because their "
        "times did not arrive. The stored data is complete. Check the writer that "
        "gives the times of valve."
    );
    EXPECT_EQ(
        reports[1].second,
        "The automation may have left out some samples of channel 2, because their "
        "times did not arrive. The stored data is complete. Check the writer that "
        "gives the times of channel 2."
    );
}

TEST(RuntimeTruncationTest, ReportsAChannelOnce) {
    std::mutex mu;
    std::vector<std::pair<std::string, std::string>> reports;
    auto cfg = runtime_config();
    cfg.report = [&](const std::string &message, const std::string &description) {
        const std::lock_guard lock(mu);
        reports.emplace_back(message, description);
    };
    const auto prog = arc::ir::testutil::Builder().build();
    const auto state = ASSERT_NIL_P(state::State::open(prog));
    const auto channels = channel_state_of(
        {{.key = 1, .data_type = x::telem::INT64_T, .name = "valve"},
         {.key = 2, .data_type = x::telem::INT64_T, .name = "pump"}}
    );
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    Runtime rt(
        cfg,
        testutil::empty_module(),
        state,
        channels,
        std::make_unique<scheduler::Scheduler>(prog, node_impls),
        std::make_unique<testutil::MockLoop>(),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{1, 2},
        std::vector<arc::types::ChannelKey>{}
    );
    ASSERT_TRUE(rt.start());
    for (const auto key: {1U, 1U, 2U})
        ASSERT_NIL(rt.write(x::telem::Frame(key, x::telem::Series(2.5F))));
    const auto count = [&] {
        const std::lock_guard lock(mu);
        return reports.size();
    };
    ASSERT_EVENTUALLY_EQ(count(), 2);
    ASSERT_TRUE(rt.stop());
    EXPECT_EQ(reports[0].first, "Channel data type changed");
    EXPECT_EQ(
        reports[0].second,
        "The channel valve (1) now holds float32 samples, but the automation reads "
        "them as int64 and drops their fractions. Deploy the automation to read the "
        "new type."
    );
    EXPECT_NE(reports[1].second.find("channel pump (2)"), std::string::npos);
}

/// @brief it should run cycles until one writes nothing, and return every write.
TEST(RuntimeComputeTest, RunsUntilACycleWritesNothing) {
    auto [runtime, node] = ComputeFixture::create(3);
    const auto out = runtime->compute(x::telem::Frame{});
    EXPECT_EQ(out.size(), 3);
    EXPECT_EQ(node->runs, 4);
}

/// @brief it should end a computation whose cycle uses its whole loop budget, and run
/// again on the next call.
TEST(RuntimeComputeTest, LoopBudgetEndsTheComputation) {
    auto [runtime, node] = ComputeFixture::create(3, 2);
    EXPECT_TRUE(runtime->compute(x::telem::Frame{}).empty());
    EXPECT_EQ(node->runs, 1);
    EXPECT_TRUE(runtime->compute(x::telem::Frame{}).empty());
    EXPECT_EQ(node->runs, 2);
}

/// @brief it should discard the writes of a cycle that uses its whole loop budget.
TEST(RuntimeComputeTest, LoopBudgetDiscardsWrites) {
    auto [runtime, node] = ComputeFixture::create(1, 1);
    EXPECT_TRUE(runtime->compute(x::telem::Frame{}).empty());
    EXPECT_TRUE(runtime->compute(x::telem::Frame{}).empty());
    EXPECT_EQ(node->runs, 2);
}

/// @brief runs a program that copies channel 1 to channel 3 on frames, and sets copied
/// to the values that it writes. When stored is true, channel 3 is a stored channel, so
/// each output holds the time of its samples.
void copy_frames(
    std::vector<x::telem::Frame> frames,
    std::vector<double> &copied,
    const bool stored = false
) {
    const auto param =
        [](const std::string &name, const types::Kind kind, const nlohmann::json &v) {
            types::Param p;
            p.name = name;
            p.type.kind = kind;
            p.value = v;
            return p;
        };
    ir::Node on, write;
    on.key = "sum", on.type = "on";
    // A node that reads no channel gets one cycle for each start only.
    on.channels.read[1] = "sum";
    on.inputs.push_back(param("channel", types::Kind::U32, 1U));
    on.outputs.push_back(param(ir::default_output_param, types::Kind::F64, nullptr));
    write.key = "out", write.type = "write";
    write.inputs.push_back(param(ir::default_input_param, types::Kind::F64, nullptr));
    write.inputs.push_back(param("channel", types::Kind::U32, 3U));
    write.outputs.push_back(param(ir::default_output_param, types::Kind::U8, nullptr));
    auto prog = arc::ir::testutil::Builder()
                    .edge(
                        "sum",
                        ir::default_output_param,
                        "out",
                        ir::default_input_param
                    )
                    .strata({{"sum"}, {"out"}})
                    .build();
    prog.nodes = {on, write};
    const std::vector<stl::channels::Digest> digests{
        {.key = 1, .data_type = x::telem::FLOAT64_T, .is_virtual = true},
        {.key = 3, .data_type = x::telem::FLOAT64_T, .is_virtual = !stored},
    };
    const auto state = ASSERT_NIL_P(state::State::open(prog));
    const auto channels = std::make_shared<stl::channels::State>(
        digests,
        stl::channels::create_groups(digests, {3}, {})
    );
    stl::channels::Module module(channels, nullptr);
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    for (const auto &n: prog.nodes)
        node_impls[n.key] = ASSERT_NIL_P(
            module.create(node::Config(prog, n, ASSERT_NIL_P(state->node(n.key))))
        );
    auto loop = std::make_unique<testutil::MockLoop>();
    auto &waits = loop->wait_count;
    Runtime runtime(
        runtime_config(),
        testutil::empty_module(),
        state,
        channels,
        std::make_unique<scheduler::Scheduler>(prog, node_impls),
        std::move(loop),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{1},
        std::vector<arc::types::ChannelKey>{3}
    );
    ASSERT_TRUE(runtime.start());
    x::defer::defer stop([&] { runtime.stop(); });
    for (auto &frame: frames)
        ASSERT_NIL(runtime.write(std::move(frame)));
    // The runtime waits only when it has taken all of its input.
    const auto before = waits.load();
    ASSERT_EVENTUALLY_GE(waits.load(), before + 2);
    ASSERT_TRUE(runtime.stop());
    Output out;
    while (runtime.read(out)) {
        EXPECT_EQ(out.frame.has_times(), stored);
        for (const auto &[key, series]: out.frame)
            if (key == 3)
                for (const auto v: series.values<double>())
                    copied.push_back(v);
    }
}

/// @brief it should pass on every output of a calculation of two slow inputs, which
/// come in one frame as series whose alignments step by 2.
TEST(RuntimeSeriesTest, ReadsEachOutputOfACalculationOfTwoSlowInputs) {
    const auto frame_of = [&](const std::vector<int> &sums) {
        x::telem::Frame frame(sums.size());
        for (const auto i: sums) {
            x::telem::Series data(11.0 * i);
            x::telem::Series time(x::telem::Timestamp(0) + x::telem::SECOND * i);
            data.clock = time.clock = 9;
            data.alignment = time.alignment = x::telem::Alignment(
                2 * static_cast<std::uint64_t>(i)
            );
            frame.emplace(1, std::move(data));
            frame.emplace_time(x::telem::NO_GROUP, std::move(time));
        }
        return frame;
    };
    std::vector<x::telem::Frame> frames;
    frames.push_back(frame_of({1, 2, 3}));
    frames.push_back(frame_of({4, 5, 6}));
    frames.push_back(frame_of({7}));
    std::vector<double> copied;
    copy_frames(std::move(frames), copied);
    EXPECT_EQ(copied, std::vector<double>({11, 22, 33, 44, 55, 66, 77}));
}

/// @brief it should pass on every series of a frame that has no clock.
TEST(RuntimeSeriesTest, ReadsEachSeriesWithNoClock) {
    std::vector<x::telem::Frame> frames;
    std::uint64_t alignment = 0;
    for (const auto &values: {std::vector{1.0, 2.0, 3.0, 4.0}, std::vector{5.0}}) {
        x::telem::Frame frame(values.size());
        for (const auto v: values) {
            x::telem::Series series(v);
            series.alignment = x::telem::Alignment(alignment++);
            frame.emplace(1, std::move(series));
        }
        frames.push_back(std::move(frame));
    }
    std::vector<double> copied;
    copy_frames(std::move(frames), copied);
    EXPECT_EQ(copied, std::vector<double>({1, 2, 3, 4, 5}));
}

class RuntimeOutputQueueTest : public testing::TestWithParam<bool> {};

/// @brief it should pass on more series of a frame than its output queue has room for,
/// to a virtual and to a stored channel.
TEST_P(RuntimeOutputQueueTest, SendsEachOutputOfALargeFrame) {
    const auto count = runtime_config().output_queue_capacity * 2;
    x::telem::Frame frame(count);
    std::vector<double> expected;
    for (std::size_t i = 0; i < count; i++) {
        x::telem::Series series(static_cast<double>(i));
        series.alignment = x::telem::Alignment(i);
        frame.emplace(1, std::move(series));
        expected.push_back(static_cast<double>(i));
    }
    std::vector<x::telem::Frame> frames;
    frames.push_back(std::move(frame));
    std::vector<double> copied;
    copy_frames(std::move(frames), copied, GetParam());
    EXPECT_EQ(copied, expected);
}

INSTANTIATE_TEST_SUITE_P(Stored, RuntimeOutputQueueTest, testing::Bool());

/// @brief a node that copies each new value of channel 1 to channel 3, and ends the
/// program at the value 3: with the loop budget of mod when it has one, else with
/// ended.
struct EndNode final : public node::Node {
    std::shared_ptr<stl::channels::State> channels;
    std::shared_ptr<wasm::Module> mod;
    std::atomic<bool> &ended;
    double last = 0;

    EndNode(
        std::shared_ptr<stl::channels::State> channels,
        std::shared_ptr<wasm::Module> mod,
        std::atomic<bool> &ended
    ):
        channels(std::move(channels)), mod(std::move(mod)), ended(ended) {}

    x::errors::Error next(node::Context &ctx) override {
        ctx.mark_self_changed();
        const auto *newest = this->channels->newest(1);
        if (newest == nullptr || newest->at<double>(-1) == this->last)
            return x::errors::NIL;
        this->last = newest->at<double>(-1);
        this->channels->write_value(
            3,
            x::mem::make_local_shared<x::telem::Series>(this->last)
        );
        if (this->last != 3) return x::errors::NIL;
        if (this->mod != nullptr) {
            auto [spin, err] = this->mod->func("spin");
            if (err) return err;
            std::vector<wasm::Module::Function::Result> results;
            std::ignore = spin.call({}, results);
        }
        this->ended = true;
        return x::errors::NIL;
    }

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }
};

/// @brief creates a runtime with an EndNode as its only node. See EndNode.
std::shared_ptr<Runtime> create_end_runtime(
    const Config &cfg,
    const std::shared_ptr<wasm::Module> &spin,
    std::atomic<bool> &ended
) {
    auto prog = arc::ir::testutil::Builder().node("end").strata({{"end"}}).build();
    const auto state = ASSERT_NIL_P(state::State::open(prog));
    const auto channels = channel_state_of(
        {{.key = 1, .data_type = x::telem::FLOAT64_T, .is_virtual = true},
         {.key = 3, .data_type = x::telem::FLOAT64_T, .is_virtual = true}}
    );
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    node_impls["end"] = std::make_unique<EndNode>(channels, spin, ended);
    return std::make_shared<Runtime>(
        cfg,
        spin == nullptr ? testutil::empty_module() : spin,
        state,
        channels,
        std::make_unique<scheduler::Scheduler>(prog, node_impls),
        std::make_unique<testutil::MockLoop>(),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{1},
        std::vector<arc::types::ChannelKey>{3}
    );
}

/// @brief runs runtime, which holds an EndNode, on a frame with the values 1 to 5 of
/// channel 1, each as its own series, until ended is true.
void run_end_frame(Runtime &runtime, const std::atomic<bool> &ended) {
    ASSERT_TRUE(runtime.start());
    x::defer::defer stop([&] { runtime.stop(); });
    x::telem::Frame frame(5);
    for (const auto v: {1.0, 2.0, 3.0, 4.0, 5.0})
        frame.emplace(1, x::telem::Series(v));
    ASSERT_NIL(runtime.write(std::move(frame)));
    ASSERT_EVENTUALLY_TRUE(ended.load());
    ASSERT_TRUE(runtime.stop());
}

/// @brief returns the values that a stopped runtime with an EndNode has yet to give.
std::vector<double> read_rest(Runtime &runtime) {
    std::vector<double> values;
    Output out;
    while (runtime.read(out))
        for (const auto v: out.frame.series->at(0).values<double>())
            values.push_back(v);
    return values;
}

/// @brief it should send the outputs up to an exit in the middle of a frame, and read
/// no later series.
TEST(RuntimeSeriesTest, ExitEndsAFrame) {
    std::atomic<bool> ended = false;
    auto cfg = runtime_config();
    cfg.exited = [&ended] { return ended.load(); };
    const auto runtime = create_end_runtime(cfg, nullptr, ended);
    run_end_frame(*runtime, ended);
    EXPECT_EQ(read_rest(*runtime), std::vector<double>({1, 2, 3}));
}

/// @brief it should send the outputs before a cycle that uses the whole loop budget in
/// the middle of a frame, and read no later series.
TEST(RuntimeSeriesTest, LoopBudgetEndsAFrame) {
    std::atomic<bool> ended = false;
    const auto runtime = create_end_runtime(
        runtime_config(),
        testutil::spin_module(),
        ended
    );
    run_end_frame(*runtime, ended);
    EXPECT_EQ(read_rest(*runtime), std::vector<double>({1, 2}));
}

/// @brief it should drop the outputs of a frame that no one read before a restart.
TEST(RuntimeSeriesTest, RestartDropsUnreadOutputs) {
    std::atomic<bool> ended = false;
    const auto runtime = create_end_runtime(runtime_config(), nullptr, ended);
    run_end_frame(*runtime, ended);
    Output out;
    ASSERT_TRUE(runtime->read(out));
    EXPECT_EQ(out.frame.at<double>(3, 0), 1);
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());
    EXPECT_EQ(read_rest(*runtime), std::vector<double>{});
}
}
