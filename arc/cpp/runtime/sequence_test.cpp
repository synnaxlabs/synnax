// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <iterator>
#include <limits>
#include <optional>
#include <ostream>
#include <string>
#include <string_view>
#include <type_traits>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/runtime/testutil/compile.h"
#include "arc/cpp/runtime/testutil/harness.h"
#include "arc/cpp/types/types.h"

/// Behavioral coverage for sequence/stage execution. Each test compiles a minimal Arc
/// program through the full text -> IR -> runtime pipeline and asserts observable
/// behavior via channel writes.
namespace arc::runtime {
/// @brief returns the final value written to a channel in a flushed frame. Fails if the
/// channel was not written.
template<typename T>
T last(const x::telem::Frame &fr, const types::ChannelKey key) {
    const x::telem::Series *found = nullptr;
    for (const auto &[ch, series]: fr)
        if (ch == key && !series.empty()) found = &series;
    if (found == nullptr) {
        ADD_FAILURE() << "channel " << key << " not written";
        return T{};
    }
    return found->at<T>(static_cast<int>(found->size()) - 1);
}

/// @brief compiles a sequence spec and runs it through the scheduler. Every declared
/// channel is created under a generated name and substituted into the source, so
/// repeated runs against one cluster never collide.
class Sequence {
    synnax::Synnax client = new_test_client();
    testutil::Channels channels;
    testutil::Harness harness;

public:
    Sequence(
        const std::string &source,
        const std::vector<testutil::ChannelSpec> &specs
    ):
        channels(this->client, specs),
        harness(this->client, this->channels.substitute(source)) {}

    [[nodiscard]] types::ChannelKey key(const std::string &name) const {
        return this->channels.key(name);
    }

    /// @brief ticks the scheduler with the given elapsed time.
    void advance(const x::telem::TimeSpan elapsed) {
        this->harness.tick(elapsed);
        this->harness.drain();
    }

    /// @brief ticks the scheduler long enough for the on-channel-read -> entry -> step
    /// cascade to settle.
    void settle() {
        for (int i = 0; i < 5; i++)
            this->advance(x::telem::MILLISECOND);
    }

    /// @brief the stamp the last tick ran with.
    [[nodiscard]] x::telem::TimeStamp now() const { return this->harness.now(); }

    /// @brief ingests a sample onto the given channel.
    void ingest(const std::string &name, x::telem::Series &&data) {
        this->harness.ingest(this->key(name), std::move(data));
    }

    /// @brief ingests a stamped batch onto the given indexed channel.
    void ingest_indexed(
        const std::string &index_name,
        x::telem::Series &&stamps,
        const std::string &name,
        x::telem::Series &&data
    ) {
        this->harness.ingest_indexed(
            this->key(index_name),
            std::move(stamps),
            this->key(name),
            std::move(data)
        );
    }

    /// @brief ingests a u8=1 onto the given channel and ticks the scheduler long enough
    /// for the on-channel-read -> entry -> step cascade to settle.
    void trigger(const std::string &name) {
        this->ingest(name, x::telem::Series(std::uint8_t(1)));
        this->settle();
    }

    /// @brief ingests a sample onto the given channel and settles the scheduler.
    void push(const std::string &name, x::telem::Series &&data) {
        this->ingest(name, std::move(data));
        this->settle();
    }

    [[nodiscard]] x::telem::Frame flush() { return this->harness.flush(); }

    /// @brief drains the authority changes that set_authority nodes buffered.
    [[nodiscard]] std::vector<state::AuthorityChange> flush_authority() const {
        return this->harness.flush_authority();
    }
};

/// @brief returns every sample in a series as T.
template<typename T>
std::vector<T> samples(const x::telem::Series &s) {
    if constexpr (std::is_same_v<T, std::string>)
        return s.strings();
    else
        return s.values<T>();
}

/// @brief collects every value a flushed frame wrote to a channel, in order.
template<typename T>
std::vector<T> collect(const x::telem::Frame &fr, const types::ChannelKey key) {
    std::vector<T> out;
    for (const auto &[ch, series]: fr) {
        if (ch != key) continue;
        for (auto &v: samples<T>(series))
            out.push_back(std::move(v));
    }
    return out;
}

/// @brief returns how many samples on a channel equal want.
int count_of(
    const x::telem::Frame &fr,
    const types::ChannelKey key,
    const std::string &want
) {
    int n = 0;
    for (const auto &v: collect<std::string>(fr, key))
        if (v == want) n++;
    return n;
}

/// @brief appends every sample a flushed frame wrote to the given channel.
template<typename T>
void drain(Sequence &h, const std::string &name, std::vector<T> &got) {
    auto vals = collect<T>(h.flush(), h.key(name));
    got.insert(
        got.end(),
        std::make_move_iterator(vals.begin()),
        std::make_move_iterator(vals.end())
    );
}

// A reassignment takes effect when its stage runs, even reached out of source order or
// after a skipped stage; guards against the old source-order chain.
namespace reactive_re_expression {
const std::string SRC = R"(
    sequence main {
        rx f32 := %rx_src% + 1
        stage rx_entry {
            rx -> %rx_out%
            %e_to_b% >= 1 => rx_b
            %e_to_c% >= 1 => rx_c
        }
        stage rx_a {
            rx = %rx_src% + 10
            rx -> %rx_out%
            %a_to_d% >= 1 => rx_d
        }
        stage rx_b {
            rx = %rx_src% + 20
            rx -> %rx_out%
        }
        stage rx_c {
            rx = %rx_src% + 30
            rx -> %rx_out%
            %c_to_a% >= 1 => rx_a
        }
        stage rx_d {
            rx = %rx_src% + 40
            rx -> %rx_out%
        }
    }
    %start_cmd% => main)";

Sequence new_h() {
    return Sequence(
        SRC,
        {{"start_cmd", x::telem::UINT8_T},
         {"rx_src", x::telem::FLOAT32_T},
         {"rx_out", x::telem::FLOAT32_T},
         {"e_to_c", x::telem::UINT8_T},
         {"e_to_b", x::telem::UINT8_T},
         {"c_to_a", x::telem::UINT8_T},
         {"a_to_d", x::telem::UINT8_T}}
    );
}

void push_src(Sequence &h, const float v) {
    h.push("rx_src", x::telem::Series(v));
}
}

namespace float_guard {
const std::string SRC = R"(
import math

sequence main {
    stage wait {
        not math.is_finite(%speed%) or %speed% < 15 => done
    }
    stage done {
        1 -> %passed%
    }
}
%start_cmd% => main
)";

Sequence new_h() {
    return Sequence(
        SRC,
        {{"start_cmd", x::telem::UINT8_T},
         {"speed", x::telem::FLOAT64_T},
         {"passed", x::telem::UINT8_T}}
    );
}

std::vector<std::uint8_t> run(const double speed) {
    auto h = new_h();
    h.trigger("start_cmd");
    h.push("speed", x::telem::Series(speed));
    return collect<std::uint8_t>(h.flush(), h.key("passed"));
}
}

namespace float_constant {
/// @brief compiles one program that writes math.nan and -math.inf as T, and returns
/// the two values written.
template<typename T>
std::pair<T, T> run(const x::telem::DataType &dt) {
    const std::string type = dt == x::telem::FLOAT32_T ? "f32" : "f64";
    Sequence h(
        "import math\nfunc nan_of() {v " + type + "} " + type +
            " {\n    return math.nan\n}\nfunc low() {v " + type + "} " + type +
            " {\n    return -math.inf\n}\n%x% -> nan_of() -> %a%\n"
            "%x% -> low() -> %b%\n",
        {{"x", dt}, {"a", dt}, {"b", dt}}
    );
    h.push("x", x::telem::Series(T(1.5)));
    const auto out = h.flush();
    return {last<T>(out, h.key("a")), last<T>(out, h.key("b"))};
}

template<typename T>
void expect_values(const x::telem::DataType &dt) {
    const auto [nan, low] = run<T>(dt);
    EXPECT_TRUE(std::isnan(nan));
    EXPECT_EQ(low, -std::numeric_limits<T>::infinity());
}
}

/// @brief it should write NaN and negative infinity at f32 width.
TEST(FloatConstantTest, WritesF32Values) {
    float_constant::expect_values<float>(x::telem::FLOAT32_T);
}

/// @brief it should write NaN and negative infinity at f64 width.
TEST(FloatConstantTest, WritesF64Values) {
    float_constant::expect_values<double>(x::telem::FLOAT64_T);
}

namespace float_flow {
/// @brief sends math.nan and math.inf through flows as T and returns the values
/// written.
template<typename T>
std::pair<T, T> run(const x::telem::DataType &dt) {
    Sequence h(
        "import math\n%x% -> math.nan -> %a%\n%x% -> math.inf -> %b%\n",
        {{"x", dt}, {"a", dt}, {"b", dt}}
    );
    h.push("x", x::telem::Series(T(1.5)));
    const auto out = h.flush();
    return {last<T>(out, h.key("a")), last<T>(out, h.key("b"))};
}

template<typename T>
void expect_values(const x::telem::DataType &dt) {
    const auto [nan, inf] = run<T>(dt);
    EXPECT_TRUE(std::isnan(nan));
    EXPECT_EQ(inf, std::numeric_limits<T>::infinity());
}
}

/// @brief it should send bare f32 constants through flows.
TEST(FloatFlowTest, SendsF32Constants) {
    float_flow::expect_values<float>(x::telem::FLOAT32_T);
}

/// @brief it should send bare f64 constants through flows.
TEST(FloatFlowTest, SendsF64Constants) {
    float_flow::expect_values<double>(x::telem::FLOAT64_T);
}

/// @brief it should run a stage transition fed by a constant alone.
TEST(FloatFlowTest, TransitionsOnAConstant) {
    Sequence h(
        "import math\nsequence main {\n    stage a {\n        %x% -> math.inf => b\n    }\n"
        "    stage b {\n        1 -> %out%\n    }\n}\ntrue => main\n",
        {{"x", x::telem::FLOAT64_T}, {"out", x::telem::UINT8_T}}
    );
    for (int i = 0; i < 5; i++)
        h.push("x", x::telem::Series(1.5));
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("out")), 1);
}

namespace float_check {
/// @brief compiles one program that writes is_nan + 2 * is_infinite + 4 * is_finite
/// for each value on x, and returns the codes in order.
template<typename T>
std::vector<std::uint8_t>
run(const x::telem::DataType &dt, const std::vector<T> &values) {
    const std::string type = dt == x::telem::FLOAT32_T ? "f32" : "f64";
    Sequence h(
        "import math\nfunc check() {v " + type +
            "} u8 {\n    return u8(math.is_nan(v)) + 2 * u8(math.is_infinite(v)) + "
            "4 * u8(math.is_finite(v))\n}\n%x% -> check() -> %out%\n",
        {{"x", dt}, {"out", x::telem::UINT8_T}}
    );
    std::vector<std::uint8_t> out;
    for (const auto v: values) {
        h.push("x", x::telem::Series(v));
        const auto written = collect<std::uint8_t>(h.flush(), h.key("out"));
        out.insert(out.end(), written.begin(), written.end());
    }
    return out;
}

template<typename T>
void expect_codes(const x::telem::DataType &dt) {
    const auto nan = std::numeric_limits<T>::quiet_NaN();
    const auto inf = std::numeric_limits<T>::infinity();
    EXPECT_EQ(
        run<T>(dt, {nan, inf, -inf, T(1.5)}),
        (std::vector<std::uint8_t>{1, 2, 2, 4})
    );
}
}

/// @brief it should classify NaN, infinity, and numbers in compiled f32 checks.
TEST(FloatCheckTest, ClassifiesF32Values) {
    float_check::expect_codes<float>(x::telem::FLOAT32_T);
}

/// @brief it should classify NaN, infinity, and numbers in compiled f64 checks.
TEST(FloatCheckTest, ClassifiesF64Values) {
    float_check::expect_codes<double>(x::telem::FLOAT64_T);
}

namespace abs_call {
/// @brief runs math.abs on each value in a function with a channel input.
template<typename T>
std::vector<T>
run(const std::string &type,
    const x::telem::DataType &dt,
    const std::vector<T> &values) {
    Sequence h(
        "import math\nfunc magnitude(x chan " + type + ") " + type +
            " {\n    return math.abs(x)\n}\nmagnitude(%sensor%) -> %out%\n",
        {{"sensor", dt}, {"out", dt}}
    );
    std::vector<T> out;
    for (const auto v: values) {
        h.push("sensor", x::telem::Series(v));
        drain(h, "out", out);
    }
    return out;
}
}

/// @brief it should give the absolute value of a float in a compiled call.
TEST(AbsCallTest, GivesTheAbsoluteValueOfAFloat) {
    EXPECT_EQ(
        abs_call::run<double>("f64", x::telem::FLOAT64_T, {-1.5, 1.5}),
        (std::vector<double>{1.5, 1.5})
    );
}

/// @brief it should wrap the minimum of a signed integer in a compiled call.
TEST(AbsCallTest, WrapsTheMinimumOfASignedInteger) {
    constexpr auto min = std::numeric_limits<std::int8_t>::min();
    EXPECT_EQ(
        abs_call::run<std::int8_t>("i8", x::telem::INT8_T, {-5, 5, min}),
        (std::vector<std::int8_t>{5, 5, min})
    );
}

/// @brief it should return an unsigned integer with no change in a compiled call.
TEST(AbsCallTest, ReturnsAnUnsignedInteger) {
    EXPECT_EQ(
        abs_call::run<std::uint8_t>("u8", x::telem::UINT8_T, {5, 255}),
        (std::vector<std::uint8_t>{5, 255})
    );
}

/// @brief it should pass the guarded transition when the value is NaN.
TEST(FloatGuardTest, PassesATransitionOnNaN) {
    EXPECT_EQ(
        float_guard::run(std::numeric_limits<double>::quiet_NaN()),
        std::vector<std::uint8_t>{1}
    );
}

/// @brief it should pass the guarded transition when the value is infinite.
TEST(FloatGuardTest, PassesATransitionOnInfinity) {
    EXPECT_EQ(
        float_guard::run(std::numeric_limits<double>::infinity()),
        std::vector<std::uint8_t>{1}
    );
}

/// @brief it should hold the guarded transition for a finite value over the limit.
TEST(FloatGuardTest, HoldsATransitionOverTheLimit) {
    EXPECT_TRUE(float_guard::run(20).empty());
}

namespace nan_equality {
/// @brief runs expr on two channels that both carry NaN and returns the result.
template<typename T>
bool run(const std::string &expr, const x::telem::DataType &dt) {
    const std::string type = dt == x::telem::FLOAT32_T ? "f32" : "f64";
    Sequence h(
        "func check() {v " + type + "} u8 {\n    y := %right%\n    return u8(" + expr +
            ")\n}\n%left% -> check() -> %out%\n",
        {{"left", dt}, {"right", dt}, {"out", x::telem::UINT8_T}}
    );
    const auto nan = std::numeric_limits<T>::quiet_NaN();
    h.ingest("right", x::telem::Series(nan));
    h.push("left", x::telem::Series(nan));
    return collect<std::uint8_t>(h.flush(), h.key("out")).at(0) != 0;
}
}

/// @brief it should compare two f32 NaN channel values as IEEE 754 requires.
TEST(NaNEqualityTest, FollowsIEEE754ForF32) {
    using namespace nan_equality;
    EXPECT_FALSE(run<float>("v == y", x::telem::FLOAT32_T));
    EXPECT_TRUE(run<float>("v != y", x::telem::FLOAT32_T));
    EXPECT_TRUE(run<float>("v != v", x::telem::FLOAT32_T));
}

/// @brief it should compare two f64 NaN channel values as IEEE 754 requires.
TEST(NaNEqualityTest, FollowsIEEE754ForF64) {
    using namespace nan_equality;
    EXPECT_FALSE(run<double>("v == y", x::telem::FLOAT64_T));
    EXPECT_TRUE(run<double>("v != y", x::telem::FLOAT64_T));
    EXPECT_TRUE(run<double>("v != v", x::telem::FLOAT64_T));
}

namespace stored_float {
/// @brief wraps decl in a sequence whose first stage writes limit to out. A stage b
/// that writes limit makes it a reassigned variable.
std::string sequence(const std::string &decl, const bool reassigned) {
    const std::string b = reassigned ? "    stage b {\n        %x% -> limit\n    }\n"
                                     : "";
    return "sequence main {\n    " + decl +
           "\n    stage a {\n        limit -> %out%\n    }\n" + b + "}\n%x% => main\n";
}

/// @brief a sequence whose stage sets limit, declared with op, to V and writes it to
/// out.
std::string reassigned_in_stage(const std::string &op) {
    return "sequence main {\n    limit T " + op + " 0.0\n    stage a {\n" +
           "        limit = V\n        limit -> %out%\n    }\n}\n%x% => main\n";
}

const std::string REASSIGNED_IN_FUNCTION = "func f() {v T} T {\n    limit T := 0.0\n"
                                           "    limit = V\n    return limit\n}\n"
                                           "%x% -> f() -> %out%\n";

const std::vector<std::string> SOURCES = {
    "limit T := V\nfunc f() {v T} T { return limit }\n%x% -> f() -> %out%\n",
    sequence("limit T := V", false),
    sequence("limit T $= V", false),
    "func f(a T) {v T} T { return a }\n%x% -> f(a=V) -> %out%\n",
    sequence("limit T := V", true),
    sequence("limit T $= V", true),
    "limit T := V\nlimit -> %out%\n",
    reassigned_in_stage(":="),
    reassigned_in_stage("$="),
    REASSIGNED_IN_FUNCTION,
};

std::string replace(std::string s, const std::string &from, const std::string &to) {
    for (auto i = s.find(from); i != std::string::npos; i = s.find(from, i + to.size()))
        s.replace(i, from.size(), to);
    return s;
}

/// @brief the sources that run a computed value: a function cannot read a top-level
/// variable that holds one.
const std::vector<std::string> COMPUTED_SOURCES(SOURCES.begin() + 1, SOURCES.end());

/// @brief runs every source with the constant and returns each value written.
template<typename T>
std::vector<T>
run(const std::string &constant,
    const x::telem::DataType &dt,
    const std::vector<std::string> &sources = SOURCES) {
    const std::string type = dt == x::telem::FLOAT32_T ? "f32" : "f64";
    std::vector<T> out;
    for (const auto &source: sources) {
        Sequence h(
            "import math\n" + replace(replace(source, "T", type), "V", constant),
            {{"x", dt}, {"out", dt}}
        );
        for (int i = 0; i < 5; i++)
            h.push("x", x::telem::Series(T(1.5)));
        out.push_back(last<T>(h.flush(), h.key("out")));
    }
    return out;
}

template<typename T>
void expect_all(const x::telem::DataType &dt) {
    for (const auto v: run<T>("math.nan", dt))
        EXPECT_TRUE(std::isnan(v));
    for (const auto v: run<T>("math.inf", dt))
        EXPECT_EQ(v, std::numeric_limits<T>::infinity());
    for (const auto v: run<T>("-math.inf", dt))
        EXPECT_EQ(v, -std::numeric_limits<T>::infinity());
}
}

/// @brief it should keep NaN and infinity in stored f32 values.
TEST(StoredFloatTest, KeepsNonFiniteF32Values) {
    stored_float::expect_all<float>(x::telem::FLOAT32_T);
}

/// @brief it should keep NaN and infinity in stored f64 values.
TEST(StoredFloatTest, KeepsNonFiniteF64Values) {
    stored_float::expect_all<double>(x::telem::FLOAT64_T);
}

/// @brief it should run an expression on a constant wherever a value is computed.
TEST(StoredFloatTest, RunsComputedNonFiniteValues) {
    using namespace stored_float;
    const auto inf = std::numeric_limits<double>::infinity();
    for (const auto v:
         run<double>("math.inf * 2.0", x::telem::FLOAT64_T, COMPUTED_SOURCES))
        EXPECT_EQ(v, inf);
    for (const auto v:
         run<double>("-math.inf * 2.0", x::telem::FLOAT64_T, COMPUTED_SOURCES))
        EXPECT_EQ(v, -inf);
    for (const auto v:
         run<double>("math.nan + 1.0", x::telem::FLOAT64_T, COMPUTED_SOURCES))
        EXPECT_TRUE(std::isnan(v));
}

namespace empty_series {
/// @brief runs a program that declares, measures, and reassigns an empty series of
/// element, and returns the length it wrote.
std::int64_t run(const std::string &element) {
    Sequence h(
        "func check() {v i64} i64 {\n    y series " + element +
            " := []\n    n := len(y)\n    y = []\n    return n + len(y)\n}\n"
            "%x% -> check() -> %out%\n",
        {{"x", x::telem::INT64_T}, {"out", x::telem::INT64_T}}
    );
    h.push("x", x::telem::Series(std::int64_t(1)));
    return last<std::int64_t>(h.flush(), h.key("out"));
}
}

/// @brief it should load an empty series of every element type and read its length.
TEST(EmptySeriesTest, LoadsEveryElementType) {
    for (const std::string element:
         {"str",
          "bool",
          "f32",
          "f64",
          "i8",
          "i16",
          "i32",
          "i64",
          "u8",
          "u16",
          "u32",
          "u64",
          "i64 ns"}) {
        SCOPED_TRACE(element);
        EXPECT_EQ(empty_series::run(element), 0);
    }
}

TEST(ReactiveReExpressionTest, JumpsToAReExpressionReachedBySkippingEarlierStages) {
    using namespace reactive_re_expression;
    auto h = new_h();
    h.trigger("start_cmd");
    h.trigger("e_to_c"); // entry => rx_c, skipping rx_a and rx_b
    push_src(h, 2);
    const auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("rx_out")), 32); // rx_c: rx_src + 30
}

TEST(ReactiveReExpressionTest, ReExpressesToAnEarlierSourceStageAfterALaterOne) {
    using namespace reactive_re_expression;
    auto h = new_h();
    h.trigger("start_cmd");
    h.trigger("e_to_c"); // entry => rx_c
    push_src(h, 2);
    auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("rx_out")), 32);
    h.trigger("c_to_a"); // rx_c => rx_a (earlier in source order)
    push_src(h, 3);
    out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("rx_out")), 13); // rx_a: rx_src + 10
}

TEST(ReactiveReExpressionTest, DoesNotEmitOnARebindUntilTheNextSourceValue) {
    using namespace reactive_re_expression;
    auto h = new_h();
    h.trigger("start_cmd");
    push_src(h, 2);
    auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("rx_out")), 3); // entry: rx_src + 1
    h.trigger("e_to_b"); // entry => rx_b rebinds rx
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("rx_out"))) << "a rebind alone must not emit";
    push_src(h, 5);
    out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("rx_out")), 25); // rx_b: rx_src + 20
}

TEST(ReactiveReExpressionTest, ReEmitsAnUnchangedRecomputeOnAFreshSample) {
    using namespace reactive_re_expression;
    auto h = new_h();
    h.trigger("start_cmd");
    push_src(h, 2);
    auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("rx_out")), 3);
    push_src(h, 2);
    out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("rx_out")), 3)
        << "a fresh sample fires even when the value is unchanged";
}

namespace channel_alias_re_expression {
const std::string SRC = R"(
    sequence main {
        ra := %ch_init%
        stage r_entry {
            ra -> %ra_out%
            %e_to_c% >= 1 => r_c
        }
        stage r_a {
            ra -> %ra_out%
        }
        stage r_c {
            ra = %chc%
            ra -> %ra_out%
            %c_to_a% >= 1 => r_a
        }
    }
    %start_cmd% => main)";

Sequence new_h() {
    return Sequence(
        SRC,
        {{"start_cmd", x::telem::UINT8_T},
         {"ch_init", x::telem::UINT8_T},
         {"chc", x::telem::UINT8_T},
         {"ra_out", x::telem::UINT8_T},
         {"e_to_c", x::telem::UINT8_T},
         {"c_to_a", x::telem::UINT8_T}}
    );
}

void push_c(Sequence &h, const std::uint8_t v) {
    h.push("chc", x::telem::Series(v));
}
}

TEST(ChannelAliasReExpressionTest, ReadsARebindMadeInAStageReachedBySkippingStages) {
    using namespace channel_alias_re_expression;
    auto h = new_h();
    h.trigger("start_cmd");
    h.trigger("e_to_c"); // r_entry => r_c, skipping r_a
    push_c(h, 42);
    const auto out = h.flush();
    // r_c: ra = chc
    EXPECT_EQ(last<std::uint8_t>(out, h.key("ra_out")), 42);
}

TEST(ChannelAliasReExpressionTest, ReadsARebindFromAnEarlierSourceStageReachedAfterIt) {
    using namespace channel_alias_re_expression;
    auto h = new_h();
    h.trigger("start_cmd");
    h.trigger("e_to_c"); // r_entry => r_c
    push_c(h, 42);
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("ra_out")), 42);
    h.trigger("c_to_a"); // r_c => r_a, compiled before the rebind
    push_c(h, 99);
    out = h.flush();
    // r_a reads chc's latest, not stale ch_init
    EXPECT_EQ(last<std::uint8_t>(out, h.key("ra_out")), 99);
}

TEST(ChannelAliasReExpressionTest, WritesThroughAnAliasFromAnEarlierStageAfterARebind) {
    Sequence h(
        R"(
    sequence main {
        ra := %ch_init%
        stage w_entry {
            %e_to_c% >= 1 => w_c
        }
        stage w_a {
            u8(9) -> ra
        }
        stage w_c {
            ra = %chc%
            %c_to_a% >= 1 => w_a
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"ch_init", x::telem::UINT8_T},
         {"chc", x::telem::UINT8_T},
         {"e_to_c", x::telem::UINT8_T},
         {"c_to_a", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.trigger("e_to_c"); // w_entry => w_c (ra = chc)
    h.trigger("c_to_a"); // w_c => w_a, compiled before the rebind
    const auto out = h.flush();
    // w_a writes the current binding chc, not ch_init
    EXPECT_EQ(last<std::uint8_t>(out, h.key("chc")), 9);
}

TEST(ChannelAliasReExpressionTest, ReadsTheLatestOfTwoRebindsAcrossStagesBeforeAJump) {
    Sequence h(
        R"(
    sequence main {
        ra := %ch_init%
        stage r_entry {
            %e_to_c% >= 1 => r_c
        }
        stage r_a {
            ra -> %ra_out%
        }
        stage r_c {
            ra = %chc%
            %c_to_d% >= 1 => r_d
        }
        stage r_d {
            ra = %chd%
            %d_to_a% >= 1 => r_a
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"ch_init", x::telem::UINT8_T},
         {"chc", x::telem::UINT8_T},
         {"chd", x::telem::UINT8_T},
         {"ra_out", x::telem::UINT8_T},
         {"e_to_c", x::telem::UINT8_T},
         {"c_to_d", x::telem::UINT8_T},
         {"d_to_a", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.trigger("e_to_c"); // r_entry => r_c (ra = chc)
    h.trigger("c_to_d"); // r_c => r_d (ra = chd)
    h.trigger("d_to_a"); // r_d => r_a, earliest in source
    h.push("chd", x::telem::Series(std::uint8_t(7)));
    const auto out = h.flush();
    // r_a reads chd, the last rebind, not chc or ch_init
    EXPECT_EQ(last<std::uint8_t>(out, h.key("ra_out")), 7);
}

namespace negative_literals {
x::telem::DataType chan_for(const std::string &arc_type) {
    if (arc_type == "i8") return x::telem::INT8_T;
    if (arc_type == "i16") return x::telem::INT16_T;
    if (arc_type == "i32") return x::telem::INT32_T;
    if (arc_type == "i64") return x::telem::INT64_T;
    if (arc_type == "f32") return x::telem::FLOAT32_T;
    return x::telem::FLOAT64_T;
}

template<typename T>
void expect_contains(const x::telem::Series &s, const double expected) {
    const auto vals = s.values<T>();
    const auto want = static_cast<T>(expected);
    EXPECT_TRUE(std::find(vals.begin(), vals.end(), want) != vals.end())
        << "series does not contain " << expected;
}

void assert_last(
    const x::telem::Series &s,
    const std::string &arc_type,
    const double expected
) {
    if (arc_type == "i8") {
        expect_contains<std::int8_t>(s, expected);
        return;
    }
    if (arc_type == "i16") {
        expect_contains<std::int16_t>(s, expected);
        return;
    }
    if (arc_type == "i32") {
        expect_contains<std::int32_t>(s, expected);
        return;
    }
    if (arc_type == "i64") {
        expect_contains<std::int64_t>(s, expected);
        return;
    }
    if (arc_type == "f32") {
        expect_contains<float>(s, expected);
        return;
    }
    expect_contains<double>(s, expected);
}

struct TypeCase {
    std::string name;
    std::string arc_type;
    std::string literal;
    double expected;
};

struct LiteralCase {
    std::string name;
    std::string literal;
    std::int64_t want;
};

/// @brief returns every series written to the channel in a flushed frame.
std::vector<const x::telem::Series *>
written(const x::telem::Frame &fr, const types::ChannelKey key) {
    std::vector<const x::telem::Series *> out;
    for (const auto &[ch, series]: fr)
        if (ch == key) out.push_back(&series);
    return out;
}

/// @brief substitutes the declared literal into a source template.
std::string with_literal(const std::string &tmpl, const std::string &lit) {
    return testutil::replace_all(tmpl, "%lit%", lit);
}

const std::string DECLARED_SRC = R"(
    sequence main {
        a %type% := %lit%
        a -> %out%
    }
    %start_cmd% => main)";

const std::string STAGE_READ_SRC = R"(
    sequence main {
        a i64 := %lit%
        stage s {
            a -> %out%
        }
    }
    %start_cmd% => main)";

const std::string REASSIGN_SRC = R"(
    sequence main {
        a i64 := 0
        stage s {
            a = %lit%
            a -> %out%
        }
    }
    %start_cmd% => main)";
}

class NegativeLiteralTypesTest
    : public testing::TestWithParam<negative_literals::TypeCase> {};

INSTANTIATE_TEST_SUITE_P(
    Types,
    NegativeLiteralTypesTest,
    testing::Values(
        negative_literals::TypeCase{"i8", "i8", "-5", -5},
        negative_literals::TypeCase{"i16", "i16", "-5", -5},
        negative_literals::TypeCase{"i32", "i32", "-5", -5},
        negative_literals::TypeCase{"i64", "i64", "-5", -5},
        negative_literals::TypeCase{"i8_type_minimum", "i8", "-128", -128},
        negative_literals::TypeCase{"i16_type_minimum", "i16", "-32768", -32768},
        negative_literals::TypeCase{"f32", "f32", "-2.5", -2.5},
        negative_literals::TypeCase{"f64", "f64", "-2.5", -2.5}
    ),
    [](const testing::TestParamInfo<negative_literals::TypeCase> &info) {
        return info.param.name;
    }
);

TEST_P(NegativeLiteralTypesTest, ReadsBackTheDeclaredNegativeValueAcrossDataTypes) {
    using namespace negative_literals;
    const auto &p = GetParam();
    Sequence h(
        with_literal(
            testutil::replace_all(DECLARED_SRC, "%type%", p.arc_type),
            p.literal
        ),
        {{"start_cmd", x::telem::UINT8_T}, {"out", chan_for(p.arc_type)}}
    );
    h.trigger("start_cmd");
    const auto out = h.flush();
    const auto s = written(out, h.key("out"));
    ASSERT_FALSE(s.empty()) << "var channel not written";
    assert_last(*s.back(), p.arc_type, p.expected);
}

class NegativeLiteralConstantTest
    : public testing::TestWithParam<negative_literals::LiteralCase> {};

INSTANTIATE_TEST_SUITE_P(
    Literals,
    NegativeLiteralConstantTest,
    testing::Values(negative_literals::LiteralCase{"negated_literal", "-5", -5}),
    [](const testing::TestParamInfo<negative_literals::LiteralCase> &info) {
        return info.param.name;
    }
);

TEST_P(
    NegativeLiteralConstantTest,
    InitializesTheConstantSoAStageReadingItNeverSurfacesTheZeroValue
) {
    using namespace negative_literals;
    const auto &p = GetParam();
    Sequence h(
        with_literal(STAGE_READ_SRC, p.literal),
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );
    h.trigger("start_cmd");
    const auto out = h.flush();
    const auto s = written(out, h.key("out"));
    ASSERT_FALSE(s.empty()) << "var channel not written";
    for (const auto *ser: s)
        for (const auto v: ser->values<std::int64_t>())
            EXPECT_EQ(v, p.want)
                << "initialized constant must not glitch through its zero value";
}

class NegativeLiteralReassignTest
    : public testing::TestWithParam<negative_literals::LiteralCase> {};

INSTANTIATE_TEST_SUITE_P(
    Literals,
    NegativeLiteralReassignTest,
    testing::Values(negative_literals::LiteralCase{"negated_literal", "-100", -100}),
    [](const testing::TestParamInfo<negative_literals::LiteralCase> &info) {
        return info.param.name;
    }
);

TEST_P(NegativeLiteralReassignTest, ReassignsALiteralVariableToANegativeValue) {
    using namespace negative_literals;
    const auto &p = GetParam();
    Sequence h(
        with_literal(REASSIGN_SRC, p.literal),
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );
    h.trigger("start_cmd");
    const auto out = h.flush();
    const auto s = written(out, h.key("out"));
    ASSERT_FALSE(s.empty()) << "var channel not written";
    expect_contains<std::int64_t>(*s.back(), static_cast<double>(p.want));
}

TEST(StatefulFlowVariablesTest, FoldsAnUnwrittenStatefulsInitialValueIntoFlowReads) {
    Sequence h(
        R"(
    sequence main {
        x u8 $= 5
        stage s1 {
            x -> %out%
            x * 2 -> %out2%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"out2", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 5);
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out2")), 10);
}

TEST(StatefulFlowVariablesTest, InterpolatesAnUnwrittenStatefulsInitialValue) {
    Sequence h(
        R"(
    sequence main {
        x u8 $= 5
        stage s1 {
            f"x: {x}" -> %out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "x: 5");
}

TEST(StatefulFlowVariablesTest, PersistsAWrittenStatefulAcrossStageReEntries) {
    Sequence h(
        R"(
    sequence main {
        x u8 $= 0
        stage s1 {
            x = x + 1
            x -> %out%
            %go2% => next
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 1);
    h.trigger("go2");
    h.trigger("go1");
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 2);
}

TEST(
    StatefulFlowVariablesTest,
    FoldsAnUnwrittenBoolStatefulsInitialValueIntoFlowReads
) {
    Sequence h(
        R"(
    sequence main {
        x bool $= true
        stage s1 {
            x -> %out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::BOOLEAN_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 1);
}

TEST(StatefulFlowVariablesTest, PersistsAToggledBoolStatefulAcrossStageReEntries) {
    Sequence h(
        R"(
    sequence main {
        x bool $= false
        stage s1 {
            x = not(x)
            x -> %out%
            %go2% => s2
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::BOOLEAN_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 1);
    h.trigger("go2");
    h.trigger("go1");
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 0);
}

TEST(StatefulFlowVariablesTest, InterpolatesAToggledBoolStateful) {
    Sequence h(
        R"(
    sequence main {
        flag bool $= false
        stage s1 {
            flag = not(flag)
            f"flag={flag}" -> %out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "flag=true");
}

TEST(
    VariableInitializationOnDeclarationTest,
    InitializesAVariableDeclaredInASequenceBody
) {
    Sequence h(
        R"(
    sequence s {
        my_var := "hello"
        my_var -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "hello");
}

TEST(
    VariableInitializationOnDeclarationTest,
    InitializesAVariableDeclaredInAStageBody
) {
    Sequence h(
        R"(
    sequence s {
        stage read {
            my_var := "hello"
            my_var -> %out%
        }
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "hello");
}

TEST(
    VariableInitializationOnDeclarationTest,
    ReflectsAFlowWriteToAnInitializedVariable
) {
    Sequence h(
        R"(
    sequence s {
        my_var := "hello"
        "updated" -> my_var
        my_var -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "updated");
}

TEST(
    VariableInitializationOnDeclarationTest,
    SharesASequenceScopedVariableWithANestedStage
) {
    Sequence h(
        R"(
    sequence s {
        my_var := "initial"
        stage write {
            "updated" -> my_var
            my_var -> %out%
        }
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "updated");
}

// Declarations are bindings, not steps: they must not block step advance.
TEST(VariableInitializationOnDeclarationTest, AdvancesPastSequenceScopedDeclarations) {
    Sequence h(
        R"(
    sequence s {
        my_var := "my_var"
        1 -> %out%
        other := "other"
        2 -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 2);
}

TEST(ReactiveVariableReadsTest, LogsAVariableOncePerChangeAcrossStageReActivations) {
    Sequence h(
        R"(import time
    sequence main {
        stage s1 {
            counter $= 0
            1 => counter + 1 => counter
            str(counter) => %log%
            time.wait(100ms) => next
        }
        stage s2 {
            1 => s1
        }
    }
    1 => main)",
        {{"log", x::telem::STRING_T}}
    );

    // Two scheduler passes settle each wait -> s2 -> s1 re-entry; the logged value
    // lags the increment by one activation, so activations log 0, 1, 2, ...
    const auto step = [&](const x::telem::TimeSpan now) {
        h.advance(now);
        h.advance(now);
    };
    step(x::telem::TimeSpan(0));
    step(100 * x::telem::MILLISECOND);
    step(200 * x::telem::MILLISECOND);
    step(300 * x::telem::MILLISECOND);

    const auto out = h.flush();
    const auto logged = collect<std::string>(out, h.key("log"));
    EXPECT_EQ(logged, (std::vector<std::string>{"0", "1", "2", "3", "4"}));
}

TEST(ReactiveVariableReadsTest, ReEmitsRepeatedDerivationsOfTheSameValue) {
    Sequence h(
        R"(
    inline stage {
        x := %cpu% * 2
        x -> %out%
    })",
        {{"cpu", x::telem::UINT8_T}, {"out", x::telem::UINT8_T}}
    );

    for (int i = 0; i < 4; i++)
        h.ingest("cpu", x::telem::Series(std::uint8_t(5)));
    h.settle();
    const auto out = h.flush();
    EXPECT_EQ(collect<std::uint8_t>(out, h.key("out")).size(), size_t{4})
        << "every fresh sample fires even when the value is unchanged";
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 10);
}

TEST(ReactiveVariableReadsTest, ReFiresADerivationOnEveryFreshSample) {
    Sequence h(
        R"(
    inline stage {
        x := %cpu% * 2
        x -> %out%
    })",
        {{"cpu", x::telem::UINT8_T}, {"out", x::telem::UINT8_T}}
    );

    std::vector<std::uint8_t> got;
    const auto feed = [&](const std::uint8_t v) {
        h.push("cpu", x::telem::Series(v));
        drain(h, "out", got);
    };
    feed(5);
    feed(5);
    feed(7);
    feed(7);
    feed(5);
    EXPECT_EQ(got, (std::vector<std::uint8_t>{10, 10, 14, 14, 10}));
}

TEST(ReactiveVariableReadsTest, ReEmitsRepeatedFormatStringDerivations) {
    Sequence h(
        R"(
    inline stage {
        x := "v: " + str(%cpu%)
        x -> %out%
    })",
        {{"cpu", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    std::vector<std::string> got;
    const auto feed = [&](const std::uint8_t v) {
        h.push("cpu", x::telem::Series(v));
        drain(h, "out", got);
    };
    feed(5);
    feed(5);
    feed(7);
    EXPECT_EQ(got, (std::vector<std::string>{"v: 5", "v: 5", "v: 7"}));
}

TEST(ReactiveVariableReadsTest, DerivesAChannelReadVariableAndReadsIt) {
    Sequence h(
        R"(
    inline stage {
        x := %cpu% * 2
        x -> %out%
        x + 1 -> %out2%
    })",
        {{"cpu", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"out2", x::telem::UINT8_T}}
    );

    h.push("cpu", x::telem::Series(std::uint8_t(5)));
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 10);
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out2")), 11);

    h.push("cpu", x::telem::Series(std::uint8_t(7)));
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 14);
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out2")), 15);
}

TEST(VariableReassignmentTest, ReflectsAReassignmentToAnInitializedVariable) {
    Sequence h(
        R"(
    sequence s {
        my_var := "hello"
        my_var = "updated"
        my_var -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "updated");
}

TEST(VariableReassignmentTest, ReassignsAVariableInsideAStageBody) {
    Sequence h(
        R"(
    sequence s {
        my_var := "initial"
        stage write {
            my_var = "updated"
            my_var -> %out%
        }
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "updated");
}

TEST(VariableReassignmentTest, ReassignsASequenceDeclaredVariableFromInsideAStage) {
    Sequence h(
        R"(
    sequence s {
        my_var := "top"
        stage write {
            my_var = "updated"
            my_var -> %out%
        }
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "updated");
}

TEST(
    VariableReassignmentTest,
    IncrementsAVariableViaSelfReferentialReassignmentExactlyOnce
) {
    Sequence h(
        R"(
    sequence s {
        counter u8 := 5
        counter = counter + 1
        counter -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 6);
}

TEST(VariableReassignmentTest, RedirectsWritesThroughAnAliasAcrossARebind) {
    Sequence h(
        R"(
    sequence s {
        sink := %out_a%
        u8(1) -> sink
        sink = %out_b%
        u8(2) -> sink
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out_a", x::telem::UINT8_T},
         {"out_b", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_a")), 1);
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_b")), 2);
}

TEST(VariableReassignmentTest, ReadsThroughAnAliasThatFollowsARebind) {
    Sequence h(
        R"(
    sequence s {
        src := %sensor_a%
        src = %sensor_b%
        src -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"sensor_a", x::telem::UINT8_T},
         {"sensor_b", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.ingest("sensor_a", x::telem::Series(std::uint8_t(3)));
    h.ingest("sensor_b", x::telem::Series(std::uint8_t(7)));
    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 7);
}

TEST(VariableReassignmentTest, RebindsAnAliasInsideAStageBody) {
    Sequence h(
        R"(
    sequence s {
        stage w {
            sink := %out_a%
            sink = %out_b%
            %trig% -> sink
        }
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"trig", x::telem::UINT8_T},
         {"out_a", x::telem::UINT8_T},
         {"out_b", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.ingest("trig", x::telem::Series(std::uint8_t(2)));
    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_b")), 2);
}

TEST(
    VariableReassignmentTest,
    WalksMultipleSequentialReadAliasRebindsToTheFinalBinding
) {
    Sequence h(
        R"(
    sequence s {
        src := %sensor_a%
        src = %sensor_b%
        src = %sensor_c%
        src -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"sensor_a", x::telem::UINT8_T},
         {"sensor_b", x::telem::UINT8_T},
         {"sensor_c", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.ingest("sensor_a", x::telem::Series(std::uint8_t(1)));
    h.ingest("sensor_b", x::telem::Series(std::uint8_t(2)));
    h.ingest("sensor_c", x::telem::Series(std::uint8_t(3)));
    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 3);
}

TEST(
    VariableReassignmentTest,
    WalksMultipleSequentialWriteAliasRebindsToTheFinalBinding
) {
    Sequence h(
        R"(
    sequence s {
        sink := %out_a%
        sink = %out_b%
        sink = %out_c%
        u8(9) -> sink
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out_a", x::telem::UINT8_T},
         {"out_b", x::telem::UINT8_T},
         {"out_c", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_c")), 9);
    EXPECT_FALSE(out.contains(h.key("out_a"))) << "original target must not be written";
    EXPECT_FALSE(out.contains(h.key("out_b")))
        << "intermediate target must not be written";
}

TEST(VariableReassignmentTest, RebindsAnAliasToTheSameChannelWithoutCrashing) {
    Sequence h(
        R"(
    sequence s {
        src := %sensor%
        src = %sensor%
        src -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"sensor", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.ingest("sensor", x::telem::Series(std::uint8_t(5)));
    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 5);
}

TEST(
    VariableReassignmentTest,
    ReadsThroughAnAliasBeforeItsSourceHasDataWithoutCrashing
) {
    Sequence h(
        R"(
    sequence s {
        src := %sensor%
        src -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"sensor", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.advance(x::telem::MILLISECOND);
    EXPECT_TRUE(h.flush().empty()) << "no source data means nothing should be emitted";
}

TEST(
    VariableReassignmentTest,
    WritesThroughAnAliasBoundToAnUnbackedChannelWithoutCrashing
) {
    Sequence h(
        R"(
    sequence s {
        sink := %ghost%
        u8(1) -> sink
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"ghost", x::telem::UINT8_T}}
    );

    EXPECT_NO_THROW(h.trigger("start_cmd"));
}

TEST(VariableReassignmentTest, SwitchesAChannelReadVariablesExpressionOnReExpression) {
    Sequence h(
        R"(
    sequence s {
        r := %in_val% + u8(1)
        r = %in_val% + u8(100)
        r -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_val", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.ingest("in_val", x::telem::Series(std::uint8_t(5)));
    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 105);
}

TEST(VariableReassignmentTest, AdvancesThroughMultipleReExpressionsToTheFinalFeeder) {
    Sequence h(
        R"(
    sequence s {
        r := %in_val% + u8(1)
        r = %in_val% + u8(10)
        r = %in_val% + u8(100)
        r -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_val", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.ingest("in_val", x::telem::Series(std::uint8_t(5)));
    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 105);
}

TEST(VariableReassignmentTest, ReGatesAReactiveReaderOnAFreshInputAfterReExpression) {
    Sequence h(
        R"(
    sequence s {
        r := %in_val% + u8(1)
        r -> %out%
        r = %in_val% + u8(100)
        r -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_val", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    std::vector<std::uint8_t> got;
    const auto step = [&](const std::uint8_t val) {
        h.push("in_val", x::telem::Series(val));
        drain(h, "out", got);
    };

    h.trigger("start_cmd");
    drain(h, "out", got);
    // first reader: in=10 -> r=11
    step(10);
    // second reader (post re-expr): in=100 -> r=200, must not surface stale 11
    step(100);
    EXPECT_EQ(got, (std::vector<std::uint8_t>{11, 200}));
}

TEST(VariableReassignmentTest, ReFiresOnAnEqualInputValueAfterReExpression) {
    Sequence h(
        R"(
    sequence s {
        r := %in_val% + u8(1)
        r -> %out%
        r = %in_val% + u8(100)
        r -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_val", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.push("in_val", x::telem::Series(std::uint8_t(2)));
    h.push("in_val", x::telem::Series(std::uint8_t(2)));
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 102);
}

TEST(VariableReassignmentTest, ComputesAnExpressionOverAReboundAlias) {
    Sequence h(
        R"(
    sequence s {
        src := %sensor_a%
        src = %sensor_b%
        src + u8(1) -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"sensor_a", x::telem::UINT8_T},
         {"sensor_b", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.ingest("sensor_a", x::telem::Series(std::uint8_t(3)));
    h.ingest("sensor_b", x::telem::Series(std::uint8_t(7)));
    h.settle();
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 8);
}

TEST(VariableReassignmentTest, ComputesAnExpressionMixingAStaticAndAReboundAlias) {
    Sequence h(
        R"(
    sequence s {
        a := %sensor_a%
        b := %sensor_b%
        b = %sensor_c%
        a + b -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"sensor_a", x::telem::UINT8_T},
         {"sensor_b", x::telem::UINT8_T},
         {"sensor_c", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.ingest("sensor_a", x::telem::Series(std::uint8_t(1)));
    h.ingest("sensor_c", x::telem::Series(std::uint8_t(5)));
    h.settle();
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 6);
}

TEST(VariableReassignmentTest, DoesNotReplayADerivationIntoAReEnteredStage) {
    Sequence h(
        R"(
    sequence main {
        r := %in_val% + u8(1)
        stage s1 {
            r -> %out%
            %go2% => next
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_val", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    std::vector<std::uint8_t> got;
    h.trigger("start_cmd");
    h.push("in_val", x::telem::Series(std::uint8_t(5)));
    drain(h, "out", got);
    EXPECT_EQ(got, (std::vector<std::uint8_t>{6}));

    h.trigger("go2"); // s1 -> s2
    h.trigger("go1"); // s2 -> s1 re-entry
    drain(h, "out", got);
    EXPECT_EQ(got, (std::vector<std::uint8_t>{6}))
        << "re-entry must not replay the stale value";

    h.push("in_val", x::telem::Series(std::uint8_t(9)));
    drain(h, "out", got);
    EXPECT_EQ(got, (std::vector<std::uint8_t>{6, 10}));
}

TEST(VariableReassignmentTest, SwallowsADerivationValuePendingAtTheRePoint) {
    Sequence h(
        R"(
    sequence s {
        r := %in_val% + u8(1)
        u8(1) -> %gate%
        r = %in_val% + u8(100)
        r -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_val", x::telem::UINT8_T},
         {"gate", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    // Data lands on the same tick the sequence enters, so the pre-rebind derivation
    // value is pending exactly when the re-point arrives.
    h.ingest("start_cmd", x::telem::Series(std::uint8_t(1)));
    h.ingest("in_val", x::telem::Series(std::uint8_t(5)));
    for (int i = 0; i < 6; i++)
        h.advance(x::telem::MILLISECOND);
    auto out = h.flush();
    EXPECT_FALSE(out.contains(h.key("out")))
        << "a value predating the re-point must not fire";

    h.push("in_val", x::telem::Series(std::uint8_t(7)));
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 107);
}

TEST(VariableReassignmentTest, ReflectsAStageReassignmentOnReEnteringAReaderStage) {
    Sequence h(
        R"(
    sequence main {
        my_var u8 := 1
        stage s1 {
            my_var -> %out%
            %go2% => next
        }
        stage s2 {
            my_var = 2
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 1);
    h.trigger("go2");
    h.trigger("go1");
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 2);
}

TEST(VariableReassignmentTest, IncrementsAVariableOncePerStageEntry) {
    Sequence h(
        R"(
    sequence main {
        count u8 := 0
        stage s1 {
            count + 1 -> count
            count -> %out%
            %go2% => next
        }
        stage s2 {
            count = count + 1
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    std::vector<std::uint8_t> got;
    // Increments fire once per scope entry; reads fire only on unconsumed values.
    h.trigger("start_cmd");
    drain(h, "out", got);
    EXPECT_EQ(got, (std::vector<std::uint8_t>{0, 1}));
    h.trigger("go2");
    h.trigger("go1");
    drain(h, "out", got);
    EXPECT_EQ(got, (std::vector<std::uint8_t>{0, 1, 2, 3}));
}

// Re-entry without a reassignment while away: the read must stay silent on entry
// (already-seen value) and fire once with the new increment.
TEST(VariableReassignmentTest, EmitsOncePerReEntryOfAnIncrementLoop) {
    Sequence h(
        R"(
    sequence main {
        count u8 := 0
        stage s1 {
            count + 1 -> count
            count -> %out%
            %go2% => next
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    std::vector<std::uint8_t> got;
    h.trigger("start_cmd");
    drain(h, "out", got);
    EXPECT_EQ(got, (std::vector<std::uint8_t>{0, 1}));
    h.trigger("go2");
    h.trigger("go1");
    drain(h, "out", got);
    EXPECT_EQ(got, (std::vector<std::uint8_t>{0, 1, 2}));
}

TEST(VariableReassignmentTest, RoutesAliasWritesToTheReboundChannelAcrossStages) {
    Sequence h(
        R"(
    sequence main {
        l := %out_a%
        stage s1 {
            u8(1) -> l
            %go2% => next
        }
        stage s2 {
            l = %out_b%
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out_a", x::telem::UINT8_T},
         {"out_b", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_a")), 1);
    EXPECT_FALSE(out.contains(h.key("out_b")));
    h.trigger("go2");
    h.trigger("go1");
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_b")), 1);
}

TEST(VariableReassignmentTest, RoutesAliasReadsToTheReboundChannelAcrossStages) {
    Sequence h(
        R"(
    sequence main {
        r := %in_a%
        stage s1 {
            r -> %out%
            %go2% => next
        }
        stage s2 {
            r = %in_b%
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_a", x::telem::UINT8_T},
         {"in_b", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.push("in_a", x::telem::Series(std::uint8_t(10)));
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 10);

    h.trigger("go2");
    h.trigger("go1");
    h.ingest("in_b", x::telem::Series(std::uint8_t(20)));
    h.ingest("in_a", x::telem::Series(std::uint8_t(99)));
    h.settle();
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 20);
}

TEST(
    VariableReassignmentTest,
    RoutesAliasExpressionReadsToTheReboundChannelAcrossStages
) {
    Sequence h(
        R"(
    sequence main {
        r := %in_a%
        stage s1 {
            r * 2 -> %out%
            %go2% => next
        }
        stage s2 {
            r = %in_b%
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_a", x::telem::UINT8_T},
         {"in_b", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.push("in_a", x::telem::Series(std::uint8_t(10)));
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 20);

    h.trigger("go2");
    h.trigger("go1");
    h.push("in_b", x::telem::Series(std::uint8_t(30)));
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 60);
}

/// @brief it should re-point a channel-read variable from an anonymous sequence.
TEST(VariableReassignmentTest, RePointsAChannelReadVariableFromAnAnonymousSequence) {
    Sequence h(
        R"(
    inline stage {
        x := %cpu% * 2
        x -> %out%
        %go2% -> inline sequence {
            x = %cpu% * 3
        }
    })",
        {{"cpu", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T}}
    );

    h.push("cpu", x::telem::Series(std::uint8_t(5)));
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 10);

    h.trigger("go2");
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("out"))) << "a re-point alone must not emit";

    h.push("cpu", x::telem::Series(std::uint8_t(7)));
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 21);
}

namespace scope_entry_variable_reset {
/// @brief drives four s1 -> s2 -> s1 re-entries via a 100ms wait, two scheduler passes
/// settling each re-entry.
void loop(Sequence &h) {
    const auto step = [&](const x::telem::TimeSpan now) {
        h.advance(now);
        h.advance(now);
    };
    step(x::telem::TimeSpan(0));
    step(100 * x::telem::MILLISECOND);
    step(200 * x::telem::MILLISECOND);
    step(300 * x::telem::MILLISECOND);
}
}

TEST(
    ScopeEntryVariableResetTest,
    ResetsAColonEqualsVariableDeclaredInTheReEnteredStage
) {
    Sequence h(
        R"(import time
    sequence main {
        stage s1 {
            counter := 0
            1 => counter + 1 => counter
            str(counter) => %log%
            time.wait(100ms) => next
        }
        stage s2 {
            1 => s1
        }
    }
    1 => main)",
        {{"log", x::telem::STRING_T}}
    );

    scope_entry_variable_reset::loop(h);
    const auto out = h.flush();
    EXPECT_EQ(
        collect<std::string>(out, h.key("log")),
        (std::vector<std::string>{"0", "1", "0", "1", "0", "1", "0", "1"})
    );
}

TEST(
    ScopeEntryVariableResetTest,
    PersistsADollarEqualsVariableDeclaredInTheReEnteredStage
) {
    Sequence h(
        R"(import time
    sequence main {
        stage s1 {
            counter $= 0
            1 => counter + 1 => counter
            str(counter) => %log%
            time.wait(100ms) => next
        }
        stage s2 {
            1 => s1
        }
    }
    1 => main)",
        {{"log", x::telem::STRING_T}}
    );

    scope_entry_variable_reset::loop(h);
    const auto out = h.flush();
    EXPECT_EQ(
        collect<std::string>(out, h.key("log")),
        (std::vector<std::string>{"0", "1", "2", "3", "4"})
    );
}

TEST(
    ScopeEntryVariableResetTest,
    DoesNotResetAVariableDeclaredAboveTheSubScopeThatWritesIt
) {
    Sequence h(
        R"(import time
    sequence main {
        counter_c := 0
        counter_s $= 0
        stage s1 {
            1 => counter_c + 1 => counter_c
            1 => counter_s + 1 => counter_s
            str(counter_c) => %log_c%
            str(counter_s) => %log_s%
            time.wait(100ms) => next
        }
        stage s2 {
            1 => s1
        }
    }
    1 => main)",
        {{"log_c", x::telem::STRING_T}, {"log_s", x::telem::STRING_T}}
    );

    scope_entry_variable_reset::loop(h);
    const auto out = h.flush();
    EXPECT_EQ(
        collect<std::string>(out, h.key("log_c")),
        (std::vector<std::string>{"0", "1", "2", "3", "4"})
    );
    EXPECT_EQ(
        collect<std::string>(out, h.key("log_s")),
        (std::vector<std::string>{"0", "1", "2", "3", "4"})
    );
}

TEST(FormatStringInterpolationOfVariablesTest, InterpolatesAReassignedLiteralVariable) {
    Sequence h(
        R"(
    sequence s {
        my_var := "hello"
        my_var = "updated"
        f"val={my_var}" -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "val=updated");
}

/// @brief it should interpolate a format string that is the value of a variable.
TEST(FormatStringInterpolationOfVariablesTest, InterpolatesAsAVariableValue) {
    Sequence h(
        R"(
    v := 1.23
    msg := f"{v}"
    msg -> %out%)",
        {{"out", x::telem::STRING_T}}
    );

    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "1.23");
}

/// @brief it should follow a channel that a format string variable value reads.
TEST(FormatStringInterpolationOfVariablesTest, FollowsAChannelAsAVariableValue) {
    Sequence h(
        R"(
    msg := f"{%sensor%}"
    msg -> %out%)",
        {{"sensor", x::telem::FLOAT64_T}, {"out", x::telem::STRING_T}}
    );

    h.push("sensor", x::telem::Series(1.5));
    h.push("sensor", x::telem::Series(2.5));
    const auto out = h.flush();
    EXPECT_EQ(
        collect<std::string>(out, h.key("out")),
        (std::vector<std::string>{"1.5", "2.5"})
    );
}

/// @brief it should interpolate a format string that is a function input.
TEST(FormatStringInterpolationOfVariablesTest, InterpolatesAsAFunctionInput) {
    Sequence h(
        R"(
    func show(s str) {
        %out% = s
    }
    v := 1.23
    %trig% -> show(f"{v}"))",
        {{"trig", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("trig");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "1.23");
}

/// @brief it should read a reassigned variable in a format string inside a larger
/// expression.
TEST(FormatStringInterpolationOfVariablesTest, InterpolatesInsideALargerExpression) {
    Sequence h(
        R"(
    sequence s {
        v := 0.5
        v = 1.23
        f"{v}" + "!" -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(
        collect<std::string>(out, h.key("out")),
        (std::vector<std::string>{"1.23!"})
    );
}

TEST(
    FormatStringInterpolationOfVariablesTest,
    InterpolatesASelfReferentiallyIncrementedVariable
) {
    Sequence h(
        R"(
    sequence s {
        counter u8 := 5
        counter = counter + 1
        f"n={counter}" -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "n=6");
}

TEST(
    FormatStringInterpolationOfVariablesTest,
    InterpolatesAChannelReadWriteThatFollowsARebind
) {
    Sequence h(
        R"(
    sequence s {
        src := %sensor_a%
        src = %sensor_b%
        f"v={src}" -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"sensor_a", x::telem::UINT8_T},
         {"sensor_b", x::telem::UINT8_T},
         {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    h.ingest("sensor_a", x::telem::Series(std::uint8_t(3)));
    h.ingest("sensor_b", x::telem::Series(std::uint8_t(7)));
    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "v=7");
}

TEST(
    FormatStringInterpolationOfVariablesTest,
    InterpolatesAReExpressedChannelReadVariable
) {
    Sequence h(
        R"(
    sequence s {
        r := %in_val% + u8(1)
        r = %in_val% + u8(100)
        f"r={r}" -> %out%
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_val", x::telem::UINT8_T},
         {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    h.ingest("in_val", x::telem::Series(std::uint8_t(5)));
    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "r=105");
}

TEST(
    FormatStringInterpolationOfVariablesTest,
    ReadsAndInterpolatesAnInheritedChannelReadWriteFromANestedStage
) {
    Sequence h(
        R"(
    sequence s {
        ia := %sensor%
        inline stage {
            ia -> %out_direct%
            f"a={ia}" -> %out_fmt%
        }
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"sensor", x::telem::UINT8_T},
         {"out_direct", x::telem::UINT8_T},
         {"out_fmt", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    h.ingest("sensor", x::telem::Series(std::uint8_t(7)));
    h.advance(x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_direct")), 7);
    EXPECT_EQ(last<std::string>(out, h.key("out_fmt")), "a=7");
}

TEST(
    FormatStringInterpolationOfVariablesTest,
    ReadsAnInheritedChannelReadVariableFromANestedStage
) {
    Sequence h(
        R"(
    sequence s {
        r := %in_val% + u8(1)
        inline stage {
            r -> %out%
        }
    }
    %start_cmd% => s)",
        {{"start_cmd", x::telem::UINT8_T},
         {"in_val", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.push("in_val", x::telem::Series(std::uint8_t(5)));
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 6);
}

// A triggered format string or expression samples a variable's latest value at each
// fire; writes alone never fire it.
namespace triggered_expression_variable_reads {
const std::string FMT_SRC = R"(
    sequence main {
        v u8 := 3
        stage s1 {
            %set_ch% -> v
            %go_ch% -> f"v={v}" -> %out%
        }
    }
    %start_cmd% => main)";

Sequence new_h(const std::string &src) {
    return Sequence(
        src,
        {{"start_cmd", x::telem::UINT8_T},
         {"set_ch", x::telem::UINT8_T},
         {"go_ch", x::telem::UINT8_T},
         {"out", x::telem::STRING_T}}
    );
}

void push_val(Sequence &h, const std::uint8_t v) {
    h.push("set_ch", x::telem::Series(v));
}
}

TEST(TriggeredExpressionVariableReadsTest, ReadsTheLatestValueAtEachTrigger) {
    using namespace triggered_expression_variable_reads;
    auto h = new_h(FMT_SRC);
    h.trigger("start_cmd");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "v=3");
    push_val(h, 9);
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "v=9");
}

TEST(
    TriggeredExpressionVariableReadsTest,
    FiresExactlyOncePerTriggerAndNeverOnIdlePasses
) {
    using namespace triggered_expression_variable_reads;
    auto h = new_h(FMT_SRC);
    h.trigger("start_cmd");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out"), "v=3"), 1);
    for (int i = 0; i < 10; i++)
        h.advance(x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out"), "v=3"), 0);
}

TEST(TriggeredExpressionVariableReadsTest, DoesNotFireOnAVariableWriteAlone) {
    using namespace triggered_expression_variable_reads;
    auto h = new_h(FMT_SRC);
    h.trigger("start_cmd");
    static_cast<void>(h.flush());
    push_val(h, 9);
    const auto out = h.flush();
    EXPECT_FALSE(out.contains(h.key("out")))
        << "a write must not fire the triggered read";
}

TEST(TriggeredExpressionVariableReadsTest, ReEmitsAnUnchangedValueOnEveryTrigger) {
    using namespace triggered_expression_variable_reads;
    auto h = new_h(FMT_SRC);
    h.trigger("start_cmd");
    h.trigger("go_ch");
    h.trigger("go_ch");
    const auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out"), "v=3"), 2);
}

TEST(
    TriggeredExpressionVariableReadsTest,
    ReadsTheLatestValueThroughATriggeredExpression
) {
    using namespace triggered_expression_variable_reads;
    auto h = new_h(R"(
    sequence main {
        v u8 := 3
        stage s1 {
            %set_ch% -> v
            %go_ch% -> str(v) -> %out%
        }
    }
    %start_cmd% => main)");
    h.trigger("start_cmd");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "3");
    push_val(h, 9);
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "9");
}

TEST(TriggeredExpressionVariableReadsTest, ReadsTheLatestValueOfAStatefulVariable) {
    using namespace triggered_expression_variable_reads;
    auto h = new_h(R"(
    sequence main {
        v u8 $= 3
        stage s1 {
            %set_ch% -> v
            %go_ch% -> f"v={v}" -> %out%
        }
    }
    %start_cmd% => main)");
    h.trigger("start_cmd");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "v=3");
    push_val(h, 9);
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "v=9");
}

TEST(
    TriggeredExpressionVariableReadsTest,
    SamplesEveryVariableInAMultiPlaceholderFormatString
) {
    using namespace triggered_expression_variable_reads;
    auto h = new_h(R"(
    sequence main {
        a u8 := 3
        b u8 := 3
        stage s1 {
            %set_ch% -> b
            %go_ch% -> f"{a}-{b}" -> %out%
        }
    }
    %start_cmd% => main)");
    h.trigger("start_cmd");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "3-3");
    push_val(h, 9);
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "3-9");
}

TEST(TriggeredExpressionVariableReadsTest, ReadsTheResetInitialAfterStageReEntry) {
    Sequence h(
        R"(
    sequence main {
        stage s1 {
            v u8 := 3
            %set_ch% -> v
            %go_ch% -> f"v={v}" -> %out%
            %next_ch% => next
        }
        stage s2 {
            %back_ch% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"set_ch", x::telem::UINT8_T},
         {"go_ch", x::telem::UINT8_T},
         {"out", x::telem::STRING_T},
         {"next_ch", x::telem::UINT8_T},
         {"back_ch", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.push("set_ch", x::telem::Series(std::uint8_t(9)));
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "v=9");
    h.trigger("next_ch");
    h.trigger("back_ch");
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "v=3");
}

TEST(TriggeredExpressionVariableReadsTest, FiresPerIntervalTickWithTheLiveValue) {
    using namespace triggered_expression_variable_reads;
    auto h = new_h(R"(import time
    stage main {
        x u8 := 3
        %set_ch% -> x
        time.interval(50ms) -> f"v={x}" -> %out%
    }
    1 -> main)");
    h.advance(x::telem::TimeSpan(0));
    h.advance(60 * x::telem::MILLISECOND);
    auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out"), "v=3"), 2);
    h.ingest("set_ch", x::telem::Series(std::uint8_t(9)));
    h.advance(65 * x::telem::MILLISECOND);
    h.advance(115 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out"), "v=9"), 1);
    EXPECT_EQ(count_of(out, h.key("out"), "v=3"), 0);
}

// A func brace input bound to a variable reads the variable's value at
// each fire; the node fires only on its own trigger.
namespace variable_brace_inputs {
const std::string SRC = R"(
    func echo(tag str) {n u8} str {
        return tag
    }
    sequence main {
        v str := "initial"
        stage s1 {
            %tag_ch% -> v
            %go_ch% -> echo(tag=v) -> %echo_out%
        }
    }
    %start_cmd% => main)";

Sequence new_h() {
    return Sequence(
        SRC,
        {{"start_cmd", x::telem::UINT8_T},
         {"tag_ch", x::telem::STRING_T},
         {"go_ch", x::telem::UINT8_T},
         {"echo_out", x::telem::STRING_T}}
    );
}

void push_tag(Sequence &h, const std::string &v) {
    h.push("tag_ch", x::telem::Series(v));
}
}

TEST(VariableBraceInputsTest, PassesTheVariablesLatestValueAtEachFire) {
    using namespace variable_brace_inputs;
    auto h = new_h();
    h.trigger("start_cmd");
    push_tag(h, "alpha");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("echo_out")), "alpha");
    push_tag(h, "beta");
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("echo_out")), "beta");
}

TEST(VariableBraceInputsTest, UsesTheDeclaredInitialBeforeAnyWrite) {
    using namespace variable_brace_inputs;
    auto h = new_h();
    h.trigger("start_cmd");
    h.trigger("go_ch");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("echo_out")), "initial");
}

TEST(VariableBraceInputsTest, FiresTheConsumerExactlyOncePerTrigger) {
    using namespace variable_brace_inputs;
    auto h = new_h();
    h.trigger("start_cmd");
    push_tag(h, "alpha");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("echo_out"), "alpha"), 1);
    // Idle cycles must not re-fire the echo.
    for (int i = 0; i < 10; i++)
        h.advance(x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("echo_out"), "alpha"), 0);
    // A fresh trigger still fires, exactly once.
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("echo_out"), "alpha"), 1);
}

namespace stateful_variable_brace_inputs {
const std::string SRC = R"(
    func echo(tag str) {n u8} str {
        return tag
    }
    sequence main {
        stage s1 {
            acc str $= "initial"
            %tag_ch% -> acc
            %go_ch% -> echo(tag=acc) -> %echo_out%
            %hop_ch% >= 1 => s2
        }
        stage s2 {
            %back_ch% >= 1 => s1
        }
    }
    %start_cmd% => main)";

Sequence new_h() {
    return Sequence(
        SRC,
        {{"start_cmd", x::telem::UINT8_T},
         {"tag_ch", x::telem::STRING_T},
         {"go_ch", x::telem::UINT8_T},
         {"echo_out", x::telem::STRING_T},
         {"hop_ch", x::telem::UINT8_T},
         {"back_ch", x::telem::UINT8_T}}
    );
}

void push_tag(Sequence &h, const std::string &v) {
    h.push("tag_ch", x::telem::Series(v));
}
}

TEST(StatefulVariableBraceInputsTest, PassesTheStatefulVariablesLatestValueAtEachFire) {
    using namespace stateful_variable_brace_inputs;
    auto h = new_h();
    h.trigger("start_cmd");
    push_tag(h, "alpha");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("echo_out")), "alpha");
    push_tag(h, "beta");
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("echo_out")), "beta");
}

TEST(StatefulVariableBraceInputsTest, UsesTheDeclaredInitialBeforeAnyWrite) {
    using namespace stateful_variable_brace_inputs;
    auto h = new_h();
    h.trigger("start_cmd");
    h.trigger("go_ch");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("echo_out")), "initial");
}

TEST(StatefulVariableBraceInputsTest, FiresTheConsumerExactlyOncePerTrigger) {
    using namespace stateful_variable_brace_inputs;
    auto h = new_h();
    h.trigger("start_cmd");
    push_tag(h, "alpha");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("echo_out"), "alpha"), 1);
    for (int i = 0; i < 10; i++)
        h.advance(x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("echo_out"), "alpha"), 0);
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("echo_out"), "alpha"), 1);
}

TEST(StatefulVariableBraceInputsTest, RetainsTheWrittenValueAcrossAStageReEntry) {
    using namespace stateful_variable_brace_inputs;
    auto h = new_h();
    h.trigger("start_cmd");
    push_tag(h, "alpha");
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("echo_out")), "alpha");
    // Hop s1 -> s2 -> s1; a := variable would reset to "initial" here.
    h.trigger("hop_ch");
    h.trigger("back_ch");
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("echo_out")), "alpha");
}

namespace channel_brace_inputs {
Sequence new_h(const std::string &src) {
    return Sequence(
        src,
        {{"start_cmd", x::telem::UINT8_T},
         {"data_ch", x::telem::FLOAT32_T},
         {"reader_out", x::telem::FLOAT32_T},
         {"go_ch", x::telem::UINT8_T},
         {"sink_ch", x::telem::FLOAT32_T},
         {"data2_ch", x::telem::FLOAT32_T}}
    );
}

void push_data(Sequence &h, const float v) {
    h.push("data_ch", x::telem::Series(v));
}

void run(const std::string &src) {
    auto h = new_h(src);
    h.trigger("start_cmd");
    push_data(h, 1.5f);
    h.trigger("go_ch");
    auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("reader_out")), 1.5f);
    push_data(h, 2.5f);
    h.trigger("go_ch");
    out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("reader_out")), 2.5f);
}

void run_write(const std::string &src) {
    auto h = new_h(src);
    h.trigger("start_cmd");
    push_data(h, 1.5f);
    auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("sink_ch")), 1.5f);
    push_data(h, 2.5f);
    out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("sink_ch")), 2.5f);
}
}

TEST(ChannelBraceInputsTest, ReadsTheLatestChannelDataAtEachFire) {
    channel_brace_inputs::run(R"(
    func reader(channel chan f32) {n u8} f32 {
        return channel
    }
    sequence main {
        stage s1 {
            %go_ch% -> reader(channel=%data_ch%) -> %reader_out%
        }
    }
    %start_cmd% => main)");
}

TEST(ChannelBraceInputsTest, ReadsTheLatestDataThroughAChannelAlias) {
    channel_brace_inputs::run(R"(
    func reader(channel chan f32) {n u8} f32 {
        return channel
    }
    sequence main {
        a := %data_ch%
        stage s1 {
            %go_ch% -> reader(channel=a) -> %reader_out%
        }
    }
    %start_cmd% => main)");
}

TEST(ChannelBraceInputsTest, WritesEachValueToTheChannel) {
    channel_brace_inputs::run_write(R"(
    func writer(channel chan f32) {value f32} {
        channel = value
    }
    sequence main {
        stage s1 {
            %data_ch% -> writer(channel=%sink_ch%)
        }
    }
    %start_cmd% => main)");
}

TEST(ChannelBraceInputsTest, WritesEachValueThroughAChannelAlias) {
    channel_brace_inputs::run_write(R"(
    func writer(channel chan f32) {value f32} {
        channel = value
    }
    sequence main {
        w := %sink_ch%
        stage s1 {
            %data_ch% -> writer(channel=w)
        }
    }
    %start_cmd% => main)");
}

TEST(ChannelBraceInputsTest, WritesThroughTheDeclaredBindingThenTheReboundOne) {
    Sequence h(
        R"(
    func writer(channel chan f32) {value f32} {
        channel = value
    }
    sequence main {
        w := %sink_a%
        stage s1 {
            %data_ch% -> writer(channel=w)
            %hop_ch% >= 1 => s2
        }
        stage s2 {
            w = %sink_b%
            %data_ch% -> writer(channel=w)
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"data_ch", x::telem::FLOAT32_T},
         {"sink_a", x::telem::FLOAT32_T},
         {"sink_b", x::telem::FLOAT32_T},
         {"hop_ch", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    h.push("data_ch", x::telem::Series(1.5f));
    auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("sink_a")), 1.5f);
    h.trigger("hop_ch");
    h.push("data_ch", x::telem::Series(2.5f));
    out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("sink_b")), 2.5f);
}

TEST(ChannelBraceInputsTest, ReadsThroughTheReboundChannelNotTheDeclaredOne) {
    auto h = channel_brace_inputs::new_h(R"(
    func reader(channel chan f32) {n u8} f32 {
        return channel
    }
    sequence main {
        a := %data_ch%
        stage s1 {
            a = %data2_ch%
            %go_ch% -> reader(channel=a) -> %reader_out%
        }
    }
    %start_cmd% => main)");
    h.trigger("start_cmd");
    h.push("data2_ch", x::telem::Series(7.5f));
    h.trigger("go_ch");
    const auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("reader_out")), 7.5f);
}

TEST(TimerBraceInputsTest, AdoptsTheReassignedIntervalPeriodAtTheNextFire) {
    Sequence h(
        R"(
    sequence main {
        rate := i64 ns(100ms)
        stage s1 {
            interval(rate) -> %tick_ch%
            wait(1s) -> inline sequence {
                rate = i64 ns(2s)
            }
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"tick_ch", x::telem::UINT8_T}}
    );

    // Stage entry: the interval fires immediately.
    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_TRUE(out.contains(h.key("tick_ch")));
    // 100ms cadence while the declared period holds.
    h.advance(141 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_TRUE(out.contains(h.key("tick_ch")));
    h.advance(171 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("tick_ch")))
        << "30ms after the last fire must not tick at a 100ms period";
    // The 1s wait fires and reassigns rate to 2s; the interval also
    // ticks here, which the flush drains.
    h.advance(1101 * x::telem::MILLISECOND);
    static_cast<void>(h.flush());
    h.advance(1400 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("tick_ch")))
        << "the interval must adopt the reassigned 2s period";
    h.advance(3 * x::telem::SECOND);
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("tick_ch")));
    // 2s after the last fire: ticks again.
    h.advance(3200 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_TRUE(out.contains(h.key("tick_ch")));
}

TEST(TimerBraceInputsTest, FiresTheWaitEarlierWhenItsDurationIsShortenedMidWait) {
    Sequence h(
        R"(
    sequence main {
        hold := i64 ns(5s)
        stage s1 {
            wait(300ms) -> inline sequence {
                hold = i64 ns(1s)
            }
            wait(duration=hold) -> %done_ch%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"done_ch", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    // The 300ms wait fires and shortens hold to 1s.
    h.advance(400 * x::telem::MILLISECOND);
    auto out = h.flush();
    EXPECT_FALSE(out.contains(h.key("done_ch")));
    h.advance(700 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("done_ch")));
    // 1s after entry: fires under the shortened duration, not at 5s.
    h.advance(1100 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("done_ch")), 1);
}

TEST(TimerBraceInputsTest, HoldsTheWaitLongerWhenItsDurationIsLengthenedMidWait) {
    Sequence h(
        R"(
    sequence main {
        hold := i64 ns(500ms)
        stage s1 {
            wait(200ms) -> inline sequence {
                hold = i64 ns(3s)
            }
            wait(duration=hold) -> %done_ch%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"done_ch", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    // The 200ms wait fires and lengthens hold to 3s.
    h.advance(260 * x::telem::MILLISECOND);
    auto out = h.flush();
    EXPECT_FALSE(out.contains(h.key("done_ch")));
    // 600ms after entry: the declared 500ms has passed, but the live
    // duration is now 3s.
    h.advance(600 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("done_ch")))
        << "the wait must adopt the lengthened duration";
    h.advance(3100 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("done_ch")), 1);
}

// A triggered mid-chain variable read emits the variable's live value on
// each fire; the write itself never fires the chain.
TEST(MidChainVariableReadsTest, EmitsTheLiveStringValueAtEachIntervalFire) {
    Sequence h(
        R"(
    sequence main {
        text := "hello"
        stage s1 {
            interval(300ms) -> text -> %log_ch%
            wait(100ms) -> inline sequence {
                text = "goodbye"
            }
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"log_ch", x::telem::STRING_T}}
    );

    // Stage entry: the interval fires and the read emits the initial.
    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("log_ch")), "hello");
    // The wait fires and reassigns text; the write alone must not
    // re-fire the chain.
    h.advance(171 * x::telem::MILLISECOND);
    h.advance(172 * x::telem::MILLISECOND);
    h.advance(173 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("log_ch")))
        << "a variable write must not fire the reading chain";
    // Next interval fire: the read emits the reassigned value.
    h.advance(331 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("log_ch")), "goodbye");
    EXPECT_EQ(count_of(out, h.key("log_ch"), "hello"), 0)
        << "the stale initial must not be emitted after the write";
    // The reassigned value persists on later fires.
    h.advance(700 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("log_ch")), "goodbye");
}

TEST(MidChainVariableReadsTest, EmitsTheLiveNumericValueAtEachIntervalFire) {
    Sequence h(
        R"(
    sequence main {
        k u8 := 5
        stage s1 {
            interval(300ms) -> k -> %out_ch%
            wait(100ms) -> inline sequence {
                k = 9
            }
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out_ch", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_ch")), 5);
    h.advance(171 * x::telem::MILLISECOND);
    h.advance(172 * x::telem::MILLISECOND);
    h.advance(173 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("out_ch")))
        << "a variable write must not fire the reading chain";
    h.advance(331 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_ch")), 9);
}

TEST(
    MidChainVariableReadsTest,
    KeepsHeadReadsWriteDrivenWhileMidChainReadsStayTriggerDriven
) {
    Sequence h(
        R"(
    sequence main {
        k u8 := 5
        stage s1 {
            interval(10s) -> k -> %slow_out%
            k -> %live_out%
            wait(100ms) -> inline sequence {
                k = 9
            }
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"slow_out", x::telem::UINT8_T},
         {"live_out", x::telem::UINT8_T}}
    );

    // Entry: the interval fires once and reads the initial.
    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("slow_out")), 5);
    // The reassignment fires the head read but not the interval chain.
    h.advance(171 * x::telem::MILLISECOND);
    h.advance(172 * x::telem::MILLISECOND);
    h.advance(173 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("live_out")), 9)
        << "the head read must fire on the write";
    EXPECT_FALSE(out.contains(h.key("slow_out")))
        << "the write must not fire the interval chain";
    h.advance(500 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("slow_out")))
        << "a 10s interval must stay quiet at 500ms";
}

TEST(MidChainVariableReadsTest, EmitsTheLiveStatefulVariableValueAtEachIntervalFire) {
    Sequence h(
        R"(
    sequence main {
        k u8 $= 5
        stage s1 {
            interval(300ms) -> k -> %out_ch%
            wait(100ms) -> inline sequence {
                k = 9
            }
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out_ch", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_ch")), 5);
    h.advance(171 * x::telem::MILLISECOND);
    h.advance(172 * x::telem::MILLISECOND);
    h.advance(173 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_FALSE(out.contains(h.key("out_ch")))
        << "a variable write must not fire the reading chain";
    h.advance(331 * x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out_ch")), 9);
}

// A reactive read variable heads a chain; each source sample must fire
// the chain exactly once.
namespace reactive_read_chain_cadence {
const std::string SRC = R"(
    v := %src_ch% - f32(1)
    v -> "tick" -> %out_str%)";

Sequence new_h(const std::string &src) {
    return Sequence(
        src,
        {{"src_ch", x::telem::FLOAT32_T}, {"out_str", x::telem::STRING_T}}
    );
}
}

TEST(ReactiveReadChainCadenceTest, FiresOncePerSourceSample) {
    using namespace reactive_read_chain_cadence;
    auto h = new_h(SRC);
    h.push("src_ch", x::telem::Series(2.5f));
    auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 1)
        << "one sample must fire the chain exactly once";
    h.settle();
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 0)
        << "idle cycles must not re-fire the chain";
    h.push("src_ch", x::telem::Series(3.5f));
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 1)
        << "the next sample must fire the chain exactly once";
}

TEST(ReactiveReadChainCadenceTest, KeepsTheCadenceWhenAnUnrelatedTimerChainAddsCycles) {
    Sequence h(
        R"(
    v := %src_ch% - f32(1)
    v -> "tick" -> %out_str%
    interval(50ms) -> %beat_ch%)",
        {{"src_ch", x::telem::FLOAT32_T},
         {"out_str", x::telem::STRING_T},
         {"beat_ch", x::telem::UINT8_T}}
    );

    h.push("src_ch", x::telem::Series(2.5f));
    h.advance(60 * x::telem::MILLISECOND);
    h.advance(120 * x::telem::MILLISECOND);
    h.advance(180 * x::telem::MILLISECOND);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("beat_ch")), 1)
        << "the timer chain must be adding cycles";
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 1)
        << "timer cycles must not re-fire the reactive chain";
}

TEST(ReactiveReadChainCadenceTest, FiresOncePerDistinctSample) {
    using namespace reactive_read_chain_cadence;
    auto h = new_h(SRC);
    for (const float sample: {2.5f, 3.5f, 4.5f})
        h.push("src_ch", x::telem::Series(sample));
    const auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 3);
}

TEST(ReactiveReadChainCadenceTest, ReFiresOnARecomputedIdenticalValue) {
    using namespace reactive_read_chain_cadence;
    auto h = new_h(SRC);
    h.push("src_ch", x::telem::Series(2.5f));
    auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 1);
    h.push("src_ch", x::telem::Series(2.5f));
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 1)
        << "a fresh sample fires even when the value is unchanged";
}

TEST(ReactiveReadChainCadenceTest, FiresOncePerSampleWhenTheChainLivesInAStage) {
    Sequence h(
        R"(
    sequence main {
        v := %src_ch% - f32(1)
        stage s1 {
            v -> "tick" -> %out_str%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"src_ch", x::telem::FLOAT32_T},
         {"out_str", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    h.push("src_ch", x::telem::Series(2.5f));
    auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 1)
        << "one sample must fire the staged chain exactly once";
    h.settle();
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 0)
        << "idle cycles must not re-fire the staged chain";
    h.push("src_ch", x::telem::Series(3.5f));
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("out_str"), "tick"), 1);
}

// A line that names a top-level stage or sequence starts a copy of it.
namespace names {
/// @brief what one flush holds: the log in write order, and the alive_* channels that a
/// probe reached.
struct Phase {
    std::vector<std::string> log;
    std::vector<std::string> alive;

    bool operator==(const Phase &) const = default;

    friend std::ostream &operator<<(std::ostream &os, const Phase &p) {
        os << "{log: [";
        for (const auto &l: p.log)
            os << l << " ";
        os << "], alive: [";
        for (const auto &a: p.alive)
            os << a << " ";
        return os << "]}";
    }
};

const std::vector<std::string> INPUTS{"start", "a", "b", "probe"};
const std::vector<std::string> ALIVE{"alive_main", "alive_inner", "alive_flight"};

/// @brief drives one compiled source. write ingests 1 on each named input in one
/// cycle and settles, write_once runs a single cycle instead, and phase flushes what
/// the program wrote since the last flush.
class Program {
public:
    explicit Program(const std::string &source): h(source, specs()) {
        this->h.settle();
    }

    template<typename... Names>
    void write(const Names &...names) {
        this->ingest(names...);
        this->h.settle();
    }

    template<typename... Names>
    void write_once(const Names &...names) {
        this->ingest(names...);
        this->h.advance(x::telem::MILLISECOND);
    }

    Phase phase() {
        const auto out = this->h.flush();
        Phase p{.log = collect<std::string>(out, this->h.key("log"))};
        for (const auto &name: ALIVE)
            if (!collect<std::uint8_t>(out, this->h.key(name)).empty())
                p.alive.push_back(name);
        return p;
    }

private:
    static std::vector<testutil::ChannelSpec> specs() {
        std::vector<testutil::ChannelSpec> specs{{"log", x::telem::STRING_T}};
        for (const auto &name: INPUTS)
            specs.push_back({name, x::telem::UINT8_T});
        for (const auto &name: ALIVE)
            specs.push_back({name, x::telem::UINT8_T});
        return specs;
    }

    template<typename... Names>
    void ingest(const Names &...names) {
        (this->h.ingest(std::string(names), x::telem::Series(std::uint8_t(1))), ...);
    }

    Sequence h;
};

/// @brief one entry of a table of programs.
struct Case {
    std::string name;
    std::string source;
};

std::string case_name(const testing::TestParamInfo<Case> &info) {
    return info.param.name;
}

const std::string TWO_USES_OF_ABORT = R"(
    sequence main {
        stage armed {
            "main" -> %log%
            %a% == 1 => abort
            %b% == 1 => abort
        }
    }
    sequence abort {
        stage safed { "abort" -> %log% }
    }
    %start% == 1 => main)";
}

class NameLineTest : public testing::TestWithParam<std::string> {};

INSTANTIATE_TEST_SUITE_P(Names, NameLineTest, testing::Values("a", "b"));

/// @brief it should start a copy from each line that names the body.
TEST_P(NameLineTest, StartsACopyFromEachLineThatNamesTheBody) {
    using namespace names;
    Program p(TWO_USES_OF_ABORT);
    p.write("start");
    p.write(GetParam());
    EXPECT_EQ(p.phase(), (Phase{.log = {"main", "abort"}}));
}

/// @brief it should start a copy from a stage and from the top level.
TEST(NameTest, StartsACopyFromAStageAndFromTheTopLevel) {
    using namespace names;
    Program p(R"(
    sequence main {
        stage armed {
            "main" -> %log%
            %b% == 1 => abort
        }
    }
    sequence abort {
        stage safed { "abort" -> %log% }
    }
    %start% == 1 => main
    %a% == 1 => abort)");
    p.write("start");
    p.write("b");
    EXPECT_EQ(p.phase(), (Phase{.log = {"main", "abort"}}));
}

class TopLevelFlowTest : public testing::TestWithParam<std::string> {};

INSTANTIATE_TEST_SUITE_P(Names, TopLevelFlowTest, testing::Values("a", "b"));

/// @brief it should start a copy from each top-level flow.
TEST_P(TopLevelFlowTest, StartsACopyFromEachTopLevelFlow) {
    using namespace names;
    Program p(R"(
    sequence main {
        stage armed { "main" -> %log% }
    }
    %a% == 1 => main
    %b% == 1 => main)");
    p.write(GetParam());
    EXPECT_EQ(p.phase(), (Phase{.log = {"main"}}));
}

class SameCycleTest : public testing::TestWithParam<names::Case> {};

INSTANTIATE_TEST_SUITE_P(
    Names,
    SameCycleTest,
    testing::Values(
        names::Case{
            "two_lines_in_a_stage_of_a_sequence",
            R"(
    sequence main {
        stage armed {
            %a% == 1 => inline abort
            %b% == 1 => inline flight
        }
    }
    sequence abort { stage s { "abort" -> %log% } }
    sequence flight { stage f { "flight" -> %log% } }
    %start% == 1 => main)"
        },
        names::Case{
            "two_lines_in_a_top_level_stage",
            R"(
    stage armed {
        %a% == 1 => inline abort
        %b% == 1 => inline flight
    }
    sequence abort { stage s { "abort" -> %log% } }
    sequence flight { stage f { "flight" -> %log% } }
    %start% == 1 => armed)"
        }
    ),
    names::case_name
);

/// @brief it should start each body whose line is true in the same cycle.
TEST_P(SameCycleTest, StartsEachBodyWhoseLineIsTrueInTheSameCycle) {
    using namespace names;
    Program p(GetParam().source);
    p.write("start");
    p.write("a", "b");
    auto log = p.phase().log;
    std::ranges::sort(log);
    EXPECT_EQ(log, (std::vector<std::string>{"abort", "flight"}));
}

/// @brief it should not act on a losing transition after its stage restarts.
TEST(NameTest, DoesNotActOnALosingTransitionAfterItsStageRestarts) {
    using namespace names;
    Program p(R"(
    sequence main {
        stage s {
            "s" -> %log%
            %a% == 1 => s
            %b% == 1 => t
        }
        stage t { "t" -> %log% }
    }
    %start% == 1 => main)");
    p.write("start");
    p.write("a", "b");
    EXPECT_EQ(p.phase(), (Phase{.log = {"s", "s"}}));
}

/// @brief it should start a copy again while it runs.
TEST(NameTest, StartsACopyAgainWhileItRuns) {
    using namespace names;
    Program p(R"(
    sequence abort {
        stage s {
            "abort" -> %log%
            %probe% -> %alive_flight%
        }
    }
    %b% == 1 => abort)");
    p.write("b");
    p.write("b");
    EXPECT_EQ(p.phase(), (Phase{.log = {"abort", "abort"}}));
    p.write("probe");
    EXPECT_EQ(p.phase(), (Phase{.alive = {"alive_flight"}}));
}

class StartCycleTest : public testing::TestWithParam<names::Case> {};

INSTANTIATE_TEST_SUITE_P(
    Names,
    StartCycleTest,
    testing::Values(
        names::Case{
            "a_body_declared_after_the_flow",
            R"(
    sequence main {
        stage armed { %a% == 1 => flight }
    }
    sequence flight { stage f { "flight" -> %log% } }
    %start% == 1 => main)"
        },
        names::Case{
            "a_body_declared_before_the_flow",
            R"(
    sequence flight { stage f { "flight" -> %log% } }
    sequence main {
        stage armed { %a% == 1 => flight }
    }
    %start% == 1 => main)"
        }
    ),
    names::case_name
);

/// @brief it should start a copy in the cycle of the flow that starts it.
TEST_P(StartCycleTest, StartsACopyInTheCycleOfTheFlowThatStartsIt) {
    using namespace names;
    Program p(GetParam().source);
    p.write("start");
    EXPECT_EQ(p.phase(), Phase{});
    p.write_once("a");
    EXPECT_EQ(p.phase(), (Phase{.log = {"flight"}}));
}

/// @brief it should not run a triggered body of a stage that left and entered again.
TEST(NameTest, DoesNotRunATriggeredBodyOfAStageThatLeftAndEnteredAgain) {
    using namespace names;
    Program p(R"(
    sequence main {
        stage armed {
            "armed" -> %log%
            %b% == 1 => inline stage { %probe% -> %alive_inner% }
            %a% == 1 => next
        }
        stage hold { %start% == 1 => armed }
    }
    %start% == 1 => main)");
    p.write("start");
    p.write("b");
    p.write("a");
    p.write("start");
    EXPECT_EQ(p.phase(), (Phase{.log = {"armed", "armed"}}));
    p.write("probe");
    EXPECT_EQ(p.phase(), Phase{});
    p.write("b");
    p.write("probe");
    EXPECT_EQ(p.phase(), (Phase{.alive = {"alive_inner"}}));
}

// A one-shot entry drives a func whose output rebinds a variable;
// the loopback must not re-fire the chain.
TEST(VariableCaptureDispatchTest, ExecutesAOneShotCaptureChainExactlyOnce) {
    Sequence h(
        R"(
    func stamp(tag str) {n u8} str {
        return tag
    }
    sequence main {
        fp str := ""
        stage s1 {
            1 -> stamp(tag="parent") -> fp
            fp -> %fp_out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"fp_out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(count_of(out, h.key("fp_out"), "parent"), 1);
    // Settle passes and later cycles must not re-run the capture.
    for (int i = 0; i < 10; i++)
        h.advance(x::telem::MILLISECOND);
    out = h.flush();
    EXPECT_EQ(count_of(out, h.key("fp_out"), "parent"), 0);
}

/// @brief it should read a top-level computed variable in a stateful initializer.
TEST(
    ComputedStatefulInitializersTest,
    ReadsATopLevelComputedVariableInAStatefulInitializer
) {
    Sequence h(
        R"(
    x := 2 + 3
    sequence main {
        y i64 $= x + 1
        stage s1 {
            y -> %out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{6})
    );
}

/// @brief it should read a computed stateful's initial value in flow reads.
TEST(ComputedStatefulInitializersTest, ReadsAComputedStatefulsInitialValueInFlowReads) {
    Sequence h(
        R"(
    sequence main {
        x u8 $= 2 + 3
        stage s1 {
            x -> %out%
            x * 2 -> %out2%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"out2", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 5);
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out2")), 10);
}

/// @brief it should interpolate a computed stateful's initial value.
TEST(ComputedStatefulInitializersTest, InterpolatesAComputedStatefulsInitialValue) {
    Sequence h(
        R"(
    sequence main {
        x u8 $= 2 + 3
        stage s1 {
            f"x: {x}" -> %out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out")), "x: 5");
}

/// @brief it should persist a written computed stateful across stage re-entries.
TEST(
    ComputedStatefulInitializersTest,
    PersistsAWrittenComputedStatefulAcrossStageReEntries
) {
    Sequence h(
        R"(
    sequence main {
        x u8 $= 2 + 3
        stage s1 {
            x = x + 1
            x -> %out%
            %go2% => next
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 6);
    h.trigger("go2");
    h.trigger("go1");
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 7);
}

/// @brief it should keep a computed stateful's first value across stage re-entries.
TEST(
    ComputedStatefulInitializersTest,
    KeepsAComputedStatefulsFirstValueAcrossStageReEntries
) {
    Sequence h(
        R"(
    import time
    sequence main {
        start $= time.now()
        stage s1 {
            %rd% -> start + 0 -> %out%
            %go2% => next
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"rd", x::telem::UINT8_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T},
         {"out", x::telem::INT64_T}}
    );

    h.advance(10 * x::telem::MILLISECOND);
    const auto before_entry = h.now().nanoseconds();
    h.trigger("start_cmd");
    h.trigger("rd");
    const auto first = collect<std::int64_t>(h.flush(), h.key("out"));
    ASSERT_EQ(first.size(), 1u);
    EXPECT_GT(first[0], before_entry)
        << "the initializer runs on the first entry, not at program start";
    h.trigger("go2");
    h.trigger("go1");
    h.trigger("rd");
    EXPECT_EQ(collect<std::int64_t>(h.flush(), h.key("out")), first)
        << "re-entry must keep the first value";
}

/// @brief it should read a variable declared before it in a stateful initializer.
TEST(
    ComputedStatefulInitializersTest,
    ReadsAVariableDeclaredBeforeItInAStatefulInitializer
) {
    Sequence h(
        R"(
    sequence main {
        x := 2 + 3
        y $= x + 1
        stage s1 {
            y -> %out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{6})
    );
}

/// @brief it should read a sequence variable in a stage stateful initializer.
TEST(
    ComputedStatefulInitializersTest,
    ReadsASequenceVariableInAStageStatefulInitializer
) {
    Sequence h(
        R"(
    sequence main {
        x := 2 + 3
        stage s1 {
            y $= x + 1
            y -> %out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{6})
    );
}

/// @brief it should keep a written stage stateful across stage re-entries.
TEST(ComputedStatefulInitializersTest, KeepsAWrittenStageStatefulAcrossStageReEntries) {
    Sequence h(
        R"(
    sequence main {
        x := 2 + 3
        stage s1 {
            y $= x + 1
            y = y + 1
            y -> %out%
            %go2% => next
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::INT64_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{6, 7})
    ) << "the reader sees the initial value, then the write";
    h.trigger("go2");
    h.trigger("go1");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{8})
    ) << "re-entry must keep the written value, not re-run the initializer";
}

/// @brief it should read a sequence stateful in a stage stateful initializer.
TEST(
    ComputedStatefulInitializersTest,
    ReadsASequenceStatefulInAStageStatefulInitializer
) {
    Sequence h(
        R"(
    sequence main {
        x $= 2 + 3
        stage s1 {
            y $= x + 1
            y -> %out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{6})
    );
}

/// @brief it should read a computed bool stateful's initial value in flow reads.
TEST(
    ComputedStatefulInitializersTest,
    ReadsAComputedBoolStatefulsInitialValueInFlowReads
) {
    Sequence h(
        R"(
    sequence main {
        x bool $= 1 > 0
        stage s1 {
            x -> %out%
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::BOOLEAN_T}}
    );

    h.trigger("start_cmd");
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 1);
}

/// @brief it should persist a toggled computed bool stateful across stage re-entries.
TEST(
    ComputedStatefulInitializersTest,
    PersistsAToggledComputedBoolStatefulAcrossStageReEntries
) {
    Sequence h(
        R"(
    sequence main {
        x bool $= 1 < 0
        stage s1 {
            x = not(x)
            x -> %out%
            %go2% => s2
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::BOOLEAN_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 1);
    h.trigger("go2");
    h.trigger("go1");
    out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("out")), 0);
}

/// @brief it should persist an assigned computed stateful across nested sequence
/// re-entries.
TEST(
    ComputedStatefulInitializersTest,
    PersistsAnAssignedComputedStatefulAcrossNestedSequenceReEntries
) {
    Sequence h(
        R"(
    import time
    sequence main {
        sequence s1 {
            counter $= 2 + 3
            counter = counter + 1
            str(counter) => %log%
        }
        stage s2 {
            time.wait(100ms) => s1
        }
    }
    1 => main)",
        {{"log", x::telem::STRING_T}}
    );

    scope_entry_variable_reset::loop(h);
    const auto out = h.flush();
    EXPECT_EQ(
        collect<std::string>(out, h.key("log")),
        (std::vector<std::string>{"6", "7", "8", "9"})
    );
}

/// @brief it should persist an assigned computed stamp across nested sequence
/// re-entries.
TEST(
    ComputedStatefulInitializersTest,
    PersistsAnAssignedComputedStampAcrossNestedSequenceReEntries
) {
    Sequence h(
        R"(
    import time
    sequence main {
        sequence s1 {
            stamp $= time.now()
            stamp = stamp + 1
            f"{stamp}" => %log%
        }
        stage s2 {
            time.wait(100ms) => s1
        }
    }
    1 => main)",
        {{"log", x::telem::STRING_T}}
    );

    scope_entry_variable_reset::loop(h);
    const auto got = collect<std::string>(h.flush(), h.key("log"));
    ASSERT_EQ(got.size(), 4u);
    const auto first = std::stoll(got[0]);
    EXPECT_GT(first, 0);
    for (size_t i = 0; i < got.size(); i++)
        EXPECT_EQ(got[i], std::to_string(first + static_cast<long long>(i)))
            << "each entry must continue from the last assigned stamp";
}

/// @brief it should pass the trigger-time stamp to a function input.
TEST(ComputedCallInputsTest, PassesTheTriggerTimeStampToAFunctionInput) {
    Sequence h(
        R"(
    import time
    func f(t i64 ns) {n u8} i64 ns {
        return t
    }
    %trig% -> f(time.now()) -> %out%)",
        {{"trig", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.advance(x::telem::MILLISECOND);
    const auto started_at = h.now().nanoseconds();
    h.trigger("trig");
    const auto first = collect<std::int64_t>(h.flush(), h.key("out"));
    ASSERT_EQ(first.size(), 1u);
    EXPECT_GT(first[0], started_at)
        << "the input must be computed when the trigger fires, not at start";
    h.trigger("trig");
    const auto second = collect<std::int64_t>(h.flush(), h.key("out"));
    ASSERT_EQ(second.size(), 1u);
    EXPECT_GT(second[0], first[0]);
}

/// @brief it should sample a computed variable inside a function input.
TEST(ComputedCallInputsTest, SamplesAComputedVariableInsideAFunctionInput) {
    Sequence h(
        R"(
    func f(v i64) {n u8} i64 {
        return v
    }
    x := 1 + 2
    %trig% -> f(x * 2) -> %out%)",
        {{"trig", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("trig");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{6})
    );
}

/// @brief it should pass a bare call result to a function input.
TEST(ComputedCallInputsTest, PassesABareCallResultToAFunctionInput) {
    Sequence h(
        R"(
    func one() i64 {
        return 1
    }
    func f(v i64) {n u8} i64 {
        return v
    }
    %trig% -> f(one()) -> %out%)",
        {{"trig", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("trig");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{1})
    );
}

/// @brief it should trigger an untriggered call from its computed input.
TEST(ComputedCallInputsTest, TriggersAnUntriggeredCallFromItsComputedInput) {
    Sequence h(
        R"(
    func f(v i64) {} i64 {
        return v
    }
    f(%count% * 2) -> %out%)",
        {{"count", x::telem::INT64_T}, {"out", x::telem::INT64_T}}
    );

    h.advance(x::telem::MILLISECOND);
    EXPECT_TRUE(collect<std::int64_t>(h.flush(), h.key("out")).empty())
        << "no sample yet, no call";
    h.ingest("count", x::telem::Series(std::int64_t(5)));
    h.settle();
    h.ingest("count", x::telem::Series(std::int64_t(7)));
    h.settle();
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{10, 14})
    );
}

/// @brief it should keep a triggered call on its trigger alone.
TEST(ComputedCallInputsTest, KeepsATriggeredCallOnItsTriggerAlone) {
    Sequence h(
        R"(
    func f(v i64) {n u8} i64 {
        return v
    }
    %trig% -> f(%count% * 2) -> %out%)",
        {{"trig", x::telem::UINT8_T},
         {"count", x::telem::INT64_T},
         {"out", x::telem::INT64_T}}
    );

    h.ingest("count", x::telem::Series(std::int64_t(5)));
    h.settle();
    EXPECT_TRUE(collect<std::int64_t>(h.flush(), h.key("out")).empty())
        << "count alone must not fire f";
    h.trigger("trig");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{10})
    );
}

/// @brief it should advance past a bare call step with a computed input.
TEST(ComputedCallInputsTest, AdvancesPastABareCallStepWithAComputedInput) {
    Sequence h(
        R"(
    import time
    func f(t i64 ns) {} i64 ns {
        return t
    }
    sequence main {
        f(time.now())
        7 -> %out%
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{7})
    );
}

/// @brief it should pass a computed input to a routed call.
TEST(ComputedCallInputsTest, PassesAComputedInputToARoutedCall) {
    Sequence h(
        R"(
    import time
    func f(t i64 ns) {} i64 ns {
        return t
    }
    %flag% -> select() -> {
        true: f(time.now()) -> %out%
    })",
        {{"flag", x::telem::BOOLEAN_T}, {"out", x::telem::INT64_T}}
    );

    h.advance(x::telem::MILLISECOND);
    const auto started_at = h.now().nanoseconds();
    h.push("flag", x::telem::Series(true));
    const auto got = collect<std::int64_t>(h.flush(), h.key("out"));
    ASSERT_EQ(got.size(), 1u);
    EXPECT_GT(got[0], started_at);
}

// A computed STL input is read live on each fire, not once at node creation.
namespace computed_stl_inputs {
std::vector<std::int64_t>
ingest_each(Sequence &h, const std::vector<std::int64_t> &values) {
    std::vector<std::int64_t> got;
    for (const auto v: values) {
        h.ingest("raw", x::telem::Series(v));
        h.settle();
        const auto part = collect<std::int64_t>(h.flush(), h.key("out"));
        got.insert(got.end(), part.begin(), part.end());
    }
    return got;
}

void expect_wait_of_20ms(Sequence &h) {
    h.advance(x::telem::MILLISECOND);
    h.advance(12 * x::telem::MILLISECOND);
    EXPECT_TRUE(collect<std::string>(h.flush(), h.key("log")).empty())
        << "13 ms is short of 20 ms";
    h.advance(30 * x::telem::MILLISECOND);
    h.advance(30 * x::telem::MILLISECOND);
    EXPECT_EQ(
        collect<std::string>(h.flush(), h.key("log")),
        (std::vector<std::string>{"done"})
    );
}
}

/// @brief it should apply a computed count to a window average.
TEST(ComputedSTLInputsTest, AppliesAComputedCountToAWindowAverage) {
    using namespace computed_stl_inputs;
    Sequence h(
        R"(
    import math
    %raw% -> math.avg(count=1 + 1) -> %out%)",
        {{"raw", x::telem::INT64_T}, {"out", x::telem::INT64_T}}
    );
    EXPECT_EQ(ingest_each(h, {2, 4, 6, 8}), (std::vector<std::int64_t>{2, 3, 6, 7}));
}

/// @brief it should apply a computed count to a window min.
TEST(ComputedSTLInputsTest, AppliesAComputedCountToAWindowMin) {
    using namespace computed_stl_inputs;
    Sequence h(
        R"(
    import math
    %raw% -> math.min(count=1 + 1) -> %out%)",
        {{"raw", x::telem::INT64_T}, {"out", x::telem::INT64_T}}
    );
    EXPECT_EQ(ingest_each(h, {5, 3, 4, 1}), (std::vector<std::int64_t>{5, 3, 4, 1}));
}

/// @brief it should wait for a computed duration.
TEST(ComputedSTLInputsTest, WaitsForAComputedDuration) {
    using namespace computed_stl_inputs;
    Sequence h(
        R"(
    import time
    sequence main {
        sequence pause {
            time.wait(duration=10ms + 10ms)
        }
        "done" -> %log%
    }
    1 => main)",
        {{"log", x::telem::STRING_T}}
    );
    expect_wait_of_20ms(h);
}

/// @brief it should wait for a duration held in a computed variable.
TEST(ComputedSTLInputsTest, WaitsForADurationHeldInAComputedVariable) {
    using namespace computed_stl_inputs;
    Sequence h(
        R"(
    import time
    d := i64 ns(10ms * 2)
    sequence main {
        sequence pause {
            time.wait(duration=d)
        }
        "done" -> %log%
    }
    1 => main)",
        {{"log", x::telem::STRING_T}}
    );
    expect_wait_of_20ms(h);
}

/// @brief it should fire an interval at a computed period.
TEST(ComputedSTLInputsTest, FiresAnIntervalAtAComputedPeriod) {
    Sequence h(
        R"(
    import time
    stage main {
        x u8 := 3
        time.interval(period=10ms + 10ms) -> f"v={x}" -> %log%
    }
    1 -> main)",
        {{"log", x::telem::STRING_T}}
    );
    for (auto elapsed = x::telem::TimeSpan(0); elapsed <= 50 * x::telem::MILLISECOND;
         elapsed += 5 * x::telem::MILLISECOND)
        h.advance(elapsed);
    EXPECT_EQ(count_of(h.flush(), h.key("log"), "v=3"), 3)
        << "fires at 0, 20, and 40 ms";
}

/// @brief it should follow a channel read through a later-declared function.
TEST(LateReactiveLocalsTest, FollowsAChannelReadThroughALaterDeclaredFunction) {
    Sequence h(
        R"(
    x := rd() + 1
    x -> %out%
    func rd() i64 {
        return %raw% * 2
    })",
        {{"raw", x::telem::INT64_T}, {"out", x::telem::INT64_T}}
    );

    h.ingest("raw", x::telem::Series(std::int64_t(1)));
    h.settle();
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{3})
    );
    for (int i = 0; i < 5; i++)
        h.advance(x::telem::MILLISECOND);
    EXPECT_TRUE(collect<std::int64_t>(h.flush(), h.key("out")).empty())
        << "no new data, no new write";
    h.ingest("raw", x::telem::Series(std::int64_t(2)));
    h.settle();
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{5})
    );
}

/// @brief it should derive a reactive local from another without an entry value.
TEST(LateReactiveLocalsTest, DerivesAReactiveLocalFromAnotherWithoutAnEntryValue) {
    Sequence h(
        R"(
    s := %raw% * 2
    z := s + 1
    z -> %out%)",
        {{"raw", x::telem::INT64_T}, {"out", x::telem::INT64_T}}
    );

    h.advance(x::telem::MILLISECOND);
    EXPECT_TRUE(collect<std::int64_t>(h.flush(), h.key("out")).empty())
        << "no sample yet, no write";
    h.ingest("raw", x::telem::Series(std::int64_t(1)));
    h.settle();
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{3})
    );
}

/// @brief it should compute a top-level variable at program start.
TEST(ComputedInitializersTest, ComputesATopLevelVariableAtProgramStart) {
    Sequence h(
        R"(
    import time
    start := time.now()
    %trig% -> f"{start}" -> %out%)",
        {{"trig", x::telem::UINT8_T}, {"out", x::telem::STRING_T}}
    );

    h.advance(x::telem::MILLISECOND);
    const auto started_at = std::to_string(h.now().nanoseconds());
    h.advance(x::telem::MILLISECOND);
    h.trigger("trig");
    const auto out = h.flush();
    EXPECT_EQ(
        collect<std::string>(out, h.key("out")),
        (std::vector<std::string>{started_at})
    );
}

/// @brief it should read a computed constant expression as a literal.
TEST(ComputedInitializersTest, ReadsAComputedConstantExpressionAsALiteral) {
    Sequence h(
        R"(
    x := 1 + 2
    %trig% -> f"{x}" -> %out_str%
    %trig% -> x * 2 -> %out%)",
        {{"trig", x::telem::UINT8_T},
         {"out_str", x::telem::STRING_T},
         {"out", x::telem::INT64_T}}
    );

    h.trigger("trig");
    const auto out = h.flush();
    EXPECT_EQ(last<std::string>(out, h.key("out_str")), "3");
    EXPECT_EQ(collect<std::int64_t>(out, h.key("out")), (std::vector<std::int64_t>{6}));
}

/// @brief it should compute a top-level variable from a bare call.
TEST(ComputedInitializersTest, ComputesATopLevelVariableFromABareCall) {
    Sequence h(
        R"(
    func one() i64 {
        return 1
    }
    x := one()
    %trig% -> x * 2 -> %out%)",
        {{"trig", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("trig");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{2})
    );
}

/// @brief it should compute a top-level variable from a builtin call.
TEST(ComputedInitializersTest, ComputesATopLevelVariableFromABuiltinCall) {
    Sequence h(
        R"(
    n := len("abc")
    %trig% -> n * 2 -> %out%)",
        {{"trig", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("trig");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{6})
    );
}

/// @brief it should compute a sequence variable once per entry.
TEST(ComputedInitializersTest, ComputesASequenceVariableOncePerEntry) {
    Sequence h(
        R"(
    import time
    sequence main {
        sequence s1 {
            k := time.now()
            k -> %out%
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T},
         {"out", x::telem::INT64_T}}
    );

    h.trigger("start_cmd");
    const auto first = collect<std::int64_t>(h.flush(), h.key("out"));
    ASSERT_EQ(first.size(), 1u) << "entry must fire the initializer once";
    EXPECT_GT(first[0], 0);
    h.advance(10 * x::telem::MILLISECOND);
    EXPECT_TRUE(collect<std::int64_t>(h.flush(), h.key("out")).empty())
        << "idle cycles must not re-fire the initializer";
    h.trigger("go1");
    const auto second = collect<std::int64_t>(h.flush(), h.key("out"));
    ASSERT_EQ(second.size(), 1u);
    EXPECT_GT(second[0], first[0]) << "re-entry must recompute the initializer";
}

/// @brief it should compute a stage variable once per entry.
TEST(ComputedInitializersTest, ComputesAStageVariableOncePerEntry) {
    Sequence h(
        R"(
    import time
    sequence main {
        stage s1 {
            k := time.now()
            k -> %out%
            %go2% => next
        }
        stage s2 {
            %go1% => s1
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"out", x::telem::INT64_T},
         {"go2", x::telem::UINT8_T},
         {"go1", x::telem::UINT8_T}}
    );

    h.trigger("start_cmd");
    const auto first = collect<std::int64_t>(h.flush(), h.key("out"));
    ASSERT_EQ(first.size(), 1u) << "entry must fire the initializer once";
    h.trigger("go2");
    h.trigger("go1");
    const auto second = collect<std::int64_t>(h.flush(), h.key("out"));
    ASSERT_EQ(second.size(), 1u);
    EXPECT_GT(second[0], first[0]) << "re-entry must recompute the initializer";
}

/// @brief it should sample a computed variable in a later initializer.
TEST(ComputedInitializersTest, SamplesAComputedVariableInALaterInitializer) {
    Sequence h(
        R"(
    sequence main {
        x := 1 + 2
        y := x + 1
        y -> %out%
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{4})
    );
}

/// @brief it should copy a computed variable into a later declaration.
TEST(ComputedInitializersTest, CopiesAComputedVariableIntoALaterDeclaration) {
    Sequence h(
        R"(
    sequence main {
        x := 1 + 2
        y := x
        y -> %out%
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{3})
    );
}

/// @brief it should let a reassignment replace a computed initializer.
TEST(ComputedInitializersTest, LetsAReassignmentReplaceAComputedInitializer) {
    Sequence h(
        R"(
    sequence main {
        x := 1 + 2
        x = 10
        x -> %out%
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T}, {"out", x::telem::INT64_T}}
    );

    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::int64_t>(h.flush(), h.key("out")),
        (std::vector<std::int64_t>{10})
    );
}

// A stage sees only samples taken after it was entered. A batch sampled before entry
// but delivered after it must not reach the stage.
namespace stage_entry_samples {
const std::string SRC = R"(
    sequence main {
        stage a {
            %go_cmd% == 1 => next
        }
        stage b {
            %pt% -> %pt_seen%
        }
    }
    %start_cmd% == 1 => main)";

Sequence new_h() {
    return Sequence(
        SRC,
        {{"start_cmd", x::telem::UINT8_T},
         {"go_cmd", x::telem::UINT8_T},
         {"pt_idx", x::telem::TIMESTAMP_T, "", true},
         {"pt", x::telem::FLOAT32_T, "pt_idx"},
         {"pt_seen", x::telem::FLOAT32_T}}
    );
}

void ingest_pt(
    Sequence &h,
    const std::vector<x::telem::TimeStamp> &stamps,
    const std::vector<float> &values
) {
    h.ingest_indexed(
        "pt_idx",
        x::telem::Series(stamps),
        "pt",
        x::telem::Series(values, x::telem::FLOAT32_T)
    );
    h.settle();
}
}

TEST(StageEntrySamplesTest, DropsABatchTakenEntirelyBeforeEntry) {
    using namespace stage_entry_samples;
    auto h = new_h();
    h.trigger("start_cmd");
    const auto pre = h.now();
    h.trigger("go_cmd");
    ingest_pt(
        h,
        {pre - 36 * x::telem::MILLISECOND,
         pre - 25 * x::telem::MILLISECOND,
         pre - 14 * x::telem::MILLISECOND},
        {289.6f, 289.6f, 289.6f}
    );
    EXPECT_TRUE(collect<float>(h.flush(), h.key("pt_seen")).empty());
}

TEST(StageEntrySamplesTest, EmitsOnlyTheSamplesTakenAtOrAfterEntry) {
    using namespace stage_entry_samples;
    auto h = new_h();
    h.trigger("start_cmd");
    const auto pre = h.now();
    h.trigger("go_cmd");
    const auto post = h.now();
    ingest_pt(
        h,
        {pre - 10 * x::telem::MILLISECOND, pre, post, post + x::telem::MILLISECOND},
        {1.0f, 2.0f, 3.0f, 4.0f}
    );
    EXPECT_EQ(
        collect<float>(h.flush(), h.key("pt_seen")),
        (std::vector<float>{3.0f, 4.0f})
    );
}

// Each direct call of a sequence or stage with parameters is its own instance.
namespace parameters {
const std::string FILL = R"(
    sequence fill(limit f32, valve chan u8) {
        stage open {
            1 -> valve
            %tank% > limit => next
        }
        stage close {
            0 -> valve
        }
    })";

Sequence new_h(const std::string &source) {
    return Sequence(
        source,
        {{"start_a", x::telem::UINT8_T},
         {"start_b", x::telem::UINT8_T},
         {"tank", x::telem::FLOAT32_T},
         {"gate", x::telem::UINT8_T},
         {"valve_a", x::telem::UINT8_T},
         {"valve_b", x::telem::UINT8_T},
         {"out_a", x::telem::FLOAT32_T},
         {"out_b", x::telem::FLOAT32_T},
         {"log", x::telem::STRING_T},
         {"override", x::telem::FLOAT32_T}}
    );
}

void level(Sequence &h, const float value) {
    h.push("tank", x::telem::Series(value));
}

/// @brief reports whether a flushed frame holds a write to the named valve.
bool written(const Sequence &h, const x::telem::Frame &fr, const std::string &valve) {
    return !collect<std::uint8_t>(fr, h.key(valve)).empty();
}

/// @brief a stage or a sequence, with the text that uses it.
struct Form {
    std::string name;
    std::string declaration;
    std::string use;
};

/// @brief returns text with each limit replaced by 10.
std::string literal(std::string text) {
    for (auto at = text.find("limit"); at != std::string::npos;
         at = text.find("limit", at))
        text.replace(at, 5, "10");
    return text;
}

/// @brief returns items as each kind of stage or sequence, where limit is 10.
std::vector<Form> forms(const std::string &keyword, const std::string &items) {
    const std::string body = " {\n" + items + "\n}";
    return {
        {"a " + keyword, keyword + " watch" + literal(body), "watch"},
        {"a " + keyword + " with parameters",
         keyword + " watch(limit f32)" + body,
         "watch(10)"},
        {"an anonymous " + keyword, "", keyword + literal(body)},
    };
}

/// @brief returns items as each kind of stage, and of sequence with one stage.
std::vector<Form> both(const std::string &items) {
    auto out = forms("stage", items);
    const auto sequences = forms("sequence", "stage run {\n" + items + "\n}");
    out.insert(out.end(), sequences.begin(), sequences.end());
    return out;
}

/// @brief returns each form as an inline copy.
std::vector<Form> uses(std::vector<Form> forms) {
    for (auto &f: forms)
        f.use = "inline " + f.use;
    return forms;
}

/// @brief returns each form with each way to start an inline copy.
std::vector<Form> starts(const std::vector<Form> &forms) {
    std::vector<Form> out;
    for (const auto &f: uses(forms)) {
        out.push_back({f.name + " with no trigger", f.declaration, f.use});
        out.push_back({f.name + " on true", f.declaration, "true => " + f.use});
        out.push_back(
            {f.name + " on a trigger", f.declaration, "%gate% == 1 => " + f.use}
        );
    }
    return out;
}

/// @brief returns a main that names each named form, as a stage and as a sequence.
std::vector<Form> exits(const std::vector<Form> &forms) {
    std::vector<Form> out;
    for (const auto &f: forms) {
        if (f.declaration.empty()) continue;
        const std::string lines = "%tank% -> %out_b%\n%gate% == 1 => " + f.use;
        out.push_back(
            {f.name + " from a stage", f.declaration, "stage main {\n" + lines + "\n}"}
        );
        out.push_back(
            {f.name + " from a sequence",
             f.declaration,
             "sequence main {\nstage run {\n" + lines + "\n}\n}"}
        );
    }
    return out;
}

/// @brief a main and an abort that name each other.
const std::string LOOP = R"(
    sequence main {
        stage press {
            1 -> %valve_a%
            %gate% == 1 => abort
        }
    }
    stage abort {
        0 -> %valve_a%
        %start_b% == 1 => main
    }
    %start_a% == 1 => main)";

/// @brief a body that writes tank plus 10 to out_a.
const std::string WATCH = "%tank% + limit -> %out_a%";

/// @brief runs line in a stage, then leaves the stage on start_b.
void stops(const Form &form, const std::string &line) {
    SCOPED_TRACE(form.name);
    auto h = new_h(
        form.declaration + R"(
    sequence outer {
        stage main {
            )" +
        line + R"(
            %start_b% == 1 => next
        }
        stage after {
            1 -> %valve_b%
        }
    }
    %start_a% == 1 => outer)"
    );
    h.trigger("start_a");
    h.trigger("gate");
    level(h, 5);
    EXPECT_EQ(last<float>(h.flush(), h.key("out_a")), 15.0f);

    h.trigger("start_b");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_b")), 1);

    level(h, 5);
    EXPECT_TRUE(collect<float>(h.flush(), h.key("out_a")).empty());
}

const std::string SET_220 = R"(
        control.set_authority(value=220, channel=valve)
        1 -> valve)";

/// @brief returns take declared as a stage and as a sequence of one stage.
std::vector<std::string> bodies(const std::string &params, const std::string &body) {
    return {
        "import control\nstage take(" + params + ") {" + body + "\n}\n",
        "import control\nsequence take(" + params + ") {\nstage run {" + body +
            "\n}\n}\n",
    };
}

/// @brief what two calls wrote to out_a and out_b before and after the gate.
struct Reassigned {
    std::vector<float> before;
    std::vector<float> after;
};

/// @brief runs two calls of a body that reassigns a variable.
Reassigned reassigned(const std::string &source) {
    auto h = new_h(source);
    h.trigger("start_a");
    h.trigger("start_b");
    level(h, 10);
    const auto first = h.flush();
    Reassigned r;
    r.before = {last<float>(first, h.key("out_a")), last<float>(first, h.key("out_b"))};
    h.trigger("gate");
    (void) h.flush();
    level(h, 20);
    const auto second = h.flush();
    r.after = {
        last<float>(second, h.key("out_a")),
        last<float>(second, h.key("out_b"))
    };
    return r;
}

/// @brief checks that a call holds valve_a for a wait of two seconds, then opens it.
void expect_two_second_wait(const std::string &source) {
    auto h = new_h("import time\n" + source);
    h.trigger("start_a");
    h.advance(x::telem::SECOND);
    EXPECT_FALSE(written(h, h.flush(), "valve_a"));
    h.advance(2500 * x::telem::MILLISECOND);
    h.advance(2600 * x::telem::MILLISECOND);
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);
}

/// @brief an authority change that a spec expects, with no channel for all channels.
struct Change {
    std::uint8_t authority;
    std::optional<std::string> channel;
};

/// @brief triggers the named channel and checks the authority changes that follow.
void expect_changes(
    Sequence &h,
    const std::string &trigger,
    const std::vector<Change> &expected
) {
    using Pair = std::pair<int, std::optional<types::ChannelKey>>;
    h.trigger(trigger);
    std::vector<Pair> got, want;
    for (const auto &c: h.flush_authority())
        got.emplace_back(c.authority, c.channel_key);
    for (const auto &c: expected) {
        std::optional<types::ChannelKey> key;
        if (c.channel.has_value()) key = h.key(*c.channel);
        want.emplace_back(c.authority, key);
    }
    std::ranges::sort(got);
    std::ranges::sort(want);
    EXPECT_EQ(got, want) << "after " << trigger;
}
}

/// @brief it should run each call as its own instance.
TEST(ParametersTest, RunsEachCallAsItsOwnInstance) {
    using namespace parameters;
    auto h = new_h(FILL + R"(
    %start_a% == 1 => fill(10, %valve_a%)
    %start_b% == 1 => fill(20, %valve_b%))");
    h.trigger("start_a");
    const auto first = h.flush();
    EXPECT_EQ(last<std::uint8_t>(first, h.key("valve_a")), 1);
    EXPECT_FALSE(written(h, first, "valve_b"));

    h.trigger("start_b");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_b")), 1);

    level(h, 15);
    const auto low = h.flush();
    EXPECT_EQ(last<std::uint8_t>(low, h.key("valve_a")), 0);
    EXPECT_FALSE(written(h, low, "valve_b"));

    level(h, 25);
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_b")), 0);
}

/// @brief it should take arguments by name and a default.
TEST(ParametersTest, TakesArgumentsByNameAndADefault) {
    using namespace parameters;
    auto h = new_h(R"(
    sequence set(out chan f32, value f32 = 7.5) {
        stage write {
            value -> out
        }
    }
    %start_a% == 1 => set(out=%out_a%)
    %start_b% == 1 => set(value=-2.5, out=%out_b%))");
    h.trigger("start_a");
    h.trigger("start_b");
    const auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("out_a")), 7.5f);
    EXPECT_FLOAT_EQ(last<float>(out, h.key("out_b")), -2.5f);
}

/// @brief it should give each instance its own variables.
TEST(ParametersTest, GivesEachInstanceItsOwnVariables) {
    using namespace parameters;
    auto h = new_h(R"(
    sequence fill(limit f32, valve chan u8) {
        high := limit * 2
        stage open {
            1 -> valve
            %tank% > high => next
        }
        stage close {
            0 -> valve
        }
    }
    %start_a% == 1 => fill(10, %valve_a%)
    %start_b% == 1 => fill(20, %valve_b%))");
    h.trigger("start_a");
    h.trigger("start_b");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_b")), 1);

    level(h, 25);
    const auto low = h.flush();
    EXPECT_EQ(last<std::uint8_t>(low, h.key("valve_a")), 0);
    EXPECT_FALSE(written(h, low, "valve_b"));

    level(h, 45);
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_b")), 0);
}

/// @brief it should run a top-level stage with parameters.
TEST(ParametersTest, RunsATopLevelStageWithParameters) {
    using namespace parameters;
    auto h = new_h(R"(
    stage hold(valve chan u8) {
        1 -> valve
    }
    %start_a% == 1 => hold(%valve_a%)
    %start_b% == 1 => hold(%valve_b%))");
    h.trigger("start_b");
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("valve_b")), 1);
    EXPECT_FALSE(written(h, out, "valve_a"));
}

/// @brief it should set authority on the channel of each instance.
TEST(ParametersTest, SetsAuthorityOnTheChannelOfEachInstance) {
    using namespace parameters;
    for (const auto &take: bodies("valve chan u8", SET_220)) {
        auto h = new_h(take + R"(
        %start_a% == 1 => take(%valve_a%)
        %start_b% == 1 => take(%valve_b%))");
        expect_changes(h, "start_b", {{220, "valve_b"}});
        expect_changes(h, "start_a", {{220, "valve_a"}});
    }
}

/// @brief it should set authority at the authority of each instance.
TEST(ParametersTest, SetsAuthorityAtTheAuthorityOfEachInstance) {
    using namespace parameters;
    for (const auto &take: bodies("level u8, valve chan u8", R"(
        control.set_authority(value=level, channel=valve)
        1 -> valve)")) {
        auto h = new_h(take + R"(
        %start_a% == 1 => take(220, %valve_a%)
        %start_b% == 1 => take(90, %valve_b%))");
        expect_changes(h, "start_a", {{220, "valve_a"}});
        expect_changes(h, "start_b", {{90, "valve_b"}});
    }
}

/// @brief it should set authority on two channels at two authorities.
TEST(ParametersTest, SetsAuthorityOnTwoChannelsAtTwoAuthorities) {
    using namespace parameters;
    for (const auto &take: bodies("high chan u8, low chan u8", R"(
        control.set_authority(value=220, channel=high)
        control.set_authority(value=90, channel=low)
        1 -> high
        1 -> low)")) {
        auto h = new_h(take + R"(
        %start_a% == 1 => take(%valve_a%, %valve_b%)
        %start_b% == 1 => take(%valve_b%, %valve_a%))");
        expect_changes(h, "start_a", {{220, "valve_a"}, {90, "valve_b"}});
        expect_changes(h, "start_b", {{220, "valve_b"}, {90, "valve_a"}});
    }
}

/// @brief it should set authority on all channels with no channel argument.
TEST(ParametersTest, SetsAuthorityOnAllChannelsWithNoChannelArgument) {
    using namespace parameters;
    for (const auto &take: bodies("level u8, valve chan u8", R"(
        control.set_authority(value=level)
        1 -> valve)")) {
        auto h = new_h(take + R"(
        %start_a% == 1 => take(220, %valve_a%)
        %start_b% == 1 => take(90, %valve_b%))");
        expect_changes(h, "start_a", {{220, std::nullopt}});
        expect_changes(h, "start_b", {{90, std::nullopt}});
    }
}

/// @brief it should set authority on a channel parameter and a channel by name.
TEST(ParametersTest, SetsAuthorityOnAChannelParameterAndAChannelByName) {
    using namespace parameters;
    for (const auto &take: bodies("valve chan u8", R"(
        control.set_authority(value=220, channel=valve)
        control.set_authority(value=90, channel=%valve_b%)
        1 -> valve)")) {
        auto h = new_h(take + R"(
        %start_a% == 1 => take(%valve_a%))");
        expect_changes(h, "start_a", {{220, "valve_a"}, {90, "valve_b"}});
    }
}

/// @brief it should set authority on a top-level alias.
TEST(ParametersTest, SetsAuthorityOnATopLevelAlias) {
    using namespace parameters;
    for (const auto &take: bodies("valve chan u8", SET_220)) {
        auto h = new_h(take + R"(
        sink := %valve_a%
        %start_a% == 1 => take(sink))");
        expect_changes(h, "start_a", {{220, "valve_a"}});
    }
}

/// @brief it should set authority in a callee of a sequence.
TEST(ParametersTest, SetsAuthorityInACalleeOfASequence) {
    using namespace parameters;
    for (const auto &take: bodies("valve chan u8", SET_220)) {
        auto h = new_h(take + R"(
        sequence arm(valve chan u8) {
            stage wait {
                %gate% == 1 => take(valve)
            }
        }
        %start_a% == 1 => arm(%valve_a%)
        %start_b% == 1 => arm(%valve_b%))");
        expect_changes(h, "start_a", {});
        expect_changes(h, "start_b", {});
        expect_changes(h, "gate", {{220, "valve_a"}, {220, "valve_b"}});
    }
}

/// @brief it should set authority in a callee of a stage.
TEST(ParametersTest, SetsAuthorityInACalleeOfAStage) {
    using namespace parameters;
    for (const auto &take: bodies("valve chan u8", SET_220)) {
        auto h = new_h(take + R"(
        stage arm(valve chan u8) {
            %gate% == 1 => take(valve)
        }
        %start_a% == 1 => arm(%valve_a%)
        %start_b% == 1 => arm(%valve_b%))");
        expect_changes(h, "start_a", {});
        expect_changes(h, "start_b", {});
        expect_changes(h, "gate", {{220, "valve_a"}, {220, "valve_b"}});
    }
}

/// @brief it should set authority in each stage of a sequence.
TEST(ParametersTest, SetsAuthorityInEachStageOfASequence) {
    using namespace parameters;
    auto h = new_h(R"(
    import control
    sequence run(valve chan u8) {
        stage take {
            control.set_authority(value=220, channel=valve)
            1 -> valve
            %gate% == 1 => next
        }
        stage give {
            control.set_authority(value=90, channel=valve)
            0 -> valve
        }
    }
    %start_a% == 1 => run(%valve_a%))");
    expect_changes(h, "start_a", {{220, "valve_a"}});
    expect_changes(h, "gate", {{90, "valve_a"}});
}

/// @brief it should set authority as a step of a sequence.
TEST(ParametersTest, SetsAuthorityAsAStepOfASequence) {
    using namespace parameters;
    auto h = new_h(R"(
    import control
    sequence run(level u8, valve chan u8) {
        control.set_authority(value=level, channel=valve)
        stage hold {
            1 -> valve
        }
    }
    %start_a% == 1 => run(220, %valve_a%)
    %start_b% == 1 => run(90, %valve_b%))");
    expect_changes(h, "start_a", {{220, "valve_a"}});
    expect_changes(h, "start_b", {{90, "valve_b"}});
}

/// @brief it should take a top-level constant and a top-level alias.
TEST(ParametersTest, TakesATopLevelConstantAndATopLevelAlias) {
    using namespace parameters;
    auto h = new_h(FILL + R"(
    threshold f32 := 10
    sink := %valve_b%
    %start_a% == 1 => fill(threshold, sink))");
    h.trigger("start_a");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_b")), 1);
    level(h, 15);
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_b")), 0);
}

/// @brief it should pass the parameters of the caller to its callee.
TEST(ParametersTest, PassesTheParametersOfTheCallerToItsCallee) {
    using namespace parameters;
    auto h = new_h(FILL + R"(
    sequence arm(limit f32, valve chan u8) {
        stage wait {
            %gate% == 1 => fill(limit, valve)
        }
    }
    %start_a% == 1 => arm(10, %valve_a%)
    %start_b% == 1 => arm(20, %valve_b%))");
    h.trigger("start_a");
    h.trigger("start_b");
    EXPECT_FALSE(written(h, h.flush(), "valve_a"));

    h.trigger("gate");
    const auto opened = h.flush();
    EXPECT_EQ(last<std::uint8_t>(opened, h.key("valve_a")), 1);
    EXPECT_EQ(last<std::uint8_t>(opened, h.key("valve_b")), 1);

    level(h, 15);
    const auto low = h.flush();
    EXPECT_EQ(last<std::uint8_t>(low, h.key("valve_a")), 0);
    EXPECT_FALSE(written(h, low, "valve_b"));
}

/// @brief it should pass a value parameter to a function input.
TEST(ParametersTest, PassesAValueParameterToAFunctionInput) {
    using namespace parameters;
    auto h = new_h(R"(
    func add(offset f32) {value f32} f32 {
        return value + offset
    }
    sequence shift(offset f32, out chan f32) {
        stage run {
            %tank% -> add(offset=offset) -> out
        }
    }
    %start_a% == 1 => shift(1, %out_a%)
    %start_b% == 1 => shift(100, %out_b%))");
    h.trigger("start_a");
    h.trigger("start_b");
    level(h, 5);
    const auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("out_a")), 6);
    EXPECT_FLOAT_EQ(last<float>(out, h.key("out_b")), 105);
}

/// @brief it should read a channel parameter in an expression and a variable.
TEST(ParametersTest, ReadsAChannelParameterInAnExpressionAndAVariable) {
    using namespace parameters;
    auto h = new_h(R"(
    sequence scale(src chan f32, gain f32, out chan f32) {
        doubled := src * 2
        stage run {
            doubled + gain -> out
        }
    }
    %start_a% == 1 => scale(%tank%, 1, %out_a%)
    %start_b% == 1 => scale(%tank%, 10, %out_b%))");
    h.trigger("start_a");
    h.trigger("start_b");
    level(h, 3);
    const auto out = h.flush();
    EXPECT_FLOAT_EQ(last<float>(out, h.key("out_a")), 7);
    EXPECT_FLOAT_EQ(last<float>(out, h.key("out_b")), 16);
}

/// @brief it should reassign a variable that reads a value parameter of a sequence.
TEST(ParametersTest, ReassignsAVariableThatReadsAValueParameterOfASequence) {
    using namespace parameters;
    const auto r = reassigned(R"(
    sequence scale(gain f32, out chan f32) {
        x := %tank% * gain
        stage first {
            x -> out
            %gate% == 1 => next
        }
        stage second {
            x = %tank% * gain * 2
            x -> out
        }
    }
    %start_a% == 1 => scale(3, %out_a%)
    %start_b% == 1 => scale(5, %out_b%))");
    EXPECT_EQ(r.before, (std::vector<float>{30, 50}));
    EXPECT_EQ(r.after, (std::vector<float>{120, 200}));
}

/// @brief it should reassign a variable that reads a channel parameter of a sequence.
TEST(ParametersTest, ReassignsAVariableThatReadsAChannelParameterOfASequence) {
    using namespace parameters;
    const auto r = reassigned(R"(
    sequence scale(src chan f32, out chan f32) {
        x := src * 3
        stage first {
            x -> out
            %gate% == 1 => next
        }
        stage second {
            x = src * 6
            x -> out
        }
    }
    %start_a% == 1 => scale(%tank%, %out_a%)
    %start_b% == 1 => scale(%tank%, %out_b%))");
    EXPECT_EQ(r.before, (std::vector<float>{30, 30}));
    EXPECT_EQ(r.after, (std::vector<float>{120, 120}));
}

/// @brief it should reassign a variable that reads a channel parameter and a value
/// parameter of a sequence.
TEST(ParametersTest, ReassignsAVariableThatReadsBothParametersOfASequence) {
    using namespace parameters;
    const auto r = reassigned(R"(
    sequence scale(src chan f32, gain f32, out chan f32) {
        x := src * gain
        stage first {
            x -> out
            %gate% == 1 => next
        }
        stage second {
            x = src * gain * 2
            x -> out
        }
    }
    %start_a% == 1 => scale(%tank%, 3, %out_a%)
    %start_b% == 1 => scale(%tank%, 5, %out_b%))");
    EXPECT_EQ(r.before, (std::vector<float>{30, 50}));
    EXPECT_EQ(r.after, (std::vector<float>{120, 200}));
}

/// @brief it should reassign a variable that reads a parameter with a top-level
/// constant as its argument.
TEST(ParametersTest, ReassignsAVariableThatReadsATopLevelConstantArgument) {
    using namespace parameters;
    const auto r = reassigned(R"(
    low f32 := 3
    high f32 := 5
    sequence scale(gain f32, out chan f32) {
        x := %tank% * gain
        stage first {
            x -> out
            %gate% == 1 => next
        }
        stage second {
            x = %tank% * gain * 2
            x -> out
        }
    }
    %start_a% == 1 => scale(low, %out_a%)
    %start_b% == 1 => scale(high, %out_b%))");
    EXPECT_EQ(r.before, (std::vector<float>{30, 50}));
    EXPECT_EQ(r.after, (std::vector<float>{120, 200}));
}

/// @brief it should reassign a variable that reads a parameter in a variable of one
/// stage.
TEST(ParametersTest, ReassignsAVariableOfOneStageThatReadsAParameter) {
    using namespace parameters;
    const auto r = reassigned(R"(
    sequence scale(src chan f32, gain f32, out chan f32) {
        stage first {
            x := src * gain
            x = src * gain * 2
            x -> out
        }
    }
    %start_a% == 1 => scale(%tank%, 3, %out_a%)
    %start_b% == 1 => scale(%tank%, 5, %out_b%))");
    EXPECT_EQ(r.before, (std::vector<float>{60, 100}));
    EXPECT_EQ(r.after, (std::vector<float>{120, 200}));
}

/// @brief it should reassign a variable that reads a value parameter of a stage.
TEST(ParametersTest, ReassignsAVariableThatReadsAValueParameterOfAStage) {
    using namespace parameters;
    const auto r = reassigned(R"(
    stage scale(gain f32, out chan f32) {
        x := %tank% * gain
        x = %tank% * gain * 2
        x -> out
    }
    %start_a% == 1 => scale(3, %out_a%)
    %start_b% == 1 => scale(5, %out_b%))");
    EXPECT_EQ(r.before, (std::vector<float>{60, 100}));
    EXPECT_EQ(r.after, (std::vector<float>{120, 200}));
}

/// @brief it should reassign a variable that reads a channel parameter of a stage.
TEST(ParametersTest, ReassignsAVariableThatReadsAChannelParameterOfAStage) {
    using namespace parameters;
    const auto r = reassigned(R"(
    stage scale(src chan f32, out chan f32) {
        x := src * 3
        x = src * 6
        x -> out
    }
    %start_a% == 1 => scale(%tank%, %out_a%)
    %start_b% == 1 => scale(%tank%, %out_b%))");
    EXPECT_EQ(r.before, (std::vector<float>{60, 60}));
    EXPECT_EQ(r.after, (std::vector<float>{120, 120}));
}

/// @brief it should reassign a variable that reads a channel parameter and a value
/// parameter of a stage.
TEST(ParametersTest, ReassignsAVariableThatReadsBothParametersOfAStage) {
    using namespace parameters;
    const auto r = reassigned(R"(
    stage scale(src chan f32, gain f32, out chan f32) {
        x := src * gain
        x = src * gain * 2
        x -> out
    }
    %start_a% == 1 => scale(%tank%, 3, %out_a%)
    %start_b% == 1 => scale(%tank%, 5, %out_b%))");
    EXPECT_EQ(r.before, (std::vector<float>{60, 100}));
    EXPECT_EQ(r.after, (std::vector<float>{120, 200}));
}

/// @brief it should wait for the time of a parameter in milliseconds, in a sequence.
TEST(ParametersTest, WaitsForAParameterInMillisecondsInASequence) {
    using namespace parameters;
    expect_two_second_wait(R"(
    sequence hold(d i64 ms, valve chan u8) {
        stage wait {
            time.wait(duration=d) => next
        }
        stage open {
            1 -> valve
        }
    }
    %start_a% == 1 => hold(2s, %valve_a%))");
}

/// @brief it should wait for the time of a parameter in seconds, in a sequence.
TEST(ParametersTest, WaitsForAParameterInSecondsInASequence) {
    using namespace parameters;
    expect_two_second_wait(R"(
    sequence hold(d i64 s, valve chan u8) {
        stage wait {
            time.wait(duration=d) => next
        }
        stage open {
            1 -> valve
        }
    }
    %start_a% == 1 => hold(2s, %valve_a%))");
}

/// @brief it should wait for the time of a parameter in milliseconds, in a stage.
TEST(ParametersTest, WaitsForAParameterInMillisecondsInAStage) {
    using namespace parameters;
    expect_two_second_wait(R"(
    stage open(valve chan u8) {
        1 -> valve
    }
    stage hold(d i64 ms, valve chan u8) {
        time.wait(duration=d) => open(valve)
    }
    %start_a% == 1 => hold(2s, %valve_a%))");
}

/// @brief it should wait for the time of a parameter in seconds, in a stage.
TEST(ParametersTest, WaitsForAParameterInSecondsInAStage) {
    using namespace parameters;
    expect_two_second_wait(R"(
    stage open(valve chan u8) {
        1 -> valve
    }
    stage hold(d i64 s, valve chan u8) {
        time.wait(duration=d) => open(valve)
    }
    %start_a% == 1 => hold(2s, %valve_a%))");
}

/// @brief it should keep an anonymous body in its own instance.
TEST(ParametersTest, KeepsAnAnonymousBodyInItsOwnInstance) {
    using namespace parameters;
    auto h = new_h(R"(
    sequence watch(limit f32, valve chan u8) {
        stage armed {
            %tank% > limit => inline stage {
                1 -> valve
            }
        }
    }
    %start_a% == 1 => watch(10, %valve_a%)
    %start_b% == 1 => watch(20, %valve_b%))");
    h.trigger("start_a");
    h.trigger("start_b");
    level(h, 15);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("valve_a")), 1);
    EXPECT_FALSE(written(h, out, "valve_b"));
}

/// @brief it should show a value parameter in a format string.
TEST(ParametersTest, ShowsAValueParameterInAFormatString) {
    using namespace parameters;
    auto h = new_h(R"(
    sequence report(limit f32) {
        stage write {
            f"limit {limit}" -> %log%
        }
    }
    %start_a% == 1 => report(10)
    %start_b% == 1 => report(20))");
    h.trigger("start_a");
    h.trigger("start_b");
    EXPECT_EQ(
        collect<std::string>(h.flush(), h.key("log")),
        (std::vector<std::string>{"limit 10", "limit 20"})
    );
}

/// @brief it should keep the value that an argument has when an inline copy starts.
TEST(ParametersTest, KeepsTheValueThatAnArgumentHasWhenAnInlineCopyStarts) {
    using namespace parameters;
    const std::vector<std::pair<std::string, float>> lines = {
        {"%gate% == 1 => inline fill(l, %valve_a%)", 1.0f},
        {"%gate% == 1 => inline fill(l * 2, %valve_a%)", 2.0f},
        {"inline fill(l, %valve_a%)", 1.0f},
        {"inline fill(l * 2, %valve_a%)", 2.0f},
    };
    for (const auto &[line, scale]: lines) {
        SCOPED_TRACE(line);
        auto h = new_h(FILL + R"(
    stage arm {
        l f32 := 10
        %override% -> l
        )" + line + R"(
    }
    %start_a% == 1 => arm)");
        h.trigger("start_a");
        h.trigger("gate");
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);

        h.push("override", x::telem::Series(20.0f));
        level(h, 15 * scale);
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 0);
    }
}

/// @brief it should take the value that an argument has after a write to its variable.
TEST(ParametersTest, TakesTheValueThatAnArgumentHasAfterAWriteToItsVariable) {
    using namespace parameters;
    const std::vector<std::pair<std::string, float>> lines = {
        {"%gate% == 1 => inline fill(l, %valve_a%)", 1.0f},
        {"%gate% == 1 => inline fill(l * 2, %valve_a%)", 2.0f},
    };
    for (const auto &[line, scale]: lines) {
        SCOPED_TRACE(line);
        auto h = new_h(FILL + R"(
    stage arm {
        l f32 := 10
        %override% -> l
        )" + line + R"(
    }
    %start_a% == 1 => arm)");
        h.trigger("start_a");
        h.push("override", x::telem::Series(20.0f));
        h.trigger("gate");
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);

        level(h, 15 * scale);
        EXPECT_FALSE(written(h, h.flush(), "valve_a"));

        level(h, 25 * scale);
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 0);
    }
}

/// @brief it should run a body inside the stage that holds it.
TEST(ParametersTest, RunsABodyInsideTheStageThatHoldsIt) {
    using namespace parameters;
    auto forms = starts(both(WATCH));
    forms.push_back({
        "a stage declared in the stage",
        "",
        "stage watch {\n%tank% + 10 -> %out_a%\n}",
    });
    forms.push_back({
        "a sequence declared in the stage",
        "",
        "sequence watch {\nstage run {\n%tank% + 10 -> %out_a%\n}\n}",
    });
    for (const auto &form: forms) {
        SCOPED_TRACE(form.name);
        auto h = new_h(
            form.declaration + "\nstage main {\n" + form.use +
            "\n%tank% -> %out_b%\n}\n%start_a% == 1 => main"
        );
        h.trigger("start_a");
        h.trigger("gate");
        level(h, 5);
        const auto out = h.flush();
        EXPECT_EQ(last<float>(out, h.key("out_a")), 15.0f);
        EXPECT_EQ(last<float>(out, h.key("out_b")), 5.0f);
    }
}

/// @brief it should run a body as a step of the sequence that holds it.
TEST(ParametersTest, RunsABodyAsAStepOfTheSequenceThatHoldsIt) {
    using namespace parameters;
    for (const auto &form: starts(both(WATCH))) {
        SCOPED_TRACE(form.name);
        auto h = new_h(
            form.declaration + "\nsequence main {\n" + form.use +
            "\n1 -> %valve_b%\n}\n%start_a% == 1 => main"
        );
        h.trigger("start_a");
        h.trigger("gate");
        level(h, 5);
        const auto out = h.flush();
        EXPECT_EQ(last<float>(out, h.key("out_a")), 15.0f);
        EXPECT_FALSE(written(h, out, "valve_b"));
    }
}

/// @brief it should stop a body when the stage that holds it stops.
TEST(ParametersTest, StopsABodyWhenTheStageThatHoldsItStops) {
    using namespace parameters;
    for (const auto &form: starts(both(WATCH)))
        stops(form, form.use);
}

/// @brief it should stop a body when the sequence that holds it stops.
TEST(ParametersTest, StopsABodyWhenTheSequenceThatHoldsItStops) {
    using namespace parameters;
    for (const auto &form: starts(both(WATCH)))
        stops(form, "inline sequence {\n" + form.use + "\n}");
}

/// @brief it should give each use its own copy.
TEST(ParametersTest, GivesEachUseItsOwnCopy) {
    using namespace parameters;
    const auto stages = forms("stage", "limit -> %out_a%");
    const auto sequences = forms("sequence", "limit -> %out_a%");
    auto all = stages;
    all.insert(all.end(), sequences.begin(), sequences.end());
    std::vector<Form> programs;
    const auto lines = [](const std::string &use) {
        return "%start_a% == 1 => " + use + "\n%start_b% == 1 => " + use;
    };
    for (const auto &f: all) {
        const auto in_place = lines("inline " + f.use);
        programs.push_back(
            {f.name + " inline at the top level", f.declaration, in_place}
        );
        programs.push_back(
            {f.name + " in a stage",
             f.declaration,
             "stage main {\n" + in_place + "\n}\n%gate% == 1 => main"}
        );
        if (!f.declaration.empty())
            programs.push_back(
                {f.name + " at the top level", f.declaration, lines(f.use)}
            );
    }
    for (const auto &f: sequences)
        programs.push_back(
            {f.name + " in a sequence",
             f.declaration,
             "sequence main {\n" + lines("inline " + f.use) +
                 "\n}\n%gate% == 1 => main"}
        );
    for (const auto &program: programs) {
        SCOPED_TRACE(program.name);
        auto h = new_h(program.declaration + "\n" + program.use);
        h.trigger("gate");
        h.trigger("start_a");
        EXPECT_EQ(last<float>(h.flush(), h.key("out_a")), 10.0f);

        h.trigger("start_b");
        EXPECT_EQ(last<float>(h.flush(), h.key("out_a")), 10.0f);
    }
}

/// @brief it should start a body again while it runs.
TEST(ParametersTest, StartsABodyAgainWhileItRuns) {
    using namespace parameters;
    for (const auto &form: uses(both("limit -> %out_a%"))) {
        SCOPED_TRACE(form.name);
        auto h = new_h(
            form.declaration + "\nstage main {\n%gate% == 1 => " + form.use +
            "\n}\n%start_a% == 1 => main"
        );
        h.trigger("start_a");
        h.trigger("gate");
        EXPECT_EQ(last<float>(h.flush(), h.key("out_a")), 10.0f);

        h.trigger("gate");
        EXPECT_EQ(last<float>(h.flush(), h.key("out_a")), 10.0f);
    }
}

/// @brief it should start a sequence again after it completes.
TEST(ParametersTest, StartsASequenceAgainAfterItCompletes) {
    using namespace parameters;
    for (const auto &form: uses(forms("sequence", "limit -> %out_a%"))) {
        SCOPED_TRACE(form.name);
        auto h = new_h(
            form.declaration + "\nstage main {\n%gate% == 1 => " + form.use +
            "\n}\n%start_a% == 1 => main"
        );
        h.trigger("start_a");
        for (int i = 0; i < 2; i++) {
            h.trigger("gate");
            EXPECT_EQ(last<float>(h.flush(), h.key("out_a")), 10.0f);
        }
    }
}

/// @brief it should move a sequence to its next step when a body completes.
TEST(ParametersTest, MovesASequenceToItsNextStepWhenABodyCompletes) {
    using namespace parameters;
    const auto waits = forms(
        "sequence",
        "stage hold {\n%tank% > limit => next\n}\n1 -> %valve_a%"
    );
    for (const auto &form: starts(waits)) {
        SCOPED_TRACE(form.name);
        auto h = new_h(
            form.declaration + "\nsequence main {\n" + form.use +
            "\n1 -> %valve_b%\n}\n%start_a% == 1 => main"
        );
        h.trigger("start_a");
        h.trigger("gate");
        level(h, 5);
        EXPECT_FALSE(written(h, h.flush(), "valve_b"));

        level(h, 15);
        level(h, 15);
        const auto out = h.flush();
        EXPECT_EQ(last<std::uint8_t>(out, h.key("valve_a")), 1);
        EXPECT_EQ(last<std::uint8_t>(out, h.key("valve_b")), 1);
    }
}

/// @brief it should move a sequence to its next step on next in a stage.
TEST(ParametersTest, MovesASequenceToItsNextStepOnNextInAStage) {
    using namespace parameters;
    for (const auto &form: starts(forms("stage", "%tank% > limit => next"))) {
        SCOPED_TRACE(form.name);
        auto h = new_h(
            form.declaration + "\nsequence main {\n" + form.use +
            "\n1 -> %valve_b%\n}\n%start_a% == 1 => main"
        );
        h.trigger("start_a");
        h.trigger("gate");
        level(h, 5);
        EXPECT_FALSE(written(h, h.flush(), "valve_b"));

        level(h, 15);
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_b")), 1);
    }
}

/// @brief it should end a body on next and keep its stage active.
TEST(ParametersTest, EndsABodyOnNextAndKeepsItsStageActive) {
    using namespace parameters;
    for (const auto &form: starts(both(WATCH + "\n%tank% > limit * 2 => next"))) {
        SCOPED_TRACE(form.name);
        auto h = new_h(
            form.declaration + "\nstage main {\n" + form.use +
            "\n%tank% -> %out_b%\n}\n%start_a% == 1 => main"
        );
        h.trigger("start_a");
        h.trigger("gate");
        level(h, 5);
        EXPECT_EQ(last<float>(h.flush(), h.key("out_a")), 15.0f);

        level(h, 25);
        (void) h.flush();
        level(h, 5);
        const auto out = h.flush();
        EXPECT_TRUE(collect<float>(out, h.key("out_a")).empty());
        EXPECT_EQ(last<float>(out, h.key("out_b")), 5.0f);
    }
}

/// @brief it should start a stage again after next ends it.
TEST(ParametersTest, StartsAStageAgainAfterNextEndsIt) {
    using namespace parameters;
    const auto ends = forms("stage", WATCH + "\n%tank% > limit * 2 => next");
    for (const auto &form: uses(ends)) {
        SCOPED_TRACE(form.name);
        auto h = new_h(
            form.declaration + "\nstage main {\n%gate% == 1 => " + form.use +
            "\n}\n%start_a% == 1 => main"
        );
        h.trigger("start_a");
        for (int i = 0; i < 2; i++) {
            h.trigger("gate");
            level(h, 5);
            EXPECT_EQ(last<float>(h.flush(), h.key("out_a")), 15.0f);
            level(h, 25);
            (void) h.flush();
        }
    }
}

/// @brief it should stop the body that holds a line and start the body it names.
TEST(ParametersTest, StopsTheBodyThatHoldsALineAndStartsTheBodyItNames) {
    using namespace parameters;
    for (const auto &form: exits(both(WATCH))) {
        SCOPED_TRACE(form.name);
        auto h = new_h(form.declaration + "\n" + form.use + "\n%start_a% == 1 => main");
        h.trigger("start_a");
        level(h, 5);
        const auto before = h.flush();
        EXPECT_EQ(last<float>(before, h.key("out_b")), 5.0f);
        EXPECT_TRUE(collect<float>(before, h.key("out_a")).empty());

        h.trigger("gate");
        level(h, 5);
        const auto after = h.flush();
        EXPECT_EQ(last<float>(after, h.key("out_a")), 15.0f);
        EXPECT_TRUE(collect<float>(after, h.key("out_b")).empty());
    }
}

/// @brief it should start a sequence again when a line in it names it.
TEST(ParametersTest, StartsASequenceAgainWhenALineInItNamesIt) {
    using namespace parameters;
    const std::vector<names::Case> cases = {
        {"a sequence",
         R"(
    sequence main {
        stage open {
            1 -> %valve_a%
            %gate% == 1 => next
        }
        stage close {
            0 -> %valve_a%
            %start_b% == 1 => main
        }
    }
    %start_a% == 1 => main)"},
        {"a sequence with parameters",
         R"(
    sequence main(valve chan u8) {
        stage open {
            1 -> valve
            %gate% == 1 => next
        }
        stage close {
            0 -> valve
            %start_b% == 1 => main(valve)
        }
    }
    %start_a% == 1 => main(%valve_a%))"},
    };
    for (const auto &c: cases) {
        SCOPED_TRACE(c.name);
        auto h = new_h(c.source);
        h.trigger("start_a");
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);

        h.trigger("gate");
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 0);

        h.trigger("start_b");
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);
    }
}

/// @brief it should start a stage again when a line in it names it.
TEST(ParametersTest, StartsAStageAgainWhenALineInItNamesIt) {
    using namespace parameters;
    const std::vector<names::Case> cases = {
        {"a stage",
         R"(
    stage main {
        1 -> %valve_a%
        %start_b% == 1 => main
    }
    %start_a% == 1 => main)"},
        {"a stage with parameters",
         R"(
    stage main(valve chan u8) {
        1 -> valve
        %start_b% == 1 => main(valve)
    }
    %start_a% == 1 => main(%valve_a%))"},
    };
    for (const auto &c: cases) {
        SCOPED_TRACE(c.name);
        auto h = new_h(c.source);
        h.trigger("start_a");
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);

        h.trigger("start_b");
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);
    }
}

/// @brief it should run two bodies that name each other.
TEST(ParametersTest, RunsTwoBodiesThatNameEachOther) {
    using namespace parameters;
    auto h = new_h(LOOP);
    h.trigger("start_a");
    for (int i = 0; i < 2; i++) {
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);

        h.trigger("gate");
        EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 0);

        h.trigger("start_b");
    }
}

/// @brief it should start a line again while a copy of its body runs.
TEST(ParametersTest, StartsALineAgainWhileACopyOfItsBodyRuns) {
    using namespace parameters;
    auto h = new_h(LOOP);
    h.trigger("start_a");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);

    h.trigger("start_a");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);

    h.trigger("gate");
    h.trigger("start_b");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);

    h.trigger("start_a");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);
}

/// @brief it should start a line again from a body that it exited to.
TEST(ParametersTest, StartsALineAgainFromABodyThatItExitedTo) {
    using namespace parameters;
    auto h = new_h(LOOP);
    h.trigger("start_a");
    h.trigger("gate");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 0);

    h.trigger("start_a");
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_a")), 1);

    h.trigger("start_b");
    EXPECT_FALSE(written(h, h.flush(), "valve_a"));
}

/// @brief it should stop the top-level body when an inline copy in it names a body.
TEST(ParametersTest, StopsTheTopLevelBodyWhenAnInlineCopyInItNamesABody) {
    using namespace parameters;
    auto h = new_h(R"(
    stage abort {
        1 -> %valve_b%
    }
    stage watch(limit f32) {
        %tank% > limit => abort
    }
    sequence main {
        stage run {
            %tank% -> %out_b%
            inline watch(10)
        }
    }
    %start_a% == 1 => main)");
    h.trigger("start_a");
    level(h, 5);
    const auto before = h.flush();
    EXPECT_EQ(last<float>(before, h.key("out_b")), 5.0f);
    EXPECT_FALSE(written(h, before, "valve_b"));

    level(h, 15);
    EXPECT_EQ(last<std::uint8_t>(h.flush(), h.key("valve_b")), 1);

    level(h, 5);
    EXPECT_TRUE(collect<float>(h.flush(), h.key("out_b")).empty());
}

/// @brief it should keep a step of the holder out of an inline copy.
TEST(ParametersTest, KeepsAStepOfTheHolderOutOfAnInlineCopy) {
    using namespace parameters;
    auto h = new_h(R"(
    stage watch(limit f32) {
        %tank% > limit => vent
    }
    sequence main {
        sequence inner {
            stage run {
                inline watch(10)
            }
            stage vent {
                1 -> %valve_a%
            }
        }
    }
    stage vent {
        1 -> %valve_b%
    }
    %start_a% == 1 => main)");
    h.trigger("start_a");
    level(h, 15);
    const auto out = h.flush();
    EXPECT_EQ(last<std::uint8_t>(out, h.key("valve_b")), 1);
    EXPECT_FALSE(written(h, out, "valve_a"));
}

// `=> next` in the last stage of a sequence completes the sequence, the same way a last
// flow step does.
namespace next_completion {
Sequence new_h(const std::string &source) {
    return Sequence(
        source,
        {{"start_cmd", x::telem::UINT8_T},
         {"done_cmd", x::telem::UINT8_T},
         {"log", x::telem::STRING_T}}
    );
}
}

/// @brief it should exit a top-level sequence and start it again on a new trigger.
TEST(NextCompletionTest, ExitsATopLevelSequenceAndStartsItAgain) {
    auto h = next_completion::new_h(R"(
    sequence main {
        stage only {
            "ran" -> %log%
            %done_cmd% == 1 => next
        }
    }
    %start_cmd% => main)");
    h.trigger("start_cmd");
    EXPECT_EQ(count_of(h.flush(), h.key("log"), "ran"), 1);
    h.trigger("start_cmd");
    EXPECT_EQ(count_of(h.flush(), h.key("log"), "ran"), 1);
    h.trigger("done_cmd");
    h.trigger("start_cmd");
    EXPECT_EQ(count_of(h.flush(), h.key("log"), "ran"), 1);
}

/// @brief it should advance the parent when the last stage of a nested sequence ends
/// it.
TEST(NextCompletionTest, AdvancesTheParentOfANestedSequence) {
    auto h = next_completion::new_h(R"(
    sequence main {
        sequence inner {
            stage only {
                "inner" -> %log%
                %done_cmd% == 1 => next
            }
        }
        "after" -> %log%
    }
    %start_cmd% => main)");
    h.trigger("start_cmd");
    EXPECT_EQ(
        collect<std::string>(h.flush(), h.key("log")),
        (std::vector<std::string>{"inner"})
    );
    h.trigger("done_cmd");
    EXPECT_EQ(
        collect<std::string>(h.flush(), h.key("log")),
        (std::vector<std::string>{"after"})
    );
}

/// @brief it should keep a stage active when the sequence declared inside it ends.
TEST(NextCompletionTest, KeepsTheStageOfAnInnerSequenceActive) {
    auto h = next_completion::new_h(R"(
    sequence main {
        stage hold {
            sequence inner {
                stage only {
                    %done_cmd% == 1 => next
                }
            }
        }
        stage after {
            "after" -> %log%
        }
    }
    %start_cmd% => main)");
    h.trigger("start_cmd");
    static_cast<void>(h.flush());
    h.trigger("done_cmd");
    EXPECT_EQ(count_of(h.flush(), h.key("log"), "after"), 0);
}

/// @brief it should flush the writes of the last stage in the cycle it ends.
TEST(NextCompletionTest, FlushesTheWritesOfTheLastStage) {
    auto h = Sequence(
        R"(
    sequence main {
        stage only {
            %src% -> %dst%
            %src% > 5 => next
        }
    }
    %start_cmd% => main)",
        {{"start_cmd", x::telem::UINT8_T},
         {"src", x::telem::FLOAT32_T},
         {"dst", x::telem::FLOAT32_T}}
    );
    h.trigger("start_cmd");
    static_cast<void>(h.flush());
    h.push("src", x::telem::Series(10.0f));
    EXPECT_EQ(last<float>(h.flush(), h.key("dst")), 10.0f);
    h.push("src", x::telem::Series(20.0f));
    EXPECT_TRUE(collect<float>(h.flush(), h.key("dst")).empty());
}
}
