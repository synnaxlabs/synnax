// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <limits>
#include <string>
#include <variant>

#include "gtest/gtest.h"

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
}
