// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::logix::controller {
namespace {
rack::Rack new_rack() {
    return rack::Rack{
        .name = "logix_controller_rack",
        .integrations = {rack::INTEGRATION_LOGIX}
    };
}

Controller new_controller(const rack::Key rack) {
    return Controller{
        .rack = rack,
        .name = make_unique_name("PLC"),
        .address = {.host = "plc.local"}
    };
}
}

/// @brief it should return NOT_FOUND for a key that no controller has.
TEST(Client, RetrieveMissing) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.logix.controllers.retrieve(x::uuid::create()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should create a controller that a retrieve by rack then returns.
TEST(Client, CreatesController) {
    const auto client = new_test_client();
    auto r = new_rack();
    ASSERT_NIL(client.racks.create(r));
    auto c = new_controller(r.key);
    ASSERT_NIL(client.logix.controllers.create(c));
    ASSERT_FALSE(c.key.is_nil());
    const auto controllers = ASSERT_NIL_P(
        client.logix.controllers.retrieve(Where{.rack = r.key})
    );
    ASSERT_EQ(controllers.size(), 1);
    ASSERT_EQ(controllers[0].key, c.key);
    ASSERT_EQ(controllers[0].name, c.name);
    ASSERT_EQ(controllers[0].address.host, "plc.local");
    ASSERT_EQ(controllers[0].path, "1,0");
}

/// @brief it should keep the write bindings of a controller through a round trip.
TEST(Client, CreatesControllerWithWrites) {
    const auto client = new_test_client();
    auto r = new_rack();
    ASSERT_NIL(client.racks.create(r));
    const auto ch = create_virtual_channel(
        client,
        x::telem::FLOAT64_T,
        "logix_controller_valve"
    );
    auto c = new_controller(r.key);
    const auto key = std::to_string(ch.key);
    c.writes.push_back(Write{.key = key, .tag = "Valve", .channel = ch.key});
    ASSERT_NIL(client.logix.controllers.create(c));
    const auto got = ASSERT_NIL_P(client.logix.controllers.retrieve(c.key));
    ASSERT_EQ(got.writes.size(), 1);
    ASSERT_EQ(got.writes[0].key, key);
    ASSERT_EQ(got.writes[0].channel, ch.key);
    ASSERT_EQ(got.writes[0].tag, "Valve");
}

/// @brief it should refuse a controller that has no name.
TEST(Client, RejectsInvalidController) {
    const auto client = new_test_client();
    auto r = new_rack();
    ASSERT_NIL(client.racks.create(r));
    auto c = new_controller(r.key);
    c.name = "";
    ASSERT_OCCURRED_AS(client.logix.controllers.create(c), x::errors::VALIDATION);
}

/// @brief it should reject a retrieve of one controller with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.logix.controllers.retrieve(
            Where{.name = "PLC"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}
}
