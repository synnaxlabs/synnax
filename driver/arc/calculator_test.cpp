// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <future>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/runtime/testutil/module.h"
#include "driver/arc/calculator.h"
#include "driver/arc/task.h"
#include "wasmtime/wat.hh"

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
            x::telem::INT64_T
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

    /// @brief creates an int64 channel on its own new index channel, and returns the
    /// data channel and its index.
    [[nodiscard]] std::pair<synnax::channel::Channel, synnax::channel::Channel>
    create_indexed(const std::string &name) const {
        const auto index = ASSERT_NIL_P(this->client->channels.create(
            make_unique_channel_name(name + "_time"),
            x::telem::TIMESTAMP_T,
            0,
            true
        ));
        const auto data = ASSERT_NIL_P(this->client->channels.create(
            make_unique_channel_name(name),
            x::telem::INT64_T,
            index.key
        ));
        return {data, index};
    }

    /// @brief loads a calculator for a program that reads ch.
    [[nodiscard]] Calculator load(
        const synnax::channel::Channel &ch,
        const std::int64_t loop_budget = ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        ::arc::runtime::scheduler::ErrorHandler on_error =
            ::arc::runtime::scheduler::noop_handler
    ) const {
        const auto calculations = ASSERT_NIL_P(
            this->client->arcs.calculations({ch.key})
        );
        const ::arc::runtime::Config cfg{
            .retrieve_channels = [client = this->client](
                                     const std::vector<::arc::types::ChannelKey> &keys
                                 )
                -> std::pair<
                    std::vector<::arc::runtime::state::ChannelDigest>,
                    x::errors::Error> {
                auto [channels, err] = client->channels.retrieve(keys);
                if (err) return {{}, err};
                std::vector<::arc::runtime::state::ChannelDigest> digests;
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
                {.on_error = std::move(on_error)}
            )
        );
    }
};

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

/// @brief it should load a calculation over channels of two indexes, and pair their
/// samples by sample time.
TEST_F(CalculatorTest, JoinsIndexedInputsBySampleTime) {
    const auto [a, a_index] = this->create_indexed("calc_a");
    const auto [b, b_index] = this->create_indexed("calc_b");
    const auto calc = this->create_calculated("calc_sum", a.name + " + " + b.name);
    auto calculator = this->load(calc);
    const auto stamp = x::telem::Timestamp::now();
    // The streamer and the bus give each series of an indexed channel the clock of its
    // index, and a series with no clock has no index.
    x::telem::Frame frame(4);
    for (const auto &[key, index, value]: {
             std::tuple{a.key, a_index.key, std::int64_t{3}},
             std::tuple{b.key, b_index.key, std::int64_t{4}},
         }) {
        x::telem::Series data(value);
        data.clock = index;
        x::telem::Series time(stamp);
        time.clock = index;
        frame.emplace(key, std::move(data));
        frame.emplace(index, std::move(time));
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
/// @brief the index of every channel below.
constexpr ::arc::types::ChannelKey INDEX = 2;
/// @brief a calculated channel that reads BASE.
constexpr ::arc::types::ChannelKey CALC = 10;
/// @brief a calculated channel that reads CALC.
constexpr ::arc::types::ChannelKey OUTER = 20;
/// @brief a calculated timestamp channel that holds the time of BASE.
constexpr ::arc::types::ChannelKey STAMPS = 30;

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
    synnax::arc::Calculation c{.channel = out};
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
    synnax::arc::Calculation c{.channel = out};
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

/// @brief loads a calculator for calculations with no Core. BASE, CALC, and OUTER
/// share INDEX, and CALC and OUTER are virtual, as calculated channels are.
Calculator load_local(
    const std::vector<synnax::arc::Calculation> &calculations,
    ::arc::runtime::scheduler::ErrorHandler on_error =
        ::arc::runtime::scheduler::noop_handler
) {
    const ::arc::runtime::Config cfg{
        .retrieve_channels = [](const std::vector<::arc::types::ChannelKey> &keys)
            -> std::pair<
                std::vector<::arc::runtime::state::ChannelDigest>,
                x::errors::Error> {
            const std::unordered_map<
                ::arc::types::ChannelKey,
                ::arc::runtime::state::ChannelDigest>
                all{
                    {BASE,
                     {.key = BASE, .data_type = x::telem::FLOAT64_T, .index = INDEX}},
                    {INDEX,
                     {.key = INDEX,
                      .data_type = x::telem::TIMESTAMP_T,
                      .index = INDEX}},
                    {CALC,
                     {.key = CALC,
                      .data_type = x::telem::FLOAT64_T,
                      .index = INDEX,
                      .is_virtual = true}},
                    {OUTER,
                     {.key = OUTER,
                      .data_type = x::telem::FLOAT64_T,
                      .index = INDEX,
                      .is_virtual = true}},
                    {STAMPS,
                     {.key = STAMPS,
                      .data_type = x::telem::TIMESTAMP_T,
                      .index = INDEX,
                      .is_virtual = true}},
            };
            std::vector<::arc::runtime::state::ChannelDigest> found;
            found.reserve(keys.size());
            for (const auto key: keys)
                found.push_back(all.at(key));
            return {found, x::errors::NIL};
        },
        .report = [](const std::string &, const std::string &) {},
    };
    return ASSERT_NIL_P(
        Calculator::load(calculations, cfg, {.on_error = std::move(on_error)})
    );
}

/// @brief returns a frame of BASE values and their INDEX times, both at alignment 0 of
/// stretch 1 and on the clock of INDEX, as the Core streams them.
x::telem::Frame base_frame() {
    x::telem::Series data(std::vector{1.0, 2.0, 3.0});
    data.alignment = x::telem::Alignment(1, 0);
    data.clock = INDEX;
    x::telem::Series time(std::vector<std::int64_t>{100, 200, 300});
    time.alignment = x::telem::Alignment(1, 0);
    time.clock = INDEX;
    x::telem::Frame frame(2);
    frame.emplace(BASE, std::move(data));
    frame.emplace(INDEX, std::move(time));
    return frame;
}

/// @brief returns the times that frame holds for key at the alignment of its last
/// series, from the last INDEX series with the same bounds.
std::vector<std::int64_t>
times_of(const x::telem::Frame &frame, const ::arc::types::ChannelKey key) {
    const x::telem::Series *data = nullptr;
    for (size_t i = 0; i < frame.size(); i++)
        if (frame.channels->at(i) == key) data = &frame.series->at(i);
    if (data == nullptr) return {};
    std::vector<std::int64_t> times;
    for (size_t i = 0; i < frame.size(); i++) {
        const auto &s = frame.series->at(i);
        if (frame.channels->at(i) != INDEX || s.alignment != data->alignment ||
            s.size() != data->size())
            continue;
        times = s.values<std::int64_t>();
    }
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

/// @brief it should give a calculated result and its time the clock of the index, so
/// that an on of the result reads the time of the inputs.
TEST(CalculatorClockTest, GivesAPlainResultTheClockOfItsIndex) {
    auto calculator = load_local({calculation(BASE, CALC, "neg")});
    auto frame = base_frame();
    calculator.compute(frame);
    ASSERT_EQ(frame.at<double>(CALC, 2), -3.0);
    EXPECT_EQ(clocks_of(frame, CALC), std::vector<std::uint32_t>{INDEX});
    EXPECT_EQ(clocks_of(frame, INDEX), std::vector<std::uint32_t>({INDEX, INDEX}));
    EXPECT_EQ(times_of(frame, CALC), std::vector<std::int64_t>({100, 200, 300}));
}

/// @brief it should give an averaged result the clock of its index and the time of the
/// last input it averaged.
TEST(CalculatorClockTest, GivesAnAveragedResultTheClockOfItsIndex) {
    auto calculator = load_local({calculation(BASE, CALC, "avg")});
    auto frame = base_frame();
    calculator.compute(frame);
    ASSERT_EQ(frame.at<double>(CALC, 0), 2.0);
    EXPECT_EQ(clocks_of(frame, CALC), std::vector<std::uint32_t>{INDEX});
    EXPECT_EQ(clocks_of(frame, INDEX), std::vector<std::uint32_t>({INDEX, INDEX}));
    EXPECT_EQ(times_of(frame, CALC), std::vector<std::int64_t>{300});
}

/// @brief it should give the result of a calculation that reads another calculated
/// channel the clock of its index.
TEST(CalculatorClockTest, GivesANestedResultTheClockOfItsIndex) {
    auto calculator = load_local(
        {calculation(BASE, CALC, "neg"), calculation(CALC, OUTER, "neg")}
    );
    auto frame = base_frame();
    calculator.compute(frame);
    ASSERT_EQ(frame.at<double>(OUTER, 2), 3.0);
    EXPECT_EQ(clocks_of(frame, CALC), std::vector<std::uint32_t>{INDEX});
    EXPECT_EQ(clocks_of(frame, OUTER), std::vector<std::uint32_t>{INDEX});
    EXPECT_EQ(
        clocks_of(frame, INDEX),
        std::vector<std::uint32_t>({INDEX, INDEX, INDEX})
    );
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
    EXPECT_EQ(clocks_of(frame, STAMPS), std::vector<std::uint32_t>{INDEX});
    EXPECT_EQ(times_of(frame, STAMPS), std::vector<std::int64_t>({100, 200, 300}));
}

namespace {
/// @brief the channels of the join calculations below: A on index A_INDEX, B on index
/// B_INDEX, the virtual V, the stored N with no index, and the virtual JOINED and
/// JOINED_STAMPS on A_INDEX, which the join computes.
constexpr ::arc::types::ChannelKey A = 101;
constexpr ::arc::types::ChannelKey A_INDEX = 102;
constexpr ::arc::types::ChannelKey B = 103;
constexpr ::arc::types::ChannelKey B_INDEX = 104;
constexpr ::arc::types::ChannelKey V = 105;
constexpr ::arc::types::ChannelKey N = 106;
/// @brief the clock that storage picked for the samples of N.
constexpr ::arc::types::ChannelKey N_CLOCK = 107;
constexpr ::arc::types::ChannelKey JOINED = 110;
constexpr ::arc::types::ChannelKey JOINED_STAMPS = 111;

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
/// as the Core compiles a calculation over channels of two clocks. With times, it is
/// the compiled calculation of JOINED_STAMPS as the stamps of second.
synnax::arc::Calculation join_calculation(
    const ::arc::types::ChannelKey second,
    const bool arrival = false,
    const bool times = false
) {
    const auto out = times ? JOINED_STAMPS : JOINED;
    const auto second_param = times ? timestamp_param : f64_param;
    synnax::arc::Calculation c{.channel = out};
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
    join.inputs.push_back(valued_param("primary", ::arc::types::Kind::I64, 0));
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

/// @brief what the hooks of a join calculator heard, and the clock that it reads.
struct Heard {
    std::mutex mu;
    std::vector<::arc::runtime::state::ChannelDigest> reads;
    std::vector<common::Warning> warnings;
    std::vector<common::Warning> stale;
    std::int64_t now = 0;
};

/// @brief loads a calculator of calculations with no Core, with read as its read of
/// stored samples, and hooks that write to heard. extra are channels to retrieve
/// beside the ones above.
Calculator load_joined(
    const std::vector<synnax::arc::Calculation> &calculations,
    const std::shared_ptr<Heard> &heard,
    Calculator::ReadStored read,
    const std::vector<::arc::runtime::state::ChannelDigest> &extra = {}
) {
    const ::arc::runtime::Config cfg{
        .retrieve_channels = [extra](const std::vector<::arc::types::ChannelKey> &keys)
            -> std::pair<
                std::vector<::arc::runtime::state::ChannelDigest>,
                x::errors::Error> {
            std::unordered_map<
                ::arc::types::ChannelKey,
                ::arc::runtime::state::ChannelDigest>
                all{
                    {A,
                     {.key = A,
                      .data_type = x::telem::FLOAT64_T,
                      .index = A_INDEX,
                      .name = "a"}},
                    {A_INDEX,
                     {.key = A_INDEX,
                      .data_type = x::telem::TIMESTAMP_T,
                      .index = A_INDEX,
                      .name = "a_time"}},
                    {B,
                     {.key = B,
                      .data_type = x::telem::FLOAT64_T,
                      .index = B_INDEX,
                      .name = "b"}},
                    {B_INDEX,
                     {.key = B_INDEX,
                      .data_type = x::telem::TIMESTAMP_T,
                      .index = B_INDEX,
                      .name = "b_time"}},
                    {V,
                     {.key = V,
                      .data_type = x::telem::FLOAT64_T,
                      .is_virtual = true,
                      .name = "v"}},
                    {N, {.key = N, .data_type = x::telem::FLOAT64_T, .name = "n"}},
                    {JOINED,
                     {.key = JOINED,
                      .data_type = x::telem::FLOAT64_T,
                      .index = A_INDEX,
                      .is_virtual = true,
                      .name = "joined"}},
                    {JOINED_STAMPS,
                     {.key = JOINED_STAMPS,
                      .data_type = x::telem::TIMESTAMP_T,
                      .index = A_INDEX,
                      .is_virtual = true,
                      .name = "joined_stamps"}},
            };
            for (const auto &d: extra)
                all.emplace(d.key, d);
            std::vector<::arc::runtime::state::ChannelDigest> found;
            found.reserve(keys.size());
            for (const auto key: keys)
                found.push_back(all.at(key));
            return {found, x::errors::NIL};
        },
        .now = [heard] { return x::telem::Timestamp(heard->now); },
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
        .stale = [heard](const common::Warning &w) { heard->stale.push_back(w); },
    };
    if (read)
        hooks.read = [heard, read = std::move(read)](
                         const ::arc::runtime::state::ChannelDigest &ch
                     ) {
            {
                std::lock_guard lock(heard->mu);
                heard->reads.push_back(ch);
            }
            return read(ch);
        };
    return ASSERT_NIL_P(Calculator::load(calculations, cfg, std::move(hooks)));
}

/// @brief adds to frame the values of key stamped at seconds, with their stamps under
/// index, both at alignment of stretch 1 and on the clock of index.
void add(
    x::telem::Frame &frame,
    const ::arc::types::ChannelKey key,
    const ::arc::types::ChannelKey index,
    const std::vector<double> &values,
    const std::vector<double> &seconds,
    const std::uint64_t alignment
) {
    x::telem::Series data(values);
    data.alignment = x::telem::Alignment(1, alignment);
    data.clock = index;
    std::vector<x::telem::Timestamp> stamps;
    stamps.reserve(seconds.size());
    for (const auto s: seconds)
        stamps.emplace_back(secs(s));
    x::telem::Series time(stamps);
    time.alignment = x::telem::Alignment(1, alignment);
    time.clock = index;
    frame.emplace(key, std::move(data));
    frame.emplace(index, std::move(time));
}

/// @brief returns a frame of the samples of A stamped at seconds.
x::telem::Frame a_frame(
    const std::vector<double> &values,
    const std::vector<double> &seconds,
    const std::uint64_t alignment
) {
    x::telem::Frame frame(2);
    add(frame, A, A_INDEX, values, seconds, alignment);
    return frame;
}

/// @brief returns the frame that a read of stored samples of key gives: values, with
/// their stamps at seconds in the times of the frame under clock.
x::telem::Frame stored_frame(
    const ::arc::types::ChannelKey key,
    const ::arc::types::ChannelKey clock,
    const std::vector<double> &values,
    const std::vector<double> &seconds
) {
    x::telem::Series data(values);
    data.alignment = x::telem::Alignment(1, 0);
    data.clock = clock;
    std::vector<x::telem::Timestamp> stamps;
    stamps.reserve(seconds.size());
    for (const auto s: seconds)
        stamps.emplace_back(secs(s));
    x::telem::Series time(stamps);
    time.alignment = data.alignment;
    time.clock = clock;
    x::telem::Frame frame(1);
    frame.emplace(key, std::move(data));
    frame.times = std::make_unique<std::vector<x::telem::GroupTime>>();
    frame.times->push_back({.series = std::move(time)});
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
/// gives JOINED or 5 s pass, as a read of stored samples lands on its own thread.
std::vector<double>
compute_until_joined(Calculator &calculator, const double start, std::uint64_t &align) {
    for (int i = 0; i < 5000; i++) {
        const auto s = start + i * 0.001;
        auto frame = a_frame({s}, {s}, align++);
        calculator.compute(frame);
        if (const auto joined = joined_of(frame); !joined.empty()) return joined;
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    return {};
}

/// @brief returns the stored samples of key on clock at 2 to 18 s, valued as their
/// seconds.
x::telem::Frame
history(const ::arc::types::ChannelKey key, const ::arc::types::ChannelKey clock) {
    std::vector<double> values;
    for (int s = 2; s <= 18; s++)
        values.push_back(s);
    return stored_frame(key, clock, values, values);
}

/// @brief returns the stored samples of B at 2 to 18 s, valued as their seconds.
x::telem::Frame b_history() {
    return history(B, B_INDEX);
}

/// @brief computes frames of A, one sample a millisecond from 18 s, until one gives
/// JOINED_STAMPS or 5 s pass, and returns its samples.
std::vector<std::int64_t> compute_until_stamped(Calculator &calculator) {
    for (int i = 0; i < 5000; i++) {
        const auto s = 18 + i * 0.001;
        auto frame = a_frame({s}, {s}, i);
        calculator.compute(frame);
        for (const auto &[key, series]: frame)
            if (key == JOINED_STAMPS) {
                EXPECT_EQ(series.data_type(), x::telem::TIMESTAMP_T);
                return series.values<std::int64_t>();
            }
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    return {};
}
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
            const ::arc::runtime::state::ChannelDigest &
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
    heard->now = secs(18);
    auto frame = a_frame({1}, {18}, 0);
    calculator.compute(frame);
    ASSERT_EQ(
        asked_future.wait_for(std::chrono::seconds(5)),
        std::future_status::ready
    );
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->reads.size(), 1U);
    EXPECT_EQ(heard->reads[0].key, B);
    EXPECT_EQ(heard->reads[0].index, B_INDEX);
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
            const ::arc::runtime::state::ChannelDigest &
        ) {
            gate.wait();
            return std::pair{b_history(), x::errors::NIL};
        }
    );
    heard->now = secs(18);
    std::uint64_t align = 0;
    auto first = a_frame({18}, {18}, align++);
    calculator.compute(first);
    EXPECT_TRUE(joined_of(first).empty());
    release.set_value();
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{18});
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
        [](const ::arc::runtime::state::ChannelDigest &) {
            return std::pair{
                x::telem::Frame(),
                x::errors::Error(x::errors::UNEXPECTED, "the Core is away.")
            };
        }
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
    add(frame, B, B_INDEX, {7}, {10}, 0);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>{7});
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->warnings.size(), 1U);
    EXPECT_EQ(heard->warnings[0].message, "Failed to load calculation inputs");
    EXPECT_EQ(
        heard->warnings[0].description,
        "joined holds no stored sample of b until its first live sample. the Core is "
        "away."
    );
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
                const ::arc::runtime::state::ChannelDigest &
            ) {
                gate.wait();
                return std::pair{x::telem::Frame(), x::errors::NIL};
            }
        );
        auto frame = a_frame({1}, {10}, 0);
        add(frame, B, B_INDEX, {7}, {10}, 0);
        calculator.compute(frame);
        EXPECT_EQ(joined_of(frame), std::vector<double>{7});
    }
    release.set_value();
}

/// @brief it should set the stale warning when an input goes stale once the join
/// settles, and clear it after a compute with output and no stale input.
TEST(CalculatorJoinTest, SetsAndClearsTheStaleWarning) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
    std::uint64_t align = 0;
    const auto step = [&](const int s, const bool with_b) {
        heard->now = secs(s);
        auto frame = a_frame({static_cast<double>(s)}, {static_cast<double>(s)}, align);
        if (with_b)
            add(frame,
                B,
                B_INDEX,
                {static_cast<double>(s)},
                {static_cast<double>(s)},
                align);
        align++;
        calculator.compute(frame);
        return joined_of(frame);
    };
    for (int s = 0; s < 6; s++)
        EXPECT_EQ(step(s, true), std::vector<double>{static_cast<double>(s)});
    ASSERT_EQ(heard->stale.size(), 1U);
    EXPECT_TRUE(heard->stale[0].empty());
    for (int s = 6; s < 9; s++)
        EXPECT_EQ(step(s, false), std::vector<double>{5});
    EXPECT_EQ(heard->stale.size(), 1U);
    for (int s = 9; s < 12; s++)
        EXPECT_TRUE(step(s, false).empty());
    ASSERT_EQ(heard->stale.size(), 2U);
    EXPECT_EQ(heard->stale[1].message, "Input stale");
    EXPECT_EQ(
        heard->stale[1].description,
        "b has no sample within its hold limit of 3s, so joined has no output."
    );
    EXPECT_EQ(step(12, true), std::vector<double>{12});
    ASSERT_EQ(heard->stale.size(), 3U);
    EXPECT_TRUE(heard->stale[2].empty());
}

/// @brief it should clear the stale warning at the first compute of a reloaded
/// calculator that has no join.
TEST(CalculatorJoinTest, ClearsTheStaleWarningWhenAReloadDropsTheJoin) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined({join_calculation(B)}, heard, nullptr);
    std::uint64_t align = 0;
    for (int s = 0; s < 12; s++) {
        const auto sec = static_cast<double>(s);
        heard->now = secs(sec);
        auto frame = a_frame({sec}, {sec}, align);
        if (s < 6) add(frame, B, B_INDEX, {sec}, {sec}, align);
        align++;
        calculator.compute(frame);
    }
    ASSERT_EQ(heard->stale.size(), 2U);
    EXPECT_EQ(heard->stale[1].message, "Input stale");
    auto reloaded = load_joined({calculation(A, JOINED, "neg")}, heard, nullptr);
    auto frame = a_frame({12}, {12}, align);
    reloaded.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>{-12});
    ASSERT_EQ(heard->stale.size(), 3U);
    EXPECT_TRUE(heard->stale[2].empty());
}

/// @brief it should join an arrival-timed input by its newest sample, and read no
/// stored sample of it.
TEST(CalculatorJoinTest, JoinsAnArrivalTimedInputWithNoRead) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(V, true)},
        heard,
        [](const ::arc::runtime::state::ChannelDigest &) {
            return std::pair{x::telem::Frame(), x::errors::NIL};
        }
    );
    heard->now = secs(10);
    auto frame = a_frame({1, 2}, {9, 10}, 0);
    x::telem::Series v(std::vector{4.0});
    frame.emplace(V, std::move(v));
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>({4, 4}));
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->reads.empty());
}

/// @brief it should load the stored stamps of an input that time.of feeds as its
/// samples, and name the input by its channel.
TEST(CalculatorJoinTest, LoadsTheStoredStampsOfATimeOfInput) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(B, false, true)},
        heard,
        [](const ::arc::runtime::state::ChannelDigest &) {
            return std::pair{b_history(), x::errors::NIL};
        }
    );
    heard->now = secs(18);
    EXPECT_EQ(compute_until_stamped(calculator), std::vector<std::int64_t>{secs(18)});
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->reads.size(), 1U);
    EXPECT_EQ(heard->reads[0].key, B);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should load the stored samples of an input on a stored channel with no
/// index, with the stamps of the clock that storage picked.
TEST(CalculatorJoinTest, LoadsTheStoredSamplesOfAnInputWithNoIndex) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(N)},
        heard,
        [](const ::arc::runtime::state::ChannelDigest &) {
            return std::pair{history(N, N_CLOCK), x::errors::NIL};
        }
    );
    heard->now = secs(18);
    std::uint64_t align = 0;
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{18});
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->reads.size(), 1U);
    EXPECT_EQ(heard->reads[0].key, N);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should load the stored stamps of a time.of input on a stored channel with
/// no index.
TEST(CalculatorJoinTest, LoadsTheStoredStampsOfATimeOfInputWithNoIndex) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(N, false, true)},
        heard,
        [](const ::arc::runtime::state::ChannelDigest &) {
            return std::pair{history(N, N_CLOCK), x::errors::NIL};
        }
    );
    heard->now = secs(18);
    EXPECT_EQ(compute_until_stamped(calculator), std::vector<std::int64_t>{secs(18)});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should warn, and not join, when a read gives stored samples without the
/// time of their clock.
TEST(CalculatorJoinTest, WarnsWhenStoredSamplesHaveNoTime) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(N)},
        heard,
        [](const ::arc::runtime::state::ChannelDigest &) {
            auto frame = history(N, N_CLOCK);
            frame.times->at(0).series.clock = B_INDEX;
            return std::pair{std::move(frame), x::errors::NIL};
        }
    );
    heard->now = secs(18);
    std::uint64_t align = 0;
    const auto warned = [&heard] {
        std::lock_guard lock(heard->mu);
        return !heard->warnings.empty();
    };
    for (int i = 0; i < 5000 && !warned(); i++) {
        const auto s = 18.5 + i * 0.001;
        auto frame = a_frame({s}, {s}, align++);
        calculator.compute(frame);
        EXPECT_TRUE(joined_of(frame).empty());
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    std::lock_guard lock(heard->mu);
    ASSERT_EQ(heard->warnings.size(), 1U);
    EXPECT_EQ(
        heard->warnings[0].description,
        "joined holds no stored sample of n until its first live sample. The Core sent "
        "stored samples of n without their time."
    );
}

/// @brief it should load from a Core the stored samples of an input with no index.
TEST(CalculatorJoinTest, LoadsAnInputWithNoIndexFromTheCore) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::channel::Channel stored{
        .name = make_unique_channel_name("join_no_index"),
        .data_type = x::telem::FLOAT64_T,
    };
    ASSERT_NIL(client->channels.create(stored));
    auto cfg = absolute_writer_config({stored.key}, x::telem::Timestamp(secs(2)));
    cfg.time_groups = {{stored.key}};
    auto writer = ASSERT_NIL_P(client->telem.open_writer(cfg));
    std::vector<double> values;
    std::vector<x::telem::Timestamp> stamps;
    for (int s = 2; s <= 18; s++) {
        values.push_back(s);
        stamps.emplace_back(secs(s));
    }
    x::telem::Frame written(1);
    written.emplace(stored.key, x::telem::Series(values));
    written.emplace_time(0, x::telem::Series(stamps));
    ASSERT_NIL(writer.write(written));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());

    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {join_calculation(stored.key)},
        heard,
        [client](const ::arc::runtime::state::ChannelDigest &ch) {
            return common::last_samples(
                client->telem,
                ch.key,
                x::telem::Timestamp::now()
            );
        },
        {{.key = stored.key, .data_type = x::telem::FLOAT64_T, .name = stored.name}}
    );
    heard->now = secs(18);
    std::uint64_t align = 0;
    EXPECT_EQ(compute_until_joined(calculator, 18.5, align), std::vector<double>{18});
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->warnings.empty());
}

/// @brief it should load from a Core the stored stamps of an input that is an index
/// channel, as its samples and as its time.
TEST(CalculatorJoinTest, LoadsAnIndexChannelInputFromTheCore) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::channel::Channel index{
        .name = make_unique_channel_name("join_index"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client->channels.create(index));
    auto writer = ASSERT_NIL_P(client->telem.open_writer(
        absolute_writer_config({index.key}, x::telem::Timestamp(secs(2)))
    ));
    std::vector<x::telem::Timestamp> stamps;
    for (int s = 2; s <= 18; s++)
        stamps.emplace_back(secs(s));
    x::telem::Frame written(1);
    written.emplace(index.key, x::telem::Series(stamps));
    ASSERT_NIL(writer.write(written));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());

    for (const std::string type: {"on", "time.of"}) {
        SCOPED_TRACE(type);
        auto calculation = join_calculation(index.key, false, true);
        for (auto &node: calculation.program.nodes)
            if (node.key == "read_b") node.type = type;
        auto heard = std::make_shared<Heard>();
        auto calculator = load_joined(
            {calculation},
            heard,
            [client](const ::arc::runtime::state::ChannelDigest &ch) {
                return common::last_samples(
                    client->telem,
                    ch.key,
                    x::telem::Timestamp::now()
                );
            },
            {{.key = index.key,
              .data_type = x::telem::TIMESTAMP_T,
              .index = index.key,
              .name = index.name}}
        );
        heard->now = secs(18);
        EXPECT_EQ(
            compute_until_stamped(calculator),
            std::vector<std::int64_t>{secs(18)}
        );
        std::lock_guard lock(heard->mu);
        EXPECT_EQ(heard->reads.size(), 1U);
        EXPECT_TRUE(heard->warnings.empty());
    }
}

/// @brief it should read no stored sample for a calculation with no join.
TEST(CalculatorJoinTest, ReadsNothingWithoutAJoin) {
    auto heard = std::make_shared<Heard>();
    auto calculator = load_joined(
        {calculation(A, JOINED, "neg")},
        heard,
        [](const ::arc::runtime::state::ChannelDigest &) {
            return std::pair{x::telem::Frame(), x::errors::NIL};
        }
    );
    auto frame = a_frame({1, 2}, {9, 10}, 0);
    calculator.compute(frame);
    EXPECT_EQ(joined_of(frame), std::vector<double>({-1, -2}));
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
    std::lock_guard lock(heard->mu);
    EXPECT_TRUE(heard->reads.empty());
    ASSERT_EQ(heard->stale.size(), 1U);
    EXPECT_TRUE(heard->stale[0].empty());
}
}
