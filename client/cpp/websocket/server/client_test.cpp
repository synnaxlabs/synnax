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

namespace synnax::websocket::server {
namespace {
Server feed_server(const rack::Key rack) {
    return Server{
        .rack = rack,
        .name = make_unique_name("Feed"),
        .address = x::net::Address{.host = "feed.local", .port = 4001},
    };
}
}

/// @brief it should return NOT_FOUND for a key that no server has.
TEST(Client, RetrieveMissing) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.websocket.servers.retrieve(x::uuid::create()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should create a server that a retrieve by rack then returns.
TEST(Client, CreatesServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "websocket_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto srv = feed_server(r.key);
    ASSERT_NIL(client.websocket.servers.create(srv));
    ASSERT_FALSE(srv.key.is_nil());
    const auto servers = ASSERT_NIL_P(
        client.websocket.servers.retrieve(Where{.rack = r.key})
    );
    ASSERT_EQ(servers.size(), 1);
    ASSERT_EQ(servers[0].key, srv.key);
    ASSERT_EQ(servers[0].name, srv.name);
    ASSERT_EQ(servers[0].address.host, "feed.local");
    ASSERT_EQ(servers[0].address.port, 4001);
}

/// @brief it should retrieve a created server by its key.
TEST(Client, RetrievesServerByKey) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "websocket_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto srv = feed_server(r.key);
    ASSERT_NIL(client.websocket.servers.create(srv));
    const auto got = ASSERT_NIL_P(client.websocket.servers.retrieve(srv.key));
    ASSERT_EQ(got.key, srv.key);
    ASSERT_EQ(got.rack, r.key);
    ASSERT_EQ(got.name, srv.name);
}

/// @brief it should refuse a server that has no name.
TEST(Client, RejectsInvalidServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "websocket_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto srv = feed_server(r.key);
    srv.name = "";
    ASSERT_OCCURRED_AS(client.websocket.servers.create(srv), x::errors::VALIDATION);
}

/// @brief it should reject a retrieve of one server with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.websocket.servers.retrieve(
            Where{.name = "Feed"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}
}
