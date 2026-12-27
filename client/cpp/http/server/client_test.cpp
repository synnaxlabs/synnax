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

namespace synnax::http::server {
/// @brief it should return NOT_FOUND for a key that no server has.
TEST(Client, RetrieveMissing) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.http.servers.retrieve(x::uuid::create()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should create a server that a retrieve by rack then returns.
TEST(Client, CreatesServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "http_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    Server srv{.rack = r.key, .name = make_unique_name("API")};
    srv.address.host = "api.local";
    ASSERT_NIL(client.http.servers.create(srv));
    ASSERT_FALSE(srv.key.is_nil());
    const auto servers = ASSERT_NIL_P(
        client.http.servers.retrieve(Where{.rack = r.key})
    );
    ASSERT_EQ(servers.size(), 1);
    ASSERT_EQ(servers[0].key, srv.key);
    ASSERT_EQ(servers[0].name, srv.name);
    ASSERT_EQ(servers[0].address.host, "api.local");
}

/// @brief it should set the server to the normalized one that the Core stores.
TEST(Client, CreateSetsStoredServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "http_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    const auto ch = create_virtual_channel(
        client,
        x::telem::FLOAT64_T,
        "http_server_valve"
    );
    Server srv{.rack = r.key, .name = make_unique_name("API")};
    srv.address.host = "api.local";
    srv.writes.push_back(
        Write{
            .key = "valve",
            .request = Request{.method = ::x::http::METHOD_PUT, .path = "valve"},
            .channel = ch.key,
        }
    );
    ASSERT_NIL(client.http.servers.create(srv));
    ASSERT_EQ(srv.writes.at(0).request.path, "/valve");
}

/// @brief it should refuse a server whose base path does not start with a slash.
TEST(Client, RejectsInvalidServer) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "http_server_rack"};
    ASSERT_NIL(client.racks.create(r));
    Server srv{.rack = r.key, .name = "API", .base_path = "v1"};
    srv.address.host = "api.local";
    ASSERT_OCCURRED_AS(client.http.servers.create(srv), x::errors::VALIDATION);
}

/// @brief it should reject a retrieve of one server with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.http.servers.retrieve(
            Where{.name = "API"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}
}
