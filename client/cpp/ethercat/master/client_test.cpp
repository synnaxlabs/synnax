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

namespace synnax::ethercat::master {
namespace {
std::string unique_interface() {
    return "e" + x::uuid::create().to_string().substr(0, 8);
}
}

/// @brief it should create, retrieve, and delete a master.
TEST(Client, CreatesRetrievesAndDeletes) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "ethercat_master_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto m = Master{
        .rack = r.key,
        .name = make_unique_name("Bus"),
        .interface = unique_interface(),
    };
    ASSERT_NIL(client.ethercat.masters.create(m));
    const auto got = ASSERT_NIL_P(client.ethercat.masters.retrieve(m.key));
    ASSERT_EQ(got.interface, m.interface);
    ASSERT_TRUE(got.slaves.empty());
    ASSERT_NIL(client.ethercat.masters.del({m.key}));
    ASSERT_OCCURRED_AS_P(client.ethercat.masters.retrieve(m.key), x::errors::NOT_FOUND);
}

/// @brief it should retrieve masters by a filter.
TEST(Client, RetrievesByFilter) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "ethercat_master_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto m = Master{
        .rack = r.key,
        .name = make_unique_name("Bus"),
        .interface = unique_interface(),
    };
    ASSERT_NIL(client.ethercat.masters.create(m));
    const auto list = ASSERT_NIL_P(
        client.ethercat.masters.retrieve(Where{.interface = m.interface})
    );
    ASSERT_EQ(list.size(), 1);
    ASSERT_EQ(list[0].key, m.key);
}

/// @brief it should reject a retrieve of one master with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.ethercat.masters.retrieve(
            Where{.name = "Bus"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}

/// @brief it should write the bus order of a master through a dispatch.
TEST(Client, DispatchesTheBusOrder) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "ethercat_master_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto m = Master{
        .rack = r.key,
        .name = make_unique_name("Bus"),
        .interface = unique_interface(),
    };
    ASSERT_NIL(client.ethercat.masters.create(m));
    const std::vector order{x::uuid::create(), x::uuid::create()};
    ASSERT_NIL(client.ethercat.masters.dispatch(
        m.key,
        {set(
            SetPayload{
                .path = {"slaves"},
                .value = x::json::json{order[0].to_string(), order[1].to_string()},
            }
        )}
    ));
    const auto got = ASSERT_NIL_P(client.ethercat.masters.retrieve(m.key));
    ASSERT_EQ(got.slaves, order);
    ASSERT_EQ(got.name, m.name);
}

/// @brief it should create a batch of masters and set the key of each.
TEST(Client, CreatesABatch) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "ethercat_master_rack"};
    ASSERT_NIL(client.racks.create(r));
    std::vector masters{
        Master{
            .rack = r.key,
            .name = make_unique_name("A"),
            .interface = unique_interface(),
        },
        Master{
            .rack = r.key,
            .name = make_unique_name("B"),
            .interface = unique_interface(),
        },
    };
    ASSERT_NIL(client.ethercat.masters.create(masters));
    for (const auto &m: masters) {
        const auto got = ASSERT_NIL_P(client.ethercat.masters.retrieve(m.key));
        ASSERT_EQ(got.name, m.name);
        ASSERT_EQ(got.interface, m.interface);
    }
}

/// @brief it should refuse a master whose name is taken, or number the name when the
/// options ask for a free one.
TEST(Client, CreatesWithATakenName) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "ethercat_master_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto first = Master{
        .rack = r.key,
        .name = make_unique_name("Bus"),
        .interface = unique_interface(),
    };
    ASSERT_NIL(client.ethercat.masters.create(first));
    auto again = first;
    again.key = x::uuid::UUID();
    again.interface = unique_interface();
    ASSERT_OCCURRED_AS(client.ethercat.masters.create(again), x::errors::VALIDATION);
    ASSERT_NIL(client.ethercat.masters.create(again, {.rename_if_taken = true}));
    ASSERT_EQ(again.name, first.name + " (1)");
    const auto got = ASSERT_NIL_P(client.ethercat.masters.retrieve(again.key));
    ASSERT_EQ(got.name, again.name);
}

/// @brief it should retrieve the one master that a filter selects.
TEST(Client, RetrievesOneByFilter) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "ethercat_master_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto m = Master{
        .rack = r.key,
        .name = make_unique_name("Bus"),
        .interface = unique_interface(),
    };
    ASSERT_NIL(client.ethercat.masters.create(m));
    const auto got = ASSERT_NIL_P(client.ethercat.masters.retrieve(
        Where{.interface = m.interface},
        x::filter::one
    ));
    ASSERT_EQ(got.key, m.key);
}

/// @brief it should return NOT_FOUND for a dispatch to a key that no master has.
TEST(Client, DispatchToMissingKeyIsNotFound) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS(
        client.ethercat.masters.dispatch(
            x::uuid::create(),
            {set(SetPayload{.path = {"name"}, .value = "Bus"})}
        ),
        x::errors::NOT_FOUND
    );
}

/// @brief it should return VALIDATION for an action that the master cannot hold.
TEST(Client, DispatchOfInvalidActionIsValidation) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "ethercat_master_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto m = Master{
        .rack = r.key,
        .name = make_unique_name("Bus"),
        .interface = unique_interface(),
    };
    ASSERT_NIL(client.ethercat.masters.create(m));
    ASSERT_OCCURRED_AS(
        client.ethercat.masters.dispatch(
            m.key,
            {set(SetPayload{.path = {"slaves"}, .value = "not a list"})}
        ),
        x::errors::VALIDATION
    );
}

/// @brief it should refuse an action with text that is not valid UTF-8.
TEST(Client, RefusesInvalidUTF8) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS(
        client.ethercat.masters.dispatch(
            x::uuid::create(),
            {set(SetPayload{.path = {"name"}, .value = "\xFF"})}
        ),
        x::errors::VALIDATION
    );
}
}
