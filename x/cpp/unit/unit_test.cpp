// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <fstream>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/json/json.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/unit/constants.gen.h"
#include "x/cpp/unit/unit.h"

namespace x::unit {
namespace {
/// @returns the conversion between two units of one kind.
Conversion conversion(const std::string &from, const std::string &to) {
    const auto *a = find(from);
    const auto *b = find(to);
    EXPECT_NE(a, nullptr) << from;
    EXPECT_NE(b, nullptr) << to;
    const auto c = Conversion::between(*a, *b);
    EXPECT_TRUE(c.has_value()) << from << " to " << to;
    return c.value();
}

}

/// @brief it should find each unit of the list by its symbol and by each alias.
TEST(Unit, FindsSymbolsAndAliases) {
    for (const auto &u: units()) {
        ASSERT_NE(find(u.symbol), nullptr) << u.symbol;
        EXPECT_EQ(find(u.symbol)->symbol, u.symbol);
        for (const auto &alias: u.aliases) {
            ASSERT_NE(find(alias), nullptr) << alias;
            EXPECT_EQ(find(alias)->symbol, u.symbol);
        }
    }
}

/// @brief it should find no unit for text that is not in the list.
TEST(Unit, FindsNothingForOtherText) {
    EXPECT_EQ(find(""), nullptr);
    EXPECT_EQ(find("widgets"), nullptr);
}

/// @brief it should give the exact answer that the Core also gives.
TEST(Conversion, GivesTheExactAnswer) {
    std::ifstream file("x/testdata/unit/convert.json");
    ASSERT_TRUE(file.good());
    const auto cases = x::json::json::parse(file);
    ASSERT_FALSE(cases.empty());
    for (const auto &c: cases)
        EXPECT_EQ(
            conversion(c["from"], c["to"]).value(c["value"]),
            c["expected"].get<double>()
        ) << c["name"];
}

/// @brief it should convert between units whose ratio is not a round number.
TEST(Conversion, ConvertsAcrossSystems) {
    EXPECT_DOUBLE_EQ(conversion("psi", "bar").value(100), 6.894757293168361);
    EXPECT_DOUBLE_EQ(conversion("bar", "psi").value(50), 725.188688651046);
    EXPECT_DOUBLE_EQ(conversion("K", "°F").value(0), -459.67);
    EXPECT_DOUBLE_EQ(conversion("rpm", "°/s").value(1), 6);
}

/// @brief it should refuse two units that measure different quantities.
TEST(Conversion, RefusesTwoKinds) {
    EXPECT_FALSE(Conversion::between(*find("psi"), *find("psig")).has_value());
    EXPECT_FALSE(Conversion::between(*find("lb"), *find("lbf")).has_value());
    EXPECT_FALSE(Conversion::between(*find("°C"), *find("Δ°C")).has_value());
}

/// @brief it should convert a float32 series into a new buffer, so a series that shares
/// the old buffer keeps its samples.
TEST(Conversion, ConvertsAFloat32SeriesIntoANewBuffer) {
    telem::Series source(std::vector<float>{0, 100});
    source.alignment = telem::Alignment(3, 4);
    source.unit_key = 2;
    const auto shared = source.shallow_copy();
    const auto out = conversion("°C", "°F").series(shared);
    EXPECT_EQ(out.data_type(), telem::FLOAT32_T);
    EXPECT_EQ(out.values<float>(), (std::vector<float>{32, 212}));
    EXPECT_EQ(out.alignment, telem::Alignment(3, 4));
    EXPECT_EQ(out.unit_key, 2);
    EXPECT_EQ(source.values<float>(), (std::vector<float>{0, 100}));
}

/// @brief it should give a float32 within half a step of the sample from a whole number
/// that number, and keep a fraction that is further from it.
TEST(Conversion, GivesAFloat32TheWholeNumberItStandsFor) {
    const auto convert = [](const float v, const char *from, const char *to) {
        const telem::Series source(std::vector<float>{v});
        return conversion(from, to).series(source).at<float>(0);
    };
    EXPECT_EQ(convert(4.2F, "bar", "kPa"), 420);
    EXPECT_EQ(convert(4.3F, "bar", "kPa"), 430);
    EXPECT_EQ(convert(33.8F, "°F", "°C"), 1);
    EXPECT_EQ(convert(1.9999999F, "bar", "kPa"), 200);
    EXPECT_EQ(convert(118.149979F, "K", "°F"), -247.000046F);
}

/// @brief it should give float64 for an integer series, so no fraction is lost.
TEST(Conversion, WidensAnIntegerSeries) {
    const auto out = conversion("mV", "V").series(
        telem::Series(std::vector<std::int16_t>{4700, -5})
    );
    EXPECT_EQ(out.data_type(), telem::FLOAT64_T);
    EXPECT_EQ(out.values<double>(), (std::vector<double>{4.7, -0.005}));
}

/// @brief it should leave a series that measures nothing as it is.
TEST(Conversion, KeepsASeriesThatMeasuresNothing) {
    const telem::Series source(std::vector<std::string>{"on", "off"});
    const auto out = conversion("mV", "V").series(source);
    EXPECT_EQ(out.data_type(), telem::STRING_T);
    EXPECT_EQ(out.strings(), (std::vector<std::string>{"on", "off"}));
}

/// @brief it should give a unit to number types only.
TEST(Measures, IsTrueForNumbersOnly) {
    for (const auto &dt:
         {telem::FLOAT64_T,
          telem::FLOAT32_T,
          telem::INT64_T,
          telem::INT32_T,
          telem::INT16_T,
          telem::INT8_T,
          telem::UINT64_T,
          telem::UINT32_T,
          telem::UINT16_T,
          telem::UINT8_T})
        EXPECT_TRUE(measures(dt)) << dt.name();
    for (const auto &dt:
         {telem::BOOLEAN_T,
          telem::TIMESTAMP_T,
          telem::UUID_T,
          telem::STRING_T,
          telem::JSON_T})
        EXPECT_FALSE(measures(dt)) << dt.name();
}
}
