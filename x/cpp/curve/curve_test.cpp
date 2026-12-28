// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>
#include <fstream>
#include <limits>
#include <string>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/curve/curve.h"
#include "x/cpp/curve/json.gen.h"
#include "x/cpp/curve/proto.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"

namespace x::curve {
namespace {
/// @brief expects that j parses into a T and that the curve survives JSON and protobuf.
template<typename T>
void expect_round_trip(const x::json::json &j) {
    x::json::Parser parser(j);
    const auto c = parse_curve(parser);
    ASSERT_NIL(parser.error());
    ASSERT_TRUE(std::holds_alternative<T>(c));
    EXPECT_EQ(to_json(c), j);
    const auto pb = ASSERT_NIL_P(to_proto(c));
    const auto decoded = ASSERT_NIL_P(curve_from_proto(pb));
    EXPECT_EQ(to_json(decoded), j);
}

/// @brief returns the numbers of j, which holds NaN as null.
std::vector<double> samples(const x::json::json &j) {
    std::vector<double> out;
    for (const auto &v: j)
        out.push_back(
            v.is_null() ? std::numeric_limits<double>::quiet_NaN() : v.get<double>()
        );
    return out;
}
}

/// @brief it should round trip a linear curve through JSON and protobuf.
TEST(Curve, RoundTripsLinear) {
    expect_round_trip<LinearCurve>(
        {{"type", "linear"}, {"slope", 125.0}, {"offset", -62.5}}
    );
}

/// @brief it should round trip a map curve whose value falls as the reading rises.
TEST(Curve, RoundTripsMap) {
    expect_round_trip<MapCurve>({
        {"type", "map"},
        {"pre_scaled", {{"lower", 0.5}, {"upper", 4.5}}},
        {"scaled", {{"lower", 500.0}, {"upper", 0.0}}},
    });
}

/// @brief it should round trip a table curve with its breakpoints in order.
TEST(Curve, RoundTripsTable) {
    expect_round_trip<TableCurve>({
        {"type", "table"},
        {"breakpoints",
         {{{"pre_scaled", 0.0}, {"scaled", 0.0}},
          {{"pre_scaled", 1.0}, {"scaled", 20.0}}}},
    });
}

/// @brief it should round trip a polynomial curve.
TEST(Curve, RoundTripsPolynomial) {
    expect_round_trip<PolynomialCurve>(
        {{"type", "polynomial"}, {"coeffs", {1.0, 2.0, 3.0}}}
    );
}

/// @brief it should reject a coefficient that is not finite.
TEST(Curve, RejectsNonFiniteCoefficient) {
    x::json::Parser parser(
        x::json::json{
            {"type", "polynomial"},
            {"coeffs", {1.0, std::numeric_limits<double>::infinity()}},
        }
    );
    parse_curve(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
}

/// @brief it should reject a curve of a kind that it does not know.
TEST(Curve, RejectsUnknownType) {
    x::json::Parser parser(x::json::json{{"type", "cubic"}});
    parse_curve(parser);
    ASSERT_OCCURRED_AS(parser.error(), x::errors::VALIDATION);
}

/// @brief it should give the test values that the Core and the Console also give.
TEST(Curve, GivesSharedValues) {
    std::ifstream file("x/testdata/curve/values.json");
    ASSERT_TRUE(file.good());
    const auto cases = x::json::json::parse(file);
    ASSERT_FALSE(cases.empty());
    for (const auto &c: cases) {
        const auto name = c["name"].get<std::string>();
        x::json::Parser parser(c["curve"]);
        const auto curve = parse_curve(parser);
        ASSERT_NIL(parser.error());
        auto got = samples(c["readings"]);
        evaluate(curve, got);
        const auto want = samples(c["values"]);
        ASSERT_EQ(got.size(), want.size()) << name;
        for (std::size_t i = 0; i < want.size(); i++)
            if (std::isnan(want[i]))
                EXPECT_TRUE(std::isnan(got[i])) << name << " at " << i;
            else
                EXPECT_NEAR(got[i], want[i], 1e-9) << name << " at " << i;
    }
}
}
