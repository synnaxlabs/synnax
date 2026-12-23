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
    const auto state = ASSERT_NIL_P(
        state::State::open(state::Config{.ir = prog, .channels = {}})
    );
    return std::make_shared<Runtime>(
        cfg,
        testutil::empty_module(),
        state,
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
Config authority_config(const std::vector<state::ChannelDigest> &digests) {
    Config cfg{
        .program = {},
        .retrieve_channels = [digests](const std::vector<types::ChannelKey> &keys)
            -> std::pair<std::vector<state::ChannelDigest>, x::errors::Error> {
            std::vector<state::ChannelDigest> found;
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

/// @brief it should load a channel that only an authority names as an output, with its
/// index among the channels it writes.
TEST(RuntimeTest, LoadWritesAChannelThatOnlyAnAuthorityNames) {
    const auto rt = ASSERT_NIL_P(load(authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 6},
    })));
    EXPECT_EQ(rt->write_channels, std::vector<types::ChannelKey>({5, 6}));
}

/// @brief it should load an output with no index.
TEST(RuntimeTest, LoadWritesAChannelWithNoIndex) {
    const auto rt = ASSERT_NIL_P(load(authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 7, .data_type = x::telem::FLOAT64_T, .index = 0, .is_virtual = true},
    })));
    EXPECT_EQ(rt->write_channels, std::vector<types::ChannelKey>({5, 7}));
}

/// @brief it should declare a time group for a stored output with no index, and none
/// for outputs on an index.
TEST(RuntimeTest, LoadDeclaresATimeGroupForAStoredOutputWithNoIndex) {
    const auto rt = ASSERT_NIL_P(load(authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 6},
        {.key = 8, .data_type = x::telem::FLOAT64_T, .index = 0},
    })));
    EXPECT_EQ(rt->time_groups, std::vector<std::vector<types::ChannelKey>>({{8}}));
}

/// @brief it should declare a time group for each stored output with no index, and none
/// for an output on an index beside them.
TEST(RuntimeTest, LoadDeclaresATimeGroupForEachStoredOutputWithNoIndex) {
    const auto rt = ASSERT_NIL_P(load(authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 6},
        {.key = 8, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 9, .data_type = x::telem::FLOAT64_T, .index = 0},
    })));
    EXPECT_EQ(rt->write_channels, std::vector<types::ChannelKey>({5, 6, 8, 9}));
    EXPECT_EQ(rt->time_groups, std::vector<std::vector<types::ChannelKey>>({{8}, {9}}));
}

/// @brief it should declare one time group for the stored outputs with no index that a
/// compiled time group holds, and a group of its own for any other.
TEST(RuntimeTest, LoadMergesTheOutputsOfACompiledTimeGroup) {
    auto cfg = authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 8, .data_type = x::telem::FLOAT64_T, .index = 0},
        {.key = 9, .data_type = x::telem::FLOAT64_T, .index = 0},
    });
    cfg.program.time_groups = std::vector<arc::ir::TimeGroup>{{.channels = {5, 8}}};
    const auto rt = ASSERT_NIL_P(load(cfg));
    EXPECT_EQ(
        rt->time_groups,
        std::vector<std::vector<types::ChannelKey>>({{5, 8}, {9}})
    );
}

/// @brief it should ask once for a stored channel with no index that the program reads
/// and writes, and declare it in one time group.
TEST(RuntimeTest, LoadDeclaresOneTimeGroupForAnOutputThatTheProgramReads) {
    auto cfg = authority_config({
        {.key = 8, .data_type = x::telem::FLOAT64_T, .index = 0},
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

/// @brief it should declare no time group when every output has an index.
TEST(RuntimeTest, LoadDeclaresNoTimeGroupForOutputsOnAnIndex) {
    const auto rt = ASSERT_NIL_P(load(authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 6},
    })));
    EXPECT_TRUE(rt->time_groups.empty());
}

/// @brief it should name the compiled type of each output that is not an index, and
/// no type for an index, written or not.
TEST(RuntimeTest, LoadNamesTheTypesOfTheOutputs) {
    const auto rt = ASSERT_NIL_P(load(authority_config({
        {.key = 5, .data_type = x::telem::FLOAT64_T, .index = 6},
        {.key = 6, .data_type = x::telem::TIMESTAMP_T, .index = 6},
        {.key = 8, .data_type = x::telem::INT32_T, .index = 0},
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

    [[nodiscard]] bool has_truthy_sample(size_t) const override { return false; }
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

    [[nodiscard]] bool has_truthy_sample(size_t) const override { return false; }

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
    state::Node state;
    /// @brief how many runs write a sample.
    int writes;
    /// @brief how many runs call the `spin` function of mod.
    int spins;
    std::shared_ptr<wasm::Module> mod;
    int runs = 0;

    WriteNode(
        state::Node &&state,
        const int writes,
        const int spins,
        std::shared_ptr<wasm::Module> mod
    ):
        state(std::move(state)), writes(writes), spins(spins), mod(std::move(mod)) {}

    x::errors::Error next(node::Context &ctx) override {
        ctx.mark_self_changed();
        if (this->runs < this->spins) {
            auto [spin, err] = this->mod->func("spin");
            if (err) return err;
            std::vector<wasm::Module::Function::Result> results;
            std::ignore = spin.call({}, results);
        }
        if (this->runs++ >= this->writes) return x::errors::NIL;
        return this->state.write_series(
            1,
            x::mem::make_local_shared<x::telem::Series>(1.0),
            x::mem::make_local_shared<x::telem::Series>(ctx.cycle.now)
        );
    }

    void reset(node::Context &) override {}

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }

    [[nodiscard]] bool has_truthy_sample(size_t) const override { return false; }
};

/// @brief Mock node that writes one sample to channel 1 at a stamp it reserves, and on
/// its next run one at late.
struct StampNode final : public node::Node {
    state::Node state;
    std::optional<x::telem::Timestamp> late;
    int runs = 0;

    StampNode(state::Node &&state, const std::optional<x::telem::Timestamp> late):
        state(std::move(state)), late(late) {}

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

    [[nodiscard]] bool has_truthy_sample(size_t) const override { return false; }

private:
    [[nodiscard]] x::errors::Error write(const x::telem::Timestamp stamp) const {
        return this->state.write_series(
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
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = prog,
                .channels =
                    {
                        {.key = 1, .data_type = x::telem::FLOAT64_T, .index = 2},
                        {.key = 2, .data_type = x::telem::TIMESTAMP_T, .index = 2},
                    },
                .groups = {{.channels = {1}, .clock = 2}},
            }
        )
    );
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    node_impls["first"] = std::make_unique<StampNode>(
        ASSERT_NIL_P(state->node("first")),
        std::nullopt
    );
    node_impls["second"] = std::make_unique<StampNode>(
        ASSERT_NIL_P(state->node("second")),
        start - x::telem::SECOND
    );
    auto cfg = runtime_config();
    cfg.now = [start] { return start; };
    const auto runtime = std::make_shared<Runtime>(
        cfg,
        testutil::empty_module(),
        state,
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
    EXPECT_EQ(first.frame.at<int64_t>(2, 0), start.nanoseconds());
    EXPECT_EQ(first.frame.at<int64_t>(2, 1), start.nanoseconds() + 1);
    Output second;
    ASSERT_TRUE(runtime->read(second));
    EXPECT_EQ(second.frame.at<int64_t>(2, 0), start.nanoseconds() + 2);
}

/// @brief Mock node that stands for a function body: each run reads channels 1 and 2,
/// keeps what it read, and writes the value of channel 1 to channel 3.
struct ReadNode final : public node::Node {
    state::Node state;
    std::shared_ptr<stl::channels::State> channels;
    std::mutex mu;
    std::vector<std::pair<double, double>> reads;

    ReadNode(state::Node &&state, std::shared_ptr<stl::channels::State> channels):
        state(std::move(state)), channels(std::move(channels)) {}

    x::errors::Error next(node::Context &) override {
        const auto *first = this->channels->read_selected(1);
        const auto *second = this->channels->read_selected(2);
        if (first == nullptr || second == nullptr) return x::errors::NIL;
        const std::lock_guard lock(this->mu);
        this->reads.emplace_back(first->at<double>(-1), second->at<double>(-1));
        return this->state.write_series(
            3,
            x::mem::make_local_shared<x::telem::Series>(first->at<double>(-1)),
            x::mem::make_local_shared<x::telem::Series>(x::telem::TIMESTAMP_T, 0)
        );
    }

    void reset(node::Context &) override {}

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }

    [[nodiscard]] bool has_truthy_sample(size_t) const override { return false; }

    /// @brief returns what each run read, in order.
    std::vector<std::pair<double, double>> snapshot() {
        const std::lock_guard lock(this->mu);
        return this->reads;
    }
};

/// @brief a runtime with a ReadNode as its only node.
struct ReadFixture {
    std::shared_ptr<Runtime> runtime;
    ReadNode *node;

    /// @param cfg the config of the runtime.
    static ReadFixture create(const Config &cfg = runtime_config()) {
        auto
            prog = arc::ir::testutil::Builder().node("read").strata({{"read"}}).build();
        // A node that reads no channel gets one cycle for each start only.
        prog.nodes[0].channels.read[1] = "first";
        std::vector<stl::channels::Digest> digests;
        for (const types::ChannelKey key: {1, 2, 3})
            digests.push_back(
                {.key = key, .data_type = x::telem::FLOAT64_T, .is_virtual = true}
            );
        auto channels = std::make_shared<stl::channels::State>(
            digests,
            std::vector<stl::channels::Group>{}
        );
        const auto state = ASSERT_NIL_P(
            state::State::open(
                state::Config{.ir = prog, .channels = digests},
                channels,
                std::make_shared<stl::strings::State>(),
                std::make_shared<stl::series::State>(),
                std::make_shared<stl::stateful::Variables>()
            )
        );
        auto read = std::make_unique<ReadNode>(
            ASSERT_NIL_P(state->node("read")),
            channels
        );
        auto *node = read.get();
        std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
        node_impls["read"] = std::move(read);
        auto runtime = std::make_shared<Runtime>(
            cfg,
            testutil::empty_module(),
            state,
            std::make_unique<scheduler::Scheduler>(prog, node_impls),
            std::make_unique<testutil::MockLoop>(),
            make_time_module(),
            std::vector<arc::types::ChannelKey>{1, 2},
            std::vector<arc::types::ChannelKey>{3}
        );
        return {.runtime = std::move(runtime), .node = node};
    }

    /// @brief writes one frame that brings one series for each value of each channel.
    void write(const std::vector<double> &first, const std::vector<double> &second) {
        x::telem::Frame frame(first.size() + second.size());
        for (const auto v: first)
            frame.emplace(1, x::telem::Series(v));
        for (const auto v: second)
            frame.emplace(2, x::telem::Series(v));
        ASSERT_NIL(this->runtime->write(std::move(frame)));
    }

    /// @brief stops the runtime and returns each sample that it sent on channel 3.
    std::vector<double> sent() {
        EXPECT_TRUE(this->runtime->stop());
        std::vector<double> values;
        Output out;
        while (this->runtime->read(out))
            for (const auto &[key, series]: out.frame)
                if (key == 3) values.push_back(series.at<double>(-1));
        return values;
    }
};

using Reads = std::vector<std::pair<double, double>>;

/// @brief it should give each series of a frame its own cycle, in which a body reads
/// that series, or the newest one of a channel that got fewer, and send the output of
/// each cycle.
TEST(RuntimeSeriesTest, GivesEachSeriesOfAFrameItsOwnCycle) {
    auto fixture = ReadFixture::create();
    ASSERT_TRUE(fixture.runtime->start());
    x::defer::defer stop([&] { fixture.runtime->stop(); });
    fixture.write({1, 2, 3}, {10});
    ASSERT_EVENTUALLY_GE(fixture.node->snapshot().size(), 3);
    const auto reads = fixture.node->snapshot();
    EXPECT_EQ(
        Reads(reads.begin(), reads.begin() + 3),
        Reads({{1, 10}, {2, 10}, {3, 10}})
    );
    const auto sent = fixture.sent();
    ASSERT_GE(sent.size(), 3);
    EXPECT_EQ(
        std::vector<double>(sent.begin(), sent.begin() + 3),
        std::vector<double>({1, 2, 3})
    );
}

/// @brief it should read the newest series of each channel again in a cycle after a
/// frame that brought several.
TEST(RuntimeSeriesTest, ReadsTheNewestSeriesAfterTheFrame) {
    auto fixture = ReadFixture::create();
    ASSERT_TRUE(fixture.runtime->start());
    x::defer::defer stop([&] { fixture.runtime->stop(); });
    fixture.write({1, 2}, {10, 20});
    ASSERT_EVENTUALLY_GE(fixture.node->snapshot().size(), 2);
    fixture.write({}, {30});
    const Reads last{{2, 30}};
    ASSERT_EVENTUALLY_TRUE(fixture.node->snapshot().back() == last.back());
    for (const auto &[first, second]: fixture.node->snapshot())
        EXPECT_TRUE(second == 10 || first == 2) << first << " " << second;
}

/// @brief it should give no cycle to the series after the one whose cycle exits, and
/// still send the output of that cycle.
TEST(RuntimeSeriesTest, GivesNoCycleAfterTheOneThatExits) {
    ReadNode *node = nullptr;
    auto cfg = runtime_config();
    cfg.exited = [&node] { return node->snapshot().size() == 2; };
    auto fixture = ReadFixture::create(cfg);
    node = fixture.node;
    ASSERT_TRUE(fixture.runtime->start());
    fixture.write({1, 2, 3}, {10});
    ASSERT_EVENTUALLY_EQ(node->snapshot().size(), 2);
    std::vector<double> sent;
    Output out;
    while (fixture.runtime->read(out))
        sent.push_back(out.frame.at<double>(3, 0));
    EXPECT_EQ(sent, std::vector<double>({1, 2}));
    ASSERT_TRUE(fixture.runtime->stop());
    EXPECT_EQ(node->snapshot(), Reads({{1, 10}, {2, 10}}));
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
        auto [state, open_err] = state::State::open(
            state::Config{
                .ir = prog,
                .channels = {{.key = 1, .data_type = x::telem::FLOAT64_T}},
            }
        );
        if (open_err) throw std::runtime_error(open_err.message());
        auto [node_state, err] = state->node("write");
        if (err) throw std::runtime_error(err.message());
        auto mod = spins > 0 ? testutil::spin_module() : testutil::empty_module();
        auto write_node = std::make_unique<WriteNode>(
            std::move(node_state),
            writes,
            spins,
            mod
        );
        auto *node_ptr = write_node.get();
        std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
        node_impls["write"] = std::move(write_node);
        auto rt = std::make_shared<Runtime>(
            Config{},
            mod,
            state,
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
TEST(RuntimeTruncationTest, ReportsAChannelOnce) {
    std::mutex mu;
    std::vector<std::pair<std::string, std::string>> reports;
    auto cfg = runtime_config();
    cfg.report = [&](const std::string &message, const std::string &description) {
        const std::lock_guard lock(mu);
        reports.emplace_back(message, description);
    };
    const auto prog = arc::ir::testutil::Builder().build();
    const auto state = ASSERT_NIL_P(
        state::State::open(
            state::Config{
                .ir = prog,
                .channels = {
                    {.key = 1, .data_type = x::telem::INT64_T, .name = "valve"},
                    {.key = 2, .data_type = x::telem::INT64_T, .name = "pump"}
                },
            }
        )
    );
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    Runtime rt(
        cfg,
        testutil::empty_module(),
        state,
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
}
