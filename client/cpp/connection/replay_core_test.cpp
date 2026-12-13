// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <unordered_map>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"

namespace synnax::connection {
/// @brief it should allow the reads and keyed creates that the test Core lists.
TEST(CheckerReplayTest, FollowsTheCore) {
    const std::unordered_map<std::string, std::string> none;
    const std::unordered_map<std::string, std::string> key = {
        {"idempotency-key", "\"8e03978e-40d5-43e8-bc93-6e0a2d1b6d4b\""},
    };
    const auto client = new_test_client();
    const auto r = client.connectivity->routes();
    EXPECT_TRUE(r->allows("/channel/retrieve", none));
    EXPECT_FALSE(r->allows("/channel/create", none));
    EXPECT_TRUE(r->allows("/channel/create", key));
    EXPECT_FALSE(r->allows("/channel/delete", key));
    EXPECT_FALSE(r->allows("/connectivity/check", none));
}
}
