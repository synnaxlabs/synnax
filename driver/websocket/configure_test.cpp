// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/certificate/types.gen.h"
#include "client/cpp/http/auth/types.gen.h"
#include "client/cpp/http/server/types.gen.h"
#include "client/cpp/rack/types.gen.h"
#include "client/cpp/secret/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "client/cpp/tls/types.gen.h"
#include "client/cpp/websocket/server/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/secret/secret.h"
#include "driver/websocket/websocket.h"

namespace driver::websocket {
namespace http_auth = ::synnax::http::auth;

namespace {
/// @returns the key of a new secret in the Core. The C++ client writes secrets only as
/// the private keys of stored certificates.
synnax::secret::Key create_secret(synnax::Synnax &client) {
    synnax::certificate::Certificate c = synnax::certificate::StoredCertificate{};
    auto &stored = std::get<synnax::certificate::StoredCertificate>(c);
    stored.name = "websocket " + x::uuid::create().to_string();
    stored.pem = x::x509::testutil::CERTIFICATE;
    EXPECT_NIL(client.certificates.create(c, x::x509::testutil::KEY));
    return std::get<synnax::certificate::StoredCertificate>(c).private_key.value();
}

/// @returns a reader of the secrets that a new rack may read, which include secret.
/// Only a rack reads secrets, and only those that a server on the rack names. The
/// grant comes from an HTTP server, which the Core stores on any version.
secret::Reader rack_reader(synnax::Synnax &client, const synnax::secret::Key &secret) {
    auto rack = synnax::rack::Rack{
        .name = "websocket " + x::uuid::create().to_string()
    };
    EXPECT_NIL(client.racks.create(rack));
    synnax::http::server::Server server{
        .rack = rack.key,
        .name = "grant",
        .address = {.host = "example.com"},
        .auth = http_auth::BearerAuth{.token = secret},
    };
    EXPECT_NIL(client.http.servers.create(server));
    return secret::Reader(
        std::make_shared<synnax::Synnax>(rack_client_config(client, rack.key)),
        secret::Config{.rack = rack.key}
    );
}
}

/// @brief it should put the login of a server in its headers or its query, after the
/// headers and the query of the server, and leave the query out of the address.
TEST(ReadConfig, AddsLoginToHeadersAndQuery) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto key = create_secret(*client);
    const auto reader = rack_reader(*client, key);
    const auto value = ASSERT_NIL_P(reader.read({key})).at(key);
    synnax::websocket::server::Server server{
        .name = "feed",
        .transport = synnax::tls::PlaintextTransport{},
        .address = {.host = "10.0.0.5", .port = 8080},
        .query = {{.parameter = "topic", .value = "temps"}},
        .auth = http_auth::BearerAuth{.token = key},
        .headers = {
            {.name = "Authorization", .value = "replaced"},
            {.name = "X-Feed", .value = "1"},
        },
    };
    const auto bearer = ASSERT_NIL_P(read_config(server, reader));
    EXPECT_EQ(
        bearer.headers,
        (std::vector<std::string>{"Authorization: Bearer " + value, "X-Feed: 1"})
    );
    EXPECT_EQ(bearer.url, "ws://10.0.0.5:8080/?topic=temps");
    server.auth = http_auth::APIKeyQueryParamAuth{.key = key, .parameter = "api_key"};
    const auto query = ASSERT_NIL_P(read_config(server, reader));
    EXPECT_TRUE(query.url.starts_with("ws://10.0.0.5:8080/?topic=temps&api_key="));
    EXPECT_FALSE(query.url.contains('\n'));
    EXPECT_EQ(query.address, "ws://10.0.0.5:8080/");
}

/// @brief it should return the error of a login secret that does not exist.
TEST(ReadConfig, ReturnsErrorOfMissingSecret) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::websocket::server::Server server{
        .address = {.host = "feed.local"},
        .auth = http_auth::BearerAuth{.token = x::uuid::create()},
    };
    ASSERT_OCCURRED_AS_P(
        read_config(server, rack_reader(*client, create_secret(*client))),
        x::errors::NOT_FOUND
    );
}
}
