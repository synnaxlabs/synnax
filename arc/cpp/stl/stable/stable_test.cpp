// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <cstring>
#include <memory>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/mem/indirect.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/node/factory.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/stable/stable.h"

namespace arc::stl::stable {
namespace {
runtime::node::Context make_context() {
    return runtime::node::Context{
        .cycle =
            {.elapsed = x::telem::TimeSpan(0),
             .reason = runtime::node::RunReason::TimerTick},
        .mark_changed = [](size_t) {},
        .report_error = [](const x::errors::Error &) {},
    };
}

/// @brief Builds an IR with an upstream source node connected to a stable_for node.
struct TestSetup {
    ir::IR ir;
    std::shared_ptr<runtime::state::State> state;

    explicit TestSetup(
        const int64_t duration_ns,
        const types::Kind kind = types::Kind::U8
    ):
        ir(build_ir(duration_ns, kind)),
        state(ASSERT_NIL_P(
            runtime::state::State::open(
                runtime::state::Config{.ir = ir, .channels = {}},
                runtime::errors::noop_handler
            )
        )) {}

    runtime::state::Node make_stable_node() {
        return ASSERT_NIL_P(this->state->node("stable"));
    }

    runtime::state::Node make_source_node() {
        return ASSERT_NIL_P(this->state->node("source"));
    }

private:
    static ir::IR build_ir(const int64_t duration_ns, const types::Kind kind) {
        types::Param source_output;
        source_output.name = ir::default_output_param;
        source_output.type = types::Type{.kind = kind};

        ir::Node source_node;
        source_node.key = "source";
        source_node.type = "producer";
        source_node.outputs.push_back(source_output);

        types::Param stable_input;
        stable_input.name = ir::default_input_param;
        stable_input.type = types::Type{.kind = kind};

        types::Param stable_output;
        stable_output.name = ir::default_output_param;
        stable_output.type = types::Type{.kind = kind};

        types::Param duration_param;
        duration_param.name = "duration";
        duration_param.type = types::Type{.kind = types::Kind::I64};
        duration_param.value = duration_ns;

        ir::Node stable_node;
        stable_node.key = "stable";
        stable_node.type = "stable_for";
        stable_node.inputs.push_back(stable_input);
        stable_node.outputs.push_back(stable_output);
        stable_node.inputs.push_back(duration_param);

        ir::Edge edge;
        edge.source = ir::Handle("source", ir::default_output_param);
        edge.target = ir::Handle("stable", ir::default_input_param);

        ir::Function fn;
        fn.key = "test";

        ir::IR ir;
        ir.nodes.push_back(source_node);
        ir.nodes.push_back(stable_node);
        ir.edges.push_back(edge);
        ir.functions.push_back(fn);
        return ir;
    }
};

/// @brief Helper to write u8 data to the upstream source output.
void write_source(
    runtime::state::Node &source,
    const std::vector<uint8_t> &data,
    const std::vector<int64_t> &timestamps
) {
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(data);
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(timestamps);
    source.mark_fresh(0);
}
}

TEST(StableForInputsTest, CreatesInputsFromValidParams) {
    types::Param duration_param;
    duration_param.name = "duration";
    duration_param.type = types::Type{.kind = types::Kind::I64};
    duration_param.value = x::telem::SECOND.nanoseconds();
    types::Params params;
    params.push_back(duration_param);
    const auto inputs = ASSERT_NIL_P(StableForInputs::create(params));
    EXPECT_EQ(inputs.duration, x::telem::SECOND);
}

TEST(StableForInputsTest, ReturnsErrorForNullDuration) {
    types::Param duration_param;
    duration_param.name = "duration";
    duration_param.type = types::Type{.kind = types::Kind::I64};
    duration_param.value = nullptr;
    types::Params params;
    params.push_back(duration_param);
    ASSERT_OCCURRED_AS_P(StableForInputs::create(params), x::errors::VALIDATION);
}

TEST(StableForModuleTest, ReturnsNotFoundForWrongType) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    auto ir_node = setup.ir.nodes[1];
    ir_node.type = "not_stable_for";

    Module module;
    ASSERT_OCCURRED_AS_P(
        module.create(
            runtime::node::Config(setup.ir, ir_node, setup.make_stable_node())
        ),
        x::errors::NOT_FOUND
    );
}

TEST(StableForModuleTest, CreatesStableForNode) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    Module module;
    auto node = ASSERT_NIL_P(module.create(
        runtime::node::Config(setup.ir, setup.ir.nodes[1], setup.make_stable_node())
    ));
    ASSERT_NE(node, nullptr);
}

/// @brief it should create the deprecated bare stable_for through a MultiFactory.
TEST(StableForModuleTest, CreatesNodeWithBareTypeViaMultiFactory) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    auto module = std::make_shared<Module>();
    runtime::node::MultiFactory multi({module});
    auto node = ASSERT_NIL_P(multi.create(
        runtime::node::Config(setup.ir, setup.ir.nodes[1], setup.make_stable_node())
    ));
    ASSERT_NE(node, nullptr);
}

/// @brief Does not emit before the duration elapses.
TEST(StableForTest, DoesNotEmitBeforeDuration) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    const auto start_ns = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source(source, {5}, {start_ns});

    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_FALSE(changed);

    // Advance to 500ms — still not enough.
    ctx.cycle.now = x::telem::TimeStamp(500 * x::telem::MILLISECOND.nanoseconds());
    ASSERT_NIL(node.next(ctx));
    EXPECT_FALSE(changed);
}

/// @brief Emits when the value has been stable for the configured duration.
TEST(StableForTest, EmitsWhenStableForDuration) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    const auto start_ns = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source(source, {5}, {start_ns});

    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));

    // A sample of the same value stamped start + 1s shows the hold.
    const auto emit_ns = start_ns + x::telem::SECOND.nanoseconds();
    write_source(source, {5}, {emit_ns});
    ctx.cycle.now = x::telem::TimeStamp(emit_ns);
    std::vector<size_t> marked;
    ctx.mark_changed = [&](size_t i) { marked.push_back(i); };
    ASSERT_NIL(node.next(ctx));
    ASSERT_EQ(marked.size(), 1);
    EXPECT_EQ(marked[0], 0);

    auto checker = setup.make_stable_node();
    EXPECT_EQ(checker.output(0)->size(), 1);
    EXPECT_EQ(checker.output(0)->at<uint8_t>(0), 5);

    // Output timestamp is the stamp of the sample that showed the hold.
    const auto &output_time = checker.output_time(0);
    EXPECT_EQ(output_time->size(), 1);
    EXPECT_EQ(output_time->at<int64_t>(0), emit_ns);
}

/// @brief A value change resets the stability timer using the new sample's timestamp.
TEST(StableForTest, ResetsTimerOnValueChange) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    const auto start_ns = x::telem::MILLISECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source(source1, {5}, {start_ns});
    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));

    // Change to value 10 with timestamp 500ms — resets timer.
    auto source2 = setup.make_source_node();
    const auto ts_500ms = 500 * x::telem::MILLISECOND.nanoseconds();
    write_source(source2, {10}, {ts_500ms});
    ctx.cycle.now = x::telem::TimeStamp(ts_500ms);
    ASSERT_NIL(node.next(ctx));

    // At 1s, only 500ms since the change at 500ms — should NOT emit.
    bool changed = false;
    write_source(source2, {10}, {x::telem::SECOND.nanoseconds()});
    ctx.cycle.now = x::telem::TimeStamp(x::telem::SECOND.nanoseconds());
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_FALSE(changed);

    // At 1.5s, 1s since the change — should emit.
    const auto ts_1500ms = x::telem::SECOND.nanoseconds() +
                           500 * x::telem::MILLISECOND.nanoseconds();
    write_source(source2, {10}, {ts_1500ms});
    ctx.cycle.now = x::telem::TimeStamp(ts_1500ms);
    ASSERT_NIL(node.next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_stable_node();
    EXPECT_EQ(checker.output(0)->at<uint8_t>(0), 10);
}

/// @brief The same stable value is not emitted twice.
TEST(StableForTest, DoesNotEmitSameValueTwice) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    const auto start_ns = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source(source, {5}, {start_ns});
    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));

    // First emission after stable duration.
    write_source(source, {5}, {start_ns + x::telem::SECOND.nanoseconds()});
    ctx.cycle.now = x::telem::TimeStamp(start_ns + x::telem::SECOND.nanoseconds());
    ASSERT_NIL(node.next(ctx));

    // Second call later — same value, should NOT emit again.
    int call_count = 0;
    write_source(source, {5}, {start_ns + 2 * x::telem::SECOND.nanoseconds()});
    ctx.cycle.now = x::telem::TimeStamp(start_ns + 2 * x::telem::SECOND.nanoseconds());
    ctx.mark_changed = [&](size_t) { call_count++; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_EQ(call_count, 0);
}

/// @brief A new different value emits after stabilizing.
TEST(StableForTest, EmitsDifferentValueAfterStablePeriod) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    // First value 5 stabilizes.
    const auto start_ns = x::telem::MILLISECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source(source1, {5}, {start_ns});
    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));
    write_source(source1, {5}, {start_ns + x::telem::SECOND.nanoseconds()});
    ctx.cycle.now = x::telem::TimeStamp(start_ns + x::telem::SECOND.nanoseconds());
    ASSERT_NIL(node.next(ctx));

    // Change to 10 with timestamp 2s.
    auto source2 = setup.make_source_node();
    const auto ts_2s = 2 * x::telem::SECOND.nanoseconds();
    write_source(source2, {10}, {ts_2s});
    ctx.cycle.now = x::telem::TimeStamp(ts_2s);
    ASSERT_NIL(node.next(ctx));

    // At 3s, value 10 should emit.
    bool changed = false;
    write_source(source2, {10}, {3 * x::telem::SECOND.nanoseconds()});
    ctx.cycle.now = x::telem::TimeStamp(3 * x::telem::SECOND.nanoseconds());
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_stable_node();
    EXPECT_EQ(checker.output(0)->at<uint8_t>(0), 10);
}

/// @brief Multiple values in a single input batch track the last change timestamp.
TEST(StableForTest, HandlesMultipleValuesInSingleInput) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    // Write batch: [5, 10, 10] with timestamps [100ms, 200ms, 300ms].
    // Value changes from nil->5 at 100ms, then 5->10 at 200ms.
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source(source, {5, 10, 10}, {100 * ms, 200 * ms, 300 * ms});
    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));

    // last_changed is at 200ms (when 5->10 occurred). A sample at 1.2s shows the hold.
    write_source(source, {10}, {1200 * ms});
    ctx.cycle.now = x::telem::TimeStamp(1200 * ms);
    bool changed = false;
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_stable_node();
    EXPECT_EQ(checker.output(0)->at<uint8_t>(0), 10);
}

/// @brief Reset clears all tracking state.
TEST(StableForTest, ResetClearsState) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    const auto start_ns = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source(source, {5}, {start_ns});
    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));
    write_source(source, {5}, {start_ns + x::telem::SECOND.nanoseconds()});
    ctx.cycle.now = x::telem::TimeStamp(start_ns + x::telem::SECOND.nanoseconds());
    ASSERT_NIL(node.next(ctx));

    node.reset(ctx);
    bool changed = false;
    ctx.cycle.now = x::telem::TimeStamp(5 * x::telem::SECOND.nanoseconds());
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_FALSE(changed);
}

/// @brief Values written while the stage was inactive do not fire after reset.
TEST(StableForTest, ResetIgnoresDataWrittenWhileInactive) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    auto source = setup.make_source_node();
    write_source(source, {5}, {x::telem::SECOND.nanoseconds()});
    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));

    auto inactive = setup.make_source_node();
    write_source(inactive, {9}, {2 * x::telem::SECOND.nanoseconds()});
    node.reset(ctx);

    bool changed = false;
    ctx.cycle.now = x::telem::TimeStamp(10 * x::telem::SECOND.nanoseconds());
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_FALSE(changed);
}

/// @brief Empty input doesn't crash or emit.
TEST(StableForTest, HandlesEmptyInput) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    bool changed = false;
    auto ctx = make_context();
    ctx.cycle.now = x::telem::TimeStamp(x::telem::SECOND);
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_FALSE(changed);
}

/// @brief is_output_truthy delegates to state.
TEST(StableForTest, IsOutputTruthyDelegatesToState) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    EXPECT_FALSE(node.is_output_truthy(0));

    const auto start_ns = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source(source, {1}, {start_ns});
    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));
    write_source(source, {1}, {start_ns + x::telem::SECOND.nanoseconds()});
    ctx.cycle.now = x::telem::TimeStamp(start_ns + x::telem::SECOND.nanoseconds());
    ASSERT_NIL(node.next(ctx));

    EXPECT_TRUE(node.is_output_truthy(0));
}

/// @brief Same value repeated in input uses the first occurrence for stability.
TEST(StableForTest, HandlesSameValueRepeatedInInput) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    // Send same value [5, 5, 5, 5] — last_changed stays at first sample's time.
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source(source, {5, 5, 5, 5}, {100 * ms, 200 * ms, 300 * ms, 400 * ms});
    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));

    // last_changed at 100ms. A sample at 1.1s shows the hold.
    write_source(source, {5}, {1100 * ms});
    ctx.cycle.now = x::telem::TimeStamp(1100 * ms);
    bool changed = false;
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_stable_node();
    EXPECT_EQ(checker.output(0)->at<uint8_t>(0), 5);
}

/// @brief After reset, the same value can be emitted again.
TEST(StableForTest, ResetAllowsSameValueToEmitAgain) {
    TestSetup setup(x::telem::SECOND.nanoseconds());
    StableFor node(
        ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
        setup.make_stable_node(),
        0
    );

    const auto start_ns = x::telem::MILLISECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source(source1, {5}, {start_ns});
    auto ctx = make_context();
    ASSERT_NIL(node.next(ctx));
    write_source(source1, {5}, {start_ns + x::telem::SECOND.nanoseconds()});
    ctx.cycle.now = x::telem::TimeStamp(start_ns + x::telem::SECOND.nanoseconds());
    ASSERT_NIL(node.next(ctx));

    node.reset(ctx);

    const auto ts_2s = 2 * x::telem::SECOND.nanoseconds();
    auto source2 = setup.make_source_node();
    write_source(source2, {5}, {ts_2s});
    ctx.cycle.now = x::telem::TimeStamp(ts_2s);
    ASSERT_NIL(node.next(ctx));

    bool changed = false;
    write_source(source2, {5}, {3 * x::telem::SECOND.nanoseconds()});
    ctx.cycle.now = x::telem::TimeStamp(3 * x::telem::SECOND.nanoseconds());
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_stable_node();
    EXPECT_EQ(checker.output(0)->at<uint8_t>(0), 5);
}

TEST(StableModuleTest, CreatesNodeWithQualifiedTypeViaMultiFactory) {
    const auto dur = x::telem::SECOND.nanoseconds();
    TestSetup setup(dur);
    auto ir_node = setup.ir.nodes[1];
    ir_node.type = "stable.for";

    auto module = std::make_shared<Module>();
    runtime::node::MultiFactory multi({module});
    auto node = ASSERT_NIL_P(
        multi.create(runtime::node::Config(setup.ir, ir_node, setup.make_stable_node()))
    );
    ASSERT_NE(node, nullptr);
}

/// @brief A stable_for node carrying its duration config but missing the data
/// input must fail at construction.
TEST(StableConstructionTest, ErrorsWhenInputMissing) {
    types::Param duration;
    duration.name = "duration";
    duration.type = types::Type{.kind = types::Kind::I64};
    duration.value = 5 * x::telem::SECOND.nanoseconds();
    types::Param out;
    out.name = ir::default_output_param;
    out.type = types::Type{.kind = types::Kind::U8};
    ir::Node n;
    n.key = "stable";
    n.type = "stable_for";
    n.inputs.push_back(duration);
    n.outputs.push_back(out);
    ir::IR ir;
    ir.nodes.push_back(n);
    const auto state = ASSERT_NIL_P(
        runtime::state::State::open(
            runtime::state::Config{.ir = ir, .channels = {}},
            runtime::errors::noop_handler
        )
    );
    Module module;
    ASSERT_OCCURRED_AS_P(
        module.create(
            runtime::node::Config(ir, ir.nodes[0], ASSERT_NIL_P(state->node("stable")))
        ),
        x::errors::NOT_FOUND
    );
}

/// @brief wires source -> stable with a var-bound duration: value holds the declared
/// initial and set_duration writes the variable's live slot. The IR and state outlive
/// the node, so a VarDuration must stay put for the test's duration.
class VarDuration {
    ir::IR prog;
    std::shared_ptr<runtime::state::State> state;

public:
    x::telem::TimeStamp current_time{0};
    StableFor node;

    explicit VarDuration(
        const x::telem::TimeSpan initial,
        const std::optional<types::Unit> &from = std::nullopt,
        const std::optional<types::Unit> &to = std::nullopt
    ):
        prog(build_ir(initial, from, to)),
        state(ASSERT_NIL_P(
            runtime::state::State::open(
                runtime::state::Config{.ir = prog, .channels = {}},
                runtime::errors::noop_handler
            )
        )),
        node(
            ASSERT_NIL_P(StableForInputs::create(this->prog.nodes[2].inputs)),
            ASSERT_NIL_P(this->state->node("stable")),
            ASSERT_NIL_P(this->prog.nodes[2].resolve_input(ir::default_input_param))
        ) {}

    VarDuration(const VarDuration &) = delete;
    VarDuration &operator=(const VarDuration &) = delete;

    void set_duration(const x::telem::TimeSpan d) {
        auto v = ASSERT_NIL_P(this->state->node("v"));
        *v.output(0) = x::telem::Series(d.nanoseconds());
    }

    void ingest(const uint8_t v, const x::telem::TimeStamp at) {
        auto source = ASSERT_NIL_P(this->state->node("source"));
        write_source(source, {v}, {at.nanoseconds()});
    }

    runtime::state::Node handle(const std::string &key) {
        return ASSERT_NIL_P(this->state->node(key));
    }

    bool next() {
        bool fired = false;
        auto ctx = make_context();
        ctx.cycle.now = this->current_time;
        ctx.mark_changed = [&fired](size_t) { fired = true; };
        EXPECT_NIL(this->node.next(ctx));
        return fired;
    }

private:
    static ir::IR build_ir(
        const x::telem::TimeSpan initial,
        const std::optional<types::Unit> &from,
        const std::optional<types::Unit> &to
    ) {
        types::Param source_out;
        source_out.name = ir::default_output_param;
        source_out.type = types::Type{.kind = types::Kind::U8};
        ir::Node source;
        source.key = "source";
        source.type = "source";
        source.outputs.push_back(source_out);

        types::Param var_out;
        var_out.name = ir::default_output_param;
        var_out.type = types::Type{.kind = types::Kind::I64};
        var_out.type.unit = from;
        ir::Node v;
        v.key = "v";
        v.type = "variable";
        v.outputs.push_back(var_out);

        types::Param duration;
        duration.name = "duration";
        duration.type = types::Type{
            .kind = types::Kind::VarRef,
            .name = "v",
            .elem = x::mem::indirect<types::Type>(var_out.type)
        };
        duration.type.unit = to;
        duration.value = initial.nanoseconds();
        types::Param in;
        in.name = ir::default_input_param;
        in.type = types::Type{.kind = types::Kind::U8};
        types::Param out;
        out.name = ir::default_output_param;
        out.type = types::Type{.kind = types::Kind::U8};
        ir::Node stable;
        stable.key = "stable";
        stable.type = "stable_for";
        stable.inputs.push_back(duration);
        stable.inputs.push_back(in);
        stable.outputs.push_back(out);

        ir::IR ir;
        ir.nodes.push_back(source);
        ir.nodes.push_back(v);
        ir.nodes.push_back(stable);
        ir.edges.emplace_back(
            ir::Handle("source", ir::default_output_param),
            ir::Handle("stable", ir::default_input_param),
            ir::EdgeKind::Continuous
        );
        return ir;
    }
};

TEST(StableForVarDurationTest, HonorsTheDeclaredInitialBeforeAnyWrite) {
    VarDuration t(x::telem::SECOND);
    t.ingest(5, x::telem::TimeStamp(x::telem::SECOND));
    t.current_time = x::telem::TimeStamp(x::telem::SECOND);
    EXPECT_FALSE(t.next());
    t.current_time = x::telem::TimeStamp(x::telem::SECOND + x::telem::SECOND / 2);
    t.ingest(5, t.current_time);
    EXPECT_FALSE(t.next());
    t.current_time = x::telem::TimeStamp(2 * x::telem::SECOND);
    t.ingest(5, t.current_time);
    EXPECT_TRUE(t.next());
}

/// @brief it should convert a live duration to the unit of the input.
TEST(StableForVarDurationTest, ConvertsALiveDurationToTheUnitOfTheInput) {
    types::Unit s, ns;
    s.dimensions.time = ns.dimensions.time = 1;
    s.scale = 1e9;
    s.name = "s";
    ns.scale = 1;
    ns.name = "ns";
    VarDuration t(x::telem::SECOND, s, ns);
    // The variable holds 2 in seconds.
    t.set_duration(x::telem::TimeSpan(2));
    t.ingest(5, x::telem::TimeStamp(x::telem::SECOND));
    t.current_time = x::telem::TimeStamp(x::telem::SECOND);
    EXPECT_FALSE(t.next());
    t.current_time = x::telem::TimeStamp(2 * x::telem::SECOND + x::telem::SECOND / 2);
    t.ingest(5, t.current_time);
    EXPECT_FALSE(t.next());
    t.current_time = x::telem::TimeStamp(3 * x::telem::SECOND);
    t.ingest(5, t.current_time);
    EXPECT_TRUE(t.next());
}

TEST(StableForVarDurationTest, AdoptsAShorteningWriteAtTheNextWindowNotMidWindow) {
    VarDuration t(10 * x::telem::SECOND);
    t.ingest(5, x::telem::TimeStamp(x::telem::SECOND));
    t.current_time = x::telem::TimeStamp(x::telem::SECOND);
    EXPECT_FALSE(t.next());
    t.set_duration(x::telem::SECOND);
    // The in-flight window completes under its starting 10s.
    t.current_time = x::telem::TimeStamp(2 * x::telem::SECOND);
    t.ingest(5, t.current_time);
    EXPECT_FALSE(t.next());
    t.current_time = x::telem::TimeStamp(11 * x::telem::SECOND);
    t.ingest(5, t.current_time);
    EXPECT_TRUE(t.next());
    // The next window latches the shortened 1s.
    t.ingest(7, x::telem::TimeStamp(12 * x::telem::SECOND));
    t.current_time = x::telem::TimeStamp(12 * x::telem::SECOND);
    EXPECT_FALSE(t.next());
    t.current_time = x::telem::TimeStamp(13 * x::telem::SECOND);
    t.ingest(7, t.current_time);
    EXPECT_TRUE(t.next());
}

TEST(StableForVarDurationTest, AdoptsALengtheningWriteAtTheNextWindowNotMidWindow) {
    VarDuration t(x::telem::SECOND);
    t.ingest(5, x::telem::TimeStamp(x::telem::SECOND));
    t.current_time = x::telem::TimeStamp(x::telem::SECOND);
    EXPECT_FALSE(t.next());
    t.set_duration(10 * x::telem::SECOND);
    // The in-flight window completes under its starting 1s.
    t.current_time = x::telem::TimeStamp(2 * x::telem::SECOND);
    t.ingest(5, t.current_time);
    EXPECT_TRUE(t.next());
    // The next window latches the lengthened 10s.
    t.ingest(7, x::telem::TimeStamp(3 * x::telem::SECOND));
    t.current_time = x::telem::TimeStamp(3 * x::telem::SECOND);
    EXPECT_FALSE(t.next());
    t.current_time = x::telem::TimeStamp(4 * x::telem::SECOND);
    t.ingest(7, t.current_time);
    EXPECT_FALSE(t.next());
    t.current_time = x::telem::TimeStamp(13 * x::telem::SECOND);
    t.ingest(7, t.current_time);
    EXPECT_TRUE(t.next());
    const auto output = t.handle("stable").output(0);
    EXPECT_EQ(output->values<uint8_t>(), std::vector<uint8_t>{7});
}

/// @brief Builds a stable_for node with a 10ms window over a u8 source. The window
/// is measured in sample time at both ends: a batch that is older than the window
/// but spans less than it has not shown the value held.
struct SampleTime {
    TestSetup setup;
    StableFor node;
    runtime::state::Node source;
    x::telem::TimeStamp current_time{x::telem::SECOND};

    explicit SampleTime(
        const int64_t duration_ns = 10 * x::telem::MILLISECOND.nanoseconds()
    ):
        setup(duration_ns),
        node(
            ASSERT_NIL_P(StableForInputs::create(setup.ir.nodes[1].inputs)),
            setup.make_stable_node(),
            0
        ),
        source(setup.make_source_node()) {}

    static int64_t ms(const int64_t v) {
        return v * x::telem::MILLISECOND.nanoseconds();
    }

    void ingest(const std::vector<uint8_t> &values, const std::vector<int64_t> &at) {
        write_source(this->source, values, at);
    }

    bool next() {
        bool fired = false;
        auto ctx = make_context();
        ctx.cycle.now = this->current_time;
        ctx.mark_changed = [&fired](size_t) { fired = true; };
        EXPECT_NIL(this->node.next(ctx));
        return fired;
    }

    int64_t output_stamp() {
        return this->setup.make_stable_node().output_time(0)->at<int64_t>(0);
    }

    std::vector<int64_t> output_stamps() {
        return this->setup.make_stable_node().output_time(0)->values<int64_t>();
    }

    std::vector<uint8_t> outputs() {
        return this->setup.make_stable_node().output(0)->values<uint8_t>();
    }
};

TEST(StableForSampleTimeTest, DoesNotCloseOnABatchOlderThanTheWindowButShorter) {
    SampleTime t;
    // At cycle stamp T, a batch stamped T-18ms to T-16ms shows a 2ms hold.
    const auto now = t.current_time.nanoseconds();
    t.ingest({1, 1, 1}, {now - t.ms(18), now - t.ms(17), now - t.ms(16)});
    EXPECT_FALSE(t.next());
}

TEST(StableForSampleTimeTest, ClosesOnceOnTheSampleThatShowsTheHoldStampedAtIt) {
    SampleTime t;
    const auto now = t.current_time.nanoseconds();
    t.ingest({1, 1, 1}, {now - t.ms(18), now - t.ms(17), now - t.ms(16)});
    EXPECT_FALSE(t.next());
    t.ingest({1, 1}, {now - t.ms(8), now - t.ms(7)});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.setup.make_stable_node().output(0)->at<uint8_t>(0), 1);
    EXPECT_EQ(t.output_stamp(), now - t.ms(8));
    t.ingest({1}, {now - t.ms(5)});
    EXPECT_FALSE(t.next());
}

TEST(StableForSampleTimeTest, DoesNotCloseWhenTheValueChangesBackInsideTheWindow) {
    SampleTime t;
    t.ingest({1}, {t.ms(0)});
    EXPECT_FALSE(t.next());
    t.ingest({0, 1}, {t.ms(5), t.ms(8)});
    EXPECT_FALSE(t.next());
    t.ingest({1}, {t.ms(15)});
    EXPECT_FALSE(t.next());
    t.ingest({1}, {t.ms(18)});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.output_stamp(), t.ms(18));
}

TEST(StableForSampleTimeTest, DoesNotCloseOnACycleWithNoNewInput) {
    SampleTime t;
    t.ingest({1}, {t.ms(0)});
    EXPECT_FALSE(t.next());
    t.current_time = x::telem::TimeStamp(100 * x::telem::SECOND);
    EXPECT_FALSE(t.next());
}

TEST(StableForSampleTimeTest, EmitsAValueConfirmedInsideABatchThatThenChanges) {
    SampleTime t;
    t.ingest({1, 1, 1}, {t.ms(0), t.ms(1), t.ms(2)});
    EXPECT_FALSE(t.next());
    t.ingest({1, 2, 2}, {t.ms(5000), t.ms(5001), t.ms(5002)});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), std::vector<uint8_t>{1});
    EXPECT_EQ(t.output_stamps(), std::vector<int64_t>{t.ms(5000)});
}

TEST(StableForSampleTimeTest, EmitsEveryValueConfirmedInsideOneBatchAtItsSample) {
    SampleTime t;
    t.ingest({1, 1, 2, 2}, {t.ms(0), t.ms(20), t.ms(30), t.ms(50)});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), (std::vector<uint8_t>{1, 2}));
    EXPECT_EQ(t.output_stamps(), (std::vector<int64_t>{t.ms(20), t.ms(50)}));
}

TEST(StableForSampleTimeTest, EmitsAValueAtMostOnceAcrossBatches) {
    SampleTime t;
    t.ingest({1}, {t.ms(0)});
    EXPECT_FALSE(t.next());
    t.ingest({1}, {t.ms(20)});
    EXPECT_TRUE(t.next());
    t.ingest({1, 1}, {t.ms(40), t.ms(60)});
    EXPECT_FALSE(t.next());
}

TEST(StableForSampleTimeTest, EmitsAValueAgainAfterADifferentValueWasSent) {
    SampleTime t;
    t.ingest({1, 1}, {t.ms(0), t.ms(20)});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), std::vector<uint8_t>{1});
    t.ingest({2, 2}, {t.ms(30), t.ms(50)});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), std::vector<uint8_t>{2});
    t.ingest({1, 1}, {t.ms(60), t.ms(80)});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), std::vector<uint8_t>{1});
    EXPECT_EQ(t.output_stamps(), std::vector<int64_t>{t.ms(80)});
}

TEST(StableForSampleTimeTest, DoesNotEmitWhenAChangePrecedesTheConfirmationInTheBatch) {
    SampleTime t;
    t.ingest({1, 1, 1}, {t.ms(0), t.ms(1), t.ms(2)});
    EXPECT_FALSE(t.next());
    t.ingest({2, 1}, {t.ms(5000), t.ms(5001)});
    EXPECT_FALSE(t.next());
}

TEST(StableForSampleTimeTest, EmitsOnTheChangingSampleWhenTheDurationIsZero) {
    SampleTime t(0);
    t.ingest({1}, {t.ms(0)});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.output_stamps(), std::vector<int64_t>{t.ms(0)});
    t.ingest({1, 2}, {t.ms(1), t.ms(2)});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), std::vector<uint8_t>{2});
    EXPECT_EQ(t.output_stamps(), std::vector<int64_t>{t.ms(2)});
}

// A virtual channel has no index, so the runtime stamps each batch at the cycle that
// reads it, 1ns apart inside the batch.
TEST(StableForCycleStampedTest, DoesNotCloseInsideOneBatch) {
    SampleTime t;
    t.ingest({1, 1, 1}, {t.ms(0), 1, 2});
    EXPECT_FALSE(t.next());
}

TEST(StableForCycleStampedTest, ClosesOnTheFirstBatchStampedAWindowLater) {
    SampleTime t;
    t.ingest({1, 1, 1}, {t.ms(0), 1, 2});
    EXPECT_FALSE(t.next());
    t.ingest({1, 1}, {t.ms(5), t.ms(5) + 1});
    EXPECT_FALSE(t.next());
    t.ingest({1, 1}, {t.ms(10), t.ms(10) + 1});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), std::vector<uint8_t>{1});
    EXPECT_EQ(t.output_stamps(), std::vector<int64_t>{t.ms(10)});
    t.ingest({1}, {t.ms(15)});
    EXPECT_FALSE(t.next());
}

TEST(StableForCycleStampedTest, EmitsEachValueItsOwnBatchConfirmsAcrossManyBatches) {
    SampleTime t;
    t.ingest({1, 1}, {t.ms(0), 1});
    EXPECT_FALSE(t.next());
    t.ingest({1, 2, 2}, {t.ms(10), t.ms(10) + 1, t.ms(10) + 2});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), std::vector<uint8_t>{1});
    EXPECT_EQ(t.output_stamps(), std::vector<int64_t>{t.ms(10)});
    t.ingest({2}, {t.ms(15)});
    EXPECT_FALSE(t.next());
    t.ingest({2, 1}, {t.ms(21), t.ms(21) + 1});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), std::vector<uint8_t>{2});
    EXPECT_EQ(t.output_stamps(), std::vector<int64_t>{t.ms(21)});
    t.ingest({1, 1}, {t.ms(32), t.ms(32) + 1});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.outputs(), std::vector<uint8_t>{1});
    EXPECT_EQ(t.output_stamps(), std::vector<int64_t>{t.ms(32)});
}

TEST(StableForCycleStampedTest, DoesNotCloseAcrossAChangeInsideAnEarlierBatch) {
    SampleTime t;
    t.ingest({1}, {t.ms(0)});
    EXPECT_FALSE(t.next());
    t.ingest({2, 1}, {t.ms(5), t.ms(5) + 1});
    EXPECT_FALSE(t.next());
    t.ingest({1}, {t.ms(12)});
    EXPECT_FALSE(t.next());
    t.ingest({1, 1}, {t.ms(16), t.ms(16) + 1});
    EXPECT_TRUE(t.next());
    EXPECT_EQ(t.output_stamps(), std::vector<int64_t>{t.ms(16)});
}

struct TypePreservationCase {
    types::Kind kind;
    x::telem::DataType dt;
    std::vector<uint8_t> bytes;
};

template<typename T>
TypePreservationCase
make_preservation_case(types::Kind kind, x::telem::DataType dt, T value) {
    std::vector<uint8_t> bytes(sizeof(T));
    std::memcpy(bytes.data(), &value, sizeof(T));
    return {kind, std::move(dt), std::move(bytes)};
}

class StableForTypePreservationTest
    : public ::testing::TestWithParam<TypePreservationCase> {};

/// @brief The debounced output must carry the input's data type and its
/// full-width value for every input type.
TEST_P(StableForTypePreservationTest, DebouncesAndEmitsFullWidthValue) {
    const auto &p = GetParam();
    TestSetup setup(x::telem::SECOND.nanoseconds(), p.kind);
    StableForInputs inputs{.duration = x::telem::SECOND};
    StableFor node(inputs, setup.make_stable_node(), 0);

    auto source = setup.make_source_node();
    auto input = x::telem::Series(p.dt, 1);
    input.resize(1);
    std::memcpy(input.data(), p.bytes.data(), p.bytes.size());
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(std::move(input));
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{x::telem::SECOND.nanoseconds()}
    );
    source.mark_fresh(0);

    bool fired = false;
    auto ctx = make_context();
    ctx.mark_changed = [&fired](size_t) { fired = true; };
    ASSERT_NIL(node.next(ctx));
    EXPECT_FALSE(fired);

    ctx.cycle.now = x::telem::TimeStamp(2 * x::telem::SECOND);
    auto held = x::telem::Series(p.dt, 1);
    held.resize(1);
    std::memcpy(held.data(), p.bytes.data(), p.bytes.size());
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(std::move(held));
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{2 * x::telem::SECOND.nanoseconds()}
    );
    source.mark_fresh(0);
    ASSERT_NIL(node.next(ctx));
    EXPECT_TRUE(fired);

    auto checker = setup.make_stable_node();
    const auto &out = checker.output(0);
    EXPECT_EQ(out->data_type(), p.dt);
    ASSERT_EQ(out->size(), 1);
    EXPECT_EQ(std::memcmp(out->data(), p.bytes.data(), p.bytes.size()), 0);
}

INSTANTIATE_TEST_SUITE_P(
    AllTypes,
    StableForTypePreservationTest,
    ::testing::Values(
        make_preservation_case(types::Kind::U8, x::telem::UINT8_T, uint8_t{42}),
        make_preservation_case(types::Kind::U16, x::telem::UINT16_T, uint16_t{50000}),
        make_preservation_case(
            types::Kind::U32,
            x::telem::UINT32_T,
            uint32_t{3000000000U}
        ),
        make_preservation_case(
            types::Kind::U64,
            x::telem::UINT64_T,
            uint64_t{18000000000000000000ULL}
        ),
        make_preservation_case(types::Kind::I8, x::telem::INT8_T, int8_t{-42}),
        make_preservation_case(types::Kind::I16, x::telem::INT16_T, int16_t{-1000}),
        make_preservation_case(types::Kind::I32, x::telem::INT32_T, int32_t{-100000}),
        make_preservation_case(
            types::Kind::I64,
            x::telem::INT64_T,
            int64_t{-5000000000LL}
        ),
        make_preservation_case(types::Kind::F32, x::telem::FLOAT32_T, float{4.321f}),
        make_preservation_case(types::Kind::F64, x::telem::FLOAT64_T, double{4.321}),
        make_preservation_case(types::Kind::Bool, x::telem::BOOLEAN_T, uint8_t{1})
    )
);
}
