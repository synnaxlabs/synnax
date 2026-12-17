// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <set>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace synnax::enumeration {
namespace {
/// @brief the keys of the built-in valve and pump enumerations, which every Core has.
constexpr const char *VALVE_KEY = "0fdb5bf9-8929-4839-84f4-5bc0cda63344";
constexpr const char *PUMP_KEY = "21709d6c-c7a8-41ca-89d0-6e946236491e";
}

/// @brief it should retrieve an enumeration by key with its entries.
TEST(EnumerationClient, RetrievesByKey) {
    const auto client = new_test_client();
    const auto valve = ASSERT_NIL_P(x::uuid::UUID::parse(VALVE_KEY));
    const auto e = ASSERT_NIL_P(client.enumerations.retrieve(valve));
    ASSERT_EQ(e.key, valve);
    ASSERT_EQ(e.name, "Valve");
    ASSERT_EQ(e.entries.size(), 2);
    ASSERT_EQ(e.entries[0].key, "closed");
    ASSERT_EQ(e.entries[0].value, 0);
    ASSERT_EQ(e.entries[0].name, "Closed");
    ASSERT_EQ(e.entries[1].key, "open");
    ASSERT_EQ(e.entries[1].value, 1);
    ASSERT_EQ(e.entries[1].name, "Open");
}

/// @brief it should retrieve several enumerations by key.
TEST(EnumerationClient, RetrievesManyByKey) {
    const auto client = new_test_client();
    const auto valve = ASSERT_NIL_P(x::uuid::UUID::parse(VALVE_KEY));
    const auto pump = ASSERT_NIL_P(x::uuid::UUID::parse(PUMP_KEY));
    const auto enums = ASSERT_NIL_P(client.enumerations.retrieve({valve, pump}));
    std::set<std::string> keys;
    for (const auto &e: enums)
        keys.insert(e.key.to_string());
    ASSERT_EQ(keys, (std::set<std::string>{VALVE_KEY, PUMP_KEY}));
}

/// @brief it should retrieve no enumerations for no keys.
TEST(EnumerationClient, RetrievesNothingForNoKeys) {
    const auto client = new_test_client();
    const auto enums = ASSERT_NIL_P(client.enumerations.retrieve(std::vector<Key>{}));
    ASSERT_TRUE(enums.empty());
}

/// @brief it should return NOT_FOUND for a key that no enumeration has.
TEST(EnumerationClient, RetrieveMissingKeyNotFound) {
    const auto client = new_test_client();
    const auto key = x::uuid::create();
    const auto [_, err] = client.enumerations.retrieve(key);
    ASSERT_OCCURRED_AS(err, x::errors::NOT_FOUND);
    ASSERT_EQ(
        err.data(),
        "Found no enumeration where key = \"" + key.to_string() + "\""
    );
}
}
