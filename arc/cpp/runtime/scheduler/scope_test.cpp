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
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/scheduler/scheduler.h"
#include "arc/cpp/runtime/scheduler/testutil/testutil.h"

namespace arc::runtime::scheduler {
using namespace testutil;

/// @brief holds the nodes of main, a triggered sequence of the stages first and second.
/// The node of each stage runs every cycle, and its truthy output leaves the stage.
class ScopeTest : public SchedulerTest {
protected:
    std::vector<std::vector<Path>> reports;
    MockNode *first = nullptr;
    MockNode *second = nullptr;
    std::unique_ptr<Scheduler> sched;

    void SetUp() override {
        this->mock("trigger", {true});
        this->first = &this->mock("first_node");
        this->second = &this->mock("second_node");
        for (auto *m: {this->first, this->second})
            m->on_next = [](node::Context &ctx) { ctx.mark_self_changed(); };
    }

    /// @brief returns main, where second leaves through an exit and each label is the
    /// key of its scope.
    static ir::Scope main_scope() {
        ir::Transition to_second;
        to_second.on = ir::Handle{"first_node", "output"};
        to_second.target = step_key_target("second");
        ir::Transition to_exit;
        to_exit.on = ir::Handle{"second_node", "output"};
        to_exit.target = exit_target();
        auto first_scope = node_scope("first", "first_node");
        first_scope.label = "first";
        auto second_scope = node_scope("second", "second_node");
        second_scope.label = "second";
        auto main = sequential_scope(
            "main",
            {ir::scope_member(std::move(first_scope)),
             ir::scope_member(std::move(second_scope))},
            {to_second, to_exit}
        );
        main.label = "main";
        main.activations = {
            {.on = ir::Handle{"trigger", "output"}, .kind = ir::EdgeKind::Conditional}
        };
        return main;
    }

    /// @brief builds the scheduler of a program whose only top-level scope is top.
    void start(ir::Scope top) {
        this->sched = std::make_unique<Scheduler>(
            program_of(
                {ir_node("trigger", {"output"}),
                 ir_node("first_node", {"output"}),
                 ir_node("second_node", {"output"})},
                {},
                root_scope(
                    {ir::node_member("trigger"), ir::scope_member(std::move(top))}
                )
            ),
            this->nodes,
            noop_handler,
            [this](const std::vector<Path> &paths) { this->reports.push_back(paths); }
        );
    }

    void tick() { this->sched->next(testutil::tick(x::telem::MILLISECOND)); }
};

/// @brief it should report each start, stage change, and end of a sequence.
TEST_F(ScopeTest, ReportsEachStartStageChangeAndEnd) {
    this->start(main_scope());
    this->tick();
    this->first->set_truthy(0);
    this->tick();
    this->second->set_truthy(0);
    this->tick();
    EXPECT_EQ(
        this->reports,
        (std::vector<std::vector<Path>>{
            {{"main", "first"}},
            {{"main", "second"}},
            {},
        })
    );
    EXPECT_TRUE(this->sched->active_paths().empty());
}

/// @brief it should not report a cycle that changes no path.
TEST_F(ScopeTest, DoesNotReportACycleThatChangesNoPath) {
    this->start(main_scope());
    for (int i = 0; i < 5; i++)
        this->tick();
    EXPECT_EQ(this->reports.size(), 1);
    EXPECT_EQ(this->sched->active_paths(), (std::vector<Path>{{"main", "first"}}));
}

/// @brief it should report the paths again on the first cycle after a reset.
TEST_F(ScopeTest, ReportsAgainAfterAReset) {
    this->start(main_scope());
    this->tick();
    (*this->sched).reset();
    this->tick();
    EXPECT_EQ(this->reports.size(), 2);
    EXPECT_EQ(this->reports.back(), (std::vector<Path>{{"main", "first"}}));
}

/// @brief it should report the label of a scope in place of its key.
TEST_F(ScopeTest, ReportsTheLabelInPlaceOfTheKey) {
    auto main = main_scope();
    main.label = "main[9]";
    this->start(std::move(main));
    this->tick();
    EXPECT_EQ(this->reports.back(), (std::vector<Path>{{"main[9]", "first"}}));
}

/// @brief it should leave a scope with no label out of the path.
TEST_F(ScopeTest, LeavesAScopeWithNoLabelOutOfThePath) {
    auto main = main_scope();
    main.label.clear();
    this->start(std::move(main));
    this->tick();
    EXPECT_EQ(this->reports.back(), (std::vector<Path>{{"first"}}));
}

/// @brief holds holder, a triggered stage with the node gate and gated scopes. The
/// truthy output of gate starts each of those scopes.
class StageScopeTest : public SchedulerTest {
protected:
    std::vector<std::vector<Path>> reports;
    MockNode *gate = nullptr;
    std::unique_ptr<Scheduler> sched;

    /// @brief returns a gated scope with no member, where the label is the key.
    static ir::Scope labeled(const std::string &key) {
        auto scope = parallel_scope(key, {});
        scope.label = key;
        return scope;
    }

    /// @brief builds the scheduler of a program whose only top-level scope is holder,
    /// which holds members.
    void start(std::vector<ir::Scope> members) {
        this->mock("trigger", {true});
        this->gate = &this->mock("gate");
        this->gate->on_next = [](node::Context &ctx) { ctx.mark_self_changed(); };
        std::vector<ir::Member> scopes;
        for (auto &member: members) {
            member.activations = {
                {.on = ir::Handle{"gate", "output"}, .kind = ir::EdgeKind::Conditional}
            };
            scopes.push_back(ir::scope_member(std::move(member)));
        }
        auto holder = parallel_scope(
            "holder",
            {stratum_of({ir::node_member("gate")}), stratum_of(std::move(scopes))}
        );
        holder.label = "holder";
        holder.activations = {
            {.on = ir::Handle{"trigger", "output"}, .kind = ir::EdgeKind::Conditional}
        };
        this->sched = std::make_unique<Scheduler>(
            program_of(
                {ir_node("trigger", {"output"}), ir_node("gate", {"output"})},
                {},
                root_scope(
                    {ir::node_member("trigger"), ir::scope_member(std::move(holder))}
                )
            ),
            this->nodes,
            noop_handler,
            [this](const std::vector<Path> &paths) { this->reports.push_back(paths); }
        );
    }

    void tick() { this->sched->next(testutil::tick(x::telem::MILLISECOND)); }
};

/// @brief it should report a path for each active scope in a stage.
TEST_F(StageScopeTest, ReportsAPathForEachActiveScopeInAStage) {
    this->start({labeled("first"), labeled("second")});
    this->tick();
    this->gate->set_truthy(0);
    this->tick();
    EXPECT_EQ(
        this->reports,
        (std::vector<std::vector<Path>>{
            {{"holder"}},
            {{"holder", "first"}, {"holder", "second"}},
        })
    );
}

/// @brief it should leave a scope with no label in a stage out of the paths.
TEST_F(StageScopeTest, LeavesAScopeWithNoLabelInAStageOutOfThePaths) {
    this->start({parallel_scope("first", {})});
    this->tick();
    this->gate->set_truthy(0);
    this->tick();
    EXPECT_EQ(this->reports, (std::vector<std::vector<Path>>{{{"holder"}}}));
}

/// @brief it should not report a program with no top-level scope.
TEST_F(SchedulerTest, DoesNotReportAProgramWithNoTopLevelScope) {
    mock("A");
    bool called = false;
    const auto s = std::make_unique<Scheduler>(
        program_of({ir_node("A")}, {}, root_scope({ir::node_member("A")})),
        this->nodes,
        noop_handler,
        [&called](const std::vector<Path> &) { called = true; }
    );
    s->next(tick(x::telem::MILLISECOND));
    EXPECT_FALSE(called);
}
}
