// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/http/server/json.gen.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::http::server {
namespace {
x::json::json valid_server() {
    return x::json::json{
        {"key", "22222222-2222-4222-8222-222222222222"},
        {"rack", 1},
        {"name", "Weather API"},
        {"address", {{"host", "api.example.com"}}},
    };
}
}

/// @brief it should parse a server and apply the defaults.
TEST(Server, AppliesDefaults) {
    x::json::Parser parser(valid_server());
    const auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    const auto &transport = std::get<tls::TLSTransport>(server.transport);
    ASSERT_TRUE(
        std::holds_alternative<tls::SystemRootsServerTrust>(transport.server_trust)
    );
    ASSERT_FALSE(server.address.port.has_value());
    ASSERT_EQ(server.base_path, "");
    ASSERT_EQ(server.timeout, x::telem::SECOND);
    ASSERT_EQ(server.max_concurrent_requests, 6);
    ASSERT_TRUE(std::holds_alternative<auth::NoneAuth>(server.auth));
    ASSERT_EQ(server.health_check.method, ::x::http::METHOD_GET);
    ASSERT_FALSE(server.health_check.response.has_value());
    ASSERT_FALSE(server.status.has_value());
}

/// @brief it should parse a null health check response as absent.
TEST(Server, ParsesNullResponseAsAbsent) {
    auto j = valid_server();
    j["health_check"] = {{"response", nullptr}};
    x::json::Parser parser(j);
    const auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_FALSE(server.health_check.response.has_value());
}

/// @brief it should round trip a server through JSON.
TEST(Server, RoundTrips) {
    x::json::Parser parser(valid_server());
    auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    const auto key = x::uuid::create();
    server.auth = auth::APIKeyQueryParamAuth{.key = key, .parameter = "k"};
    server.transport = tls::PlaintextTransport{};
    server.address.port = 8080;
    server.reads.push_back(
        Read{
            .key = "weather",
            .request =
                ReadRequest{
                    .method = ::x::http::METHOD_GET,
                    .path = "/weather",
                    .query = {{.parameter = "units", .value = "si"}},
                },
            .pointer = "/t",
            .channel = 2,
        }
    );
    server.writes.push_back(
        Write{
            .key = "valve",
            .request = Request{.method = ::x::http::METHOD_PUT, .path = "/valve"},
            .channel = 3,
        }
    );
    x::json::Parser round(server.to_json());
    const auto parsed = Server::parse(round);
    ASSERT_NIL(round.error());
    const auto &auth = std::get<auth::APIKeyQueryParamAuth>(parsed.auth);
    ASSERT_EQ(auth.key, key);
    ASSERT_EQ(auth.parameter, "k");
    ASSERT_TRUE(std::holds_alternative<tls::PlaintextTransport>(parsed.transport));
    ASSERT_EQ(parsed.address.port, 8080);
    ASSERT_EQ(parsed.reads.at(0).request.query.at(0).value, "si");
    ASSERT_EQ(parsed.reads.at(0).pointer, "/t");
    ASSERT_EQ(parsed.reads.at(0).key, "weather");
    ASSERT_EQ(parsed.reads.at(0).channel, 2);
    ASSERT_EQ(parsed.writes.at(0).request.method, ::x::http::METHOD_PUT);
    ASSERT_EQ(parsed.writes.at(0).channel, 3);
}

/// @brief it should round trip a TLS transport with a certificate authority and a
/// client certificate.
TEST(Server, RoundTripsCertificateTLS) {
    x::json::Parser parser(valid_server());
    auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    const auto ca = x::uuid::create();
    const auto cert = x::uuid::create();
    tls::TLSTransport transport;
    transport.server_trust = tls::CertificateAuthorityServerTrust{.certificate = ca};
    transport.client_certificate = cert;
    server.transport = transport;
    x::json::Parser round(server.to_json());
    const auto parsed = Server::parse(round);
    ASSERT_NIL(round.error());
    const auto &parsed_transport = std::get<tls::TLSTransport>(parsed.transport);
    const auto &trust = std::get<tls::CertificateAuthorityServerTrust>(
        parsed_transport.server_trust
    );
    ASSERT_EQ(trust.certificate, ca);
    ASSERT_EQ(parsed_transport.client_certificate, cert);
}

/// @brief it should reject a bearer token or API key that names no secret.
TEST(Server, RequiresAuthSecret) {
    for (const auto &[auth, field]: std::vector<std::pair<x::json::json, std::string>>{
             {{{"type", "bearer"}}, "token"},
             {{{"type", "api_key_header"}, {"header", "X-Key"}}, "key"},
         }) {
        auto j = valid_server();
        j["auth"] = auth;
        x::json::Parser parser(j);
        Server::parse(parser);
        ASSERT_EQ(parser.errors->size(), 1);
        ASSERT_EQ(parser.errors->at(0)["path"], "auth." + field);
    }
}

/// @brief it should accept basic auth with no password secret.
TEST(Server, AcceptsBasicAuthWithNoPassword) {
    auto j = valid_server();
    j["auth"] = {{"type", "basic"}, {"username", "admin"}};
    x::json::Parser parser(j);
    const auto server = Server::parse(parser);
    ASSERT_NIL(parser.error());
    const auto &basic = std::get<::synnax::http::auth::BasicAuth>(server.auth);
    ASSERT_EQ(basic.username, "admin");
    ASSERT_FALSE(basic.password.has_value());
}
/// @brief it should reject two reads that bind the same channel.
TEST(Server, RejectsDuplicateReadChannel) {
    auto j = valid_server();
    j["reads"] = x::json::json::array({
        {{"key", "a"}, {"request", {{"path", "/a"}}}, {"channel", 2}},
        {{"key", "b"}, {"request", {{"path", "/b"}}}, {"channel", 2}},
    });
    x::json::Parser parser(j);
    Server::parse(parser);
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "reads.1.channel");
    ASSERT_EQ(parser.errors->at(0)["message"], "must be unique");
}

/// @brief it should reject two reads that share a key.
TEST(Server, RejectsDuplicateReadKey) {
    auto j = valid_server();
    j["reads"] = x::json::json::array({
        {{"key", "a"}, {"request", {{"path", "/a"}}}, {"channel", 2}},
        {{"key", "a"}, {"request", {{"path", "/b"}}}, {"channel", 3}},
    });
    x::json::Parser parser(j);
    Server::parse(parser);
    ASSERT_EQ(parser.errors->size(), 1);
    ASSERT_EQ(parser.errors->at(0)["path"], "reads.1.key");
    ASSERT_EQ(parser.errors->at(0)["message"], "must be unique");
}
}
