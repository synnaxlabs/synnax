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
Controller new_controller(const rack::Key rack) {
    return Controller{.rack = rack, .name = "PLC", .address = {.host = "plc.local"}};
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
    auto r = rack::Rack{.name = "logix_controller_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto srv = new_controller(r.key);
    ASSERT_NIL(client.logix.controllers.create(srv));
    ASSERT_FALSE(srv.key.is_nil());
    const auto controllers = ASSERT_NIL_P(
        client.logix.controllers.retrieve(Where{.rack = r.key})
    );
    ASSERT_EQ(controllers.size(), 1);
    ASSERT_EQ(controllers[0].key, srv.key);
    ASSERT_EQ(controllers[0].name, "PLC");
    ASSERT_EQ(controllers[0].address.host, "plc.local");
    ASSERT_EQ(controllers[0].path, "1,0");
}

/// @brief it should keep the write bindings of a controller through a round trip.
TEST(Client, CreatesControllerWithWrites) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "logix_controller_rack"};
    ASSERT_NIL(client.racks.create(r));
    const auto ch = create_virtual_channel(
        client,
        x::telem::FLOAT64_T,
        "logix_controller_valve"
    );
    auto srv = new_controller(r.key);
    const auto key = std::to_string(ch.key);
    srv.writes.push_back(Write{.key = key, .tag = "Valve", .channel = ch.key});
    ASSERT_NIL(client.logix.controllers.create(srv));
    const auto got = ASSERT_NIL_P(client.logix.controllers.retrieve(srv.key));
    ASSERT_EQ(got.writes.size(), 1);
    ASSERT_EQ(got.writes[0].key, key);
    ASSERT_EQ(got.writes[0].channel, ch.key);
    ASSERT_EQ(got.writes[0].tag, "Valve");
}

/// @brief it should refuse a controller that has no name.
TEST(Client, RejectsInvalidController) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "logix_controller_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto srv = new_controller(r.key);
    srv.name = "";
    ASSERT_OCCURRED_AS(client.logix.controllers.create(srv), x::errors::VALIDATION);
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
