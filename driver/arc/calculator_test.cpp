// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <cstdint>
#include <fstream>
#include <functional>
#include <future>
#include <memory>
#include <mutex>
#include <numeric>
#include <string>
#include <thread>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include "wasmtime/wat.hh"

#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/runtime/testutil/module.h"
#include "driver/arc/calculator.h"
#include "driver/arc/task.h"

namespace driver::arc {
class CalculatorTest : public ::testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client;

    void SetUp() override {
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
    }

    /// @brief creates a virtual int64 channel.
    [[nodiscard]] synnax::channel::Channel create_base(const std::string &name) const {
        return ASSERT_NIL_P(this->client->channels.create(
            make_unique_channel_name(name),
            x::telem::INT64_T,
            true
        ));
    }

    /// @brief creates a calculated channel that returns expression.
    [[nodiscard]] synnax::channel::Channel
    create_calculated(const std::string &name, const std::string &expression) const {
        return ASSERT_NIL_P(create_calculated_channel(
            *this->client,
            make_unique_channel_name(name),
            "return " + expression
        ));
    }

    /// @brief creates a stored int64 channel.
    [[nodiscard]] synnax::channel::Channel
    create_stored(const std::string &name) const {
        return ASSERT_NIL_P(this->client->channels.create(
            make_unique_channel_name(name),
            x::telem::INT64_T,
            false
        ));
    }

    /// @brief loads a calculator for a program that reads ch.
    [[nodiscard]] Calculator load(
        const synnax::channel::Channel &ch,
        const std::int64_t loop_budget = ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        ::arc::runtime::scheduler::ErrorHandler on_error =
            ::arc::runtime::scheduler::noop_handler,
        std::function<void(const common::Warning &)> missing = nullptr
    ) const {
        const auto calculations = ASSERT_NIL_P(
            this->client->arcs.calculations({ch.key})
        );
        EXPECT_TRUE(calculations.omitted.empty());
        const ::arc::runtime::Config cfg{
            .retrieve_channels = [client = this->client](
                                     const std::vector<::arc::types::ChannelKey> &keys
                                 )
                -> std::
                    pair<std::vector<::arc::stl::channels::Digest>, x::errors::Error> {
                        auto [channels, err] = client->channels.retrieve(keys);
                        if (err) return {{}, err};
                        std::vector<::arc::stl::channels::Digest> digests;
                        for (const auto &c: channels)
                            digests.push_back(digest_of(c));
                        return {digests, x::errors::NIL};
                    },
            .report = [](const std::string &, const std::string &) {},
            .loop_budget = loop_budget,
        };
        return ASSERT_NIL_P(
            Calculator::load(
                calculations.calculations,
                cfg,
                {.on_error = std::move(on_error), .missing = std::move(missing)}
            )
        );
    }
};

/// @brief it should warn one time when a unit conversion stops at the bounds of its
/// type.
TEST_F(CalculatorTest, WarnsOnceOfAUnitConversionThatStopsAtItsBounds) {
    const auto base = this->create_base("calc_base");
    const auto calc = this->create_calculated(
        "calc_overflow",
        "i64(i8 s(i8 min(" + base.name + ")))"
    );
    std::vector<common::Warning> warnings;
    auto calculator = this->load(
        calc,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        [](const ::arc::ir::Node &, const x::errors::Error &err) {
            ADD_FAILURE() << err;
        },
        [&warnings](const common::Warning &w) { warnings.push_back(w); }
    );
    auto stamp = x::telem::Timestamp::now();
    std::uint32_t sample = 0;
    const auto compute = [&](const std::int64_t minutes) {
        constexpr std::uint32_t clock = 900;
        x::telem::Series data(minutes);
        data.clock = clock;
        stamp = stamp + x::telem::SECOND;
        x::telem::Series time(stamp);
        time.clock = clock;
        // The runtime drops a sample at an alignment that it already took.
        data.alignment = x::telem::Alignment(1, sample++);
        time.alignment = data.alignment;
        x::telem::Frame frame(1);
        frame.emplace(base.key, std::move(data));
        frame.emplace_time(x::telem::NO_GROUP, std::move(time));
        calculator.compute(frame);
        EXPECT_TRUE(frame.contains(calc.key));
        return frame.contains(calc.key) ? frame.at<std::int64_t>(calc.key, 0) : 0;
    };
    EXPECT_EQ(compute(2), 120);
    // The first compute sends that nothing is wrong.
    ASSERT_EQ(warnings.size(), 1U);
    EXPECT_TRUE(warnings[0].empty());
    EXPECT_EQ(compute(3), 127);
    EXPECT_EQ(compute(-3), -128);
    ASSERT_EQ(warnings.size(), 2U);
    EXPECT_EQ(
        warnings[1],
        (common::Warning{
            "A value does not fit in its unit",
            "A unit conversion in " + calc.name +
                " gave a value past the limit of its type, so it used the limit. Use a "
                "wider type, such as i64, or a larger unit."
        })
    );
}

/// @brief it should compute a calculated channel from its base input.
TEST_F(CalculatorTest, ComputesFromBaseInput) {
    const auto base = this->create_base("calc_base");
    const auto calc = this->create_calculated("calc", base.name + " * 2");
    auto calculator = this->load(calc);
    x::telem::Frame frame(base.key, x::telem::Series(static_cast<int64_t>(3)));
    calculator.compute(frame);
    ASSERT_EQ(frame.at<int64_t>(calc.key, 0), 6);
}

/// @brief it should compute nested calculated channels in dependency order.
TEST_F(CalculatorTest, ComputesNestedInDependencyOrder) {
    const auto base = this->create_base("calc_base");
    const auto inner = this->create_calculated("calc_inner", base.name + " + 1");
    const auto outer = this->create_calculated("calc_outer", inner.name + " * 2");
    auto calculator = this->load(outer);
    x::telem::Frame frame(base.key, x::telem::Series(static_cast<int64_t>(3)));
    calculator.compute(frame);
    ASSERT_EQ(frame.at<int64_t>(inner.key, 0), 4);
    ASSERT_EQ(frame.at<int64_t>(outer.key, 0), 8);
}

/// @brief it should stream only the input, and give the results of calculations over
/// the input, one nested in the other, the times of the input.
TEST_F(CalculatorTest, TimesNestedResultsByTheTimesOfTheInput) {
    constexpr std::uint32_t CLOCK = 900;
    const auto base = this->create_stored("calc_timed");
    const auto inner = this->create_calculated("calc_timed_inner", base.name + " + 1");
    const auto outer = this->create_calculated("calc_timed_outer", inner.name + " * 2");
    auto calculator = this->load(outer);
    EXPECT_EQ(
        calculator.streamed({outer.key}),
        std::vector<::arc::types::ChannelKey>{base.key}
    );
    x::telem::Series data(std::vector<std::int64_t>{3, 4});
    x::telem::Series time(
        std::vector{x::telem::Timestamp(100), x::telem::Timestamp(200)}
    );
    data.alignment = time.alignment = x::telem::Alignment(1, 0);
    data.clock = time.clock = CLOCK;
    x::telem::Frame frame(base.key, std::move(data));
    frame.emplace_time(x::telem::NO_GROUP, std::move(time));
    calculator.compute(frame);
    ASSERT_EQ(frame.at<int64_t>(outer.key, 1), 10);
    ASSERT_NE(frame.times, nullptr);
    ASSERT_EQ(frame.times->size(), 1);
    const auto &held = frame.times->front().series;
    EXPECT_EQ(held.clock, CLOCK);
    EXPECT_EQ(held.values<std::int64_t>(), std::vector<std::int64_t>({100, 200}));
}

/// @brief it should compute nothing until a frame holds every input of the
/// calculation.
TEST_F(CalculatorTest, WaitsForMissingInputs) {
    const auto a = this->create_base("calc_a");
    const auto b = this->create_base("calc_b");
    const auto calc = this->create_calculated("calc_sum", a.name + " + " + b.name);
    auto calculator = this->load(calc);
    x::telem::Frame first(a.key, x::telem::Series(static_cast<int64_t>(3)));
    calculator.compute(first);
    ASSERT_FALSE(first.contains(calc.key));
    x::telem::Frame second(b.key, x::telem::Series(static_cast<int64_t>(4)));
    calculator.compute(second);
    ASSERT_EQ(second.at<int64_t>(calc.key, 0), 7);
}

/// @brief it should load a calculation over channels on two clocks, and pair their
/// samples by sample time.
TEST_F(CalculatorTest, JoinsInputsOfTwoClocksBySampleTime) {
    const auto a = this->create_stored("calc_a");
    const auto b = this->create_stored("calc_b");
    const auto calc = this->create_calculated("calc_sum", a.name + " + " + b.name);
    auto calculator = this->load(calc);
    const auto stamp = x::telem::Timestamp::now();
    x::telem::Frame frame(2);
    for (const auto &[key, clock, value]: {
             std::tuple{a.key, 900U, std::int64_t{3}},
             std::tuple{b.key, 901U, std::int64_t{4}},
         }) {
        x::telem::Series data(value);
        data.clock = clock;
        x::telem::Series time(stamp);
        time.clock = clock;
        frame.emplace(key, std::move(data));
        frame.emplace_time(x::telem::NO_GROUP, std::move(time));
    }
    calculator.compute(frame);
    ASSERT_EQ(frame.at<int64_t>(calc.key, 0), 7);
}

/// @brief it should compute only from the inputs it read since the last reset.
TEST_F(CalculatorTest, ResetDropsEarlierInputs) {
    const auto a = this->create_base("calc_a");
    const auto b = this->create_base("calc_b");
    const auto calc = this->create_calculated("calc_sum", a.name + " + " + b.name);
    auto calculator = this->load(calc);
    x::telem::Frame first(a.key, x::telem::Series(static_cast<int64_t>(3)));
    calculator.compute(first);
    ASSERT_NIL(calculator.reset());
    x::telem::Frame second(b.key, x::telem::Series(static_cast<int64_t>(4)));
    calculator.compute(second);
    ASSERT_FALSE(second.contains(calc.key));
}

/// @brief it should stream the base inputs in place of the calculated channels.
TEST_F(CalculatorTest, StreamsBaseInputs) {
    const auto base = this->create_base("calc_base");
    const auto other = this->create_base("calc_other");
    const auto inner = this->create_calculated("calc_inner", base.name + " + 1");
    const auto outer = this->create_calculated("calc_outer", inner.name + " * 2");
    const auto calculator = this->load(outer);
    ASSERT_EQ(
        calculator.streamed({outer.key, other.key}),
        std::vector({std::min(base.key, other.key), std::max(base.key, other.key)})
    );
}

/// @brief it should leave a frame that holds no input of a calculation unchanged.
TEST_F(CalculatorTest, SkipsFrameWithoutInputs) {
    const auto base = this->create_base("calc_base");
    const auto other = this->create_base("calc_other");
    const auto calc = this->create_calculated("calc", base.name + " * 2");
    auto calculator = this->load(calc);
    x::telem::Frame frame(other.key, x::telem::Series(static_cast<int64_t>(3)));
    calculator.compute(frame);
    ASSERT_EQ(frame.size(), 1);
}

/// @brief it should report at most one error a second from a failing calculation.
TEST_F(CalculatorTest, ThrottlesErrors) {
    const auto base = this->create_base("calc_base");
    const auto calc = this->create_calculated("calc", base.name + " * 2");
    int errors = 0;
    auto calculator = this->load(
        calc,
        1,
        [&](const ::arc::ir::Node &, const x::errors::Error &) { errors++; }
    );
    for (int i = 0; i < 5; i++) {
        x::telem::Frame frame(base.key, x::telem::Series(static_cast<int64_t>(i)));
        calculator.compute(frame);
    }
    ASSERT_EQ(errors, 1);
}

namespace {
/// @brief the base channel of the calculations below.
constexpr ::arc::types::ChannelKey BASE = 1;
/// @brief the clock of BASE and of every channel that reads it.
constexpr std::uint32_t CLOCK = 2;
/// @brief a stored channel on no clock of its own.
constexpr ::arc::types::ChannelKey PLAIN = 3;
/// @brief a calculated channel that reads BASE.
constexpr ::arc::types::ChannelKey CALC = 10;
/// @brief a calculated channel that reads CALC.
constexpr ::arc::types::ChannelKey OUTER = 20;
/// @brief a calculated channel of timestamps.
constexpr ::arc::types::ChannelKey STAMPS = 30;
/// @brief the first of the calculated channels of a spec that makes many of them.
constexpr ::arc::types::ChannelKey MANY = 1000;

/// @brief returns a FLOAT64 param named name.
::arc::types::Param f64_param(const std::string &name) {
    ::arc::types::Param p;
    p.name = name;
    p.type.kind = ::arc::types::Kind::F64;
    return p;
}

/// @brief returns the channel param of an on or a write node over ch.
::arc::types::Param channel_param(const ::arc::types::ChannelKey ch) {
    ::arc::types::Param p;
    p.name = "channel";
    p.type.kind = ::arc::types::Kind::U32;
    p.value = ch;
    return p;
}

std::int64_t secs(const double s) {
    return static_cast<std::int64_t>(
        s * static_cast<double>(x::telem::SECOND.nanoseconds())
    );
}

/// @brief returns a param named name of kind with value.
::arc::types::Param
valued_param(const std::string &name, const ::arc::types::Kind kind, x::json::json v) {
    ::arc::types::Param p;
    p.name = name;
    p.type.kind = kind;
    p.value = std::move(v);
    return p;
}

/// @brief returns the compiled calculation of out from in through a node of type op,
/// such as `neg` for `return -in` or `avg` for `return avg(in)`.
synnax::arc::Calculation calculation(
    const ::arc::types::ChannelKey in,
    const ::arc::types::ChannelKey out,
    const std::string &op
) {
    ::arc::ir::Node on;
    on.key = "on";
    on.type = "on";
    on.inputs.push_back(channel_param(in));
    on.outputs.push_back(f64_param(::arc::ir::default_output_param));
    on.channels.read[in] = "channel";
    ::arc::ir::Node write;
    write.key = "write";
    write.type = "write";
    write.inputs.push_back(f64_param(::arc::ir::default_input_param));
    write.inputs.push_back(channel_param(out));
    write.outputs.push_back(f64_param(::arc::ir::default_output_param));
    write.channels.write[out] = "channel";
    synnax::arc::Calculation c{.channel = out, .primary = in};
    c.program.root.mode = ::arc::ir::ScopeMode::Parallel;
    c.program.root.liveness = ::arc::ir::Liveness::Always;
    c.program.nodes.push_back(on);
    ::arc::ir::Node calc;
    calc.key = "calc";
    calc.type = op;
    calc.inputs.push_back(f64_param(::arc::ir::default_input_param));
    calc.outputs.push_back(f64_param(::arc::ir::default_output_param));
    c.program.nodes.push_back(calc);
    c.program.nodes.push_back(write);
    c.program.edges.emplace_back(
        ::arc::ir::Handle{"on", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"calc", ::arc::ir::default_input_param},
        ::arc::ir::EdgeKind::Continuous
    );
    c.program.edges.emplace_back(
        ::arc::ir::Handle{"calc", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"write", ::arc::ir::default_input_param},
        ::arc::ir::EdgeKind::Continuous
    );
    for (const auto &key: {"on", "calc", "write"})
        c.program.root.strata.push_back({::arc::ir::node_member(key)});
    c.program.wasm = ::arc::runtime::testutil::empty_wasm();
    return c;
}

/// @brief returns the param named name of the Arc timestamp type.
::arc::types::Param timestamp_param(const std::string &name) {
    ::arc::types::Param p;
    p.name = name;
    p.type.kind = ::arc::types::Kind::I64;
    ::arc::types::Unit unit;
    unit.dimensions.time = 1;
    unit.scale = 1;
    unit.name = "ns";
    p.type.unit = unit;
    return p;
}

/// @brief returns the compiled calculation `return time.of(in)` into out: a time.of
/// node on in feeds the hidden timestamp input of the function beside the value of in.
synnax::arc::Calculation time_of_calculation(
    const ::arc::types::ChannelKey in,
    const ::arc::types::ChannelKey out
) {
    synnax::arc::Calculation c{.channel = out, .primary = in};
    auto &prog = c.program;
    prog.root.mode = ::arc::ir::ScopeMode::Parallel;
    prog.root.liveness = ::arc::ir::Liveness::Always;
    ::arc::ir::Node on;
    on.key = "on";
    on.type = "on";
    on.inputs.push_back(channel_param(in));
    on.outputs.push_back(f64_param(::arc::ir::default_output_param));
    on.channels.read[in] = "channel";
    ::arc::ir::Node of;
    of.key = "of";
    of.type = "time.of";
    of.inputs.push_back(channel_param(in));
    of.outputs.push_back(timestamp_param(::arc::ir::default_output_param));
    of.channels.read[in] = "channel";
    ::arc::ir::Function fn{.key = "calculation"};
    fn.inputs.push_back(f64_param("in"));
    fn.inputs.push_back(timestamp_param("in_time"));
    fn.outputs.push_back(timestamp_param(::arc::ir::default_output_param));
    ::arc::ir::Node calc;
    calc.key = "calculation";
    calc.type = "calculation";
    calc.inputs = fn.inputs;
    calc.outputs = fn.outputs;
    ::arc::ir::Node write;
    write.key = "write";
    write.type = "write";
    write.inputs.push_back(timestamp_param(::arc::ir::default_input_param));
    write.inputs.push_back(channel_param(out));
    write.outputs.push_back(timestamp_param(::arc::ir::default_output_param));
    write.channels.write[out] = "channel";
    prog.functions.push_back(fn);
    for (const auto &n: {on, of, calc, write})
        prog.nodes.push_back(n);
    prog.edges.emplace_back(
        ::arc::ir::Handle{"on", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"calculation", "in"},
        ::arc::ir::EdgeKind::Continuous
    );
    prog.edges.emplace_back(
        ::arc::ir::Handle{"of", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"calculation", "in_time"},
        ::arc::ir::EdgeKind::Continuous
    );
    prog.edges.emplace_back(
        ::arc::ir::Handle{"calculation", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"write", ::arc::ir::default_input_param},
        ::arc::ir::EdgeKind::Continuous
    );
    prog.root.strata.push_back(
        {::arc::ir::node_member("on"), ::arc::ir::node_member("of")}
    );
    for (const auto &key: {"calculation", "write"})
        prog.root.strata.push_back({::arc::ir::node_member(key)});
    prog.wasm = wasmtime::wat2wasm(R"((module
        (memory (export "memory") 1)
        (global (export "$loop_budget") (mut i64) (i64.const 0))
        (func (export "calculation") (param f64 i64) (result i64) (local.get 1))
    ))")
                    .unwrap();
    return c;
}

/// @brief loads a calculator for calculations with no Core. CALC, OUTER, and STAMPS are
/// virtual, as calculated channels are.
Calculator load_local(
    const std::vector<synnax::arc::Calculation> &calculations,
    ::arc::runtime::scheduler::ErrorHandler on_error =
        ::arc::runtime::scheduler::noop_handler,
    x::telem::NowFunc now = nullptr
) {
    const ::arc::runtime::Config cfg{
        .retrieve_channels = [](const std::vector<::arc::types::ChannelKey> &keys)
            -> std::pair<std::vector<::arc::stl::channels::Digest>, x::errors::Error> {
            const std::
                unordered_map<::arc::types::ChannelKey, ::arc::stl::channels::Digest>
                    all{
                        {BASE, {.key = BASE, .data_type = x::telem::FLOAT64_T}},
                        {PLAIN, {.key = PLAIN, .data_type = x::telem::FLOAT64_T}},
                        {CALC,
                         {.key = CALC,
                          .data_type = x::telem::FLOAT64_T,
                          .is_virtual = true}},
                        {OUTER,
                         {.key = OUTER,
                          .data_type = x::telem::FLOAT64_T,
                          .is_virtual = true}},
                        {STAMPS,
                         {.key = STAMPS,
                          .data_type = x::telem::TIMESTAMP_T,
                          .is_virtual = true}},
            };
            std::vector<::arc::stl::channels::Digest> found;
            found.reserve(keys.size());
            for (const auto key: keys) {
                if (key < MANY) {
                    found.push_back(all.at(key));
                    continue;
                }
                auto digest = all.at(CALC);
                digest.key = key;
                found.push_back(digest);
            }
            return {found, x::errors::NIL};
        },
        .now = std::move(now),
        .report = [](const std::string &, const std::string &) {},
    };
    return ASSERT_NIL_P(
        Calculator::load(calculations, cfg, {.on_error = std::move(on_error)})
    );
}

/// @brief returns a frame of BASE values and their times, both at alignment 0 of
/// stretch 1 and on CLOCK, as the Core streams them.
x::telem::Frame base_frame() {
    x::telem::Series data(std::vector{1.0, 2.0, 3.0});
    data.alignment = x::telem::Alignment(1, 0);
    data.clock = CLOCK;
    x::telem::Series time(std::vector<std::int64_t>{100, 200, 300});
    time.alignment = x::telem::Alignment(1, 0);
    time.clock = CLOCK;
    x::telem::Frame frame(BASE, std::move(data));
    frame.emplace_time(x::telem::NO_GROUP, std::move(time));
    return frame;
}

/// @brief returns the times that frame holds beside its channels for the last series of
/// key: the last time on the clock of that series with the same bounds.
std::vector<std::int64_t>
times_of(const x::telem::Frame &frame, const ::arc::types::ChannelKey key) {
    const x::telem::Series *data = nullptr;
    for (size_t i = 0; i < frame.size(); i++)
        if (frame.channels->at(i) == key) data = &frame.series->at(i);
    if (data == nullptr) return {};
    std::vector<std::int64_t> times;
    if (frame.times == nullptr) return times;
    for (const auto &[_, s]: *frame.times)
        if (s.clock == data->clock && s.alignment == data->alignment &&
            s.size() == data->size())
            times = s.values<std::int64_t>();
    return times;
}

/// @brief returns the clocks of the series that frame holds for key.
std::vector<std::uint32_t>
clocks_of(const x::telem::Frame &frame, const ::arc::types::ChannelKey key) {
    std::vector<std::uint32_t> clocks;
    for (size_t i = 0; i < frame.size(); i++)
        if (frame.channels->at(i) == key) clocks.push_back(frame.series->at(i).clock);
    return clocks;
}
}

/// @brief it should give a calculated result and its time the clock of its input, so
/// that an on of the result reads the time of the inputs.
TEST(CalculatorClockTest, GivesAPlainResultTheClockOfItsInput) {
    auto calculator = load_local({calculation(BASE, CALC, "neg")});
    auto frame = base_frame();
    calculator.compute(frame);
    ASSERT_EQ(frame.at<double>(CALC, 2), -3.0);
    EXPECT_EQ(clocks_of(frame, CALC), std::vector<std::uint32_t>{CLOCK});
    EXPECT_EQ(times_of(frame, CALC), std::vector<std::int64_t>({100, 200, 300}));
}

/// @brief returns calculations of BASE, one for each of ops, and their keys.
std::pair<std::vector<synnax::arc::Calculation>, std::vector<::arc::types::ChannelKey>>
many_of_base(const std::vector<std::string> &ops) {
    std::vector<synnax::arc::Calculation> calculations;
    std::vector<::arc::types::ChannelKey> keys;
    for (std::size_t i = 0; i < ops.size(); i++) {
        keys.push_back(MANY + static_cast<::arc::types::ChannelKey>(i));
        calculations.push_back(calculation(BASE, keys.back(), ops[i]));
    }
    return {std::move(calculations), std::move(keys)};
}

/// @brief it should hold a time once for all the results that repeat it, however many
/// calculations read one input, and give each result the stamps of the input.
TEST(CalculatorClockTest, HoldsTheTimeOfOneClockOnce) {
    for (const std::size_t n: {3, 100}) {
        auto [calculations, keys] = many_of_base(std::vector<std::string>(n, "neg"));
        auto calculator = load_local(calculations);
        for (const auto late: {false, true}) {
            auto frame = base_frame();
            if (late) {
                // The time came one frame before the samples.
                x::telem::Frame times(1);
                times.times = std::move(frame.times);
                for (auto &[_, time]: *times.times)
                    time.alignment = x::telem::Alignment(1, 3);
                for (auto &series: *frame.series)
                    series.alignment = x::telem::Alignment(1, 3);
                calculator.compute(times);
            }
            calculator.compute(frame);
            ASSERT_NE(frame.times, nullptr);
            EXPECT_EQ(frame.times->size(), 1) << n << " late " << late;
            for (const auto key: keys)
                EXPECT_EQ(
                    times_of(frame, key),
                    std::vector<std::int64_t>({100, 200, 300})
                );
        }
    }
}

/// @brief it should give an average its own time, as it takes the place of the first
/// sample and the stamp of the last one, and hold that time once for two averages.
TEST(CalculatorClockTest, HoldsATimeWithOtherStampsBesideTheOneOfTheInput) {
    auto [calculations, keys] = many_of_base({"avg", "neg", "avg"});
    calculations.push_back(calculation(keys[0], CALC, "neg"));
    auto calculator = load_local(calculations);
    auto frame = base_frame();
    calculator.compute(frame);
    for (const auto key: {keys[0], keys[2], CALC})
        EXPECT_EQ(times_of(frame, key), std::vector<std::int64_t>{300});
    EXPECT_EQ(times_of(frame, keys[1]), std::vector<std::int64_t>({100, 200, 300}));
    ASSERT_NE(frame.times, nullptr);
    std::vector<std::vector<std::int64_t>> held;
    for (const auto &[_, time]: *frame.times)
        held.push_back(time.values<std::int64_t>());
    EXPECT_EQ(held, (std::vector<std::vector<std::int64_t>>{{100, 200, 300}, {300}}));
}

/// @brief it should put the time that came last at the end of the frame when it left
/// out its repeat behind another time, as a runtime holds the last time of a clock for
/// the samples that come later.
TEST(CalculatorClockTest, EndsWithTheTimeThatCameLast) {
    auto [calculations, keys] = many_of_base({"avg", "neg"});
    auto calculator = load_local(calculations);
    auto frame = base_frame();
    calculator.compute(frame);
    ASSERT_NE(frame.times, nullptr);
    EXPECT_EQ(
        frame.times->back().series.values<std::int64_t>(),
        std::vector<std::int64_t>({100, 200, 300})
    );
}

/// @brief it should keep apart two times that hold one place on two clocks.
TEST(CalculatorClockTest, HoldsATimeForEachClock) {
    constexpr std::uint32_t OTHER_CLOCK = 900;
    auto calculator = load_local(
        {calculation(BASE, CALC, "neg"), calculation(PLAIN, OUTER, "neg")}
    );
    auto frame = base_frame();
    auto other = base_frame();
    for (auto &series: *other.series) {
        series.clock = OTHER_CLOCK;
        frame.emplace(PLAIN, std::move(series));
    }
    x::telem::Series time(std::vector<std::int64_t>{7, 8, 9});
    time.alignment = x::telem::Alignment(1, 0);
    time.clock = OTHER_CLOCK;
    frame.emplace_time(x::telem::NO_GROUP, std::move(time));
    calculator.compute(frame);
    EXPECT_EQ(frame.times->size(), 2);
    EXPECT_EQ(times_of(frame, CALC), std::vector<std::int64_t>({100, 200, 300}));
    EXPECT_EQ(times_of(frame, OUTER), std::vector<std::int64_t>({7, 8, 9}));
}

/// @brief it should compute a calculation, and one that reads it, once the time of the
/// input comes in a later frame, which holds no series or one of another channel.
TEST(CalculatorClockTest, ComputesOnceTheTimeOfItsInputComes) {
    for (const auto beside: {false, true}) {
        auto calculator = load_local(
            {calculation(BASE, CALC, "neg"), calculation(CALC, OUTER, "neg")}
        );
        auto first = base_frame();
        x::telem::Frame later(1);
        later.times = std::move(first.times);
        if (beside) later.emplace(PLAIN, x::telem::Series(5.0));
        calculator.compute(first);
        EXPECT_FALSE(first.contains(CALC));
        calculator.compute(later);
        ASSERT_TRUE(later.contains(OUTER));
        EXPECT_EQ(later.at<double>(CALC, 2), -3.0);
        EXPECT_EQ(later.at<double>(OUTER, 2), 3.0);
        for (const auto key: {CALC, OUTER})
            EXPECT_EQ(times_of(later, key), std::vector<std::int64_t>({100, 200, 300}));
        // A repeat of the times gives no result again.
        x::telem::Frame repeat(1);
        repeat.times = std::move(base_frame().times);
        calculator.compute(repeat);
        EXPECT_FALSE(repeat.contains(CALC));
    }
}

/// @brief it should compute an input whose time came in an earlier frame, for another
/// channel of the clock, as the Core does not stream it again.
TEST(CalculatorClockTest, ComputesAnInputWhoseTimeCameBefore) {
    auto calculator = load_local({calculation(BASE, CALC, "neg")});
    auto first = base_frame();
    calculator.compute(first);
    ASSERT_TRUE(first.contains(CALC));
    const auto on_clock = [](x::telem::Series series, const std::uint32_t sample = 4) {
        series.clock = CLOCK;
        series.alignment = x::telem::Alignment(1, sample);
        return series;
    };
    x::telem::Frame times;
    for (const auto sample: {3U, 4U})
        times.emplace_time(
            x::telem::NO_GROUP,
            on_clock(x::telem::Series(static_cast<std::int64_t>(100) * sample), sample)
        );
    calculator.compute(times);
    EXPECT_FALSE(times.contains(CALC));
    x::telem::Frame data(BASE, on_clock(x::telem::Series(4.0)));
    calculator.compute(data);
    ASSERT_TRUE(data.contains(CALC));
    EXPECT_EQ(data.at<double>(CALC, 0), -4.0);
    EXPECT_EQ(times_of(data, CALC), std::vector<std::int64_t>{400});
}

/// @brief it should run no cycle for a time that no input waits for, and one for the
/// time that an input waits for.
TEST(CalculatorClockTest, RunsNoCycleForATimeThatNoInputWaitsFor) {
    int cycles = 0;
    auto calculator = load_local(
        {calculation(BASE, CALC, "neg")},
        ::arc::runtime::scheduler::noop_handler,
        // The runtime reads the clock once a cycle.
        [&cycles] {
            cycles++;
            return x::telem::Timestamp::now();
        }
    );
    const auto cycles_of = [&](x::telem::Frame &frame) {
        const auto before = cycles;
        calculator.compute(frame);
        return cycles - before;
    };
    const auto time_at = [](const std::uint32_t sample) {
        x::telem::Series time(static_cast<std::int64_t>(100) * (sample + 1));
        time.clock = CLOCK;
        time.alignment = x::telem::Alignment(1, sample);
        x::telem::Frame frame;
        frame.emplace_time(x::telem::NO_GROUP, std::move(time));
        return frame;
    };
    auto first = base_frame();
    EXPECT_GT(cycles_of(first), 0);
    auto next = time_at(3);
    EXPECT_EQ(cycles_of(next), 0) << "each sample has its time";
    x::telem::Series value(4.0);
    value.clock = CLOCK;
    value.alignment = x::telem::Alignment(1, 5);
    x::telem::Frame data(BASE, std::move(value));
    EXPECT_GT(cycles_of(data), 0);
    EXPECT_FALSE(data.contains(CALC));
    auto other = time_at(4);
    EXPECT_EQ(cycles_of(other), 0) << "the time is of another sample";
    auto own = time_at(5);
    EXPECT_GT(cycles_of(own), 0);
    ASSERT_TRUE(own.contains(CALC));
    EXPECT_EQ(own.at<double>(CALC, 0), -4.0);
    EXPECT_EQ(times_of(own, CALC), std::vector<std::int64_t>{600});
}

/// @brief it should compute an input whose time an earlier calculation of the frame
/// adds.
TEST(CalculatorClockTest, ComputesAnInputWhoseTimeAResultBrings) {
    auto calculator = load_local(
        {calculation(BASE, CALC, "neg"), calculation(PLAIN, OUTER, "neg")}
    );
    const auto on_clock = [](x::telem::Series series, const std::uint32_t sample) {
        series.clock = CLOCK;
        series.alignment = x::telem::Alignment(1, sample);
        return series;
    };
    auto first = base_frame();
    calculator.compute(first);
    x::telem::Frame time;
    time.emplace_time(
        x::telem::NO_GROUP,
        on_clock(x::telem::Series(static_cast<std::int64_t>(400)), 3)
    );
    calculator.compute(time);
    x::telem::Frame waits(PLAIN, on_clock(x::telem::Series(5.0), 3));
    calculator.compute(waits);
    EXPECT_FALSE(waits.contains(OUTER));
    x::telem::Frame last(BASE, on_clock(x::telem::Series(4.0), 3));
    calculator.compute(last);
    ASSERT_TRUE(last.contains(CALC));
    ASSERT_TRUE(last.contains(OUTER));
    EXPECT_EQ(last.at<double>(OUTER, 0), -5.0);
    EXPECT_EQ(times_of(last, OUTER), std::vector<std::int64_t>{400});
}

/// @brief it should compute an input once its time comes as the samples of its clock,
/// in a frame that holds no other channel, as an Arc that reads the clock gets it.
TEST(CalculatorClockTest, ComputesOnceItsClockBringsTheTimeAsSamples) {
    auto calculator = load_local({calculation(BASE, CALC, "neg")});
    auto data = base_frame();
    auto time = data.times->at(0).series.shallow_copy();
    data.times = nullptr;
    calculator.compute(data);
    EXPECT_FALSE(data.contains(CALC));
    x::telem::Frame late(CLOCK, std::move(time));
    calculator.compute(late);
    ASSERT_TRUE(late.contains(CALC));
    EXPECT_EQ(late.at<double>(CALC, 2), -3.0);
    EXPECT_EQ(times_of(late, CALC), std::vector<std::int64_t>({100, 200, 300}));
}

/// @brief it should average two series that get their times in one frame as it does two
/// that come with their times.
TEST(CalculatorClockTest, AveragesEachSeriesThatGetsItsTimeInOneFrame) {
    const auto averages = [](const bool late) {
        auto calculator = load_local({calculation(BASE, CALC, "avg")});
        std::vector<double> got;
        x::telem::Frame times;
        const auto compute = [&](x::telem::Frame &frame) {
            calculator.compute(frame);
            for (const auto [key, series]: frame)
                if (key == CALC)
                    for (const auto v: series.values<double>())
                        got.push_back(v);
        };
        for (const std::uint32_t start: {3U, 6U}) {
            const double value = start;
            x::telem::Series data(std::vector{value, value + 1, value + 5});
            x::telem::Series time(
                std::vector<std::int64_t>{start, start + 1, start + 2}
            );
            data.alignment = time.alignment = x::telem::Alignment(1, start);
            data.clock = time.clock = CLOCK;
            x::telem::Frame frame(BASE, std::move(data));
            (late ? times : frame).emplace_time(x::telem::NO_GROUP, std::move(time));
            compute(frame);
        }
        if (late) {
            EXPECT_TRUE(got.empty());
            compute(times);
        }
        return got;
    };
    const auto want = averages(false);
    EXPECT_EQ(want.size(), 2);
    EXPECT_EQ(averages(true), want);
}

/// @brief it should compute an input that is its own clock, as a time channel is.
TEST(CalculatorClockTest, ComputesAnInputThatIsItsOwnClock) {
    auto calculator = load_local({time_of_calculation(BASE, STAMPS)});
    x::telem::Series time(std::vector<std::int64_t>{100, 200});
    time.clock = BASE;
    time.alignment = x::telem::Alignment(1, 0);
    x::telem::Frame frame(BASE, std::move(time));
    calculator.compute(frame);
    std::vector<std::int64_t> stamps;
    for (const auto &[key, series]: frame)
        if (key == STAMPS) stamps = series.values<std::int64_t>();
    EXPECT_EQ(stamps, std::vector<std::int64_t>({100, 200}));
}

/// @brief it should give an averaged result the clock of its input and the time of the
/// last input it averaged.
TEST(CalculatorClockTest, GivesAnAveragedResultTheClockOfItsInput) {
    auto calculator = load_local({calculation(BASE, CALC, "avg")});
    auto frame = base_frame();
    calculator.compute(frame);
    ASSERT_EQ(frame.at<double>(CALC, 0), 2.0);
    EXPECT_EQ(clocks_of(frame, CALC), std::vector<std::uint32_t>{CLOCK});
    EXPECT_EQ(times_of(frame, CALC), std::vector<std::int64_t>{300});
}

/// @brief it should give each value of a windowed average over two frames the stamp
/// that the Core gives it: the last sample of the window so far. The input and the
/// results are those of the Operations spec of the calculator of the Core.
TEST(CalculatorClockTest, StampsAWindowedAverageAsTheCoreDoes) {
    auto windowed = calculation(BASE, CALC, "avg");
    windowed.program.nodes.at(1).inputs.push_back(
        valued_param("duration", ::arc::types::Kind::I64, secs(6))
    );
    auto calculator = load_local({windowed});
    std::vector<std::pair<double, std::int64_t>> got;
    for (const std::uint32_t start: {0U, 3U}) {
        std::vector<double> values;
        std::vector<std::int64_t> stamps;
        for (std::uint32_t i = start + 1; i <= start + 3; i++) {
            values.push_back(10.0 * i);
            stamps.push_back(secs(i));
        }
        x::telem::Series data(values), time(stamps);
        data.alignment = time.alignment = x::telem::Alignment(1, start);
        data.clock = time.clock = CLOCK;
        x::telem::Frame frame(BASE, std::move(data));
        frame.emplace_time(x::telem::NO_GROUP, std::move(time));
        calculator.compute(frame);
        ASSERT_NE(frame.times, nullptr);
        for (std::size_t i = 0; i < frame.size(); i++) {
            if (frame.channels->at(i) != CALC) continue;
            const auto &result = frame.series->at(i);
            for (const auto &[_, stamp]: *frame.times)
                if (stamp.alignment == result.alignment && stamp.size() == 1)
                    got.emplace_back(result.at<double>(0), stamp.at<std::int64_t>(0));
        }
    }
    const std::vector<std::pair<double, std::int64_t>> expected{
        {20, secs(3)},
        {30, secs(5)},
        {60, secs(6)},
    };
    EXPECT_EQ(got, expected);
}

/// @brief it should give each result the clock and the time of the newest series of the
/// primary input that names a clock, and keep that clock for a series that names none.
TEST(CalculatorClockTest, FollowsTheClockOfThePrimary) {
    auto calculator = load_local(
        {calculation(BASE, CALC, "neg"), calculation(CALC, OUTER, "neg")}
    );
    x::telem::Alignment alignment(1, 0);
    for (const auto &[clock, expected]:
         std::vector<std::pair<std::uint32_t, std::uint32_t>>{
             {CLOCK, CLOCK},
             {0, CLOCK},
             {CLOCK + 1, CLOCK + 1},
         }) {
        auto data = x::telem::Series(std::vector<double>{1, 2});
        data.clock = clock;
        data.alignment = alignment;
        x::telem::Frame frame(BASE, std::move(data));
        if (clock != 0) {
            auto time = x::telem::Series(
                std::vector{x::telem::Timestamp(clock), x::telem::Timestamp(clock + 1)}
            );
            time.clock = clock;
            time.alignment = alignment;
            frame.emplace_time(x::telem::NO_GROUP, std::move(time));
        }
        alignment += x::telem::Alignment(2);
        calculator.compute(frame);
        for (const auto key: {CALC, OUTER}) {
            EXPECT_EQ(clocks_of(frame, key), std::vector{expected});
            const auto times = times_of(frame, key);
            ASSERT_EQ(times.size(), 2);
            if (clock != 0) {
                EXPECT_EQ(times, std::vector<std::int64_t>({clock, clock + 1}));
            }
        }
    }
}

/// @brief it should time an averaged result, and a result that reads it, by the clock
/// of the input, and follow the input to another clock.
TEST(CalculatorClockTest, TimesTheResultsOfAnInputThatChangesItsClock) {
    auto calculator = load_local(
        {calculation(PLAIN, CALC, "avg"), calculation(CALC, OUTER, "neg")}
    );
    for (const std::uint32_t clock: {900, 901}) {
        auto data = x::telem::Series(std::vector<double>{1, 2, 6});
        data.clock = clock;
        x::telem::Frame frame(PLAIN, std::move(data));
        auto time = x::telem::Series(
            std::vector{
                x::telem::Timestamp(clock),
                x::telem::Timestamp(clock + 1),
                x::telem::Timestamp(clock + 2),
            }
        );
        time.clock = clock;
        frame.emplace_time(x::telem::NO_GROUP, std::move(time));
        calculator.compute(frame);
        ASSERT_EQ(frame.at<double>(CALC, 0), 3.0);
        ASSERT_EQ(frame.at<double>(OUTER, 0), -3.0);
        for (const auto key: {CALC, OUTER}) {
            EXPECT_EQ(clocks_of(frame, key), std::vector{clock});
            EXPECT_EQ(times_of(frame, key), std::vector<std::int64_t>{clock + 2});
        }
    }
}

/// @brief it should give the results of an input that a local writer timed by its group
/// groups of their own, with the time of the last input that each averaged.
TEST(CalculatorClockTest, GroupsTheResultsOfAGroupedInput) {
    auto calculator = load_local(
        {calculation(PLAIN, CALC, "avg"), calculation(CALC, OUTER, "neg")}
    );
    x::telem::Frame frame(PLAIN, x::telem::Series(std::vector<double>{1, 2, 6}));
    frame.groups = std::make_unique<std::vector<std::uint32_t>>(1, 4);
    frame.emplace_time(
        4,
        x::telem::Series(
            std::vector{
                x::telem::Timestamp(100),
                x::telem::Timestamp(200),
                x::telem::Timestamp(300),
            }
        )
    );
    calculator.compute(frame);
    EXPECT_EQ(*frame.channels, std::vector<std::uint32_t>({PLAIN, CALC, OUTER}));
    EXPECT_EQ(*frame.groups, std::vector<std::uint32_t>({4, 5, 6}));
    for (const std::uint32_t group: {5, 6}) {
        const auto *time = frame.time(group);
        ASSERT_NE(time, nullptr);
        EXPECT_EQ(time->values<std::int64_t>(), std::vector<std::int64_t>{300});
    }
}

/// @brief it should send no time for the result of an input that has neither a clock
/// nor a group.
TEST(CalculatorClockTest, SendsNoTimeForAnInputWithNoTime) {
    auto calculator = load_local({calculation(PLAIN, CALC, "avg")});
    x::telem::Frame frame(PLAIN, x::telem::Series(std::vector<double>{1, 2, 6}));
    calculator.compute(frame);
    ASSERT_EQ(frame.at<double>(CALC, 0), 3.0);
    EXPECT_EQ(frame.times, nullptr);
}

/// @brief it should give the result of a calculation that reads another calculated
/// channel the clock of its input.
TEST(CalculatorClockTest, GivesANestedResultTheClockOfItsInput) {
    auto calculator = load_local(
        {calculation(BASE, CALC, "neg"), calculation(CALC, OUTER, "neg")}
    );
    auto frame = base_frame();
    calculator.compute(frame);
    ASSERT_EQ(frame.at<double>(OUTER, 2), 3.0);
    EXPECT_EQ(clocks_of(frame, CALC), std::vector<std::uint32_t>{CLOCK});
    EXPECT_EQ(clocks_of(frame, OUTER), std::vector<std::uint32_t>{CLOCK});
    EXPECT_EQ(times_of(frame, OUTER), std::vector<std::int64_t>({100, 200, 300}));
}

/// @brief it should give each sample of a calculation that uses time.of its own stamp,
/// the stamp of the input sample.
TEST(CalculatorClockTest, GivesEachSampleOfTimeOfItsOwnStamp) {
    std::vector<std::string> errors;
    auto calculator = load_local(
        {time_of_calculation(BASE, STAMPS)},
        [&errors](const ::arc::ir::Node &node, const x::errors::Error &err) {
            errors.push_back(node.key + ": " + err.message());
        }
    );
    auto frame = base_frame();
    calculator.compute(frame);
    std::vector<std::int64_t> stamps;
    for (size_t i = 0; i < frame.size(); i++)
        if (frame.channels->at(i) == STAMPS)
            stamps = frame.series->at(i).values<std::int64_t>();
    EXPECT_TRUE(errors.empty()) << errors.front();
    EXPECT_EQ(stamps, std::vector<std::int64_t>({100, 200, 300}));
    EXPECT_EQ(clocks_of(frame, STAMPS), std::vector<std::uint32_t>{CLOCK});
    EXPECT_EQ(times_of(frame, STAMPS), std::vector<std::int64_t>({100, 200, 300}));
}

namespace {
/// @brief the channels of the join calculations below: A on the clock A_CLOCK, B on
/// B_CLOCK, the virtual V, the stored U, and JOINED and JOINED_STAMPS on A_CLOCK, which
/// the join computes.
constexpr ::arc::types::ChannelKey A = 101;
constexpr ::arc::types::ChannelKey A_CLOCK = 102;
constexpr ::arc::types::ChannelKey B = 103;
constexpr ::arc::types::ChannelKey B_CLOCK = 104;
constexpr ::arc::types::ChannelKey V = 105;
constexpr ::arc::types::ChannelKey U = 106;
constexpr ::arc::types::ChannelKey NEGATED = 107;
constexpr ::arc::types::ChannelKey JOINED = (1U << 20) + 110;
constexpr ::arc::types::ChannelKey JOINED_STAMPS = 111;

/// @brief returns an on node keyed key over ch.
::arc::ir::Node on_node(const std::string &key, const ::arc::types::ChannelKey ch) {
    ::arc::ir::Node on;
    on.key = key;
    on.type = "on";
    on.inputs.push_back(channel_param(ch));
    on.outputs.push_back(f64_param(::arc::ir::default_output_param));
    on.channels.read[ch] = "channel";
    return on;
}

/// @brief returns the compiled calculation of JOINED as the samples of second that A
/// joins at its stamps: A, the primary, feeds input 0 of a join and second input 1,
/// as the Core compiles a calculation over channels of two clocks. With automatic, it
/// has no primary. With times, it is the compiled calculation of JOINED_STAMPS as the
/// stamps of second.
synnax::arc::Calculation join_calculation(
    const ::arc::types::ChannelKey second,
    const bool arrival = false,
    const bool automatic = false,
    const bool times = false
) {
    const auto out = times ? JOINED_STAMPS : JOINED;
    const auto second_param = times ? timestamp_param : f64_param;
    synnax::arc::Calculation c{.channel = out, .primary = automatic ? 0 : A};
    c.program.root.mode = ::arc::ir::ScopeMode::Parallel;
    c.program.root.liveness = ::arc::ir::Liveness::Always;
    c.program.nodes.push_back(on_node("read_a", A));
    auto read_b = on_node("read_b", second);
    if (times) read_b.type = "time.of";
    read_b.outputs = {second_param(::arc::ir::default_output_param)};
    c.program.nodes.push_back(read_b);
    ::arc::ir::Node join;
    join.key = "join";
    join.type = std::string(::arc::stl::join::TYPE);
    join.inputs.push_back(f64_param("in_0"));
    join.inputs.push_back(second_param("in_1"));
    join.inputs.push_back(
        valued_param("primary", ::arc::types::Kind::I64, automatic ? -1 : 0)
    );
    join.inputs.push_back(valued_param("arrival_0", ::arc::types::Kind::U8, 0));
    join.inputs.push_back(
        valued_param("arrival_1", ::arc::types::Kind::U8, arrival ? 1 : 0)
    );
    join.outputs.push_back(f64_param("out_0"));
    join.outputs.push_back(second_param("out_1"));
    c.program.nodes.push_back(join);
    ::arc::ir::Node write;
    write.key = "write";
    write.type = "write";
    write.inputs.push_back(second_param(::arc::ir::default_input_param));
    write.inputs.push_back(channel_param(out));
    write.outputs.push_back(second_param(::arc::ir::default_output_param));
    write.channels.write[out] = "channel";
    c.program.nodes.push_back(write);
    c.program.edges.emplace_back(
        ::arc::ir::Handle{"read_a", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"join", "in_0"},
        ::arc::ir::EdgeKind::Continuous
    );
    c.program.edges.emplace_back(
        ::arc::ir::Handle{"read_b", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"join", "in_1"},
        ::arc::ir::EdgeKind::Continuous
    );
    c.program.edges.emplace_back(
        ::arc::ir::Handle{"join", "out_1"},
        ::arc::ir::Handle{"write", ::arc::ir::default_input_param},
        ::arc::ir::EdgeKind::Continuous
    );
    // Only the first stratum runs with no changed input, so both reads share it.
    c.program.root.strata.push_back(
        {::arc::ir::node_member("read_a"), ::arc::ir::node_member("read_b")}
    );
    for (const auto &key: {"join", "write"})
        c.program.root.strata.push_back({::arc::ir::node_member(key)});
    c.program.wasm = ::arc::runtime::testutil::empty_wasm();
    return c;
}

/// @brief returns the compiled calculation of a formula that reads B for its samples
/// and, with time.of, for its stamps, each joined at the stamps of A. The result is the
/// samples in JOINED, or with times the stamps in JOINED_STAMPS. The join takes the
/// result as its last input.
synnax::arc::Calculation both_calculation(const bool times) {
    auto c = join_calculation(B, false, false, times);
    const auto result = times ? timestamp_param : f64_param;
    const auto other = times ? f64_param : timestamp_param;
    auto read_other = on_node("read_other", B);
    if (!times) read_other.type = "time.of";
    read_other.outputs = {other(::arc::ir::default_output_param)};
    c.program.nodes.push_back(read_other);
    auto &join = *std::ranges::find_if(c.program.nodes, [](const auto &n) {
        return n.key == "join";
    });
    join.inputs[1] = other("in_1");
    join.inputs.push_back(result("in_2"));
    join.inputs.push_back(valued_param("arrival_2", ::arc::types::Kind::U8, 0));
    join.outputs[1] = other("out_1");
    join.outputs.push_back(result("out_2"));
    for (auto &e: c.program.edges) {
        if (e.target.param == "in_1") e.target.param = "in_2";
        if (e.source.param == "out_1") e.source.param = "out_2";
    }
    c.program.edges.emplace_back(
        ::arc::ir::Handle{"read_other", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"join", "in_1"},
        ::arc::ir::EdgeKind::Continuous
    );
    c.program.root.strata.front().push_back(::arc::ir::node_member("read_other"));
    return c;
}

/// @brief what the hooks of a join calculator heard.
struct Heard {
    std::mutex mu;
    std::vector<::arc::stl::channels::Digest> reads;
    /// @brief the samples that each read asked for at or before its stamp.
    std::vector<size_t> counts;
    std::vector<common::Warning> warnings;
    std::vector<common::Warning> missing;
};

/// @brief loads a calculator of calculations with no Core, with read as its read of
/// stored samples, and hooks that write to heard. extra are channels to retrieve
/// beside the ones above, and arc_units the units that the Arc takes its channels in.
Calculator load_joined(
    const std::vector<synnax::arc::Calculation> &calculations,
    const std::shared_ptr<Heard> &heard,
    Calculator::ReadStored read,
    const std::vector<::arc::stl::channels::Digest> &extra = {},
    UnitUses arc_units = {}
) {
    const ::arc::runtime::Config cfg{
        .retrieve_channels = [extra](const std::vector<::arc::types::ChannelKey> &keys)
            -> std::pair<std::vector<::arc::stl::channels::Digest>, x::errors::Error> {
            std::unordered_map<::arc::types::ChannelKey, ::arc::stl::channels::Digest>
                all{
                    {A, {.key = A, .data_type = x::telem::FLOAT64_T, .name = "a"}},
                    {B, {.key = B, .data_type = x::telem::FLOAT64_T, .name = "b"}},
                    {V,
                     {.key = V,
                      .data_type = x::telem::FLOAT64_T,
                      .is_virtual = true,
                      .name = "v"}},
                    {U, {.key = U, .data_type = x::telem::FLOAT64_T, .name = "u"}},
                    {NEGATED,
                     {.key = NEGATED,
                      .data_type = x::telem::FLOAT64_T,
                      .is_virtual = true,
                      .name = "negated"}},
                    {JOINED,
                     {.key = JOINED,
                      .data_type = x::telem::FLOAT64_T,
                      .is_virtual = true,
                      .name = "joined"}},
                    {JOINED_STAMPS,
                     {.key = JOINED_STAMPS,
                      .data_type = x::telem::TIMESTAMP_T,
                      .is_virtual = true,
                      .name = "joined_stamps"}},
            };
            for (const auto &d: extra)
                all.insert_or_assign(d.key, d);
            std::vector<::arc::stl::channels::Digest> found;
            found.reserve(keys.size());
            for (const auto key: keys)
                found.push_back(all.at(key));
            return {found, x::errors::NIL};
        },
        .report = [](const std::string &, const std::string &) {},
    };
    Calculator::Hooks hooks{
        .on_error = ::arc::runtime::scheduler::noop_handler,
        .read = nullptr,
        .warn =
            [heard](const common::Warning &w) {
                std::lock_guard lock(heard->mu);
                heard->warnings.push_back(w);
            },
        .missing = [heard](const common::Warning &w) { heard->missing.push_back(w); },
    };
    if (read)
        hooks.read = [heard, read = std::move(read)](
                         const ::arc::stl::channels::Digest &ch,
                         const x::telem::Timestamp at,
                         const x::telem::Timestamp before,
                         const size_t count
                     ) {
            {
                std::lock_guard lock(heard->mu);
                heard->reads.push_back(ch);
                heard->counts.push_back(count);
            }
            return read(ch, at, before, count);
        };
    return ASSERT_NIL_P(
        Calculator::load(calculations, cfg, std::move(hooks), std::move(arc_units))
    );
}

/// @brief adds to frame the values of key stamped at seconds, with their stamps, both
/// at alignment of stretch 1 and on clock.
void add(
    x::telem::Frame &frame,
    const ::arc::types::ChannelKey key,
    const std::uint32_t clock,
    const std::vector<double> &values,
    const std::vector<double> &seconds,
    const std::uint64_t alignment
) {
    x::telem::Series data(values);
    data.alignment = x::telem::Alignment(1, alignment);
    data.clock = clock;
    std::vector<x::telem::Timestamp> stamps;
    stamps.reserve(seconds.size());
    for (const auto s: seconds)
        stamps.emplace_back(secs(s));
    x::telem::Series time(stamps);
    time.alignment = x::telem::Alignment(1, alignment);
    time.clock = clock;
    frame.emplace(key, std::move(data));
    frame.emplace_time(x::telem::NO_GROUP, std::move(time));
}

/// @brief returns a frame of the samples of A stamped at seconds.
x::telem::Frame a_frame(
    const std::vector<double> &values,
    const std::vector<double> &seconds,
    const std::uint64_t alignment
) {
    x::telem::Frame frame(2);
    add(frame, A, A_CLOCK, values, seconds, alignment);
    return frame;
}

/// @brief adds to frame, a read of stored samples of key, the samples of data at
/// alignment of stretch 1 on clock, one a second from the second start, with their
/// stamps beside the channels.
void add_stored(
    x::telem::Frame &frame,
    x::telem::Series &&data,
    const double start,
    const std::uint32_t alignment,
    const std::uint32_t clock = B_CLOCK,
    const ::arc::types::ChannelKey key = B
) {
    std::vector<x::telem::Timestamp> stamps;
    stamps.reserve(data.size());
    for (size_t i = 0; i < data.size(); i++)
        stamps.emplace_back(secs(start + static_cast<double>(i)));
    x::telem::Series time(stamps);
    time.alignment = x::telem::Alignment(1, alignment);
    time.clock = clock;
    data.alignment = time.alignment;
    data.clock = clock;
    frame.emplace(key, std::move(data));
    frame.emplace_time(x::telem::NO_GROUP, std::move(time));
}

/// @brief returns a read that gives a copy of frame.
Calculator::ReadStored read_of(x::telem::Frame &&frame) {
    auto held = std::make_shared<x::telem::Frame>(std::move(frame));
    return [held](
               const ::arc::stl::channels::Digest &,
               x::telem::Timestamp,
               x::telem::Timestamp,
               size_t
           ) { return std::pair{held->deep_copy(), x::errors::NIL}; };
}

/// @brief returns the frame that a read of stored samples of B gives: values stamped
/// at seconds.
x::telem::Frame
b_stored(const std::vector<double> &values, const std::vector<double> &seconds) {
    x::telem::Frame frame(2);
    add(frame, B, B_CLOCK, values, seconds, 0);
    return frame;
}

/// @brief returns the values of JOINED in frame, or none.
std::vector<double> joined_of(const x::telem::Frame &frame) {
    std::vector<double> values;
    for (const auto &[key, series]: frame)
        if (key == JOINED)
            for (const auto v: series.values<double>())
                values.push_back(v);
    return values;
}

/// @brief computes frames of A, one sample a millisecond from start seconds, until one
/// gives JOINED or 5 s pass, as a read of stored samples lands on its own thread. It
/// returns the first value: how many samples waited for the read depends on its time.
std::vector<double>
compute_until_joined(Calculator &calculator, const double start, std::uint64_t &align) {
    for (int i = 0; i < 5000; i++) {
        const auto s = start + i * 0.001;
        auto frame = a_frame({s}, {s}, align++);
        calculator.compute(frame);
        if (const auto joined = joined_of(frame); !joined.empty())
            return {joined.front()};
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    return {};
}

/// @brief returns a read that gives no samples and err.
Calculator::ReadStored failed_read(const x::errors::Error &err) {
    return [err](
               const ::arc::stl::channels::Digest &,
               x::telem::Timestamp,
               x::telem::Timestamp,
               size_t
           ) { return std::pair{x::telem::Frame(), err}; };
}

/// @brief returns a read that waits for delay, then gives the stored sample 7 of B at
/// 1 s.
Calculator::ReadStored late_read(const std::chrono::milliseconds delay) {
    return [delay](
               const ::arc::stl::channels::Digest &,
               x::telem::Timestamp,
               x::telem::Timestamp,
               size_t
           ) {
        std::this_thread::sleep_for(delay);
        return std::pair{b_stored({7}, {1}), x::errors::NIL};
    };
}

/// @brief computes empty frames until one gives JOINED or 5 s pass, as a read of stored
/// samples lands on its own thread.
/// @returns the last frame it computed.
x::telem::Frame compute_until_woken(Calculator &calculator) {
    const auto end = Calculator::now() + 5 * x::telem::SECOND.nanoseconds();
    x::telem::Frame woken;
    while (joined_of(woken).empty() && Calculator::now() < end) {
        woken = x::telem::Frame();
        calculator.compute(woken);
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    return woken;
}

/// @brief returns the stored samples of B at 2 to 18 s, valued as their seconds.
x::telem::Frame b_history() {
    std::vector<double> values;
    for (int s = 2; s <= 18; s++)
        values.push_back(s);
    x::telem::Frame frame(1);
    add_stored(frame, x::telem::Series(values), 2, 0);
    return frame;
}

/// @brief computes frames of A, one sample a millisecond from start seconds, until one
/// gives JOINED_STAMPS or 5 s pass, and returns its first sample, as
/// compute_until_joined does.
std::vector<std::int64_t>
compute_until_stamped(Calculator &calculator, const double start = 18) {
    for (int i = 0; i < 5000; i++) {
        const auto s = start + i * 0.001;
        auto frame = a_frame({s}, {s}, i);
        calculator.compute(frame);
        for (const auto &[key, series]: frame)
            if (key == JOINED_STAMPS) {
                EXPECT_EQ(series.data_type(), x::telem::TIMESTAMP_T);
                return {series.values<std::int64_t>().front()};
            }
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    return {};
}
}

/// @brief it should join the average that another calculation gives, at the stamp of
/// the last sample in the average.
TEST(CalculatorJoinTest, JoinsAnAverageOfAnotherCalculation) {
    auto calculator = load_joined(
        {calculation(B, NEGATED, "avg"), join_calculation(NEGATED)},
        std::make_shared<Heard>(),
        nullptr
    );
    auto frame = a_frame({1}, {2}, 0);
    add(frame, B, B_CLOCK, {10, 20}, {1, 2}, 0);
    calculator.compute(frame);
    ASSERT_TRUE(frame.contains(JOINED));
    EXPECT_EQ(frame.at<double>(JOINED, 0), 15.0);
}

/// @brief it should join a sample that comes after its time, when an average on the
/// same clock came between them.
TEST(CalculatorJoinTest, JoinsALateSampleBesideAnAverageOnOneClock) {
    auto calculator = load_joined(
        {calculation(A, NEGATED, "avg"), join_calculation(B)},
        std::make_shared<Heard>(),
        nullptr
    );
    auto first = a_frame({1}, {2}, 0);
    calculator.compute(first);
    ASSERT_TRUE(first.contains(NEGATED));
    x::telem::Series late(std::vector{10.0});
    late.alignment = x::telem::Alignment(1, 0);
    late.clock = A_CLOCK;
    auto second = a_frame({2}, {3}, 1);
    second.emplace(B, std::move(late));
    calculator.compute(second);
    ASSERT_TRUE(second.contains(JOINED));
    EXPECT_EQ(second.at<double>(JOINED, 0), 10.0);
}

/// @brief it should start the read of stored samples at the first compute, not at the
/// load, and read only the input other than the primary.
TEST(CalculatorJoinTest, ReadsStoredSamplesOnlyAtTheFirstCompute) {
    auto heard = std::make_shared<Heard>();
    std::promise<void> asked;
    auto asked_future = asked.get_future();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        [asked = std::make_shared<std::promise<void>>(std::move(asked))](
            const ::arc::stl::channels::Digest &,
            x::telem::Timestamp,
            x::telem::Timestamp,
            size_t
        ) {
            asked->set_value();
            return std::pair{x::telem::Frame(), x::errors::NIL};
        }
    );
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
    EXPECT_EQ(
        asked_future.wait_for(std::chrono::seconds(0)),
        std::future_status::timeout
    );
    auto frame = a_frame({1}, {18}, 0);
    calculator.compute(frame);
    ASSERT_EQ(
        asked_future.wait_for(std::chrono::seconds(5)),
        std::future_status::ready
    );
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->reads.size(), 1U);
    EXPECT_EQ(heard->reads[0].key, B);
}

/// @brief it should read stored samples from the first stamp of the primary up to the
/// first live stamp of the input, or with no limit when the input has no live sample.
/// An input that time.of feeds stops at the same stamp.
TEST(CalculatorJoinTest, ReadsStoredSamplesUpToTheFirstLiveOne) {
    using Bounds = std::pair<x::telem::Timestamp, x::telem::Timestamp>;
    const auto asked_for = [](const bool live, const bool times) {
        const auto asked = std::make_shared<std::promise<Bounds>>();
        auto calculator = load_joined(
            {join_calculation(B, false, false, times)},
            std::make_shared<Heard>(),
            [asked](
                const ::arc::stl::channels::Digest &,
                const x::telem::Timestamp at,
                const x::telem::Timestamp before,
                size_t
            ) {
                asked->set_value({at, before});
                return std::pair{x::telem::Frame(), x::errors::NIL};
            }
        );
        auto frame = a_frame({1}, {18}, 0);
        if (live) add(frame, B, B_CLOCK, {7, 8}, {19, 20}, 0);
        calculator.compute(frame);
        return asked->get_future().get();
    };
    const x::telem::Timestamp at(secs(18));
    for (const bool times: {false, true}) {
        SCOPED_TRACE(times);
        EXPECT_EQ(asked_for(true, times), Bounds(at, x::telem::Timestamp(secs(19))));
        EXPECT_EQ(asked_for(false, times), Bounds(at, x::telem::TIMESTAMP_MAX));
    }
}

/// @brief it should hold the stored samples of a read that lands after the first
/// compute, for an input with no live sample yet.
TEST(CalculatorJoinTest, LoadsAReadThatLandsAfterLaterComputes) {
    auto heard = std::make_shared<Heard>();
    std::promise<void> release;
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        [gate = release.get_future().share()](
            const ::arc::stl::channels::Digest &,
            x::telem::Timestamp,
            x::telem::Timestamp,
            size_t
        ) {
            gate.wait();
            return std::pair{b_history(), x::errors::NIL};
        }
    );
    std::uint64_t align = 0;
    auto first = a_frame({18}, {18}, align++);
    calculator.compute(first);
    EXPECT_TRUE(joined_of(first).empty());
    release.set_value();
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{18});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief returns a read of stored samples of B at 2 to 18 s, valued as their seconds:
/// before holds those up to 10 s, and after the others.
Calculator::ReadStored
b_in_two_types(const x::telem::Series &before, const x::telem::Series &after) {
    x::telem::Frame frame(2);
    add_stored(frame, before.deep_copy(), 2, 0);
    add_stored(
        frame,
        after.deep_copy(),
        2 + static_cast<double>(before.size()),
        static_cast<std::uint32_t>(before.size())
    );
    return read_of(std::move(frame));
}

/// @brief returns the values from first to last as numbers of type T.
template<typename T>
std::vector<T> numbers(const int first, const int last) {
    std::vector<T> values;
    for (int i = first; i <= last; i++)
        values.push_back(static_cast<T>(i));
    return values;
}

/// @brief it should hold the newest stored sample of an input whose data type changed
/// inside the stored samples.
TEST(CalculatorJoinTest, LoadsStoredSamplesOfTwoTypes) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        b_in_two_types(
            x::telem::Series(numbers<float>(2, 10)),
            x::telem::Series(numbers<double>(11, 18))
        )
    );
    std::uint64_t align = 0;
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{18});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should convert the stored samples of an input that all have the data type
/// from before a change.
TEST(CalculatorJoinTest, LoadsStoredSamplesOfAnOlderType) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        b_in_two_types(
            x::telem::Series(numbers<float>(2, 10)),
            x::telem::Series(numbers<float>(11, 18))
        )
    );
    std::uint64_t align = 0;
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{18});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should hold the newest stored sample before the first stamp of the primary
/// when a later one is stamped in the future, and that one from its stamp on.
TEST(CalculatorJoinTest, HoldsAStoredSampleOfTheFutureFromItsStampOn) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        read_of(b_stored({5, 6}, {10, 3600}))
    );
    std::uint64_t align = 0;
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{5});
    auto frame = a_frame({1, 2}, {3599, 3600}, align);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), (std::vector<double>{5, 6}));
}

/// @brief it should give no output before the oldest sample that the read of an input
/// returns when the primary is further behind, and then join from there on.
TEST(CalculatorJoinTest, JoinsFromTheOldestLoadedSampleWhenThePrimaryIsFarBehind) {
    // The read keeps the newest samples up to its limit, so it can start after the
    // primary.
    constexpr size_t oldest = 4464;
    std::vector<double> values;
    std::vector<double> seconds;
    for (size_t i = oldest; i < oldest + common::MOST_SAMPLES; i++) {
        values.push_back(static_cast<double>(i));
        seconds.push_back(100 + static_cast<double>(i) * 0.001);
    }
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        [values, seconds](
            const ::arc::stl::channels::Digest &,
            x::telem::Timestamp,
            x::telem::Timestamp,
            size_t
        ) { return std::pair{b_stored(values, seconds), x::errors::NIL}; }
    );
    std::uint64_t align = 0;
    auto first = a_frame({1}, {50}, align++);
    calculator.compute(first);
    EXPECT_TRUE(joined_of(first).empty());
    // Half a step off the stamps of B, so rounding cannot change the held sample.
    EXPECT_EQ(
        compute_until_joined(calculator, 104.0005, align),
        std::vector<double>{oldest}
    );
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should warn when a stored sample comes without its time, and hold none.
TEST(CalculatorJoinTest, WarnsOfAStoredSampleWithoutItsTime) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        [](const ::arc::stl::channels::Digest &,
           x::telem::Timestamp,
           x::telem::Timestamp,
           size_t) {
            auto frame = b_stored({5}, {10});
            frame.times.reset();
            return std::pair{std::move(frame), x::errors::NIL};
        }
    );
    std::uint64_t align = 0;
    for (int i = 0; i < 5000; i++) {
        auto frame = a_frame({1}, {18 + i * 0.001}, align++);
        calculator.compute(frame);
        EXPECT_TRUE(joined_of(frame).empty());
        std::lock_guard lock(heard->mu);
        if (!heard->warnings.empty()) break;
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->warnings.size(), 1U);
    EXPECT_EQ(
        heard->warnings[0].description,
        "Channel joined holds no stored sample of b until its first live sample. The Core sent "
        "stored samples of b without their time."
    );
}

/// @brief it should hold no stored sample when the newest one does not convert to the
/// data type of the input, and join the input from its first live sample.
TEST(CalculatorJoinTest, HoldsNoStoredSampleThatDoesNotConvert) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        b_in_two_types(
            x::telem::Series(numbers<double>(2, 10)),
            x::telem::Series(std::vector<std::string>(8, "text"))
        )
    );
    for (int i = 0; i < 100; i++) {
        auto frame = a_frame({1}, {19 + i * 0.001}, i);
        calculator.compute(frame);
        EXPECT_TRUE(joined_of(frame).empty());
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    auto frame = a_frame({1}, {30}, 100);
    add(frame, B, B_CLOCK, {7}, {30}, 0);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>{7});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief returns a channel that reads in psi and has samples in K.
::arc::stl::channels::Digest
in_psi(const ::arc::types::ChannelKey key, std::string name, const bool is_virtual) {
    return {
        .key = key,
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = is_virtual,
        .name = std::move(name),
        .unit = 1,
        .units = {{0, "K"}, {1, "psi"}},
    };
}

/// @brief it should hold no stored sample when the newest one is in a unit that does
/// not convert to the one of the input.
TEST(CalculatorJoinTest, HoldsNoStoredSampleInAUnitThatDoesNotConvert) {
    auto heard = std::make_shared<Heard>();
    x::telem::Series before(numbers<double>(2, 10)), after(numbers<double>(11, 18));
    before.unit_key = 1;
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        b_in_two_types(before, after),
        {in_psi(B, "b", false)}
    );
    for (int i = 0; i < 100; i++) {
        auto frame = a_frame({1}, {19 + i * 0.001}, i);
        calculator.compute(frame);
        EXPECT_TRUE(joined_of(frame).empty());
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
}

/// @brief it should leave out live samples in a unit that does not convert, warn with
/// both units, and give its result the unit of the calculated channel.
TEST(CalculatorJoinTest, LeavesOutLiveSamplesInAUnitThatDoesNotConvert) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        nullptr,
        {in_psi(B, "b", false), in_psi(JOINED, "joined", true)}
    );
    const auto compute = [&](const double value, const double s, const int unit) {
        auto frame = a_frame({1}, {s}, static_cast<std::uint64_t>(s));
        add(frame, B, B_CLOCK, {value}, {s}, static_cast<std::uint32_t>(s));
        for (size_t i = 0; i < frame.size(); i++)
            if (frame.channels->at(i) == B)
                frame.series->at(i).unit_key = static_cast<std::uint16_t>(unit);
        calculator.compute(frame);
        return frame;
    };
    const auto frame = compute(7, 1, 1);
    EXPECT_EQ(joined_of(frame), std::vector<double>{7});
    for (size_t i = 0; i < frame.size(); i++)
        if (frame.channels->at(i) == JOINED) {
            EXPECT_EQ(frame.series->at(i).unit_key, 1);
        }
    EXPECT_EQ(joined_of(compute(300, 2, 0)), std::vector<double>{7});
    // The first compute sends that nothing is wrong.
    ASSERT_EQ(heard->missing.size(), 2U);
    EXPECT_TRUE(heard->missing[0].empty());
    EXPECT_EQ(
        heard->missing[1],
        (common::Warning{
            "Skipped samples of a channel",
            "joined left out samples of the channel b (" + std::to_string(B) +
                "), because they are in K, which does not convert to psi. The stored "
                "data is complete. Check the unit of the writer that sends them."
        })
    );
}

/// @brief returns a channel that is in kPa and was in Pa.
::arc::stl::channels::Digest
in_kpa(const ::arc::types::ChannelKey key, std::string name, const bool is_virtual) {
    auto ch = in_psi(key, std::move(name), is_virtual);
    ch.units = {{0, "Pa"}, {1, "kPa"}};
    return ch;
}

/// @brief returns a frame of one sample of A and one of B in kPa, both stamped at s.
x::telem::Frame b_in_kpa(const double value, const double s) {
    auto frame = a_frame({1}, {s}, static_cast<std::uint64_t>(s));
    add(frame, B, B_CLOCK, {value}, {s}, static_cast<std::uint32_t>(s));
    for (size_t i = 0; i < frame.size(); i++)
        if (frame.channels->at(i) == B) frame.series->at(i).unit_key = 1;
    return frame;
}

/// @brief it should give each of two calculations the samples of one channel in the
/// unit that the calculation takes it in.
TEST(CalculatorJoinTest, ReadsOneChannelInTheUnitOfEachCalculation) {
    auto in_pa = calculation(B, NEGATED, "neg");
    in_pa.program_units = {{.channel = B, .unit = 0}};
    auto calculator = load_joined(
        {in_pa, join_calculation(B)},
        std::make_shared<Heard>(),
        nullptr,
        {in_kpa(B, "b", false)}
    );
    auto frame = b_in_kpa(5, 1);
    calculator.compute(frame);
    ASSERT_TRUE(frame.contains(NEGATED));
    EXPECT_DOUBLE_EQ(frame.at<double>(NEGATED, 0), -5000);
    EXPECT_EQ(joined_of(frame), std::vector<double>{5});
}

/// @brief it should convert the stored samples of an input to the unit that the
/// calculation takes it in.
TEST(CalculatorJoinTest, LoadsStoredSamplesInTheUnitOfTheCalculation) {
    auto heard = std::make_shared<Heard>();
    x::telem::Series before(numbers<double>(2, 10)), after(numbers<double>(11, 18));
    after.unit_key = 1;
    auto in_pa = join_calculation(B);
    in_pa.program_units = {{.channel = B, .unit = 0}};
    auto calculator = load_joined(
        {in_pa},
        heard,
        b_in_two_types(before, after),
        {in_kpa(B, "b", false)}
    );
    std::uint64_t align = 0;
    EXPECT_EQ(
        compute_until_joined(calculator, 18.5, align),
        std::vector<double>{18000}
    );
    std::lock_guard lock(heard->mu);
    ASSERT_FALSE(heard->reads.empty());
    EXPECT_EQ(heard->reads.front().unit, 0);
}

/// @brief it should give a calculation the whole numbers of another one as they are,
/// and not in the unit that the Arc takes them in. 21 bar in psi and back is less than
/// 21, and a whole number would drop the fraction.
TEST(CalculatorJoinTest, ReadsAResultInTheUnitOfItsChannel) {
    auto negated = in_kpa(NEGATED, "negated", true);
    negated.data_type = x::telem::INT64_T;
    negated.units = {{0, "psi"}, {1, "bar"}};
    auto again = calculation(NEGATED, JOINED, "neg");
    for (auto &node: again.program.nodes)
        for (auto *params: {&node.inputs, &node.outputs})
            for (auto &p: *params)
                if (p.type.kind == ::arc::types::Kind::F64)
                    p.type.kind = ::arc::types::Kind::I64;
    auto calculator = load_joined(
        {calculation(B, NEGATED, "neg"), again},
        std::make_shared<Heard>(),
        nullptr,
        {negated},
        {{.channel = NEGATED, .unit = 0}}
    );
    auto frame = a_frame({1}, {1}, 1);
    add(frame, B, B_CLOCK, {21}, {1}, 1);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>{21});
    ASSERT_TRUE(frame.contains(NEGATED));
    EXPECT_NEAR(frame.at<double>(NEGATED, 0), -304.579, 0.001);
}

/// @brief it should give a result in the unit that the Arc takes the channel in, since
/// an Arc that loaded before the channel got its unit cannot convert from it.
TEST(CalculatorJoinTest, GivesResultsInTheUnitOfTheArc) {
    auto calculator = load_joined(
        {join_calculation(B)},
        std::make_shared<Heard>(),
        nullptr,
        {in_kpa(B, "b", false), in_kpa(JOINED, "joined", true)},
        {{.channel = JOINED, .unit = 0}}
    );
    auto frame = b_in_kpa(5, 1);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>{5000});
    for (size_t i = 0; i < frame.size(); i++)
        if (frame.channels->at(i) == JOINED) {
            EXPECT_EQ(frame.series->at(i).unit_key, 0);
        }
}

/// @brief it should load no stamp when the newest stored sample does not convert to the
/// data type of its channel, and take the stamp of its first live sample.
TEST(CalculatorJoinTest, LoadsNoStampOfASampleThatDoesNotConvert) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B, false, false, true)},
        heard,
        b_in_two_types(
            x::telem::Series(numbers<double>(2, 10)),
            x::telem::Series(std::vector<std::string>(8, "text"))
        )
    );
    for (int i = 0; i < 100; i++) {
        auto frame = a_frame({1}, {19 + i * 0.001}, i);
        calculator.compute(frame);
        for (const auto &[key, _]: frame)
            EXPECT_NE(key, JOINED_STAMPS);
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    auto frame = a_frame({1}, {30}, 100);
    add(frame, B, B_CLOCK, {7}, {30}, 0);
    calculator.compute(frame);
    std::vector<std::int64_t> stamps;
    for (const auto &[key, series]: frame)
        if (key == JOINED_STAMPS) stamps = series.values<std::int64_t>();
    EXPECT_EQ(stamps, std::vector<std::int64_t>{secs(30)});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should give each stored sample of an input the stamp of its
/// own clock, when the input moved between clocks.
TEST(CalculatorJoinTest, LoadsStoredSamplesOnTwoClocks) {
    auto heard = std::make_shared<Heard>();
    x::telem::Frame frame(2);
    // Both parts have the same alignments, which only their clocks tell apart.
    add_stored(frame, x::telem::Series(numbers<double>(2, 10)), 2, 0, 901, U);
    add_stored(frame, x::telem::Series(numbers<double>(11, 18)), 11, 0, 902, U);
    auto calculator = load_joined(
        {join_calculation(U)},
        heard,
        read_of(std::move(frame))
    );
    std::uint64_t align = 0;
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{18});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should take the stamps of a stored series that starts inside the time of
/// its clock from the alignment of the series.
TEST(CalculatorJoinTest, LoadsStoredSamplesInsideALongerTime) {
    auto heard = std::make_shared<Heard>();
    x::telem::Frame frame(1);
    x::telem::Series data(numbers<double>(11, 18));
    data.alignment = x::telem::Alignment(1, 9);
    data.clock = B_CLOCK;
    frame.emplace(B, std::move(data));
    const auto seconds = numbers<double>(2, 40);
    std::vector<x::telem::Timestamp> stamps;
    stamps.reserve(seconds.size());
    for (const auto s: seconds)
        stamps.emplace_back(secs(s));
    x::telem::Series time(stamps);
    time.alignment = x::telem::Alignment(1, 0);
    time.clock = B_CLOCK;
    frame.emplace_time(x::telem::NO_GROUP, std::move(time));
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        read_of(std::move(frame))
    );
    std::uint64_t align = 0;
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{18});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should load the stored stamps of an input that time.of feeds as its
/// samples, and name the input by its channel.
TEST(CalculatorJoinTest, LoadsTheStoredStampsOfATimeOfInput) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B, false, false, true)},
        heard,
        read_of(b_history())
    );
    EXPECT_EQ(compute_until_stamped(calculator), std::vector<std::int64_t>{secs(18)});
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->reads.size(), 1U);
    EXPECT_EQ(heard->reads[0].key, B);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should read a channel once for its samples and its stamps, so a sample
/// that the store takes in the meantime does not pair a value with the stamp of
/// another. The Core shares the case.
TEST(CalculatorJoinTest, ReadsAChannelOnceForItsSamplesAndItsStamps) {
    std::ifstream file("x/testdata/hold/loaded_stamps.json");
    ASSERT_TRUE(file.is_open());
    const auto c = x::json::json::parse(file)["one_read"];
    const auto stored = [&c](const int read) {
        const auto &r = c["reads"][read];
        return b_stored(
            r["values"].get<std::vector<double>>(),
            r["stamps"].get<std::vector<double>>()
        );
    };
    for (const auto times: {false, true}) {
        SCOPED_TRACE(times);
        std::atomic<int> reads = 0;
        auto calculator = load_joined(
            {both_calculation(times)},
            std::make_shared<Heard>(),
            [&](const ::arc::stl::channels::Digest &,
                x::telem::Timestamp,
                x::telem::Timestamp,
                size_t) {
                return std::pair{stored(reads++ == 0 ? 0 : 1), x::errors::NIL};
            }
        );
        if (times) {
            EXPECT_EQ(
                compute_until_stamped(calculator, 30),
                std::vector<std::int64_t>{secs(c["out"].get<double>())}
            );
        } else {
            std::uint64_t align = 0;
            EXPECT_EQ(
                compute_until_joined(calculator, 30, align),
                std::vector<double>{7}
            );
        }
        EXPECT_EQ(reads, 1);
    }
}

/// @brief it should send one warning for a failed read of a channel that the join reads
/// for its samples and its stamps.
TEST(CalculatorJoinTest, SendsOneWarningForAChannelReadForItsSamplesAndItsStamps) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {both_calculation(false)},
        heard,
        failed_read(x::errors::Error(x::errors::UNEXPECTED, "the Core is away."))
    );
    for (int i = 0; i < 5000; i++) {
        auto frame = a_frame({1}, {1 + i * 0.001}, i);
        calculator.compute(frame);
        std::lock_guard lock(heard->mu);
        if (!heard->warnings.empty()) break;
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    std::lock_guard lock(heard->mu);
    EXPECT_EQ(heard->warnings.size(), 1U);
}

/// @brief it should load the stamp that the Core loads in each case that the two share.
TEST(CalculatorJoinTest, LoadsTheStampOfEachSharedCase) {
    std::ifstream file("x/testdata/hold/loaded_stamps.json");
    ASSERT_TRUE(file.is_open());
    const auto doc = x::json::json::parse(file);
    ASSERT_FALSE(doc["cases"].empty());
    for (const auto &c: doc["cases"]) {
        SCOPED_TRACE(c["name"].get<std::string>());
        x::telem::Frame frame(1);
        add_stored(
            frame,
            x::telem::Series(c["stored"]["values"].get<std::vector<double>>()),
            c["stored"]["start"].get<double>(),
            0
        );
        auto calculator = load_joined(
            {join_calculation(B, false, false, true)},
            std::make_shared<Heard>(),
            read_of(std::move(frame))
        );
        EXPECT_EQ(
            compute_until_stamped(calculator),
            std::vector<std::int64_t>{secs(c["out"].get<double>())}
        );
    }
}

/// @brief it should load the stored stamps of a time.of input on another clock than the
/// other inputs.
TEST(CalculatorJoinTest, LoadsTheStoredStampsOfATimeOfInputOnAnotherClock) {
    auto heard = std::make_shared<Heard>();
    x::telem::Frame frame(1);
    add_stored(frame, x::telem::Series(numbers<double>(2, 18)), 2, 0, 901, U);
    auto calculator = load_joined(
        {join_calculation(U, false, false, true)},
        heard,
        read_of(std::move(frame))
    );
    EXPECT_EQ(compute_until_stamped(calculator), std::vector<std::int64_t>{secs(18)});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should send one warning for a read that fails, and join the input from
/// its first live sample.
TEST(CalculatorJoinTest, SendsOneWarningForAFailedRead) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        failed_read(x::errors::Error(x::errors::UNEXPECTED, "the Core is away."))
    );
    std::uint64_t align = 0;
    for (int i = 0; i < 5000; i++) {
        auto frame = a_frame({1}, {1 + i * 0.001}, align++);
        calculator.compute(frame);
        std::lock_guard lock(heard->mu);
        if (!heard->warnings.empty()) break;
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    auto frame = a_frame({1}, {10}, align++);
    add(frame, B, B_CLOCK, {7}, {10}, 0);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>{7});
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->warnings.size(), 1U);
    EXPECT_EQ(heard->warnings[0].message, "Failed to load calculation inputs");
    EXPECT_EQ(
        heard->warnings[0].description,
        "Channel joined holds no stored sample of b until its first live sample. the Core is "
        "away."
    );
}

/// @brief it should give the cause of a read that it does again in the warning of the
/// missing input, which its first live sample clears.
TEST(CalculatorJoinTest, ShowsWhyAMissingInputDidNotLoad) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        failed_read(
            x::errors::Error(freighter::ERR_TYPE_UNREACHABLE, "The Core is away.")
        )
    );
    std::uint64_t align = 0;
    for (int i = 0; i < 1000 && heard->missing.empty(); i++) {
        auto frame = a_frame({1}, {1 + i * 0.001}, align++);
        calculator.compute(frame);
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    ASSERT_EQ(heard->missing.size(), 1U);
    EXPECT_EQ(heard->missing[0].message, "Input has no value");
    EXPECT_EQ(
        heard->missing[0].description,
        "b has no value yet, so joined has no output. The Core is away."
    );
    auto frame = a_frame({1}, {10}, align++);
    add(frame, B, B_CLOCK, {7}, {10}, 0);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>{7});
    ASSERT_EQ(heard->missing.size(), 2U);
    EXPECT_TRUE(heard->missing[1].empty());
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should show an input that can have no history as missing, with no cause
/// and no warning of a failed read.
TEST(CalculatorJoinTest, ShowsNoFailedReadForAnInputWithNoHistory) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        failed_read(x::errors::UNSUPPORTED)
    );
    std::uint64_t align = 0;
    for (int i = 0; i < 1000 && heard->missing.empty(); i++) {
        auto frame = a_frame({1}, {1 + i * 0.001}, align++);
        calculator.compute(frame);
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    ASSERT_EQ(heard->missing.size(), 1U);
    EXPECT_EQ(
        heard->missing[0].description,
        "b has no value yet, so joined has no output."
    );
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should read at once after a reset that comes before the next read of an
/// input, and send no new warning for a cause that it already shows.
TEST(CalculatorJoinTest, ReadsAtOnceAfterAResetInTheWait) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        [reads = std::make_shared<std::atomic<int>>(0)](
            const ::arc::stl::channels::Digest &,
            x::telem::Timestamp,
            x::telem::Timestamp,
            size_t
        ) {
            if ((*reads)++ > 0) return std::pair{b_history(), x::errors::NIL};
            return std::pair{
                x::telem::Frame(),
                x::errors::Error(freighter::ERR_TYPE_UNREACHABLE, "The Core is away.")
            };
        }
    );
    std::uint64_t align = 0;
    for (int i = 0; i < 1000 && heard->missing.empty(); i++) {
        auto frame = a_frame({1}, {18 + i * 0.001}, align++);
        calculator.compute(frame);
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    ASSERT_EQ(heard->missing.size(), 1U);
    for (int i = 0; i < 20; i++) {
        auto frame = a_frame({1}, {19.5 + i * 0.001}, align++);
        calculator.compute(frame);
    }
    EXPECT_EQ(heard->missing.size(), 1U);
    ASSERT_NIL(calculator.reset());
    const auto from = std::chrono::steady_clock::now();
    EXPECT_EQ(compute_until_joined(calculator, 20, align), std::vector<double>{18});
    EXPECT_LT(std::chrono::steady_clock::now() - from, std::chrono::seconds(4));
}

/// @brief it should never wait for a read that does not return, in a compute or in
/// its destructor.
TEST(CalculatorJoinTest, NeverWaitsForAReadThatDoesNotReturn) {
    auto heard = std::make_shared<Heard>();
    std::promise<void> release;
    {
        auto calculator = load_joined(
            {join_calculation(B)},
            heard,
            [gate = release.get_future().share()](
                const ::arc::stl::channels::Digest &,
                x::telem::Timestamp,
                x::telem::Timestamp,
                size_t
            ) {
                gate.wait();
                return std::pair{x::telem::Frame(), x::errors::NIL};
            }
        );
        auto frame = a_frame({1}, {10}, 0);
        add(frame, B, B_CLOCK, {7}, {10}, 0);
        calculator.compute(frame);
        EXPECT_EQ(joined_of(frame), std::vector<double>{7});
    }
    release.set_value();
}

/// @brief computes a frame of A, and of B when with_b is true, with one sample each,
/// stamped and valued at second s, and returns the values of JOINED.
std::vector<double> step(Calculator &calculator, const int s, const bool with_b) {
    const std::vector<double> at{static_cast<double>(s)};
    auto frame = a_frame(at, at, s);
    if (with_b) add(frame, B, B_CLOCK, at, at, s);
    calculator.compute(frame);
    return joined_of(frame);
}

/// @brief it should hold the last value of an input that goes quiet, for as long as
/// the primary goes on, with no warning.
TEST(CalculatorJoinTest, HoldsTheLastValueOfAQuietInput) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
    for (int s = 0; s < 6; s++)
        EXPECT_EQ(step(calculator, s, true), std::vector{static_cast<double>(s)});
    for (int s = 6; s < 60; s++)
        EXPECT_EQ(step(calculator, s, false), std::vector<double>{5});
    EXPECT_EQ(step(calculator, 7200, false), std::vector<double>{5});
    ASSERT_EQ(heard->missing.size(), 1U);
    EXPECT_TRUE(heard->missing[0].empty());
}

/// @brief returns a frame of one sample a second, valued at 1 to 4 for A and at ten
/// times that for B, with the samples of each input in one series, or in a series each
/// when its flag is true.
x::telem::Frame split_frame(const bool split_a, const bool split_b) {
    x::telem::Frame frame(16);
    const auto put = [&frame](
                         const ::arc::types::ChannelKey key,
                         const std::uint32_t clock,
                         const double scale,
                         const bool split
                     ) {
        if (!split) {
            const std::vector values{scale, 2 * scale, 3 * scale, 4 * scale};
            add(frame, key, clock, values, {1, 2, 3, 4}, 0);
            return;
        }
        for (int i = 1; i <= 4; i++)
            add(frame, key, clock, {i * scale}, {i * 1.0}, i - 1);
    };
    put(A, A_CLOCK, 1, split_a);
    put(B, B_CLOCK, 10, split_b);
    return frame;
}

/// @brief it should join each sample of a frame that brings some inputs in several
/// series, with a named primary and with none.
TEST(CalculatorJoinTest, JoinsEachSeriesOfAFrame) {
    for (const auto automatic: {false, true})
        for (const auto &[split_a, split_b]:
             {std::pair{false, false}, {true, false}, {false, true}, {true, true}}) {
            SCOPED_TRACE(
                "automatic " + std::to_string(automatic) + ", a " +
                std::to_string(split_a) + ", b " + std::to_string(split_b)
            );
            auto heard = std::make_shared<Heard>();
            auto calculator = load_joined(
                {join_calculation(B, false, automatic)},
                heard,
                nullptr
            );
            auto frame = split_frame(split_a, split_b);
            calculator.compute(frame);
            EXPECT_EQ(joined_of(frame), std::vector<double>({10, 20, 30, 40}));
        }
}

/// @brief it should keep each series of a frame that brings several of one input while
/// the primary is still to come.
TEST(CalculatorJoinTest, KeepsEachSeriesOfAnInputThatWaitsForThePrimary) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
    x::telem::Frame waits(8);
    for (int i = 1; i <= 4; i++)
        add(waits, B, B_CLOCK, {i * 10.0}, {i * 1.0}, i);
    calculator.compute(waits);
    EXPECT_TRUE(joined_of(waits).empty());
    auto frame = a_frame({1, 2, 3, 4}, {1, 2, 3, 4}, 0);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>({10, 20, 30, 40}));
}

/// @brief it should set the missing warning at the fourth compute with an input that
/// has no value, and clear it at the first output.
TEST(CalculatorJoinTest, SetsAndClearsTheMissingWarning) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
    for (int s = 0; s < 3; s++)
        EXPECT_TRUE(step(calculator, s, false).empty());
    EXPECT_TRUE(heard->missing.empty());
    for (int s = 3; s < 6; s++)
        EXPECT_TRUE(step(calculator, s, false).empty());
    ASSERT_EQ(heard->missing.size(), 1U);
    EXPECT_EQ(heard->missing[0].message, "Input has no value");
    EXPECT_EQ(
        heard->missing[0].description,
        "b has no value yet, so joined has no output."
    );
    EXPECT_EQ(step(calculator, 6, true), std::vector<double>{6});
    ASSERT_EQ(heard->missing.size(), 2U);
    EXPECT_TRUE(heard->missing[1].empty());
}

/// @brief it should keep the warning of samples that lost their times until the
/// calculations load again, beside the one of an input with no value.
TEST(CalculatorJoinTest, KeepsTheWarningOfSkippedSamplesUntilAReset) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
    auto lost = a_frame({1}, {1}, 100);
    lost.times = nullptr;
    calculator.compute(lost);
    EXPECT_TRUE(heard->missing.empty());
    x::telem::Frame passed;
    passed.times = std::move(a_frame({2}, {2}, 101).times);
    calculator.compute(passed);
    const std::string skipped =
        "joined may have left out some samples of a (" + std::to_string(A) +
        "), because their times did not arrive. The stored data is complete. Check the "
        "writer that gives the times of a.";
    ASSERT_EQ(heard->missing.size(), 1U);
    EXPECT_EQ(
        heard->missing[0],
        (common::Warning{"Skipped samples of a channel", skipped})
    );
    for (int s = 103; heard->missing.size() < 2 && s < 110; s++)
        EXPECT_TRUE(step(calculator, s, false).empty());
    ASSERT_EQ(heard->missing.size(), 2U);
    EXPECT_EQ(
        heard->missing[1],
        (common::Warning{
            "Input has no value",
            "b has no value yet, so joined has no output. " + skipped
        })
    );
    EXPECT_EQ(step(calculator, 111, true), std::vector<double>{111});
    ASSERT_EQ(heard->missing.size(), 3U);
    EXPECT_EQ(heard->missing[2], heard->missing[0]);
    ASSERT_NIL(calculator.reset());
    EXPECT_EQ(step(calculator, 112, true), std::vector<double>{112});
    ASSERT_EQ(heard->missing.size(), 4U);
    EXPECT_TRUE(heard->missing[3].empty());
}

/// @brief it should count no frame that holds only times toward the missing warning.
TEST(CalculatorJoinTest, CountsNoFrameOfTimesTowardTheMissingWarning) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
    for (int s = 0; s < 3; s++)
        EXPECT_TRUE(step(calculator, s, false).empty());
    for (std::uint64_t i = 0; i < 10; i++) {
        auto frame = a_frame({0}, {4}, 100 + i);
        x::telem::Frame times;
        times.times = std::move(frame.times);
        calculator.compute(times);
        EXPECT_TRUE(times.empty());
    }
    EXPECT_TRUE(heard->missing.empty());
    EXPECT_TRUE(step(calculator, 3, false).empty());
    EXPECT_EQ(heard->missing.size(), 1U);
}

/// @brief it should join once the time of the one input that waits for it comes.
TEST(CalculatorJoinTest, JoinsWhenTheTimeOfOneInputComes) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
    auto frame = a_frame({1}, {5}, 0);
    x::telem::Frame late;
    late.times = std::move(frame.times);
    add(frame, B, B_CLOCK, {7}, {5}, 0);
    calculator.compute(frame);
    EXPECT_TRUE(joined_of(frame).empty());
    calculator.compute(late);
    EXPECT_EQ(joined_of(late), std::vector<double>{7});
}

/// @brief it should take the next series of an input in the step that also brings the
/// time of the one before it, when one input or each input waits.
TEST(CalculatorJoinTest, TakesASeriesBesideTheTimeOfTheOneBeforeIt) {
    for (const auto both: {false, true}) {
        SCOPED_TRACE(both);
        auto heard = std::make_shared<Heard>();
        auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
        EXPECT_EQ(step(calculator, 1, true), std::vector<double>{1});
        auto early = a_frame({2}, {2}, 2);
        add(early, B, B_CLOCK, {2}, {2}, 2);
        x::telem::Frame waiting;
        x::telem::Frame late;
        for (size_t i = 0; i < early.size(); i++) {
            const auto key = early.channels->at(i);
            if (key == A && !both) continue;
            waiting.emplace(key, early.series->at(i).shallow_copy());
            const auto &time = early.times->at(i);
            late.emplace_time(time.group, time.series.shallow_copy());
        }
        calculator.compute(waiting);
        EXPECT_TRUE(joined_of(waiting).empty());
        if (both) add(late, A, A_CLOCK, {3}, {3}, 3);
        add(late, B, B_CLOCK, {3}, {3}, 3);
        calculator.compute(late);
        const auto want = both ? std::vector<double>{2, 3} : std::vector<double>{};
        EXPECT_EQ(joined_of(late), want);
        EXPECT_EQ(step(calculator, 4, true), std::vector<double>{4});
        EXPECT_EQ(step(calculator, 5, true), std::vector<double>{5});
    }
}

/// @brief it should give a primary sample the newest value of the other input, in the
/// step that brings both, when the time of a series comes after a later time of its
/// clock.
TEST(CalculatorJoinTest, TakesASeriesWhoseTimeComesAfterALaterOne) {
    struct Part {
        ::arc::types::ChannelKey key;
        std::uint64_t at;
        double second;
        bool data = true, time = true;
    };
    struct Step {
        std::vector<Part> parts;
        std::vector<double> want;
    };
    const auto data = [](const ::arc::types::ChannelKey key,
                         const std::uint64_t at,
                         const double second) {
        return Part{.key = key, .at = at, .second = second, .time = false};
    };
    const auto time = [](const ::arc::types::ChannelKey key,
                         const std::uint64_t at,
                         const double second) {
        return Part{.key = key, .at = at, .second = second, .data = false};
    };
    const std::vector<Step> b_passed{
        {.parts = {{B, 0, 1}}, .want = {}},
        {.parts = {data(B, 1, 2)}, .want = {}},
        {.parts = {time(B, 2, 3)}, .want = {}},
    };
    const auto after = [&b_passed](Step last) {
        auto steps = b_passed;
        steps.push_back(std::move(last));
        return steps;
    };
    const std::vector<std::pair<std::string, std::vector<Step>>> cases{
        {"beside a newer series of the other input",
         after({.parts = {{A, 0, 4}, data(B, 2, 3), time(B, 1, 2)}, .want = {3}})},
        {"with no newer series",
         after({.parts = {{A, 0, 4}, time(B, 1, 2)}, .want = {2}})},
        {"never", after({.parts = {{A, 0, 4}, data(B, 2, 3)}, .want = {3}})},
        {"of the primary, from before the other input had a value",
         {{.parts = {{B, 0, 3}}, .want = {}},
          {.parts = {data(A, 0, 1)}, .want = {}},
          {.parts = {time(A, 1, 4)}, .want = {}},
          {.parts = {data(A, 1, 4), time(A, 0, 1)}, .want = {3}},
          {.parts = {}, .want = {}}}},
    };
    for (const auto &[name, steps]: cases) {
        SCOPED_TRACE(name);
        auto calculator = load_joined(
            {join_calculation(B)},
            std::make_shared<Heard>(),
            nullptr
        );
        for (size_t i = 0; i < steps.size(); i++) {
            SCOPED_TRACE(i);
            x::telem::Frame frame;
            for (const auto &p: steps[i].parts) {
                x::telem::Frame part;
                add(part,
                    p.key,
                    p.key == A ? A_CLOCK : B_CLOCK,
                    {p.second},
                    {p.second},
                    p.at);
                if (p.time)
                    frame.emplace_time(
                        x::telem::NO_GROUP,
                        std::move(part.times->front().series)
                    );
                if (p.data) frame.emplace(p.key, std::move(part.series->front()));
            }
            calculator.compute(frame);
            EXPECT_EQ(joined_of(frame), steps[i].want);
        }
    }
}

/// @brief it should name once an input that a join reads for its samples and stamps.
TEST(CalculatorJoinTest, NamesOnceAMissingInputReadForItsSamplesAndStamps) {
    auto c = join_calculation(B);
    auto of = on_node("of_b", B);
    of.type = "time.of";
    of.outputs = {timestamp_param(::arc::ir::default_output_param)};
    c.program.nodes.push_back(of);
    for (auto &n: c.program.nodes)
        if (n.key == "join") {
            n.inputs.push_back(timestamp_param("in_2"));
            n.outputs.push_back(timestamp_param("out_2"));
        }
    c.program.edges.emplace_back(
        ::arc::ir::Handle{"of_b", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"join", "in_2"},
        ::arc::ir::EdgeKind::Continuous
    );
    c.program.root.strata[0].push_back(::arc::ir::node_member("of_b"));
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({c}, heard, nullptr);
    for (int s = 0; s < 4; s++)
        EXPECT_TRUE(step(calculator, s, false).empty());
    ASSERT_EQ(heard->missing.size(), 1U);
    EXPECT_EQ(
        heard->missing[0].description,
        "b has no value yet, so joined has no output."
    );
}

/// @brief it should clear the missing warning at the first compute of a reloaded
/// calculator that has no join.
TEST(CalculatorJoinTest, ClearsTheMissingWarningWhenAReloadDropsTheJoin) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
    for (int s = 0; s < 4; s++)
        EXPECT_TRUE(step(calculator, s, false).empty());
    ASSERT_EQ(heard->missing.size(), 1U);
    EXPECT_FALSE(heard->missing[0].empty());
    auto reloaded = load_joined({calculation(A, JOINED, "neg")}, heard, nullptr);
    EXPECT_EQ(step(reloaded, 4, false), std::vector<double>{-4});
    ASSERT_EQ(heard->missing.size(), 2U);
    EXPECT_TRUE(heard->missing[1].empty());
}

/// @brief it should join an arrival-timed input by its newest sample, and read no
/// stored sample of it.
TEST(CalculatorJoinTest, JoinsAnArrivalTimedInputWithNoRead) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(V, true)},
        heard,
        read_of(x::telem::Frame())
    );
    auto frame = a_frame({1, 2}, {9, 10}, 0);
    x::telem::Series v(std::vector{4.0});
    frame.emplace(V, std::move(v));
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>({4, 4}));
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->reads.empty());
}

/// @brief it should send no time for an output of a primary that has neither a clock
/// nor a group, live and after a wait for a read.
TEST(CalculatorJoinTest, SendsNoTimeForAPrimaryWithNoTime) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        late_read(std::chrono::milliseconds(20))
    );
    x::telem::Frame first(A, x::telem::Series(std::vector<double>{5}));
    calculator.compute(first);
    ASSERT_TRUE(joined_of(first).empty());
    const auto woken = compute_until_woken(calculator);
    EXPECT_EQ(joined_of(woken), std::vector<double>{7});
    EXPECT_EQ(woken.times, nullptr);
    EXPECT_EQ(woken.groups, nullptr);
    x::telem::Series second(std::vector<double>{6});
    second.alignment = x::telem::Alignment(1);
    x::telem::Frame live(A, std::move(second));
    calculator.compute(live);
    EXPECT_EQ(joined_of(live), std::vector<double>{7});
    EXPECT_EQ(live.times, nullptr);
    EXPECT_EQ(live.groups, nullptr);
}

/// @brief it should give an output that waited for a read, of a primary that a local
/// writer timed by its group, a group with its time.
TEST(CalculatorJoinTest, GroupsALateOutputOfAGroupedPrimary) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B)},
        heard,
        late_read(std::chrono::milliseconds(20))
    );
    x::telem::Frame first(A, x::telem::Series(std::vector<double>{5}));
    first.writer = 9;
    first.groups = std::make_unique<std::vector<std::uint32_t>>(1, 3);
    first.emplace_time(3, x::telem::Series(std::vector{x::telem::Timestamp(secs(10))}));
    calculator.compute(first);
    ASSERT_TRUE(joined_of(first).empty());
    const auto woken = compute_until_woken(calculator);
    EXPECT_EQ(joined_of(woken), std::vector<double>{7});
    ASSERT_EQ(woken.size(), 1U);
    ASSERT_NE(woken.groups, nullptr);
    const auto *time = woken.time(woken.groups->at(0));
    ASSERT_NE(time, nullptr);
    EXPECT_EQ(time->values<std::int64_t>(), std::vector<std::int64_t>{secs(10)});
}

/// @brief returns the time of each sample that frame holds for key, by the group of its
/// series. A series with no time, or a time of another length, gives none.
std::vector<std::int64_t>
group_times_of(const x::telem::Frame &frame, const ::arc::types::ChannelKey key) {
    std::vector<std::int64_t> times;
    if (frame.groups == nullptr) return times;
    for (size_t i = 0; i < frame.size(); i++) {
        if (frame.channels->at(i) != key) continue;
        const auto *time = frame.time(frame.groups->at(i));
        if (time == nullptr || time->size() != frame.series->at(i).size()) return {};
        const auto values = time->values<std::int64_t>();
        times.insert(times.end(), values.begin(), values.end());
    }
    return times;
}

/// @brief it should give each sample of the outputs that waited for one read, of a
/// primary that a local writer timed by its group, its own time, and so should a
/// calculation of the outputs.
TEST(CalculatorJoinTest, GroupsEachLateOutputOfAGroupedPrimary) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B), calculation(JOINED, NEGATED, "neg")},
        heard,
        late_read(std::chrono::milliseconds(50))
    );
    const std::vector<std::vector<std::int64_t>> stamps{
        {secs(10)},
        {secs(11), secs(12)}
    };
    for (std::uint32_t i = 0; i < stamps.size(); i++) {
        x::telem::Series data(std::vector<double>(stamps[i].size(), 5));
        data.alignment = x::telem::Alignment(i + 1, 0);
        x::telem::Frame frame(A, std::move(data));
        frame.writer = 9;
        frame.groups = std::make_unique<std::vector<std::uint32_t>>(1, 3);
        x::telem::Series time(stamps[i], x::telem::TIMESTAMP_T);
        time.alignment = x::telem::Alignment(i + 1, 0);
        frame.emplace_time(3, std::move(time));
        calculator.compute(frame);
        ASSERT_TRUE(joined_of(frame).empty());
    }
    const auto woken = compute_until_woken(calculator);
    EXPECT_EQ(joined_of(woken), std::vector<double>({7, 7, 7}));
    for (const auto key: {JOINED, NEGATED}) {
        SCOPED_TRACE(key);
        EXPECT_EQ(
            group_times_of(woken, key),
            std::vector<std::int64_t>({secs(10), secs(11), secs(12)})
        );
    }
}

/// @brief it should give each text of the outputs of several grouped series its time.
TEST(CalculatorJoinTest, GroupsTheTextOfSeveralSeries) {
    constexpr ::arc::types::ChannelKey text = 4096, copy = 4097;
    auto copies = calculation(text, copy, "copy");
    auto &nodes = copies.program.nodes;
    nodes.erase(nodes.begin() + 1);
    nodes.front().outputs.front().type.kind = ::arc::types::Kind::String;
    nodes.back().inputs.front().type.kind = ::arc::types::Kind::String;
    copies.program.edges.clear();
    copies.program.edges.emplace_back(
        ::arc::ir::Handle{"on", ::arc::ir::default_output_param},
        ::arc::ir::Handle{"write", ::arc::ir::default_input_param},
        ::arc::ir::EdgeKind::Continuous
    );
    copies.program.root.strata.clear();
    for (const auto &key: {"on", "write"})
        copies.program.root.strata.push_back({::arc::ir::node_member(key)});
    auto calculator = load_joined(
        {copies},
        std::make_shared<Heard>(),
        nullptr,
        {{.key = text, .data_type = x::telem::STRING_T, .name = "text"},
         {.key = copy,
          .data_type = x::telem::STRING_T,
          .is_virtual = true,
          .name = "copy"}}
    );
    x::telem::Frame frame(2);
    frame.writer = 9;
    frame.groups = std::make_unique<std::vector<std::uint32_t>>();
    const std::vector<std::vector<std::string>> values{{"a"}, {"bb", ""}};
    const std::vector<std::vector<std::int64_t>> stamps{{1}, {2, 3}};
    for (std::uint32_t i = 0; i < values.size(); i++) {
        x::telem::Series data(values[i]);
        x::telem::Series time(stamps[i], x::telem::TIMESTAMP_T);
        data.alignment = time.alignment = x::telem::Alignment(1, i);
        frame.emplace(text, std::move(data));
        frame.groups->back() = i;
        frame.emplace_time(i, std::move(time));
    }
    calculator.compute(frame);
    std::vector<std::string> copied;
    for (const auto [key, series]: frame)
        if (key == copy)
            for (const auto &v: series.strings())
                copied.push_back(v);
    EXPECT_EQ(copied, std::vector<std::string>({"a", "bb", ""}));
    EXPECT_EQ(group_times_of(frame, copy), std::vector<std::int64_t>({1, 2, 3}));
}

/// @brief it should read no stored sample for a calculation with no join.
TEST(CalculatorJoinTest, ReadsNothingWithoutAJoin) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {calculation(A, JOINED, "neg")},
        heard,
        read_of(x::telem::Frame())
    );
    auto frame = a_frame({1, 2}, {9, 10}, 0);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>({-1, -2}));
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->reads.empty());
    ASSERT_EQ(heard->missing.size(), 1U);
    EXPECT_TRUE(heard->missing[0].empty());
}

/// @brief the clock of JOINED when its calculation has no primary.
constexpr std::uint32_t OWN = JOINED & ((1U << 20) - 1);

/// @brief it should time the result of a calculation with no primary by a clock of its
/// own, with the stamps of the lead, and count its samples without a gap.
TEST(CalculatorAutomaticTest, GivesTheResultAClockOfItsOwn) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B, false, true)}, heard, nullptr);
    std::optional<std::uint64_t> next;
    size_t outputs = 0;
    for (int i = 0; i < 40; i++) {
        const auto s = 1 + i * 0.01;
        x::telem::Frame frame(4);
        add(frame, A, A_CLOCK, {s}, {s}, i);
        add(frame, B, B_CLOCK, {s * 2}, {s}, i);
        calculator.compute(frame);
        for (const auto &[key, series]: frame) {
            if (key != JOINED) continue;
            outputs += series.size();
            EXPECT_EQ(series.clock, OWN);
            EXPECT_EQ(series.at<double>(-1), s * 2);
            const auto time = common::stamps_of(frame, JOINED, series);
            ASSERT_TRUE(time.has_value());
            EXPECT_EQ(
                time.value().at<x::telem::Timestamp>(-1),
                x::telem::Timestamp(secs(s))
            );
            // The first outputs come before an input leads.
            if (i > 5 && next.has_value()) {
                EXPECT_EQ(series.alignment.uint64(), *next);
            }
            next = series.alignment.uint64() + series.size();
        }
    }
    EXPECT_EQ(outputs, 40);
}

/// @brief it should keep each series of a frame that brings several of one input while
/// the other input is still to come.
TEST(CalculatorAutomaticTest, KeepsEachSeriesOfAnInputThatWaitsForAnotherOne) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B, false, true)}, heard, nullptr);
    x::telem::Frame both(4);
    add(both, A, A_CLOCK, {1, 2, 3}, {0.5, 1, 1.5}, 0);
    add(both, B, B_CLOCK, {10, 20, 30}, {0.5, 1, 1.5}, 0);
    calculator.compute(both);
    EXPECT_EQ(joined_of(both), std::vector<double>({10, 20, 30}));
    x::telem::Frame waits(10);
    for (int i = 4; i <= 8; i++)
        add(waits, B, B_CLOCK, {i * 10.0}, {i * 0.5}, i - 1);
    calculator.compute(waits);
    EXPECT_TRUE(joined_of(waits).empty());
    auto frame = a_frame({4, 5, 6, 7, 8}, {2, 2.5, 3, 3.5, 4}, 3);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>({40, 50, 60, 70, 80}));
}

/// @brief it should compute each series of a frame that brings several of its one
/// input.
TEST(CalculatorSeriesTest, ComputesEachSeriesOfItsInput) {
    auto calculator = load_local({calculation(BASE, CALC, "neg")});
    x::telem::Frame frame(8);
    for (int i = 1; i <= 4; i++)
        add(frame, BASE, CLOCK, {i * 1.0}, {i * 1.0}, i - 1);
    calculator.compute(frame);
    std::vector<double> values;
    for (const auto &[key, series]: frame)
        if (key == CALC)
            for (const auto v: series.values<double>())
                values.push_back(v);
    EXPECT_EQ(values, std::vector<double>({-1, -2, -3, -4}));
}

/// @brief it should read the samples that a median needs, of each input, once.
TEST(CalculatorAutomaticTest, LoadsEachInputWithItsLastSamples) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B, false, true)},
        heard,
        [](const ::arc::stl::channels::Digest &ch,
           x::telem::Timestamp,
           x::telem::Timestamp,
           size_t) {
            return std::pair{
                ch.key == B ? b_history() : x::telem::Frame(),
                x::errors::NIL
            };
        }
    );
    std::uint64_t align = 0;
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{18});
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->reads.size(), 2U);
    EXPECT_EQ(heard->reads[0].key, A);
    EXPECT_EQ(heard->reads[1].key, B);
    EXPECT_EQ(heard->counts, std::vector<size_t>(2, ::arc::stl::join::LOOK_BACK));
}

/// @brief it should give an output to a sample that came before the read of a quiet
/// input landed, with no further sample.
TEST(CalculatorAutomaticTest, GivesAnOutputToASampleFromBeforeTheReadLanded) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B, false, true)},
        heard,
        [](const ::arc::stl::channels::Digest &ch,
           x::telem::Timestamp,
           x::telem::Timestamp,
           size_t) {
            std::this_thread::sleep_for(std::chrono::milliseconds(50));
            return std::pair{
                ch.key == B ? b_stored({7}, {1}) : x::telem::Frame(),
                x::errors::NIL
            };
        }
    );
    auto first = a_frame({5}, {10}, 0);
    calculator.compute(first);
    EXPECT_TRUE(joined_of(first).empty());
    std::vector<double> joined;
    std::vector<std::int64_t> stamps;
    const auto end = Calculator::now() + x::telem::SECOND.nanoseconds();
    while (Calculator::now() < end) {
        const auto at = calculator.wakes_at();
        if (at.has_value() && at.value() <= Calculator::now()) {
            x::telem::Frame woken;
            calculator.compute(woken);
            for (const auto &[key, series]: woken) {
                if (key != JOINED) continue;
                for (const auto v: series.values<double>())
                    joined.push_back(v);
                const auto time = common::stamps_of(woken, JOINED, series);
                ASSERT_TRUE(time.has_value());
                for (const auto v: time.value().values<std::int64_t>())
                    stamps.push_back(v);
            }
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    EXPECT_EQ(joined, std::vector<double>{7});
    EXPECT_EQ(stamps, std::vector<std::int64_t>{secs(10)});
}

/// @brief it should show at once why an input is missing when its read failed, for one
/// sample with no other after it.
TEST(CalculatorAutomaticTest, ShowsAFailedReadAfterOneSample) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B, false, true)},
        heard,
        [](const ::arc::stl::channels::Digest &ch,
           x::telem::Timestamp,
           x::telem::Timestamp,
           size_t) {
            return std::pair{
                x::telem::Frame(),
                ch.key == B ? x::errors::Error(
                                  freighter::ERR_TYPE_UNREACHABLE,
                                  "The Core is away."
                              )
                            : x::errors::NIL
            };
        }
    );
    auto frame = a_frame({5}, {10}, 0);
    calculator.compute(frame);
    EXPECT_TRUE(joined_of(frame).empty());
    const auto end = Calculator::now() + x::telem::SECOND.nanoseconds();
    while (Calculator::now() < end) {
        const auto at = calculator.wakes_at();
        if (at.has_value() && at.value() <= Calculator::now()) {
            x::telem::Frame woken;
            calculator.compute(woken);
            EXPECT_TRUE(joined_of(woken).empty());
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    ASSERT_EQ(heard->missing.size(), 1U);
    EXPECT_EQ(
        heard->missing[0].description,
        "b has no value yet, so joined has no output. The Core is away."
    );
}

/// @brief it should give the same outputs, at the same alignments, for two inputs on
/// one clock when the stamps of one come inside a longer time series.
TEST(CalculatorAutomaticTest, SeesOneClockWhenTheTimeIsLongerThanTheData) {
    const auto outputs = [](const bool exact) {
        auto calculator = load_joined(
            {join_calculation(B, false, true)},
            std::make_shared<Heard>(),
            nullptr
        );
        std::vector<std::tuple<double, std::int64_t, std::uint64_t>> all;
        for (int i = 0; i < 40; i += 2) {
            const auto s = 1 + i * 0.01;
            auto frame = a_frame({s, s + 0.01}, {s, s + 0.01}, i);
            if (exact)
                add(frame, B, A_CLOCK, {s}, {s + 0.01}, i + 1);
            else {
                x::telem::Series data(std::vector{s});
                data.alignment = x::telem::Alignment(1, i + 1);
                data.clock = A_CLOCK;
                frame.emplace(B, std::move(data));
            }
            calculator.compute(frame);
            for (const auto &[key, series]: frame) {
                if (key != JOINED) continue;
                const auto time = common::stamps_of(frame, JOINED, series);
                EXPECT_TRUE(time.has_value());
                if (!time.has_value()) return all;
                for (size_t k = 0; k < series.size(); k++)
                    all.emplace_back(
                        series.at<double>(static_cast<int>(k)),
                        time.value().at<std::int64_t>(static_cast<int>(k)),
                        series.alignment.uint64() + k
                    );
            }
        }
        return all;
    };
    const auto want = outputs(true);
    EXPECT_GE(want.size(), 39U);
    EXPECT_EQ(outputs(false), want);
}

/// @brief returns a read that gives NEGATED the stored sample -7 at 1 s on the clock of
/// B, and each other channel none.
Calculator::ReadStored read_negated() {
    return [](const ::arc::stl::channels::Digest &ch,
              x::telem::Timestamp,
              x::telem::Timestamp,
              size_t) {
        x::telem::Frame frame(1);
        if (ch.key == NEGATED)
            add_stored(
                frame,
                x::telem::Series(std::vector<double>{-7}),
                1,
                0,
                B_CLOCK,
                NEGATED
            );
        return std::pair{std::move(frame), x::errors::NIL};
    };
}

/// @brief it should read the stored samples of an input that is a calculation, and hold
/// the last one for its first output.
TEST(CalculatorAutomaticTest, LoadsAnInputThatIsACalculation) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {calculation(B, NEGATED, "neg"), join_calculation(NEGATED, false, true)},
        heard,
        read_negated()
    );
    std::uint64_t align = 0;
    EXPECT_EQ(compute_until_joined(calculator, 10, align), std::vector<double>{-7});
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->reads.size(), 2U);
    EXPECT_EQ(heard->reads[0].key, A);
    EXPECT_EQ(heard->reads[1].key, NEGATED);
}

/// @brief it should not read an input whose values depend on where they start, and give
/// no output until its first live value.
TEST(CalculatorAutomaticTest, DoesNotLoadACumulativeInput) {
    auto heard = std::make_shared<Heard>();
    auto negated = calculation(B, NEGATED, "neg");
    negated.cumulative = true;
    auto calculator = load_joined(
        {negated, join_calculation(NEGATED, false, true)},
        heard,
        read_negated()
    );
    for (int i = 0; i < 100; i++) {
        auto frame = a_frame({1}, {10 + i * 0.001}, i);
        calculator.compute(frame);
        EXPECT_TRUE(joined_of(frame).empty());
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    auto frame = a_frame({1}, {20}, 100);
    add(frame, B, B_CLOCK, {3}, {20}, 0);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>{-3});
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->reads.size(), 1U);
    EXPECT_EQ(heard->reads[0].key, A);
}

/// @brief it should ask for a compute when an input that could lead goes quiet, and
/// give the waiting samples of the other input to a compute with an empty frame.
TEST(CalculatorAutomaticTest, WakesWhenTheLeadStops) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B, false, true)}, heard, nullptr);
    EXPECT_FALSE(calculator.wakes_at().has_value());
    for (int i = 0; i < 40; i++) {
        const auto s = 1 + i * 0.01;
        x::telem::Frame frame(4);
        add(frame, A, A_CLOCK, {s}, {s}, i);
        add(frame, B, B_CLOCK, {s}, {s}, i);
        calculator.compute(frame);
    }
    x::telem::Frame alone(2);
    add(alone, B, B_CLOCK, {7}, {1.405}, 40);
    calculator.compute(alone);
    EXPECT_TRUE(joined_of(alone).empty());
    const auto at = calculator.wakes_at();
    ASSERT_TRUE(at.has_value());
    EXPECT_GT(at.value(), Calculator::now());
    x::telem::Frame early;
    calculator.compute(early);
    EXPECT_TRUE(early.empty());
    std::this_thread::sleep_for(
        std::chrono::nanoseconds(at.value() - Calculator::now())
    );
    // A frame of only times, which no input waits for, wakes it as an empty one does.
    auto ahead = a_frame({2}, {2}, 41);
    x::telem::Frame woken;
    woken.times = std::move(ahead.times);
    calculator.compute(woken);
    EXPECT_EQ(joined_of(woken), std::vector<double>{7});
    EXPECT_FALSE(calculator.wakes_at().has_value());
}

/// @brief it should pair two channels of one time group of a local writer sample by
/// sample, though their series name no clock.
TEST(CalculatorAutomaticTest, JoinsTwoChannelsOfOneLocalGroup) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B, false, true)}, heard, nullptr);
    std::vector<double> joined;
    for (int i = 0; i < 40; i++) {
        const auto s = 1 + i * 0.01;
        x::telem::Frame frame(2);
        frame.writer = 9;
        for (const auto &[key, value]:
             {std::pair{A, s}, std::pair{B, static_cast<double>(i)}}) {
            x::telem::Series data(std::vector{value});
            data.alignment = x::telem::Alignment(1, i);
            frame.emplace(key, std::move(data));
        }
        frame.groups = std::make_unique<std::vector<std::uint32_t>>(2, 3);
        x::telem::Series time(std::vector{x::telem::Timestamp(secs(s))});
        time.alignment = x::telem::Alignment(1, i);
        frame.emplace_time(3, std::move(time));
        calculator.compute(frame);
        for (const auto v: joined_of(frame))
            joined.push_back(v);
    }
    std::vector<double> want(40);
    // NOLINTNEXTLINE(modernize-use-ranges): macOS libc++ has no std::ranges::iota.
    std::iota(want.begin(), want.end(), 0);
    EXPECT_EQ(joined, want);
}

/// @brief it should give the same output of two grouped results however many series of
/// its input one frame of a local writer holds.
TEST(CalculatorAutomaticTest, JoinsGroupedResultsOfSeveralSeries) {
    constexpr ::arc::types::ChannelKey other = 4096;
    auto automatic = join_calculation(other, false, true);
    automatic.program.nodes.front() = on_node("read_a", NEGATED);
    using Joined = std::pair<std::vector<double>, std::vector<std::int64_t>>;
    const auto join = [&](const bool split) -> Joined {
        auto calculator = load_joined(
            {calculation(U, NEGATED, "neg"), calculation(V, other, "neg"), automatic},
            std::make_shared<Heard>(),
            nullptr,
            {{.key = other,
              .data_type = x::telem::FLOAT64_T,
              .is_virtual = true,
              .name = "other"}}
        );
        Joined out;
        for (std::uint32_t i = 0; i < 40; i++) {
            x::telem::Frame frame(3);
            frame.writer = 9;
            frame.groups = std::make_unique<std::vector<std::uint32_t>>();
            const auto put = [&](const ::arc::types::ChannelKey key,
                                 const std::uint32_t at,
                                 const std::uint32_t n) {
                x::telem::Series data(x::telem::FLOAT64_T, n);
                x::telem::Series time(x::telem::TIMESTAMP_T, n);
                for (std::uint32_t k = at; k < at + n; k++) {
                    data.write(static_cast<double>(k));
                    time.write(secs(1 + k * 0.01));
                }
                data.alignment = time.alignment = x::telem::Alignment(1, at);
                const auto group = static_cast<std::uint32_t>(frame.size());
                frame.emplace(key, std::move(data));
                frame.groups->back() = group;
                frame.emplace_time(group, std::move(time));
            };
            if (split && i % 2 == 0) {
                put(U, 2 * i, 1);
                put(U, 2 * i + 1, 1);
            } else
                put(U, 2 * i, 2);
            put(V, 2 * i, 2);
            calculator.compute(frame);
            const auto joined = joined_of(frame);
            out.first.insert(out.first.end(), joined.begin(), joined.end());
            const auto times = times_of(frame, JOINED);
            out.second.insert(out.second.end(), times.begin(), times.end());
        }
        return out;
    };
    const auto whole = join(false);
    ASSERT_FALSE(whole.first.empty());
    EXPECT_EQ(join(true), whole);
}

/// @brief it should give a calculation over two results of one local writer the same
/// outputs as over results on two clocks, when the first samples of one result wait for
/// a read and come in a frame with no writer.
TEST(CalculatorAutomaticTest, KeepsTheClockOfALateGroupedResult) {
    constexpr ::arc::types::ChannelKey over = (1U << 20) + 112, other = 113,
                                       other_clock = 114;
    const auto outputs = [&](const bool grouped) {
        auto over_both = join_calculation(NEGATED, false, true);
        over_both.channel = over;
        auto &nodes = over_both.program.nodes;
        nodes.front() = on_node("read_a", JOINED);
        nodes.back().inputs.back() = channel_param(over);
        nodes.back().channels.write = {{over, "channel"}};
        // The read of B lands between two computes. The read of over_both lands after
        // JOINED comes: once it lands, over_both passes each stamp that has no JOINED.
        std::promise<void> release, release_over;
        const auto landed = std::make_shared<std::promise<void>>();
        auto calculator = load_joined(
            {join_calculation(B), calculation(other, NEGATED, "neg"), over_both},
            std::make_shared<Heard>(),
            [landed,
             released = release.get_future().share(),
             over_released = release_over.get_future().share()](
                const ::arc::stl::channels::Digest &ch,
                x::telem::Timestamp,
                x::telem::Timestamp,
                size_t
            ) {
                if (ch.key != B) {
                    over_released.wait();
                    return std::pair{x::telem::Frame(), x::errors::NIL};
                }
                released.wait();
                // The thread gives the result to the join before it exits.
                landed->set_value_at_thread_exit();
                return std::pair{b_stored({7}, {1}), x::errors::NIL};
            },
            {{.key = over,
              .data_type = x::telem::FLOAT64_T,
              .is_virtual = true,
              .name = "over"},
             {.key = other, .data_type = x::telem::FLOAT64_T, .name = "other"}}
        );
        std::vector<std::pair<double, std::int64_t>> all;
        // Returns whether frame, once computed, holds a sample of JOINED.
        const auto compute = [&](x::telem::Frame frame) {
            calculator.compute(frame);
            for (const auto &[key, series]: frame) {
                if (key != over) continue;
                const auto time = common::stamps_of(frame, over, series);
                EXPECT_TRUE(time.has_value());
                if (!time.has_value()) continue;
                for (int k = 0; std::cmp_less(k, series.size()); k++)
                    all.emplace_back(
                        series.at<double>(k),
                        time.value().at<std::int64_t>(k)
                    );
            }
            return !joined_of(frame).empty();
        };
        const auto live = [&](const int i) {
            x::telem::Frame frame(4);
            const auto give = [&](const ::arc::types::ChannelKey key,
                                  const std::uint32_t clock,
                                  const std::uint32_t group,
                                  const double at) {
                if (!grouped) {
                    add(frame, key, clock, {at}, {at}, i);
                    return;
                }
                x::telem::Series data(std::vector{at});
                x::telem::Series time(std::vector{x::telem::Timestamp(secs(at))});
                data.alignment = time.alignment = x::telem::Alignment(1, i);
                frame.emplace(key, std::move(data));
                frame.groups->back() = group;
                frame.emplace_time(group, std::move(time));
            };
            if (grouped) {
                frame.writer = 9;
                frame.groups = std::make_unique<std::vector<std::uint32_t>>();
            }
            give(A, A_CLOCK, 3, 10 + i);
            give(other, other_clock, 4, 10.5 + i);
            return compute(std::move(frame));
        };
        for (int i = 0; i < 10; i++)
            EXPECT_FALSE(live(i));
        release.set_value();
        if (landed->get_future().wait_for(std::chrono::seconds(30)) !=
            std::future_status::ready) {
            ADD_FAILURE() << "the read of the stored samples of B did not land";
            release_over.set_value();
            return all;
        }
        // A sample of B, which no stamp of A reaches, gives JOINED its turn.
        x::telem::Frame late(1);
        add(late, B, B_CLOCK, {8}, {100}, 1);
        EXPECT_TRUE(compute(std::move(late)));
        for (int i = 10; i < 40; i++)
            EXPECT_TRUE(live(i));
        release_over.set_value();
        return all;
    };
    const auto want = outputs(false);
    // Each sample of both results but the first of JOINED makes an output.
    ASSERT_EQ(want.size(), 79U);
    EXPECT_EQ(want.front(), std::pair(-10.5, secs(10.5)));
    EXPECT_EQ(outputs(true), want);
}

/// @brief it should give a calculation over two results of one local writer the same
/// outputs as over results on two clocks, also when a frame holds no sample of one.
TEST(CalculatorAutomaticTest, KeepsTheClockOfAGroupedResultWhenAnotherIsMissing) {
    constexpr ::arc::types::ChannelKey SECOND = 108;
    const auto outputs = [](const bool grouped, const int every) {
        auto over_both = join_calculation(SECOND, false, true);
        over_both.program.nodes.front() = on_node("read_a", NEGATED);
        auto calculator = load_joined(
            {calculation(A, NEGATED, "neg"), calculation(B, SECOND, "neg"), over_both},
            std::make_shared<Heard>(),
            nullptr,
            {{.key = SECOND,
              .data_type = x::telem::FLOAT64_T,
              .is_virtual = true,
              .name = "second"}}
        );
        std::vector<std::pair<double, std::int64_t>> all;
        std::uint64_t taken = 0;
        for (int i = 0; i < 60; i++) {
            const auto s = 1 + i * 0.01;
            x::telem::Frame frame(4);
            const auto give = [&](const ::arc::types::ChannelKey key,
                                  const std::uint32_t clock,
                                  const std::uint32_t group,
                                  const double at,
                                  const std::uint64_t alignment) {
                if (!grouped) {
                    add(frame, key, clock, {at}, {at}, alignment);
                    return;
                }
                x::telem::Series data(std::vector{at});
                data.alignment = x::telem::Alignment(1, alignment);
                frame.emplace(key, std::move(data));
                frame.groups->back() = group;
                x::telem::Series time(std::vector{x::telem::Timestamp(secs(at))});
                time.alignment = x::telem::Alignment(1, alignment);
                frame.emplace_time(group, std::move(time));
            };
            if (grouped) {
                frame.writer = 9;
                frame.groups = std::make_unique<std::vector<std::uint32_t>>();
            }
            if (i % every == 0) give(A, A_CLOCK, 3, s, taken++);
            give(B, B_CLOCK, 4, s + 0.005, i);
            calculator.compute(frame);
            for (const auto &[key, series]: frame) {
                if (key != JOINED) continue;
                const auto time = common::stamps_of(frame, JOINED, series);
                EXPECT_TRUE(time.has_value());
                if (!time.has_value()) return all;
                for (int k = 0; std::cmp_less(k, series.size()); k++)
                    all.emplace_back(
                        series.at<double>(k),
                        time.value().at<std::int64_t>(k)
                    );
            }
        }
        return all;
    };
    for (const int every: {1, 2}) {
        SCOPED_TRACE(every);
        const auto want = outputs(false, every);
        EXPECT_GE(want.size(), 50U);
        EXPECT_EQ(outputs(true, every), want);
    }
}
}
