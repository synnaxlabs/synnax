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
#include "x/cpp/uuid/uuid.h"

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

/// @brief returns values stamped at time as the one part of a read.
std::vector<Stored::Part> one_part(
    const std::vector<double> &values,
    const std::vector<x::telem::Timestamp> &time
) {
    std::vector<Stored::Part> parts;
    parts.push_back({x::telem::Series(values), x::telem::Series(time)});
    return parts;
}

/// @brief a program of sources that feed the inputs of a join. Input 0 is a float64,
/// input 1 is of type other, and with third there is an input 2, a float64. Input 0 is
/// the primary, unless automatic is true.
struct Program {
    ir::IR ir;
    std::shared_ptr<runtime::state::State> state;

    explicit Program(
        const bool arrival = false,
        const types::Kind other = types::Kind::F64,
        const bool automatic = false,
        const bool third = false
    ):
        ir(build(arrival, other, automatic, third)) {
        this->state = testutil::open_state(this->ir);
    }

    std::unique_ptr<runtime::node::Node> create(ModuleConfig cfg) {
        Module module(std::move(cfg));
        return ASSERT_NIL_P(module.create(
            runtime::node::Config(
                this->ir,
                this->ir.nodes.back(),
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
    ) const {
        auto source = ASSERT_NIL_P(this->state->node(this->ir.nodes.at(i).key));
        std::vector<x::telem::Timestamp> ts;
        ts.reserve(seconds.size());
        for (const auto s: seconds)
            ts.emplace_back(secs(s));
        auto data = x::mem::make_local_shared<x::telem::Series>(values);
        data->clock = clock;
        auto time = x::mem::make_local_shared<x::telem::Series>(ts);
        time->alignment = x::telem::Alignment(alignment);
        time->clock = clock;
        source.output(0) = data;
        source.output_time(0) = time;
        source.mark_fresh(0);
    }

    /// @brief returns the output i of the join.
    [[nodiscard]] runtime::state::Series output(const size_t i) const {
        auto join = ASSERT_NIL_P(this->state->node("join"));
        return join.output(i);
    }

    /// @brief returns the stamps of output i of the join.
    [[nodiscard]] runtime::state::Series output_time(const size_t i) const {
        auto join = ASSERT_NIL_P(this->state->node("join"));
        return join.output_time(i);
    }

private:
    static ir::IR build(
        const bool arrival,
        const types::Kind other,
        const bool automatic,
        const bool third
    ) {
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
                {param(ir::default_output_param, other)}
            )
        );
        if (third)
            ir.nodes.push_back(
                testutil::make_node(
                    "c",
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
                    param("in_1", other),
                    param("primary", types::Kind::I64, automatic ? NO_PRIMARY : 0),
                    param("arrival_0", types::Kind::U8, 0),
                    param("arrival_1", types::Kind::U8, arrival ? 1 : 0),
                },
                {param("out_0", f64), param("out_1", other)}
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
        if (third) {
            auto &join = ir.nodes.back();
            join.inputs.push_back(param("in_2", f64));
            join.outputs.push_back(param("out_2", f64));
            ir::Edge c;
            c.source = ir::Handle("c", ir::default_output_param);
            c.target = ir::Handle("join", "in_2");
            ir.edges.push_back(c);
        }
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
    Module module(ModuleConfig{});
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
            std::make_shared<Module>(ModuleConfig{})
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
    Module module(ModuleConfig{});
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
    auto node = setup.create({});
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

/// @brief it should emit one run per pass and wake itself while runs remain. The join
/// skips the primary's repeated stamp, so the alignments of its other stamps split into
/// two runs in one pass. The node emits the first, wakes itself, and emits the second
/// on its next pass with no new input.
TEST(JoinNode, EmitsOneRunPerPassAndWakesItselfWhileRunsRemain) {
    Program setup;
    auto node = setup.create({});
    setup.write(1, {10, 20, 30}, {1, 2, 3});
    setup.write(0, {1, 2, 3, 4}, {1, 2, 2, 3}, 0);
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

/// @brief it should only push, and wake itself, while a later cycle of the step can
/// give more input, and join all of the samples in the last cycle.
TEST(JoinNode, JoinsInTheLastCycleOfAStep) {
    Program setup;
    auto node = setup.create({});
    Counts counts;
    auto ctx = counts.context();
    ctx.cycle.more = true;
    setup.write(0, {1, 2, 3}, {1, 2, 3});
    setup.write(1, {10}, {1});
    ASSERT_NIL(node->next(ctx));
    setup.write(1, {20, 30}, {2, 3});
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(counts.changed, 0U);
    EXPECT_EQ(counts.self, 2U);
    // The last cycle brings no samples and gives the outputs of all of them.
    ctx.cycle.more = false;
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(counts.changed, 2U);
    EXPECT_EQ(setup.output(0)->values<double>(), (std::vector<double>{1, 2, 3}));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{10, 20, 30}));
}

/// @brief it should take the series of one step as one arrival, so that an input that
/// sends two series each second stops three seconds after its last, not sooner.
TEST(JoinNode, TakesTheSeriesOfOneStepAsOneArrival) {
    Program setup(false, types::Kind::F64, true);
    std::int64_t now = 0;
    std::optional<std::int64_t> wake;
    ModuleConfig cfg;
    cfg.clock = 9;
    // Each look at the clock gives a later time.
    cfg.now = [&now] { return ++now; };
    cfg.wake = [&wake](const std::optional<std::int64_t> at) { wake = at; };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    for (int i = 0; i < 4; i++) {
        now = secs(i + 1);
        const auto s = static_cast<double>(i);
        // The last frame has a sample of input 1 that waits for input 0, which leads.
        auto other = std::vector{s, s + 0.5};
        if (i == 3) other.push_back(s + 0.75);
        setup.write(1, other, other, 0, 2);
        setup.write(0, {s}, {s}, 0, 1);
        ctx.cycle.first = true;
        ctx.cycle.more = true;
        ASSERT_NIL(node->next(ctx));
        setup.write(0, {s + 0.5}, {s + 0.5}, 1, 1);
        ctx.cycle.first = false;
        ctx.cycle.more = false;
        ASSERT_NIL(node->next(ctx));
    }
    ASSERT_TRUE(wake.has_value());
    EXPECT_NEAR(
        static_cast<double>(wake.value()),
        static_cast<double>(secs(7)),
        static_cast<double>(x::telem::MILLISECOND.nanoseconds())
    );
}

/// @brief it should take the time again in the first cycle of a step when the step
/// before it stopped before its last cycle, as a step that uses up its loop budget
/// does.
TEST(JoinNode, TakesTheTimeAgainAfterAStepThatStoppedEarly) {
    Program setup(false, types::Kind::F64, true);
    std::int64_t now = 0;
    std::optional<std::int64_t> wake;
    ModuleConfig cfg;
    cfg.clock = 9;
    cfg.now = [&now] { return now; };
    cfg.wake = [&wake](const std::optional<std::int64_t> at) { wake = at; };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    for (int i = 0; i < 4; i++) {
        const auto s = static_cast<double>(i) / 2;
        now = secs(1) + i * secs(1) / 2;
        // The last frame has a sample of input 1 that waits for input 0, which leads.
        auto other = std::vector{s};
        if (i == 3) other.push_back(s + 0.25);
        setup.write(1, other, other, 0, 2);
        setup.write(0, {s}, {s}, 0, 1);
        // No step but the last one reaches its last cycle.
        ctx.cycle.more = i < 3;
        ASSERT_NIL(node->next(ctx));
    }
    ASSERT_TRUE(wake.has_value());
    // The first nanosecond past 1.5 s after the last arrival, at 2.5 s.
    EXPECT_EQ(wake.value(), secs(4) + 1);
}

/// @brief it should hold the newest sample of an arrival-timed input.
TEST(JoinNode, HoldsTheNewestSampleOfAnArrivalTimedInput) {
    Program setup(true);
    auto node = setup.create({});
    setup.write(1, {10, 20}, {100, 200});
    setup.write(0, {1, 2}, {1, 2});
    Counts counts;
    auto ctx = counts.context();
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{20, 20}));
}

/// @brief it should give an input with no sample to the missing hook at each pass that
/// finds one, and none once the input has a sample.
TEST(JoinNode, GivesAnInputWithNoSampleToTheMissingHook) {
    Program setup;
    std::vector<size_t> heard;
    ModuleConfig cfg;
    cfg.missing = [&](const std::span<const size_t> inputs) {
        heard.insert(heard.end(), inputs.begin(), inputs.end());
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(0, {1, 2}, {1, 2}, 0);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(heard, (std::vector<size_t>{1}));
    setup.write(0, {3}, {3}, 2);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(heard, (std::vector<size_t>{1, 1}));
    setup.write(1, {10}, {4});
    setup.write(0, {4}, {4}, 3);
    ASSERT_NIL(node->next(ctx));
    setup.write(0, {5}, {7200}, 4);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(heard, (std::vector<size_t>{1, 1}));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{10}));
}

/// @brief it should give an input to the missing hook once while a run of the same pass
/// waits for the next one.
TEST(JoinNode, GivesAMissingInputOnceWhileARunWaits) {
    Program setup;
    std::vector<size_t> heard;
    ModuleConfig cfg;
    cfg.missing = [&](const std::span<const size_t> inputs) {
        heard.insert(heard.end(), inputs.begin(), inputs.end());
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(1, {10, 20}, {16, 17});
    // The repeat of 16 s leaves a gap, which starts a second run.
    setup.write(0, {1, 2, 3, 4}, {10, 16, 16, 17}, 0);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{10}));
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{20}));
    EXPECT_EQ(heard, (std::vector<size_t>{1}));
}

/// @brief it should give no input to the missing hook while the read of stored samples
/// is pending, and give it once the read lands with no sample.
TEST(JoinNode, GivesNoMissingInputWhileTheReadIsPending) {
    Program setup;
    std::vector<size_t> heard;
    std::promise<std::vector<Stored>> promise;
    ModuleConfig cfg;
    cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
        return promise.get_future();
    };
    cfg.missing = [&](const std::span<const size_t> inputs) {
        heard.insert(heard.end(), inputs.begin(), inputs.end());
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(0, {1}, {1}, 0);
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(heard.empty());
    promise.set_value({});
    setup.write(0, {2}, {2}, 1);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(heard, (std::vector<size_t>{1}));
}

/// @brief returns the result of a read of input 1 that failed and can work later.
std::vector<Stored> fails_for_now() {
    std::vector<Stored> all(1);
    all[0].input = 1;
    all[0].err = x::errors::Error(x::errors::UNEXPECTED, "away");
    all[0].retry = true;
    return all;
}

/// @brief returns the result of a read that found value at second for input 1.
std::vector<Stored> one_stored(const double value, const double second) {
    std::vector<Stored> all;
    all.push_back({
        .input = 1,
        .parts = one_part({value}, {x::telem::Timestamp(secs(second))}),
        .err = x::errors::NIL,
    });
    return all;
}

/// @brief it should read the stored samples at the first stamp of an input with a time
/// of its own, not at the arrival of a sample of a channel with none, and stop the read
/// of each input before its first live sample.
TEST(JoinNode, OpensAtTheFirstStampOfATimedInput) {
    Program setup(true, types::Kind::F64, true, true);
    std::vector<std::pair<size_t, x::telem::Timestamp>> asked;
    ModuleConfig cfg;
    cfg.clock = 1;
    cfg.load = [&](const std::vector<Load> &loads,
                   const x::telem::Timestamp at,
                   const size_t count) {
        EXPECT_EQ(at, x::telem::Timestamp(secs(98)));
        EXPECT_EQ(count, LOOK_BACK);
        for (const auto &load: loads)
            asked.emplace_back(load.input, load.before);
        std::promise<std::vector<Stored>> promise;
        promise.set_value({});
        return promise.get_future();
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(1, {5}, {100});
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(asked.empty());
    setup.write(0, {1}, {98}, 0, 7);
    ASSERT_NIL(node->next(ctx));
    const std::vector<std::pair<size_t, x::telem::Timestamp>> want{
        {0, x::telem::Timestamp(secs(98))},
        {2, x::telem::TIMESTAMP_MAX},
    };
    EXPECT_EQ(asked, want);
}

/// @brief it should hold the other inputs at a stamp that waits for a read, so that the
/// stamp gets the samples of its own time.
TEST(JoinNode, HoldsALiveInputAtAStampThatWaits) {
    Program setup(false, types::Kind::F64, false, true);
    std::promise<std::vector<Stored>> promise;
    ModuleConfig cfg;
    cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
        return promise.get_future();
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(0, {1}, {10}, 0);
    setup.write(2, {100, 200}, {10, 11});
    ASSERT_NIL(node->next(ctx));
    setup.write(2, {300}, {12}, 2);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(counts.changed, 0U);
    promise.set_value(one_stored(7, 1));
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(0)->values<double>(), std::vector<double>{1});
    EXPECT_EQ(setup.output(1)->values<double>(), std::vector<double>{7});
    EXPECT_EQ(setup.output(2)->values<double>(), std::vector<double>{100});
    EXPECT_EQ(setup.output_time(0)->values<std::int64_t>(), std::vector{secs(10)});
}

/// @brief it should wait for no read once each input of it has a live sample.
TEST(JoinNode, WaitsNoMoreOnceTheInputHasALiveSample) {
    Program setup;
    std::promise<std::vector<Stored>> promise;
    ModuleConfig cfg;
    cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
        return promise.get_future();
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(0, {1}, {10}, 0);
    ASSERT_NIL(node->next(ctx));
    setup.write(1, {9}, {11});
    setup.write(0, {2}, {12}, 1);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(0)->values<double>(), std::vector<double>{2});
    EXPECT_EQ(setup.output(1)->values<double>(), std::vector<double>{9});
}

/// @brief it should ask for a wake while a stamp waits for a read, and give its output
/// at that wake with no new sample.
TEST(JoinNode, WakesUntilTheReadLands) {
    for (const bool automatic: {false, true}) {
        SCOPED_TRACE(automatic);
        Program setup(false, types::Kind::F64, automatic);
        std::promise<std::vector<Stored>> promise;
        std::int64_t now = secs(100);
        std::optional<std::int64_t> wake;
        ModuleConfig cfg;
        cfg.clock = 5;
        cfg.now = [&] { return now; };
        cfg.wake = [&](const std::optional<std::int64_t> at) { wake = at; };
        cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
            return promise.get_future();
        };
        auto node = setup.create(cfg);
        Counts counts;
        auto ctx = counts.context();
        setup.write(0, {1}, {10}, 0);
        ASSERT_NIL(node->next(ctx));
        EXPECT_EQ(wake, now + POLL_INTERVAL);
        EXPECT_EQ(counts.self, 1U);
        now += POLL_INTERVAL;
        ASSERT_NIL(node->next(ctx));
        EXPECT_EQ(wake, now + POLL_INTERVAL);
        EXPECT_EQ(counts.self, 2U);
        EXPECT_EQ(counts.changed, 0U);
        promise.set_value(one_stored(7, 1));
        now += POLL_INTERVAL;
        ASSERT_NIL(node->next(ctx));
        EXPECT_EQ(wake, std::nullopt);
        EXPECT_EQ(setup.output(1)->values<double>(), std::vector<double>{7});
        EXPECT_EQ(setup.output_time(0)->values<std::int64_t>(), std::vector{secs(10)});
    }
}

/// @brief it should end the wait with no output, and give the missing input, in the
/// pass that sees that the read failed.
TEST(JoinNode, EndsTheWaitWhenTheReadFails) {
    for (const bool automatic: {false, true})
        for (const bool retry: {false, true}) {
            SCOPED_TRACE(testing::Message() << automatic << " " << retry);
            Program setup(false, types::Kind::F64, automatic);
            std::promise<std::vector<Stored>> promise;
            std::vector<size_t> missing;
            std::optional<std::int64_t> wake;
            ModuleConfig cfg;
            cfg.clock = 5;
            cfg.now = [] { return std::int64_t{0}; };
            cfg.retry_interval = x::telem::SECOND;
            cfg.wake = [&](const std::optional<std::int64_t> at) { wake = at; };
            cfg.missing = [&](const std::span<const size_t> inputs) {
                missing.insert(missing.end(), inputs.begin(), inputs.end());
            };
            cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
                return promise.get_future();
            };
            auto node = setup.create(cfg);
            Counts counts;
            auto ctx = counts.context();
            setup.write(0, {1, 2}, {10, 12}, 0);
            ASSERT_NIL(node->next(ctx));
            EXPECT_TRUE(missing.empty());
            auto failed = fails_for_now();
            failed[0].retry = retry;
            promise.set_value(std::move(failed));
            ASSERT_NIL(node->next(ctx));
            EXPECT_EQ(missing, std::vector<size_t>{1});
            EXPECT_EQ(wake, std::nullopt);
            EXPECT_EQ(counts.changed, 0U);
            setup.write(1, {9}, {13});
            setup.write(0, {3}, {13}, 2);
            ASSERT_NIL(node->next(ctx));
            EXPECT_EQ(setup.output(0)->values<double>(), std::vector<double>{3});
            EXPECT_EQ(
                setup.output_time(0)->values<std::int64_t>(),
                std::vector{secs(13)}
            );
        }
}

/// @brief it should keep the newest 65,536 samples that wait for a read, and pass the
/// ones before them with no output.
TEST(JoinNode, KeepsTheNewestSamplesOfALongWait) {
    constexpr size_t MORE = 10;
    for (const bool automatic: {false, true}) {
        SCOPED_TRACE(automatic);
        Program setup(false, types::Kind::F64, automatic);
        std::promise<std::vector<Stored>> promise;
        ModuleConfig cfg;
        cfg.clock = 5;
        cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
            return promise.get_future();
        };
        auto node = setup.create(cfg);
        Counts counts;
        auto ctx = counts.context();
        std::vector<double> values(MOST + MORE);
        for (size_t k = 0; k < values.size(); k++)
            values[k] = static_cast<double>(k);
        auto seconds = values;
        for (auto &s: seconds)
            s = 10 + s / 1024;
        const auto split = static_cast<std::ptrdiff_t>(MOST);
        setup.write(
            0,
            {values.begin(), values.begin() + split},
            {seconds.begin(), seconds.begin() + split},
            0,
            1
        );
        ASSERT_NIL(node->next(ctx));
        setup.write(
            0,
            {values.begin() + split, values.end()},
            {seconds.begin() + split, seconds.end()},
            MOST,
            1
        );
        ASSERT_NIL(node->next(ctx));
        EXPECT_EQ(counts.changed, 0U);
        promise.set_value(one_stored(7, 1));
        std::vector<double> got;
        for (size_t changed = 0;; changed = counts.changed) {
            ASSERT_NIL(node->next(ctx));
            if (counts.changed == changed) break;
            const auto part = setup.output(0)->values<double>();
            got.insert(got.end(), part.begin(), part.end());
        }
        EXPECT_EQ(got, std::vector(values.begin() + MORE, values.end()));
    }
}

/// @brief it should start the read of stored samples at the first stamp of the primary,
/// for each other input with a clock, and load them once the read lands.
TEST(JoinNode, LoadsStoredSamplesOnceTheReadLands) {
    Program setup;
    std::vector<std::pair<std::vector<Load>, x::telem::Timestamp>> asked;
    std::promise<std::vector<Stored>> promise;
    ModuleConfig cfg;
    cfg.load = [&](const std::vector<Load> &loads,
                   const x::telem::Timestamp at,
                   const size_t) {
        asked.emplace_back(loads, at);
        return promise.get_future();
    };
    auto node = setup.create(cfg);
    EXPECT_TRUE(asked.empty());
    Counts counts;
    auto ctx = counts.context();
    ASSERT_NIL(node->next(ctx));
    EXPECT_TRUE(asked.empty());
    setup.write(0, {1}, {18}, 0);
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(asked.size(), 1U);
    ASSERT_EQ(asked[0].first.size(), 1U);
    EXPECT_EQ(asked[0].first[0].input, 1U);
    EXPECT_EQ(asked[0].first[0].before, x::telem::TIMESTAMP_MAX);
    EXPECT_EQ(asked[0].second, x::telem::Timestamp(secs(18)));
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
        .parts = one_part(stored, ts),
        .err = x::errors::NIL,
    });
    promise.set_value(std::move(result));
    setup.write(0, {2}, {19}, 1);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(asked.size(), 1U);
    EXPECT_EQ(setup.output(0)->values<double>(), (std::vector<double>{1, 2}));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{18, 18}));
    EXPECT_EQ(
        setup.output_time(0)->values<std::int64_t>(),
        (std::vector{secs(18), secs(19)})
    );
    EXPECT_TRUE(counts.errors.empty());
}

/// @brief it should convert a stored sample to the type that the join reads, as for a
/// JSON or a UUID channel, which an Arc reads as strings.
TEST(JoinNode, ConvertsStoredSamplesToTheTypeOfTheInput) {
    const auto id = x::uuid::create();
    x::telem::Series ids(x::telem::UUID_T, 1);
    ids.write(id.data(), 1);
    std::vector<std::pair<x::telem::Series, std::string>> cases;
    cases.emplace_back(
        x::telem::Series(std::vector<std::string>{R"({"a":1})"}, x::telem::JSON_T),
        R"({"a":1})"
    );
    cases.emplace_back(std::move(ids), id.to_string());
    for (auto &[data, want]: cases) {
        Program setup(false, types::Kind::String);
        std::promise<std::vector<Stored>> promise;
        ModuleConfig cfg;
        cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
            return promise.get_future();
        };
        auto node = setup.create(cfg);
        std::vector<Stored> result(1);
        result[0].input = 1;
        result[0].parts.push_back(
            {std::move(data), x::telem::Series(x::telem::Timestamp(secs(1)))}
        );
        promise.set_value(std::move(result));
        Counts counts;
        auto ctx = counts.context();
        setup.write(0, {1}, {2}, 0);
        ASSERT_NIL(node->next(ctx));
        EXPECT_TRUE(counts.errors.empty());
        ASSERT_NE(setup.output(1), nullptr);
        EXPECT_EQ(setup.output(1)->strings(), std::vector<std::string>{want});
    }
}

/// @brief it should hold a stored sample until the first live one of an input whose
/// push comes before the read lands.
TEST(JoinNode, LoadsStoredSamplesUpToALiveSampleThatCameFirst) {
    Program setup;
    std::promise<std::vector<Stored>> promise;
    std::vector<size_t> failed;
    std::vector<Load> asked;
    ModuleConfig cfg;
    cfg.load = [&](const std::vector<Load> &loads, x::telem::Timestamp, size_t) {
        asked = loads;
        return promise.get_future();
    };
    cfg.failed = [&](const size_t input, const x::errors::Error &, bool) {
        failed.push_back(input);
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(1, {50}, {1.4});
    setup.write(0, {1}, {1}, 0);
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(asked.size(), 1U);
    EXPECT_EQ(asked[0].before, x::telem::Timestamp(secs(1.4)));
    std::vector<Stored> result;
    result.push_back({
        .input = 1,
        .parts = one_part(
            {5, 11, 99},
            {x::telem::Timestamp(secs(0.5)),
             x::telem::Timestamp(secs(1.1)),
             x::telem::Timestamp(secs(1.4))}
        ),
        .err = x::errors::NIL,
    });
    promise.set_value(std::move(result));
    setup.write(0, {2, 3}, {1.2, 1.5}, 1);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{11, 50}));
    EXPECT_TRUE(counts.errors.empty());
    EXPECT_TRUE(failed.empty());
}

/// @brief it should read nothing for an input that has a live sample at or before the
/// first stamp of the primary.
TEST(JoinNode, ReadsNothingForAnInputWithALiveSample) {
    Program setup;
    size_t reads = 0;
    ModuleConfig cfg;
    cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
        reads++;
        return std::future<std::vector<Stored>>();
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(1, {50}, {1});
    setup.write(0, {1}, {1}, 0);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{50}));
    EXPECT_EQ(reads, 0U);
}

/// @brief it should read an input again after a failure that can end, no sooner than
/// retry_interval later, and hold the sample that the new read gives.
TEST(JoinNode, ReadsAgainAfterAFailureThatCanEnd) {
    constexpr std::int64_t INTERVAL = 5;
    Program setup;
    std::int64_t now = 0;
    size_t reads = 0;
    std::vector<bool> retries;
    ModuleConfig cfg;
    cfg.now = [&] { return now; };
    cfg.retry_interval = x::telem::TimeSpan(INTERVAL);
    cfg.load = [&](const std::vector<Load> &loads, x::telem::Timestamp, size_t) {
        EXPECT_EQ(loads.size(), 1U);
        EXPECT_EQ(loads.at(0).input, 1U);
        std::promise<std::vector<Stored>> promise;
        Stored stored{.input = 1};
        if (reads++ == 0) {
            stored.err = x::errors::Error(x::errors::UNEXPECTED, "away");
            stored.retry = true;
        } else
            stored.parts.push_back(
                {x::telem::Series(std::vector<double>{7}),
                 x::telem::Series(std::vector{x::telem::Timestamp(x::telem::SECOND)})}
            );
        std::vector<Stored> all;
        all.push_back(std::move(stored));
        promise.set_value(std::move(all));
        return promise.get_future();
    };
    cfg.failed = [&](const size_t, const x::errors::Error &, const bool retry) {
        retries.push_back(retry);
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(0, {1}, {2}, 0);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(retries, std::vector<bool>{true});
    now = INTERVAL - 1;
    setup.write(0, {2}, {3}, 1);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(reads, 1);
    now = INTERVAL;
    setup.write(0, {3}, {4}, 2);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(reads, 2);
    EXPECT_EQ(retries.size(), 1);
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{7}));
}

/// @brief it should give no output to a sample whose read failed, and read again for a
/// later one, which waits for that read and gets its output.
TEST(JoinNode, GivesTheNextSampleAnOutputAfterAFailedRead) {
    constexpr std::int64_t INTERVAL = 5;
    Program setup;
    std::int64_t now = 0;
    size_t reads = 0;
    std::promise<std::vector<Stored>> second;
    ModuleConfig cfg;
    cfg.now = [&] { return now; };
    cfg.retry_interval = x::telem::TimeSpan(INTERVAL);
    cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
        if (reads++ > 0) return second.get_future();
        std::promise<std::vector<Stored>> first;
        first.set_value(fails_for_now());
        return first.get_future();
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(0, {50}, {10}, 0);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(counts.changed, 0U);
    now = INTERVAL;
    setup.write(0, {60}, {11}, 1);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(reads, 2U);
    EXPECT_EQ(counts.changed, 0U);
    std::vector<Stored> stored;
    stored.push_back({
        .input = 1,
        .parts = one_part({7}, {x::telem::Timestamp(x::telem::SECOND)}),
        .err = x::errors::NIL,
    });
    second.set_value(std::move(stored));
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(counts.changed, 2U);
    EXPECT_EQ(setup.output(0)->values<double>(), std::vector<double>{60});
    EXPECT_EQ(setup.output(1)->values<double>(), std::vector<double>{7});
    EXPECT_EQ(setup.output_time(0)->values<std::int64_t>(), std::vector{secs(11)});
}

/// @brief it should not read an input again that had a live sample after its read
/// failed, and hold that sample.
TEST(JoinNode, ReadsNoInputAgainThatHadALiveSample) {
    Program setup;
    size_t reads = 0;
    ModuleConfig cfg;
    cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
        reads++;
        std::promise<std::vector<Stored>> promise;
        promise.set_value(fails_for_now());
        return promise.get_future();
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(0, {1}, {2}, 0);
    ASSERT_NIL(node->next(ctx));
    setup.write(1, {9}, {3});
    setup.write(0, {2}, {4}, 1);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(reads, 1);
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{9}));
}

/// @brief it should keep a live sample that came before the stored ones of a second
/// read landed.
TEST(JoinNode, KeepsALiveSampleWhenASecondReadLandsAfterIt) {
    Program setup;
    size_t reads = 0;
    std::promise<std::vector<Stored>> second;
    ModuleConfig cfg;
    cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
        if (reads++ > 0) return second.get_future();
        std::promise<std::vector<Stored>> first;
        first.set_value(fails_for_now());
        return first.get_future();
    };
    auto node = setup.create(cfg);
    Counts counts;
    auto ctx = counts.context();
    setup.write(0, {1}, {2}, 0);
    ASSERT_NIL(node->next(ctx));
    setup.write(0, {2}, {3}, 1);
    ASSERT_NIL(node->next(ctx));
    ASSERT_EQ(reads, 2);
    setup.write(1, {9}, {4});
    setup.write(0, {3}, {5}, 2);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{9}));
    Stored stored{.input = 1};
    stored.parts.push_back(
        {x::telem::Series(std::vector<double>{7}),
         x::telem::Series(std::vector{x::telem::Timestamp(x::telem::SECOND)})}
    );
    std::vector<Stored> all;
    all.push_back(std::move(stored));
    second.set_value(std::move(all));
    setup.write(0, {4}, {6}, 3);
    ASSERT_NIL(node->next(ctx));
    EXPECT_EQ(setup.output(1)->values<double>(), (std::vector<double>{9}));
}

/// @brief it should give the input of a failed read to the failed hook.
TEST(JoinNode, GivesAFailedReadToTheFailedHook) {
    Program setup;
    std::promise<std::vector<Stored>> promise;
    std::vector<size_t> failed;
    ModuleConfig cfg;
    cfg.load = [&](const std::vector<Load> &, x::telem::Timestamp, size_t) {
        return promise.get_future();
    };
    cfg.failed = [&](const size_t input, const x::errors::Error &, bool) {
        failed.push_back(input);
    };
    auto node = setup.create(cfg);
    std::vector<Stored> result;
    result.push_back({
        .input = 1,
        .parts = {},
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
