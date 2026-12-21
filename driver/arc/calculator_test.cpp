// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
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
            Calculator::load(calculations.calculations, cfg, std::move(on_error))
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
    x::telem::Frame frame(a.key, x::telem::Series(static_cast<int64_t>(3)));
    frame.emplace(a_index.key, x::telem::Series(stamp));
    frame.emplace(b.key, x::telem::Series(static_cast<int64_t>(4)));
    frame.emplace(b_index.key, x::telem::Series(stamp));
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

/// @brief loads a calculator for calculations with no Core. BASE, CALC, and OUTER
/// share INDEX, and CALC and OUTER are virtual, as calculated channels are.
Calculator load_local(const std::vector<synnax::arc::Calculation> &calculations) {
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
        Calculator::load(calculations, cfg, ::arc::runtime::scheduler::noop_handler)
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
}
