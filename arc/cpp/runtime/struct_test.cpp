// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <ostream>
#include <string>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/runtime/testutil/compile.h"
#include "arc/cpp/runtime/testutil/harness.h"

/// The programs match the ones in arc/go/struct_variable_test.go, so the two runtimes
/// give the same results.
namespace arc::runtime {
const std::string DECLARATIONS = R"(
struct tank {
    pt    chan f32,
    out   chan i64,
    limit f32,
}

func report(t tank) {
    t.out = i64(t.pt + t.limit)
}

sequence fill(t tank) {
    stage open {
        i64(t.pt + t.limit) -> t.out
    }
}
)";

/// @brief a program and the last value that it writes to the channel a_out.
struct StructProgram {
    std::string name;
    std::string source;
    std::int64_t want;

    friend std::ostream &operator<<(std::ostream &os, const StructProgram &p) {
        return os << p.name;
    }
};

class StructVariableTest : public ::testing::TestWithParam<StructProgram> {};

/// @brief it should give the fields of a struct variable in each scope their values.
TEST_P(StructVariableTest, WritesTheResult) {
    const auto client = new_test_client();
    const testutil::Channels channels(
        client,
        {{"trig", x::telem::UINT8_T},
         {"a_pt", x::telem::FLOAT32_T},
         {"a_out", x::telem::INT64_T},
         {"b_pt", x::telem::FLOAT32_T},
         {"b_out", x::telem::INT64_T}}
    );
    testutil::Harness harness(
        client,
        channels.substitute(DECLARATIONS + GetParam().source)
    );
    harness.ingest(channels.key("trig"), x::telem::Series(std::uint8_t(1)));
    for (int i = 0; i < 5; i++) {
        harness.ingest(channels.key("a_pt"), x::telem::Series(5.0f));
        harness.ingest(channels.key("b_pt"), x::telem::Series(7.0f));
        harness.tick(x::telem::MILLISECOND);
        harness.drain();
    }
    std::int64_t got = 0;
    for (const auto &[key, series]: harness.flush())
        if (key == channels.key("a_out") && !series.empty())
            got = series.at<std::int64_t>(-1);
    EXPECT_EQ(got, GetParam().want);
}

INSTANTIATE_TEST_SUITE_P(
    Scopes,
    StructVariableTest,
    ::testing::Values(
        StructProgram{
            "Function",
            R"(
func f() {
    t := tank{pt = %a_pt%, out = %a_out%, limit = 300}
    t.out = i64(t.pt + t.limit)
}
%trig% -> f())",
            305
        },
        StructProgram{
            "FunctionWithChannelParameters",
            R"(
func f(pt chan f32, out chan i64) {
    unused := 1
    t := tank{pt = pt, out = out, limit = 300}
    t.out = i64(t.pt + t.limit)
}
%trig% -> f(pt=%a_pt%, out=%a_out%))",
            305
        },
        StructProgram{
            "IfBlock",
            R"(
func f() {
    before := 10
    if before > 1 {
        t := tank{pt = %a_pt%, out = %a_out%, limit = 300}
        after := 20
        t.out = i64(t.pt + t.limit) + i64(before) + i64(after)
    }
}
%trig% -> f())",
            335
        },
        StructProgram{
            "Loop",
            R"(
func f() {
    total := i64(0)
    for i := range(3) {
        t := tank{pt = %a_pt%, out = %a_out%, limit = 10}
        total = total + i64(t.pt + t.limit)
        t.out = total
    }
}
%trig% -> f())",
            45
        },
        StructProgram{
            "ValuesThatAreNoConstants",
            R"(
base f32 := 100
top := tank{pt = %b_pt%, out = %b_out%, limit = base * 2}

stage hold() {
    x f32 := 50
    t := tank{pt = %a_pt%, out = %a_out%, limit = top.limit + x * 2}
    report(t)
}
%trig% => hold())",
            305
        },
        StructProgram{
            "NewValueInAFunction",
            R"(
func f() {
    t := tank{pt = %a_pt%, out = %a_out%, limit = 1}
    for i := range(3) {
        t.limit += 100
    }
    t.limit = t.limit - 1
    report(t)
}
%trig% -> f())",
            305
        },
        StructProgram{
            "NewChannelInASequence",
            R"(
sequence main() {
    t := tank{pt = %b_pt%, out = %b_out%, limit = 300}
    stage first {
        t.pt = %a_pt%
        t.out = %a_out%
        %b_pt% > 1 => next
    }
    stage second {
        i64(t.pt + t.limit) -> t.out
    }
}
%trig% => main())",
            305
        },
        StructProgram{
            "NewChannelPassedToAFunction",
            R"(
sequence main() {
    t := tank{pt = %b_pt%, out = %b_out%, limit = 300}
    stage first {
        t.pt = %a_pt%
        t.out = %a_out%
        %b_pt% > 1 => next
    }
    stage second {
        report(t)
    }
}
%trig% => main())",
            305
        },
        StructProgram{
            "NewValueInAParameter",
            R"(
func raise(t tank) f32 {
    t.limit = t.limit + 1
    t.limit += 1
    return t.limit
}

func f() {
    t := tank{pt = %a_pt%, out = %a_out%, limit = 100}
    first := raise(t)
    second := raise(t)
    t.out = i64(first) * 1000000 + i64(second) * 1000 + i64(t.limit)
}
%trig% -> f())",
            102102100
        },
        StructProgram{
            "NewValueInASequence",
            R"(
sequence main() {
    t := tank{pt = %a_pt%, out = %a_out%, limit = 1}
    stage first {
        t.limit = 300
        t.limit > 5 => next
    }
    stage second {
        report(t)
    }
}
%trig% => main())",
            305
        },
        StructProgram{
            "TwoBlocksWithOneName",
            R"(
func f() {
    if %b_pt% > 1 {
        t := tank{pt = %b_pt%, out = %b_out%, limit = 400}
        t.out = i64(t.pt + t.limit)
    }
    if %a_pt% > 1 {
        t := tank{pt = %a_pt%, out = %a_out%, limit = 300}
        t.out = i64(t.pt + t.limit)
    }
}
%trig% -> f())",
            305
        },
        StructProgram{
            "Sequence",
            R"(
sequence main() {
    t := tank{pt = %a_pt%, out = %a_out%, limit = 300}
    stage hold {
        i64(t.pt + t.limit) -> t.out
    }
}
%trig% => main())",
            305
        },
        StructProgram{
            "Stage",
            R"(
sequence main() {
    stage hold {
        t := tank{pt = %a_pt%, out = %a_out%, limit = 300}
        i64(t.pt + t.limit) -> t.out
    }
}
%trig% => main())",
            305
        },
        StructProgram{
            "PassedFromAFunctionToAFunction",
            R"(
func f() {
    t := tank{pt = %a_pt%, out = %a_out%, limit = 300}
    report(t)
}
%trig% -> f())",
            305
        },
        StructProgram{
            "PassedFromAStageToAFunction",
            R"(
stage hold() {
    t := tank{pt = %a_pt%, out = %a_out%, limit = 300}
    report(t)
}
%trig% => hold())",
            305
        },
        StructProgram{
            "PassedFromAStageToASequence",
            R"(
stage hold() {
    t := tank{pt = %a_pt%, out = %a_out%, limit = 300}
    fill(t)
}
%trig% => hold())",
            305
        }
    ),
    [](const ::testing::TestParamInfo<StructProgram> &info) { return info.param.name; }
);
}
