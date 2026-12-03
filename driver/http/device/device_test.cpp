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
#include <limits>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/base64/base64.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/http/device/device.h"

namespace {
using nlohmann::json;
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

TEST(AuthConfigTest, V0APIKeyDefaultsToHeader) {
    x::json::json j = {
        {"type", "api_key"},
        {"header", "X-API-Key"},
        {"key", "secret123"}
    };
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(auth.type, "api_key");
    EXPECT_EQ(auth.send_as, "header");
    EXPECT_EQ(auth.header, "X-API-Key");
    EXPECT_EQ(auth.key, "secret123");
    EXPECT_TRUE(auth.parameter.empty());
}

TEST(AuthConfigTest, V1APIKeyHeader) {
    x::json::json j = {
        {"type", "api_key"},
        {"send_as", "header"},
        {"header", "X-API-Key"},
        {"key", "secret123"}
    };
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(auth.send_as, "header");
    EXPECT_EQ(auth.header, "X-API-Key");
    EXPECT_EQ(auth.key, "secret123");
    EXPECT_TRUE(auth.parameter.empty());
}

TEST(AuthConfigTest, V1APIKeyQueryParam) {
    x::json::json j = {
        {"type", "api_key"},
        {"send_as", "query_param"},
        {"parameter", "api_key"},
        {"key", "secret123"}
    };
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(auth.send_as, "query_param");
    EXPECT_EQ(auth.parameter, "api_key");
    EXPECT_EQ(auth.key, "secret123");
    EXPECT_TRUE(auth.header.empty());
}

TEST(AuthConfigTest, V1APIKeyQueryParamMissingParameterErrors) {
    x::json::json j = {
        {"type", "api_key"},
        {"send_as", "query_param"},
        {"key", "secret123"}
    };
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(AuthConfigTest, V1APIKeyHeaderMissingHeaderErrors) {
    x::json::json j = {
        {"type", "api_key"},
        {"send_as", "header"},
        {"key", "secret123"}
    };
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(AuthConfigTest, APIKeyInvalidSendAsErrors) {
    x::json::json j = {
        {"type", "api_key"},
        {"header", "X-Key"},
        {"key", "secret"},
        {"send_as", "body"}
    };
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(AuthConfigTest, ParsesBearerToken) {
    x::json::json j = {{"type", "bearer"}, {"token", "my-jwt"}};
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(auth.type, "bearer");
    EXPECT_EQ(auth.token, "my-jwt");
}

TEST(AuthConfigTest, ParsesBasic) {
    x::json::json j = {{"type", "basic"}, {"username", "user"}, {"password", "pass"}};
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(auth.type, "basic");
    EXPECT_EQ(auth.username, "user");
    EXPECT_EQ(auth.password, "pass");
}

TEST(AuthConfigTest, BearerMissingTokenErrors) {
    x::json::json j = {{"type", "bearer"}};
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(AuthConfigTest, BasicMissingFieldsErrors) {
    x::json::json j = {{"type", "basic"}, {"username", "user"}};
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(AuthConfigTest, V0APIKeyMissingKeyErrors) {
    x::json::json j = {{"type", "api_key"}, {"header", "X-Key"}};
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(AuthConfigTest, V0APIKeyMissingHeaderErrors) {
    x::json::json j = {{"type", "api_key"}, {"key", "secret"}};
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(AuthConfigTest, UnknownTypeError) {
    x::json::json j = {{"type", "oauth2"}};
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(AuthConfigTest, NoneTypeNoErrors) {
    x::json::json j = {{"type", "none"}};
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_TRUE(parser.ok());
}

TEST(AuthConfigTest, DefaultsToNone) {
    x::json::json j = x::json::json::object();
    x::json::Parser parser(j);
    AuthConfig auth(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(auth.type, "none");
}

TEST(ConnectionConfigTest, FromJSON) {
    x::json::json j = {
        {"base_url", "http://192.168.1.100:8080"},
        {"timeout_ms", 5000},
        {"verify_ssl", true},
        {"auth", {{"type", "bearer"}, {"token", "abc123"}}},
    };
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(config.base_url, "http://192.168.1.100:8080");
    EXPECT_EQ(config.timeout, 5 * x::telem::SECOND);
    EXPECT_TRUE(config.verify_ssl);
    EXPECT_EQ(config.auth.type, "bearer");
    EXPECT_EQ(config.auth.token, "abc123");
}

TEST(ConnectionConfigTest, DefaultsApplied) {
    x::json::json j = {{"base_url", "http://localhost"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(config.base_url, "http://localhost");
    EXPECT_EQ(config.timeout, 100 * x::telem::MILLISECOND);
    EXPECT_TRUE(config.verify_ssl);
    EXPECT_EQ(config.auth.type, "none");
}

TEST(ConnectionConfigTest, VerifySSLFalse) {
    x::json::json j = {
        {"base_url", "http://localhost"},
        {"verify_ssl", false},
    };
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_FALSE(config.verify_ssl);
}

TEST(ConnectionConfigTest, BaseURLMustStartWithHTTP) {
    x::json::json j = {{"base_url", "ftp://example.com"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(ConnectionConfigTest, BaseURLAcceptsHTTPS) {
    x::json::json j = {{"base_url", "https://example.com"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(config.base_url, "https://example.com");
}

TEST(ConnectionConfigTest, BaseURLAcceptsHTTP) {
    x::json::json j = {{"base_url", "http://example.com"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(config.base_url, "http://example.com");
}

TEST(ConnectionConfigTest, BaseURLRejectsBareHostname) {
    x::json::json j = {{"base_url", "example.com"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(ConnectionConfigTest, BaseURLRejectsBareHTTPScheme) {
    x::json::json j = {{"base_url", "http://"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(ConnectionConfigTest, BaseURLRejectsBareHTTPSScheme) {
    x::json::json j = {{"base_url", "https://"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

/// @brief it should reject a base URL with a port out of range.
TEST(ConnectionConfigTest, BaseURLRejectsOutOfRangePort) {
    x::json::json j = {{"base_url", "http://localhost:99999"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

/// @brief it should reject a base URL with a non-numeric port.
TEST(ConnectionConfigTest, BaseURLRejectsNonNumericPort) {
    x::json::json j = {{"base_url", "http://localhost:abc"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(ConnectionConfigTest, MissingBaseURLErrors) {
    x::json::json j = {{"timeout_ms", 5000}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(ConnectionConfigTest, InvalidAuthErrors) {
    x::json::json j = {
        {"base_url", "http://localhost"},
        {"auth", {{"type", "bearer"}}}
    };
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(ConnectionConfigTest, ZeroTimeoutErrors) {
    x::json::json j = {{"base_url", "http://localhost"}, {"timeout_ms", 0}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(ConnectionConfigTest, MaxConcurrentRequestsDefault) {
    x::json::json j = {{"base_url", "http://localhost"}};
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(config.max_concurrent_requests, DEFAULT_MAX_CONCURRENT_REQUESTS);
}

TEST(ConnectionConfigTest, MaxConcurrentRequestsParsed) {
    x::json::json j = {
        {"base_url", "http://localhost"},
        {"max_concurrent_requests", 2},
    };
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(config.max_concurrent_requests, 2);
}

TEST(ConnectionConfigTest, ZeroMaxConcurrentRequestsErrors) {
    x::json::json j = {
        {"base_url", "http://localhost"},
        {"max_concurrent_requests", 0},
    };
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

/// @brief it should default max_response_size to DEFAULT_MAX_RESPONSE_SIZE.
TEST(ConnectionConfigTest, MaxResponseSizeDefault) {
    x::json::Parser parser(x::json::json{{"base_url", "http://localhost"}});
    ConnectionConfig config(parser);
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(config.max_response_size, DEFAULT_MAX_RESPONSE_SIZE);
}

/// @brief it should reject a max_response_size that is not positive.
TEST(ConnectionConfigTest, ZeroMaxResponseSizeErrors) {
    for (const auto size: {0LL, -1LL}) {
        x::json::Parser parser(
            x::json::json{{"base_url", "http://localhost"}, {"max_response_size", size}}
        );
        ConnectionConfig config(parser);
        EXPECT_FALSE(parser.ok());
    }
}

/// @brief it should reject a max_response_size too large for a signed 64-bit value.
TEST(ConnectionConfigTest, MaxResponseSizeOverflowErrors) {
    x::json::Parser parser(
        x::json::json{
            {"base_url", "http://localhost"},
            {"max_response_size", std::numeric_limits<std::uint64_t>::max()},
        }
    );
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(ConnectionConfigTest, EmptyJSONErrors) {
    x::json::json j = x::json::json::object();
    x::json::Parser parser(j);
    ConnectionConfig config(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(RetrieveConnectionTest, SecureDefaultBaseURL) {
    auto client = new_test_client();
    auto r = synnax::rack::Rack{.name = "test_rack"};
    ASSERT_NIL(client.racks.create(r));
    synnax::device::Device dev{
        .key = make_unique_channel_name("retrieve-conn-test-secure"),
        .rack = r.key,
        .location = "192.168.1.100:8080",
        .make = "http",
        .model = "http_device",
        .name = "retrieve-conn-test-secure",
        .properties = {{"timeout_ms", 5000}},
    };
    ASSERT_NIL(client.devices.create(dev));

    const auto conn = ASSERT_NIL_P(retrieve_connection(client.devices, dev.key));
    EXPECT_EQ(conn.base_url, "https://192.168.1.100:8080");
    EXPECT_EQ(conn.timeout, 5 * x::telem::SECOND);
}

TEST(RetrieveConnectionTest, InsecureBaseURL) {
    auto client = new_test_client();
    auto r = synnax::rack::Rack{.name = "test_rack"};
    ASSERT_NIL(client.racks.create(r));
    synnax::device::Device dev{
        .key = make_unique_channel_name("retrieve-conn-test-insecure"),
        .rack = r.key,
        .location = "10.0.0.1:9090",
        .make = "http",
        .model = "http_device",
        .name = "retrieve-conn-test-insecure",
        .properties = {{"secure", false}, {"timeout_ms", 2000}},
    };
    ASSERT_NIL(client.devices.create(dev));

    const auto conn = ASSERT_NIL_P(retrieve_connection(client.devices, dev.key));
    EXPECT_EQ(conn.base_url, "http://10.0.0.1:9090");
}

TEST(RetrieveConnectionTest, DeviceNotFound) {
    auto client = new_test_client();
    ASSERT_OCCURRED_AS_P(
        retrieve_connection(client.devices, "non-existent-device-key"),
        x::errors::NOT_FOUND
    );
}

TEST(BuildRequestTest, MergesURLAndPath) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    auto r = build_request(conn, req);
    EXPECT_EQ(r.url, "http://example.com/api/data");
    EXPECT_EQ(r.method, Method::GET);
    EXPECT_EQ(r.timeout, conn.timeout);
    EXPECT_FALSE(r.tls.verification_disabled);
}

/// @brief it should disable TLS verification for a connection that turns off
/// verify_ssl.
TEST(BuildRequestTest, DisablesVerification) {
    auto conn = ConnectionConfig(
        x::json::Parser(
            json{{"base_url", "https://example.com"}, {"verify_ssl", false}}
        )
    );
    const auto r = build_request(conn, RequestConfig{.method = Method::GET});
    EXPECT_TRUE(r.tls.verification_disabled);
}

/// @brief it should append the request path to the base URL's path.
TEST(BuildRequestTest, AppendsPathToBasePath) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com/v2"}})
    );
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    EXPECT_EQ(build_request(conn, req).url, "http://example.com/v2/api/data");
}

/// @brief it should join a base path with a trailing slash using one slash.
TEST(BuildRequestTest, AppendsPathToBasePathWithTrailingSlash) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com/v2/"}})
    );
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    EXPECT_EQ(build_request(conn, req).url, "http://example.com/v2/api/data");
}

/// @brief it should send the same URL for a query in the path and the same query as
/// query parameters, which the Core's upgrade repair relies on.
TEST(BuildRequestTest, InlineQueryMatchesQueryParams) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com/v2"}})
    );
    RequestConfig inline_req{.method = Method::GET, .path = "/data?a=1&units=si"};
    RequestConfig params_req{
        .method = Method::GET,
        .path = "/data",
        .query_params = {{"a", "1"}, {"units", "si"}},
    };
    EXPECT_EQ(build_request(conn, inline_req).url, build_request(conn, params_req).url);
}

TEST(BuildRequestTest, CarriesBaseURLAndCap) {
    auto conn = ConnectionConfig(
        x::json::Parser(
            json{
                {"base_url", "http://example.com"},
                {"max_concurrent_requests", 3},
            }
        )
    );
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    auto r = build_request(conn, req);
    EXPECT_EQ(r.base_url, "http://example.com");
    EXPECT_EQ(r.max_concurrent_requests, 3);
}

/// @brief it should copy max_response_size from the connection to the request.
TEST(BuildRequestTest, CarriesMaxResponseSize) {
    auto conn = ConnectionConfig(
        x::json::Parser(
            json{{"base_url", "http://example.com"}, {"max_response_size", 1024}}
        )
    );
    RequestConfig req{.method = Method::GET, .path = "/api/data"};
    EXPECT_EQ(build_request(conn, req).max_response_size, 1024);
}

TEST(BuildRequestTest, PreservesDoubleSlashInPath) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
    RequestConfig req{.method = Method::GET, .path = "//twoslashes"};
    auto r = build_request(conn, req);
    EXPECT_EQ(r.url, "http://example.com//twoslashes");
}

TEST(BuildRequestTest, IncludesRequestHeaders) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .headers = {{"X-Request", "r"}},
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(find_header(r.headers, "X-Request"), "X-Request: r");
}

TEST(BuildRequestTest, IncludesRequestQueryParams) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .query_params = {{"limit", "10"}},
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(r.url, "http://example.com/?limit=10");
}

TEST(BuildRequestTest, TestQueryParamsEncoding) {
    auto conn = ConnectionConfig(
        x::json::Parser(
            json{
                {"base_url", "http://example.com"},
            }
        )
    );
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

TEST(BuildRequestTest, ResolvesBearerAuth) {
    auto conn = ConnectionConfig(
        x::json::Parser(
            json{
                {"base_url", "http://example.com"},
                {"auth", {{"type", "bearer"}, {"token", "my-jwt"}}},
            }
        )
    );
    RequestConfig req{.method = Method::GET, .path = "/"};
    auto r = build_request(conn, req);
    EXPECT_EQ(find_header(r.headers, "Authorization"), "Authorization: Bearer my-jwt");
}

TEST(BuildRequestTest, ResolvesBasicAuth) {
    auto conn = ConnectionConfig(
        x::json::Parser(
            json{
                {"base_url", "http://example.com"},
                {"auth",
                 {{"type", "basic"}, {"username", "user"}, {"password", "pass"}}},
            }
        )
    );
    RequestConfig req{.method = Method::GET, .path = "/"};
    auto r = build_request(conn, req);
    EXPECT_EQ(
        find_header(r.headers, "Authorization"),
        "Authorization: Basic " + x::base64::encode("user:pass")
    );
}

TEST(BuildRequestTest, ResolvesAPIKeyAsHeader) {
    auto conn = ConnectionConfig(
        x::json::Parser(
            json{
                {"base_url", "http://example.com"},
                {"auth",
                 {{"type", "api_key"}, {"header", "X-API-Key"}, {"key", "s123"}}},
            }
        )
    );
    RequestConfig req{.method = Method::GET, .path = "/"};
    auto r = build_request(conn, req);
    EXPECT_EQ(find_header(r.headers, "X-API-Key"), "X-API-Key: s123");
    EXPECT_EQ(r.url.find("X-API-Key"), std::string::npos);
}

TEST(BuildRequestTest, ResolvesV1APIKeyAsQueryParam) {
    auto conn = ConnectionConfig(
        x::json::Parser(
            json{
                {"base_url", "http://example.com"},
                {"auth",
                 {
                     {"type", "api_key"},
                     {"parameter", "api_key"},
                     {"key", "s123"},
                     {"send_as", "query_param"},
                 }},
            }
        )
    );
    RequestConfig req{.method = Method::GET, .path = "/"};
    auto r = build_request(conn, req);
    EXPECT_EQ(r.url, "http://example.com/?api_key=s123");
    EXPECT_FALSE(has_header(r.headers, "api_key"));
}

TEST(BuildRequestTest, SetsContentTypeForRequestBody) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
    RequestConfig req{
        .method = Method::POST,
        .path = "/",
        .request_content_type = "application/xml",
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(find_header(r.headers, "Content-Type"), "Content-Type: application/xml");
}

TEST(BuildRequestTest, NoContentTypeIfRequestContentTypeIsEmpty) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
    RequestConfig req{.method = Method::GET, .path = "/"};
    auto r = build_request(conn, req);
    EXPECT_FALSE(has_header(r.headers, "Content-Type"));
}

TEST(BuildRequestTest, NoContentTypeForPOSTIfRequestContentTypeIsEmpty) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
    RequestConfig req{.method = Method::POST, .path = "/", .request_content_type = ""};
    auto r = build_request(conn, req);
    EXPECT_FALSE(has_header(r.headers, "Content-Type"));
}

TEST(BuildRequestTest, ContentTypeForPOSTIfRequestContentTypeIsSet) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .request_content_type = "application/xml"
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(find_header(r.headers, "Content-Type"), "Content-Type: application/xml");
}

TEST(BuildRequestTest, ContentTypeForGETIfRequestContentTypeIsSet) {
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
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
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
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
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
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
    auto conn = ConnectionConfig(
        x::json::Parser(json{{"base_url", "http://example.com"}})
    );
    RequestConfig req{
        .method = Method::GET,
        .path = "/",
        .headers = {{"Content-Type", "application/json"}},
    };
    auto r = build_request(conn, req);
    EXPECT_EQ(r.headers, std::vector<std::string>{"Content-Type: application/json"});
}
}
