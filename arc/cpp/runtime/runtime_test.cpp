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

/// @brief Creates a Runtime for lifecycle testing with MockLoop and minimal components.
/// @param loop Unique pointer to the MockLoop (ownership transferred).
/// @returns Pair of (runtime, raw pointer to loop for inspection).
std::pair<std::shared_ptr<Runtime>, testutil::MockLoop *> create_lifecycle_runtime(
    std::unique_ptr<testutil::MockLoop> loop,
    std::function<bool()> exited = nullptr
) {
    auto *loop_ptr = loop.get();

    state::Config state_cfg{.ir = arc::ir::IR{}, .channels = {}};
    const auto state = ASSERT_NIL_P(state::State::open(state_cfg));

    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    auto scheduler = std::make_unique<scheduler::Scheduler>(arc::ir::IR{}, node_impls);

    Config cfg{
        .program = {},
        .breaker = x::breaker::Config{},
        .retrieve_channels = nullptr,
        .input_queue_capacity = 256,
        .output_queue_capacity = 256,
        .loop = {},
        .exited = std::move(exited),
    };

    auto runtime = std::make_shared<Runtime>(
        cfg,
        testutil::empty_module(),
        state,
        std::move(scheduler),
        std::move(loop),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{},
        std::vector<arc::types::ChannelKey>{},
        arc::runtime::errors::noop_handler
    );
    return {runtime, loop_ptr};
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
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
    ASSERT_TRUE(runtime->start());
    EXPECT_FALSE(runtime->start());
    ASSERT_TRUE(runtime->stop());
}

/// @brief Test that stop() returns false if not running.
TEST(RuntimeLifecycleTest, StopReturnsFalseIfNotRunning) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
    EXPECT_FALSE(runtime->stop());
}

/// @brief Test that stop() returns true when running and calls wake().
TEST(RuntimeLifecycleTest, StopReturnsTrueWhenRunning) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());
    EXPECT_EQ(loop->wake_count, 1);
}

/// @brief it should report running from a start until the stop that follows it.
TEST(RuntimeLifecycleTest, RunningFollowsStartAndStop) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
    EXPECT_FALSE(runtime->running());
    ASSERT_TRUE(runtime->start());
    EXPECT_TRUE(runtime->running());
    ASSERT_TRUE(runtime->stop());
    EXPECT_FALSE(runtime->running());
}

/// @brief Test that runtime can be restarted after stop.
TEST(RuntimeLifecycleTest, RestartSameInstanceSucceeds) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );

    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());

    EXPECT_EQ(loop->start_count, 2);
    EXPECT_EQ(loop->wake_count, 2);
}

/// @brief Test that write() returns closed error after stop.
TEST(RuntimeLifecycleTest, WriteReturnsClosedErrorAfterStop) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());

    auto series = x::telem::Series(x::telem::FLOAT32_T, 1);
    series.write(1.0f);
    auto err = runtime->write(x::telem::Frame(1, std::move(series)));
    EXPECT_TRUE(err.matches(arc::runtime::errors::CLOSED));
}

/// @brief Test that rapid start/stop cycles work without issues.
TEST(RuntimeLifecycleTest, RapidStartStopCycles) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );

    for (int i = 0; i < 10; i++) {
        ASSERT_TRUE(runtime->start()) << "Cycle " << i << " start failed";
        ASSERT_TRUE(runtime->stop()) << "Cycle " << i << " stop failed";
    }

    EXPECT_EQ(loop->start_count, 10);
    EXPECT_EQ(loop->wake_count, 10);
}

/// @brief Test that write succeeds after restart (verifies queue reopened).
TEST(RuntimeLifecycleTest, WriteSucceedsAfterRestart) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );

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
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(loop->watch_count.load(), 1);
    ASSERT_TRUE(runtime->stop());
}

/// @brief Test that loop's wait() is called during run.
TEST(RuntimeLifecycleTest, LoopWaitCalled) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(loop->wait_count.load(), 1);
    ASSERT_TRUE(runtime->stop());
}

/// @brief Test that write works while runtime is running.
TEST(RuntimeLifecycleTest, WriteSucceedsWhileRunning) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
    ASSERT_TRUE(runtime->start());

    auto series = x::telem::Series(x::telem::FLOAT32_T, 1);
    series.write(1.0f);
    ASSERT_NIL(runtime->write(x::telem::Frame(1, std::move(series))));

    ASSERT_TRUE(runtime->stop());
}

/// @brief Test that read() returns false after stop (output queue closed).
TEST(RuntimeLifecycleTest, ReadReturnsFalseAfterStop) {
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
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
    auto [runtime, loop] = create_lifecycle_runtime(
        std::make_unique<testutil::MockLoop>()
    );
    ASSERT_TRUE(runtime->start());
    ASSERT_TRUE(runtime->stop());
    EXPECT_FALSE(runtime->stop()) << "Second stop should return false";
}

TEST(RuntimeLifecycleTest, LoopStartFailureCallsErrorHandler) {
    auto mock = std::make_unique<testutil::MockLoop>();
    mock->start_error = x::errors::Error("epoll_create failed");
    auto *loop_ptr = mock.get();

    state::Config state_cfg{.ir = arc::ir::IR{}, .channels = {}};
    const auto state = ASSERT_NIL_P(state::State::open(state_cfg));
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    auto scheduler = std::make_unique<scheduler::Scheduler>(arc::ir::IR{}, node_impls);

    std::atomic<bool> error_called{false};
    x::errors::Error captured_error;

    Config cfg{
        .program = {},
        .breaker = x::breaker::Config{},
        .retrieve_channels = nullptr,
        .input_queue_capacity = 256,
        .output_queue_capacity = 256,
        .loop = {},
    };

    auto runtime = std::make_shared<Runtime>(
        cfg,
        testutil::empty_module(),
        state,
        std::move(scheduler),
        std::move(mock),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{},
        std::vector<arc::types::ChannelKey>{},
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

        state::Config state_cfg{.ir = prog, .channels = {}};
        const auto state = ASSERT_NIL_P(state::State::open(state_cfg));

        std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
        node_impls["deadline"] = std::move(deadline_node);

        auto scheduler = std::make_unique<scheduler::Scheduler>(prog, node_impls);

        Config cfg{
            .program = {},
            .breaker = x::breaker::Config{},
            .retrieve_channels = nullptr,
            .input_queue_capacity = 256,
            .output_queue_capacity = 256,
            .loop = {},
        };

        auto rt = std::make_shared<Runtime>(
            cfg,
            testutil::empty_module(),
            state,
            std::move(scheduler),
            std::move(mock_loop),
            make_time_module(),
            std::vector<arc::types::ChannelKey>{},
            std::vector<arc::types::ChannelKey>{},
            arc::runtime::errors::noop_handler
        );

        return {rt, loop_ptr, node_ptr};
    }
};

/// @brief Mock node that reserves three stamps and records its cycle stamp each run.
struct ReserveNode final : public node::Node {
    std::mutex mu;
    std::vector<x::telem::TimeStamp> cycle_stamps;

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
    const auto state = ASSERT_NIL_P(
        state::State::open(state::Config{.ir = prog, .channels = {}})
    );
    std::unordered_map<std::string, std::unique_ptr<node::Node>> node_impls;
    node_impls["reserve"] = std::move(reserve_node);
    auto scheduler = std::make_unique<scheduler::Scheduler>(prog, node_impls);
    const auto start = x::telem::TimeStamp(10 * x::telem::SECOND);
    Config cfg{
        .program = {},
        .breaker = x::breaker::Config{},
        .retrieve_channels = nullptr,
        .input_queue_capacity = 256,
        .output_queue_capacity = 256,
        .loop = {},
        .now = [start] { return start; },
    };
    auto runtime = std::make_shared<Runtime>(
        cfg,
        testutil::empty_module(),
        state,
        std::move(scheduler),
        std::move(mock_loop),
        make_time_module(),
        std::vector<arc::types::ChannelKey>{},
        std::vector<arc::types::ChannelKey>{},
        arc::runtime::errors::noop_handler
    );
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
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(loop->wait_count.load(), 5);
    ASSERT_TRUE(runtime->stop());
    EXPECT_EQ(node->timer_ticks.load(), 1);
}

/// @brief When no deadline is set, runtime should pass max_timeout=0 (no constraint)
/// on every cycle.
TEST(RuntimeDeadlineTest, NoDeadlinePassesZeroTimeout) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(
        x::telem::TimeSpan::max()
    );
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(loop->wait_count.load(), 3);
    ASSERT_TRUE(runtime->stop());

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
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(loop->wait_count.load(), 3);
    ASSERT_TRUE(runtime->stop());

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
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(loop->wait_count.load(), 2);
    ASSERT_TRUE(runtime->stop());

    const auto timeouts = loop->get_max_timeouts();
    ASSERT_GE(timeouts.size(), 2);
    EXPECT_LE(timeouts[1], x::telem::SECOND * 10 - work);
}

/// @brief When a deadline is 10s in the future, runtime should pass a timeout close to
/// 10s that decreases as elapsed time grows. The first cycle runs before the first
/// wait, so the first wait already holds the deadline.
TEST(RuntimeDeadlineTest, FutureDeadlinePassesDecreasingTimeout) {
    auto [runtime, loop, node] = DeadlineRuntimeFixture::create(x::telem::SECOND * 10);
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(loop->wait_count.load(), 3);
    ASSERT_TRUE(runtime->stop());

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
    ASSERT_TRUE(runtime->start());
    x::defer::defer stop([&] { runtime->stop(); });
    ASSERT_EVENTUALLY_GE(loop->wait_count.load(), 3);
    ASSERT_TRUE(runtime->stop());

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
        this->state.write_series(
            1,
            x::mem::make_local_shared<x::telem::Series>(1.0),
            x::mem::make_local_shared<x::telem::Series>(ctx.cycle.now)
        );
        return x::errors::NIL;
    }

    void reset(node::Context &) override {}

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }
};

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
