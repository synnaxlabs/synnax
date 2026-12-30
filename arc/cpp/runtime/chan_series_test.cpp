// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <string>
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

/// Mirrors arc/go/chan_series_test.go.
namespace arc::runtime {
namespace {
using Doubles = std::vector<double>;

const std::string COPY = R"(
func copy(from chan series f64, to chan series f64) { to = from }
)";

/// @brief compiles source over the channels %in% and %out% of data_type and the channel
/// %go%, and runs it.
class Program {
    synnax::Synnax client = new_test_client();
    testutil::Channels channels;
    testutil::Harness harness;

public:
    explicit Program(
        const std::string &source,
        const x::telem::DataType &data_type = x::telem::FLOAT64_T
    ):
        channels(
            this->client,
            {{"in", data_type}, {"out", data_type}, {"go", x::telem::UINT8_T}}
        ),
        harness(this->client, this->channels.substitute(source)) {}

    void ingest(const std::string &name, x::telem::Series data) {
        this->harness.ingest(this->channels.key(name), std::move(data));
    }

    /// @brief ingests data of a channel with a stamp for each sample.
    void ingest_timed(
        const std::string &name,
        const std::vector<std::int64_t> &stamps,
        x::telem::Series data
    ) {
        this->harness.ingest_timed(
            this->channels.key(name),
            x::telem::Series(stamps, x::telem::TIMESTAMP_T),
            std::move(data)
        );
    }

    /// @brief returns the stamps of the first output of a node.
    [[nodiscard]] std::vector<std::int64_t> stamps(const std::string &node) const {
        return this->harness.output_time(node, 0).values<std::int64_t>();
    }

    /// @brief runs a cycle at elapsed and returns what the program wrote to %out%.
    x::telem::Series tick(const x::telem::TimeSpan elapsed) {
        this->harness.tick(elapsed);
        const auto out = this->harness.flush();
        const auto key = this->channels.key("out");
        for (size_t i = 0; i < out.size(); i++)
            if (out.channels->at(i) == key) return out.series->at(i).deep_copy();
        return {x::telem::FLOAT64_T, 0};
    }

    /// @brief runs a cycle that brings data on %in%, and command on %go% unless zero.
    Doubles cycle(const std::uint8_t command, const Doubles &data = {}) {
        if (!data.empty()) this->ingest("in", x::telem::Series(data));
        if (command != 0) this->ingest("go", x::telem::Series(command));
        return this->tick(x::telem::MILLISECOND).values<double>();
    }
};
}

/// @brief it should give a slow function each sample since its last run.
TEST(ChanSeriesTest, GivesASlowFunctionEachSample) {
    Program p(COPY + "%go% -> copy(%in%, %out%)");
    EXPECT_TRUE(p.cycle(1).empty());
    Doubles want;
    for (int i = 0; i < 25; i++) {
        const auto at = static_cast<double>(2 * i);
        want.insert(want.end(), {at, at + 1});
        EXPECT_TRUE(p.cycle(0, {at, at + 1}).empty());
    }
    EXPECT_EQ(p.cycle(1), want);
    EXPECT_TRUE(p.cycle(1).empty());
}

/// @brief it should give an interval function the samples between its runs.
TEST(ChanSeriesTest, GivesAnIntervalFunctionTheSamplesBetweenItsRuns) {
    Program p("import time\n" + COPY + "time.interval(10ms) -> copy(%in%, %out%)");
    const auto run = [&p](const std::int64_t at, const Doubles &data = {}) {
        if (!data.empty()) p.ingest("in", x::telem::Series(data));
        return p.tick(at * x::telem::MILLISECOND).values<double>();
    };
    run(0);
    run(3, {1, 2});
    run(6, {3});
    EXPECT_EQ(run(10), (Doubles{1, 2, 3}));
    run(15, {4});
    EXPECT_EQ(run(20, {5}), (Doubles{4, 5}));
}

/// @brief it should run once for a batch of a trigger, with its last sample.
TEST(ChanSeriesTest, RunsOnceForABatch) {
    Program p(R"(
func f(from chan series f64, to chan f64) {v f64} {
    to = v * 10.0 + f64(len(from))
}
%in% -> f(%in%, %out%))");
    EXPECT_EQ(p.cycle(0, {1, 2, 3}), (Doubles{33}));
    EXPECT_EQ(p.cycle(0, {4, 5}), (Doubles{52}));
}

/// @brief it should run a caller of a function that reads once for a batch, and stamp
/// its output with the last sample.
TEST(ChanSeriesTest, RunsACallerOnceForABatch) {
    Program p(R"(
func count(from chan series f64) f64 { return f64(len(from)) }
func add() {v f64} f64 { return v * 10.0 + count(%in%) }
%in% -> add() -> %out%)");
    p.ingest_timed("in", {10, 20, 30}, x::telem::Series(Doubles{1, 2, 3}));
    EXPECT_EQ(p.cycle(0), (Doubles{33}));
    EXPECT_EQ(p.stamps("add_0"), (std::vector<std::int64_t>{30}));
}

/// @brief it should give the last string of a batch.
TEST(ChanSeriesTest, GivesTheLastStringOfABatch) {
    Program p(
        R"(
func f(from chan series str) {v str} str { return v + from[0] }
%in% -> f(%in%) -> %out%)",
        x::telem::STRING_T
    );
    p.ingest("in", x::telem::Series(std::vector<std::string>{"a", "b", "cd"}));
    EXPECT_EQ(
        p.tick(x::telem::MILLISECOND).strings(),
        (std::vector<std::string>{"cda"})
    );
}

/// @brief it should run once for the batches of two triggers, and stamp the output with
/// the latest of them.
TEST(ChanSeriesTest, RunsOnceForTheBatchesOfTwoTriggers) {
    Program p(R"(
func both(from chan series f64) {a f64, b u8} f64 {
    return a * 100.0 + f64(b) * 10.0 + f64(len(from))
}
both(%in%, %in%, %go%) -> %out%)");
    p.ingest_timed("in", {10, 20, 30}, x::telem::Series(Doubles{1, 2, 3}));
    p.ingest_timed("go", {40}, x::telem::Series(std::uint8_t{8}));
    EXPECT_EQ(p.cycle(0), (Doubles{383}));
    EXPECT_EQ(p.stamps("both_0"), (std::vector<std::int64_t>{40}));
    EXPECT_EQ(p.cycle(1), (Doubles{310}));
    EXPECT_EQ(p.cycle(0, {4, 5}), (Doubles{512}));
}

/// @brief it should run a function that reads no chan series for each sample.
TEST(ChanSeriesTest, RunsOtherFunctionsForEachSample) {
    Program p(R"(
func copy(from chan series f64) { all := from }
func writer(to chan series f64) {v f64} { to = [v, v * 2.0] }
%go% -> copy(%in%)
%in% -> writer(%out%))");
    EXPECT_EQ(p.cycle(1, {1, 2, 3}), (Doubles{1, 2, 2, 4, 3, 6}));
}

/// @brief it should give each of two functions every sample.
TEST(ChanSeriesTest, GivesEachFunctionEverySample) {
    Program p(R"(
func count(from chan series f64, to chan f64) { to = f64(len(from)) }
%go% -> count(%in%, %out%)
%in% -> count(%in%, %out%))");
    p.cycle(1, {1});
    EXPECT_EQ(p.cycle(0, {1, 2}), (Doubles{2}));
    EXPECT_EQ(p.cycle(0, {3}), (Doubles{1}));
    auto got = p.cycle(1, {4});
    std::ranges::sort(got);
    EXPECT_EQ(got, (Doubles{1, 4}));
}

/// @brief it should start again when its stage starts again.
TEST(ChanSeriesTest, StartsAgainWithItsStage) {
    Program p(R"(
func count(from chan series f64, to chan f64) { to = f64(len(from)) }
sequence main() {
    stage reading {
        %go% -> count(%in%, %out%)
        %go% == 2 => idle
    }
    stage idle { %go% == 3 => reading }
}
%go% == 1 => main())");
    p.cycle(1);
    p.cycle(4);
    p.cycle(0, {1, 2});
    EXPECT_EQ(p.cycle(4), (Doubles{2}));
    p.cycle(2);
    p.cycle(0, {3, 4, 5});
    p.cycle(3);
    p.cycle(0, {6});
    EXPECT_EQ(p.cycle(4, {7, 8}), (Doubles{2}));
    p.cycle(0, {9});
    EXPECT_EQ(p.cycle(4, {10}), (Doubles{2}));
}

/// @brief it should write nothing for an empty series.
TEST(ChanSeriesTest, WritesNothingForAnEmptySeries) {
    Program p(R"(
func f(to chan series f64) { to = [] }
%go% -> f(%out%))");
    EXPECT_TRUE(p.cycle(1).empty());
}

/// @brief it should copy a channel of strings and one of booleans.
TEST(ChanSeriesTest, CopiesStringsAndBooleans) {
    const auto copy = [](const std::string &elem) {
        return "func copy(from chan series " + elem + ", to chan series " + elem +
               ") { to = from }\n%in% -> copy(%in%, %out%)";
    };
    Program strings(copy("str"), x::telem::STRING_T);
    const std::vector<std::string> text{"a", "", "日本"};
    strings.ingest("in", x::telem::Series(text));
    EXPECT_EQ(strings.tick(x::telem::MILLISECOND).strings(), text);

    Program booleans(copy("bool"), x::telem::BOOLEAN_T);
    const std::vector<std::uint8_t> flags{1, 0, 1};
    booleans.ingest("in", x::telem::Series(flags, x::telem::BOOLEAN_T));
    EXPECT_EQ(booleans.tick(x::telem::MILLISECOND).values<std::uint8_t>(), flags);
}

}
