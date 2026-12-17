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

namespace synnax::modbus::server {
namespace {
Server tcp_server(const rack::Key rack) {
    TCPConnection conn;
    conn.address.host = "plc.local";
    return Server{.rack = rack, .name = "PLC", .connection = conn};
}
}

/// @brief it should return NOT_FOUND for a key that no server has.
TEST(Client, RetrieveMissing) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.modbus.servers.retrieve(x::uuid::create()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should create a server that a retrieve by rack then returns.
TEST(Client, CreatesServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "modbus_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto srv = tcp_server(r.key);
    ASSERT_NIL(client.modbus.servers.create(srv));
    ASSERT_FALSE(srv.key.is_nil());
    const auto servers = ASSERT_NIL_P(
        client.modbus.servers.retrieve(Where{.rack = r.key})
    );
    ASSERT_EQ(servers.size(), 1);
    ASSERT_EQ(servers[0].key, srv.key);
    ASSERT_EQ(servers[0].name, "PLC");
    const auto &conn = std::get<TCPConnection>(servers[0].connection);
    ASSERT_EQ(conn.address.host, "plc.local");
}

/// @brief it should keep the write bindings of a server through a round trip.
TEST(Client, CreatesServerWithWrites) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "modbus_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    const auto ch = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("modbus_server_valve"),
        x::telem::FLOAT64_T,
        true
    ));
    auto srv = tcp_server(r.key);
    HoldingRegisterWriteLocation loc;
    loc.address = 40;
    BitWriteValue value;
    value.bit = 3;
    loc.value = value;
    srv.writes.push_back(Write{.key = "valve", .location = loc, .channel = ch.key});
    ASSERT_NIL(client.modbus.servers.create(srv));
    const auto got = ASSERT_NIL_P(client.modbus.servers.retrieve(srv.key));
    ASSERT_EQ(got.writes.size(), 1);
    ASSERT_EQ(got.writes[0].key, "valve");
    ASSERT_EQ(got.writes[0].channel, ch.key);
    const auto &got_loc = std::get<HoldingRegisterWriteLocation>(
        got.writes[0].location
    );
    ASSERT_EQ(got_loc.address, 40);
    ASSERT_EQ(std::get<BitWriteValue>(got_loc.value).bit, 3);
}

/// @brief it should refuse a server that has no name.
TEST(Client, RejectsInvalidServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "modbus_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto srv = tcp_server(r.key);
    srv.name = "";
    ASSERT_OCCURRED_AS(client.modbus.servers.create(srv), x::errors::VALIDATION);
}

/// @brief it should reject a retrieve of one server with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.modbus.servers.retrieve(
            Where{.name = "PLC"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}
}
