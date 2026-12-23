// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <ctime>
#include <memory>
#include <optional>
#include <string>
#include <string_view>
#include <unordered_map>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/mem/indirect.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/thread/rt/rt.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/loop/loop.h"
#include "arc/cpp/runtime/node/factory.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/runtime/testutil/compile.h"
#include "arc/cpp/runtime/testutil/stamps.h"
#include "arc/cpp/stl/channels/channels.h"
#include "arc/cpp/stl/channels/state.h"
#include "arc/cpp/stl/series/state.h"
#include "arc/cpp/stl/stateful/state.h"
#include "arc/cpp/stl/strings/state.h"
#include "arc/cpp/stl/testutil/testutil.h"
#include "arc/cpp/stl/time/time.h"

namespace arc::stl::time {
/// @brief drops every warning, for tests that do not check them.
const Reporter discard = [](const std::string &, const std::string &) {};

using testutil::make_context;

struct TickResult {
    bool fired = false;
    /// @brief the deadline the pass set, or -1 if it set none.
    x::telem::TimeSpan deadline{-1};
    x::telem::TimeSpan span{-1};
};

/// @brief runs one pass of node and returns whether it fired and the deadline it set.
TickResult tick(
    runtime::node::Node &node,
    const x::telem::TimeSpan elapsed,
    const runtime::node::RunReason reason = runtime::node::RunReason::TimerTick
) {
    TickResult r;
    auto ctx = make_context(elapsed, reason);
    ctx.mark_changed = [&r](size_t) { r.fired = true; };
    ctx.set_deadline = [&r](const x::telem::TimeSpan d, const x::telem::TimeSpan s) {
        r.deadline = d;
        r.span = s;
    };
    EXPECT_NIL(node.next(ctx));
    return r;
}

/// @returns params that hold one i64 param with the name and value.
types::Params i64_params(const std::string &name, const x::json::json &value) {
    types::Param param;
    param.name = name;
    param.type = types::Type{.kind = types::Kind::I64};
    param.value = value;
    types::Params params;
    params.push_back(param);
    return params;
}

struct TestSetup {
    ir::IR ir;
    std::shared_ptr<runtime::state::State> state;

    TestSetup(const std::string &type, const std::string &param_name, const int64_t ns):
        ir(build_ir(type, param_name, ns)),
        state(ASSERT_NIL_P(
            runtime::state::State::open(
                runtime::state::Config{.ir = ir, .channels = {}},
                runtime::errors::noop_handler
            )
        )) {}

    [[nodiscard]] runtime::state::Node make_node() const {
        return ASSERT_NIL_P(state->node("timer"));
    }

private:
    static ir::IR
    build_ir(const std::string &type, const std::string &param_name, const int64_t ns) {
        arc::types::Param output_param;
        output_param.name = "output";
        output_param.type = arc::types::Type{.kind = arc::types::Kind::U8};

        arc::types::Param cfg_param;
        cfg_param.name = param_name;
        cfg_param.type = arc::types::Type{.kind = arc::types::Kind::I64};
        cfg_param.value = ns;

        ir::Node ir_node;
        ir_node.key = "timer";
        ir_node.type = type;
        ir_node.outputs.push_back(output_param);
        ir_node.inputs.push_back(cfg_param);

        ir::Function fn;
        fn.key = "test";

        ir::IR ir;
        ir.nodes.push_back(ir_node);
        ir.functions.push_back(fn);
        return ir;
    }
};

TEST(IntervalInputsTest, CreatesInputsFromValidParams) {
    const auto params = i64_params("period", x::telem::SECOND.nanoseconds());
    const auto inputs = ASSERT_NIL_P(IntervalInputs::create(params));
    EXPECT_EQ(inputs.interval, x::telem::SECOND);
}

TEST(IntervalInputsTest, ReturnsErrorForNullPeriod) {
    const auto params = i64_params("period", nullptr);
    ASSERT_OCCURRED_AS_P(IntervalInputs::create(params), x::errors::VALIDATION);
}

TEST(IntervalInputsTest, ReturnsErrorForZeroPeriod) {
    const auto params = i64_params("period", 0);
    ASSERT_OCCURRED_AS_P(IntervalInputs::create(params), x::errors::VALIDATION);
}

TEST(IntervalInputsTest, ReturnsErrorForNegativePeriod) {
    const auto params = i64_params("period", -x::telem::SECOND.nanoseconds());
    ASSERT_OCCURRED_AS_P(IntervalInputs::create(params), x::errors::VALIDATION);
}

TEST(IntervalInputsTest, AllowsZeroVarBoundPeriod) {
    types::Param period_param;
    period_param.name = "period";
    period_param.type = types::Type{
        .kind = types::Kind::VarRef,
        .elem = x::mem::indirect<types::Type>(types::Type{.kind = types::Kind::I64})
    };
    period_param.value = 0;
    types::Params params;
    params.push_back(period_param);
    const auto inputs = ASSERT_NIL_P(IntervalInputs::create(params));
    EXPECT_EQ(inputs.interval, x::telem::TimeSpan(0));
}

TEST(WaitInputsTest, CreatesInputsFromValidParams) {
    const auto params = i64_params("duration", x::telem::SECOND.nanoseconds());
    const auto inputs = ASSERT_NIL_P(WaitInputs::create(params));
    EXPECT_EQ(inputs.duration, x::telem::SECOND);
}

TEST(WaitInputsTest, ReturnsErrorForNullDuration) {
    const auto params = i64_params("duration", nullptr);
    ASSERT_OCCURRED_AS_P(WaitInputs::create(params), x::errors::VALIDATION);
}

TEST(WaitInputsTest, ReturnsErrorForZeroDuration) {
    const auto params = i64_params("duration", 0);
    ASSERT_OCCURRED_AS_P(WaitInputs::create(params), x::errors::VALIDATION);
}

/// @brief Test that module returns NOT_FOUND for non-time node types.
TEST(TimeModuleTest, ReturnsNotFoundForWrongType) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    auto ir_node = setup.ir.nodes[0];
    ir_node.type = "not_a_time_node";

    Module factory(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    ASSERT_OCCURRED_AS_P(
        factory.create(runtime::node::Config(setup.ir, ir_node, setup.make_node())),
        x::errors::NOT_FOUND
    );
}

/// @brief Test that module creates an Interval node from valid configuration.
TEST(TimeModuleTest, CreatesIntervalNode) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Module factory(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    const auto node = ASSERT_NIL_P(factory.create(
        runtime::node::Config(setup.ir, setup.ir.nodes[0], setup.make_node())
    ));
    ASSERT_NE(node, nullptr);
}

/// @brief Test that MultiFactory strips prefix for qualified time.interval type.
TEST(TimeModuleTest, CreatesIntervalNodeQualifiedViaMultiFactory) {
    TestSetup setup("time.interval", "period", x::telem::SECOND.nanoseconds());
    auto module = std::make_shared<Module>(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    runtime::node::MultiFactory multi({module});
    const auto node = ASSERT_NIL_P(multi.create(
        runtime::node::Config(setup.ir, setup.ir.nodes[0], setup.make_node())
    ));
    ASSERT_NE(node, nullptr);
}

/// @brief it should create the deprecated bare interval through a MultiFactory.
TEST(TimeModuleTest, CreatesIntervalNodeBareViaMultiFactory) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    auto module = std::make_shared<Module>(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    runtime::node::MultiFactory multi({module});
    const auto node = ASSERT_NIL_P(multi.create(
        runtime::node::Config(setup.ir, setup.ir.nodes[0], setup.make_node())
    ));
    ASSERT_NE(node, nullptr);
}

/// @brief Test that module creates a Wait node from valid configuration.
TEST(TimeModuleTest, CreatesWaitNode) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Module factory(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    const auto node = ASSERT_NIL_P(factory.create(
        runtime::node::Config(setup.ir, setup.ir.nodes[0], setup.make_node())
    ));
    ASSERT_NE(node, nullptr);
}

/// @brief Test that MultiFactory strips prefix for qualified time.wait type.
TEST(TimeModuleTest, CreatesWaitNodeQualifiedViaMultiFactory) {
    TestSetup setup("time.wait", "duration", x::telem::SECOND.nanoseconds());
    auto module = std::make_shared<Module>(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    runtime::node::MultiFactory multi({module});
    const auto node = ASSERT_NIL_P(multi.create(
        runtime::node::Config(setup.ir, setup.ir.nodes[0], setup.make_node())
    ));
    ASSERT_NE(node, nullptr);
}

/// @brief Test that shortest_span is set to the first interval when uninitialized.
TEST(TimeModuleTest, ShortestSpanSetToFirstInterval) {
    TestSetup setup("interval", "period", (500 * x::telem::MILLISECOND).nanoseconds());
    Module factory(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    ASSERT_NIL_P(factory.create(
        runtime::node::Config(setup.ir, setup.ir.nodes[0], setup.make_node())
    ));
    EXPECT_EQ(factory.shortest_span(), 500 * x::telem::MILLISECOND);
}

/// @brief Test that a zero var-bound period does not fold into the shortest span.
TEST(TimeModuleTest, ShortestSpanUnsetForZeroVarBoundPeriod) {
    TestSetup setup("interval", "period", 0);
    auto ir_node = setup.ir.nodes[0];
    ir_node.inputs[0].type = types::Type{
        .kind = types::Kind::VarRef,
        .elem = x::mem::indirect<types::Type>(types::Type{.kind = types::Kind::I64})
    };
    Module factory(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    ASSERT_NIL_P(
        factory.create(runtime::node::Config(setup.ir, ir_node, setup.make_node()))
    );
    EXPECT_EQ(factory.shortest_span(), x::telem::TimeSpan::max());
}

/// @brief Test that shortest_span is the shortest span across nodes.
TEST(TimeModuleTest, ShortestSpanIsTheMinimumAcrossNodes) {
    TestSetup setup1("interval", "period", (600 * x::telem::MILLISECOND).nanoseconds());
    TestSetup setup2("wait", "duration", (400 * x::telem::MILLISECOND).nanoseconds());

    Module factory(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    ASSERT_NIL_P(factory.create(
        runtime::node::Config(setup1.ir, setup1.ir.nodes[0], setup1.make_node())
    ));
    ASSERT_NIL_P(factory.create(
        runtime::node::Config(setup2.ir, setup2.ir.nodes[0], setup2.make_node())
    ));
    EXPECT_EQ(factory.shortest_span(), 400 * x::telem::MILLISECOND);
}

/// @brief Test that the module rejects a non-positive literal span.
TEST(TimeModuleTest, RejectsNonPositiveLiteralSpan) {
    TestSetup wait("wait", "duration", 0);
    Module factory(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    const auto result = factory.create(
        runtime::node::Config(wait.ir, wait.ir.nodes[0], wait.make_node())
    );
    EXPECT_TRUE(result.second.matches(x::errors::VALIDATION));
    EXPECT_EQ(
        result.second.data(),
        "The duration parameter must be positive, not 0ns."
    );
    EXPECT_EQ(factory.shortest_span(), x::telem::TimeSpan::max());
}

/// @brief Test that Interval fires when the interval is reached.
TEST(IntervalTest, FiresWhenIntervalReached) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    tick(node, x::telem::SECOND);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);
    EXPECT_EQ(output->at<uint8_t>(0), 1);
}

/// @brief Test that Interval fires repeatedly at each interval.
TEST(IntervalTest, FiresRepeatedly) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    tick(node, x::telem::SECOND);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);

    tick(node, x::telem::SECOND * 2);
    EXPECT_EQ(output->size(), 1);

    tick(node, x::telem::SECOND * 3);
    EXPECT_EQ(output->size(), 1);
}

/// @brief Test that Interval stamps the cycle time when firing.
TEST(IntervalTest, SetsTimestampOnFire) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    auto ctx = make_context(x::telem::SECOND * 5);
    ctx.cycle.now = x::telem::Timestamp(3 * x::telem::SECOND);
    ASSERT_NIL(node.next(ctx));

    auto checker = setup.make_node();
    const auto &output_time = checker.output_time(0);
    EXPECT_EQ(output_time->size(), 1);
    EXPECT_EQ(output_time->at<int64_t>(0), ctx.cycle.now.nanoseconds());
}

/// @brief Test that Interval calls mark_changed when firing.
TEST(IntervalTest, CallsMarkChangedOnFire) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    std::vector<size_t> marked;
    auto ctx = make_context(x::telem::SECOND);
    ctx.mark_changed = [&](size_t i) { marked.push_back(i); };

    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(marked.size(), 1);
    EXPECT_EQ(marked[0], 0);
}

/// @brief Test that Interval does not call mark_changed when not firing.
TEST(IntervalTest, DoesNotCallMarkChangedWhenNotFiring) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    tick(node, x::telem::SECOND);

    int call_count = 0;
    auto ctx2 = make_context(x::telem::SECOND + x::telem::MILLISECOND * 100);
    ctx2.mark_changed = [&](size_t) { call_count++; };
    node.next(ctx2);

    EXPECT_EQ(call_count, 0);
}

/// @brief Test that Interval is_output_truthy delegates to state.
TEST(IntervalTest, IsOutputTruthyDelegatesToState) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    tick(node, x::telem::SECOND);

    EXPECT_TRUE(node.is_output_truthy(0));
}

/// @brief Test that Interval is_output_truthy returns false before firing.
TEST(IntervalTest, IsOutputTruthyFalseBeforeFiring) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    EXPECT_FALSE(node.is_output_truthy(0));
}

/// @brief Test that Interval is_output_truthy returns false for unknown param.
TEST(IntervalTest, IsOutputTruthyFalseForUnknownParam) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    tick(node, x::telem::SECOND);

    EXPECT_FALSE(node.is_output_truthy(7));
}

/// @brief Test that Interval reset allows it to fire immediately again.
TEST(IntervalTest, ResetAllowsImmediateFiring) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    tick(node, x::telem::TimeSpan(0));

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);
    output->resize(0);

    auto ctx2 = make_context(x::telem::MILLISECOND * 500);
    node.next(ctx2);
    EXPECT_EQ(output->size(), 0);

    node.reset(ctx2);

    tick(node, x::telem::MILLISECOND * 600);
    EXPECT_EQ(output->size(), 1);
}

TEST(IntervalTest, OnlyFiresOnTimerTick) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    bool changed_called = false;
    runtime::node::Context ctx;
    ctx.cycle.elapsed = x::telem::SECOND;
    ctx.mark_changed = [&changed_called](size_t) { changed_called = true; };
    ctx.mark_self_changed = [] {};
    ctx.set_deadline = [](x::telem::TimeSpan, x::telem::TimeSpan) {};
    ctx.report_error = [](const x::errors::Error &) {};

    ctx.cycle.reason = runtime::node::RunReason::TimerTick;
    ASSERT_NIL(node.next(ctx));
    ASSERT_TRUE(changed_called);

    changed_called = false;
    ctx.cycle.elapsed = x::telem::SECOND + x::telem::MILLISECOND * 500;
    ctx.cycle.reason = runtime::node::RunReason::ChannelInput;
    ASSERT_NIL(node.next(ctx));
    ASSERT_FALSE(changed_called);

    changed_called = false;
    ctx.cycle.reason = runtime::node::RunReason::TimerTick;
    ctx.cycle.elapsed = x::telem::SECOND * 2;
    ASSERT_NIL(node.next(ctx));
    ASSERT_TRUE(changed_called);
}

/// @brief Test that a non-positive live period parks the interval: no fire,
/// no deadline, and the warning reports only once.
TEST(IntervalTest, ParksAndReportsOnceOnNonPositivePeriod) {
    TestSetup setup("interval", "period", 0);
    Interval node(setup.make_node());

    std::vector<x::errors::Error> reported;
    int deadline_calls = 0;
    bool changed_called = false;
    auto ctx = make_context(x::telem::TimeSpan(0));
    ctx.mark_changed = [&](size_t) { changed_called = true; };
    ctx.set_deadline = [&](x::telem::TimeSpan, x::telem::TimeSpan) {
        deadline_calls++;
    };
    ctx.report_error = [&](const x::errors::Error &e) { reported.push_back(e); };

    ASSERT_NIL(node.next(ctx));
    ctx.cycle.elapsed = x::telem::SECOND;
    ASSERT_NIL(node.next(ctx));

    EXPECT_FALSE(changed_called);
    EXPECT_EQ(deadline_calls, 0);
    ASSERT_EQ(reported.size(), 1);
    EXPECT_TRUE(reported[0].matches(runtime::errors::WARNING));
    EXPECT_EQ(reported[0].data(), "The interval period must be positive, not 0ns.");
}

/// @brief Test that reset re-arms the non-positive period warning.
TEST(IntervalTest, ReportsNonPositivePeriodAgainAfterReset) {
    TestSetup setup("interval", "period", 0);
    Interval node(setup.make_node());

    std::vector<x::errors::Error> reported;
    auto ctx = make_context(x::telem::TimeSpan(0));
    ctx.report_error = [&](const x::errors::Error &e) { reported.push_back(e); };

    ASSERT_NIL(node.next(ctx));
    node.reset(ctx);
    ASSERT_NIL(node.next(ctx));

    EXPECT_EQ(reported.size(), 2);
}

/// @brief Test that Wait does not fire before the duration elapses.
TEST(WaitTest, DoesNotFireBeforeDurationElapses) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::MILLISECOND * 500);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 0);
}

/// @brief Test that Wait fires once on its deadline and not one nanosecond before it.
TEST(WaitTest, FiresOnceAfterDuration) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::TimeSpan(0));

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 0);

    tick(node, x::telem::SECOND - x::telem::NANOSECOND);
    EXPECT_EQ(output->size(), 0);

    tick(node, x::telem::SECOND);
    EXPECT_EQ(output->size(), 1);
    EXPECT_EQ(output->at<uint8_t>(0), 1);
}

/// @brief Test that Wait does not fire again after the first fire.
TEST(WaitTest, DoesNotFireAgain) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::TimeSpan(0));

    tick(node, x::telem::SECOND);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);
    output->resize(0);

    tick(node, x::telem::SECOND * 5);

    EXPECT_EQ(output->size(), 0);
}

/// @brief Test that Wait reset allows it to fire again.
TEST(WaitTest, ResetAllowsFiringAgain) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::TimeSpan(0));

    auto ctx2 = make_context(x::telem::SECOND);
    node.next(ctx2);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);
    output->resize(0);

    node.reset(ctx2);

    tick(node, x::telem::SECOND * 2);

    tick(node, x::telem::SECOND * 3);

    EXPECT_EQ(output->size(), 1);
    EXPECT_EQ(output->at<uint8_t>(0), 1);
}

TEST(WaitTest, OnlyFiresOnTimerTick) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    bool changed_called = false;
    runtime::node::Context ctx;
    ctx.cycle.elapsed = x::telem::TimeSpan(0);
    ctx.mark_changed = [&changed_called](size_t) { changed_called = true; };
    ctx.mark_self_changed = [] {};
    ctx.set_deadline = [](x::telem::TimeSpan, x::telem::TimeSpan) {};
    ctx.report_error = [](const x::errors::Error &) {};

    ctx.cycle.reason = runtime::node::RunReason::TimerTick;
    ASSERT_NIL(node.next(ctx));
    ASSERT_FALSE(changed_called);

    ctx.cycle.elapsed = x::telem::MILLISECOND * 500;
    ctx.cycle.reason = runtime::node::RunReason::ChannelInput;
    ASSERT_NIL(node.next(ctx));
    ASSERT_FALSE(changed_called);

    ctx.cycle.elapsed = x::telem::SECOND;
    ctx.cycle.reason = runtime::node::RunReason::ChannelInput;
    ASSERT_NIL(node.next(ctx));
    ASSERT_FALSE(changed_called);

    ctx.cycle.reason = runtime::node::RunReason::TimerTick;
    ASSERT_NIL(node.next(ctx));
    ASSERT_TRUE(changed_called);
}

/// @brief Test that Wait measures duration from first next() call, not construction.
TEST(WaitTest, MeasuresDurationFromFirstNextCall) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::SECOND * 10);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 0);

    tick(node, x::telem::SECOND * 11);

    EXPECT_EQ(output->size(), 1);
}

/// @brief Test that Wait starts timing from a channel input that activates the stage.
/// Regression: wait(duration=3s) took ~6s because startTime was only set on the first
/// TimerTick, not when the stage was activated via channel input.
TEST(WaitTest, StartsTimingFromChannelInputThatActivatesStage) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::SECOND * 5, runtime::node::RunReason::ChannelInput);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 0);

    tick(node, x::telem::SECOND * 6);

    EXPECT_EQ(output->size(), 1);
}

/// @brief Test that Wait starts timing from channel input after a reset.
/// Regression: after stage re-entry via channel input, startTime was deferred to the
/// next TimerTick, effectively doubling the wait duration.
TEST(WaitTest, StartsTimingFromChannelInputAfterReset) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::TimeSpan(0));

    auto ctx2 = make_context(x::telem::SECOND);
    node.next(ctx2);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);
    output->resize(0);

    node.reset(ctx2);

    tick(node, x::telem::SECOND * 2, runtime::node::RunReason::ChannelInput);
    EXPECT_EQ(output->size(), 0);

    tick(node, x::telem::SECOND * 3);

    EXPECT_EQ(output->size(), 1);
}

/// @brief Test that Wait calls mark_self_changed when active but not yet fired.
TEST(WaitTest, CallsMarkSelfChangedWhenActiveButNotFired) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    int self_changed_calls = 0;
    bool changed_called = false;

    // Tick at t=0: starts timer, should call mark_self_changed
    auto ctx1 = make_context(x::telem::TimeSpan(0));
    ctx1.mark_self_changed = [&]() { self_changed_calls++; };
    ctx1.mark_changed = [&](size_t) { changed_called = true; };
    ASSERT_NIL(node.next(ctx1));
    EXPECT_EQ(self_changed_calls, 1);
    EXPECT_FALSE(changed_called);

    // Tick at 500ms: still timing, should call mark_self_changed again
    self_changed_calls = 0;
    auto ctx2 = make_context(x::telem::MILLISECOND * 500);
    ctx2.mark_self_changed = [&]() { self_changed_calls++; };
    ctx2.mark_changed = [&](size_t) { changed_called = true; };
    ASSERT_NIL(node.next(ctx2));
    EXPECT_EQ(self_changed_calls, 1);
    EXPECT_FALSE(changed_called);

    // Tick at 1s: fires, should NOT call mark_self_changed
    self_changed_calls = 0;
    auto ctx3 = make_context(x::telem::SECOND);
    ctx3.mark_self_changed = [&]() { self_changed_calls++; };
    ctx3.mark_changed = [&](size_t) { changed_called = true; };
    ASSERT_NIL(node.next(ctx3));
    EXPECT_EQ(self_changed_calls, 0);
    EXPECT_TRUE(changed_called);
}

/// @brief Test that Wait calls mark_self_changed on channel input to survive
/// non-tick cycles without being starved.
TEST(WaitTest, CallsMarkSelfChangedOnChannelInputToSurvive) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    int self_changed_calls = 0;
    bool changed_called = false;

    // Tick at t=0: starts timer
    auto ctx1 = make_context(x::telem::TimeSpan(0));
    ctx1.mark_self_changed = [&]() { self_changed_calls++; };
    ctx1.mark_changed = [&](size_t) { changed_called = true; };
    ASSERT_NIL(node.next(ctx1));
    EXPECT_EQ(self_changed_calls, 1);
    EXPECT_FALSE(changed_called);

    // Channel input at 200ms: duration not elapsed, should call mark_self_changed
    self_changed_calls = 0;
    auto ctx2 = make_context(
        x::telem::MILLISECOND * 200,
        runtime::node::RunReason::ChannelInput
    );
    ctx2.mark_self_changed = [&]() { self_changed_calls++; };
    ctx2.mark_changed = [&](size_t) { changed_called = true; };
    ASSERT_NIL(node.next(ctx2));
    EXPECT_EQ(self_changed_calls, 1);
    EXPECT_FALSE(changed_called);

    // Timer tick at 1s: should fire normally
    self_changed_calls = 0;
    auto ctx3 = make_context(x::telem::SECOND);
    ctx3.mark_self_changed = [&]() { self_changed_calls++; };
    ctx3.mark_changed = [&](size_t) { changed_called = true; };
    ASSERT_NIL(node.next(ctx3));
    EXPECT_EQ(self_changed_calls, 0);
    EXPECT_TRUE(changed_called);
}

/// @brief Test that Wait stamps the cycle time when firing.
TEST(WaitTest, SetsTimestampOnFire) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::SECOND * 2);

    auto ctx2 = make_context(x::telem::SECOND * 3);
    ctx2.cycle.now = x::telem::Timestamp(4 * x::telem::SECOND);
    node.next(ctx2);

    auto checker = setup.make_node();
    const auto &output_time = checker.output_time(0);
    EXPECT_EQ(output_time->size(), 1);
    EXPECT_EQ(output_time->at<int64_t>(0), ctx2.cycle.now.nanoseconds());
}

/// @brief Test that Wait calls mark_changed when firing.
TEST(WaitTest, CallsMarkChangedOnFire) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::TimeSpan(0));

    std::vector<size_t> marked;
    auto ctx2 = make_context(x::telem::SECOND);
    ctx2.mark_changed = [&](size_t i) { marked.push_back(i); };

    node.next(ctx2);
    ASSERT_EQ(marked.size(), 1);
    EXPECT_EQ(marked[0], 0);
}

/// @brief Test that Wait does not call mark_changed when not firing.
TEST(WaitTest, DoesNotCallMarkChangedWhenNotFiring) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    int call_count = 0;
    auto ctx = make_context(x::telem::MILLISECOND * 100);
    ctx.mark_changed = [&](size_t) { call_count++; };
    node.next(ctx);

    EXPECT_EQ(call_count, 0);
}

/// @brief Test that Wait is_output_truthy delegates to state.
TEST(WaitTest, IsOutputTruthyDelegatesToState) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    tick(node, x::telem::TimeSpan(0));

    tick(node, x::telem::SECOND);

    EXPECT_TRUE(node.is_output_truthy(0));
}

/// @brief Test that Wait reset restarts timing from zero.
TEST(WaitTest, ResetRestartsTimingFromZero) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    Wait node(setup.make_node());

    auto ctx1 = make_context(x::telem::SECOND * 5);
    node.next(ctx1);

    node.reset(ctx1);

    tick(node, x::telem::SECOND * 5 + x::telem::MILLISECOND * 500);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 0);

    tick(node, x::telem::SECOND * 6 + x::telem::MILLISECOND * 500);

    EXPECT_EQ(output->size(), 1);
}

/// @brief Test that a non-positive live duration parks the wait: no fire, no
/// deadline, and the warning reports only once.
TEST(WaitTest, ParksAndReportsOnceOnNonPositiveDuration) {
    TestSetup setup("wait", "duration", 0);
    Wait node(setup.make_node());

    std::vector<x::errors::Error> reported;
    int deadline_calls = 0;
    bool changed_called = false;
    auto ctx = make_context(x::telem::TimeSpan(0));
    ctx.mark_changed = [&](size_t) { changed_called = true; };
    ctx.set_deadline = [&](x::telem::TimeSpan, x::telem::TimeSpan) {
        deadline_calls++;
    };
    ctx.report_error = [&](const x::errors::Error &e) { reported.push_back(e); };

    ASSERT_NIL(node.next(ctx));
    ctx.cycle.elapsed = x::telem::SECOND;
    ASSERT_NIL(node.next(ctx));

    EXPECT_FALSE(changed_called);
    EXPECT_EQ(deadline_calls, 0);
    ASSERT_EQ(reported.size(), 1);
    EXPECT_TRUE(reported[0].matches(runtime::errors::WARNING));
    EXPECT_EQ(reported[0].data(), "The wait duration must be positive, not 0ns.");
}

/// @brief An interval should fire on its deadline and not one nanosecond before it.
TEST(IntervalTest, FiresOnItsDeadlineAndNotBefore) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    Interval node(setup.make_node());

    tick(node, x::telem::TimeSpan(0));

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);
    output->resize(0);

    tick(node, x::telem::SECOND - x::telem::NANOSECOND);
    EXPECT_EQ(output->size(), 0);

    tick(node, x::telem::SECOND);
    EXPECT_EQ(output->size(), 1);
}

/// @brief A wait should not fire on the wake of another timer before its deadline.
TEST(WaitTest, DoesNotFireOnTheWakeOfAnEarlierTimer) {
    TestSetup setup("wait", "duration", (20500 * x::telem::MICROSECOND).nanoseconds());
    Wait node(setup.make_node());

    auto start = make_context(x::telem::TimeSpan(0));
    ASSERT_NIL(node.next(start));
    auto checker = setup.make_node();
    const auto &output = checker.output(0);

    auto other_wake = make_context(20 * x::telem::MILLISECOND);
    ASSERT_NIL(node.next(other_wake));
    EXPECT_EQ(output->size(), 0);
}

TEST(IntervalDeadlineTest, SetsDeadlineToLastFiredPlusPeriod) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    time::Interval node(setup.make_node());
    EXPECT_EQ(tick(node, x::telem::TimeSpan(0)).deadline, x::telem::SECOND);
}

TEST(IntervalDeadlineTest, SetsDeadlineOnNonTimerTick) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    time::Interval node(setup.make_node());
    tick(node, x::telem::TimeSpan(0));
    const auto r = tick(
        node,
        x::telem::MILLISECOND * 500,
        runtime::node::RunReason::ChannelInput
    );
    EXPECT_EQ(r.deadline, x::telem::SECOND);
}

TEST(IntervalDeadlineTest, SetsDeadlineAfterFiring) {
    TestSetup setup("interval", "period", x::telem::SECOND.nanoseconds());
    time::Interval node(setup.make_node());
    tick(node, x::telem::TimeSpan(0));
    EXPECT_EQ(tick(node, x::telem::SECOND).deadline, x::telem::SECOND * 2);
}

/// @brief A period that overflows the deadline should fire once and set no deadline.
TEST(IntervalDeadlineTest, SetsNoDeadlineForAPeriodThatOverflowsIt) {
    TestSetup setup("interval", "period", x::telem::TimeSpan::max().nanoseconds());
    time::Interval node(setup.make_node());
    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    const auto r = tick(node, x::telem::SECOND * 5);
    EXPECT_EQ(output->size(), 1);
    EXPECT_EQ(r.deadline, x::telem::TimeSpan::max());
}

/// @brief A period that overflows should fire on the first tick after a channel input.
TEST(IntervalDeadlineTest, FiresAPeriodThatOverflowsAfterAChannelInput) {
    TestSetup setup("interval", "period", x::telem::TimeSpan::max().nanoseconds());
    time::Interval node(setup.make_node());
    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    const auto input = tick(
        node,
        x::telem::SECOND * 5,
        runtime::node::RunReason::ChannelInput
    );
    EXPECT_EQ(input.deadline, x::telem::SECOND * 5);
    const auto r = tick(node, x::telem::SECOND * 6);
    EXPECT_EQ(output->size(), 1);
    EXPECT_EQ(r.deadline, x::telem::TimeSpan::max());
}

TEST(WaitDeadlineTest, SetsDeadlineToStartTimePlusDuration) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    time::Wait node(setup.make_node());
    EXPECT_EQ(tick(node, x::telem::SECOND * 5).deadline, x::telem::SECOND * 6);
}

/// @brief A duration that overflows the deadline should set no deadline.
TEST(WaitDeadlineTest, SetsNoDeadlineForADurationThatOverflowsIt) {
    TestSetup setup("wait", "duration", x::telem::TimeSpan::max().nanoseconds());
    time::Wait node(setup.make_node());
    EXPECT_EQ(tick(node, x::telem::SECOND * 5).deadline, x::telem::TimeSpan::max());
}

TEST(WaitDeadlineTest, SetsDeadlineOnChannelInput) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    time::Wait node(setup.make_node());
    const auto r = tick(
        node,
        x::telem::SECOND * 2,
        runtime::node::RunReason::ChannelInput
    );
    EXPECT_EQ(r.deadline, x::telem::SECOND * 3);
}

TEST(WaitDeadlineTest, DoesNotSetDeadlineAfterFiring) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    time::Wait node(setup.make_node());
    tick(node, x::telem::TimeSpan(0));
    tick(node, x::telem::SECOND);
    EXPECT_EQ(tick(node, x::telem::SECOND * 5).deadline, x::telem::TimeSpan(-1));
}

/// @brief The pass that fires a wait should report no deadline, since a fired wait
/// needs no further wake.
TEST(WaitDeadlineTest, DoesNotSetDeadlineOnTheFiringPass) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    time::Wait node(setup.make_node());
    tick(node, x::telem::TimeSpan(0));
    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    const auto r = tick(node, x::telem::SECOND);
    EXPECT_EQ(output->size(), 1);
    EXPECT_EQ(r.deadline, x::telem::TimeSpan(-1));
}

TEST(WaitDeadlineTest, SetsCorrectDeadlineAfterReset) {
    TestSetup setup("wait", "duration", x::telem::SECOND.nanoseconds());
    time::Wait node(setup.make_node());
    tick(node, x::telem::TimeSpan(0));
    tick(node, x::telem::SECOND);
    auto ctx = make_context(x::telem::SECOND);
    node.reset(ctx);
    EXPECT_EQ(tick(node, x::telem::SECOND * 10).deadline, x::telem::SECOND * 11);
}

/// @brief Helper to build IR for Now.
struct NowTestSetup {
    ir::IR ir;
    std::shared_ptr<runtime::state::State> state;

    NowTestSetup():
        ir(build_ir()),
        state(ASSERT_NIL_P(
            runtime::state::State::open(
                runtime::state::Config{.ir = ir, .channels = {}},
                runtime::errors::noop_handler
            )
        )) {}

    [[nodiscard]] runtime::state::Node make_node() const {
        return ASSERT_NIL_P(state->node("now_node"));
    }

private:
    static ir::IR build_ir() {
        arc::types::Param output_param;
        output_param.name = "output";
        output_param.type = arc::types::Type{.kind = arc::types::Kind::I64};

        ir::Node ir_node;
        ir_node.key = "now_node";
        ir_node.type = "now";
        ir_node.outputs.push_back(output_param);

        ir::Function fn;
        fn.key = "test";

        ir::IR ir;
        ir.nodes.push_back(ir_node);
        ir.functions.push_back(fn);
        return ir;
    }
};

/// @brief Now node outputs the cycle stamp, not a clock reading of its own.
TEST(NowTest, OutputsTheCycleStamp) {
    NowTestSetup setup;
    const auto inputs = ASSERT_NIL_P(time::NowInputs::create(setup.ir.nodes[0].inputs));
    time::Now node(inputs, setup.make_node());

    auto ctx = make_context(x::telem::SECOND * 5);
    ctx.cycle.now = x::telem::Timestamp(3 * x::telem::SECOND);
    bool changed = false;
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));

    EXPECT_TRUE(changed);
    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);
    EXPECT_EQ(output->at<int64_t>(0), ctx.cycle.now.nanoseconds());
}

/// @brief Now node fires on any RunReason (not just TimerTick).
TEST(NowTest, FiresOnChannelInput) {
    NowTestSetup setup;
    const auto inputs = ASSERT_NIL_P(time::NowInputs::create(setup.ir.nodes[0].inputs));
    time::Now node(inputs, setup.make_node());

    bool changed = false;
    auto ctx = make_context(
        x::telem::TimeSpan(0),
        runtime::node::RunReason::ChannelInput
    );
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);
}

/// @brief Now node output and output_time contain the same timestamp.
TEST(NowTest, OutputAndOutputTimeMatch) {
    NowTestSetup setup;
    const auto inputs = ASSERT_NIL_P(time::NowInputs::create(setup.ir.nodes[0].inputs));
    time::Now node(inputs, setup.make_node());

    auto ctx = make_context(x::telem::SECOND);
    ctx.cycle.now = x::telem::Timestamp(3 * x::telem::SECOND);
    ASSERT_NIL(node.next(ctx));

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    const auto &output_time = checker.output_time(0);
    EXPECT_EQ(output->size(), 1);
    EXPECT_EQ(output_time->size(), 1);
    EXPECT_EQ(output->at<int64_t>(0), output_time->at<int64_t>(0));
}

/// @brief Now node works correctly after reset.
TEST(NowTest, WorksAfterReset) {
    NowTestSetup setup;
    const auto inputs = ASSERT_NIL_P(time::NowInputs::create(setup.ir.nodes[0].inputs));
    time::Now node(inputs, setup.make_node());

    auto ctx1 = make_context(x::telem::TimeSpan(0));
    ASSERT_NIL(node.next(ctx1));

    node.reset(ctx1);

    bool changed = false;
    auto ctx2 = make_context(x::telem::SECOND);
    ctx2.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx2));
    EXPECT_TRUE(changed);

    auto checker = setup.make_node();
    const auto &output = checker.output(0);
    EXPECT_EQ(output->size(), 1);
}

/// @brief Now node is_output_truthy returns false for unknown param.
TEST(NowTest, IsOutputTruthyFalseForUnknownParam) {
    NowTestSetup setup;
    const auto inputs = ASSERT_NIL_P(time::NowInputs::create(setup.ir.nodes[0].inputs));
    time::Now node(inputs, setup.make_node());
    EXPECT_FALSE(node.is_output_truthy(999));
}

/// @brief Now node does not affect shortest_span.
TEST(TimeModuleTest, NowDoesNotAffectShortestSpan) {
    NowTestSetup setup;
    Module factory(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    ASSERT_NIL_P(factory.create(
        runtime::node::Config(setup.ir, setup.ir.nodes[0], setup.make_node())
    ));
    EXPECT_EQ(factory.shortest_span(), x::telem::TimeSpan::max());
}

/// @brief builds a config whose span input is var-bound: value holds the declared
/// initial and set writes the variable's live slot. The IR and state outlive the node,
/// so a VarConfig must stay put for the test's duration.
class VarConfig {
    ir::IR prog;
    std::shared_ptr<runtime::state::State> state;

public:
    Module factory{
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    };
    std::unique_ptr<runtime::node::Node> node;

    VarConfig(
        const std::string &node_type,
        const std::string &param,
        const x::telem::TimeSpan initial
    ):
        prog(build_ir(node_type, param, initial)),
        state(ASSERT_NIL_P(
            runtime::state::State::open(
                runtime::state::Config{.ir = prog, .channels = {}},
                runtime::errors::noop_handler
            )
        )) {
        this->node = ASSERT_NIL_P(this->factory.create(
            runtime::node::Config(
                this->prog,
                this->prog.nodes[1],
                ASSERT_NIL_P(this->state->node("n"))
            )
        ));
    }

    VarConfig(const VarConfig &) = delete;
    VarConfig &operator=(const VarConfig &) = delete;

    void set(const x::telem::TimeSpan span) {
        auto v = ASSERT_NIL_P(this->state->node("v"));
        *v.output(0) = x::telem::Series(span.nanoseconds());
    }

private:
    static ir::IR build_ir(
        const std::string &node_type,
        const std::string &param,
        const x::telem::TimeSpan initial
    ) {
        types::Param var_out;
        var_out.name = ir::default_output_param;
        var_out.type = types::Type{.kind = types::Kind::I64};
        ir::Node v;
        v.key = "v";
        v.type = "variable";
        v.outputs.push_back(var_out);

        types::Param span;
        span.name = param;
        span.type = types::Type{
            .kind = types::Kind::VarRef,
            .name = "v",
            .elem = x::mem::indirect<types::Type>(types::Type{.kind = types::Kind::I64})
        };
        span.value = initial.nanoseconds();
        types::Param out;
        out.name = ir::default_output_param;
        out.type = types::Type{.kind = types::Kind::U8};
        ir::Node n;
        n.key = "n";
        n.type = node_type;
        n.inputs.push_back(span);
        n.outputs.push_back(out);

        ir::IR ir;
        ir.nodes.push_back(v);
        ir.nodes.push_back(n);
        return ir;
    }
};

TEST(IntervalVarTest, HonorsTheDeclaredInitialBeforeAnyWrite) {
    const VarConfig t("interval", "period", x::telem::SECOND);
    EXPECT_TRUE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    EXPECT_FALSE(tick(*t.node, 500 * x::telem::MILLISECOND).fired);
    EXPECT_TRUE(tick(*t.node, x::telem::SECOND).fired);
}

TEST(IntervalVarTest, FiresAtOnceWhenAZeroPeriodTurnsPositive) {
    VarConfig t("interval", "period", x::telem::TimeSpan(0));
    EXPECT_FALSE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    t.set(x::telem::SECOND);
    EXPECT_TRUE(tick(*t.node, 100 * x::telem::MILLISECOND).fired);
}

TEST(IntervalVarTest, AdoptsAShortenedPeriodAtTheNextEvaluation) {
    VarConfig t("interval", "period", x::telem::SECOND);
    EXPECT_TRUE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    t.set(100 * x::telem::MILLISECOND);
    EXPECT_TRUE(tick(*t.node, 100 * x::telem::MILLISECOND).fired);
}

TEST(IntervalVarTest, AdoptsALengthenedPeriodWithoutFiringEarly) {
    VarConfig t("interval", "period", 100 * x::telem::MILLISECOND);
    EXPECT_TRUE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    t.set(x::telem::SECOND);
    EXPECT_FALSE(tick(*t.node, 100 * x::telem::MILLISECOND).fired);
    EXPECT_TRUE(tick(*t.node, x::telem::SECOND).fired);
}

TEST(IntervalVarTest, ReportsTheDeadlineFromTheLivePeriod) {
    VarConfig t("interval", "period", x::telem::SECOND);
    const auto first = tick(*t.node, x::telem::TimeSpan(0));
    EXPECT_EQ(first.deadline, x::telem::SECOND);
    EXPECT_EQ(first.span, x::telem::SECOND);
    t.set(2 * x::telem::SECOND);
    const auto r = tick(
        *t.node,
        500 * x::telem::MILLISECOND,
        runtime::node::RunReason::ChannelInput
    );
    EXPECT_FALSE(r.fired);
    EXPECT_EQ(r.deadline, 2 * x::telem::SECOND);
    EXPECT_EQ(r.span, 2 * x::telem::SECOND);
}

TEST(IntervalVarTest, FiresImmediatelyAfterResetUsingTheLivePeriod) {
    VarConfig t("interval", "period", x::telem::SECOND);
    EXPECT_TRUE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    EXPECT_TRUE(tick(*t.node, x::telem::SECOND).fired);
    t.set(5 * x::telem::SECOND);
    auto ctx = make_context(x::telem::SECOND);
    t.node->reset(ctx);
    EXPECT_TRUE(tick(*t.node, 1500 * x::telem::MILLISECOND).fired);
}

TEST(IntervalVarTest, TakesTheShortestSpanFromTheDeclaredValueOnly) {
    VarConfig t("interval", "period", 100 * x::telem::MILLISECOND);
    EXPECT_EQ(t.factory.shortest_span(), 100 * x::telem::MILLISECOND);
    t.set(x::telem::MILLISECOND);
    EXPECT_TRUE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    EXPECT_EQ(t.factory.shortest_span(), 100 * x::telem::MILLISECOND);
}

TEST(WaitVarTest, HonorsTheDeclaredInitialBeforeAnyWrite) {
    const VarConfig t("wait", "duration", x::telem::SECOND);
    EXPECT_FALSE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    EXPECT_FALSE(tick(*t.node, 500 * x::telem::MILLISECOND).fired);
    EXPECT_TRUE(tick(*t.node, x::telem::SECOND).fired);
}

TEST(WaitVarTest, FiresEarlierWhenTheDurationIsShortenedMidWait) {
    VarConfig t("wait", "duration", 10 * x::telem::SECOND);
    EXPECT_FALSE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    t.set(x::telem::SECOND);
    EXPECT_TRUE(tick(*t.node, x::telem::SECOND).fired);
}

TEST(WaitVarTest, FiresLaterWhenTheDurationIsLengthenedMidWait) {
    VarConfig t("wait", "duration", x::telem::SECOND);
    EXPECT_FALSE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    t.set(5 * x::telem::SECOND);
    EXPECT_FALSE(tick(*t.node, x::telem::SECOND).fired);
    EXPECT_TRUE(tick(*t.node, 5 * x::telem::SECOND).fired);
}

TEST(WaitVarTest, ReportsTheDeadlineFromTheLiveDuration) {
    VarConfig t("wait", "duration", x::telem::SECOND);
    EXPECT_EQ(tick(*t.node, x::telem::TimeSpan(0)).deadline, x::telem::SECOND);
    t.set(3 * x::telem::SECOND);
    const auto r = tick(
        *t.node,
        500 * x::telem::MILLISECOND,
        runtime::node::RunReason::ChannelInput
    );
    EXPECT_FALSE(r.fired);
    EXPECT_EQ(r.deadline, 3 * x::telem::SECOND);
    EXPECT_EQ(r.span, 3 * x::telem::SECOND);
}

/// @brief A late fire should not delay the fires after it.
TEST(IntervalVarTest, CountsTheNextFireFromTheSchedule) {
    VarConfig t("interval", "period", 10 * x::telem::MILLISECOND);
    EXPECT_TRUE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    const auto first = tick(*t.node, 10500 * x::telem::MICROSECOND);
    EXPECT_TRUE(first.fired);
    EXPECT_EQ(first.deadline, 20 * x::telem::MILLISECOND);
    const auto second = tick(*t.node, 20500 * x::telem::MICROSECOND);
    EXPECT_TRUE(second.fired);
    EXPECT_EQ(second.deadline, 30 * x::telem::MILLISECOND);
}

/// @brief A fire more than one period late should fire once, skip the fires it missed,
/// and keep the schedule.
TEST(IntervalVarTest, SkipsTheMissedFiresAfterAPause) {
    VarConfig t("interval", "period", 10 * x::telem::MILLISECOND);
    EXPECT_TRUE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    const auto late = tick(*t.node, 35 * x::telem::MILLISECOND);
    EXPECT_TRUE(late.fired);
    EXPECT_EQ(late.deadline, 40 * x::telem::MILLISECOND);
    EXPECT_FALSE(tick(*t.node, 39 * x::telem::MILLISECOND).fired);
    EXPECT_TRUE(tick(*t.node, 40 * x::telem::MILLISECOND).fired);
}

/// @brief A fire exactly one period behind should skip the fire it missed, so the next
/// pass at the same time does not fire again.
TEST(IntervalVarTest, SkipsTheMissedFireExactlyOnePeriodBehind) {
    VarConfig t("interval", "period", 10 * x::telem::MILLISECOND);
    EXPECT_TRUE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    const auto late = tick(*t.node, 20 * x::telem::MILLISECOND);
    EXPECT_TRUE(late.fired);
    EXPECT_EQ(late.deadline, 30 * x::telem::MILLISECOND);
    EXPECT_FALSE(tick(*t.node, 20 * x::telem::MILLISECOND).fired);
}

TEST(WaitVarTest, StaysOneShotAfterAShorteningWrite) {
    VarConfig t("wait", "duration", x::telem::SECOND);
    EXPECT_FALSE(tick(*t.node, x::telem::TimeSpan(0)).fired);
    EXPECT_TRUE(tick(*t.node, x::telem::SECOND).fired);
    t.set(100 * x::telem::MILLISECOND);
    EXPECT_FALSE(tick(*t.node, 2 * x::telem::SECOND).fired);
}

/// @brief compiles source and creates every timer node through a fresh time Host,
/// returning the resulting shortest_span. The %a% and %b% placeholders stand in for
/// the channels the sources write to.
x::telem::TimeSpan
compile_shortest(const synnax::Synnax &client, const std::string &source) {
    const auto a = ASSERT_NIL_P(
        client.channels.create(make_unique_channel_name("a"), x::telem::UINT8_T, true)
    );
    const auto b = ASSERT_NIL_P(
        client.channels.create(make_unique_channel_name("b"), x::telem::UINT8_T, true)
    );
    const auto prog = runtime::testutil::compile_text(
        client,
        runtime::testutil::replace_all(
            runtime::testutil::replace_all("import time\n" + source, "%a%", a.name),
            "%b%",
            b.name
        )
    );
    auto factory = std::make_shared<Module>(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    const auto s = ASSERT_NIL_P(
        runtime::state::State::open(
            runtime::state::Config{
                .ir = static_cast<const ir::IR &>(prog),
                .channels = {}
            },
            runtime::errors::noop_handler
        )
    );
    runtime::node::MultiFactory multi({factory});
    for (const auto &n: prog.nodes) {
        auto [node, err] = multi.create(
            runtime::node::Config(prog, n, ASSERT_NIL_P(s->node(n.key)))
        );
        if (err && !err.matches(x::errors::NOT_FOUND))
            ADD_FAILURE() << "create " << n.key << ": " << err.message();
    }
    return factory->shortest_span();
}

struct ShortestCase {
    std::string name;
    std::string source;
    int64_t expected_ms;
};

class ShortestSpanTest : public testing::TestWithParam<ShortestCase> {};

TEST_P(ShortestSpanTest, IsTheShortestDeclaredOrLiteralReassignedSpan) {
    const auto client = new_test_client();
    EXPECT_EQ(
        compile_shortest(client, GetParam().source),
        GetParam().expected_ms * x::telem::MILLISECOND
    );
}

INSTANTIATE_TEST_SUITE_P(
    Sources,
    ShortestSpanTest,
    testing::Values(
        ShortestCase{
            "two_literal_intervals",
            R"(
time.interval(period=100ms) -> %a%
time.interval(period=60ms) -> %b%
)",
            60
        },
        ShortestCase{
            "two_intervals_fed_by_vars_never_reassigned",
            R"(
sequence main() {
    p := i64 ns(100ms)
    q := i64 ns(60ms)
    stage run {
        time.interval(period=p) -> %a%
        time.interval(period=q) -> %b%
    }
}
true => main()
)",
            60
        },
        ShortestCase{
            "two_intervals_fed_by_vars_each_reassigned_with_a_literal",
            R"(
sequence main() {
    p := i64 ns(100ms)
    q := i64 ns(60ms)
    stage run {
        time.interval(period=p) -> %a%
        time.interval(period=q) -> %b%
        1 => faster
    }
    stage faster {
        p = i64 ns(10ms)
        q = i64 ns(45ms)
    }
}
true => main()
)",
            10
        },
        ShortestCase{
            "two_intervals_fed_by_vars_expression_reassignments_excluded",
            R"(
sequence main() {
    p := i64 ns(100ms)
    q := i64 ns(60ms)
    stage run {
        time.interval(period=p) -> %a%
        time.interval(period=q) -> %b%
        1 => faster
    }
    stage faster {
        p = i64 ns(2 * 25ms)
        q = i64 ns(3 * 20ms)
    }
}
true => main()
)",
            60
        },
        ShortestCase{
            "two_literal_waits",
            R"(
time.wait(duration=75ms) -> %a%
time.wait(duration=50ms) -> %b%
)",
            50
        },
        ShortestCase{
            "two_waits_fed_by_vars_each_reassigned_with_a_literal",
            R"(
sequence main() {
    d := i64 ns(80ms)
    e := i64 ns(50ms)
    stage run {
        time.wait(duration=d) -> %a%
        time.wait(duration=e) -> %b%
        1 => faster
    }
    stage faster {
        d = i64 ns(30ms)
        e = i64 ns(35ms)
    }
}
true => main()
)",
            30
        },
        ShortestCase{
            "interval_and_wait_fed_by_vars_never_reassigned",
            R"(
sequence main() {
    p := i64 ns(100ms)
    d := i64 ns(75ms)
    stage run {
        time.interval(period=p) -> %a%
        time.wait(duration=d) -> %b%
    }
}
true => main()
)",
            75
        },
        ShortestCase{
            "interval_and_wait_fed_by_vars_each_reassigned_with_a_literal",
            R"(
sequence main() {
    p := i64 ns(100ms)
    d := i64 ns(80ms)
    stage run {
        time.interval(period=p) -> %a%
        time.wait(duration=d) -> %b%
        1 => faster
    }
    stage faster {
        p = i64 ns(60ms)
        d = i64 ns(30ms)
    }
}
true => main()
)",
            30
        },
        ShortestCase{
            "interval_and_wait_fed_by_vars_expression_reassignments_excluded",
            R"(
sequence main() {
    p := i64 ns(100ms)
    d := i64 ns(75ms)
    stage run {
        time.interval(period=p) -> %a%
        time.wait(duration=d) -> %b%
        1 => faster
    }
    stage faster {
        p = i64 ns(2 * 25ms)
        d = i64 ns(3 * 15ms)
    }
}
true => main()
)",
            75
        },
        ShortestCase{
            "literal_interval_and_reassigned_var_wait",
            R"(
sequence main() {
    d := i64 ns(60ms)
    stage run {
        time.interval(period=100ms) -> %a%
        time.wait(duration=d) -> %b%
        1 => faster
    }
    stage faster {
        d = i64 ns(45ms)
    }
}
true => main()
)",
            45
        },
        ShortestCase{
            "var_interval_two_reassignment_sites",
            R"(
sequence main() {
    p := i64 ns(100ms)
    stage run {
        time.interval(period=p) -> %a%
        1 => mid
    }
    stage mid {
        p = i64 ns(50ms)
        1 => fast
    }
    stage fast {
        p = i64 ns(30ms)
    }
}
true => main()
)",
            30
        },
        ShortestCase{
            "same_var_feeding_both_timer_kinds",
            R"(
sequence main() {
    p := i64 ns(40ms)
    stage run {
        time.interval(period=p) -> %a%
        time.wait(duration=p) -> %b%
        1 => faster
    }
    stage faster {
        p = i64 ns(30ms)
    }
}
true => main()
)",
            30
        },
        ShortestCase{
            "reassignment_in_an_unreached_stage_still_counts",
            R"(
sequence main() {
    p := i64 ns(100ms)
    stage run {
        time.interval(period=p) -> %a%
    }
    stage never {
        p = i64 ns(30ms)
    }
}
true => main()
)",
            30
        }
    ),
    [](const testing::TestParamInfo<ShortestCase> &info) { return info.param.name; }
);

/// @brief the loop rate that AUTO selects from the shortest timer span of a program.
enum class Rate { HIGH, MEDIUM, LOW };

/// @brief returns the mode that AUTO selects for rate on this machine.
runtime::loop::ExecutionMode auto_mode(const Rate rate) {
    const bool rt = x::thread::rt::has_support();
    switch (rate) {
        case Rate::HIGH:
            return rt ? runtime::loop::ExecutionMode::RT_EVENT
                      : runtime::loop::ExecutionMode::HIGH_RATE;
        case Rate::MEDIUM:
            return rt ? runtime::loop::ExecutionMode::RT_EVENT
                      : runtime::loop::ExecutionMode::AUTO;
        case Rate::LOW:
            return runtime::loop::ExecutionMode::AUTO;
    }
    return runtime::loop::ExecutionMode::AUTO;
}

struct UnitCase {
    std::string name;
    /// @brief the literal that declares the timer variable.
    std::string declared;
    /// @brief the literal that a later stage assigns to the timer variable.
    std::string reassigned;
    x::telem::TimeSpan expected;
    Rate rate;
};

class ShortestSpanUnitTest : public testing::TestWithParam<UnitCase> {};

/// @brief Test that a timer variable in a unit gives the shortest span and loop rate.
TEST_P(ShortestSpanUnitTest, IsTheShortestSpanOfAVariableInAUnit) {
    const auto &c = GetParam();
    const auto client = new_test_client();
    const auto shortest = compile_shortest(
        client,
        "sequence main() {\n    p := " + c.declared +
            R"(
    stage run {
        time.interval(period=p) -> %a%
        time.wait(duration=p) -> %b%
        1 => faster
    }
    stage faster {
        p = )" +
            c.reassigned + "\n    }\n}\ntrue => main()\n"
    );
    EXPECT_EQ(shortest, c.expected);
    EXPECT_EQ(runtime::loop::Config().apply_defaults(shortest).mode, auto_mode(c.rate));
}

INSTANTIATE_TEST_SUITE_P(
    Units,
    ShortestSpanUnitTest,
    testing::Values(
        UnitCase{
            "ns_high",
            "5000000ns",
            "500000ns",
            500 * x::telem::MICROSECOND,
            Rate::HIGH
        },
        UnitCase{
            "ns_medium",
            "5000000ns",
            "2000000ns",
            2 * x::telem::MILLISECOND,
            Rate::MEDIUM
        },
        UnitCase{
            "ns_low",
            "50000000ns",
            "5000000ns",
            5 * x::telem::MILLISECOND,
            Rate::LOW
        },
        UnitCase{"us_high", "5000us", "500us", 500 * x::telem::MICROSECOND, Rate::HIGH},
        UnitCase{
            "us_medium",
            "5000us",
            "2000us",
            2 * x::telem::MILLISECOND,
            Rate::MEDIUM
        },
        UnitCase{"us_low", "50000us", "5000us", 5 * x::telem::MILLISECOND, Rate::LOW},
        UnitCase{
            "us_reassigned_to_a_longer_span",
            "500us",
            "5000us",
            500 * x::telem::MICROSECOND,
            Rate::HIGH
        },
        UnitCase{
            "us_reassigned_with_a_literal_in_ms",
            "5000us",
            "2ms",
            2 * x::telem::MILLISECOND,
            Rate::MEDIUM
        },
        UnitCase{
            "ms_medium_at_the_high_rate_threshold",
            "10ms",
            "1ms",
            x::telem::MILLISECOND,
            Rate::MEDIUM
        },
        UnitCase{"ms_medium", "10ms", "2ms", 2 * x::telem::MILLISECOND, Rate::MEDIUM},
        UnitCase{
            "ms_low_at_the_rt_event_threshold",
            "10ms",
            "3ms",
            3 * x::telem::MILLISECOND,
            Rate::LOW
        },
        UnitCase{"ms_low", "500ms", "250ms", 250 * x::telem::MILLISECOND, Rate::LOW},
        UnitCase{
            "ms_reassigned_to_a_longer_span",
            "2ms",
            "500ms",
            2 * x::telem::MILLISECOND,
            Rate::MEDIUM
        },
        UnitCase{
            "ms_reassigned_with_a_literal_in_s",
            "5000ms",
            "2s",
            2 * x::telem::SECOND,
            Rate::LOW
        },
        UnitCase{"s_low", "5s", "1s", x::telem::SECOND, Rate::LOW},
        UnitCase{"s_low_long", "60s", "30s", 30 * x::telem::SECOND, Rate::LOW},
        UnitCase{
            "s_reassigned_to_a_longer_span",
            "1s",
            "5s",
            x::telem::SECOND,
            Rate::LOW
        },
        UnitCase{
            "s_reassigned_with_a_literal_in_min",
            "600s",
            "2min",
            2 * x::telem::MINUTE,
            Rate::LOW
        },
        UnitCase{"min_low", "5min", "1min", x::telem::MINUTE, Rate::LOW},
        UnitCase{"min_low_long", "30min", "10min", 10 * x::telem::MINUTE, Rate::LOW},
        UnitCase{
            "min_reassigned_to_a_longer_span",
            "1min",
            "5min",
            x::telem::MINUTE,
            Rate::LOW
        },
        UnitCase{"h_low", "2h", "1h", x::telem::HOUR, Rate::LOW},
        UnitCase{"h_low_long", "24h", "12h", 12 * x::telem::HOUR, Rate::LOW},
        UnitCase{"h_reassigned_to_a_longer_span", "1h", "2h", x::telem::HOUR, Rate::LOW}
    ),
    [](const testing::TestParamInfo<UnitCase> &info) { return info.param.name; }
);

class ShortestSpanRateTest : public testing::TestWithParam<UnitCase> {};

/// @brief Test that an interval variable in a rate unit gives the shortest span.
TEST_P(ShortestSpanRateTest, IsTheShortestSpanOfAnIntervalVariableInARateUnit) {
    const auto &c = GetParam();
    const auto client = new_test_client();
    const auto shortest = compile_shortest(
        client,
        "sequence main() {\n    p := " + c.declared +
            R"(
    stage run {
        time.interval(period=p) -> %a%
        1 => faster
    }
    stage faster {
        p = )" +
            c.reassigned + "\n    }\n}\ntrue => main()\n"
    );
    EXPECT_EQ(shortest, c.expected);
    EXPECT_EQ(runtime::loop::Config().apply_defaults(shortest).mode, auto_mode(c.rate));
}

INSTANTIATE_TEST_SUITE_P(
    Units,
    ShortestSpanRateTest,
    testing::Values(
        UnitCase{"hz_high", "200hz", "2000hz", 500 * x::telem::MICROSECOND, Rate::HIGH},
        UnitCase{
            "hz_medium",
            "200hz",
            "500hz",
            2 * x::telem::MILLISECOND,
            Rate::MEDIUM
        },
        UnitCase{"hz_low", "20hz", "200hz", 5 * x::telem::MILLISECOND, Rate::LOW},
        UnitCase{
            "hz_reassigned_to_a_lower_rate",
            "500hz",
            "20hz",
            2 * x::telem::MILLISECOND,
            Rate::MEDIUM
        },
        UnitCase{
            "hz_reassigned_with_a_literal_in_khz",
            "200hz",
            "2khz",
            500 * x::telem::MICROSECOND,
            Rate::HIGH
        },
        UnitCase{"khz_high", "1khz", "2khz", 500 * x::telem::MICROSECOND, Rate::HIGH}
    ),
    [](const testing::TestParamInfo<UnitCase> &info) { return info.param.name; }
);

const std::string_view FORMAT_WAT = R"wat(
(module
  (import "time" "format" (func $format (param i64 i32 i32) (result i32)))
  (func (export "call_format") (param i64 i32 i32) (result i32)
    (call $format (local.get 0) (local.get 1) (local.get 2)))
)
)wat";

/// @brief binds the time module into a guest that imports only time.format.
struct FormatFixture {
    std::shared_ptr<strings::State> str_state;
    /// @brief every warning the module reported, as message and description.
    std::vector<std::pair<std::string, std::string>> reports;
    Module mod;
    wasmtime::Engine engine;
    wasmtime::Store store;
    wasmtime::Linker linker;
    wasmtime::Instance instance;

    FormatFixture():
        str_state(std::make_shared<strings::State>()),
        mod(str_state,
            std::make_shared<channels::State>(),
            [this](const std::string &message, const std::string &description) {
                this->reports.emplace_back(message, description);
            }),
        store(engine),
        linker(engine),
        instance(setup_instance()) {}

    std::string format(
        const int64_t ns,
        const std::string_view fmt = "",
        const std::string_view zone = ""
    ) {
        const auto handle = static_cast<int32_t>(str_state->create(std::string(fmt)));
        const auto zone_handle = static_cast<int32_t>(
            str_state->create(std::string(zone))
        );
        return str_state->get(call(ns, handle, zone_handle));
    }

    /// @brief calls time.format with raw format and zone handles and returns the
    /// result handle.
    uint32_t call(const int64_t ns, const int32_t handle, const int32_t zone = 0) {
        auto fn = std::get<wasmtime::Func>(instance.get(store, "call_format").value());
        const auto result = fn.call(
                                  store,
                                  {wasmtime::Val(ns),
                                   wasmtime::Val(handle),
                                   wasmtime::Val(zone)}
        )
                                .unwrap();
        return static_cast<uint32_t>(result[0].i32());
    }

private:
    wasmtime::Instance setup_instance() {
        mod.bind_to(linker, store);
        auto wasm_mod = wasmtime::Module::compile(engine, FORMAT_WAT).unwrap();
        return linker.instantiate(store, wasm_mod).unwrap();
    }
};

/// @brief it should warn and return the empty string on an unknown format handle.
TEST(FormatTest, WarnsOnAnUnknownFormatHandle) {
    FormatFixture f;
    EXPECT_EQ(f.call(0, 999, 0), 0);
    ASSERT_EQ(f.reports.size(), 1);
    EXPECT_EQ(f.reports[0].first, "Failed to format timestamp");
    EXPECT_EQ(f.reports[0].second, "The Arc runtime passed an invalid string handle.");
}

/// @brief it should warn and return the empty string on an unknown time zone handle.
TEST(FormatTest, WarnsOnAnUnknownTimeZoneHandle) {
    FormatFixture f;
    EXPECT_EQ(f.call(0, 0, 999), 0);
    ASSERT_EQ(f.reports.size(), 1);
    EXPECT_EQ(f.reports[0].first, "Failed to format timestamp");
    EXPECT_EQ(f.reports[0].second, "The Arc runtime passed an invalid string handle.");
}

/// @brief it should warn and return the empty string on an invalid zone.
TEST(FormatTest, WarnsOnAnInvalidZone) {
    FormatFixture f;
    EXPECT_EQ(f.format(0, "", "America/Denvr"), "");
    ASSERT_EQ(f.reports.size(), 1);
    EXPECT_EQ(f.reports[0].first, "Failed to format timestamp");
    EXPECT_EQ(f.reports[0].second, "The time zone \"America/Denvr\" is invalid.");
}

/// @brief it should format valid format and zone handles without a warning.
TEST(FormatTest, FormatsValidHandlesWithoutAWarning) {
    FormatFixture f;
    EXPECT_EQ(f.format(0, "%Y"), "1970");
    EXPECT_EQ(f.str_state->get(f.call(0, 0, 0)), "1970-01-01T00:00:00Z");
    EXPECT_EQ(f.format(0, "", "America/Denver"), "1969-12-31T17:00:00-07:00");
    EXPECT_TRUE(f.reports.empty());
}

/// @brief it should match the ISO 8601 vectors byte for byte with no format.
TEST(FormatTest, MatchesTheISO8601Vectors) {
    FormatFixture f;
    EXPECT_EQ(f.format(0), "1970-01-01T00:00:00Z");
    EXPECT_EQ(f.format(1'500'000'000), "1970-01-01T00:00:01.5Z");
    EXPECT_EQ(f.format(1'000'000'001), "1970-01-01T00:00:01.000000001Z");
    EXPECT_EQ(f.format(1'000'000'000'000'000'000), "2001-09-09T01:46:40Z");
    EXPECT_EQ(f.format(-1'000'000'000'000'000'000), "1938-04-24T22:13:20Z");
    EXPECT_EQ(f.format(1'326'789'125'000'000'000), "2012-01-17T08:32:05Z");
    EXPECT_EQ(f.format(1'326'789'125'250'000'000), "2012-01-17T08:32:05.25Z");
    EXPECT_EQ(f.format(1'709'251'199'999'999'999), "2024-02-29T23:59:59.999999999Z");
    EXPECT_EQ(f.format(946'684'800'000'000'000), "2000-01-01T00:00:00Z");
}

/// @brief Tuesday, January 17, 2012 at 08:32:05.25 UTC, in ISO week 3.
constexpr int64_t STAMP = 1'326'789'125'250'000'000;

/// @brief it should expand every format code as the Go table does.
TEST(FormatTest, ExpandsEveryCode) {
    FormatFixture f;
    EXPECT_EQ(f.format(STAMP, "%Y"), "2012");
    EXPECT_EQ(f.format(STAMP, "%y"), "12");
    EXPECT_EQ(f.format(STAMP, "%m"), "01");
    EXPECT_EQ(f.format(STAMP, "%d"), "17");
    EXPECT_EQ(f.format(STAMP, "%e"), "17");
    EXPECT_EQ(f.format(STAMP, "%H"), "08");
    EXPECT_EQ(f.format(STAMP, "%I"), "08");
    EXPECT_EQ(f.format(STAMP, "%M"), "32");
    EXPECT_EQ(f.format(STAMP, "%S"), "05");
    EXPECT_EQ(f.format(STAMP, "%j"), "017");
    EXPECT_EQ(f.format(STAMP, "%f"), "250000");
    EXPECT_EQ(f.format(STAMP, "%N"), "250000000");
    EXPECT_EQ(f.format(STAMP, "%u"), "2");
    EXPECT_EQ(f.format(STAMP, "%w"), "2");
    EXPECT_EQ(f.format(STAMP, "%U"), "03");
    EXPECT_EQ(f.format(STAMP, "%W"), "03");
    EXPECT_EQ(f.format(STAMP, "%G"), "2012");
    EXPECT_EQ(f.format(STAMP, "%V"), "03");
    EXPECT_EQ(f.format(STAMP, "%z"), "+0000");
    EXPECT_EQ(f.format(STAMP, "%Z"), "UTC");
    EXPECT_EQ(f.format(STAMP, "%F"), "2012-01-17");
    EXPECT_EQ(f.format(STAMP, "%T"), "08:32:05");
    EXPECT_EQ(f.format(STAMP, "%%"), "%");
    EXPECT_EQ(f.format(STAMP, "%C"), "20");
    EXPECT_EQ(f.format(STAMP, "%D"), "01/17/12");
    EXPECT_EQ(f.format(STAMP, "%g"), "12");
    EXPECT_EQ(f.format(STAMP, "%n"), "\n");
    EXPECT_EQ(f.format(STAMP, "%R"), "08:32");
    EXPECT_EQ(f.format(STAMP, "%t"), "\t");
    EXPECT_EQ(f.format(STAMP, "%a"), "Tue");
    EXPECT_EQ(f.format(STAMP, "%A"), "Tuesday");
    EXPECT_EQ(f.format(STAMP, "%b"), "Jan");
    EXPECT_EQ(f.format(STAMP, "%h"), "Jan");
    EXPECT_EQ(f.format(STAMP, "%B"), "January");
    EXPECT_EQ(f.format(STAMP, "%p"), "AM");
    EXPECT_EQ(f.format(STAMP, "%c"), "Tue Jan 17 08:32:05 2012");
    EXPECT_EQ(f.format(STAMP, "%x"), "01/17/12");
    EXPECT_EQ(f.format(STAMP, "%X"), "08:32:05");
    EXPECT_EQ(f.format(STAMP, "%r"), "08:32:05 AM");
    EXPECT_EQ(f.format(STAMP, "%Y-%m-%d %H:%M:%S.%f"), "2012-01-17 08:32:05.250000");
    EXPECT_EQ(f.format(STAMP, "T+%S s"), "T+05 s");
}

/// @brief it should match C and Python for week numbers, the 12-hour clock, and ISO
/// week rollover.
TEST(FormatTest, MatchesCAndPythonAtTheEdges) {
    FormatFixture f;
    // Sunday, January 1, 2012 at midnight.
    EXPECT_EQ(
        f.format(1'325'376'000'000'000'000, "%u %w %U %W %I %e %j"),
        "7 0 01 00 12  1 001"
    );
    // Noon and one o'clock on January 17, 2012.
    EXPECT_EQ(f.format(1'326'801'600'000'000'000, "%I"), "12");
    EXPECT_EQ(f.format(1'326'805'200'000'000'000, "%I"), "01");
    // January 1, 2021 falls in ISO week 53 of 2020.
    EXPECT_EQ(f.format(1'609'459'200'000'000'000, "%G-%V %Y"), "2020-53 2021");
    // December 30, 2024 falls in ISO week 1 of 2025.
    EXPECT_EQ(f.format(1'735'516'800'000'000'000, "%G-%V %Y"), "2025-01 2024");
    EXPECT_EQ(f.format(0, "%F %T"), "1970-01-01 00:00:00");
    EXPECT_EQ(f.format(-1'000'000'000'000'000'000, "%F %T"), "1938-04-24 22:13:20");
    // The two-digit ISO year follows %G, not %Y.
    EXPECT_EQ(f.format(1'609'459'200'000'000'000, "%g %y"), "20 21");
    EXPECT_EQ(f.format(1'735'516'800'000'000'000, "%g %y"), "25 24");
    // Midnight on the 12-hour clock, with a one-digit day.
    EXPECT_EQ(
        f.format(1'325'376'000'000'000'000, "%p %r %c"),
        "AM 12:00:00 AM Sun Jan  1 00:00:00 2012"
    );
    // The last second before noon, noon, and one o'clock in the afternoon.
    EXPECT_EQ(f.format(1'326'801'599'000'000'000, "%p %r"), "AM 11:59:59 AM");
    EXPECT_EQ(f.format(1'326'801'600'000'000'000, "%p %r"), "PM 12:00:00 PM");
    EXPECT_EQ(f.format(1'326'805'200'000'000'000, "%p %r"), "PM 01:00:00 PM");
    // A Sunday in December.
    EXPECT_EQ(
        f.format(1'356'893'100'000'000'000, "%a %A %b %B %h %p %c"),
        "Sun Sunday Dec December Dec PM Sun Dec 30 18:45:00 2012"
    );
}

/// @brief it should format the ends of the timestamp range without overflow.
TEST(FormatTest, HoldsAtTheEndsOfTheRange) {
    FormatFixture f;
    const std::string_view fmt = "%F %T.%N %j %w %G-%V %C %g";
    EXPECT_EQ(f.format(-1, fmt), "1969-12-31 23:59:59.999999999 365 3 1970-01 19 70");
    EXPECT_EQ(
        f.format(999'999'999, fmt),
        "1970-01-01 00:00:00.999999999 001 4 1970-01 19 70"
    );
    EXPECT_EQ(
        f.format(INT64_MIN, fmt),
        "1677-09-21 00:12:43.145224192 264 2 1677-38 16 77"
    );
    EXPECT_EQ(f.format(INT64_MIN + 1, "%F %T.%N"), "1677-09-21 00:12:43.145224193");
    EXPECT_EQ(
        f.format(INT64_MAX, fmt),
        "2262-04-11 23:47:16.854775807 101 5 2262-15 22 62"
    );
    EXPECT_EQ(
        f.format(INT64_MIN, "%c %r %x"),
        "Tue Sep 21 00:12:43 1677 12:12:43 AM 09/21/77"
    );
    EXPECT_EQ(
        f.format(INT64_MAX, "%c %r %x"),
        "Fri Apr 11 23:47:16 2262 11:47:16 PM 04/11/62"
    );
}

/// @brief it should copy an unknown code and a trailing percent through unchanged.
TEST(FormatTest, CopiesAnUnknownCodeThrough) {
    FormatFixture f;
    EXPECT_EQ(f.format(STAMP, "%Q %"), "%Q %");
}

/// @brief one row of the time zone table, shared with the Go spec of the same name.
struct ZoneCase {
    /// @brief names the row in a failure.
    const char *name;
    /// @brief the timestamp to format.
    int64_t ns;
    /// @brief the format string.
    const char *format;
    /// @brief the IANA zone, or empty for UTC.
    const char *zone;
    /// @brief the text time.format must print.
    const char *expected;
};

/// @brief a Saturday in March before daylight time starts, and a day in July.
constexpr int64_t WINTER = 1'772'895'845'000'000'000;
constexpr int64_t SUMMER = 1'784'116'800'000'000'000;
/// @brief January 1, 1800, when Denver kept local mean time at UTC-6:59:56.
constexpr int64_t EIGHTEEN_HUNDRED = -5'364'662'400'000'000'000;

/// @brief it should print local time in a zone.
TEST(FormatTest, PrintsLocalTimeInAZone) {
    const ZoneCase cases[] = {
        {"Denver in winter",
         WINTER,
         "%H:%M %Z %z",
         "America/Denver",
         "08:04 MST -0700"},
        {"Denver in summer",
         SUMMER,
         "%H:%M %Z %z",
         "America/Denver",
         "06:00 MDT -0600"},
        {"ISO 8601 with an offset",
         WINTER + 250'000'000,
         "",
         "America/Denver",
         "2026-03-07T08:04:05.25-07:00"},
        {"Phoenix in summer",
         SUMMER,
         "%H:%M %Z %z",
         "America/Phoenix",
         "05:00 MST -0700"},
        {"Edmonton in summer",
         SUMMER,
         "%H:%M %Z %z",
         "America/Edmonton",
         "06:00 MDT -0600"},
        {"Toronto in summer",
         SUMMER,
         "%H:%M %Z %z",
         "America/Toronto",
         "08:00 EDT -0400"},
        {"Berlin in winter", WINTER, "%H:%M %Z %z", "Europe/Berlin", "16:04 CET +0100"},
        {"Berlin in summer",
         SUMMER,
         "%H:%M %Z %z",
         "Europe/Berlin",
         "14:00 CEST +0200"},
        {"the UTC zone", WINTER, "", "UTC", "2026-03-07T15:04:05Z"},
        {"no zone", WINTER, "%Z %z", "", "UTC +0000"},
        {"a half-hour offset",
         WINTER,
         "%H:%M %Z %z",
         "Asia/Kolkata",
         "20:34 IST +0530"},
        {"a 45-minute offset",
         WINTER,
         "%H:%M %Z %z",
         "Asia/Kathmandu",
         "20:49 +0545 +0545"},
        {"a lower case name", WINTER, "%H:%M %Z", "america/denver", "08:04 MST"},
        {"a short alias", WINTER, "%H:%M %Z", "US/Mountain", "08:04 MST"},
        {"a lower case short alias", SUMMER, "%H:%M %Z", "us/mountain", "06:00 MDT"},
        {"the last second before the daylight gap",
         1'772'960'399'000'000'000,
         "%H:%M:%S %Z",
         "America/Denver",
         "01:59:59 MST"},
        {"the first second of daylight time",
         1'772'960'400'000'000'000,
         "%H:%M:%S %Z",
         "America/Denver",
         "03:00:00 MDT"},
        {"the repeated hour in daylight time",
         1'793'518'200'000'000'000,
         "%H:%M %Z",
         "America/Denver",
         "01:30 MDT"},
        {"the repeated hour in standard time",
         1'793'521'800'000'000'000,
         "%H:%M %Z",
         "America/Denver",
         "01:30 MST"},
        {"a date, day, and week that change with the zone",
         1'767'236'400'000'000'000,
         "%Y-%m-%d %j %U %a",
         "America/Denver",
         "2025-12-31 365 52 Wed"},
        {"the latest timestamp at UTC+14",
         INT64_MAX,
         "",
         "Etc/GMT-14",
         "2262-04-12T13:47:16.854775807+14:00"},
        {"the earliest timestamp at UTC-12",
         INT64_MIN,
         "",
         "Etc/GMT+12",
         "1677-09-20T12:12:43.145224192-12:00"},
        {"a local mean time offset with seconds",
         EIGHTEEN_HUNDRED,
         "%H:%M:%S %Z %z",
         "America/Denver",
         "17:00:04 LMT -0659"},
        {"ISO 8601 with a local mean time offset",
         EIGHTEEN_HUNDRED,
         "",
         "America/Denver",
         "1799-12-31T17:00:04-06:59"},
        {"London on UTC in winter",
         WINTER,
         "",
         "Europe/London",
         "2026-03-07T15:04:05Z"},
        {"London in summer", SUMMER, "", "Europe/London", "2026-07-15T13:00:00+01:00"},
    };
    FormatFixture f;
    for (const auto &c: cases)
        EXPECT_EQ(f.format(c.ns, c.format, c.zone), c.expected) << c.name;
    EXPECT_TRUE(f.reports.empty());
}

/// @brief it should format sampled days from 1970 to 2100 as the C library does.
TEST(FormatTest, MatchesTheCLibraryOnSampledDays) {
    const char *format = "%Y-%m-%d %H:%M:%S %e %j %u %w %U %W %G-%V %C %y %g %D %R %F "
                         "%T %a %A %b %B %h %p %r %x %X";
    // The Windows C library prints %c in its own form, so %c is checked against the
    // C standard's definition instead.
    const char *standard_c = "%a %b %e %T %Y";
    // The sweep checks the week on each side of a new year, where the week and day of
    // year codes roll over, and every 97th day. 4'133'980'800 is 2101-01-01T00:00:00Z.
    int n = 0;
    for (int64_t sec = 13 * 3600 + 4 * 60 + 5; sec < 4'133'980'800; sec += 86400) {
        n++;
        const auto t = static_cast<std::time_t>(sec);
        std::tm tm{};
#ifdef _WIN32
        ASSERT_EQ(gmtime_s(&tm, &t), 0) << sec;
#else
        ASSERT_NE(gmtime_r(&t, &tm), nullptr) << sec;
#endif
        const bool new_year = (tm.tm_mon == 0 && tm.tm_mday <= 7) ||
                              (tm.tm_mon == 11 && tm.tm_mday >= 25);
        if (!new_year && n % 97 != 0) continue;
        char buf[256];
        const size_t n = std::strftime(buf, sizeof(buf), format, &tm);
        ASSERT_GT(n, 0u) << sec;
        const auto ts = x::telem::Timestamp(sec * 1'000'000'000);
        EXPECT_EQ(strftime(ts, format), std::string(buf, n)) << sec;
        const size_t c_n = std::strftime(buf, sizeof(buf), standard_c, &tm);
        ASSERT_GT(c_n, 0u) << sec;
        EXPECT_EQ(strftime(ts, "%c"), std::string(buf, c_n)) << sec;
    }
}

namespace {
/// @brief returns s with the clock and alignment that the Core and the bus give it.
x::telem::Series on_clock(x::telem::Series s, const uint32_t clock, const uint64_t a) {
    s.clock = clock;
    s.alignment = x::telem::Alignment(a);
    return s;
}

/// @brief returns a series of stamps on clock at alignment a.
x::telem::Series
stamps_on(const std::vector<int64_t> &stamps, const uint32_t clock, const uint64_t a) {
    return on_clock(x::telem::Series(stamps, x::telem::TIMESTAMP_T), clock, a);
}

/// @brief returns the Arc type of a timestamp.
types::Type timestamp_type() {
    types::Type t{.kind = types::Kind::I64};
    types::Unit unit;
    unit.dimensions.time = 1;
    unit.scale = 1;
    unit.name = "ns";
    t.unit = unit;
    return t;
}

/// @brief returns a frame that writer published on the bus, with data on ch in time
/// group group, and time as the time of that group.
x::telem::Frame bus_frame(
    const uint64_t writer,
    const types::ChannelKey ch,
    x::telem::Series data,
    const uint32_t group,
    x::telem::Series time
) {
    x::telem::Frame frame(2);
    frame.writer = writer;
    frame.groups = std::make_unique<std::vector<uint32_t>>();
    frame.emplace(ch, std::move(data));
    frame.groups->back() = group;
    frame.emplace_time(group, std::move(time));
    return frame;
}

const std::string_view OF_WAT = R"wat(
(module
  (import "channels" "read_f64" (func $read (param i32) (result f64)))
  (import "time" "of" (func $of (param i32) (result i64)))
  (func (export "read_and_of") (param i32) (result f64 i64)
    (call $read (local.get 0))
    (call $of (local.get 0)))
)
)wat";

/// @brief a source node of a test program: an `of` or an `on` node of a channel.
struct Source {
    std::string key;
    std::string type;
    types::ChannelKey channel;
};

/// @brief what a source node emitted in one next: its data and its time.
struct Emitted {
    std::vector<int64_t> data;
    std::vector<int64_t> time;
};
}

/// @brief runs a guest that reads a channel and calls `time.of` in one call, and the
/// `of` and `on` nodes of a program, over one channel state.
class OfFixture {
public:
    std::shared_ptr<channels::State> channel_state;
    std::shared_ptr<strings::State> str_state = std::make_shared<strings::State>();
    ir::IR ir;
    std::shared_ptr<runtime::state::State> state;
    Module mod;
    std::unordered_map<std::string, std::unique_ptr<runtime::node::Node>> nodes;
    /// @brief the errors that the nodes reported.
    std::vector<x::errors::Error> errors;
    wasmtime::Engine engine;
    wasmtime::Store store;
    wasmtime::Linker linker;
    wasmtime::Instance instance;

    explicit OfFixture(
        const std::vector<channels::Digest> &digests,
        const std::vector<Source> &sources = {}
    ):
        channel_state(
            std::make_shared<channels::State>(digests, testutil::groups_of(digests))
        ),
        ir(build_ir(sources)),
        state(ASSERT_NIL_P(
            runtime::state::State::open(
                runtime::state::Config{
                    .ir = ir,
                    .channels = digests,
                    .groups = testutil::groups_of(digests),
                },
                channel_state,
                str_state,
                std::make_shared<series::State>(),
                std::make_shared<stateful::Variables>()
            )
        )),
        mod(str_state, channel_state, discard),
        store(engine),
        linker(engine),
        instance(setup_instance()) {
        for (const auto &n: this->ir.nodes) {
            runtime::node::Config cfg(
                this->ir,
                n,
                ASSERT_NIL_P(this->state->node(n.key))
            );
            this->nodes[n.key] = n.type == "of"
                                   ? ASSERT_NIL_P(this->mod.create(std::move(cfg)))
                                   : ASSERT_NIL_P(
                                         channels::create_source(
                                             std::move(cfg),
                                             channels::Emits::Data
                                         )
                                     );
        }
    }

    /// @brief reads key and the stamp of the sample that the read gives, in one call
    /// of the guest. reserve makes the stamps of an arrival, as the WASM node sets it.
    std::pair<double, int64_t> read_and_of(
        const types::ChannelKey key,
        const channels::ReserveStamps &reserve = runtime::testutil::reserve_stamps()
    ) {
        this->channel_state->set_reserve_stamps(reserve);
        auto fn = std::get<wasmtime::Func>(
            this->instance.get(this->store, "read_and_of").value()
        );
        const auto result = fn.call(
                                  this->store,
                                  {wasmtime::Val(static_cast<int32_t>(key))}
        )
                                .unwrap();
        return {result[0].f64(), result[1].i64()};
    }

    /// @brief runs the node of key once and returns what it emitted, or nullopt when it
    /// did not fire.
    std::optional<Emitted> next(
        const std::string &key,
        const channels::ReserveStamps &reserve = runtime::testutil::reserve_stamps()
    ) {
        bool fired = false;
        auto ctx = testutil::make_context();
        ctx.mark_changed = [&fired](size_t) { fired = true; };
        ctx.reserve_stamps = reserve;
        ctx.report_error = [this](const x::errors::Error &err) {
            this->errors.push_back(err);
        };
        EXPECT_NIL(this->nodes.at(key)->next(ctx));
        if (!fired) return std::nullopt;
        const auto out = ASSERT_NIL_P(this->state->node(key));
        Emitted e;
        const auto &data = *out.output(0);
        for (size_t i = 0; i < data.size(); i++)
            e.data.push_back(
                data.data_type() == x::telem::TIMESTAMP_T
                    ? data.at<int64_t>(static_cast<int>(i))
                    : static_cast<int64_t>(data.at<double>(static_cast<int>(i)))
            );
        e.time = out.output_time(0)->values<int64_t>();
        if (data.data_type() == x::telem::TIMESTAMP_T) {
            EXPECT_EQ(out.output_time(0)->data_type(), x::telem::TIMESTAMP_T);
        }
        return e;
    }

private:
    static ir::IR build_ir(const std::vector<Source> &sources) {
        ir::IR prog;
        for (const auto &src: sources) {
            ir::Node n;
            n.key = src.key;
            n.type = src.type;
            types::Param out;
            out.name = ir::default_output_param;
            out.type = src.type == "of" ? timestamp_type()
                                        : types::Type{.kind = types::Kind::F64};
            n.outputs.push_back(out);
            n.inputs.push_back(
                testutil::param("channel", types::Kind::U32, src.channel)
            );
            prog.nodes.push_back(std::move(n));
        }
        return prog;
    }

    wasmtime::Instance setup_instance() {
        channels::Module(this->channel_state, this->str_state)
            .bind_to(this->linker, this->store);
        this->mod.bind_to(this->linker, this->store);
        auto wasm_mod = wasmtime::Module::compile(this->engine, OF_WAT).unwrap();
        return this->linker.instantiate(this->store, wasm_mod).unwrap();
    }
};

/// @brief it should create an of node only under its module, and not as a bare type.
TEST(TimeModuleTest, HandlesOfOnlyUnderItsModule) {
    const Module factory(
        std::make_shared<strings::State>(),
        std::make_shared<channels::State>(),
        discard
    );
    EXPECT_TRUE(factory.handles("of"));
    EXPECT_FALSE(factory.handles_bare("of"));
}

/// @brief it should give the value of a read and the stamp of the same sample in one
/// call.
TEST(OfTest, BodyGivesTheValueAndItsStamp) {
    OfFixture f({{.key = 1, .data_type = x::telem::FLOAT64_T}});
    x::telem::Frame frame(2);
    frame.emplace(1, on_clock(x::telem::Series(std::vector<double>{1.5, 2.5}), 2, 0));
    frame.emplace_time(x::telem::NO_GROUP, stamps_on({100, 200}, 2, 0));
    f.state->ingest(frame);
    const auto [value, stamp] = f.read_and_of(1);
    EXPECT_DOUBLE_EQ(value, 2.5);
    EXPECT_EQ(stamp, 200);
}

/// @brief it should give each of two channels on two clocks with equal alignments the
/// stamp of its own clock.
TEST(OfTest, BodyKeepsTwoClocksApart) {
    OfFixture f({
        {.key = 1, .data_type = x::telem::FLOAT64_T},
        {.key = 2, .data_type = x::telem::FLOAT64_T},
    });
    x::telem::Frame frame(4);
    frame.emplace(1, on_clock(x::telem::Series(1.0), 11, 0));
    frame.emplace_time(x::telem::NO_GROUP, stamps_on({100}, 11, 0));
    frame.emplace(2, on_clock(x::telem::Series(2.0), 21, 0));
    frame.emplace_time(x::telem::NO_GROUP, stamps_on({900}, 21, 0));
    f.state->ingest(frame);
    EXPECT_EQ(f.read_and_of(1).second, 100);
    EXPECT_EQ(f.read_and_of(2).second, 900);
}

/// @brief it should give a channel the stamps of its new clock after a handoff.
TEST(OfTest, BodyFollowsAHandoffToANewClock) {
    OfFixture f({{.key = 1, .data_type = x::telem::FLOAT64_T}});
    x::telem::Frame first(2);
    first.emplace(1, on_clock(x::telem::Series(1.0), 11, 0));
    first.emplace_time(x::telem::NO_GROUP, stamps_on({100}, 11, 0));
    f.state->ingest(first);
    x::telem::Frame second(2);
    second.emplace(1, on_clock(x::telem::Series(2.0), 21, 0));
    second.emplace_time(x::telem::NO_GROUP, stamps_on({500}, 21, 0));
    f.state->ingest(second);
    const auto [value, stamp] = f.read_and_of(1);
    EXPECT_DOUBLE_EQ(value, 2.0);
    EXPECT_EQ(stamp, 500);
}

/// @brief it should give zero for a channel with no sample, as a read gives zero.
TEST(OfTest, BodyGivesZeroWithNoSample) {
    OfFixture f({{.key = 1, .data_type = x::telem::FLOAT64_T}});
    const auto [value, stamp] = f.read_and_of(1);
    EXPECT_DOUBLE_EQ(value, 0);
    EXPECT_EQ(stamp, 0);
}

/// @brief it should give zero for a sample whose time is not buffered.
TEST(OfTest, BodyGivesZeroWithNoTime) {
    OfFixture f({{.key = 1, .data_type = x::telem::FLOAT64_T}});
    f.state->ingest(x::telem::Frame(1, on_clock(x::telem::Series(3.0), 2, 0)));
    const auto [value, stamp] = f.read_and_of(1);
    EXPECT_DOUBLE_EQ(value, 3.0);
    EXPECT_EQ(stamp, 0);
}

/// @brief it should give a body, and an of node, the stamps that come for a sample in a
/// later frame.
TEST(OfTest, GivesTheStampsOfALaterFrame) {
    OfFixture f(
        {{.key = 1, .data_type = x::telem::FLOAT64_T}},
        {{.key = "of", .type = "of", .channel = 1}}
    );
    f.state->ingest(x::telem::Frame(1, on_clock(x::telem::Series(3.0), 2, 1)));
    EXPECT_FALSE(f.next("of").has_value());
    x::telem::Frame out;
    f.state->flush_into(out, x::telem::Timestamp(1));
    x::telem::Frame times;
    times.emplace_time(x::telem::NO_GROUP, stamps_on({100, 200}, 2, 0));
    f.state->ingest(times);
    EXPECT_EQ(f.read_and_of(1).second, 200);
    const auto fired = f.next("of");
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value().data, std::vector<int64_t>{200});
    EXPECT_EQ(fired.value().time, std::vector<int64_t>{200});
}

/// @brief it should give a virtual series one set of arrival stamps, which a body
/// takes from an on node that made them first.
TEST(OfTest, VirtualSeriesGivesTheBodyTheStampsOfOn) {
    OfFixture f(
        {{.key = 1, .data_type = x::telem::FLOAT64_T, .is_virtual = true}},
        {{.key = "on", .type = "on", .channel = 1}}
    );
    f.state->ingest(
        x::telem::Frame(
            1,
            on_clock(x::telem::Series(std::vector<double>{1, 2, 3}), 0, 0)
        )
    );
    const auto fired = f.next(
        "on",
        runtime::testutil::reserve_stamps(x::telem::Timestamp(500))
    );
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value().time, (std::vector<int64_t>{500, 501, 502}));
    const auto stamp = f.read_and_of(
        1,
        runtime::testutil::reserve_stamps(x::telem::Timestamp(900))
    );
    EXPECT_EQ(stamp.second, 502);
}

/// @brief it should give a body the arrival of a held series, and the on node that
/// takes the series a cycle later stamps of that later cycle.
TEST(OfTest, VirtualSeriesHeldGivesTheBodyItsArrival) {
    OfFixture f(
        {{.key = 1, .data_type = x::telem::FLOAT64_T, .is_virtual = true}},
        {{.key = "on", .type = "on", .channel = 1}}
    );
    x::telem::Frame frame(
        1,
        on_clock(x::telem::Series(std::vector<double>{1, 2}), 0, 0)
    );
    frame.emplace(1, on_clock(x::telem::Series(std::vector<double>{3, 4}), 0, 2));
    f.state->ingest(frame);
    const auto stamps_from = [](const std::int64_t first) {
        return runtime::testutil::reserve_stamps(x::telem::Timestamp(first));
    };
    ASSERT_TRUE(f.next("on", stamps_from(100)).has_value());
    x::telem::Frame out;
    f.state->flush_into(out, x::telem::Timestamp(100));
    const auto fired = f.next("on", stamps_from(500));
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value().data, (std::vector<int64_t>{3, 4}));
    EXPECT_EQ(fired.value().time, (std::vector<int64_t>{500, 501}));
    EXPECT_EQ(f.read_and_of(1, stamps_from(900)).second, 100);
    f.state->flush_into(out, x::telem::Timestamp(600));
    EXPECT_EQ(f.read_and_of(1, stamps_from(900)).second, 100);
}

/// @brief it should give an on node the arrival stamps that a body made first.
TEST(OfTest, VirtualSeriesGivesOnTheStampsOfTheBody) {
    OfFixture f(
        {{.key = 1, .data_type = x::telem::FLOAT64_T, .is_virtual = true}},
        {{.key = "on", .type = "on", .channel = 1}}
    );
    f.state->ingest(
        x::telem::Frame(
            1,
            on_clock(x::telem::Series(std::vector<double>{1, 2, 3}), 0, 0)
        )
    );
    EXPECT_EQ(
        f.read_and_of(1, runtime::testutil::reserve_stamps(x::telem::Timestamp(700)))
            .second,
        702
    );
    const auto fired = f.next(
        "on",
        runtime::testutil::reserve_stamps(x::telem::Timestamp(900))
    );
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value().time, (std::vector<int64_t>{700, 701, 702}));
}

/// @brief it should emit the time series of each new series as data and as time.
TEST(OfTest, FlowEmitsTheTimeOfEachNewSeries) {
    OfFixture f(
        {{.key = 1, .data_type = x::telem::FLOAT64_T}},
        {{.key = "of", .type = "of", .channel = 1}}
    );
    x::telem::Frame first(2);
    first.emplace(1, on_clock(x::telem::Series(std::vector<double>{1, 2}), 2, 0));
    first.emplace_time(x::telem::NO_GROUP, stamps_on({100, 200}, 2, 0));
    f.state->ingest(first);
    const auto a = f.next("of");
    ASSERT_TRUE(a.has_value());
    EXPECT_EQ(a.value().data, (std::vector<int64_t>{100, 200}));
    EXPECT_EQ(a.value().time, (std::vector<int64_t>{100, 200}));
    EXPECT_FALSE(f.next("of").has_value()) << "a series fires once";
    x::telem::Frame second(2);
    second.emplace(1, on_clock(x::telem::Series(3.0), 2, 2));
    second.emplace_time(x::telem::NO_GROUP, stamps_on({300}, 2, 2));
    f.state->ingest(second);
    const auto b = f.next("of");
    ASSERT_TRUE(b.has_value());
    EXPECT_EQ(b.value().data, (std::vector<int64_t>{300}));
    EXPECT_EQ(b.value().time, (std::vector<int64_t>{300}));
}

/// @brief it should leave out the stamps of a series that does not convert to the data
/// type of its channel, as an on node leaves out its samples.
TEST(OfTest, FlowSkipsASeriesThatOnCannotRead) {
    OfFixture f(
        {{.key = 1, .data_type = x::telem::FLOAT64_T}},
        {{.key = "of", .type = "of", .channel = 1},
         {.key = "on", .type = "on", .channel = 1}}
    );
    x::telem::Frame text(2);
    text.emplace(1, on_clock(x::telem::Series(std::vector<std::string>{"x"}), 2, 0));
    text.emplace_time(x::telem::NO_GROUP, stamps_on({100}, 2, 0));
    f.state->ingest(text);
    x::telem::Frame number(2);
    number.emplace(1, on_clock(x::telem::Series(3.0), 2, 1));
    number.emplace_time(x::telem::NO_GROUP, stamps_on({200}, 2, 1));
    f.state->ingest(number);
    const auto on = f.next("on");
    ASSERT_EQ(f.errors.size(), 1U);
    const auto of = f.next("of");
    ASSERT_EQ(f.errors.size(), 2U);
    ASSERT_OCCURRED_AS(f.errors[1], f.errors[0]);
    EXPECT_EQ(f.errors[1].data(), f.errors[0].data());
    ASSERT_TRUE(on.has_value());
    ASSERT_TRUE(of.has_value());
    EXPECT_EQ(on.value().time, std::vector<int64_t>{200});
    EXPECT_EQ(of.value().data, std::vector<int64_t>{200});
}

/// @brief it should give each of two channels on two clocks in one frame the time of
/// its own clock, though their alignments are equal.
TEST(OfTest, FlowKeepsTwoClocksInOneFrameApart) {
    OfFixture f(
        {
            {.key = 1, .data_type = x::telem::FLOAT64_T},
            {.key = 2, .data_type = x::telem::FLOAT64_T},
        },
        {{.key = "of_1", .type = "of", .channel = 1},
         {.key = "of_2", .type = "of", .channel = 2}}
    );
    x::telem::Frame frame(4);
    frame.emplace(1, on_clock(x::telem::Series(1.0), 11, 0));
    frame.emplace_time(x::telem::NO_GROUP, stamps_on({100}, 11, 0));
    frame.emplace(2, on_clock(x::telem::Series(2.0), 21, 0));
    frame.emplace_time(x::telem::NO_GROUP, stamps_on({900}, 21, 0));
    f.state->ingest(frame);
    const auto one = f.next("of_1");
    const auto two = f.next("of_2");
    ASSERT_TRUE(one.has_value());
    ASSERT_TRUE(two.has_value());
    EXPECT_EQ(one.value().data, std::vector<int64_t>{100});
    EXPECT_EQ(two.value().data, std::vector<int64_t>{900});
}

/// @brief it should give a stored channel on the bus the time that its
/// writer gave its group, in a body and in a flow.
TEST(OfTest, StoredChannelOnTheBusTakesTheTimeOfItsGroup) {
    OfFixture f(
        {{.key = 10, .data_type = x::telem::FLOAT64_T}},
        {{.key = "of", .type = "of", .channel = 10}}
    );
    f.state->ingest(bus_frame(
        7,
        10,
        on_clock(x::telem::Series(std::vector<double>{1, 2}), 0, 0),
        0,
        stamps_on({100, 200}, 0, 0)
    ));
    const auto [value, stamp] = f.read_and_of(10);
    EXPECT_DOUBLE_EQ(value, 2);
    EXPECT_EQ(stamp, 200);
    const auto fired = f.next("of");
    ASSERT_TRUE(fired.has_value());
    EXPECT_EQ(fired.value().data, (std::vector<int64_t>{100, 200}));
}
}
