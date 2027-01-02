// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <memory>
#include <optional>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/base64/base64.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/http/device/device.h"
#include "driver/secret/testutil/testutil.h"

namespace {
/// @brief finds a pre-formatted header matching "Key: Value" in a Request's header
/// vector. Returns the full header string, or empty string if not found.
std::string
find_header(const std::vector<std::string> &headers, const std::string &key) {
    const auto prefix = key + ": ";
    auto it = std::ranges::find_if(headers, [&](const std::string &h) {
        return h.starts_with(prefix);
    });
    return it != headers.end() ? *it : "";
}

bool has_header(const std::vector<std::string> &headers, const std::string &key) {
    return !find_header(headers, key).empty();
}
}

namespace driver::http::device {
namespace srv = ::synnax::http::server;
namespace http_auth = ::synnax::http::auth;

namespace {
/// @returns a plain text server at host and port with no credentials.
srv::Server plaintext_server(
    const std::string &host,
    const std::optional<std::uint16_t> port = std::nullopt
) {
    return srv::Server{
        .name = "server",
        .transport = synnax::tls::PlaintextTransport{},
        .address = {.host = host, .port = port},
    };
}

/// @returns a reader that no read reaches the Core through.
secret::Reader offline_reader() {
    return secret::Reader(nullptr, secret::Config{});
}

/// @brief stores server on a new rack, so that the rack may read the secrets and
/// certificates of the server.
/// @returns a reader that signs in as the rack.
secret::Reader store_on_rack(synnax::Synnax &client, srv::Server server) {
    auto rack = synnax::rack::Rack{
        .name = "http device " + x::uuid::create().to_string()
    };
    EXPECT_NIL(client.racks.create(rack));
    server.rack = rack.key;
    server.name = make_unique_name("http device");
    EXPECT_NIL(client.http.servers.create(server));
    return secret::Reader(
        std::make_shared<synnax::Synnax>(rack_client_config(client, rack.key)),
        secret::Config{.rack = rack.key}
    );
}
}

/// @brief it should build the base URL from the transport, address, and base path.
TEST(BaseURLTest, FromServer) {
    auto server = plaintext_server("10.0.0.1", 9090);
    EXPECT_EQ(base_url(server), "http://10.0.0.1:9090");
    server.base_path = "/api/v2";
    EXPECT_EQ(base_url(server), "http://10.0.0.1:9090/api/v2");
    server.transport = synnax::tls::TLSTransport{};
    server.address.port = std::nullopt;
    EXPECT_EQ(base_url(server), "https://10.0.0.1/api/v2");
}

/// @brief it should put brackets around an IPv6 host.
TEST(BaseURLTest, IPv6Host) {
    EXPECT_EQ(base_url(plaintext_server("::1", 80)), "http://[::1]:80");
}

/// @brief it should encode the base path once, and keep the escapes that it holds.
TEST(BaseURLTest, EncodesBasePath) {
    auto server = plaintext_server("10.0.0.1", 9090);
    server.base_path = "/live feed/a%20b";
    EXPECT_EQ(base_url(server), "http://10.0.0.1:9090/live%20feed/a%20b");
    const ConnectionConfig conn{.base_url = base_url(server)};
    RequestConfig req{.method = Method::GET, .path = "/x y"};
    EXPECT_EQ(
        build_request(conn, req).url,
        "http://10.0.0.1:9090/live%20feed/a%20b/x%20y"
    );
}

/// @brief it should copy the timeout and request cap of the server, and send no
/// credentials for a server with none.
TEST(ReadConnectionTest, NoAuth) {
    auto server = plaintext_server("example.com", 8080);
    server.timeout = 5 * x::telem::SECOND;
    server.max_concurrent_requests = 3;
    const auto conn = ASSERT_NIL_P(read_connection(server, offline_reader()));
    EXPECT_EQ(conn.base_url, "http://example.com:8080");
    EXPECT_EQ(conn.timeout, 5 * x::telem::SECOND);
    EXPECT_EQ(conn.max_concurrent_requests, 3);
    EXPECT_EQ(conn.max_response_size, DEFAULT_MAX_RESPONSE_SIZE);
    EXPECT_TRUE(conn.auth_headers.empty());
    EXPECT_TRUE(conn.auth_query_params.empty());
}

/// @brief it should give the Digest login of a server to its requests, in place of an
/// Authorization header of a request.
TEST(ReadConnectionTest, DigestAuth) {
    auto server = plaintext_server("example.com");
    server.auth = http_auth::DigestAuth{.username = "user"};
    const auto conn = ASSERT_NIL_P(read_connection(server, offline_reader()));
    EXPECT_TRUE(conn.auth_headers.empty());
    const auto request = build_request(
        conn,
        RequestConfig{
            .path = "/a",
            .headers = {{"authorization", "replaced"}, {"X-Unit", "1"}},
        }
    );
    ASSERT_TRUE(request.digest.has_value());
    EXPECT_EQ(request.digest.value().username, "user");
    EXPECT_EQ(request.headers, std::vector<std::string>{"X-Unit: 1"});
}

/// @brief it should disable verification for a server that trusts any certificate.
TEST(ReadConnectionTest, ValidationDisabled) {
    auto server = plaintext_server("example.com");
    synnax::tls::TLSTransport tls;
    tls.server_trust = synnax::tls::ValidationDisabledServerTrust{};
    server.transport = tls;
    const auto conn = ASSERT_NIL_P(read_connection(server, offline_reader()));
    EXPECT_TRUE(conn.tls.verification_disabled);
    EXPECT_TRUE(conn.tls.certificate_authority.empty());
}

/// @brief it should read each kind of credential from its secret.
TEST(ReadConnectionTest, ReadsAuthSecrets) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto key = secret::testutil::create_secret(*client);
    auto server = plaintext_server("example.com");
    server.auth = http_auth::BearerAuth{.token = key};
    const auto reader = store_on_rack(*client, server);
    const auto value = ASSERT_NIL_P(reader.read({key})).at(key);
    const auto read = [&](const http_auth::Auth &auth) {
        server.auth = auth;
        return ASSERT_NIL_P(read_connection(server, reader));
    };
    EXPECT_EQ(
        read(http_auth::BearerAuth{.token = key}).auth_headers.at("Authorization"),
        "Bearer " + value
    );
    EXPECT_EQ(
        read(http_auth::BasicAuth{.username = "user", .password = key})
            .auth_headers.at("Authorization"),
        "Basic " + x::base64::encode("user:" + value)
    );
    EXPECT_EQ(
        read(http_auth::APIKeyHeaderAuth{.key = key, .header = "X-API-Key"})
            .auth_headers.at("X-API-Key"),
        value
    );
    const auto query = read(
        http_auth::APIKeyQueryParamAuth{.key = key, .parameter = "api_key"}
    );
    EXPECT_EQ(query.auth_query_params.at("api_key"), value);
    EXPECT_TRUE(query.auth_headers.empty());
}

/// @brief it should return the error of a secret that does not exist.
TEST(ReadConnectionTest, MissingSecret) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto reader = store_on_rack(*client, plaintext_server("example.com"));
    auto server = plaintext_server("example.com");
    server.auth = http_auth::BearerAuth{.token = x::uuid::create()};
    ASSERT_OCCURRED_AS_P(read_connection(server, reader), x::errors::NOT_FOUND);
}

/// @brief it should read the certificate authority and the client certificate of a
/// TLS server.
TEST(ReadConnectionTest, ReadsCertificates) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto ca = secret::testutil::create_certificate(
        *client,
        x::x509::testutil::CERTIFICATE
    );
    const auto identity = secret::testutil::create_stored_certificate(*client);
    auto server = plaintext_server("example.com");
    synnax::tls::TLSTransport tls;
    tls.server_trust = synnax::tls::CertificateAuthorityServerTrust{.certificate = ca};
    tls.client_certificate = identity.key;
    server.transport = tls;
    const auto conn = ASSERT_NIL_P(
        read_connection(server, store_on_rack(*client, server))
    );
    EXPECT_FALSE(conn.tls.verification_disabled);
    const auto has = [](const std::string &pem, const std::string &label) {
        return pem.contains("-----BEGIN " + label);
    };
    EXPECT_TRUE(has(conn.tls.certificate_authority, "CERTIFICATE"));
    EXPECT_TRUE(has(conn.tls.certificate, "CERTIFICATE"));
    EXPECT_TRUE(has(conn.tls.private_key, ""));
}

/// @brief it should retrieve the server with the key and read its connection.
TEST(RetrieveConnectionTest, RetrievesServer) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_device_test_rack"))
    );
    auto server = plaintext_server("10.0.0.1", 9090);
    server.rack = rack.key;
    server.name = make_unique_channel_name("http_device_test_server");
    ASSERT_NIL(client->http.servers.create(server));
    const auto conn = ASSERT_NIL_P(
        retrieve_connection(*client, offline_reader(), server.key)
    );
    EXPECT_EQ(conn.base_url, "http://10.0.0.1:9090");
}

/// @brief it should return NOT_FOUND for a key that no server has.
TEST(RetrieveConnectionTest, ServerNotFound) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    ASSERT_OCCURRED_AS_P(
        retrieve_connection(*client, offline_reader(), x::uuid::create()),
        x::errors::NOT_FOUND
    );
}

TEST(BuildRequestTest, MergesURLAndPath) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    auto r = build_request(conn, req);
    EXPECT_EQ(r.url, "http://example.com/api/data");
    EXPECT_EQ(r.method, Method::GET);
    EXPECT_EQ(r.timeout, conn.timeout);
    EXPECT_FALSE(r.tls.verification_disabled);
}

/// @brief it should append the request path to the base URL's path.
TEST(BuildRequestTest, AppendsPathToBasePath) {
    auto conn = ConnectionConfig{.base_url = "http://example.com/v2"};
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    EXPECT_EQ(build_request(conn, req).url, "http://example.com/v2/api/data");
}

/// @brief it should join a base path with a trailing slash using one slash.
TEST(BuildRequestTest, AppendsPathToBasePathWithTrailingSlash) {
    auto conn = ConnectionConfig{.base_url = "http://example.com/v2/"};
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    EXPECT_EQ(build_request(conn, req).url, "http://example.com/v2/api/data");
}

/// @brief it should send the same URL for a query in the path and the same query as
/// query parameters, which the Core's upgrade repair relies on.
TEST(BuildRequestTest, InlineQueryMatchesQueryParams) {
    auto conn = ConnectionConfig{.base_url = "http://example.com/v2"};
    RequestConfig inline_req{.method = Method::GET, .path = "/data?a=1&units=si"};
    RequestConfig params_req{
        .method = Method::GET,
        .path = "/data",
        .query_params = {{"a", "1"}, {"units", "si"}},
    };
    EXPECT_EQ(build_request(conn, inline_req).url, build_request(conn, params_req).url);
}

/// @brief it should encode a space and a non-ASCII character in the path, and keep an
/// escape.
TEST(BuildRequestTest, EncodesPath) {
    const ConnectionConfig conn{.base_url = "http://example.com/v2"};
    RequestConfig req{.method = Method::GET, .path = "/live feed/caf\xC3\xA9/a%20b"};
    EXPECT_EQ(
        build_request(conn, req).url,
        "http://example.com/v2/live%20feed/caf%C3%A9/a%20b"
    );
}

/// @brief it should send a query in the path before the query parameters, and send no
/// fragment.
TEST(BuildRequestTest, ReadsQueryAndFragmentOfPath) {
    const ConnectionConfig conn{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::GET,
        .path = "/data?flag&id=1&id=2#top",
        .query_params = {{"limit", "10"}},
    };
    EXPECT_EQ(
        build_request(conn, req).url,
        "http://example.com/data?flag&id=1&id=2&limit=10"
    );
    req.path = "/data#top";
    req.query_params = {};
    EXPECT_EQ(build_request(conn, req).url, "http://example.com/data");
}

TEST(BuildRequestTest, CarriesBaseURLAndCap) {
    const ConnectionConfig conn{
        .base_url = "http://example.com",
        .max_concurrent_requests = 3,
    };
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    auto r = build_request(conn, req);
    EXPECT_EQ(r.base_url, "http://example.com");
    EXPECT_EQ(r.max_concurrent_requests, 3);
}

/// @brief it should copy max_response_size from the connection to the request.
TEST(BuildRequestTest, CarriesMaxResponseSize) {
    const ConnectionConfig conn{
        .base_url = "http://example.com",
        .max_response_size = 1024,
    };
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    EXPECT_EQ(build_request(conn, req).max_response_size, 1024);
}

TEST(BuildRequestTest, PreservesDoubleSlashInPath) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{.method = Method::GET, .path = "//twoslashes"};
    auto r = build_request(conn, req);
    EXPECT_EQ(r.url, "http://example.com//twoslashes");
}

TEST(BuildRequestTest, IncludesRequestHeaders) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .headers = {{"X-Request", "r"}},
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(find_header(r.headers, "X-Request"), "X-Request: r");
}

/// @brief it should send a header with an empty value in the form that curl sends.
TEST(BuildRequestTest, SendsHeaderWithEmptyValue) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .headers = {{"X-Empty", ""}},
    };
    EXPECT_EQ(build_request(conn, req).headers, std::vector<std::string>{"X-Empty;"});
}

TEST(BuildRequestTest, IncludesRequestQueryParams) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .query_params = {{"limit", "10"}},
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(r.url, "http://example.com/?limit=10");
}

/// @brief it should send each value of a repeated query parameter, and keep the order
/// of the parameters.
TEST(BuildRequestTest, KeepsOrderAndRepeatsOfQueryParams) {
    const ConnectionConfig conn{.base_url = "http://example.com"};
    const RequestConfig req{
        .method = Method::GET,
        .path = "/streams",
        .query_params = {{"webId", "b"}, {"time", "now"}, {"webId", "a"}},
    };
    const auto r = build_request(conn, req);
    EXPECT_EQ(r.url, "http://example.com/streams?webId=b&time=now&webId=a");
    EXPECT_EQ(r.public_url, r.url);
}

/// @brief it should send the API key once in place of each query parameter of the
/// request with its name, after the other parameters.
TEST(BuildRequestTest, AuthReplacesRepeatedQueryParam) {
    const ConnectionConfig conn{
        .base_url = "http://example.com",
        .auth_query_params = {{"key", "q456"}},
    };
    const RequestConfig req{
        .method = Method::GET,
        .path = "/data",
        .query_params = {{"key", "1"}, {"unit", "c"}, {"key", "2"}},
    };
    const auto r = build_request(conn, req);
    EXPECT_EQ(r.url, "http://example.com/data?unit=c&key=q456");
    EXPECT_EQ(r.public_url, "http://example.com/data?unit=c");
}

TEST(BuildRequestTest, TestQueryParamsEncoding) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .query_params = {
            {"key with space", "value with ="},
            {"key with &", "value with ?%+#/"}
        },
    };
    auto r = build_request(conn, req);
    // The exact escape spelling belongs to curl and changes between versions, so only
    // check that no character survived to break the URL's structure.
    EXPECT_EQ(r.url.find(' '), std::string::npos);
    EXPECT_EQ(r.url.find('#'), std::string::npos);
    EXPECT_EQ(std::count(r.url.begin(), r.url.end(), '?'), 1);
    EXPECT_EQ(std::count(r.url.begin(), r.url.end(), '&'), 1);
    EXPECT_EQ(std::count(r.url.begin(), r.url.end(), '='), 2);
}

/// @brief it should send the credential headers and query parameters of the
/// connection.
TEST(BuildRequestTest, SendsAuth) {
    const ConnectionConfig conn{
        .base_url = "http://example.com",
        .auth_headers = {{"X-API-Key", "s123"}},
        .auth_query_params = {{"api_key", "q456"}},
    };
    RequestConfig req{.method = Method::GET, .path = "/"};
    auto r = build_request(conn, req);
    EXPECT_EQ(find_header(r.headers, "X-API-Key"), "X-API-Key: s123");
    EXPECT_EQ(r.url, "http://example.com/?api_key=q456");
}

/// @brief it should leave the credential query parameters out of the public URL and
/// keep the query parameters of the endpoint.
TEST(BuildRequestTest, PublicURLLeavesOutAuthQueryParams) {
    const ConnectionConfig conn{
        .base_url = "http://example.com",
        .auth_query_params = {{"api_key", "q456"}, {"token", "t789"}},
    };
    const RequestConfig req{
        .method = Method::GET,
        .path = "/data",
        .query_params = {{"sensor", "1"}, {"token", "endpoint"}},
    };
    const auto r = build_request(conn, req);
    EXPECT_EQ(r.public_url, "http://example.com/data?sensor=1");
    EXPECT_EQ(r.describe(), "GET http://example.com/data?sensor=1");
}

/// @brief it should copy the TLS settings of the connection to the request.
TEST(BuildRequestTest, CarriesTLS) {
    const ConnectionConfig conn{
        .base_url = "https://example.com",
        .tls = {.verification_disabled = true, .certificate_authority = "ca"},
    };
    const auto r = build_request(conn, RequestConfig{.method = Method::GET});
    EXPECT_TRUE(r.tls.verification_disabled);
    EXPECT_EQ(r.tls.certificate_authority, "ca");
}

TEST(BuildRequestTest, SetsContentTypeForRequestBody) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::POST,
        .path = "/",
        .request_content_type = "application/xml",
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(find_header(r.headers, "Content-Type"), "Content-Type: application/xml");
}

TEST(BuildRequestTest, NoContentTypeIfRequestContentTypeIsEmpty) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{.method = Method::GET, .path = "/"};
    auto r = build_request(conn, req);
    EXPECT_FALSE(has_header(r.headers, "Content-Type"));
}

TEST(BuildRequestTest, NoContentTypeForPOSTIfRequestContentTypeIsEmpty) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{.method = Method::POST, .path = "/", .request_content_type = ""};
    auto r = build_request(conn, req);
    EXPECT_FALSE(has_header(r.headers, "Content-Type"));
}

TEST(BuildRequestTest, ContentTypeForGETIfRequestContentTypeIsSet) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .request_content_type = "application/xml"
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(find_header(r.headers, "Content-Type"), "Content-Type: application/xml");
}

/// @brief it should send a Content-Type header that the user sets in place of the
/// content type of the request body.
TEST(BuildRequestTest, UserContentTypeWinsOverRequestContentType) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::POST,
        .path = "/",
        .headers = {{"Content-Type", "application/x-www-form-urlencoded"}},
        .request_content_type = "text/plain",
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(
        r.headers,
        std::vector<std::string>{"Content-Type: application/x-www-form-urlencoded"}
    );
}

/// @brief it should match a Content-Type header that the user sets in any letter case.
TEST(BuildRequestTest, UserContentTypeMatchesInAnyCase) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::POST,
        .path = "/",
        .headers = {{"content-TYPE", "application/x-www-form-urlencoded"}},
        .request_content_type = "text/plain",
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(
        r.headers,
        std::vector<std::string>{"content-TYPE: application/x-www-form-urlencoded"}
    );
}

/// @brief it should send a Content-Type header that the user sets on a request with no
/// body.
TEST(BuildRequestTest, UserContentTypeOnRequestWithNoBody) {
    auto conn = ConnectionConfig{.base_url = "http://example.com"};
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .headers = {{"Content-Type", "application/json"}},
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(r.headers, std::vector<std::string>{"Content-Type: application/json"});
}
}
