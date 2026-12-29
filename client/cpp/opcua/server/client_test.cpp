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

namespace synnax::opcua::server {
/// @brief it should return NOT_FOUND for a key that no server has.
TEST(Client, RetrieveMissing) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.opcua.servers.retrieve(x::uuid::create()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should return no servers for a rack that has none.
TEST(Client, RetrievesByRack) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "opcua_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    const auto servers = ASSERT_NIL_P(
        client.opcua.servers.retrieve(Where{.rack = r.key})
    );
    ASSERT_TRUE(servers.empty());
}

/// @brief it should create a server that a retrieve then returns.
TEST(Client, CreatesServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "opcua_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    Server srv{.rack = r.key, .name = make_unique_name("PLC")};
    srv.connection.endpoint = "opc.tcp://plc:4840";
    ASSERT_NIL(client.opcua.servers.create(srv));
    ASSERT_FALSE(srv.key.is_nil());
    const auto stored = ASSERT_NIL_P(client.opcua.servers.retrieve(srv.key));
    ASSERT_EQ(stored.name, srv.name);
    ASSERT_EQ(stored.rack, r.key);
    ASSERT_EQ(stored.connection.endpoint, "opc.tcp://plc:4840");
}

/// @brief it should refuse a server whose endpoint has an invalid IPv6 host.
TEST(Client, RejectsInvalidServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "opcua_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    Server srv{.rack = r.key, .name = make_unique_name("PLC")};
    srv.connection.endpoint = "opc.tcp://[plc]:4840";
    ASSERT_OCCURRED_AS(client.opcua.servers.create(srv), x::errors::VALIDATION);
}

/// @brief it should apply a dispatch to a created server.
TEST(Client, DispatchesToCreatedServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "opcua_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    Server srv{.rack = r.key, .name = make_unique_name("PLC")};
    srv.connection.endpoint = "opc.tcp://plc:4840";
    ASSERT_NIL(client.opcua.servers.create(srv));
    const auto name = make_unique_name("Renamed");
    ASSERT_NIL_P(client.opcua.servers.dispatch(
        srv.key,
        {set(SetPayload{.path = {"name"}, .value = name})}
    ));
    ASSERT_EQ(ASSERT_NIL_P(client.opcua.servers.retrieve(srv.key)).name, name);
}

/// @brief it should reject a retrieve of one server with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.opcua.servers.retrieve(
            Where{.name = "PLC"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}

/// @brief it should refuse a dispatch to a server that does not exist.
TEST(Client, RejectsDispatchToMissingServer) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.opcua.servers.dispatch(
            x::uuid::create(),
            {set(SetPayload{.path = {"name"}, .value = "Missing"})}
        ),
        x::errors::NOT_FOUND
    );
}

/// @brief it should do nothing for an empty action list.
TEST(Client, DispatchesNoActions) {
    const auto client = new_test_client();
    const auto added = ASSERT_NIL_P(
        client.opcua.servers.dispatch(x::uuid::create(), {})
    );
    ASSERT_TRUE(added.empty());
}

/// @brief it should delete a created server so that a retrieve no longer finds it.
TEST(Client, DeletesServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "opcua_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    Server srv{.rack = r.key, .name = make_unique_name("PLC")};
    srv.connection.endpoint = "opc.tcp://plc:4840";
    ASSERT_NIL(client.opcua.servers.create(srv));
    ASSERT_NIL(client.opcua.servers.del({srv.key}));
    ASSERT_OCCURRED_AS_P(client.opcua.servers.retrieve(srv.key), x::errors::NOT_FOUND);
}

/// @brief it should refuse an action with text that is not valid UTF-8.
TEST(Client, RefusesInvalidUTF8) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.opcua.servers.dispatch(
            x::uuid::create(),
            {set(SetPayload{.path = {"name"}, .value = "\xFF"})}
        ),
        x::errors::VALIDATION
    );
}
}
