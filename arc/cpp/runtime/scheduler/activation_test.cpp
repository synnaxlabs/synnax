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
#include <cstring>
#include <memory>
#include <new>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/scheduler/scheduler.h"
#include "arc/cpp/runtime/scheduler/testutil/testutil.h"

namespace arc::runtime::scheduler {
using namespace testutil;

TEST_F(SchedulerTest, GatedScopeDoesNotExecuteBeforeActivation) {
    auto &trigger = mock("trigger");
    auto &stage_node = mock("stage_node");
    const auto s = build(gated_stage());
    s->next(tick(x::telem::MILLISECOND));
    EXPECT_EQ(trigger.next_called, 1);
    EXPECT_EQ(stage_node.next_called, 0);
}

TEST_F(SchedulerTest, GatedScopeActivatesOnceHandleFires) {
    mock("trigger", {true});
    auto &stage_node = mock("stage_node");
    const auto s = build(gated_stage());
    s->next(tick(x::telem::MILLISECOND));
    EXPECT_EQ(stage_node.next_called, 1);
    EXPECT_EQ(stage_node.reset_called, 1);
    // Stays active without re-activating; the entry member fired once.
    s->next(tick(2 * x::telem::MILLISECOND));
    EXPECT_EQ(stage_node.next_called, 1);
    EXPECT_EQ(stage_node.reset_called, 1);
}

// Stopping a program calls Scheduler::reset outside any cycle, which hands nodes a
// zero cycle instead of the last cycle's stamp. The stage re-activation on the next
// run resets the node again from inside that cycle.
TEST_F(SchedulerTest, ReactivationAfterResetStampsFromTheNewCycle) {
    mock("trigger", {true});
    auto &stage_node = mock("stage_node");
    const auto s = build(gated_stage());

    const auto first = x::telem::Timestamp(5 * x::telem::SECOND);
    s->next(
        {.now = first,
         .elapsed = x::telem::MILLISECOND,
         .reason = node::RunReason::TimerTick}
    );
    ASSERT_EQ(stage_node.reset_now.size(), 1);
    EXPECT_EQ(stage_node.reset_now[0], first);

    (*s).reset();
    EXPECT_EQ(stage_node.reset_now.back(), x::telem::Timestamp(0));

    const auto second = x::telem::Timestamp(9 * x::telem::SECOND);
    s->next(
        {.now = second,
         .elapsed = x::telem::MILLISECOND,
         .reason = node::RunReason::TimerTick}
    );
    EXPECT_EQ(stage_node.reset_now.back(), second);
}

// A build activates the root before any cycle runs. On reused heap memory, a stamp left
// unset would reach every top-level source as an entry stamp no sample can pass.
TEST_F(SchedulerTest, BuildActivatesRootWithZeroCycle) {
    auto &n = mock("n");
    auto ir = program_of({ir_node("n")}, {}, root_scope({ir::node_member("n")}));
    alignas(Scheduler) std::array<unsigned char, sizeof(Scheduler)> storage{};
    std::memset(storage.data(), 0x7F, storage.size());
    auto *s = new (storage.data()) Scheduler(std::move(ir), this->nodes);
    const auto reset_now = n.reset_now;
    s->~Scheduler();
    ASSERT_EQ(reset_now.size(), 1);
    EXPECT_EQ(reset_now[0], x::telem::Timestamp(0));
}

// Anonymous top-level scopes cannot be referenced by `=>` from source, so the
// analyzer emits them as LivenessAlways to mark them as program entrypoints.
// The parallel cascade activates every always-live child of an active parent.
TEST_F(SchedulerTest, AnonymousTopLevelAlwaysScopeAutoActivates) {
    auto &n = mock("n");
    auto anon = always_scope("anon", {stratum_of({ir::node_member("n")})});
    auto ir = program_of(
        {ir_node("n")},
        {},
        root_scope({ir::scope_member(std::move(anon))})
    );
    const auto s = build(std::move(ir));
    s->next(tick(x::telem::MILLISECOND));
    EXPECT_EQ(n.reset_called, 1);
    EXPECT_EQ(n.next_called, 1);
}

// A named top-level scope with no activation is emitted by the analyzer when
// the user declared `sequence main { ... }` but no `=> main` trigger exists
// anywhere in source. It must stay inert — the only way to activate it is an
// external trigger.
TEST_F(SchedulerTest, NamedTopLevelGatedScopeWithoutHandleStaysInert) {
    auto &n = mock("n");
    auto gated = node_scope("main", "n");
    auto ir = program_of(
        {ir_node("n")},
        {},
        root_scope({ir::scope_member(std::move(gated))})
    );
    const auto s = build(std::move(ir));
    s->next(tick(x::telem::MILLISECOND));
    EXPECT_EQ(n.reset_called, 0);
    EXPECT_EQ(n.next_called, 0);
}

// When an outer gated scope activates via its handle, it cascade-activates a
// nested always-live child.
TEST_F(SchedulerTest, CascadeResetsNestedAlwaysScopeOnActivation) {
    mock("trigger", {true});
    auto &inner = mock("inner");
    auto nested = always_scope("nested", {stratum_of({ir::node_member("inner")})});
    auto outer = parallel_scope(
        "outer",
        {stratum_of({ir::scope_member(std::move(nested))})}
    );
    outer.activations = {
        {.on = ir::Handle{"trigger", "output"}, .kind = ir::EdgeKind::Conditional}
    };
    auto ir = program_of(
        {ir_node("trigger", {"output"}), ir_node("inner")},
        {},
        root_scope({ir::node_member("trigger"), ir::scope_member(std::move(outer))})
    );
    const auto s = build(std::move(ir));
    s->next(tick(x::telem::MILLISECOND));
    EXPECT_EQ(inner.reset_called, 1);
    EXPECT_EQ(inner.next_called, 1);
}

// Exercises the uniform cascade rule at a non-root depth: root (Always) →
// outer (Always) → middle (Always) → leaf node. Any break in the rule would
// leave the leaf unactivated.
TEST_F(SchedulerTest, CascadeThroughNestedAlwaysScopesAtDepth) {
    auto &leaf = mock("leaf");
    auto inner = always_scope("inner", {stratum_of({ir::node_member("leaf")})});
    auto middle = always_scope(
        "middle",
        {stratum_of({ir::scope_member(std::move(inner))})}
    );
    auto outer = always_scope(
        "outer",
        {stratum_of({ir::scope_member(std::move(middle))})}
    );
    auto ir = program_of(
        {ir_node("leaf")},
        {},
        root_scope({ir::scope_member(std::move(outer))})
    );
    const auto s = build(std::move(ir));
    s->next(tick(x::telem::MILLISECOND));
    EXPECT_EQ(leaf.reset_called, 1);
    EXPECT_EQ(leaf.next_called, 1);
}

TEST_F(SchedulerTest, IndependentTopLevelGatedScopes) {
    mock("trigger_a", {true});
    mock("trigger_b");
    auto &a = mock("A");
    auto &b = mock("B");
    auto stage_a = node_scope("stage_a", "A");
    stage_a.activations = {
        {.on = ir::Handle{"trigger_a", "output"}, .kind = ir::EdgeKind::Conditional}
    };
    auto stage_b = node_scope("stage_b", "B");
    stage_b.activations = {
        {.on = ir::Handle{"trigger_b", "output"}, .kind = ir::EdgeKind::Conditional}
    };
    auto ir = program_of(
        {ir_node("trigger_a", {"output"}),
         ir_node("trigger_b", {"output"}),
         ir_node("A"),
         ir_node("B")},
        {},
        root_scope(
            {ir::node_member("trigger_a"),
             ir::node_member("trigger_b"),
             ir::scope_member(std::move(stage_a)),
             ir::scope_member(std::move(stage_b))}
        )
    );
    const auto s = build(std::move(ir));
    s->next(tick(x::telem::MILLISECOND));
    EXPECT_EQ(a.next_called, 1);
    EXPECT_EQ(b.next_called, 0);
}

TEST_F(SchedulerTest, MixedContinuousAndConditionalInSameGraph) {
    auto &a = mock("A", {true, true});
    auto &b = mock("B");
    auto &c = mock("C");
    a.on_next = [](const node::Context &ctx) {
        ctx.mark_changed(0);
        ctx.mark_changed(1);
    };
    auto ir = program_of(
        {ir_node("A", {"data", "trigger"}), ir_node("B"), ir_node("C")},
        {continuous_edge("A", "data", "B", "in"),
         conditional_edge("A", "trigger", "C", "in")},
        root_with_strata(
            {stratum_of({ir::node_member("A")}),
             stratum_of({ir::node_member("B"), ir::node_member("C")})}
        )
    );
    const auto s = build(std::move(ir));
    s->next(tick(x::telem::MILLISECOND));
    EXPECT_EQ(b.next_called, 1);
    EXPECT_EQ(c.next_called, 1);
}

namespace {
/// @brief returns a conditional activation on the handle on, with the given path.
ir::Activation activate(ir::Handle on, std::vector<std::string> path = {}) {
    return {
        .on = std::move(on),
        .kind = ir::EdgeKind::Conditional,
        .path = std::move(path)
    };
}

/// @brief returns a gated stage named key that holds the node key_node.
ir::Member leaf(const std::string &key) {
    return ir::scope_member(
        parallel_scope(key, {stratum_of({ir::node_member(key + "_node")})})
    );
}

/// @brief returns an always-live stage named key that holds the node key_node.
ir::Member live(const std::string &key, std::vector<ir::Transition> exits = {}) {
    auto stage = always_scope(key, {stratum_of({ir::node_member(key + "_node")})});
    stage.transitions = std::move(exits);
    return ir::scope_member(std::move(stage));
}

/// @brief returns the stage monitor with the node V, its flows, and two members.
ir::Scope monitor(std::vector<ir::Transition> pressure_exits = {}) {
    return parallel_scope(
        "monitor",
        {stratum_of(
            {ir::node_member("V"),
             live("flows"),
             live("pressure", std::move(pressure_exits)),
             live("temp")}
        )}
    );
}

/// @brief returns the validation error of a sequence whose activation has path.
x::errors::Error validate_path(std::vector<std::string> path) {
    auto main = sequential_scope("main", {leaf("first"), ir::node_member("call")});
    main.activations = {activate(ir::Handle{"at", "output"}, std::move(path))};
    return validate(
        root_scope({ir::node_member("at"), ir::scope_member(std::move(main))})
    );
}
}

class ActivationPathTest : public SchedulerTest {
protected:
    /// @brief runs one cycle of s, 1 microsecond after the cycle before it.
    void tick(Scheduler &s) {
        s.next(
            {.elapsed = ++this->ticks * x::telem::MICROSECOND,
             .reason = node::RunReason::TimerTick}
        );
    }

    /// @brief returns the output of a new node, which marks it on each of the calls.
    ir::Handle fire_on(const std::string &key, std::vector<int> calls) {
        auto &m = this->mock(key, {true});
        m.suppress_auto_mark = true;
        m.on_next = [&m, calls = std::move(calls)](node::Context &ctx) {
            ctx.mark_self_changed();
            if (std::ranges::find(calls, m.next_called) != calls.end())
                ctx.mark_changed(0);
        };
        return ir::Handle{key, "output"};
    }

    /// @brief builds a sequence main with the steps first, second, and third.
    std::unique_ptr<Scheduler> sequence(
        const std::vector<std::string> &triggers,
        std::vector<ir::Activation> activations,
        std::vector<ir::Transition> transitions = {}
    ) {
        auto main = sequential_scope(
            "main",
            {leaf("first"), leaf("second"), leaf("third")},
            std::move(transitions)
        );
        main.strata = {stratum_of({ir::node_member("V")})};
        main.activations = std::move(activations);
        return this->start(
            std::move(main),
            triggers,
            {"V", "first_node", "second_node", "third_node"}
        );
    }

    /// @brief builds the stage monitor at the top level.
    std::unique_ptr<Scheduler> stage(
        const std::vector<std::string> &triggers,
        std::vector<ir::Activation> activations,
        std::vector<ir::Transition> pressure_exits = {}
    ) {
        auto top = monitor(std::move(pressure_exits));
        top.activations = std::move(activations);
        return this->start(
            std::move(top),
            triggers,
            {"V", "flows_node", "pressure_node", "temp_node"}
        );
    }

    /// @brief builds a sequence main with the steps idle and monitor.
    std::unique_ptr<Scheduler> nested(
        const std::vector<std::string> &triggers,
        std::vector<ir::Activation> activations
    ) {
        auto main = sequential_scope(
            "main",
            {leaf("idle"), ir::scope_member(monitor())}
        );
        main.activations = std::move(activations);
        return this->start(
            std::move(main),
            triggers,
            {"V", "flows_node", "idle_node", "pressure_node", "temp_node"}
        );
    }

    /// @brief builds the stage gated with the member child, before the node late.
    std::unique_ptr<Scheduler> before_its_start(std::vector<std::string> path = {}) {
        auto gated = parallel_scope("gated", {stratum_of({live("child")})});
        gated.activations = {activate(this->fire_on("late", {1}), std::move(path))};
        ir::IR ir;
        ir.nodes = {ir_node("late", {"output"}), ir_node("child_node", {"output"})};
        ir.root = root_scope(
            {ir::scope_member(std::move(gated)), ir::node_member("late")}
        );
        return this->build(std::move(ir));
    }

    /// @brief builds a program whose root runs each trigger and then the scope top.
    std::unique_ptr<Scheduler> start(
        ir::Scope top,
        const std::vector<std::string> &triggers,
        const std::vector<std::string> &inner
    ) {
        ir::IR ir;
        std::vector<ir::Member> members;
        for (const auto &key: triggers) {
            ir.nodes.push_back(ir_node(key, {"output"}));
            members.push_back(ir::node_member(key));
        }
        for (const auto &key: inner) {
            ir.nodes.push_back(ir_node(key, {"output"}));
            if (!this->mocks.contains(key)) this->mock(key);
        }
        members.push_back(ir::scope_member(std::move(top)));
        ir.root = root_scope(std::move(members));
        return this->build(std::move(ir));
    }

private:
    int ticks = 0;
};

/// @brief it should run a scope in the cycle of a start from a node after it.
TEST_F(ActivationPathTest, RunsAScopeInTheCycleOfAStartFromANodeAfterIt) {
    const auto &child = mock("child_node");
    const auto s = before_its_start();
    tick(*s);
    EXPECT_EQ(child.next_called, 1);
}

/// @brief it should run a member in the cycle of a start at it from a node after it.
TEST_F(ActivationPathTest, RunsAMemberInTheCycleOfAStartFromANodeAfterIt) {
    const auto &child = mock("child_node");
    const auto s = before_its_start({"child"});
    tick(*s);
    EXPECT_EQ(child.next_called, 1);
}

/// @brief it should start a stopped sequence at the step that the path names.
TEST_F(ActivationPathTest, StartsAStoppedSequenceAtTheStep) {
    const auto &v = mock("V");
    const auto &first = mock("first_node");
    const auto &second = mock("second_node");
    const auto s = sequence({"at"}, {activate(fire_on("at", {1}), {"second"})});
    const int resets = v.reset_called;
    tick(*s);
    EXPECT_EQ(first.next_called, 0);
    EXPECT_EQ(second.next_called, 1);
    EXPECT_EQ(v.reset_called, resets + 1);
}

/// @brief it should go to the step in a running sequence and not reset its variables.
TEST_F(ActivationPathTest, GoesToTheStepAndKeepsTheVariableNodes) {
    const auto &v = mock("V");
    auto &first = mock("first_node");
    first.on_next = [](node::Context &ctx) { ctx.mark_self_changed(); };
    const auto &second = mock("second_node");
    const auto s = sequence(
        {"start", "at"},
        {activate(fire_on("start", {1})), activate(fire_on("at", {2}), {"second"})}
    );
    tick(*s);
    const int resets = v.reset_called;
    tick(*s);
    tick(*s);
    EXPECT_EQ(first.next_called, 1);
    EXPECT_EQ(second.next_called, 1);
    EXPECT_EQ(v.reset_called, resets);
}

/// @brief it should not start the step that the path names again when it is active.
TEST_F(ActivationPathTest, DoesNotStartTheStepAgainWhenItIsTheActiveOne) {
    const auto &second = mock("second_node");
    const auto s = sequence({"at"}, {activate(fire_on("at", {1, 2}), {"second"})});
    tick(*s);
    const int resets = second.reset_called;
    tick(*s);
    EXPECT_EQ(second.next_called, 1);
    EXPECT_EQ(second.reset_called, resets);
}

/// @brief it should go ahead over a step and back to an earlier step.
TEST_F(ActivationPathTest, GoesAheadOverAStepAndBack) {
    const auto &first = mock("first_node");
    const auto &second = mock("second_node");
    const auto &third = mock("third_node");
    const auto s = sequence(
        {"start", "ahead", "back"},
        {activate(fire_on("start", {1})),
         activate(fire_on("ahead", {2, 4}), {"third"}),
         activate(fire_on("back", {3}), {"first"})}
    );
    tick(*s);
    tick(*s);
    EXPECT_EQ(third.next_called, 1);
    tick(*s);
    EXPECT_EQ(first.next_called, 2);
    tick(*s);
    EXPECT_EQ(third.next_called, 2);
    EXPECT_EQ(second.next_called, 0);
}

/// @brief it should drop a transition that was marked before the activation in a cycle.
TEST_F(ActivationPathTest, DropsATransitionThatWasMarkedBeforeIt) {
    const auto &second = mock("second_node");
    const auto &third = mock("third_node");
    ir::Transition t;
    t.on = fire_on("other", {2});
    t.kind = ir::EdgeKind::Conditional;
    t.target = step_key_target("third");
    const auto s = sequence(
        {"start", "other", "at"},
        {activate(fire_on("start", {1})), activate(fire_on("at", {2}), {"second"})},
        {t}
    );
    tick(*s);
    tick(*s);
    tick(*s);
    EXPECT_EQ(second.next_called, 1);
    EXPECT_EQ(third.next_called, 0);
}

/// @brief it should start only the member that the path names in a stopped stage.
TEST_F(ActivationPathTest, StartsOnlyTheMemberOfAStoppedStage) {
    const auto &v = mock("V");
    const auto &flows = mock("flows_node");
    const auto &pressure = mock("pressure_node");
    const auto &temp = mock("temp_node");
    const auto s = stage({"at"}, {activate(fire_on("at", {1}), {"pressure"})});
    const int resets = v.reset_called;
    tick(*s);
    EXPECT_EQ(pressure.next_called, 1);
    EXPECT_EQ(temp.next_called, 0);
    EXPECT_EQ(flows.next_called, 0);
    EXPECT_EQ(v.next_called, 1);
    EXPECT_EQ(v.reset_called, resets + 1);
}

/// @brief it should not start a member of a running stage again.
TEST_F(ActivationPathTest, DoesNotStartAMemberOfARunningStageAgain) {
    const auto &v = mock("V");
    const auto &flows = mock("flows_node");
    const auto &pressure = mock("pressure_node");
    const auto &temp = mock("temp_node");
    const auto s = stage(
        {"start", "at"},
        {activate(fire_on("start", {1})), activate(fire_on("at", {2}), {"pressure"})}
    );
    tick(*s);
    const int resets = v.reset_called;
    tick(*s);
    EXPECT_EQ(pressure.next_called, 1);
    EXPECT_EQ(temp.next_called, 1);
    EXPECT_EQ(flows.next_called, 1);
    EXPECT_EQ(v.reset_called, resets);
}

/// @brief it should restart a member that ended while its stage runs on.
TEST_F(ActivationPathTest, RestartsAMemberThatEndedInARunningStage) {
    const auto &v = mock("V");
    auto &flows = mock("flows_node");
    flows.on_next = [](node::Context &ctx) { ctx.mark_self_changed(); };
    auto &pressure = mock("pressure_node");
    pressure.on_next = [](node::Context &ctx) { ctx.mark_self_changed(); };
    const auto &temp = mock("temp_node");
    ir::Transition end;
    end.on = fire_on("end", {2});
    end.kind = ir::EdgeKind::Conditional;
    end.target = exit_target();
    const auto s = stage(
        {"start", "end", "at"},
        {activate(fire_on("start", {1})), activate(fire_on("at", {4}), {"pressure"})},
        {end}
    );
    tick(*s);
    const int resets = v.reset_called;
    tick(*s);
    tick(*s);
    EXPECT_EQ(pressure.next_called, 2);
    EXPECT_EQ(flows.next_called, 3);
    tick(*s);
    EXPECT_EQ(pressure.next_called, 3);
    EXPECT_EQ(temp.next_called, 1);
    EXPECT_EQ(v.reset_called, resets);
}

/// @brief it should start a second member of a stage next to the first member.
TEST_F(ActivationPathTest, StartsASecondMemberNextToTheFirst) {
    const auto &flows = mock("flows_node");
    const auto &pressure = mock("pressure_node");
    const auto &temp = mock("temp_node");
    const auto s = stage(
        {"at", "other"},
        {activate(fire_on("at", {1}), {"pressure"}),
         activate(fire_on("other", {2}), {"temp"})}
    );
    tick(*s);
    tick(*s);
    EXPECT_EQ(pressure.next_called, 1);
    EXPECT_EQ(temp.next_called, 1);
    EXPECT_EQ(flows.next_called, 0);
}

/// @brief it should start each member of a stage on a later start with no path.
TEST_F(ActivationPathTest, StartsEveryMemberOnALaterStart) {
    const auto &flows = mock("flows_node");
    const auto &pressure = mock("pressure_node");
    const auto &temp = mock("temp_node");
    const auto s = stage(
        {"at", "start"},
        {activate(fire_on("at", {1}), {"pressure"}), activate(fire_on("start", {2}))}
    );
    tick(*s);
    tick(*s);
    EXPECT_EQ(pressure.next_called, 2);
    EXPECT_EQ(temp.next_called, 1);
    EXPECT_EQ(flows.next_called, 1);
}

/// @brief it should not restart a stage that runs in full after a reset ended a start
/// of one member.
TEST_F(ActivationPathTest, KeepsAFullStageAfterAResetOfAPartialOne) {
    const auto &pressure = mock("pressure_node");
    const auto &temp = mock("temp_node");
    const auto s = stage(
        {"at", "start"},
        {activate(fire_on("at", {1}), {"pressure"}),
         activate(fire_on("start", {2, 3, 4}))}
    );
    tick(*s);
    (*s).reset();
    for (int trigger = 1; trigger <= 3; trigger++) {
        SCOPED_TRACE("trigger " + std::to_string(trigger) + " after the reset");
        tick(*s);
        EXPECT_EQ(pressure.next_called, 2);
        EXPECT_EQ(temp.next_called, 1);
    }
}

/// @brief it should start the step that the path names again after a reset.
TEST_F(ActivationPathTest, StartsTheStepAgainAfterAReset) {
    const auto &second = mock("second_node");
    const auto s = sequence({"at"}, {activate(fire_on("at", {1, 2}), {"second"})});
    tick(*s);
    (*s).reset();
    tick(*s);
    EXPECT_EQ(second.next_called, 2);
}

/// @brief it should start only the member at the end of a path of two keys.
TEST_F(ActivationPathTest, StartsOnlyTheMemberAtTheEndOfAPathOfTwoKeys) {
    const auto &idle = mock("idle_node");
    const auto &pressure = mock("pressure_node");
    const auto &temp = mock("temp_node");
    const auto s = nested(
        {"at"},
        {activate(fire_on("at", {1}), {"monitor", "pressure"})}
    );
    tick(*s);
    EXPECT_EQ(idle.next_called, 0);
    EXPECT_EQ(pressure.next_called, 1);
    EXPECT_EQ(temp.next_called, 0);
}

/// @brief it should not restart an active step that the path goes through.
TEST_F(ActivationPathTest, KeepsAnActiveStepThatThePathGoesThrough) {
    const auto &idle = mock("idle_node");
    const auto &pressure = mock("pressure_node");
    const auto &temp = mock("temp_node");
    const auto s = nested(
        {"start", "at"},
        {activate(fire_on("start", {1}), {"monitor"}),
         activate(fire_on("at", {2}), {"monitor", "pressure"})}
    );
    tick(*s);
    tick(*s);
    EXPECT_EQ(idle.next_called, 0);
    EXPECT_EQ(pressure.next_called, 1);
    EXPECT_EQ(temp.next_called, 1);
}

/// @brief it should start a stopped sequence at its start when its activation fires.
TEST_F(ActivationPathTest, StartsASequenceAtItsStartWhenItsActivationFires) {
    const auto &first = mock("first_node");
    const auto &second = mock("second_node");
    auto main = sequential_scope("main", {leaf("first"), leaf("second")});
    main.start = {"second"};
    main.activations = {activate(fire_on("at", {1, 2}))};
    const auto s = start(std::move(main), {"at"}, {"first_node", "second_node"});
    tick(*s);
    EXPECT_EQ(first.next_called, 0);
    EXPECT_EQ(second.next_called, 1);
    tick(*s);
    EXPECT_EQ(first.next_called, 0);
    EXPECT_EQ(second.next_called, 1);
}

/// @brief it should start an always-live sequence at its start when its holder starts.
TEST_F(ActivationPathTest, StartsAnAlwaysLiveSequenceAtItsStartWithItsHolder) {
    const auto &first = mock("first_node");
    const auto &second = mock("second_node");
    auto inner = sequential_scope("main", {leaf("first"), leaf("second")});
    inner.start = {"second"};
    inner.liveness = ir::Liveness::Always;
    auto holder = parallel_scope(
        "holder",
        {stratum_of({ir::scope_member(std::move(inner))})}
    );
    holder.activations = {activate(fire_on("at", {1}))};
    const auto s = start(std::move(holder), {"at"}, {"first_node", "second_node"});
    tick(*s);
    EXPECT_EQ(first.next_called, 0);
    EXPECT_EQ(second.next_called, 1);
}

/// @brief it should start a step that is a sequence at the start of that step.
TEST_F(ActivationPathTest, StartsAStepOfASequenceAtItsOwnStart) {
    const auto &first = mock("first_node");
    const auto &second = mock("second_node");
    auto inner = sequential_scope("main", {leaf("first"), leaf("second")});
    inner.start = {"second"};
    auto holder = sequential_scope("holder", {ir::scope_member(std::move(inner))});
    holder.activations = {activate(fire_on("at", {1}))};
    const auto s = start(std::move(holder), {"at"}, {"first_node", "second_node"});
    tick(*s);
    EXPECT_EQ(first.next_called, 0);
    EXPECT_EQ(second.next_called, 1);
}

/// @brief it should start only the member that the start of a stage names.
TEST_F(ActivationPathTest, StartsOnlyTheMemberOfAStageAtItsStart) {
    const auto &v = mock("V");
    const auto &flows = mock("flows_node");
    const auto &pressure = mock("pressure_node");
    const auto &temp = mock("temp_node");
    auto top = monitor();
    top.start = {"pressure"};
    top.activations = {activate(fire_on("at", {1}))};
    const auto s = start(
        std::move(top),
        {"at"},
        {"V", "flows_node", "pressure_node", "temp_node"}
    );
    const int resets = v.reset_called;
    tick(*s);
    EXPECT_EQ(pressure.next_called, 1);
    EXPECT_EQ(flows.next_called, 0);
    EXPECT_EQ(temp.next_called, 0);
    EXPECT_EQ(v.reset_called, resets + 1);
}

/// @brief it should start only the member at the end of a start of two keys.
TEST_F(ActivationPathTest, StartsAtTheEndOfAStartOfTwoKeys) {
    const auto &idle = mock("idle_node");
    const auto &pressure = mock("pressure_node");
    const auto &temp = mock("temp_node");
    auto main = sequential_scope("main", {leaf("idle"), ir::scope_member(monitor())});
    main.start = {"monitor", "pressure"};
    main.activations = {activate(fire_on("at", {1}))};
    const auto s = start(
        std::move(main),
        {"at"},
        {"V", "flows_node", "idle_node", "pressure_node", "temp_node"}
    );
    tick(*s);
    EXPECT_EQ(idle.next_called, 0);
    EXPECT_EQ(pressure.next_called, 1);
    EXPECT_EQ(temp.next_called, 0);
}

/// @brief it should reject a start that names a missing member.
TEST(ValidateTest, RejectsAStartAtAMissingMember) {
    auto main = sequential_scope("main", {leaf("first")});
    main.start = {"second"};
    const auto err = validate(root_scope({ir::scope_member(std::move(main))}));
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "scope main has a start that names no scope: second");
}

/// @brief it should reject a start that names a missing member of a member.
TEST(ValidateTest, RejectsAStartAtAMissingMemberOfAMember) {
    auto main = sequential_scope("main", {leaf("first")});
    main.start = {"first", "inner"};
    const auto err = validate(root_scope({ir::scope_member(std::move(main))}));
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "scope main has a start that names no scope: first.inner");
}

/// @brief it should accept an activation with a path to a scope.
TEST(ValidateTest, AcceptsAnActivationPathToAScope) {
    ASSERT_NIL(validate_path({"first"}));
}

/// @brief it should reject an activation with a path to a missing member.
TEST(ValidateTest, RejectsAnActivationPathToAMissingMember) {
    const auto err = validate_path({"second"});
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "scope main has an activation with a path to no scope: second"
    );
}

/// @brief it should reject an activation with a path to a node.
TEST(ValidateTest, RejectsAnActivationPathToANode) {
    const auto err = validate_path({"call"});
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "scope main has an activation with a path to no scope: call");
}

/// @brief it should reject an activation with a path to a missing member of a member.
TEST(ValidateTest, RejectsAnActivationPathToAMissingMemberOfAMember) {
    const auto err = validate_path({"first", "inner"});
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "scope main has an activation with a path to no scope: first.inner"
    );
}
}
