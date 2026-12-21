// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <future>
#include <memory>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/node/factory.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/join/module.h"
#include "arc/cpp/stl/testutil/testutil.h"

namespace arc::stl::join {
namespace {
using testutil::make_context;
using testutil::param;

std::int64_t secs(const double s) {
    return static_cast<std::int64_t>(
        s * static_cast<double>(x::telem::SECOND.nanoseconds())
    );
}

/// @brief a program of two float64 sources that feed the inputs of a join, with input
/// 0 the primary.
struct Program {
    ir::IR ir;
    std::shared_ptr<runtime::state::State> state;
    std::int64_t now = 0;

    explicit Program(const bool arrival = false): ir(build(arrival)) {
        this->state = testutil::open_state(this->ir);
    }

    [[nodiscard]] ModuleConfig config() {
        return {.now = [this] { return x::telem::Timestamp(this->now); }};
    }

    std::unique_ptr<runtime::node::Node> create(ModuleConfig cfg) {
        Module module(std::move(cfg));
        return ASSERT_NIL_P(module.create(
            runtime::node::Config(
                this->ir,
                this->ir.nodes[2],
                ASSERT_NIL_P(this->state->node("join"))
            )
        ));
    }

    /// @brief writes values stamped at seconds to the source of input i, with the
    /// given alignment and clock.
    void write(
        const size_t i,
        const std::vector<double> &values,
        const std::vector<double> &seconds,
        const std::uint64_t alignment = 0,
        const std::uint32_t clock = 0
    ) {
        auto source = ASSERT_NIL_P(this->state->node(i == 0 ? "a" : "b"));
        std::vector<x::telem::Timestamp> ts;
        ts.reserve(seconds.size());
        for (const auto s: seconds)
            ts.emplace_back(secs(s));
        auto data = x::mem::make_local_shared<x::telem::Series>(values);
        data->clock = clock;
        auto time = x::mem::make_local_shared<x::telem::Series>(ts);
        time->alignment = x::telem::Alignment(alignment);
        source.output(0) = data;
        source.output_time(0) = time;
        source.mark_fresh(0);
    }

    /// @brief returns the output i of the join.
    [[nodiscard]] runtime::state::Series output(const size_t i) {
        auto join = ASSERT_NIL_P(this->state->node("join"));
        return join.output(i);
    }

    /// @brief returns the stamps of output i of the join.
    [[nodiscard]] runtime::state::Series output_time(const size_t i) {
        auto join = ASSERT_NIL_P(this->state->node("join"));
        return join.output_time(i);
    }

private:
    static ir::IR build(const bool arrival) {
        const auto f64 = types::Kind::F64;
        ir::IR ir;
        ir.nodes.push_back(
            testutil::make_node(
                "a",
                "producer",
                {},
                {param(ir::default_output_param, f64)}
            )
        );
        ir.nodes.push_back(
            testutil::make_node(
                "b",
                "producer",
                {},
                {param(ir::default_output_param, f64)}
            )
        );
        ir.nodes.push_back(
            testutil::make_node(
                "join",
                std::string(TYPE),
                {
                    param("in_0", f64),
                    param("in_1", f64),
                    param("primary", types::Kind::I64, 0),
                    param("arrival_0", types::Kind::U8, 0),
                    param("arrival_1", types::Kind::U8, arrival ? 1 : 0),
                },
                {param("out_0", f64), param("out_1", f64)}
            )
        );
        ir::Edge a;
        a.source = ir::Handle("a", ir::default_output_param);
        a.target = ir::Handle("join", "in_0");
        ir::Edge b;
        b.source = ir::Handle("b", ir::default_output_param);
        b.target = ir::Handle("join", "in_1");
        ir.edges.push_back(a);
        ir.edges.push_back(b);
        ir::Function fn;
        fn.key = "test";
        ir.functions.push_back(fn);
        return ir;
    }
};

/// @brief a context that counts the outputs it marks and its self-wakes.
struct Counts {
    size_t changed = 0;
    size_t self = 0;
    std::vector<x::errors::Error> errors;

    runtime::node::Context context() {
        auto ctx = make_context();
        ctx.mark_changed = [this](size_t) { this->changed++; };
        ctx.mark_self_changed = [this] { this->self++; };
        ctx.report_error = [this](const x::errors::Error &err) {
            this->errors.push_back(err);
        };
        return ctx;
    }
};
}

/// @brief it should return not found for a node of another type.
TEST(JoinModule, ReturnsNotFoundForAnotherType) {
    Program setup;
    auto ir_node = setup.ir.nodes[2];
    ir_node.type = "not_join";
    Module module(setup.config());
    ASSERT_OCCURRED_AS_P(
        module.create(
            runtime::node::Config(
                setup.ir,
                ir_node,
                ASSERT_NIL_P(setup.state->node("join"))
            )
        ),
        x::errors::NOT_FOUND
    );
}

/// @brief it should create a join node through a multi factory.
TEST(JoinModule, CreatesAJoinThroughAMultiFactory) {
    Program setup;
    runtime::node::MultiFactory multi(
        std::vector<std::shared_ptr<runtime::node::Factory>>{
            std::make_shared<Module>(setup.config())
        }
    );
    const auto node = ASSERT_NIL_P(multi.create(
        runtime::node::Config(
            setup.ir,
            setup.ir.nodes[2],
            ASSERT_NIL_P(setup.state->node("join"))
        )
    ));
    ASSERT_NE(node, nullptr);
}

/// @brief it should refuse a join whose primary is arrival-timed.
TEST(JoinModule, RefusesAJoinWithAnArrivalTimedPrimary) {
    Program setup;
    auto ir_node = setup.ir.nodes[2];
    for (auto &p: ir_node.inputs)
        if (p.name == "arrival_0") p.value = 1;
    Module module(setup.config());
    ASSERT_OCCURRED_AS_P(
        module.create(
            runtime::node::Config(
                setup.ir,
                ir_node,
                ASSERT_NIL_P(setup.state->node("join"))
            )
        ),
        x::errors::VALIDATION
    );
}

/// @brief it should emit the joined samples with the primary's stamps, alignment, and
/// clock, and each input should hold its sample at or before each stamp.
TEST(JoinNode, EmitsTheJoinedSamplesWithThePrimarysStampsAndClock) {
    Program setup;
    auto node = setup.create(setup.config());
    setup.write(1, {10, 20}, {1, 2});
    setup.write(0, {1, 2, 3}, {1, 1.5, 2}, 5, 7);
    Counts counts;
    auto ctx = counts.context();
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(counts.changed, 2U);
    EXPECT_EQ(counts.self, 0U);
    const auto out_0 = setup.output(0);
    const auto out_1 = setup.output(1);
    const auto time = setup.output_time(1);
    EXPECT_EQ(out_0->values<double>(), (std::vector<double>{1, 2, 3}));
    EXPECT_EQ(out_1->values<double>(), (std::vector<double>{10, 10, 20}));
    EXPECT_EQ(time->values<std::int64_t>(), (std::vector{secs(1), secs(1.5), secs(2)}));
    EXPECT_EQ(out_1->alignment.uint64(), 5U);
    EXPECT_EQ(time->alignment.uint64(), 5U);
    EXPECT_EQ(out_1->clock, 7U);
    EXPECT_EQ(time->clock, 7U);
    EXPECT_EQ(out_1->time_range.start.nanoseconds(), secs(1));
    EXPECT_EQ(out_1->time_range.end.nanoseconds(), secs(2) + 1);
}

/// @brief it should emit one run per pass and wake itself while runs remain. Input 1
/// has no sample within its hold limit of 25 s, so the stamp there drops and the
/// primary's stamps split into two runs in one pass. The node emits the first,
/// wakes itself, and emits the second on its next pass with no new input.
TEST(JoinNode, EmitsOneRunPerPassAndWakesItselfWhileRunsRemain) {
    Program setup;
    auto node = setup.create(setup.config());
    std::vector<double> held;
    for (size_t i = 0; i <= 16; i++)
        held.push_back(static_cast<double>(i));
    held.insert(held.end(), {30, 31, 32});
    setup.write(1, held, held);
    setup.write(0, {1, 2, 3, 4}, {1, 2, 25, 30.5}, 0);
    Counts counts;
    auto ctx = counts.context();
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(counts.self, 1U);
    EXPECT_EQ(setup.output(0)->values<double>(), (std::vector<double>{1, 2}));
    EXPECT_EQ(setup.output(0)->alignment.uint64(), 0U);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(counts.self, 1U);
    EXPECT_EQ(setup.output(0)->values<double>(), (std::vector<double>{4}));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{30}));
    EXPECT_EQ(setup.output(0)->alignment.uint64(), 3U);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(counts.changed, 4U);
}

/// @brief it should hold the newest sample of an arrival-timed input.
TEST(JoinNode, HoldsTheNewestSampleOfAnArrivalTimedInput) {
    Program setup(true);
    auto node = setup.create(setup.config());
    setup.write(1, {10, 20}, {100, 200});
    setup.write(0, {1, 2}, {1, 2});
    Counts counts;
    auto ctx = counts.context();
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{20, 20}));
}

/// @brief it should report a stale input to the stale hook only once the join settles,
/// and each input once.
TEST(JoinNode, ReportsStaleInputsOnlyAfterTheJoinSettles) {
    Program setup;
    std::vector<Stale> heard;
    auto cfg = setup.config();
    cfg.stale = [&](const std::span<const Stale> s) {
        heard.insert(heard.end(), s.begin(), s.end());
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    for (size_t s = 0; s < 3; s++) {
        setup.now = secs(static_cast<double>(s));
        setup.write(0, {1}, {static_cast<double>(s)}, s);
        ASSERT_NIL(node->next(ctx));
    }
    // Frames at 0, 1, and 2 s: 3 times the median gap is 3 s, and only 2 s have
    // passed since the first frame.
    EXPECT_TRUE(heard.empty());
    for (size_t s = 3; s < 5; s++) {
        setup.now = secs(static_cast<double>(s));
        setup.write(0, {1}, {static_cast<double>(s)}, s);
        ASSERT_NIL(node->next(ctx));
    }
    ASSERT_EQ(heard.size(), 2U);
    EXPECT_EQ(heard[0].input, 1U);
    EXPECT_EQ(heard[0].limit, x::telem::TimeSpan(0));
}

/// @brief it should start the read of stored samples at its first pass, for each input
/// other than the primary with a clock, and load them once the read lands.
TEST(JoinNode, LoadsStoredSamplesOnceTheReadLands) {
    Program setup;
    std::vector<std::vector<size_t>> asked;
    std::promise<std::vector<Stored>> promise;
    auto cfg = setup.config();
    cfg.load = [&](const std::vector<size_t> &inputs) {
        asked.push_back(inputs);
        return promise.get_future();
    };
    auto node = setup.create(cfg);
    EXPECT_TRUE(asked.empty());
    Counts counts;
    auto ctx = counts.context();
    setup.now = secs(18);
    setup.write(0, {1}, {18}, 0);
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(asked.size(), 1U);
    EXPECT_EQ(asked[0], (std::vector<size_t>{1}));
    EXPECT_EQ(counts.changed, 0U);
    std::vector<double> stored(17);
    std::vector<x::telem::Timestamp> ts;
    for (size_t i = 0; i < stored.size(); i++) {
        stored[i] = static_cast<double>(i + 2);
        ts.emplace_back(secs(static_cast<double>(i + 2)));
    }
    std::vector<Stored> result;
    result.push_back({
        .input = 1,
        .data = x::telem::Series(stored),
        .time = x::telem::Series(ts),
        .err = x::errors::NIL,
    });
    promise.set_value(std::move(result));
    setup.now = secs(19);
    setup.write(0, {2}, {19}, 1);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(asked.size(), 1U);
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{18}));
    EXPECT_TRUE(counts.errors.empty());
}

/// @brief it should keep the live samples of an input pushed before the read lands,
/// and send nothing to the failed hook.
TEST(JoinNode, KeepsLiveSamplesOfAnInputPushedBeforeTheReadLands) {
    Program setup;
    std::promise<std::vector<Stored>> promise;
    std::vector<size_t> failed;
    auto cfg = setup.config();
    cfg.load = [&](const std::vector<size_t> &) { return promise.get_future(); };
    cfg.failed = [&](const size_t input, const x::errors::Error &) {
        failed.push_back(input);
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(1, {50}, {1});
    setup.write(0, {1}, {1}, 0);
    ASSERT_NIL(node->next(ctx));
    std::vector<Stored> result;
    result.push_back({
        .input = 1,
        .data = x::telem::Series(std::vector<double>{0}),
        .time = x::telem::Series(std::vector{x::telem::Timestamp(secs(0.5))}),
        .err = x::errors::NIL,
    });
    promise.set_value(std::move(result));
    setup.write(0, {2}, {1.5}, 1);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{50}));
    EXPECT_TRUE(counts.errors.empty());
    EXPECT_TRUE(failed.empty());
}

/// @brief it should give the input of a failed read to the failed hook.
TEST(JoinNode, GivesAFailedReadToTheFailedHook) {
    Program setup;
    std::promise<std::vector<Stored>> promise;
    std::vector<size_t> failed;
    auto cfg = setup.config();
    cfg.load = [&](const std::vector<size_t> &) { return promise.get_future(); };
    cfg.failed = [&](const size_t input, const x::errors::Error &) {
        failed.push_back(input);
    };
    auto node = setup.create(cfg);
    std::vector<Stored> result;
    result.push_back({
        .input = 1,
        .data = std::nullopt,
        .time = std::nullopt,
        .err = x::errors::Error(x::errors::VALIDATION, "the Core is away"),
    });
    promise.set_value(std::move(result));
    Counts counts;
    auto ctx = counts.context();
    setup.write(0, {1}, {1}, 0);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(failed, (std::vector<size_t>{1}));
}

}
