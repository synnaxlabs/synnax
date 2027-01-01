// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>
#include <cstdint>
#include <fstream>
#include <limits>
#include <numbers>
#include <ostream>
#include <string>
#include <type_traits>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "x/cpp/mem/indirect.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/node/factory.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/math/math.h"
#include "arc/cpp/stl/testutil/testutil.h"

namespace arc::stl::math {
namespace {

using testutil::make_context;

types::Param order_param(const int64_t value) {
    types::Param p;
    p.name = "order";
    p.type = types::Type{.kind = types::Kind::I64};
    p.value = value;
    return p;
}

struct TestSetup {
    ir::IR ir;
    std::shared_ptr<runtime::state::State> state;

    TestSetup(
        types::Kind kind,
        const std::string &node_type,
        const std::vector<types::Param> &config_params = {},
        bool with_reset = false,
        types::Kind output_kind = types::Kind::Invalid,
        const std::vector<ir::Node> &extra_nodes = {}
    ):
        ir(build_ir(
            kind,
            node_type,
            config_params,
            with_reset,
            output_kind == types::Kind::Invalid ? kind : output_kind,
            extra_nodes
        )),
        state(testutil::open_state(ir)) {}

    [[nodiscard]] runtime::state::Node make_target_node() const {
        return ASSERT_NIL_P(this->state->node("target"));
    }

    /// @returns the node that the math module creates for the target of the program.
    std::unique_ptr<runtime::node::Node> create_node(const bool sample_time = false) {
        Module module(sample_time);
        return ASSERT_NIL_P(module.create(
            runtime::node::Config(this->ir, this->ir.nodes[1], this->make_target_node())
        ));
    }

    [[nodiscard]] runtime::state::Node make_source_node() const {
        return ASSERT_NIL_P(this->state->node("source"));
    }

    [[nodiscard]] runtime::state::Node make_reset_node() const {
        return ASSERT_NIL_P(this->state->node("reset_signal"));
    }

private:
    static ir::IR build_ir(
        types::Kind kind,
        const std::string &node_type,
        const std::vector<types::Param> &config_params,
        bool with_reset,
        types::Kind output_kind,
        const std::vector<ir::Node> &extra_nodes
    ) {
        types::Param source_output;
        source_output.name = ir::default_output_param;
        source_output.type = types::Type{.kind = kind};

        ir::Node source_node;
        source_node.key = "source";
        source_node.type = "producer";
        source_node.outputs.push_back(source_output);

        types::Param target_input;
        target_input.name = ir::default_input_param;
        target_input.type = types::Type{.kind = kind};

        types::Param target_output;
        target_output.name = ir::default_output_param;
        target_output.type = types::Type{.kind = output_kind};

        ir::Node target_node;
        target_node.key = "target";
        target_node.type = node_type;
        target_node.inputs.push_back(target_input);
        target_node.outputs.push_back(target_output);
        bool has_order = false;
        for (const auto &p: config_params) {
            target_node.inputs.push_back(p);
            has_order = has_order || p.name == "order";
        }
        // Lowering gives a filter call with no order the default.
        if (filter_kind(node_type) && !has_order)
            target_node.inputs.push_back(order_param(1));

        ir::Edge edge;
        edge.source = ir::Handle("source", ir::default_output_param);
        edge.target = ir::Handle("target", ir::default_input_param);

        ir::Function fn;
        fn.key = "test";

        ir::IR ir;
        ir.nodes.push_back(source_node);
        ir.nodes.push_back(target_node);
        ir.edges.push_back(edge);

        if (with_reset) {
            types::Param reset_output;
            reset_output.name = ir::default_output_param;
            reset_output.type = types::Type{.kind = types::Kind::Bool};

            ir::Node reset_node;
            reset_node.key = "reset_signal";
            reset_node.type = "producer";
            reset_node.outputs.push_back(reset_output);

            types::Param reset_input;
            reset_input.name = "reset";
            reset_input.type = types::Type{.kind = types::Kind::Bool};
            target_node.inputs.push_back(reset_input);
            ir.nodes[1] = std::move(target_node);

            ir::Edge reset_edge;
            reset_edge.source = ir::Handle("reset_signal", ir::default_output_param);
            reset_edge.target = ir::Handle("target", "reset");

            ir.nodes.push_back(reset_node);
            ir.edges.push_back(reset_edge);
        }

        for (const auto &n: extra_nodes)
            ir.nodes.push_back(n);
        ir.functions.push_back(fn);
        return ir;
    }
};

void write_source_f64(
    runtime::state::Node &source,
    const std::vector<double> &data,
    const std::vector<int64_t> &timestamps
) {
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(data);
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(timestamps);
    source.mark_fresh(0);
}

void write_source_i32(
    runtime::state::Node &source,
    const std::vector<int32_t> &data,
    const std::vector<int64_t> &timestamps
) {
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(data);
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(timestamps);
    source.mark_fresh(0);
}

/// @brief builds variable node "w" holding a value of kind.
ir::Node var_node(const types::Kind kind) {
    types::Param output;
    output.name = ir::default_output_param;
    output.type = types::Type{.kind = kind};
    ir::Node n;
    n.key = "w";
    n.type = "variable";
    n.outputs.push_back(output);
    return n;
}

/// @brief builds a param bound to variable node "w", with the zero placeholder the text
/// compiler gives a computed input.
types::Param var_param(const std::string &name, const types::Kind kind) {
    types::Param p;
    p.name = name;
    p.type = types::Type{
        .kind = types::Kind::VarRef,
        .name = "w",
        .elem = x::mem::indirect<types::Type>(types::Type{.kind = kind})
    };
    p.value = 0;
    return p;
}

void write_reset(
    runtime::state::Node &reset,
    const std::vector<uint8_t> &data,
    const std::vector<int64_t> &timestamps
) {
    reset.output(
        0
    ) = x::mem::make_local_shared<x::telem::Series>(data, x::telem::BOOLEAN_T);
    reset.output_time(0) = x::mem::make_local_shared<x::telem::Series>(timestamps);
    reset.mark_fresh(0);
}
}

TEST(MathModuleTest, HandlesMathTypes) {
    Module module;
    EXPECT_TRUE(module.handles("avg"));
    EXPECT_TRUE(module.handles("min"));
    EXPECT_TRUE(module.handles("max"));
    EXPECT_TRUE(module.handles("derivative"));
    EXPECT_TRUE(module.handles("moving_avg"));
    EXPECT_FALSE(module.handles_bare("moving_avg"));
    for (const auto *filter: {"low_pass", "high_pass", "band_pass"}) {
        EXPECT_TRUE(module.handles(filter));
        EXPECT_FALSE(module.handles_bare(filter));
    }
    EXPECT_FALSE(module.handles("other"));
}

TEST(MathModuleTest, ReturnsNotFoundForWrongType) {
    TestSetup setup(types::Kind::F64, "avg");
    auto ir_node = setup.ir.nodes[1];
    ir_node.type = "unknown";
    Module module;
    ASSERT_OCCURRED_AS_P(
        module.create(
            runtime::node::Config(setup.ir, ir_node, setup.make_target_node())
        ),
        x::errors::NOT_FOUND
    );
}

TEST(MathAvgTest, ComputesRunningAverage) {
    TestSetup setup(types::Kind::F64, "avg");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 20.0, 30.0}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    bool changed = false;
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->size(), 1);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 20.0);
    EXPECT_EQ(checker.output_time(0)->size(), 1);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 3 * sec);
}

/// @brief it should give the result of each operation a time of timestamps, which a
/// join takes.
TEST(MathTest, TimesEachResultByTimestamps) {
    const auto sec = x::telem::SECOND.nanoseconds();
    for (const auto &op: {"avg", "min", "max", "derivative"}) {
        SCOPED_TRACE(op);
        TestSetup setup(types::Kind::F64, op);
        auto node = setup.create_node();
        auto source = setup.make_source_node();
        write_source_f64(source, {10.0, 20.0}, {sec, 2 * sec});
        auto ctx = make_context();
        ASSERT_NIL(node->next(ctx));
        const auto time = setup.make_target_node().output_time(0);
        ASSERT_FALSE(time->empty());
        EXPECT_EQ(time->data_type(), x::telem::TIMESTAMP_T);
        EXPECT_EQ(time->at<int64_t>(-1), 2 * sec);
    }
}

/// @brief reset() keeps a consumed edge-fed input on stage re-entry.
TEST(MathAvgTest, ResetKeepsConsumedEdgeFedInput) {
    TestSetup setup(types::Kind::F64, "avg");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 20.0, 30.0}, {sec, 2 * sec, 3 * sec});

    int changes = 0;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changes++; };

    ASSERT_NIL(node->next(ctx));
    EXPECT_GT(changes, 0);

    // Same data already consumed: no re-run.
    changes = 0;
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(changes, 0);

    // Stage re-entry keeps the consumed input, so the node does not re-run.
    node->reset(ctx);
    changes = 0;
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(changes, 0);

    // A new source value runs it again.
    write_source_f64(source, {40.0}, {4 * sec});
    ASSERT_NIL(node->next(ctx));
    EXPECT_GT(changes, 0);
}

TEST(MathAvgTest, AccumulatesAcrossBatches) {
    TestSetup setup(types::Kind::F64, "avg");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0, 20.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {30.0}, {3 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 20.0);
}

TEST(MathAvgTest, WeightedAverageWithUnequalBatchSizes) {
    TestSetup setup(types::Kind::F64, "avg");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    // Batch 1: [10, 20] -> avg=15, count=2
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0, 20.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    // Batch 2: [40] -> sum=40, count=1
    // Correct weighted: (15*2 + 40) / 3 = 23.333...
    // Naive "average of averages": (15 + 40) / 2 = 27.5
    auto source2 = setup.make_source_node();
    write_source_f64(source2, {40.0}, {3 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_NEAR(checker.output(0)->at<double>(0), 23.333, 0.01);
}

TEST(MathAvgTest, ResetsWithCountInput) {
    types::Param count_param;
    count_param.name = "count";
    count_param.type = types::Type{.kind = types::Kind::I64};
    count_param.value = static_cast<int64_t>(3);

    TestSetup setup(types::Kind::F64, "avg", {count_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0, 20.0, 30.0}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker1.output(0)->at<double>(0), 20.0);

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {40.0, 50.0, 60.0}, {4 * sec, 5 * sec, 6 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker2.output(0)->at<double>(0), 50.0);
}

/// @brief A reduction, the values of one series, and its value after it restarts at
/// the third value.
struct SplitCase {
    std::string op;
    std::vector<double> values;
    double expected;
};

class MathSplitTest : public testing::TestWithParam<SplitCase> {};

/// @brief it should restart a count inside a series that crosses it.
TEST_P(MathSplitTest, RestartsACountInsideASeriesThatCrossesIt) {
    types::Param count_param;
    count_param.name = "count";
    count_param.type = types::Type{.kind = types::Kind::I64};
    count_param.value = static_cast<int64_t>(2);

    TestSetup setup(types::Kind::F64, GetParam().op, {count_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, GetParam().values, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), GetParam().expected);
}

/// @brief it should start a window inside a series that crosses its end.
TEST_P(MathSplitTest, StartsAWindowInsideASeriesThatCrossesItsEnd) {
    types::Param duration_param;
    duration_param.name = "duration";
    duration_param.type = types::Type{.kind = types::Kind::I64};
    duration_param.value = 5 * x::telem::SECOND.nanoseconds();

    TestSetup setup(types::Kind::F64, GetParam().op, {duration_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, GetParam().values, {sec, 2 * sec, 7 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), GetParam().expected);
}

INSTANTIATE_TEST_SUITE_P(
    Ops,
    MathSplitTest,
    testing::Values(
        SplitCase{"avg", {10.0, 20.0, 30.0}, 30.0},
        SplitCase{"min", {10.0, 20.0, 30.0}, 30.0},
        SplitCase{"max", {30.0, 20.0, 10.0}, 10.0}
    ),
    [](const testing::TestParamInfo<SplitCase> &info) { return info.param.op; }
);

/// @brief it should split a series at a window end when count is the largest i64.
TEST(MathAvgTest, SplitsASeriesAtAWindowEndWithTheLargestCount) {
    types::Param duration_param;
    duration_param.name = "duration";
    duration_param.type = types::Type{.kind = types::Kind::I64};
    duration_param.value = 5 * x::telem::SECOND.nanoseconds();
    types::Param count_param;
    count_param.name = "count";
    count_param.type = types::Type{.kind = types::Kind::I64};
    count_param.value = std::numeric_limits<int64_t>::max();

    TestSetup setup(types::Kind::F64, "avg", {duration_param, count_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 20.0, 30.0}, {sec, 2 * sec, 7 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 30.0);
}

TEST(MathAvgTest, ResetsWithDurationInput) {
    types::Param duration_param;
    duration_param.name = "duration";
    duration_param.type = types::Type{.kind = types::Kind::I64};
    duration_param.value = 5 * x::telem::SECOND.nanoseconds();

    TestSetup setup(types::Kind::F64, "avg", {duration_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0, 20.0, 30.0}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker1.output(0)->at<double>(0), 20.0);

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {100.0, 200.0}, {6 * sec, 7 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker2.output(0)->at<double>(0), 150.0);
}

/// @brief it should read a variable-bound count on each batch.
TEST(MathAvgTest, ReadsAVariableBoundCountOnEachBatch) {
    TestSetup setup(
        types::Kind::F64,
        "avg",
        {var_param("count", types::Kind::I64)},
        false,
        types::Kind::Invalid,
        {var_node(types::Kind::I64)}
    );
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 20.0, 30.0}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    EXPECT_DOUBLE_EQ(setup.make_target_node().output(0)->at<double>(0), 20.0);

    const auto w = ASSERT_NIL_P(setup.state->node("w"));
    *w.output(0) = x::telem::Series(std::vector<int64_t>{3});
    write_source_f64(source, {40.0, 50.0, 60.0}, {4 * sec, 5 * sec, 6 * sec});
    ASSERT_NIL(node->next(ctx));
    EXPECT_DOUBLE_EQ(setup.make_target_node().output(0)->at<double>(0), 50.0);
}

/// @brief it should read a variable-bound duration on each batch.
TEST(MathAvgTest, ReadsAVariableBoundDurationOnEachBatch) {
    TestSetup setup(
        types::Kind::F64,
        "avg",
        {var_param("duration", types::Kind::I64)},
        false,
        types::Kind::Invalid,
        {var_node(types::Kind::I64)}
    );
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 20.0, 30.0}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    EXPECT_DOUBLE_EQ(setup.make_target_node().output(0)->at<double>(0), 20.0);

    const auto w = ASSERT_NIL_P(setup.state->node("w"));
    *w.output(0) = x::telem::Series(std::vector<int64_t>{2 * sec});
    write_source_f64(source, {100.0, 200.0}, {6 * sec, 7 * sec});
    ASSERT_NIL(node->next(ctx));
    EXPECT_DOUBLE_EQ(setup.make_target_node().output(0)->at<double>(0), 150.0);
}

/// @brief it should keep one window for a duration at the maximum.
TEST(MathAvgTest, KeepsOneWindowForADurationAtTheMaximum) {
    TestSetup setup(
        types::Kind::F64,
        "avg",
        {var_param("duration", types::Kind::I64)},
        false,
        types::Kind::Invalid,
        {var_node(types::Kind::I64)}
    );
    auto node = setup.create_node();

    const auto w = ASSERT_NIL_P(setup.state->node("w"));
    *w.output(0) = x::telem::Series(
        std::vector<int64_t>{std::numeric_limits<int64_t>::max()}
    );
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 20.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    EXPECT_DOUBLE_EQ(setup.make_target_node().output(0)->at<double>(0), 15.0);
}

TEST(MathAvgTest, ResetsWithSignal) {
    TestSetup setup(types::Kind::F64, "avg", {}, true);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0, 20.0, 30.0}, {sec, 2 * sec, 3 * sec});
    auto reset1 = setup.make_reset_node();
    write_reset(reset1, {0}, {sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker1.output(0)->at<double>(0), 20.0);

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {100.0, 200.0}, {4 * sec, 5 * sec});
    auto reset2 = setup.make_reset_node();
    write_reset(reset2, {1}, {4 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker2.output(0)->at<double>(0), 150.0);
}

/// @brief it should apply a reset on arrival, before every sample of the series.
TEST(MathAvgTest, AppliesAResetOnArrival) {
    TestSetup setup(types::Kind::F64, "avg", {}, true);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 30.0}, {sec, 3 * sec});
    auto reset = setup.make_reset_node();
    write_reset(reset, {1}, {3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 20.0);
}

/// @brief it should not fold the last sample again on a pass that brings only a false
/// reset.
TEST(MathAvgTest, DoesNotFoldASampleAgainOnAFalseReset) {
    TestSetup setup(types::Kind::F64, "avg", {}, true);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 20.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    EXPECT_DOUBLE_EQ(setup.make_target_node().output(0)->at<double>(0), 15.0);

    auto reset = setup.make_reset_node();
    write_reset(reset, {0}, {3 * sec});
    ASSERT_NIL(node->next(ctx));
    EXPECT_DOUBLE_EQ(setup.make_target_node().output(0)->at<double>(0), 15.0);

    write_source_f64(source, {60.0}, {4 * sec});
    ASSERT_NIL(node->next(ctx));
    EXPECT_DOUBLE_EQ(setup.make_target_node().output(0)->at<double>(0), 30.0);
}

TEST(MathAvgTest, StampsFromTheDataInputWhenTheResetBatchIsLonger) {
    TestSetup setup(types::Kind::F64, "avg", {}, true);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0}, {10 * sec});
    auto reset1 = setup.make_reset_node();
    write_reset(reset1, {0, 0, 0}, {7 * sec, 8 * sec, 9 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    ASSERT_EQ(checker1.output_time(0)->size(), 1);
    EXPECT_EQ(checker1.output_time(0)->at<int64_t>(0), 10 * sec);

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {20.0}, {11 * sec});
    auto reset2 = setup.make_reset_node();
    write_reset(reset2, {0, 0}, {12 * sec, 13 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    ASSERT_EQ(checker2.output_time(0)->size(), 1);
    EXPECT_EQ(checker2.output_time(0)->at<int64_t>(0), 11 * sec);
}

TEST(MathMinTest, ComputesRunningMinimum) {
    TestSetup setup(types::Kind::I32, "min");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_i32(source, {50, 10, 70}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    bool changed = false;
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 10);
    EXPECT_EQ(checker.output_time(0)->size(), 1);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 3 * sec);
}

TEST(MathMinTest, MaintainsMinAcrossBatches) {
    TestSetup setup(types::Kind::I32, "min");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_i32(source1, {50, 30}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto source2 = setup.make_source_node();
    write_source_i32(source2, {40, 60}, {3 * sec, 4 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 30);
}

TEST(MathMinTest, ResetsWithDurationInput) {
    types::Param duration_param;
    duration_param.name = "duration";
    duration_param.type = types::Type{.kind = types::Kind::I64};
    duration_param.value = 5 * x::telem::SECOND.nanoseconds();

    TestSetup setup(types::Kind::I32, "min", {duration_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();

    // First batch: timestamps [1s, 2s, 3s], duration 5s.
    // No reset: 3s - 1s = 2s < 5s.
    auto source1 = setup.make_source_node();
    write_source_i32(source1, {50, 10, 70}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    EXPECT_EQ(checker1.output(0)->at<int32_t>(0), 10);

    // Second batch: timestamps [6s, 7s, 8s].
    // Reset: 6s - 1s = 5s >= 5s (triggers reset).
    // After reset, min should be 40 (min of second batch only).
    auto source2 = setup.make_source_node();
    write_source_i32(source2, {80, 40, 60}, {6 * sec, 7 * sec, 8 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    EXPECT_EQ(checker2.output(0)->at<int32_t>(0), 40);
}

TEST(MathMinTest, ResetsWithCountInput) {
    types::Param count_param;
    count_param.name = "count";
    count_param.type = types::Type{.kind = types::Kind::I64};
    count_param.value = static_cast<int64_t>(3);

    TestSetup setup(types::Kind::F64, "min", {count_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {5.0, 10.0, 15.0}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker1.output(0)->at<double>(0), 5.0);

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {50.0, 40.0, 30.0}, {4 * sec, 5 * sec, 6 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker2.output(0)->at<double>(0), 30.0);
}

TEST(MathMinTest, ResetsWithSignal) {
    TestSetup setup(types::Kind::I32, "min", {}, true);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_i32(source1, {50, 10, 70}, {sec, 2 * sec, 3 * sec});
    auto reset1 = setup.make_reset_node();
    write_reset(reset1, {0}, {sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    EXPECT_EQ(checker1.output(0)->at<int32_t>(0), 10);

    auto source2 = setup.make_source_node();
    write_source_i32(source2, {80, 40, 60}, {4 * sec, 5 * sec, 6 * sec});
    auto reset2 = setup.make_reset_node();
    write_reset(reset2, {1}, {4 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    EXPECT_EQ(checker2.output(0)->at<int32_t>(0), 40);
}

TEST(MathMinTest, DoesNotUpdateWhenNewValuesLarger) {
    TestSetup setup(types::Kind::F64, "min");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {5.0}, {sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {10.0, 20.0}, {2 * sec, 3 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 5.0);
}

TEST(MathMaxTest, ComputesRunningMaximum) {
    TestSetup setup(types::Kind::F64, "max");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 50.0, 30.0}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    bool changed = false;
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 50.0);
    EXPECT_EQ(checker.output_time(0)->size(), 1);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 3 * sec);
}

TEST(MathMaxTest, MaintainsMaxAcrossBatches) {
    TestSetup setup(types::Kind::F64, "max");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0, 50.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {30.0, 20.0}, {3 * sec, 4 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 50.0);
}

TEST(MathMaxTest, ResetsWithDurationInput) {
    types::Param duration_param;
    duration_param.name = "duration";
    duration_param.type = types::Type{.kind = types::Kind::I64};
    duration_param.value = 5 * x::telem::SECOND.nanoseconds();

    TestSetup setup(types::Kind::F64, "max", {duration_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0, 50.0, 30.0}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker1.output(0)->at<double>(0), 50.0);

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {5.0, 15.0}, {6 * sec, 7 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker2.output(0)->at<double>(0), 15.0);
}

TEST(MathMaxTest, ResetsWithCountInput) {
    types::Param count_param;
    count_param.name = "count";
    count_param.type = types::Type{.kind = types::Kind::I64};
    count_param.value = static_cast<int64_t>(2);

    TestSetup setup(types::Kind::I32, "max", {count_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_i32(source1, {10, 50}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    EXPECT_EQ(checker1.output(0)->at<int32_t>(0), 50);

    auto source2 = setup.make_source_node();
    write_source_i32(source2, {5, 15}, {3 * sec, 4 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    EXPECT_EQ(checker2.output(0)->at<int32_t>(0), 15);
}

TEST(MathMaxTest, ResetsWithSignal) {
    TestSetup setup(types::Kind::F64, "max", {}, true);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0, 50.0, 30.0}, {sec, 2 * sec, 3 * sec});
    auto reset1 = setup.make_reset_node();
    write_reset(reset1, {0}, {sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker1 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker1.output(0)->at<double>(0), 50.0);

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {5.0, 15.0}, {4 * sec, 5 * sec});
    auto reset2 = setup.make_reset_node();
    write_reset(reset2, {1}, {4 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker2 = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker2.output(0)->at<double>(0), 15.0);
}

TEST(MathMaxTest, SumsAlignmentFromResetSignal) {
    TestSetup setup(types::Kind::F64, "max", {}, true);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    auto data_series = x::telem::Series(std::vector<double>{10.0, 20.0, 30.0});
    data_series.alignment = x::telem::Alignment(100);
    data_series.time_range = x::telem::TimeRange(
        x::telem::Timestamp(50 * sec),
        x::telem::Timestamp(150 * sec)
    );
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::move(data_series)
    );
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{50 * sec, 100 * sec, 150 * sec}
    );
    source.mark_fresh(0);

    auto reset = setup.make_reset_node();
    auto reset_series = x::telem::Series(false);
    reset_series.alignment = x::telem::Alignment(75);
    reset_series.time_range = x::telem::TimeRange(
        x::telem::Timestamp(25 * sec),
        x::telem::Timestamp(175 * sec)
    );
    reset.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::move(reset_series)
    );
    reset.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{25 * sec}
    );
    reset.mark_fresh(0);

    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->alignment, x::telem::Alignment(175));
    EXPECT_EQ(checker.output(0)->time_range.start, x::telem::Timestamp(25 * sec));
    EXPECT_EQ(checker.output(0)->time_range.end, x::telem::Timestamp(175 * sec));
    EXPECT_EQ(checker.output_time(0)->alignment, x::telem::Alignment(175));
    EXPECT_EQ(checker.output_time(0)->time_range.start, x::telem::Timestamp(25 * sec));
    EXPECT_EQ(checker.output_time(0)->time_range.end, x::telem::Timestamp(175 * sec));
}

TEST(MathMaxTest, ExecutesBeforeResetSignalSendsData) {
    TestSetup setup(types::Kind::F64, "max", {}, true);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 50.0, 30.0}, {sec, 2 * sec, 3 * sec});
    // Note: no data written to the reset signal source.
    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 50.0);
}

TEST(MathDerivativeTest, ComputesPointwiseDerivative) {
    TestSetup setup(types::Kind::F64, "derivative");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    auto data_series = x::telem::Series(std::vector<double>{10.0, 20.0, 40.0});
    data_series.alignment = x::telem::Alignment(250);
    data_series.time_range = x::telem::TimeRange(
        x::telem::Timestamp(sec),
        x::telem::Timestamp(4 * sec)
    );
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::move(data_series)
    );
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{sec, 2 * sec, 4 * sec}
    );
    source.mark_fresh(0);
    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->size(), 3);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 0.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), 10.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(2), 10.0);
    EXPECT_EQ(checker.output(0)->alignment, x::telem::Alignment(250));
    EXPECT_EQ(checker.output(0)->time_range.start, x::telem::Timestamp(sec));
    EXPECT_EQ(checker.output(0)->time_range.end, x::telem::Timestamp(4 * sec));
    EXPECT_EQ(checker.output_time(0)->alignment, x::telem::Alignment(250));
}

TEST(MathDerivativeTest, MaintainsStateAcrossBatches) {
    TestSetup setup(types::Kind::F64, "derivative");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {0.0, 10.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {30.0}, {4 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->size(), 1);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 10.0);
}

TEST(MathDerivativeTest, FirstSampleOutputsZero) {
    TestSetup setup(types::Kind::F64, "derivative");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {5.0}, {sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 0.0);
}

TEST(MathDerivativeTest, ResetClearsState) {
    TestSetup setup(types::Kind::F64, "derivative");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source1 = setup.make_source_node();
    write_source_f64(source1, {10.0, 20.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    node->reset(ctx);

    auto source2 = setup.make_source_node();
    write_source_f64(source2, {100.0}, {10 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 0.0);
}

TEST(MathDerivativeTest, ZeroDtOutputsZero) {
    TestSetup setup(types::Kind::F64, "derivative");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {10.0, 20.0}, {sec, sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 0.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), 0.0);
}

TEST(MathDerivativeTest, NegativeDerivative) {
    TestSetup setup(types::Kind::F64, "derivative");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {100.0, 80.0, 50.0}, {sec, 2 * sec, 4 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 0.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), -20.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(2), -15.0);
}

TEST(MathDerivativeTest, I32InputOutputsFloat64) {
    TestSetup setup(types::Kind::I32, "derivative", {}, false, types::Kind::F64);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_i32(source, {0, 100, 300}, {sec, 2 * sec, 4 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->size(), 3);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 0.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), 100.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(2), 100.0);
}

TEST(MathDerivativeTest, U8InputNegativeDerivativeOutputsFloat64) {
    TestSetup setup(types::Kind::U8, "derivative", {}, false, types::Kind::F64);
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<uint8_t>{100, 80, 50}
    );
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{sec, 2 * sec, 4 * sec}
    );
    source.mark_fresh(0);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->size(), 3);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 0.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), -20.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(2), -15.0);
}

/// @brief it should give nanoseconds per second for a time input.
TEST(MathDerivativeTest, TimeInputGivesNanosecondsPerSecond) {
    TestSetup setup(types::Kind::I64, "derivative", {}, false, types::Kind::F64);
    const types::Unit ns{.dimensions = {.time = 1}, .scale = 1, .name = "ns"};
    setup.ir.nodes[0].outputs[0].type.unit = ns;
    setup.ir.nodes[1].inputs[0].type.unit = ns;
    setup.state = testutil::open_state(setup.ir);
    auto node = setup.create_node();

    constexpr int64_t start = 1'700'000'000'000'000'001;
    auto source = setup.make_source_node();
    ASSERT_EQ(source.output(0)->data_type(), x::telem::TIMESTAMP_T);
    const auto stamps = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{start, start + 1000, start + 3000},
        x::telem::TIMESTAMP_T
    );
    source.output(0) = stamps;
    source.output_time(0) = stamps;
    source.mark_fresh(0);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    ASSERT_EQ(checker.output(0)->size(), 3);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 0.0);
    EXPECT_NEAR(checker.output(0)->at<double>(1), 1e9, 0.01);
    EXPECT_NEAR(checker.output(0)->at<double>(2), 1e9, 0.01);

    source.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{start + 2000},
        x::telem::TIMESTAMP_T
    );
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{start + 4000},
        x::telem::TIMESTAMP_T
    );
    source.mark_fresh(0);
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(checker.output(0)->size(), 1);
    EXPECT_NEAR(checker.output(0)->at<double>(0), -1e9, 0.01);
}

template<typename T>
class MathDerivativeWideTest : public testing::Test {};

using WideInts = testing::Types<int64_t, uint64_t>;
TYPED_TEST_SUITE(MathDerivativeWideTest, WideInts);

/// @brief it should subtract inputs that span the full range of the type.
TYPED_TEST(MathDerivativeWideTest, SubtractsTheFullRangeOfTheType) {
    constexpr auto kind = std::is_signed_v<TypeParam> ? types::Kind::I64
                                                      : types::Kind::U64;
    TestSetup setup(kind, "derivative", {}, false, types::Kind::F64);
    auto node = setup.create_node();
    constexpr auto min = std::numeric_limits<TypeParam>::min();
    constexpr auto max = std::numeric_limits<TypeParam>::max();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<TypeParam>{min, max, max - 1, min}
    );
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{sec, 2 * sec, 3 * sec, 4 * sec}
    );
    source.mark_fresh(0);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    ASSERT_EQ(checker.output(0)->size(), 4);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), 0x1p64);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(2), -1.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(3), -0x1p64);
}

TEST(MathAvgTest, HandlesEmptyInput) {
    TestSetup setup(types::Kind::F64, "avg");
    auto node = setup.create_node();

    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_FALSE(changed);
}

TEST(MathMinTest, HandlesEmptyInput) {
    TestSetup setup(types::Kind::I32, "min");
    auto node = setup.create_node();

    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_FALSE(changed);
}

TEST(MathMaxTest, HandlesEmptyInput) {
    TestSetup setup(types::Kind::F64, "max");
    auto node = setup.create_node();

    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_FALSE(changed);
}

TEST(MathAvgTest, WorksWithI32) {
    TestSetup setup(types::Kind::I32, "avg");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_i32(source, {10, 20, 30}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 20);
}

/// @brief it should not drift on a running integer average.
TEST(MathAvgTest, DoesNotDriftOnARunningIntegerAverage) {
    TestSetup setup(types::Kind::I32, "avg");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    for (int32_t i = 1; i <= 100; i++) {
        auto source = setup.make_source_node();
        write_source_i32(source, {i}, {i * sec});
        ASSERT_NIL(node->next(ctx));
    }

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 50);
}

/// @brief it should clear the running sum when the count resets.
TEST(MathAvgTest, ClearsTheRunningSumAfterACountReset) {
    types::Param count_param;
    count_param.name = "count";
    count_param.type = types::Type{.kind = types::Kind::I64};
    count_param.value = static_cast<int64_t>(3);

    TestSetup setup(types::Kind::I32, "avg", {count_param});
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    const std::vector<int32_t> values{5, 5, 5, 1, 2, 3};
    for (size_t i = 0; i < values.size(); i++) {
        auto source = setup.make_source_node();
        write_source_i32(source, {values[i]}, {static_cast<int64_t>(i + 1) * sec});
        ASSERT_NIL(node->next(ctx));
    }

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 2);
}

/// @brief it should clear the running sum when the node resets.
TEST(MathAvgTest, ClearsTheRunningSumAfterANodeReset) {
    TestSetup setup(types::Kind::I32, "avg");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    auto first = setup.make_source_node();
    write_source_i32(first, {5, 5, 5}, {sec, 2 * sec, 3 * sec});
    ASSERT_NIL(node->next(ctx));

    node->reset(ctx);

    for (int32_t i = 1; i <= 3; i++) {
        auto source = setup.make_source_node();
        write_source_i32(source, {i}, {(i + 3) * sec});
        ASSERT_NIL(node->next(ctx));
    }

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 2);
}

/// @brief it should average 64-bit integers exactly, as the Core does.
TEST(MathAvgTest, AveragesLargeIntegersExactly) {
    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    constexpr int64_t odd = (int64_t{1} << 53) + 1;
    constexpr auto i64_max = std::numeric_limits<int64_t>::max();
    constexpr auto i64_min = std::numeric_limits<int64_t>::min();
    constexpr auto u64_max = std::numeric_limits<uint64_t>::max();

    const auto avg_i64 = [&](const std::vector<int64_t> &values) {
        TestSetup setup(types::Kind::I64, "avg");
        auto node = setup.create_node();
        auto source = setup.make_source_node();
        source.output(0) = x::mem::make_local_shared<x::telem::Series>(values);
        source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
            std::vector<int64_t>(values.size(), sec)
        );
        source.mark_fresh(0);
        EXPECT_NIL(node->next(ctx));
        return setup.make_target_node().output(0)->at<int64_t>(0);
    };
    EXPECT_EQ(avg_i64({odd}), odd);
    EXPECT_EQ(avg_i64({i64_max, i64_max}), i64_max);
    EXPECT_EQ(avg_i64({i64_min, i64_min}), i64_min);
    EXPECT_EQ(avg_i64({i64_min, i64_min + 1}), i64_min + 1);
    EXPECT_EQ(avg_i64({-odd, -1}), -(int64_t{1} << 52) - 1);

    TestSetup setup(types::Kind::U64, "avg");
    auto node = setup.create_node();
    for (int64_t i = 1; i <= 3; i++) {
        auto source = setup.make_source_node();
        source.output(0) = x::mem::make_local_shared<x::telem::Series>(
            std::vector<uint64_t>{u64_max}
        );
        source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
            std::vector<int64_t>{i * sec}
        );
        source.mark_fresh(0);
        ASSERT_NIL(node->next(ctx));
    }
    EXPECT_EQ(setup.make_target_node().output(0)->at<uint64_t>(0), u64_max);
}

/// @brief it should drop the old minimum when the node resets.
TEST(MathMinTest, DropsTheOldMinimumAfterANodeReset) {
    TestSetup setup(types::Kind::I32, "min");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    auto source1 = setup.make_source_node();
    write_source_i32(source1, {1, 2}, {sec, 2 * sec});
    ASSERT_NIL(node->next(ctx));

    node->reset(ctx);

    auto source2 = setup.make_source_node();
    write_source_i32(source2, {50}, {3 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 50);
}

/// @brief it should drop the old maximum when the node resets.
TEST(MathMaxTest, DropsTheOldMaximumAfterANodeReset) {
    TestSetup setup(types::Kind::I32, "max");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    auto source1 = setup.make_source_node();
    write_source_i32(source1, {90, 80}, {sec, 2 * sec});
    ASSERT_NIL(node->next(ctx));

    node->reset(ctx);

    auto source2 = setup.make_source_node();
    write_source_i32(source2, {3}, {3 * sec});
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 3);
}

TEST(MathMaxTest, WorksWithI32) {
    TestSetup setup(types::Kind::I32, "max");
    auto node = setup.create_node();

    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_i32(source, {10, 50, 30}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));

    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 50);
}

TEST(MathModuleTest, HandlesArithmeticTypes) {
    Module module;
    EXPECT_TRUE(module.handles("add"));
    EXPECT_TRUE(module.handles("subtract"));
    EXPECT_TRUE(module.handles("multiply"));
    EXPECT_TRUE(module.handles("divide"));
    EXPECT_TRUE(module.handles("mod"));
    EXPECT_TRUE(module.handles("neg"));
}

/// BinaryTestSetup builds an IR with two source nodes (lhs, rhs) wired into
/// a target binary-operation node.
struct BinaryTestSetup {
    ir::IR ir;
    std::shared_ptr<runtime::state::State> state;

    BinaryTestSetup(types::Kind kind, const std::string &node_type):
        ir(build_ir(kind, node_type)), state(testutil::open_state(ir)) {}

    [[nodiscard]] runtime::state::Node make_target_node() const {
        return ASSERT_NIL_P(this->state->node("target"));
    }

    /// @returns the node that the math module creates for the target of the program.
    std::unique_ptr<runtime::node::Node> create_node(const bool sample_time = false) {
        Module module(sample_time);
        return ASSERT_NIL_P(module.create(
            runtime::node::Config(this->ir, this->ir.nodes[2], this->make_target_node())
        ));
    }

    [[nodiscard]] runtime::state::Node make_lhs_node() const {
        return ASSERT_NIL_P(this->state->node("lhs"));
    }

    [[nodiscard]] runtime::state::Node make_rhs_node() const {
        return ASSERT_NIL_P(this->state->node("rhs"));
    }

private:
    static ir::IR build_ir(types::Kind kind, const std::string &node_type) {
        types::Param lhs_output;
        lhs_output.name = ir::default_output_param;
        lhs_output.type = types::Type{.kind = kind};

        ir::Node lhs_node;
        lhs_node.key = "lhs";
        lhs_node.type = "producer";
        lhs_node.outputs.push_back(lhs_output);

        types::Param rhs_output;
        rhs_output.name = ir::default_output_param;
        rhs_output.type = types::Type{.kind = kind};

        ir::Node rhs_node;
        rhs_node.key = "rhs";
        rhs_node.type = "producer";
        rhs_node.outputs.push_back(rhs_output);

        types::Param target_lhs;
        target_lhs.name = ir::lhs_input_param;
        target_lhs.type = types::Type{.kind = kind};

        types::Param target_rhs;
        target_rhs.name = ir::rhs_input_param;
        target_rhs.type = types::Type{.kind = kind};

        types::Param target_output;
        target_output.name = ir::default_output_param;
        target_output.type = types::Type{.kind = kind};

        ir::Node target_node;
        target_node.key = "target";
        target_node.type = node_type;
        target_node.inputs.push_back(target_lhs);
        target_node.inputs.push_back(target_rhs);
        target_node.outputs.push_back(target_output);

        ir::Edge lhs_edge;
        lhs_edge.source = ir::Handle("lhs", ir::default_output_param);
        lhs_edge.target = ir::Handle("target", ir::lhs_input_param);

        ir::Edge rhs_edge;
        rhs_edge.source = ir::Handle("rhs", ir::default_output_param);
        rhs_edge.target = ir::Handle("target", ir::rhs_input_param);

        ir::Function fn;
        fn.key = "test";

        ir::IR ir;
        ir.nodes.push_back(lhs_node);
        ir.nodes.push_back(rhs_node);
        ir.nodes.push_back(target_node);
        ir.edges.push_back(lhs_edge);
        ir.edges.push_back(rhs_edge);
        ir.functions.push_back(fn);
        return ir;
    }
};

void write_lhs_f64(
    runtime::state::Node &lhs,
    const std::vector<double> &data,
    const std::vector<int64_t> &timestamps
) {
    lhs.output(0) = x::mem::make_local_shared<x::telem::Series>(data);
    lhs.output_time(0) = x::mem::make_local_shared<x::telem::Series>(timestamps);
    lhs.mark_fresh(0);
}

void write_rhs_f64(
    runtime::state::Node &rhs,
    const std::vector<double> &data,
    const std::vector<int64_t> &timestamps
) {
    rhs.output(0) = x::mem::make_local_shared<x::telem::Series>(data);
    rhs.output_time(0) = x::mem::make_local_shared<x::telem::Series>(timestamps);
    rhs.mark_fresh(0);
}

void write_lhs_i32(
    runtime::state::Node &lhs,
    const std::vector<int32_t> &data,
    const std::vector<int64_t> &timestamps
) {
    lhs.output(0) = x::mem::make_local_shared<x::telem::Series>(data);
    lhs.output_time(0) = x::mem::make_local_shared<x::telem::Series>(timestamps);
    lhs.mark_fresh(0);
}

void write_rhs_i32(
    runtime::state::Node &rhs,
    const std::vector<int32_t> &data,
    const std::vector<int64_t> &timestamps
) {
    rhs.output(0) = x::mem::make_local_shared<x::telem::Series>(data);
    rhs.output_time(0) = x::mem::make_local_shared<x::telem::Series>(timestamps);
    rhs.mark_fresh(0);
}

// ───────────────── Add ─────────────────

TEST(MathAddTest, AddsF64ElementWise) {
    BinaryTestSetup setup(types::Kind::F64, "add");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_f64(lhs, {1.5, 2.5, 3.5}, {sec, 2 * sec, 3 * sec});
    write_rhs_f64(rhs, {0.5, 1.5, 2.5}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    bool changed = false;
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->size(), 3);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 2.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), 4.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(2), 6.0);
}

TEST(MathAddTest, AddsI32ElementWise) {
    BinaryTestSetup setup(types::Kind::I32, "add");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_i32(lhs, {10, 20, 30}, {sec, 2 * sec, 3 * sec});
    write_rhs_i32(rhs, {1, 2, 3}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 11);
    EXPECT_EQ(checker.output(0)->at<int32_t>(1), 22);
    EXPECT_EQ(checker.output(0)->at<int32_t>(2), 33);
}

// ───────────────── Subtract ─────────────────

TEST(MathSubtractTest, SubtractsF64ElementWise) {
    BinaryTestSetup setup(types::Kind::F64, "subtract");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_f64(lhs, {10.0, 20.0, 30.0}, {sec, 2 * sec, 3 * sec});
    write_rhs_f64(rhs, {3.0, 5.0, 7.0}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 7.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), 15.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(2), 23.0);
}

TEST(MathSubtractTest, SubtractsI32ElementWise) {
    BinaryTestSetup setup(types::Kind::I32, "subtract");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_i32(lhs, {100, 200, 300}, {sec, 2 * sec, 3 * sec});
    write_rhs_i32(rhs, {25, 50, 75}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 75);
    EXPECT_EQ(checker.output(0)->at<int32_t>(1), 150);
    EXPECT_EQ(checker.output(0)->at<int32_t>(2), 225);
}

// ───────────────── Multiply ─────────────────

TEST(MathMultiplyTest, MultipliesF64ElementWise) {
    BinaryTestSetup setup(types::Kind::F64, "multiply");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_f64(lhs, {2.5, 3.0}, {sec, 2 * sec});
    write_rhs_f64(rhs, {4.0, 5.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 10.0);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), 15.0);
}

TEST(MathMultiplyTest, MultipliesI32ElementWise) {
    BinaryTestSetup setup(types::Kind::I32, "multiply");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_i32(lhs, {4, 5}, {sec, 2 * sec});
    write_rhs_i32(rhs, {5, 6}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 20);
    EXPECT_EQ(checker.output(0)->at<int32_t>(1), 30);
}

// ───────────────── Divide ─────────────────

TEST(MathDivideTest, DividesF64ElementWise) {
    BinaryTestSetup setup(types::Kind::F64, "divide");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_f64(lhs, {10.0, 21.0}, {sec, 2 * sec});
    write_rhs_f64(rhs, {4.0, 7.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 2.5);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), 3.0);
}

TEST(MathDivideTest, DividesI32ElementWise) {
    BinaryTestSetup setup(types::Kind::I32, "divide");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_i32(lhs, {20, 100}, {sec, 2 * sec});
    write_rhs_i32(rhs, {4, 10}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 5);
    EXPECT_EQ(checker.output(0)->at<int32_t>(1), 10);
}

// ───────────────── Mod ─────────────────

TEST(MathModTest, ModsF64ElementWise) {
    BinaryTestSetup setup(types::Kind::F64, "mod");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_f64(lhs, {10.5, 20.5}, {sec, 2 * sec});
    write_rhs_f64(rhs, {3.0, 6.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_NEAR(checker.output(0)->at<double>(0), 1.5, 1e-9);
    EXPECT_NEAR(checker.output(0)->at<double>(1), 2.5, 1e-9);
}

TEST(MathModTest, ModsI32ElementWise) {
    BinaryTestSetup setup(types::Kind::I32, "mod");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_i32(lhs, {10, 15, 23}, {sec, 2 * sec, 3 * sec});
    write_rhs_i32(rhs, {3, 4, 5}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), 1);
    EXPECT_EQ(checker.output(0)->at<int32_t>(1), 3);
    EXPECT_EQ(checker.output(0)->at<int32_t>(2), 3);
}

/// @brief it should report an error and emit nothing when an integer divisor is zero.
TEST(MathDivideTest, ReportsAZeroIntegerDivisor) {
    for (const auto *node_type: {"divide", "mod"}) {
        SCOPED_TRACE(node_type);
        BinaryTestSetup setup(types::Kind::I32, node_type);
        auto node = setup.create_node();
        const auto sec = x::telem::SECOND.nanoseconds();
        auto lhs = setup.make_lhs_node();
        auto rhs = setup.make_rhs_node();
        write_lhs_i32(lhs, {20, 100}, {sec, 2 * sec});
        write_rhs_i32(rhs, {4, 0}, {sec, 2 * sec});
        std::vector<x::errors::Error> errors;
        bool changed = false;
        runtime::node::Context ctx{
            .cycle =
                {.elapsed = x::telem::TimeSpan(0),
                 .reason = runtime::node::RunReason::TimerTick},
            .mark_changed = [&](size_t) { changed = true; },
            .report_error = [&](const x::errors::Error &e) { errors.push_back(e); },
        };
        ASSERT_NIL(node->next(ctx));
        ASSERT_EQ(errors.size(), 1);
        ASSERT_MATCHES(errors[0], runtime::errors::DIVIDE_BY_ZERO);
        EXPECT_FALSE(changed);
    }
}

template<typename T>
void expect_min_by_negative_one(const types::Kind kind) {
    for (const auto &[node_type, expected]:
         {std::pair{"divide", std::numeric_limits<T>::min()}, std::pair{"mod", T{0}}}) {
        SCOPED_TRACE(node_type);
        BinaryTestSetup setup(kind, node_type);
        auto node = setup.create_node();
        const std::vector<int64_t> ts{x::telem::SECOND.nanoseconds()};
        auto lhs = setup.make_lhs_node();
        auto rhs = setup.make_rhs_node();
        lhs.output(0) = x::mem::make_local_shared<x::telem::Series>(
            std::vector<T>{std::numeric_limits<T>::min()}
        );
        lhs.output_time(0) = x::mem::make_local_shared<x::telem::Series>(ts);
        lhs.mark_fresh(0);
        rhs.output(0) = x::mem::make_local_shared<x::telem::Series>(std::vector<T>{-1});
        rhs.output_time(0) = x::mem::make_local_shared<x::telem::Series>(ts);
        rhs.mark_fresh(0);
        auto ctx = make_context();
        ASSERT_NIL(node->next(ctx));
        EXPECT_EQ(setup.make_target_node().output(0)->at<T>(0), expected);
    }
}

/// @brief it should wrap the minimum signed integer divided by -1 and give a zero mod.
TEST(MathDivideTest, WrapsSignedMinimumByNegativeOne) {
    expect_min_by_negative_one<int32_t>(types::Kind::I32);
    expect_min_by_negative_one<int64_t>(types::Kind::I64);
}

// ───────────────── Neg ─────────────────

TEST(MathNegTest, NegatesF64ElementWise) {
    TestSetup setup(types::Kind::F64, "neg");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {1.5, -2.5, 3.5}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    bool changed = false;
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->size(), 3);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), -1.5);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(1), 2.5);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(2), -3.5);
}

TEST(MathNegTest, NegatesI32ElementWise) {
    TestSetup setup(types::Kind::I32, "neg");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_i32(source, {10, -20, 30}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->at<int32_t>(0), -10);
    EXPECT_EQ(checker.output(0)->at<int32_t>(1), 20);
    EXPECT_EQ(checker.output(0)->at<int32_t>(2), -30);
}

// ───────────────── Edge Cases ─────────────────

TEST(MathArithmeticTest, HandlesMismatchedSeriesLengths) {
    BinaryTestSetup setup(types::Kind::F64, "add");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_f64(
        lhs,
        {1.0, 2.0, 3.0, 4.0, 5.0},
        {sec, 2 * sec, 3 * sec, 4 * sec, 5 * sec}
    );
    write_rhs_f64(rhs, {10.0, 20.0}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->size(), 5);
    EXPECT_EQ(checker.output_time(0)->size(), 5);
}

/// @brief builds an add node whose rhs is a configured literal. With literal_lhs
/// the lhs is a literal too, so the node has no input carrying time.
ir::IR build_literal_ir(const bool literal_lhs) {
    types::Param lhs;
    lhs.name = ir::lhs_input_param;
    lhs.type = types::Type{.kind = types::Kind::F64};
    if (literal_lhs) lhs.value = 5.0;

    types::Param rhs;
    rhs.name = ir::rhs_input_param;
    rhs.type = types::Type{.kind = types::Kind::F64};
    rhs.value = 1.0;

    types::Param out;
    out.name = ir::default_output_param;
    out.type = types::Type{.kind = types::Kind::F64};

    ir::Node target;
    target.key = "target";
    target.type = "add";
    target.inputs.push_back(lhs);
    target.inputs.push_back(rhs);
    target.outputs.push_back(out);

    ir::IR prog;
    if (!literal_lhs) {
        types::Param src_out;
        src_out.name = ir::default_output_param;
        src_out.type = types::Type{.kind = types::Kind::F64};
        ir::Node src;
        src.key = "lhs";
        src.type = "producer";
        src.outputs.push_back(src_out);
        prog.nodes.push_back(src);
    }
    prog.nodes.push_back(target);
    if (!literal_lhs)
        prog.edges.emplace_back(
            ir::Handle("lhs", ir::default_output_param),
            ir::Handle("target", ir::lhs_input_param)
        );
    return prog;
}

TEST(MathArithmeticTest, TakesTimeFromTheEdgeFedInputNotTheLiteral) {
    const auto prog = build_literal_ir(false);
    const auto state = testutil::open_state(prog);
    Module module;
    auto target = ASSERT_NIL_P(state->node("target"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(prog, prog.nodes[1], std::move(target)))
    );
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = ASSERT_NIL_P(state->node("lhs"));
    write_lhs_f64(lhs, {1.0}, {777 * sec});
    auto ctx = make_context();
    ctx.cycle.now = x::telem::Timestamp(1234 * sec);
    ASSERT_NIL(node->next(ctx));
    auto checker = ASSERT_NIL_P(state->node("target"));
    ASSERT_EQ(checker.output_time(0)->size(), 1);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 777 * sec);
}

TEST(MathArithmeticTest, StampsTheCycleWhenEveryInputIsALiteral) {
    const auto prog = build_literal_ir(true);
    const auto state = testutil::open_state(prog);
    Module module;
    auto target = ASSERT_NIL_P(state->node("target"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(prog, prog.nodes[0], std::move(target)))
    );
    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    ctx.cycle.now = x::telem::Timestamp(1234 * sec);
    ASSERT_NIL(node->next(ctx));
    auto checker = ASSERT_NIL_P(state->node("target"));
    ASSERT_EQ(checker.output_time(0)->size(), 1);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 1234 * sec);
}

/// @brief builds a single-input node of node_type whose input is a configured
/// literal, so the node has no input carrying time.
ir::IR build_literal_input_ir(const std::string &node_type) {
    types::Param input;
    input.name = ir::default_input_param;
    input.type = types::Type{.kind = types::Kind::F64};
    input.value = 5.0;

    types::Param out;
    out.name = ir::default_output_param;
    out.type = types::Type{.kind = types::Kind::F64};

    ir::Node target;
    target.key = "target";
    target.type = node_type;
    target.inputs.push_back(input);
    target.outputs.push_back(out);

    ir::IR prog;
    prog.nodes.push_back(target);
    return prog;
}

class MathLiteralInputTest : public testing::TestWithParam<std::string> {};

TEST_P(MathLiteralInputTest, StampsTheCycleWhenTheInputIsALiteral) {
    const auto prog = build_literal_input_ir(GetParam());
    const auto state = testutil::open_state(prog);
    Module module;
    auto target = ASSERT_NIL_P(state->node("target"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(prog, prog.nodes[0], std::move(target)))
    );
    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    ctx.cycle.now = x::telem::Timestamp(1234 * sec);
    ASSERT_NIL(node->next(ctx));
    auto checker = ASSERT_NIL_P(state->node("target"));
    ASSERT_EQ(checker.output_time(0)->size(), 1);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 1234 * sec);
}

INSTANTIATE_TEST_SUITE_P(
    Nodes,
    MathLiteralInputTest,
    testing::Values("avg", "min", "max", "derivative", "neg")
);

TEST(MathArithmeticTest, TakesTimeFromTheLongerInput) {
    BinaryTestSetup setup(types::Kind::F64, "add");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_f64(lhs, {1.0}, {99 * sec});
    write_rhs_f64(rhs, {10.0, 20.0, 30.0}, {7 * sec, 8 * sec, 9 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->size(), 3);
    ASSERT_EQ(checker.output_time(0)->size(), 3);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 7 * sec);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(2), 9 * sec);
}

TEST(MathArithmeticTest, KeepsLhsTimeWhenLengthsMatch) {
    BinaryTestSetup setup(types::Kind::F64, "add");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_f64(lhs, {1.0, 2.0}, {sec, 2 * sec});
    write_rhs_f64(rhs, {10.0, 20.0}, {7 * sec, 8 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    ASSERT_EQ(checker.output_time(0)->size(), 2);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), sec);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(1), 2 * sec);
}

TEST(MathArithmeticTest, NoChangeWhenInputsNotRefreshed) {
    BinaryTestSetup setup(types::Kind::F64, "add");
    auto node = setup.create_node();
    auto ctx = make_context();
    bool changed = false;
    ctx.mark_changed = [&](size_t) { changed = true; };
    ASSERT_NIL(node->next(ctx));
    EXPECT_FALSE(changed);
}

TEST(MathArithmeticTest, PropagatesAlignmentFromBothInputs) {
    BinaryTestSetup setup(types::Kind::F64, "add");
    auto node = setup.create_node();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    auto lhs_data = x::mem::make_local_shared<x::telem::Series>(
        std::vector<double>{10.0, 20.0}
    );
    lhs_data->alignment = x::telem::Alignment(100);
    lhs_data->time_range = x::telem::TimeRange(10000, 30000);
    lhs.output(0) = lhs_data;
    lhs.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{10000, 20000}
    );
    lhs.mark_fresh(0);
    auto rhs_data = x::mem::make_local_shared<x::telem::Series>(
        std::vector<double>{5.0, 10.0}
    );
    rhs_data->alignment = x::telem::Alignment(50);
    rhs_data->time_range = x::telem::TimeRange(5000, 25000);
    rhs.output(0) = rhs_data;
    rhs.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{5000, 15000}
    );
    rhs.mark_fresh(0);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->alignment, x::telem::Alignment(150));
    EXPECT_EQ(checker.output(0)->time_range.start, x::telem::Timestamp(5000));
    EXPECT_EQ(checker.output(0)->time_range.end, x::telem::Timestamp(30000));
    EXPECT_EQ(checker.output_time(0)->alignment, x::telem::Alignment(150));
}

TEST(MathArithmeticTest, DoesNotMutateTheInputTimeSeries) {
    BinaryTestSetup setup(types::Kind::F64, "add");
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto lhs = setup.make_lhs_node();
    auto rhs = setup.make_rhs_node();
    write_lhs_f64(lhs, {1.0, 2.0}, {sec, 2 * sec});
    write_rhs_f64(rhs, {10.0, 20.0}, {sec, 2 * sec});
    lhs.output(0)->alignment = x::telem::Alignment(100);
    rhs.output(0)->alignment = x::telem::Alignment(50);
    lhs.output_time(0)->alignment = x::telem::Alignment(100);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output_time(0)->alignment, x::telem::Alignment(150));
    auto lhs_checker = setup.make_lhs_node();
    EXPECT_EQ(lhs_checker.output_time(0)->alignment, x::telem::Alignment(100));
}

TEST(MathArithmeticTest, NegPropagatesAlignmentFromInput) {
    TestSetup setup(types::Kind::F64, "neg");
    auto node = setup.create_node();
    auto source = setup.make_source_node();
    auto src_data = x::mem::make_local_shared<x::telem::Series>(
        std::vector<double>{10.0, 20.0}
    );
    src_data->alignment = x::telem::Alignment(200);
    src_data->time_range = x::telem::TimeRange(100000, 300000);
    source.output(0) = src_data;
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{100000, 200000}
    );
    source.mark_fresh(0);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output(0)->alignment, x::telem::Alignment(200));
    EXPECT_EQ(checker.output(0)->time_range.start, x::telem::Timestamp(100000));
    EXPECT_EQ(checker.output(0)->time_range.end, x::telem::Timestamp(300000));
}

// ───────────────── MultiFactory Qualified Routing ─────────────────

TEST(MathModuleTest, CreatesAddWithQualifiedTypeViaMultiFactory) {
    BinaryTestSetup setup(types::Kind::F64, "add");
    auto ir_node = setup.ir.nodes[2];
    ir_node.type = "math.add";
    auto module = std::make_shared<Module>();
    runtime::node::MultiFactory multi({module});
    auto node = ASSERT_NIL_P(
        multi.create(runtime::node::Config(setup.ir, ir_node, setup.make_target_node()))
    );
    ASSERT_NE(node, nullptr);
}

TEST(MathModuleTest, CreatesNegWithQualifiedTypeViaMultiFactory) {
    TestSetup setup(types::Kind::F64, "neg");
    auto ir_node = setup.ir.nodes[1];
    ir_node.type = "math.neg";
    auto module = std::make_shared<Module>();
    runtime::node::MultiFactory multi({module});
    auto node = ASSERT_NIL_P(
        multi.create(runtime::node::Config(setup.ir, ir_node, setup.make_target_node()))
    );
    ASSERT_NE(node, nullptr);
}

TEST(MathModuleTest, CreatesNodeWithQualifiedTypeViaMultiFactory) {
    TestSetup setup(types::Kind::F64, "avg");
    auto ir_node = setup.ir.nodes[1];
    ir_node.type = "math.avg";

    auto module = std::make_shared<Module>();
    runtime::node::MultiFactory multi({module});
    auto node = ASSERT_NIL_P(
        multi.create(runtime::node::Config(setup.ir, ir_node, setup.make_target_node()))
    );
    ASSERT_NE(node, nullptr);
}

TEST(MathModuleTest, CreatesDerivativeWithQualifiedTypeViaMultiFactory) {
    TestSetup setup(types::Kind::F64, "derivative", {}, false, types::Kind::F64);
    auto ir_node = setup.ir.nodes[1];
    ir_node.type = "math.derivative";

    auto module = std::make_shared<Module>();
    runtime::node::MultiFactory multi({module});
    auto node = ASSERT_NIL_P(
        multi.create(runtime::node::Config(setup.ir, ir_node, setup.make_target_node()))
    );
    ASSERT_NE(node, nullptr);
}

/// @brief it should create the deprecated bare avg through a MultiFactory.
TEST(MathModuleTest, CreatesNodeWithBareTypeViaMultiFactory) {
    TestSetup setup(types::Kind::F64, "avg");
    auto ir_node = setup.ir.nodes[1];
    ir_node.type = "avg";
    auto module = std::make_shared<Module>();
    runtime::node::MultiFactory multi({module});
    auto node = ASSERT_NIL_P(
        multi.create(runtime::node::Config(setup.ir, ir_node, setup.make_target_node()))
    );
    ASSERT_NE(node, nullptr);
}

/// @brief A node missing its input param must fail at construction, not throw at
/// runtime.
TEST(MathConstructionTest, ErrorsWhenInputMissing) {
    for (const auto *node_type: {"avg", "min", "max", "derivative", "neg", "add"}) {
        SCOPED_TRACE(node_type);
        const auto f = testutil::fixture_of(
            testutil::make_node(
                "math",
                node_type,
                {},
                {testutil::param(ir::default_output_param, types::Kind::F32)}
            )
        );
        Module module;
        ASSERT_OCCURRED_AS_P(module.create(f.make_config()), x::errors::NOT_FOUND);
    }
}

/// @brief it should raise an integer to a power.
TEST(MathIntPowTest, RaisesToAPower) {
    EXPECT_EQ(int_pow<int32_t>(2, 10), 1024);
    EXPECT_EQ(int_pow<int32_t>(-3, 3), -27);
    EXPECT_EQ(int_pow<uint8_t>(3, 5), 243);
    EXPECT_EQ(int_pow<int8_t>(-3, 3), -27);
    EXPECT_EQ(int_pow<int64_t>(7, 0), 1);
}

/// @brief it should truncate a power with a negative exponent toward zero.
TEST(MathIntPowTest, TruncatesANegativeExponent) {
    EXPECT_EQ(int_pow<int32_t>(2, -1), 0);
    EXPECT_EQ(int_pow<int32_t>(-3, -2), 0);
    EXPECT_EQ(int_pow<int8_t>(5, -1), 0);
    EXPECT_EQ(int_pow<int64_t>(0, -1), 0);
    EXPECT_EQ(int_pow<int32_t>(1, -5), 1);
    EXPECT_EQ(int_pow<int16_t>(-1, -3), -1);
    EXPECT_EQ(int_pow<int64_t>(-1, -2), 1);
}

/// @brief it should finish at once for an exponent near the maximum of its type.
TEST(MathIntPowTest, HandlesALargeExponent) {
    EXPECT_EQ(int_pow<uint64_t>(1, std::numeric_limits<uint64_t>::max()), 1);
    EXPECT_EQ(int_pow<int64_t>(-1, std::numeric_limits<int64_t>::max()), -1);
    EXPECT_EQ(int_pow<uint32_t>(2, std::numeric_limits<uint32_t>::max()), 0);
}

// The MovingAvg specs use the input and output vectors of the Go specs.
namespace {
types::Param window_param(const std::string &name, const int64_t value) {
    types::Param p;
    p.name = name;
    p.type = types::Type{.kind = types::Kind::I64};
    p.value = value;
    return p;
}

void expect_avg(TestSetup &setup, const std::vector<double> &want) {
    auto checker = setup.make_target_node();
    ASSERT_EQ(checker.output(0)->size(), want.size());
    for (size_t i = 0; i < want.size(); i++) {
        const auto got = checker.output(0)->at<double>(static_cast<int>(i));
        if (std::isnan(want[i]))
            EXPECT_TRUE(std::isnan(got)) << "sample " << i << " is " << got;
        else if (std::isinf(want[i]))
            EXPECT_EQ(got, want[i]) << "sample " << i;
        else
            EXPECT_NEAR(got, want[i], 1e-9) << "sample " << i;
    }
}
}

/// @brief it should average the last count samples across batches.
TEST(MathMovingAvgTest, AveragesTheLastCountSamplesAcrossBatches) {
    TestSetup setup(
        types::Kind::F64,
        "moving_avg",
        {window_param("count", 3)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {1, 2, 3, 4}, {sec, 2 * sec, 3 * sec, 4 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_avg(setup, {1, 1.5, 2, 3});
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(3), 4 * sec);
    write_source_f64(source, {10}, {5 * sec});
    ASSERT_NIL(node->next(ctx));
    expect_avg(setup, {17.0 / 3});
}

/// @brief it should average the samples in the last duration with uneven stamps.
TEST(MathMovingAvgTest, AveragesTheSamplesInTheLastDuration) {
    const auto sec = x::telem::SECOND.nanoseconds();
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    TestSetup setup(
        types::Kind::F64,
        "moving_avg",
        {window_param("duration", 2 * sec)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    auto source = setup.make_source_node();
    write_source_f64(
        source,
        {1, 2, 3, 4, 5},
        {sec, 1500 * ms, 3 * sec, 3200 * ms, 6 * sec}
    );
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_avg(setup, {1, 1.5, 2.5, 3, 5});
}

/// @brief it should give f64 for an integer input.
TEST(MathMovingAvgTest, GivesF64ForAnIntegerInput) {
    TestSetup setup(
        types::Kind::I32,
        "moving_avg",
        {window_param("count", 2)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_i32(source, {1, 2, 4}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_avg(setup, {1, 1.5, 3});
}

/// @brief it should give NaN while a NaN is in the window.
TEST(MathMovingAvgTest, GivesNaNWhileANaNIsInTheWindow) {
    TestSetup setup(
        types::Kind::F64,
        "moving_avg",
        {window_param("count", 2)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    const auto nan = std::numeric_limits<double>::quiet_NaN();
    auto source = setup.make_source_node();
    write_source_f64(source, {1, nan, 3, 5}, {sec, 2 * sec, 3 * sec, 4 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_avg(setup, {1, nan, nan, 4});
}

/// @brief it should give infinity while an infinity is in the window.
TEST(MathMovingAvgTest, GivesInfinityWhileAnInfinityIsInTheWindow) {
    TestSetup setup(
        types::Kind::F64,
        "moving_avg",
        {window_param("count", 2)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    const auto inf = std::numeric_limits<double>::infinity();
    const auto nan = std::numeric_limits<double>::quiet_NaN();
    auto source = setup.make_source_node();
    write_source_f64(
        source,
        {inf, 1, -inf, inf, 2, 4},
        {sec, 2 * sec, 3 * sec, 4 * sec, 5 * sec, 6 * sec}
    );
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_avg(setup, {inf, inf, -inf, nan, inf, 3});
}

/// @brief it should not drift over many samples.
TEST(MathMovingAvgTest, DoesNotDriftOverManySamples) {
    TestSetup setup(
        types::Kind::F64,
        "moving_avg",
        {window_param("count", 4)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    std::vector<double> values(100000);
    for (size_t i = 0; i < values.size(); i++)
        values[i] = i % 100 == 0 ? 1e15 : 1e9 + static_cast<double>(i % 7) * 0.1;
    for (const double v: {1.0, 2.0, 3.0, 4.0})
        values.push_back(v);
    std::vector<int64_t> stamps(values.size());
    for (size_t i = 0; i < stamps.size(); i++)
        stamps[i] = static_cast<int64_t>(i + 1);
    auto source = setup.make_source_node();
    write_source_f64(source, values, stamps);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto checker = setup.make_target_node();
    EXPECT_NEAR(checker.output(0)->at<double>(-1), 2.5, 1e-9);
}

/// @brief it should empty the window on a reset.
TEST(MathMovingAvgTest, EmptiesTheWindowOnAReset) {
    TestSetup setup(
        types::Kind::F64,
        "moving_avg",
        {window_param("count", 3)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {1, 2, 3}, {sec, 2 * sec, 3 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    node->reset(ctx);
    write_source_f64(source, {10}, {4 * sec});
    ASSERT_NIL(node->next(ctx));
    expect_avg(setup, {10});
}

/// @brief it should refuse a window that is not exactly one of count or duration.
TEST(MathMovingAvgTest, RefusesAWindowThatIsNotExactlyOneOfCountOrDuration) {
    const std::vector<std::vector<types::Param>> cases = {
        {},
        {window_param("count", 3),
         window_param("duration", x::telem::SECOND.nanoseconds())},
        {window_param("count", 0)},
    };
    for (const auto &params: cases) {
        TestSetup
            setup(types::Kind::F64, "moving_avg", params, false, types::Kind::F64);
        Module module;
        ASSERT_OCCURRED_AS_P(
            module.create(
                runtime::node::Config(
                    setup.ir,
                    setup.ir.nodes[1],
                    setup.make_target_node()
                )
            ),
            x::errors::VALIDATION
        );
    }
}

/// @brief it should refuse an i64 ns input, as the Go runtime does.
TEST(MathMovingAvgTest, RefusesATimestampInput) {
    TestSetup setup(
        types::Kind::I64,
        "moving_avg",
        {window_param("count", 2)},
        false,
        types::Kind::F64
    );
    Module module;
    const auto create = [&] {
        return module.create(
            runtime::node::Config(setup.ir, setup.ir.nodes[1], setup.make_target_node())
        );
    };
    ASSERT_NE(ASSERT_NIL_P(create()), nullptr);
    setup.ir.nodes[1].inputs[0].type.unit = types::Unit{
        .dimensions = {.time = 1},
        .scale = 1,
        .name = "ns"
    };
    ASSERT_OCCURRED_AS_P(create(), x::errors::VALIDATION);
}

/// @brief it should report an invalid live window once and again after it recovers.
TEST(MathMovingAvgTest, ReportsAnInvalidLiveWindowOnce) {
    TestSetup setup(
        types::Kind::F64,
        "moving_avg",
        {var_param("count", types::Kind::I64)},
        false,
        types::Kind::F64,
        {var_node(types::Kind::I64)}
    );
    auto node = setup.create_node();
    std::vector<x::errors::Error> errors;
    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    ctx.report_error = [&](const x::errors::Error &e) { errors.push_back(e); };
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {1}, {sec});
    ASSERT_NIL(node->next(ctx));
    write_source_f64(source, {2}, {2 * sec});
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(errors.size(), 1);
    ASSERT_MATCHES(errors[0], x::errors::VALIDATION);
    EXPECT_FALSE(changed);

    const auto w = ASSERT_NIL_P(setup.state->node("w"));
    *w.output(0) = x::telem::Series(std::vector<int64_t>{2});
    write_source_f64(source, {3, 5}, {3 * sec, 4 * sec});
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);
    expect_avg(setup, {3, 4});

    *w.output(0) = x::telem::Series(std::vector<int64_t>{0});
    write_source_f64(source, {7}, {5 * sec});
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(errors.size(), 2);
}

/// @brief it should stamp the cycle when the input is a literal.
TEST(MathMovingAvgTest, StampsTheCycleWhenTheInputIsALiteral) {
    auto prog = build_literal_input_ir("moving_avg");
    prog.nodes[0].inputs.push_back(window_param("count", 2));
    const auto state = testutil::open_state(prog);
    Module module;
    auto target = ASSERT_NIL_P(state->node("target"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(prog, prog.nodes[0], std::move(target)))
    );
    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    ctx.cycle.now = x::telem::Timestamp(1234 * sec);
    ASSERT_NIL(node->next(ctx));
    auto checker = ASSERT_NIL_P(state->node("target"));
    ASSERT_EQ(checker.output_time(0)->size(), 1);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 1234 * sec);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 5);
}

template<typename T>
void expect_moving_avg_of(const types::Kind kind) {
    SCOPED_TRACE(static_cast<int>(kind));
    TestSetup
        setup(kind, "moving_avg", {window_param("count", 2)}, false, types::Kind::F64);
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    source.output(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<T>{1, 2, 4}
    );
    source.output_time(0) = x::mem::make_local_shared<x::telem::Series>(
        std::vector<int64_t>{sec, 2 * sec, 3 * sec}
    );
    source.mark_fresh(0);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_avg(setup, {1, 1.5, 3});
}

/// @brief it should average each numeric input type as f64.
TEST(MathMovingAvgTest, AveragesEachNumericType) {
    expect_moving_avg_of<double>(types::Kind::F64);
    expect_moving_avg_of<float>(types::Kind::F32);
    expect_moving_avg_of<int64_t>(types::Kind::I64);
    expect_moving_avg_of<int32_t>(types::Kind::I32);
    expect_moving_avg_of<int16_t>(types::Kind::I16);
    expect_moving_avg_of<int8_t>(types::Kind::I8);
    expect_moving_avg_of<uint64_t>(types::Kind::U64);
    expect_moving_avg_of<uint32_t>(types::Kind::U32);
    expect_moving_avg_of<uint16_t>(types::Kind::U16);
    expect_moving_avg_of<uint8_t>(types::Kind::U8);
}

/// @brief it should emit nothing for an empty or stale input.
TEST(MathMovingAvgTest, EmitsNothingForAnEmptyOrStaleInput) {
    TestSetup setup(
        types::Kind::F64,
        "moving_avg",
        {window_param("count", 2)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    auto source = setup.make_source_node();
    write_source_f64(source, {}, {});
    ASSERT_NIL(node->next(ctx));
    ASSERT_NIL(node->next(ctx));
    EXPECT_FALSE(changed);
}

namespace {
const auto SEC = x::telem::SECOND.nanoseconds();

/// @brief returns a duration param of 5 seconds.
types::Param five_seconds() {
    return testutil::param("duration", types::Kind::I64, 5 * SEC);
}

/// @brief the value and stamp that one pass of a math node emits.
struct Emitted {
    double value;
    int64_t stamp;
    bool operator==(const Emitted &) const = default;
};

std::ostream &operator<<(std::ostream &os, const Emitted &e) {
    return os << "{" << e.value << ", " << e.stamp << "}";
}

/// @brief runs node until it stops waking itself, and returns what each pass emitted.
std::vector<Emitted> drain(TestSetup &setup, runtime::node::Node &node) {
    std::vector<Emitted> out;
    for (bool woke = true; woke;) {
        EXPECT_LT(out.size(), 16U);
        if (out.size() >= 16) break;
        bool changed = false;
        woke = false;
        auto ctx = make_context();
        ctx.mark_changed = [&](size_t) { changed = true; };
        ctx.mark_self_changed = [&] { woke = true; };
        EXPECT_NIL(node.next(ctx));
        if (!changed) continue;
        auto target = setup.make_target_node();
        out.push_back(
            {target.output(0)->at<double>(0), target.output_time(0)->at<int64_t>(0)}
        );
    }
    return out;
}

/// @brief writes values stamped at the given seconds to the source of setup.
void push(TestSetup &setup, const std::vector<double> &values, std::vector<int64_t> s) {
    for (auto &v: s)
        v *= SEC;
    auto source = setup.make_source_node();
    write_source_f64(source, values, s);
}

/// @brief writes a true reset sample at each of the given seconds.
void signal(TestSetup &setup, std::vector<int64_t> s) {
    for (auto &v: s)
        v *= SEC;
    auto reset = setup.make_reset_node();
    write_reset(reset, std::vector<uint8_t>(s.size(), 1), s);
}
}

/// @brief by sample time, a window starts at a multiple of its duration.
TEST(MathSampleTime, StartsAWindowAtAMultipleOfItsDuration) {
    TestSetup setup(types::Kind::F64, "avg", {five_seconds()});
    auto node = setup.create_node(true);
    push(setup, {10, 20}, {3, 4});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{15, 4 * SEC}}));
    push(setup, {100, 200}, {5, 6});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{150, 6 * SEC}}));
}

/// @brief an Arc flow starts a window at its first stamp, as before.
TEST(MathSampleTime, StartsAWindowAtTheFirstStampWithoutTheOption) {
    TestSetup setup(types::Kind::F64, "avg", {five_seconds()});
    auto node = setup.create_node();
    push(setup, {10, 20}, {3, 4});
    drain(setup, *node);
    push(setup, {100, 200}, {5, 6});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{82.5, 6 * SEC}}));
}

struct WindowCase {
    std::string op;
    std::vector<double> last;
};

class MathSampleTimeWindows : public testing::TestWithParam<WindowCase> {};

/// @brief one series that spans three windows gives the last value of each, as one
/// series for each sample gives it.
TEST_P(MathSampleTimeWindows, GivesTheLastValueOfEachWindowThatOneSeriesSpans) {
    const std::vector<double> values{4, 8, 1, 9, 5, 3};
    const std::vector<int64_t> seconds{1, 2, 6, 7, 11, 12};
    TestSetup whole(types::Kind::F64, GetParam().op, {five_seconds()});
    auto whole_node = whole.create_node(true);
    push(whole, values, seconds);
    const auto windows = drain(whole, *whole_node);
    const auto &last = GetParam().last;
    EXPECT_EQ(
        windows,
        (std::vector<Emitted>{
            {last[0], 2 * SEC},
            {last[1], 7 * SEC},
            {last[2], 12 * SEC},
        })
    );
    TestSetup split(types::Kind::F64, GetParam().op, {five_seconds()});
    auto split_node = split.create_node(true);
    std::vector<Emitted> samples;
    for (size_t i = 0; i < values.size(); i++) {
        push(split, {values[i]}, {seconds[i]});
        const auto got = drain(split, *split_node);
        samples.insert(samples.end(), got.begin(), got.end());
    }
    ASSERT_EQ(samples.size(), values.size());
    EXPECT_EQ(windows, (std::vector<Emitted>{samples[1], samples[3], samples[5]}));
}

INSTANTIATE_TEST_SUITE_P(
    Ops,
    MathSampleTimeWindows,
    testing::Values(
        WindowCase{"avg", {6, 5, 4}},
        WindowCase{"min", {4, 1, 3}},
        WindowCase{"max", {8, 9, 5}}
    ),
    [](const testing::TestParamInfo<WindowCase> &info) { return info.param.op; }
);

/// @brief while window values remain, the node wakes itself on a timer that fires at
/// once, and emits each with no new input.
TEST(MathSampleTime, WakesOnATimerThatFiresAtOnceWhileWindowValuesRemain) {
    TestSetup setup(types::Kind::F64, "max", {five_seconds()});
    auto node = setup.create_node(true);
    push(setup, {4, 8, 1, 9, 5, 3}, {1, 2, 6, 7, 11, 12});
    const auto elapsed = 3 * x::telem::SECOND;
    size_t woke = 0;
    std::vector<x::telem::TimeSpan> deadlines;
    auto ctx = make_context(elapsed);
    ctx.mark_self_changed = [&] { woke++; };
    ctx.set_deadline = [&](const x::telem::TimeSpan at, x::telem::TimeSpan) {
        deadlines.push_back(at);
    };
    const std::vector<double> want{8, 9, 5};
    for (const auto w: want) {
        ASSERT_NIL(node->next(ctx));
        EXPECT_DOUBLE_EQ(setup.make_target_node().output(0)->at<double>(0), w);
    }
    EXPECT_EQ(woke, 2U);
    EXPECT_EQ(deadlines, (std::vector{elapsed, elapsed}));
}

/// @brief a series that crosses a window end keeps the tail of the window, with the
/// bounds of each window's last sample.
TEST(MathSampleTime, KeepsTheTailOfAWindowThatASeriesCrosses) {
    TestSetup setup(types::Kind::F64, "avg", {five_seconds()});
    auto node = setup.create_node(true);
    push(setup, {10}, {1});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{10, SEC}}));
    push(setup, {20, 100}, {3, 6});
    setup.make_source_node().output(0)->alignment = x::telem::Alignment(2, 40);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto target = setup.make_target_node();
    EXPECT_DOUBLE_EQ(target.output(0)->at<double>(0), 15);
    EXPECT_EQ(target.output_time(0)->at<int64_t>(0), 3 * SEC);
    EXPECT_EQ(target.output(0)->alignment, x::telem::Alignment(2, 40));
    EXPECT_EQ(target.output(0)->time_range, x::telem::TimeRange(3 * SEC, 3 * SEC + 1));
    ASSERT_NIL(node->next(ctx));
    auto tail = setup.make_target_node();
    EXPECT_DOUBLE_EQ(tail.output(0)->at<double>(0), 100);
    EXPECT_EQ(tail.output(0)->alignment, x::telem::Alignment(2, 41));
    EXPECT_EQ(
        tail.output_time(0)->time_range,
        x::telem::TimeRange(6 * SEC, 6 * SEC + 1)
    );
}

/// @brief a reset restarts a window's value, and a reset with no new sample emits
/// nothing.
TEST(MathSampleTime, RestartsAWindowsValueOnAReset) {
    TestSetup setup(types::Kind::F64, "avg", {five_seconds()}, true);
    auto node = setup.create_node(true);
    push(setup, {10, 20}, {1, 2});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{15, 2 * SEC}}));
    push(setup, {30}, {3});
    signal(setup, {3});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{30, 3 * SEC}}));
    signal(setup, {4});
    EXPECT_TRUE(drain(setup, *node).empty());
    push(setup, {40}, {4});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{40, 4 * SEC}}));
}

/// @brief a reset applies at the first sample at or after its stamp.
TEST(MathSampleTime, AppliesAResetAtTheFirstSampleAtOrAfterItsStamp) {
    TestSetup setup(types::Kind::F64, "avg", {five_seconds()}, true);
    auto node = setup.create_node(true);
    signal(setup, {3});
    push(setup, {10, 30}, {1, 3});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{10, SEC}, {30, 3 * SEC}}));
}

/// @brief a reset waits for a sample at or after its stamp.
TEST(MathSampleTime, HoldsAResetUntilASampleAtOrAfterItsStamp) {
    TestSetup setup(types::Kind::F64, "avg", {five_seconds()}, true);
    auto node = setup.create_node(true);
    signal(setup, {4});
    push(setup, {10, 20}, {1, 2});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{15, 2 * SEC}}));
    push(setup, {30}, {4});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{30, 4 * SEC}}));
}

/// @brief a reset that arrives after a sample past its stamp applies at the next
/// sample, unless the window started after its stamp.
TEST(MathSampleTime, AppliesALateResetAtTheNextSampleOfAWindowThatHeldItsStamp) {
    TestSetup setup(types::Kind::F64, "avg", {five_seconds()}, true);
    auto node = setup.create_node(true);
    push(setup, {10, 20, 30}, {1, 2, 3});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{20, 3 * SEC}}));
    signal(setup, {2});
    push(setup, {40}, {4});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{40, 4 * SEC}}));

    TestSetup later(types::Kind::F64, "avg", {five_seconds()}, true);
    auto later_node = later.create_node(true);
    push(later, {10, 20, 30}, {1, 2, 6});
    EXPECT_EQ(
        drain(later, *later_node),
        (std::vector<Emitted>{{15, 2 * SEC}, {30, 6 * SEC}})
    );
    signal(later, {2});
    push(later, {40}, {7});
    EXPECT_EQ(drain(later, *later_node), (std::vector<Emitted>{{35, 7 * SEC}}));
}

struct ResetsCase {
    std::string op;
    std::vector<double> values;
    std::vector<double> want;
};

class MathSampleTimeResets : public testing::TestWithParam<ResetsCase> {};

/// @brief each of several resets applies at its own stamp inside one series.
TEST_P(MathSampleTimeResets, AppliesEachResetAtItsOwnStampInsideOneSeries) {
    TestSetup setup(types::Kind::F64, GetParam().op, {five_seconds()}, true);
    auto node = setup.create_node(true);
    signal(setup, {2, 4});
    push(setup, GetParam().values, {1, 2, 3, 4});
    const auto &want = GetParam().want;
    EXPECT_EQ(
        drain(setup, *node),
        (std::vector<Emitted>{{want[0], SEC}, {want[1], 3 * SEC}, {want[2], 4 * SEC}})
    );
}

INSTANTIATE_TEST_SUITE_P(
    Ops,
    MathSampleTimeResets,
    testing::Values(
        ResetsCase{"avg", {10, 20, 30, 40}, {10, 25, 40}},
        ResetsCase{"min", {10, 20, 30, 40}, {10, 20, 40}},
        ResetsCase{"max", {40, 30, 20, 10}, {40, 30, 10}}
    ),
    [](const testing::TestParamInfo<ResetsCase> &info) { return info.param.op; }
);

/// @brief with no window, a reset applies at the first sample at or after its stamp.
TEST(MathSampleTime, AppliesAResetWithNoWindowAtItsStamp) {
    TestSetup setup(types::Kind::F64, "avg", {}, true);
    auto node = setup.create_node(true);
    push(setup, {10, 30}, {1, 3});
    signal(setup, {3});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{30, 3 * SEC}}));
}

/// @brief with no window, a pass that brings only a reset folds nothing.
TEST(MathSampleTime, FoldsNothingForAPassThatBringsOnlyAReset) {
    TestSetup setup(types::Kind::F64, "avg", {}, true);
    auto node = setup.create_node(true);
    push(setup, {10, 20}, {1, 2});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{15, 2 * SEC}}));
    signal(setup, {3});
    EXPECT_TRUE(drain(setup, *node).empty());
    push(setup, {40}, {4});
    EXPECT_EQ(drain(setup, *node), (std::vector<Emitted>{{40, 4 * SEC}}));
}

/// @brief by sample time, the output takes the bounds of the last input sample, not
/// the sum with the reset's.
TEST(MathSampleTime, GivesTheBoundsOfTheLastInputSampleNotTheResets) {
    TestSetup setup(types::Kind::F64, "avg", {}, true);
    auto node = setup.create_node(true);
    push(setup, {10, 20, 30}, {1, 2, 3});
    setup.make_source_node().output(0)->alignment = x::telem::Alignment(1, 4);
    auto reset = setup.make_reset_node();
    write_reset(reset, {0}, {2 * SEC});
    reset.output(0)->alignment = x::telem::Alignment(1, 2);
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    auto target = setup.make_target_node();
    EXPECT_DOUBLE_EQ(target.output(0)->at<double>(0), 20);
    for (const auto &out: {target.output(0), target.output_time(0)}) {
        EXPECT_EQ(out->alignment, x::telem::Alignment(1, 6));
        EXPECT_EQ(out->time_range, x::telem::TimeRange(3 * SEC, 3 * SEC + 1));
    }
}

/// @brief past the most resets that wait, the node reports an error and drops the
/// oldest.
TEST(MathSampleTime, ReportsAnErrorAndDropsTheOldestResetPastTheMostThatWait) {
    TestSetup setup(types::Kind::F64, "avg", {}, true);
    auto node = setup.create_node(true);
    push(setup, {10}, {1});
    drain(setup, *node);
    std::vector<int64_t> stamps(MOST_RESETS + 1);
    for (size_t i = 0; i < stamps.size(); i++)
        stamps[i] = static_cast<int64_t>(i) + 2;
    signal(setup, stamps);
    std::vector<x::errors::Error> reported;
    auto ctx = make_context();
    ctx.report_error = [&](const x::errors::Error &err) { reported.push_back(err); };
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(reported.size(), 1U);
    EXPECT_NE(reported[0].message().find("oldest 1 were dropped"), std::string::npos);
}

// The filter specs use the input and output vectors of the Go specs.
namespace {
types::Param hz_param(const std::string &name, const double value) {
    types::Param p;
    p.name = name;
    p.type = types::Type{.kind = types::Kind::F64};
    p.value = value;
    return p;
}

/// @brief returns the weight a first-order low-pass stage gives a new sample dt
/// seconds after the last one, at the cutoff fc.
double alpha(const double fc, const double dt) {
    return 1 - std::exp(-2 * std::numbers::pi * fc * dt);
}

void expect_filtered(TestSetup &setup, const std::vector<double> &want) {
    auto checker = setup.make_target_node();
    ASSERT_EQ(checker.output(0)->size(), want.size());
    for (size_t i = 0; i < want.size(); i++) {
        const auto got = checker.output(0)->at<double>(static_cast<int>(i));
        if (std::isnan(want[i]))
            EXPECT_TRUE(std::isnan(got)) << "sample " << i << " is " << got;
        else if (std::isinf(want[i]))
            EXPECT_EQ(got, want[i]) << "sample " << i;
        else
            EXPECT_NEAR(got, want[i], 1e-12) << "sample " << i;
    }
}
}

/// @brief it should weight each sample by its own time step.
TEST(MathFilterTest, LowPassWeightsEachSampleByItsOwnTimeStep) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {hz_param("cutoff", 1)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(
        source,
        {0, 1, 1, 1},
        {1000 * ms, 1100 * ms, 1150 * ms, 1450 * ms}
    );
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    const double y1 = alpha(1, 0.1);
    const double y2 = y1 + alpha(1, 0.05) * (1 - y1);
    const double y3 = y2 + alpha(1, 0.3) * (1 - y2);
    expect_filtered(setup, {0, y1, y2, y3});
    auto checker = setup.make_target_node();
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(3), 1450 * ms);
}

/// @brief it should keep its state across batches.
TEST(MathFilterTest, LowPassKeepsItsStateAcrossBatches) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {hz_param("cutoff", 0.2)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {4}, {sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_filtered(setup, {4});
    write_source_f64(source, {0}, {2 * sec});
    ASSERT_NIL(node->next(ctx));
    expect_filtered(setup, {4 - 4 * alpha(0.2, 1)});
}

/// @brief it should give f64 for an integer input.
TEST(MathFilterTest, LowPassGivesF64ForAnIntegerInput) {
    TestSetup setup(
        types::Kind::I32,
        "low_pass",
        {hz_param("cutoff", 0.2)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_i32(source, {2, 4}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_filtered(setup, {2, 2 + 2 * alpha(0.2, 1)});
}

/// @brief it should hold its value for a repeated stamp.
TEST(MathFilterTest, LowPassHoldsItsValueForARepeatedStamp) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {hz_param("cutoff", 1)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {1, 5, 3}, {2 * sec, 2 * sec, sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_filtered(setup, {1, 1, 1});
}

/// @brief it should not move back in time for an earlier stamp.
TEST(MathFilterTest, LowPassDoesNotMoveBackInTimeForAnEarlierStamp) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {hz_param("cutoff", 1)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(
        source,
        {1, 5, 3, 3, 0},
        {1000 * ms, 2000 * ms, 1000 * ms, 1500 * ms, 3000 * ms}
    );
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    const double y = 1 + 4 * alpha(1, 1);
    expect_filtered(setup, {1, y, y, y, y - y * alpha(1, 1)});
}

/// @brief it should pass NaN and infinity through without changing the filter.
TEST(MathFilterTest, LowPassPassesNaNAndInfinityThrough) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {hz_param("cutoff", 0.1)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    const auto nan = std::numeric_limits<double>::quiet_NaN();
    const auto inf = std::numeric_limits<double>::infinity();
    auto source = setup.make_source_node();
    write_source_f64(
        source,
        {2, nan, inf, -inf, 4},
        {sec, 2 * sec, 3 * sec, 4 * sec, 5 * sec}
    );
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_filtered(setup, {2, nan, inf, -inf, 2 + 2 * alpha(0.1, 4)});
}

/// @brief it should start over on a reset.
TEST(MathFilterTest, LowPassStartsOverOnAReset) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {hz_param("cutoff", 0.2)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {1, 2}, {sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    node->reset(ctx);
    write_source_f64(source, {10}, {3 * sec});
    ASSERT_NIL(node->next(ctx));
    expect_filtered(setup, {10});
}

/// @brief it should give the input minus its low-pass value.
TEST(MathFilterTest, HighPassGivesTheInputMinusItsLowPassValue) {
    TestSetup setup(
        types::Kind::F64,
        "high_pass",
        {hz_param("cutoff", 1)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {3, 5, 5}, {1000 * ms, 1100 * ms, 1300 * ms});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    const double lp1 = 3 + alpha(1, 0.1) * 2;
    const double lp2 = lp1 + alpha(1, 0.2) * (5 - lp1);
    expect_filtered(setup, {0, 5 - lp1, 5 - lp2});
}

/// @brief it should hold its value for a repeated stamp.
TEST(MathFilterTest, HighPassHoldsItsValueForARepeatedStamp) {
    TestSetup setup(
        types::Kind::F64,
        "high_pass",
        {hz_param("cutoff", 1)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {0, 4, 9}, {sec, 2 * sec, 2 * sec});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    expect_filtered(setup, {0, 4 - 4 * alpha(1, 1), 4 - 4 * alpha(1, 1)});
}

/// @brief it should low-pass the high-pass of the input.
TEST(MathFilterTest, BandPassLowPassesTheHighPassOfTheInput) {
    TestSetup setup(
        types::Kind::F64,
        "band_pass",
        {hz_param("low", 1), hz_param("high", 2)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {3, 5, 5}, {1000 * ms, 1100 * ms, 1300 * ms});
    auto ctx = make_context();
    ASSERT_NIL(node->next(ctx));
    const double lp1 = 3 + alpha(1, 0.1) * 2;
    const double lp2 = lp1 + alpha(1, 0.2) * (5 - lp1);
    const double y1 = alpha(2, 0.1) * (5 - lp1);
    const double y2 = y1 + alpha(2, 0.2) * ((5 - lp2) - y1);
    expect_filtered(setup, {0, y1, y2});
}

/// @brief it should give the output of each vector that the Go runtime shares, also
/// when the samples come in two batches.
TEST(MathFilterTest, GivesTheOutputOfEachButterworthVector) {
    std::ifstream file("x/testdata/filter/butterworth.json");
    ASSERT_TRUE(file.is_open());
    const auto doc = nlohmann::json::parse(file);
    ASSERT_FALSE(doc["cases"].empty());
    const auto values = doc["values"].get<std::vector<double>>();
    for (const auto &c: doc["cases"]) {
        SCOPED_TRACE(c["name"].get<std::string>());
        std::vector params{order_param(c["order"].get<int64_t>())};
        for (const auto *name: {"cutoff", "low", "high"})
            if (c.contains(name))
                params.push_back(hz_param(name, c[name].get<double>()));
        TestSetup setup(
            types::Kind::F64,
            c["filter"].get<std::string>(),
            params,
            false,
            types::Kind::F64
        );
        auto node = setup.create_node();
        auto source = setup.make_source_node();
        auto ctx = make_context();
        const auto stamps = c["stamps"].get<std::vector<int64_t>>();
        const auto expected = c["expected"].get<std::vector<double>>();
        const auto send = [&](const auto from, const auto to) {
            write_source_f64(
                source,
                {values.begin() + from, values.begin() + to},
                {stamps.begin() + from, stamps.begin() + to}
            );
            ASSERT_NIL(node->next(ctx));
            expect_filtered(setup, {expected.begin() + from, expected.begin() + to});
        };
        send(0, 9);
        send(9, static_cast<int>(values.size()));
    }
}

/// @brief it should give the same output after a stall as when samples of the same
/// value fill that time.
TEST(MathFilterTest, SettlesOverAStallAtEachOrder) {
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    const auto last = [](const std::string &filter,
                         const int64_t order,
                         const std::vector<double> &values,
                         const std::vector<int64_t> &stamps) {
        const std::vector params{hz_param("cutoff", 5), order_param(order)};
        TestSetup setup(types::Kind::F64, filter, params, false, types::Kind::F64);
        auto node = setup.create_node();
        auto source = setup.make_source_node();
        write_source_f64(source, values, stamps);
        auto ctx = make_context();
        EXPECT_FALSE(node->next(ctx));
        return setup.make_target_node().output(0)->at<double>(
            static_cast<int>(values.size()) - 1
        );
    };
    std::vector<double> values{0, 0};
    std::vector<int64_t> stamps{0, ms};
    for (int i = 2; i <= 202; i++) {
        values.push_back(10);
        stamps.push_back(i * ms);
    }
    for (const auto *filter: {"low_pass", "high_pass"})
        for (int64_t order = 1; order <= 8; order++) {
            SCOPED_TRACE(filter + std::string(" at order ") + std::to_string(order));
            const double
                gap = last(filter, order, {0, 0, 10, 10}, {0, ms, 2 * ms, 202 * ms});
            EXPECT_NEAR(gap, last(filter, order, values, stamps), 1e-11);
        }
}

/// @brief it should skip NaN, infinity, and stamps that are not later at a higher
/// order, and start over on a reset.
TEST(MathFilterTest, HigherOrderSkipsSamplesAndStartsOver) {
    const std::vector params{hz_param("cutoff", 50), order_param(3)};
    TestSetup setup(types::Kind::F64, "low_pass", params, false, types::Kind::F64);
    auto node = setup.create_node();
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    const auto nan = std::numeric_limits<double>::quiet_NaN();
    auto source = setup.make_source_node();
    auto ctx = make_context();
    write_source_f64(source, {2, 4, 5}, {0, ms, 5 * ms});
    ASSERT_NIL(node->next(ctx));
    std::vector<double> want;
    want.reserve(3);
    auto checker = setup.make_target_node();
    for (int i = 0; i < 3; i++)
        want.push_back(checker.output(0)->at<double>(i));
    node->reset(ctx);
    write_source_f64(source, {2, 4, nan, 9, 9, 5}, {0, ms, 2 * ms, ms, 0, 5 * ms});
    ASSERT_NIL(node->next(ctx));
    expect_filtered(setup, {want[0], want[1], nan, want[1], want[1], want[2]});
}

/// @brief it should start again when a live order changes.
TEST(MathFilterTest, StartsAgainWhenALiveOrderChanges) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {hz_param("cutoff", 0.1), var_param("order", types::Kind::I64)},
        false,
        types::Kind::F64,
        {var_node(types::Kind::I64)}
    );
    auto node = setup.create_node();
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    auto ctx = make_context();
    const auto w = ASSERT_NIL_P(setup.state->node("w"));
    *w.output(0) = x::telem::Series(std::vector<int64_t>{2});
    write_source_f64(source, {1, 2}, {sec, 2 * sec});
    ASSERT_NIL(node->next(ctx));
    *w.output(0) = x::telem::Series(std::vector<int64_t>{3});
    write_source_f64(source, {7, 7}, {3 * sec, 4 * sec});
    ASSERT_NIL(node->next(ctx));
    expect_filtered(setup, {7, 7});
}

/// @brief it should refuse inputs that are not valid.
TEST(MathFilterTest, RefusesInputsThatAreNotValid) {
    struct Case {
        std::string node_type;
        std::vector<types::Param> params;
        std::string message;
    };
    const auto inf = std::numeric_limits<double>::infinity();
    const std::vector<Case> cases = {
        {"low_pass", {}, "low_pass cutoff must be positive and finite"},
        {"high_pass",
         {hz_param("cutoff", 0)},
         "high_pass cutoff must be positive and finite"},
        {"low_pass",
         {hz_param("cutoff", inf)},
         "low_pass cutoff must be positive and finite"},
        {"band_pass",
         {hz_param("low", -1), hz_param("high", 2)},
         "band_pass low must be positive and finite"},
        {"band_pass",
         {hz_param("low", 1), hz_param("high", 0)},
         "band_pass high must be positive and finite"},
        {"band_pass",
         {hz_param("low", 3), hz_param("high", 2)},
         "band_pass high must be above low"},
        {"low_pass",
         {hz_param("cutoff", 1), order_param(0)},
         "low_pass order must be from 1 to 8"},
        {"band_pass",
         {hz_param("low", 1), hz_param("high", 2), order_param(9)},
         "band_pass order must be from 1 to 8"},
    };
    for (const auto &c: cases) {
        SCOPED_TRACE(c.message);
        TestSetup
            setup(types::Kind::F64, c.node_type, c.params, false, types::Kind::F64);
        Module module;
        auto [node, err] = module.create(
            runtime::node::Config(setup.ir, setup.ir.nodes[1], setup.make_target_node())
        );
        ASSERT_MATCHES(err, x::errors::VALIDATION);
        EXPECT_EQ(err.data(), c.message);
    }
}

/// @brief it should refuse an i64 ns input, as the Go runtime does.
TEST(MathFilterTest, RefusesATimestampInput) {
    TestSetup setup(
        types::Kind::I64,
        "low_pass",
        {hz_param("cutoff", 1)},
        false,
        types::Kind::F64
    );
    Module module;
    const auto create = [&] {
        return module.create(
            runtime::node::Config(setup.ir, setup.ir.nodes[1], setup.make_target_node())
        );
    };
    ASSERT_NE(ASSERT_NIL_P(create()), nullptr);
    setup.ir.nodes[1].inputs[0].type.unit = types::Unit{
        .dimensions = {.time = 1},
        .scale = 1,
        .name = "ns"
    };
    ASSERT_OCCURRED_AS_P(create(), x::errors::VALIDATION);
}

/// @brief it should warn once after three slow time steps in a row.
TEST(MathFilterTest, WarnsOnceAfterThreeSlowTimeStepsInARow) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {hz_param("cutoff", 50)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    std::vector<x::errors::Error> errors;
    auto ctx = make_context();
    ctx.report_error = [&](const x::errors::Error &e) { errors.push_back(e); };
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {1, 2, 3, 4}, {0, 9 * ms, 19 * ms, 29 * ms});
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(errors.empty());
    write_source_f64(source, {5, 6}, {39 * ms, 49 * ms});
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(errors.size(), 1);
    ASSERT_MATCHES(errors[0], runtime::errors::NEAR_NYQUIST);
    EXPECT_EQ(
        runtime::errors::warning_message(errors[0]),
        "Cutoff is near the Nyquist limit"
    );
    EXPECT_EQ(
        errors[0].data(),
        "The low_pass cutoff of 50 Hz is 0.49 or more times the 100 Hz sample rate, "
        "so the filter does not work as designed. Lower the cutoff or sample faster."
    );
    node->reset(ctx);
    write_source_f64(source, {1, 2, 3, 4}, {60 * ms, 70 * ms, 80 * ms, 90 * ms});
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(errors.size(), 2);
}

/// @brief it should give the same one warning at a higher order.
TEST(MathFilterTest, WarnsOnceAtAHigherOrder) {
    const std::vector params{hz_param("cutoff", 50), order_param(4)};
    TestSetup setup(types::Kind::F64, "low_pass", params, false, types::Kind::F64);
    auto node = setup.create_node();
    std::vector<x::errors::Error> errors;
    auto ctx = make_context();
    ctx.report_error = [&](const x::errors::Error &e) { errors.push_back(e); };
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(
        source,
        {1, 2, 3, 4, 5, 6},
        {0, 10 * ms, 20 * ms, 30 * ms, 40 * ms, 50 * ms}
    );
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(errors.size(), 1);
    ASSERT_MATCHES(errors[0], runtime::errors::NEAR_NYQUIST);
}

/// @brief it should not warn for one long gap in the data.
TEST(MathFilterTest, DoesNotWarnForOneLongGapInTheData) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {hz_param("cutoff", 50)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    std::vector<x::errors::Error> errors;
    auto ctx = make_context();
    ctx.report_error = [&](const x::errors::Error &e) { errors.push_back(e); };
    const auto ms = x::telem::MILLISECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(
        source,
        {0, 0, 0, 0, 0, 0, 0, 0},
        {0, ms, 2 * ms, 102 * ms, 103 * ms, 203 * ms, 204 * ms, 304 * ms}
    );
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(errors.empty());
}

/// @brief it should report invalid live cutoffs once and again after they recover.
TEST(MathFilterTest, ReportsInvalidLiveCutoffsOnce) {
    TestSetup setup(
        types::Kind::F64,
        "low_pass",
        {var_param("cutoff", types::Kind::F64)},
        false,
        types::Kind::F64,
        {var_node(types::Kind::F64)}
    );
    auto node = setup.create_node();
    std::vector<x::errors::Error> errors;
    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    ctx.report_error = [&](const x::errors::Error &e) { errors.push_back(e); };
    const auto sec = x::telem::SECOND.nanoseconds();
    auto source = setup.make_source_node();
    write_source_f64(source, {1}, {sec});
    ASSERT_NIL(node->next(ctx));
    write_source_f64(source, {2}, {2 * sec});
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(errors.size(), 1);
    ASSERT_MATCHES(errors[0], x::errors::VALIDATION);
    EXPECT_EQ(errors[0].data(), "low_pass cutoff must be positive and finite");
    EXPECT_FALSE(changed);

    const auto w = ASSERT_NIL_P(setup.state->node("w"));
    *w.output(0) = x::telem::Series(std::vector<double>{0.2});
    write_source_f64(source, {3, 5}, {3 * sec, 4 * sec});
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(changed);
    expect_filtered(setup, {3, 3 + 2 * alpha(0.2, 1)});

    *w.output(0) = x::telem::Series(std::vector<double>{0});
    write_source_f64(source, {7}, {5 * sec});
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(errors.size(), 2);
}

/// @brief it should stamp the cycle when the input is a literal.
TEST(MathFilterTest, StampsTheCycleWhenTheInputIsALiteral) {
    auto prog = build_literal_input_ir("high_pass");
    prog.nodes[0].inputs.push_back(hz_param("cutoff", 1));
    prog.nodes[0].inputs.push_back(order_param(1));
    const auto state = testutil::open_state(prog);
    Module module;
    auto target = ASSERT_NIL_P(state->node("target"));
    auto node = ASSERT_NIL_P(
        module.create(runtime::node::Config(prog, prog.nodes[0], std::move(target)))
    );
    const auto sec = x::telem::SECOND.nanoseconds();
    auto ctx = make_context();
    ctx.cycle.now = x::telem::Timestamp(1234 * sec);
    ASSERT_NIL(node->next(ctx));
    auto checker = ASSERT_NIL_P(state->node("target"));
    ASSERT_EQ(checker.output_time(0)->size(), 1);
    EXPECT_EQ(checker.output_time(0)->at<int64_t>(0), 1234 * sec);
    EXPECT_DOUBLE_EQ(checker.output(0)->at<double>(0), 0);
}

/// @brief it should emit nothing for an empty or stale input.
TEST(MathFilterTest, EmitsNothingForAnEmptyOrStaleInput) {
    TestSetup setup(
        types::Kind::F64,
        "band_pass",
        {hz_param("low", 1), hz_param("high", 2)},
        false,
        types::Kind::F64
    );
    auto node = setup.create_node();
    bool changed = false;
    auto ctx = make_context();
    ctx.mark_changed = [&](size_t) { changed = true; };
    auto source = setup.make_source_node();
    write_source_f64(source, {}, {});
    ASSERT_NIL(node->next(ctx));
    ASSERT_NIL(node->next(ctx));
    EXPECT_FALSE(changed);
}
}
