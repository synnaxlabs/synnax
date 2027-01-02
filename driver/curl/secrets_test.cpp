// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <fstream>
#include <memory>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/http/auth/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "client/cpp/tls/types.gen.h"
#include "x/cpp/base64/base64.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/curl/secrets.h"
#include "driver/secret/secret.h"
#include "driver/secret/testutil/testutil.h"

namespace driver::curl {
namespace http_auth = ::synnax::http::auth;

namespace {
/// @returns a reader that no read reaches the Core through.
secret::Reader offline_reader() {
    return secret::Reader(nullptr, secret::Config{});
}

/// @brief stores an HTTP server on a new rack that logs in with auth and connects over
/// tls, so that the rack may read the secrets and certificates they name.
/// @returns a reader that signs in as the rack.
secret::Reader store_on_rack(
    synnax::Synnax &client,
    const http_auth::Auth &auth,
    const synnax::tls::Transport &tls = synnax::tls::PlaintextTransport{}
) {
    auto rack = synnax::rack::Rack{.name = "curl " + x::uuid::create().to_string()};
    EXPECT_NIL(client.racks.create(rack));
    synnax::http::server::Server server{
        .rack = rack.key,
        .name = make_unique_name("server"),
        .transport = tls,
        .address = {.host = "example.com"},
        .auth = auth,
    };
    EXPECT_NIL(client.http.servers.create(server));
    return secret::Reader(
        std::make_shared<synnax::Synnax>(rack_client_config(client, rack.key)),
        secret::Config{.rack = rack.key}
    );
}
}

/// @brief it should send no login for no auth.
TEST(ReadAuth, SendsNothingForNoAuth) {
    const auto creds = ASSERT_NIL_P(read_auth(http_auth::NoneAuth{}, offline_reader()));
    EXPECT_TRUE(creds.headers.empty());
    EXPECT_TRUE(creds.query_params.empty());
}

/// @brief it should read each kind of login from its secret.
TEST(ReadAuth, ReadsEachKindOfLogin) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto key = secret::testutil::create_secret(*client);
    const auto reader = store_on_rack(*client, http_auth::BearerAuth{.token = key});
    const auto value = ASSERT_NIL_P(reader.read({key})).at(key);
    const auto read = [&](const http_auth::Auth &a) {
        return ASSERT_NIL_P(read_auth(a, reader));
    };
    EXPECT_EQ(
        read(http_auth::BearerAuth{.token = key}).headers.at("Authorization"),
        "Bearer " + value
    );
    EXPECT_EQ(
        read(http_auth::BasicAuth{.username = "user", .password = key})
            .headers.at("Authorization"),
        "Basic " + x::base64::encode("user:" + value)
    );
    EXPECT_EQ(
        read(http_auth::APIKeyHeaderAuth{.key = key, .header = "X-API-Key"})
            .headers.at("X-API-Key"),
        value
    );
    const auto query = read(
        http_auth::APIKeyQueryParamAuth{.key = key, .parameter = "api_key"}
    );
    EXPECT_EQ(query.query_params.at("api_key"), value);
    EXPECT_TRUE(query.headers.empty());
    const auto digest = read(
        http_auth::DigestAuth{.username = "user", .password = key}
    );
    EXPECT_TRUE(digest.headers.empty());
    EXPECT_TRUE(digest.query_params.empty());
    ASSERT_TRUE(digest.digest.has_value());
    EXPECT_EQ(digest.digest.value().username, "user");
    EXPECT_EQ(digest.digest.value().password, value);
}

/// @brief it should send a basic login with an empty password when it has no secret.
TEST(ReadAuth, SendsBasicLoginWithNoPassword) {
    const auto creds = ASSERT_NIL_P(
        read_auth(http_auth::BasicAuth{.username = "user"}, offline_reader())
    );
    EXPECT_EQ(creds.headers.at("Authorization"), "Basic " + x::base64::encode("user:"));
}

/// @brief it should give a Digest login an empty password when it has no secret.
TEST(ReadAuth, GivesDigestLoginWithNoPassword) {
    const auto creds = ASSERT_NIL_P(
        read_auth(http_auth::DigestAuth{.username = "user"}, offline_reader())
    );
    ASSERT_TRUE(creds.digest.has_value());
    EXPECT_EQ(creds.digest.value().username, "user");
    EXPECT_TRUE(creds.digest.value().password.empty());
}

/// @brief it should return the error of a Digest password that it cannot read.
TEST(ReadAuth, ReturnsErrorOfMissingDigestPassword) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto reader = store_on_rack(*client, http_auth::NoneAuth{});
    ASSERT_OCCURRED_AS_P(
        read_auth(
            http_auth::DigestAuth{.username = "user", .password = x::uuid::create()},
            reader
        ),
        x::errors::NOT_FOUND
    );
}

/// @brief it should send no credentials for an empty token or API key.
TEST(ReadAuth, SendsNothingForEmptySecret) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = synnax::rack::Rack{.name = "curl " + x::uuid::create().to_string()};
    ASSERT_NIL(client->racks.create(rack));
    const auto dir = std::filesystem::temp_directory_path() /
                     ("curl-secrets-" + x::uuid::create().to_string());
    std::filesystem::create_directories(dir);
    std::ofstream(dir / "empty").close();
    const auto key = secret::testutil::create_file_secret(rack.key, "empty");
    synnax::http::server::Server server{
        .rack = rack.key,
        .name = make_unique_name("server"),
        .address = {.host = "example.com"},
        .auth = http_auth::BearerAuth{.token = key},
    };
    ASSERT_NIL(client->http.servers.create(server));
    const secret::Reader reader(
        std::make_shared<synnax::Synnax>(rack_client_config(*client, rack.key)),
        secret::Config{.secrets_dir = dir, .rack = rack.key}
    );
    for (const http_auth::Auth &a: std::vector<http_auth::Auth>{
             http_auth::BearerAuth{.token = key},
             http_auth::APIKeyHeaderAuth{.key = key, .header = "X-API-Key"},
             http_auth::APIKeyQueryParamAuth{.key = key, .parameter = "api_key"},
         }) {
        const auto creds = ASSERT_NIL_P(read_auth(a, reader));
        EXPECT_TRUE(creds.headers.empty());
        EXPECT_TRUE(creds.query_params.empty());
    }
    std::filesystem::remove_all(dir);
}

/// @brief it should report whether a connection names a secret or a client
/// certificate.
TEST(SendsSecrets, ReportsSecretsOfAuthAndTLS) {
    const auto key = x::uuid::create();
    const synnax::tls::Transport plain = synnax::tls::PlaintextTransport{};
    EXPECT_FALSE(sends_secrets(http_auth::NoneAuth{}, plain));
    EXPECT_FALSE(sends_secrets(http_auth::BasicAuth{.username = "user"}, plain));
    EXPECT_TRUE(
        sends_secrets(http_auth::BasicAuth{.username = "u", .password = key}, plain)
    );
    EXPECT_TRUE(sends_secrets(http_auth::BearerAuth{.token = key}, plain));
    EXPECT_FALSE(sends_secrets(http_auth::DigestAuth{.username = "user"}, plain));
    EXPECT_TRUE(
        sends_secrets(http_auth::DigestAuth{.username = "u", .password = key}, plain)
    );
    synnax::tls::TLSTransport tls;
    EXPECT_FALSE(sends_secrets(http_auth::NoneAuth{}, tls));
    tls.client_certificate = key;
    EXPECT_TRUE(sends_secrets(http_auth::NoneAuth{}, tls));
}

/// @brief it should return the error of a secret that does not exist.
TEST(ReadAuth, ReturnsErrorOfMissingSecret) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto reader = store_on_rack(*client, http_auth::NoneAuth{});
    ASSERT_OCCURRED_AS_P(
        read_auth(http_auth::BearerAuth{.token = x::uuid::create()}, reader),
        x::errors::NOT_FOUND
    );
}

/// @brief it should trust the system roots and present no certificate by default.
TEST(ReadTLS, TrustsSystemRootsByDefault) {
    const auto cfg = ASSERT_NIL_P(
        read_tls(synnax::tls::TLSTransport{}, offline_reader())
    );
    EXPECT_FALSE(cfg.verification_disabled);
    EXPECT_TRUE(cfg.certificate_authority.empty());
    EXPECT_TRUE(cfg.certificate.empty());
}

/// @brief it should disable verification for a transport that trusts any certificate.
TEST(ReadTLS, DisablesVerification) {
    synnax::tls::TLSTransport tls;
    tls.server_trust = synnax::tls::ValidationDisabledServerTrust{};
    const auto cfg = ASSERT_NIL_P(read_tls(tls, offline_reader()));
    EXPECT_TRUE(cfg.verification_disabled);
    EXPECT_TRUE(cfg.certificate_authority.empty());
}

/// @brief it should read the certificate authority and the client certificate.
TEST(ReadTLS, ReadsCertificates) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto ca = secret::testutil::create_certificate(
        *client,
        x::x509::testutil::CERTIFICATE
    );
    const auto identity = secret::testutil::create_stored_certificate(*client);
    synnax::tls::TLSTransport tls;
    tls.server_trust = synnax::tls::CertificateAuthorityServerTrust{.certificate = ca};
    tls.client_certificate = identity.key;
    const auto reader = store_on_rack(*client, http_auth::NoneAuth{}, tls);
    const auto cfg = ASSERT_NIL_P(read_tls(tls, reader));
    EXPECT_FALSE(cfg.verification_disabled);
    EXPECT_TRUE(cfg.certificate_authority.contains("-----BEGIN CERTIFICATE"));
    EXPECT_TRUE(cfg.certificate.contains("-----BEGIN CERTIFICATE"));
    EXPECT_TRUE(cfg.private_key.contains("-----BEGIN "));
}
}
