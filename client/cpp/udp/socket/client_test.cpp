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

namespace synnax::udp::socket {
/// @brief it should return NOT_FOUND for a key that no socket has.
TEST(Client, RetrieveMissing) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.udp.sockets.retrieve(x::uuid::create()),
        x::errors::NOT_FOUND
    );
}

/// @brief it should create a socket that a retrieve by rack then returns.
TEST(Client, CreatesSocket) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "udp_socket_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto s = Socket{
        .rack = r.key,
        .name = make_unique_name("Telemetry"),
        .local = x::net::BindAddress{.host = "127.0.0.1", .port = 5020},
        .remote = x::net::Endpoint{.host = "10.0.0.5", .port = 6000},
    };
    ASSERT_NIL(client.udp.sockets.create(s));
    ASSERT_FALSE(s.key.is_nil());
    const auto sockets = ASSERT_NIL_P(
        client.udp.sockets.retrieve(Where{.rack = r.key})
    );
    ASSERT_EQ(sockets.size(), 1);
    ASSERT_EQ(sockets[0].key, s.key);
    ASSERT_EQ(sockets[0].name, s.name);
    ASSERT_EQ(sockets[0].local.host, "127.0.0.1");
    ASSERT_EQ(sockets[0].local.port, 5020);
    ASSERT_TRUE(sockets[0].remote.has_value());
    ASSERT_EQ(sockets[0].remote.value().host, "10.0.0.5");
    ASSERT_EQ(sockets[0].remote.value().port, 6000);
}

/// @brief it should keep an absent local host and port through a round trip.
TEST(Client, CreatesSocketThatBindsEveryInterface) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "udp_socket_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto s = Socket{
        .rack = r.key,
        .name = make_unique_name("Downlink"),
        .remote = x::net::Endpoint{.host = "10.0.0.5", .port = 6000},
    };
    ASSERT_NIL(client.udp.sockets.create(s));
    const auto got = ASSERT_NIL_P(client.udp.sockets.retrieve(s.key));
    ASSERT_FALSE(got.local.host.has_value());
    ASSERT_FALSE(got.local.port.has_value());
}

/// @brief it should refuse a socket with no local port and no remote.
TEST(Client, RejectsSocketWithNoPortAndNoRemote) {
    const auto client = new_test_client();
    auto r = rack::Rack{.name = "udp_socket_rack"};
    ASSERT_NIL(client.racks.create(r));
    auto s = Socket{.rack = r.key, .name = "Listener"};
    ASSERT_OCCURRED_AS(client.udp.sockets.create(s), x::errors::VALIDATION);
}

/// @brief it should reject a retrieve of one socket with a limit.
TEST(Client, RejectsLimitOnRetrieveOne) {
    const auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        client.udp.sockets.retrieve(
            Where{.name = "Telemetry"},
            x::filter::one,
            RetrieveOptions{.limit = 1}
        ),
        x::errors::VALIDATION
    );
}
}
