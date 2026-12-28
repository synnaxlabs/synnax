// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace synnax::scale {
namespace {
/// @brief creates a scale from 0.5 to 4.5 V into 0 to 500 psi, through the HTTP API,
/// because the C++ client only reads scales.
/// @returns the key of the scale.
std::pair<Key, x::errors::Error> create_pressure_scale(const std::string &name) {
    const x::json::json scale{
        {"name", name},
        {"input_unit", "V"},
        {"output_unit", "psi"},
        {"curve",
         {{"type", "map"},
          {"pre_scaled", {{"lower", 0.5}, {"upper", 4.5}}},
          {"scaled", {{"lower", 0}, {"upper", 500}}}}},
        {"serial_number", "88213"},
    };
    const auto [res, err] = post_api(
        "/scale/create",
        x::json::json{{"scales", x::json::json::array({scale})}}
    );
    if (err) return {{}, err};
    return x::uuid::UUID::parse(res.at("scales").at(0).at("key").get<std::string>());
}
}

/// @brief it should retrieve a scale by key with its curve and serial number.
TEST(ScaleClient, RetrievesByKey) {
    const auto client = new_test_client();
    const auto name = make_unique_name("PT-104");
    const auto key = ASSERT_NIL_P(create_pressure_scale(name));
    const auto s = ASSERT_NIL_P(client.scales.retrieve(key));
    ASSERT_EQ(s.key, key);
    ASSERT_EQ(s.name, name);
    ASSERT_EQ(s.input_unit, "V");
    ASSERT_EQ(s.output_unit, "psi");
    ASSERT_EQ(s.serial_number, "88213");
    ASSERT_FALSE(s.due.has_value());
    ASSERT_TRUE(std::holds_alternative<x::curve::MapCurve>(s.curve));
    const auto &curve = std::get<x::curve::MapCurve>(s.curve);
    ASSERT_EQ(curve.pre_scaled.lower, 0.5);
    ASSERT_EQ(curve.pre_scaled.upper, 4.5);
    ASSERT_EQ(curve.scaled.lower, 0);
    ASSERT_EQ(curve.scaled.upper, 500);
}

/// @brief it should retrieve several scales by key and skip a key that no scale has.
TEST(ScaleClient, RetrievesManyByKey) {
    const auto client = new_test_client();
    const auto a = ASSERT_NIL_P(create_pressure_scale(make_unique_name("PT-104")));
    const auto b = ASSERT_NIL_P(create_pressure_scale(make_unique_name("PT-105")));
    const auto scales = ASSERT_NIL_P(client.scales.retrieve({a, b, x::uuid::create()}));
    ASSERT_EQ(scales.size(), 2);
    ASSERT_TRUE(
        (scales[0].key == a && scales[1].key == b) ||
        (scales[0].key == b && scales[1].key == a)
    );
}

/// @brief it should retrieve no scales for no keys.
TEST(ScaleClient, RetrievesNothingForNoKeys) {
    const auto client = new_test_client();
    const auto scales = ASSERT_NIL_P(client.scales.retrieve(std::vector<Key>{}));
    ASSERT_TRUE(scales.empty());
}

/// @brief it should return NOT_FOUND for a key that no scale has.
TEST(ScaleClient, RetrieveMissingKeyNotFound) {
    const auto client = new_test_client();
    const auto key = x::uuid::create();
    const auto [_, err] = client.scales.retrieve(key);
    ASSERT_OCCURRED_AS(err, x::errors::NOT_FOUND);
    ASSERT_EQ(err.data(), "Found no scale where key = \"" + key.to_string() + "\"");
}
}
