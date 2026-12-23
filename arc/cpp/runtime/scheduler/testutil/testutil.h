// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <functional>
#include <initializer_list>
#include <memory>
#include <optional>
#include <string>
#include <unordered_map>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/scheduler/scheduler.h"

namespace arc::runtime::scheduler::testutil {
/// @brief configurable mock node used across scheduler tests. Deals
/// exclusively in ordinals — output names live in ir::Node::outputs and
/// are declared at the IR construction layer (program_of + ir_node).
/// Tests construct mocks via the SchedulerTest::mock helper, which takes
/// a per-ordinal truthy slice that drives both is_output_truthy and the
/// auto-mark loop in next.
struct MockNode final : public node::Node {
    int next_called = 0;
    int reset_called = 0;
    std::vector<x::telem::TimeSpan> elapsed_values;
    /// @brief the cycle stamp each reset ran with, in call order.
    std::vector<x::telem::Timestamp> reset_now;

    /// @brief output_truthy[i] reports whether output ordinal i is
    /// truthy. Drives is_output_truthy and (unless suppress_auto_mark
    /// is set) the auto-mark loop in next. Length need not match the
    /// IR's declared output count — out-of-range ordinals are treated
    /// as non-truthy.
    std::vector<bool> output_truthy;
    /// @brief disables the default behavior of calling mark_changed for
    /// every currently-truthy output, and mark_done, on each next. Tests
    /// that want to model a node whose output stays truthy across cycles
    /// but only announces a change via mark_changed on specific cycles
    /// should set this and drive mark_changed manually from on_next.
    bool suppress_auto_mark = false;
    /// @brief makes has_truthy_sample report true for every output, as for a series
    /// with a truthy sample before its newest one.
    bool peak = false;
    std::function<void(node::Context &)> on_next;

    /// @brief marks the given ordinal as truthy, growing output_truthy
    /// as needed.
    void set_truthy(const size_t ordinal) {
        if (ordinal >= output_truthy.size()) output_truthy.resize(ordinal + 1, false);
        output_truthy[ordinal] = true;
    }

    x::errors::Error next(node::Context &ctx) override {
        next_called++;
        elapsed_values.push_back(ctx.cycle.elapsed);
        if (!suppress_auto_mark) {
            for (size_t i = 0; i < output_truthy.size(); ++i)
                if (output_truthy[i]) ctx.mark_changed(i);
            ctx.mark_done();
        }
        if (on_next) on_next(ctx);
        return x::errors::NIL;
    }

    void reset(node::Context &ctx) override {
        reset_called++;
        reset_now.push_back(ctx.cycle.now);
    }

    [[nodiscard]] bool is_output_truthy(const size_t output_idx) const override {
        if (output_idx >= output_truthy.size()) return false;
        return output_truthy[output_idx];
    }

    [[nodiscard]] bool has_truthy_sample(const size_t output_idx) const override {
        return this->peak || this->is_output_truthy(output_idx);
    }
};

/// @brief returns an on_next callback that calls mark_changed for the
/// given ordinal each time next runs. Replaces the symbolic
/// mark_on_next("name") form — the ordinal comes from the test's IR
/// declaration.
inline std::function<void(node::Context &)> mark_on_next(const size_t ordinal) {
    return [ordinal](node::Context &ctx) { ctx.mark_changed(ordinal); };
}

/// @brief makes trigger run on every cycle and mark its output ordinal 0 only on the
/// given cycles, counted from 1.
inline void fire_on_cycles(MockNode &trigger, std::vector<int> cycles) {
    trigger.suppress_auto_mark = true;
    trigger.on_next = [&trigger, cycles = std::move(cycles)](node::Context &ctx) {
        ctx.mark_self_changed();
        if (std::ranges::find(cycles, trigger.next_called) != cycles.end())
            ctx.mark_changed(0);
    };
}

/// @brief returns a timer tick cycle that has run for elapsed.
inline node::Cycle tick(const x::telem::TimeSpan elapsed) {
    return {.elapsed = elapsed, .reason = node::RunReason::TimerTick};
}

/// @brief collects scheduler-reported errors, and the keys of the nodes that raised
/// them, for assertion.
struct MockErrorHandler {
    std::vector<x::errors::Error> errors;
    std::vector<std::string> node_keys;
    ErrorHandler handler = [this](const ir::Node &node, const x::errors::Error &e) {
        node_keys.push_back(node.key);
        errors.push_back(e);
    };
};

inline ir::Members stratum_of(std::vector<ir::Member> members) {
    ir::Members s;
    s.reserve(members.size());
    for (auto &m: members)
        s.push_back(std::move(m));
    return s;
}

inline ir::Scope parallel_scope(std::string key, std::vector<ir::Members> strata) {
    ir::Scope s;
    s.key = std::move(key);
    s.mode = ir::ScopeMode::Parallel;
    s.liveness = ir::Liveness::Gated;
    s.strata = std::move(strata);
    return s;
}

/// @brief builds a gated parallel scope with the given key that runs only node_key.
inline ir::Scope node_scope(std::string key, const std::string &node_key) {
    return parallel_scope(std::move(key), {stratum_of({ir::node_member(node_key)})});
}

inline ir::Scope always_scope(std::string key, std::vector<ir::Members> strata) {
    ir::Scope s;
    s.key = std::move(key);
    s.mode = ir::ScopeMode::Parallel;
    s.liveness = ir::Liveness::Always;
    s.strata = std::move(strata);
    return s;
}

inline ir::Scope sequential_scope(
    std::string key,
    std::vector<ir::Member> steps,
    std::vector<ir::Transition> transitions = {}
) {
    ir::Scope s;
    s.key = std::move(key);
    s.mode = ir::ScopeMode::Sequential;
    s.liveness = ir::Liveness::Gated;
    s.steps = stratum_of(std::move(steps));
    s.transitions = std::move(transitions);
    return s;
}

inline ir::Scope root_scope(std::vector<ir::Member> members) {
    ir::Scope s;
    s.mode = ir::ScopeMode::Parallel;
    s.liveness = ir::Liveness::Always;
    if (!members.empty()) s.strata.push_back(stratum_of(std::move(members)));
    return s;
}

inline ir::Scope root_with_strata(std::vector<ir::Members> strata) {
    ir::Scope s;
    s.mode = ir::ScopeMode::Parallel;
    s.liveness = ir::Liveness::Always;
    s.strata = std::move(strata);
    return s;
}

inline ir::Edge continuous_edge(
    const std::string &src,
    const std::string &src_param,
    const std::string &tgt,
    const std::string &tgt_param
) {
    return ir::Edge{
        ir::Handle{src, src_param},
        ir::Handle{tgt, tgt_param},
        ir::EdgeKind::Continuous
    };
}

inline ir::Edge conditional_edge(
    const std::string &src,
    const std::string &src_param,
    const std::string &tgt,
    const std::string &tgt_param
) {
    return ir::Edge{
        ir::Handle{src, src_param},
        ir::Handle{tgt, tgt_param},
        ir::EdgeKind::Conditional
    };
}

inline ir::Target step_key_target(const std::string &key) {
    return ir::StepTarget{.key = key};
}

inline ir::Target exit_target() {
    return ir::ExitTarget{};
}

/// @brief builds an ir::Node with the given key and ordered output
/// names. The IR owns output names; ordinals used by the runtime mock
/// are this list's positions. Pass no names for a node with no outputs.
inline ir::Node
ir_node(const std::string &key, std::initializer_list<std::string> outputs = {}) {
    ir::Node n;
    n.key = key;
    for (const auto &name: outputs)
        n.outputs.push_back(arc::types::Param{.name = name});
    return n;
}

inline ir::Node reader_node(const std::string &key) {
    auto n = ir_node(key);
    n.channels.read[1] = "ch";
    return n;
}

inline ir::Transition done_transition(const std::string &node_key, ir::Target target) {
    ir::Transition t;
    t.on = ir::Handle{node_key, ir::done_param};
    t.kind = ir::EdgeKind::Continuous;
    t.target = std::move(target);
    return t;
}

/// @brief builds a transition to target on the output of node_key.
inline ir::Transition
output_transition(const std::string &node_key, ir::Target target) {
    ir::Transition t;
    t.on = ir::Handle{node_key, "output"};
    t.target = std::move(target);
    return t;
}

/// @brief builds an IR program from the given nodes, edges, and root
/// scope. Output names are declared per node via ir_node — the
/// scheduler reads them exclusively from ir::Node::outputs.
inline ir::IR program_of(
    std::initializer_list<ir::Node> nodes,
    std::initializer_list<ir::Edge> edges,
    ir::Scope root
) {
    ir::IR ir;
    for (const auto &n: nodes)
        ir.nodes.push_back(n);
    for (const auto &e: edges)
        ir.edges.push_back(e);
    ir.root = std::move(root);
    return ir;
}

/// @brief builds a program of node A, with one output, in the first stratum and node B
/// in the second, which edge joins.
inline ir::IR two_strata_program(const ir::Edge &edge) {
    return program_of(
        {ir_node("A", {"output"}), ir_node("B")},
        {edge},
        root_with_strata(
            {stratum_of({ir::node_member("A")}), stratum_of({ir::node_member("B")})}
        )
    );
}

/// @brief builds an IR program with node A in stratum 0 and node B in stratum 1, a
/// continuous edge from A to B, and back_edge from B to A.
inline ir::IR cycle_program(const ir::Edge &back_edge) {
    return program_of(
        {ir_node("A", {"output"}), ir_node("B", {"output"})},
        {continuous_edge("A", "output", "B", "in"), back_edge},
        root_with_strata(
            {stratum_of({ir::node_member("A")}), stratum_of({ir::node_member("B")})}
        )
    );
}

/// @brief builds an IR program whose root runs the node trigger and the scope main, and
/// in which the output of trigger activates main. nodes holds each node but trigger.
inline ir::IR triggered_program(std::initializer_list<ir::Node> nodes, ir::Scope main) {
    main.activations = {
        {.on = ir::Handle{"trigger", "output"}, .kind = ir::EdgeKind::Conditional}
    };
    ir::IR ir;
    ir.nodes.push_back(ir_node("trigger", {"output"}));
    for (const auto &n: nodes)
        ir.nodes.push_back(n);
    ir.root = root_scope(
        {ir::node_member("trigger"), ir::scope_member(std::move(main))}
    );
    return ir;
}

/// @brief builds a sequence of one step that runs only_node, a node without outputs,
/// and exits once only_node is done.
inline ir::IR terminal_step_program() {
    return triggered_program(
        {reader_node("only_node")},
        sequential_scope(
            "main",
            {ir::scope_member(node_scope("only", "only_node"))},
            {done_transition("only_node", exit_target())}
        )
    );
}

/// @brief builds a sequence that steps from first_node to second_node once first_node
/// is done.
inline ir::IR two_step_program() {
    return triggered_program(
        {ir_node("first_node"), ir_node("second_node")},
        sequential_scope(
            "main",
            {ir::scope_member(node_scope("first", "first_node")),
             ir::scope_member(node_scope("second", "second_node"))},
            {done_transition("first_node", step_key_target("second"))}
        )
    );
}

/// @brief builds a top-level stage of stage_node that trigger's output activates with
/// the given kind.
inline ir::IR gated_stage(const ir::EdgeKind kind = ir::EdgeKind::Conditional) {
    auto gated = node_scope("stage", "stage_node");
    gated.activations = {{.on = ir::Handle{"trigger", "output"}, .kind = kind}};
    return program_of(
        {ir_node("trigger", {"output"}), ir_node("stage_node")},
        {},
        root_scope({ir::node_member("trigger"), ir::scope_member(std::move(gated))})
    );
}

class SchedulerTest : public ::testing::Test {
public:
    std::unordered_map<std::string, std::unique_ptr<node::Node>> nodes;
    std::unordered_map<std::string, MockNode *> mocks;

    /// @brief registers a MockNode under key with per-ordinal initial
    /// truthy values. Pass nothing for a silent mock; pass true/false
    /// per declared output ordinal otherwise. The corresponding ir::Node
    /// and its output names are declared separately at the IR layer
    /// (program_of + ir_node) — the mock is name-agnostic.
    MockNode &mock(const std::string &key, std::initializer_list<bool> truthy = {}) {
        auto node = std::make_unique<MockNode>();
        auto *ptr = node.get();
        if (truthy.size() > 0) ptr->output_truthy.assign(truthy.begin(), truthy.end());
        this->nodes[key] = std::move(node);
        this->mocks[key] = ptr;
        return *ptr;
    }

    std::unique_ptr<Scheduler> build(ir::IR ir) {
        return std::make_unique<Scheduler>(std::move(ir), this->nodes);
    }

    std::unique_ptr<Scheduler> build_with_handler(ir::IR ir, ErrorHandler handler) {
        return std::make_unique<Scheduler>(
            std::move(ir),
            this->nodes,
            std::move(handler)
        );
    }

    /// @brief runs one cycle in which node A sets deadline a, then node B sets deadline
    /// b. Returns the scheduler's next deadline.
    node::Deadline deadline_of(const node::Deadline a, const node::Deadline b) {
        this->mock("A").on_next = [a](const node::Context &ctx) {
            ctx.set_deadline(a.at, a.span);
        };
        this->mock("B").on_next = [b](const node::Context &ctx) {
            ctx.set_deadline(b.at, b.span);
        };
        const auto s = this->build(program_of(
            {ir_node("A"), ir_node("B")},
            {},
            root_scope({ir::node_member("A"), ir::node_member("B")})
        ));
        s->next(tick(x::telem::MILLISECOND));
        return s->next_deadline();
    }
};
}
