// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>
#include <limits>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/curve/curve.h"
#include "x/cpp/curve/inverse.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

namespace x::curve {
namespace {
/// @brief expects that the inverse of curve over readings gives back each of a hundred
/// readings in it, and that its values have the given ends.
void expect_inverts(
    const Curve &curve,
    const spatial::ClosedBounds readings,
    const spatial::ClosedBounds values
) {
    const auto inverse = ASSERT_NIL_P(Inverse::make(curve, readings));
    EXPECT_DOUBLE_EQ(inverse.values().lower, values.lower);
    EXPECT_DOUBLE_EQ(inverse.values().upper, values.upper);
    for (int i = 0; i <= 100; i++) {
        const double reading = readings.lower +
                               (readings.upper - readings.lower) * i / 100;
        std::vector value{reading};
        evaluate(curve, value);
        EXPECT_NEAR(inverse.evaluate(value[0]).value(), reading, 1e-9);
    }
}

/// @brief expects that the curve has no inverse over readings, for the reason given.
void expect_refuses(
    const Curve &curve,
    const spatial::ClosedBounds readings,
    const std::string &reason = "the curve does not only rise or only fall in the range"
) {
    const auto [_, err] = Inverse::make(curve, readings);
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    EXPECT_EQ(err.data(), reason);
}
}

/// @brief it should invert a line that rises and one that falls.
TEST(Inverse, InvertsLinear) {
    expect_inverts(LinearCurve{.slope = 50, .offset = -25}, {0, 10}, {-25, 475});
    expect_inverts(LinearCurve{.slope = -50, .offset = 500}, {0, 10}, {0, 500});
}

/// @brief it should invert a map that rises and one that falls, past its points too.
TEST(Inverse, InvertsMap) {
    expect_inverts(
        MapCurve{.pre_scaled = {1, 5}, .scaled = {0, 100}},
        {0, 10},
        {-25, 225}
    );
    expect_inverts(
        MapCurve{.pre_scaled = {1, 5}, .scaled = {100, 0}},
        {1, 5},
        {0, 100}
    );
}

/// @brief it should invert a table that rises and one that falls.
TEST(Inverse, InvertsTable) {
    expect_inverts(
        TableCurve{.breakpoints = {{0, 0}, {5, 20}, {10, 100}}},
        {0, 10},
        {0, 100}
    );
    expect_inverts(
        TableCurve{.breakpoints = {{0, 100}, {5, 20}, {10, 0}}},
        {0, 10},
        {0, 100}
    );
}

/// @brief it should use only the part of a table that is in the range.
TEST(Inverse, InvertsPartOfTable) {
    expect_inverts(
        TableCurve{.breakpoints = {{-5, 50}, {0, 0}, {5, 20}, {10, 100}, {15, 0}}},
        {1, 9},
        {4, 84}
    );
}

/// @brief it should stay on the points of a table that ends inside of the range.
TEST(Inverse, StaysOnPointsOfTable) {
    const auto inverse = ASSERT_NIL_P(
        Inverse::make(
            TableCurve{.breakpoints = {{0.5, 0}, {4.5, 500}}},
            {.lower = 0, .upper = 5}
        )
    );
    EXPECT_DOUBLE_EQ(inverse.values().lower, 0);
    EXPECT_DOUBLE_EQ(inverse.values().upper, 500);
    EXPECT_FALSE(inverse.evaluate(-1).has_value());
    EXPECT_DOUBLE_EQ(inverse.evaluate(0).value(), 0.5);
    EXPECT_DOUBLE_EQ(inverse.evaluate(250).value(), 2.5);
    EXPECT_DOUBLE_EQ(inverse.evaluate(500).value(), 4.5);
    EXPECT_FALSE(inverse.evaluate(501).has_value());
}

/// @brief it should invert polynomials that rise, that fall, and that are a line.
TEST(Inverse, InvertsPolynomial) {
    expect_inverts(PolynomialCurve{.coeffs = {1, 40, 5}}, {0, 10}, {1, 901});
    expect_inverts(PolynomialCurve{.coeffs = {1, -40, -5}}, {0, 10}, {-899, 1});
    expect_inverts(PolynomialCurve{.coeffs = {1, 40}}, {-10, 10}, {-399, 401});
}

/// @brief it should invert the part of a polynomial between two of its turns.
TEST(Inverse, InvertsPolynomialBetweenTurns) {
    // x^3 - 3x turns at -1 and 1.
    const Curve curve = PolynomialCurve{.coeffs = {0, -3, 0, 1}};
    expect_inverts(curve, {-1, 1}, {-2, 2});
    expect_inverts(curve, {1, 3}, {-2, 18});
}

/// @brief it should invert a polynomial whose slope is zero at one reading but does not
/// turn there.
TEST(Inverse, InvertsPolynomialWithFlatPoint) {
    const auto inverse = ASSERT_NIL_P(
        Inverse::make(PolynomialCurve{.coeffs = {0, 0, 0, 1}}, {-2, 2})
    );
    EXPECT_DOUBLE_EQ(inverse.evaluate(-8).value(), -2);
    EXPECT_DOUBLE_EQ(inverse.evaluate(0).value(), 0);
    EXPECT_NEAR(inverse.evaluate(1).value(), 1, 1e-12);
}

/// @brief it should give no reading for a value that no reading in the range gives.
TEST(Inverse, RefusesValuesOutsideRange) {
    const std::vector<Curve> curves = {
        LinearCurve{.slope = 50, .offset = 0},
        LinearCurve{.slope = -50, .offset = 250},
        MapCurve{.pre_scaled = {0, 5}, .scaled = {0, 250}},
        TableCurve{.breakpoints = {{-20, -1000}, {20, 1000}}},
        PolynomialCurve{.coeffs = {0, 50}},
    };
    constexpr double inf = std::numeric_limits<double>::infinity();
    constexpr double nan = std::numeric_limits<double>::quiet_NaN();
    for (const auto &curve: curves) {
        const auto inverse = ASSERT_NIL_P(Inverse::make(curve, {0, 5}));
        for (const double value: {-inf, -1e9, -0.1, 250.1, 1e9, inf, nan})
            EXPECT_FALSE(inverse.evaluate(value).has_value());
    }
}

/// @brief it should give the end of the range for a value that is past it only by a
/// rounding error.
TEST(Inverse, AcceptsRoundingErrors) {
    const auto inverse = ASSERT_NIL_P(
        Inverse::make(LinearCurve{.slope = 100.0 / 3, .offset = 0}, {0, 5})
    );
    EXPECT_EQ(inverse.evaluate(166.666666667).value(), 5);
    EXPECT_EQ(inverse.evaluate(-1e-10).value(), 0);
}

/// @brief it should give the exact ends of the range for the values at the ends.
TEST(Inverse, GivesExactEnds) {
    const auto inverse = ASSERT_NIL_P(
        Inverse::make(
            MapCurve{.pre_scaled = {0.1, 0.7}, .scaled = {3, 100}},
            {0.1, 0.7}
        )
    );
    EXPECT_EQ(inverse.evaluate(inverse.values().lower).value(), 0.1);
    EXPECT_EQ(inverse.evaluate(inverse.values().upper).value(), 0.7);
}

/// @brief it should refuse curves that give one value for more than one reading.
TEST(Inverse, RefusesCurvesThatTurn) {
    expect_refuses(LinearCurve{.slope = 0, .offset = 5}, {0, 10});
    expect_refuses(MapCurve{.pre_scaled = {0, 10}, .scaled = {5, 5}}, {0, 10});
    expect_refuses(TableCurve{.breakpoints = {{0, 0}, {5, 100}, {10, 50}}}, {0, 10});
    expect_refuses(
        TableCurve{.breakpoints = {{0, 0}, {5, 50}, {6, 50}, {10, 100}}},
        {0, 10}
    );
    expect_refuses(PolynomialCurve{.coeffs = {5}}, {0, 10});
    // Its peak is close to the end of the range.
    expect_refuses(PolynomialCurve{.coeffs = {0, 19.98, -1}}, {0, 10});
    // It turns twice, and its ends are apart.
    expect_refuses(PolynomialCurve{.coeffs = {0, -3, 0, 1}}, {-3, 3});
}

/// @brief it should refuse a table with no part in the range.
TEST(Inverse, RefusesTableOutsideRange) {
    expect_refuses(
        TableCurve{.breakpoints = {{6, 0}, {10, 100}}},
        {0, 5},
        "no part of the table is in the range"
    );
}
}
