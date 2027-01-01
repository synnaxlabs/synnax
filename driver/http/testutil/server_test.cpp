// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <map>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/http/testutil/server.h"
// Disable GCC 13 false positive warning in <regex> header (included by httplib.h)
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wmaybe-uninitialized"
#endif
#include "httplib.h"
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic pop
#endif

using namespace driver::http;

namespace {
/// @returns the config of a server with one route that answers the method and path
/// with the text body.
testutil::ServerConfig
text_config(const Method method, const std::string &path, const std::string &body) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = method,
        .path = path,
        .status_code = 200,
        .response_body = body,
        .content_type = "text/plain",
    }};
    return cfg;
}
}

TEST(MockServerTest, ServesGETRoute) {
    testutil::Server server(text_config(Method::GET, "/ping", "pong"));
    ASSERT_NIL(server.start());
    EXPECT_TRUE(server.base_url().find("http://") == 0);

    httplib::Client client(server.base_url());
    auto res = client.Get("/ping");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 200);
    EXPECT_EQ(res->body, "pong");

    server.stop();
}

TEST(MockServerTest, ServesPOSTRoute) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::POST,
        .path = "/submit",
        .status_code = 201,
        .response_body = R"({"id": 1})",
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    auto res = cli.Post("/submit", R"({"name": "test"})", "application/json");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 201);
    EXPECT_EQ(res->body, R"({"id": 1})");

    server.stop();
}

TEST(MockServerTest, ServesPUTRoute) {
    testutil::Server server(text_config(Method::PUT, "/update", "updated"));
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    auto res = cli.Put("/update", "{}", "application/json");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 200);
    EXPECT_EQ(res->body, "updated");

    server.stop();
}

TEST(MockServerTest, ServesDELETERoute) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::DEL,
        .path = "/remove",
        .status_code = 204,
        .content_type = "text/plain",
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    auto res = cli.Delete("/remove");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 204);

    server.stop();
}

TEST(MockServerTest, ServesPATCHRoute) {
    testutil::Server server(text_config(Method::PATCH, "/patch", "patched"));
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    auto res = cli.Patch("/patch", "{}", "application/json");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 200);
    EXPECT_EQ(res->body, "patched");

    server.stop();
}

TEST(MockServerTest, MultipleRoutes) {
    testutil::ServerConfig cfg;
    cfg.routes = {
        {.method = Method::GET, .path = "/a", .response_body = "A"},
        {.method = Method::GET, .path = "/b", .response_body = "B"},
        {.method = Method::POST, .path = "/c", .response_body = "C"},
    };
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());

    auto a = cli.Get("/a");
    ASSERT_NE(a, nullptr);
    EXPECT_EQ(a->body, "A");

    auto b = cli.Get("/b");
    ASSERT_NE(b, nullptr);
    EXPECT_EQ(b->body, "B");

    auto c = cli.Post("/c", "", "text/plain");
    ASSERT_NE(c, nullptr);
    EXPECT_EQ(c->body, "C");

    server.stop();
}

TEST(MockServerTest, CustomStatusCode) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::GET,
        .path = "/error",
        .status_code = 503,
        .response_body = "service unavailable",
        .content_type = "text/plain",
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    auto res = cli.Get("/error");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 503);
    EXPECT_EQ(res->body, "service unavailable");

    server.stop();
}

TEST(MockServerTest, ResponseDelay) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::GET,
        .path = "/slow",
        .response_body = "delayed",
        .content_type = "text/plain",
        .delay = 200 * x::telem::MILLISECOND,
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    const auto before = std::chrono::steady_clock::now();
    auto res = cli.Get("/slow");
    const auto elapsed = std::chrono::steady_clock::now() - before;

    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->body, "delayed");
    EXPECT_GE(
        std::chrono::duration_cast<std::chrono::milliseconds>(elapsed).count(),
        150
    );

    server.stop();
}

TEST(MockServerTest, LogsReceivedRequests) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::POST,
        .path = "/log",
        .response_body = "ok",
        .content_type = "text/plain",
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    cli.Post("/log", "hello", "text/plain");

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].method, Method::POST);
    EXPECT_EQ(reqs[0].path, "/log");
    EXPECT_EQ(reqs[0].body, "hello");

    server.stop();
}

TEST(MockServerTest, LogsQueryParams) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::GET,
        .path = "/search",
        .response_body = "ok",
        .content_type = "text/plain",
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    auto res = cli.Get("/search?q=hello%20world&tag=a%26b%3Dc");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 200);

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].query_params.find("q")->second, "hello world");
    EXPECT_EQ(reqs[0].query_params.find("tag")->second, "a&b=c");

    server.stop();
}

TEST(MockServerTest, BaseURLUsesHTTPScheme) {
    testutil::ServerConfig cfg;
    cfg.routes = {{.path = "/x", .response_body = "x"}};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    EXPECT_TRUE(server.base_url().find("http://") == 0);
    EXPECT_FALSE(server.base_url().contains("https://"));

    server.stop();
}

TEST(MockServerTest, BaseURLUsesHTTPSScheme) {
    testutil::ServerConfig cfg;
    cfg.secure = true;
    cfg.cert_path = "driver/http/testutil/test_cert.pem";
    cfg.key_path = "driver/http/testutil/test_key.pem";
    cfg.routes = {{.path = "/x", .response_body = "x"}};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    EXPECT_TRUE(server.base_url().find("https://") == 0);

    server.stop();
}

TEST(MockServerTest, SecureServesGetRoute) {
    testutil::ServerConfig cfg;
    cfg.secure = true;
    cfg.cert_path = "driver/http/testutil/test_cert.pem";
    cfg.key_path = "driver/http/testutil/test_key.pem";
    cfg.routes = {{
        .method = Method::GET,
        .path = "/secure",
        .status_code = 200,
        .response_body = "secure-ok",
        .content_type = "text/plain",
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());
    EXPECT_TRUE(server.base_url().find("https://") == 0);

    httplib::Client cli(server.base_url());
    cli.enable_server_certificate_verification(false);
    auto res = cli.Get("/secure");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 200);
    EXPECT_EQ(res->body, "secure-ok");

    server.stop();
}

TEST(MockServerTest, SecureServesPOSTRoute) {
    testutil::ServerConfig cfg;
    cfg.secure = true;
    cfg.cert_path = "driver/http/testutil/test_cert.pem";
    cfg.key_path = "driver/http/testutil/test_key.pem";
    cfg.routes = {{
        .method = Method::POST,
        .path = "/secure-post",
        .status_code = 201,
        .response_body = R"({"ok": true})",
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    cli.enable_server_certificate_verification(false);
    auto res = cli.Post("/secure-post", R"({"data": 42})", "application/json");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 201);
    EXPECT_EQ(res->body, R"({"ok": true})");

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, R"({"data": 42})");

    server.stop();
}

TEST(MockServerTest, SecureLogsRequests) {
    testutil::ServerConfig cfg;
    cfg.secure = true;
    cfg.cert_path = "driver/http/testutil/test_cert.pem";
    cfg.key_path = "driver/http/testutil/test_key.pem";
    cfg.routes = {{
        .method = Method::GET,
        .path = "/log-secure",
        .response_body = "ok",
        .content_type = "text/plain",
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    cli.enable_server_certificate_verification(false);
    cli.Get("/log-secure");

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].method, Method::GET);
    EXPECT_EQ(reqs[0].path, "/log-secure");

    server.stop();
}

TEST(MockServerTest, SecureInvalidCertFailsStart) {
    testutil::ServerConfig cfg;
    cfg.secure = true;
    cfg.cert_path = "nonexistent_cert.pem";
    cfg.key_path = "nonexistent_key.pem";
    cfg.routes = {{.path = "/x", .response_body = "x"}};
    testutil::Server server(cfg);
    ASSERT_OCCURRED_AS(
        server.start(),
        x::errors::Error("mock server is not valid (bad TLS cert?)")
    );
}

TEST(MockServerTest, ServesOptionsRoute) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::OPTIONS,
        .path = "/api/opts",
        .status_code = 204,
        .response_body = "",
        .content_type = "text/plain",
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    auto res = cli.Options("/api/opts");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 204);

    server.stop();
}

TEST(MockServerTest, HEADRouteRegistrationErrors) {
    testutil::ServerConfig cfg;
    cfg.routes = {{.method = Method::HEAD, .path = "/x", .response_body = "x"}};
    EXPECT_THROW(testutil::Server server(cfg), std::runtime_error);
}

/// @brief it should refuse a QUERY route, which httplib cannot serve.
TEST(MockServerTest, QUERYRouteRegistrationErrors) {
    testutil::ServerConfig cfg;
    cfg.routes = {{.method = Method::QUERY_METHOD, .path = "/x", .response_body = "x"}};
    EXPECT_THROW(testutil::Server server(cfg), std::runtime_error);
}

/// @brief it should serve requests after a stop and restart on the same port.
TEST(MockServerTest, RestartReusesSamePort) {
    testutil::Server server(text_config(Method::GET, "/ping", "pong"));
    ASSERT_NIL(server.start());

    const auto url = server.base_url();
    httplib::Client cli(url);

    auto res1 = cli.Get("/ping");
    ASSERT_NE(res1, nullptr);
    EXPECT_EQ(res1->body, "pong");

    server.stop();

    // Restart — should bind to the same port.
    ASSERT_NIL(server.start());
    EXPECT_EQ(server.base_url(), url);

    // The same client (same URL) should still work.
    httplib::Client cli2(server.base_url());
    auto res2 = cli2.Get("/ping");
    ASSERT_NE(res2, nullptr);
    EXPECT_EQ(res2->body, "pong");

    server.stop();
}

/// @brief it should accumulate requests across restarts unless cleared.
TEST(MockServerTest, RestartAccumulatesRequests) {
    testutil::Server server(text_config(Method::POST, "/data", "ok"));
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    cli.Post("/data", "first", "text/plain");
    ASSERT_EQ(server.received_requests().size(), 1);

    server.stop();
    ASSERT_NIL(server.start());

    httplib::Client cli2(server.base_url());
    cli2.Post("/data", "second", "text/plain");

    // Both requests should be present.
    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_EQ(reqs[0].body, "first");
    EXPECT_EQ(reqs[1].body, "second");

    server.stop();
}

/// @brief it should clear all recorded requests.
TEST(MockServerTest, ClearRequests) {
    testutil::Server server(text_config(Method::GET, "/ping", "pong"));
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    cli.Get("/ping");
    cli.Get("/ping");
    ASSERT_EQ(server.received_requests().size(), 2);

    server.clear_requests();
    EXPECT_EQ(server.received_requests().size(), 0);

    // New requests should still be recorded after clearing.
    cli.Get("/ping");
    EXPECT_EQ(server.received_requests().size(), 1);

    server.stop();
}

/// @brief it should clear requests across a restart cycle.
TEST(MockServerTest, ClearRequestsAcrossRestart) {
    testutil::Server server(text_config(Method::POST, "/data", "ok"));
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());
    cli.Post("/data", "before", "text/plain");

    server.stop();
    server.clear_requests();
    ASSERT_NIL(server.start());

    httplib::Client cli2(server.base_url());
    cli2.Post("/data", "after", "text/plain");

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, "after");

    server.stop();
}

TEST(MockServerTest, RedirectRoute) {
    testutil::ServerConfig cfg;
    cfg.routes = {
        {
            .method = Method::GET,
            .path = "/old",
            .status_code = 302,
            .redirect_to = "/new",
        },
        {
            .method = Method::GET,
            .path = "/new",
            .status_code = 200,
            .response_body = "arrived",
            .content_type = "text/plain",
        },
    };
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    // Without following redirects, the client should see the 302.
    httplib::Client cli(server.base_url());
    cli.set_follow_location(false);
    auto res = cli.Get("/old");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 302);
    EXPECT_EQ(res->get_header_value("Location"), "/new");

    // The redirect endpoint itself should serve normally.
    auto res2 = cli.Get("/new");
    ASSERT_NE(res2, nullptr);
    EXPECT_EQ(res2->status, 200);
    EXPECT_EQ(res2->body, "arrived");

    // Both requests should be logged.
    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_EQ(reqs[0].path, "/old");
    EXPECT_EQ(reqs[1].path, "/new");

    server.stop();
}

/// @brief remaining_failures should return the error status for the configured number
/// of requests, then switch to 200.
TEST(MockServerTest, RemainingFailuresCountdown) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::POST,
        .path = "/flaky",
        .status_code = 500,
        .response_body = R"({"error":"internal"})",
        .remaining_failures = 2,
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());

    auto res1 = cli.Post("/flaky", "{}", "application/json");
    ASSERT_NE(res1, nullptr);
    EXPECT_EQ(res1->status, 500);

    auto res2 = cli.Post("/flaky", "{}", "application/json");
    ASSERT_NE(res2, nullptr);
    EXPECT_EQ(res2->status, 500);

    auto res3 = cli.Post("/flaky", "{}", "application/json");
    ASSERT_NE(res3, nullptr);
    EXPECT_EQ(res3->status, 200);

    auto res4 = cli.Post("/flaky", "{}", "application/json");
    ASSERT_NE(res4, nullptr);
    EXPECT_EQ(res4->status, 200);

    EXPECT_EQ(server.received_requests().size(), 4);

    server.stop();
}

/// @brief remaining_failures=0 should always use the configured status_code.
TEST(MockServerTest, RemainingFailuresZeroUsesConfiguredStatus) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::GET,
        .path = "/stable",
        .status_code = 503,
        .response_body = "unavailable",
        .content_type = "text/plain",
        .remaining_failures = 0,
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());

    auto res1 = cli.Get("/stable");
    ASSERT_NE(res1, nullptr);
    EXPECT_EQ(res1->status, 503);
    EXPECT_EQ(res1->body, "unavailable");

    auto res2 = cli.Get("/stable");
    ASSERT_NE(res2, nullptr);
    EXPECT_EQ(res2->status, 503);

    server.stop();
}

/// @brief remaining_failures=1 should fail once then succeed on all subsequent
/// requests.
TEST(MockServerTest, RemainingFailuresOneFailsThenSucceeds) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::PUT,
        .path = "/once",
        .status_code = 429,
        .response_body = R"({"error":"rate limited"})",
        .remaining_failures = 1,
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());

    auto res1 = cli.Put("/once", "{}", "application/json");
    ASSERT_NE(res1, nullptr);
    EXPECT_EQ(res1->status, 429);

    auto res2 = cli.Put("/once", "{}", "application/json");
    ASSERT_NE(res2, nullptr);
    EXPECT_EQ(res2->status, 200);

    auto res3 = cli.Put("/once", "{}", "application/json");
    ASSERT_NE(res3, nullptr);
    EXPECT_EQ(res3->status, 200);

    server.stop();
}

/// @brief remaining_failures counters should reset when the server is restarted.
TEST(MockServerTest, RemainingFailuresResetsOnRestart) {
    testutil::ServerConfig cfg;
    cfg.routes = {{
        .method = Method::POST,
        .path = "/reset",
        .status_code = 500,
        .response_body = R"({"error":"internal"})",
        .remaining_failures = 1,
    }};
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client cli(server.base_url());

    auto res1 = cli.Post("/reset", "{}", "application/json");
    ASSERT_NE(res1, nullptr);
    EXPECT_EQ(res1->status, 500);

    auto res2 = cli.Post("/reset", "{}", "application/json");
    ASSERT_NE(res2, nullptr);
    EXPECT_EQ(res2->status, 200);

    server.stop();
    server.clear_requests();
    ASSERT_NIL(server.start());

    httplib::Client cli2(server.base_url());

    auto res3 = cli2.Post("/reset", "{}", "application/json");
    ASSERT_NE(res3, nullptr);
    EXPECT_EQ(res3->status, 500);

    auto res4 = cli2.Post("/reset", "{}", "application/json");
    ASSERT_NE(res4, nullptr);
    EXPECT_EQ(res4->status, 200);

    server.stop();
}

namespace {
/// @returns the config of a server with one POST route at /run that requires a login.
testutil::ServerConfig digest_config(testutil::DigestLogin login) {
    auto cfg = text_config(Method::POST, "/run", "done");
    login.username = "operator";
    login.password = "launch";
    cfg.digest = std::move(login);
    return cfg;
}

class DigestAlgorithmTest : public testing::TestWithParam<testutil::DigestAlgorithm> {};
}

/// @brief it should accept a request that proves the password with each algorithm.
TEST_P(DigestAlgorithmTest, AcceptsLogin) {
    testutil::Server server(digest_config({.algorithms = {GetParam()}}));
    ASSERT_NIL(server.start());

    httplib::Client client(server.base_url());
    client.set_digest_auth("operator", "launch");
    const auto res = client.Post("/run?step=1", "go", "text/plain");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 200);
    EXPECT_EQ(res->body, "done");

    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_FALSE(reqs[0].accepted);
    EXPECT_TRUE(reqs[1].accepted);
    EXPECT_EQ(reqs[1].body, "go");
}

INSTANTIATE_TEST_SUITE_P(
    MockServerTest,
    DigestAlgorithmTest,
    testing::Values(testutil::DigestAlgorithm::MD5, testutil::DigestAlgorithm::SHA256)
);

/// @brief it should refuse a request with no login, and give each challenge in order.
TEST(MockServerTest, DigestChallenges) {
    testutil::Server server(digest_config(
        {.algorithms =
             {testutil::DigestAlgorithm::SHA256, testutil::DigestAlgorithm::MD5}}
    ));
    ASSERT_NIL(server.start());

    httplib::Client client(server.base_url());
    const auto res = client.Post("/run", "go", "text/plain");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 401);
    ASSERT_EQ(res->get_header_value_count("WWW-Authenticate"), 2);
    EXPECT_EQ(
        res->get_header_value("WWW-Authenticate", "", 0),
        R"(Digest realm="device", qop="auth", algorithm=SHA-256, nonce="nonce-0")"
    );
    EXPECT_EQ(
        res->get_header_value("WWW-Authenticate", "", 1),
        R"(Digest realm="device", qop="auth", algorithm=MD5, nonce="nonce-0")"
    );
}

/// @brief it should refuse a wrong user name, a wrong password, and a Basic login.
TEST(MockServerTest, DigestRefusesWrongLogin) {
    testutil::Server server(digest_config({}));
    ASSERT_NIL(server.start());

    const std::vector<std::pair<std::string, std::string>> logins = {
        {"operator", "wrong"},
        {"wrong", "launch"},
    };
    for (const auto &[username, password]: logins) {
        httplib::Client client(server.base_url());
        client.set_digest_auth(username, password);
        const auto res = client.Post("/run", "go", "text/plain");
        ASSERT_NE(res, nullptr);
        EXPECT_EQ(res->status, 401);
    }
    httplib::Client client(server.base_url());
    client.set_basic_auth("operator", "launch");
    const auto res = client.Post("/run", "go", "text/plain");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 401);
    for (const auto &req: server.received_requests())
        EXPECT_FALSE(req.accepted);
}

/// @brief it should accept a request with no login on an open route.
TEST(MockServerTest, DigestOpenRoute) {
    auto cfg = digest_config({});
    cfg.routes[0].open = true;
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());

    httplib::Client client(server.base_url());
    const auto res = client.Post("/run", "go", "text/plain");
    ASSERT_NE(res, nullptr);
    EXPECT_EQ(res->status, 200);
    ASSERT_EQ(server.received_requests().size(), 1);
    EXPECT_TRUE(server.received_requests()[0].accepted);
}

/// @brief it should call a nonce stale after its last use, and refuse a count that it
/// has seen.
TEST(MockServerTest, DigestStaleNonce) {
    testutil::Server server(digest_config({.nonce_uses = 2}));
    ASSERT_NIL(server.start());

    httplib::Client client(server.base_url());
    const auto challenge = client.Post("/run", "go", "text/plain");
    ASSERT_NE(challenge, nullptr);
    std::map<std::string, std::string> params;
    ASSERT_TRUE(httplib::detail::parse_www_authenticate(*challenge, params, false));

    httplib::Request req;
    req.method = "POST";
    const auto post = [&](const std::size_t count) {
        const auto header = httplib::detail::make_digest_authentication_header(
            req,
            "/run",
            params,
            count,
            "cnonce",
            "operator",
            "launch"
        );
        return client.Post("/run", {header}, "go", "text/plain");
    };
    const auto first = post(1);
    ASSERT_NE(first, nullptr);
    EXPECT_EQ(first->status, 200);
    const auto repeated = post(1);
    ASSERT_NE(repeated, nullptr);
    EXPECT_EQ(repeated->status, 401);
    const auto second = post(2);
    ASSERT_NE(second, nullptr);
    EXPECT_EQ(second->status, 200);
    const auto stale = post(3);
    ASSERT_NE(stale, nullptr);
    EXPECT_EQ(stale->status, 401);
    EXPECT_TRUE(stale->get_header_value("WWW-Authenticate").ends_with(", stale=true"));
}

namespace {
/// @returns the Authorization header that logs in to a POST to /run with the challenge
/// in res.
std::string digest_header(const httplib::Response &res) {
    std::map<std::string, std::string> params;
    EXPECT_TRUE(httplib::detail::parse_www_authenticate(res, params, false));
    httplib::Request req;
    req.method = "POST";
    return httplib::detail::make_digest_authentication_header(
               req,
               "/run",
               params,
               1,
               "cnonce",
               "operator",
               "launch"
    )
        .second;
}
}

/// @brief it should refuse a nonce from before a restart, as a device that rebooted
/// does, and give a new one.
TEST(MockServerTest, DigestRestartForgetsNonces) {
    testutil::Server server(digest_config({}));
    ASSERT_NIL(server.start());
    httplib::Client client(server.base_url());
    const auto before = client.Post("/run", "go", "text/plain");
    ASSERT_NE(before, nullptr);
    const auto header = digest_header(*before);

    server.stop();
    ASSERT_NIL(server.start());
    for (int i = 0; i < 2; i++) {
        const auto
            res = client.Post("/run", {{"Authorization", header}}, "go", "text/plain");
        ASSERT_NE(res, nullptr);
        EXPECT_EQ(res->status, 401);
        EXPECT_NE(
            res->get_header_value("WWW-Authenticate"),
            before->get_header_value("WWW-Authenticate")
        );
        EXPECT_FALSE(res->get_header_value("WWW-Authenticate").contains("nonce-0"));
    }
}

/// @brief it should refuse a login whose parameters are missing or malformed with a
/// 401, and log the request.
TEST(MockServerTest, DigestRefusesMalformedLogin) {
    testutil::Server server(digest_config({}));
    ASSERT_NIL(server.start());
    httplib::Client client(server.base_url());
    const std::string count = "nc=00000001";
    const std::vector<std::pair<std::string, std::string>> changes = {
        {count + ", ", ""},
        {count, "nc="},
        {count, "nc=0000000g"},
        {count, "nc=-0000001"},
        {count, "nc=1"},
        {count, "nc=000000001"},
        {R"(cnonce="cnonce", )", ""},
        {"response=", "answer="},
        {"username=", "user="},
        {R"(uri="/run")", R"(uri="/run)"},
    };
    for (const auto &[from, to]: changes) {
        server.clear_requests();
        const auto challenge = client.Post("/run", "go", "text/plain");
        ASSERT_NE(challenge, nullptr);
        auto header = digest_header(*challenge);
        const auto pos = header.find(from);
        ASSERT_NE(pos, std::string::npos) << from;
        header.replace(pos, from.size(), to);
        const auto
            res = client.Post("/run", {{"Authorization", header}}, "go", "text/plain");
        ASSERT_NE(res, nullptr);
        EXPECT_EQ(res->status, 401) << header;
        const auto received = server.received_requests();
        ASSERT_EQ(received.size(), 2) << header;
        EXPECT_FALSE(received[1].accepted) << header;
    }
}
