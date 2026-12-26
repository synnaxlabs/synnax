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

namespace synnax::ethercat::slave {
namespace {
master::Master create_master(const Synnax &client) {
    auto r = rack::Rack{.name = "ethercat_slave_rack"};
    EXPECT_NIL(client.racks.create(r));
    auto m = master::Master{
        .rack = r.key,
        .name = make_unique_name("Bus"),
        .interface = "e" + x::uuid::create().to_string().substr(0, 8),
    };
    EXPECT_NIL(client.ethercat.masters.create(m));
    return m;
}

Slave new_slave(const master::Master &m, const std::uint32_t serial) {
    return Slave{
        .rack = m.rack,
        .name = make_unique_name("EL3102"),
        .serial = serial,
        .vendor_id = 2,
        .product_code = 0x0C1E3052,
        .master = m.key,
    };
}
}

/// @brief it should create, retrieve, and delete a slave.
TEST(Client, CreatesRetrievesAndDeletes) {
    const auto client = new_test_client();
    const auto m = create_master(client);
    auto s = new_slave(m, 1);
    ASSERT_NIL(client.ethercat.slaves.create(s));
    ASSERT_FALSE(s.key.is_nil());
    const auto got = ASSERT_NIL_P(client.ethercat.slaves.retrieve(s.key));
    ASSERT_EQ(got.name, s.name);
    ASSERT_EQ(got.serial, 1U);
    ASSERT_EQ(got.product_code, 0x0C1E3052U);
    ASSERT_EQ(got.master, m.key);
    ASSERT_NIL(client.ethercat.slaves.del({s.key}));
    ASSERT_OCCURRED_AS_P(client.ethercat.slaves.retrieve(s.key), x::errors::NOT_FOUND);
}

/// @brief it should create a batch of slaves and set the key of each.
TEST(Client, CreatesABatch) {
    const auto client = new_test_client();
    const auto m = create_master(client);
    std::vector slaves{new_slave(m, 1), new_slave(m, 2)};
    ASSERT_NIL(client.ethercat.slaves.create(slaves));
    for (const auto &s: slaves) {
        const auto got = ASSERT_NIL_P(client.ethercat.slaves.retrieve(s.key));
        ASSERT_EQ(got.serial, s.serial);
    }
}

/// @brief it should refuse a slave whose name is taken, or number the name when the
/// options ask for a free one.
TEST(Client, CreatesWithATakenName) {
    const auto client = new_test_client();
    auto first = new_slave(create_master(client), 1);
    ASSERT_NIL(client.ethercat.slaves.create(first));
    auto again = first;
    again.key = x::uuid::UUID();
    again.serial = 2;
    ASSERT_OCCURRED_AS(client.ethercat.slaves.create(again), x::errors::VALIDATION);
    ASSERT_NIL(client.ethercat.slaves.create(again, {.rename_if_taken = true}));
    ASSERT_EQ(again.name, first.name + " (1)");
    const auto got = ASSERT_NIL_P(client.ethercat.slaves.retrieve(again.key));
    ASSERT_EQ(got.name, again.name);
}

/// @brief it should retrieve the slaves on the bus of a master.
TEST(Client, RetrievesByFilter) {
    const auto client = new_test_client();
    const auto m = create_master(client);
    std::vector slaves{new_slave(m, 1), new_slave(m, 2)};
    ASSERT_NIL(client.ethercat.slaves.create(slaves));
    const auto list = ASSERT_NIL_P(
        client.ethercat.slaves.retrieve(Where{.master = m.key})
    );
    ASSERT_EQ(list.size(), 2U);
}

/// @brief it should retrieve the one slave that a filter selects.
TEST(Client, RetrievesOneByFilter) {
    const auto client = new_test_client();
    const auto m = create_master(client);
    std::vector slaves{new_slave(m, 1), new_slave(m, 2)};
    ASSERT_NIL(client.ethercat.slaves.create(slaves));
    const auto got = ASSERT_NIL_P(client.ethercat.slaves.retrieve(
        Where{.serial = 2} && Where{.master = m.key},
        x::filter::one
    ));
    ASSERT_EQ(got.key, slaves[1].key);
}

/// @brief it should return NOT_FOUND for a dispatch to a key that no slave has.
TEST(Client, DispatchToMissingKeyIsNotFound) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS(
        client.ethercat.slaves.dispatch(
            x::uuid::create(),
            {set(SetPayload{.path = {"name"}, .value = "EL3102"})}
        ),
        x::errors::NOT_FOUND
    );
}

/// @brief it should apply a dispatched action to a slave.
TEST(Client, DispatchesAnAction) {
    const auto client = new_test_client();
    const auto m = create_master(client);
    auto s = new_slave(m, 1);
    ASSERT_NIL(client.ethercat.slaves.create(s));
    const auto name = make_unique_name("Thermocouples");
    ASSERT_NIL(client.ethercat.slaves.dispatch(
        s.key,
        {set(SetPayload{.path = {"name"}, .value = name})}
    ));
    const auto got = ASSERT_NIL_P(client.ethercat.slaves.retrieve(s.key));
    ASSERT_EQ(got.name, name);
    ASSERT_EQ(got.serial, 1U);
}

/// @brief it should return VALIDATION for an action that the slave cannot hold.
TEST(Client, DispatchOfInvalidActionIsValidation) {
    const auto client = new_test_client();
    const auto m = create_master(client);
    auto s = new_slave(m, 1);
    ASSERT_NIL(client.ethercat.slaves.create(s));
    ASSERT_OCCURRED_AS(
        client.ethercat.slaves
            .dispatch(s.key, {set(SetPayload{.path = {"name"}, .value = ""})}),
        x::errors::VALIDATION
    );
}

/// @brief it should reject a retrieve of one slave with a limit or a cursor.
TEST(Client, RejectsPagingOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.ethercat.slaves.retrieve(
            Where{.name = "EL3102"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS_P(
        client.ethercat.slaves.retrieve(
            Where{.name = "EL3102"},
            x::filter::one,
            RetrieveOptions{.after = Cursor{}}
        ),
        x::errors::VALIDATION
    );
}

/// @brief it should return MULTIPLE_RESULTS when more than one slave matches a
/// retrieve of one.
TEST(Client, RetrieveOneOfManyIsMultipleResults) {
    const auto client = new_test_client();
    const auto m = create_master(client);
    std::vector slaves{new_slave(m, 1), new_slave(m, 2)};
    ASSERT_NIL(client.ethercat.slaves.create(slaves));
    ASSERT_OCCURRED_AS_P(
        client.ethercat.slaves.retrieve(Where{.master = m.key}, x::filter::one),
        x::errors::MULTIPLE_RESULTS
    );
}

/// @brief it should refuse an action with text that is not valid UTF-8.
TEST(Client, RefusesInvalidUTF8) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS(
        client.ethercat.slaves.dispatch(
            x::uuid::create(),
            {set(SetPayload{.path = {"name"}, .value = "\xFF"})}
        ),
        x::errors::VALIDATION
    );
}
}
