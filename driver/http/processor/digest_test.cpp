// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gmock/gmock.h"
#include "gtest/gtest.h"
#include <openssl/evp.h>

#include "x/cpp/defer/defer.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/curl/curl.h"
#include "driver/http/errors/errors.h"
#include "driver/http/processor/processor.h"
#include "driver/http/testutil/server.h"

namespace driver::http {
namespace {
using ::testing::ElementsAre;
using ::testing::HasSubstr;
using ::testing::IsEmpty;
using ::testing::Not;
using testutil::DigestAlgorithm;

const std::string USERNAME = "operator";
const std::string PASSWORD = "launch-code";

/// @brief starts a server that requires a Digest login on each route that is not open.
std::unique_ptr<testutil::Server>
serve(std::vector<testutil::Route> routes, testutil::DigestLogin login = {}) {
    login.username = USERNAME;
    login.password = PASSWORD;
    auto server = std::make_unique<testutil::Server>(testutil::ServerConfig{
        .routes = std::move(routes),
        .digest = std::move(login),
    });
    EXPECT_NIL(server->start());
    return server;
}

/// @returns a route at /run that answers 200 "ok".
testutil::Route run_route(const Method method) {
    return {
        .method = method,
        .path = "/run",
        .response_body = "ok",
        .content_type = "text/plain",
    };
}

/// @returns a request to /run that logs in with password.
Request run_request(
    const testutil::Server &server,
    const Method method,
    const std::string &password = PASSWORD
) {
    return {
        .url = server.base_url() + "/run?step=1",
        .method = method,
        .timeout = 5 * x::telem::SECOND,
        .digest = curl::DigestLogin{.username = USERNAME, .password = password},
        .body = has_request_body(method) ? "go" : "",
    };
}

/// @returns the body of each request that the server accepted, so each command that a
/// device ran.
std::vector<std::string> accepted_bodies(const testutil::Server &server) {
    std::vector<std::string> bodies;
    for (const auto &req: server.received_requests())
        if (req.accepted) bodies.push_back(req.body);
    return bodies;
}

/// @returns the error of a POST to a device whose 401 has challenge as its
/// WWW-Authenticate header, after it checks that the device got no login.
x::errors::Error refused_challenge(const std::string &challenge) {
    auto route = run_route(Method::POST);
    route.status_code = 401;
    if (!challenge.empty()) route.headers["WWW-Authenticate"] = challenge;
    route.open = true;
    const auto server = serve({route});
    Processor proc;
    const auto [resp, err] = proc.execute(run_request(*server, Method::POST));
    EXPECT_EQ(resp.status_code, 401);
    const auto received = server->received_requests();
    EXPECT_EQ(received.size(), 1);
    EXPECT_EQ(received.at(0).headers.count("Authorization"), 0);
    return err;
}
}

struct LoginCase {
    Method method;
    DigestAlgorithm algorithm;
};

class LoginTest : public ::testing::TestWithParam<LoginCase> {};

/// @brief it should log in with each method and algorithm, and send each request whole
/// so the device never gets an empty command.
TEST_P(LoginTest, SendsRequestOnceAccepted) {
    const auto [method, algorithm] = GetParam();
    const auto server = serve({run_route(method)}, {.algorithms = {algorithm}});
    Processor proc;
    const auto req = run_request(*server, method);
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.status_code, 200);
    EXPECT_EQ(resp.body, "ok");
    EXPECT_TRUE(resp.sent);
    const auto received = server->received_requests();
    ASSERT_EQ(received.size(), 2);
    EXPECT_EQ(received[0].body, req.body);
    EXPECT_FALSE(received[0].accepted);
    EXPECT_EQ(received[0].headers.count("Authorization"), 0);
    EXPECT_THAT(accepted_bodies(*server), ElementsAre(req.body));
}

INSTANTIATE_TEST_SUITE_P(
    DigestTest,
    LoginTest,
    ::testing::Values(
        LoginCase{Method::GET, DigestAlgorithm::MD5},
        LoginCase{Method::GET, DigestAlgorithm::SHA256},
        LoginCase{Method::POST, DigestAlgorithm::MD5},
        LoginCase{Method::POST, DigestAlgorithm::SHA256},
        LoginCase{Method::PUT, DigestAlgorithm::SHA256},
        LoginCase{Method::PATCH, DigestAlgorithm::SHA256},
        LoginCase{Method::DEL, DigestAlgorithm::MD5},
        LoginCase{Method::DEL, DigestAlgorithm::SHA256}
    )
);

/// @brief it should return the 401 of a wrong password after one try, with no text that
/// holds the password or a login value.
TEST(DigestTest, WrongPassword) {
    const auto server = serve({run_route(Method::POST)});
    Processor proc;
    const auto req = run_request(*server, Method::POST, "guess");
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.status_code, 401);
    EXPECT_EQ(server->received_requests().size(), 2);
    EXPECT_THAT(accepted_bodies(*server), IsEmpty());
    for (const auto &text: {resp.body, req.describe()}) {
        EXPECT_THAT(text, Not(HasSubstr("guess")));
        EXPECT_THAT(text, Not(HasSubstr("response=")));
    }
}

/// @brief it should answer the new challenge of a device that calls the nonce stale.
TEST(DigestTest, StaleNonce) {
    const auto server = serve(
        {{.path = "/run", .status_code = 307, .redirect_to = "/moved"},
         {.path = "/moved", .response_body = "ok"}},
        {.nonce_uses = 1}
    );
    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(run_request(*server, Method::GET)));
    EXPECT_EQ(resp.status_code, 200);
    EXPECT_EQ(resp.body, "ok");
    const auto received = server->received_requests();
    ASSERT_EQ(received.size(), 4);
    EXPECT_FALSE(received[2].accepted);
    EXPECT_TRUE(received[3].accepted);
}

/// @brief it should send a command again with its whole body after a stale nonce.
TEST(DigestTest, StaleNonceKeepsBody) {
    testutil::Route moved = run_route(Method::POST);
    moved.path = "/moved";
    auto first = run_route(Method::POST);
    first.status_code = 307;
    first.redirect_to = "/moved";
    const auto server = serve({first, moved}, {.nonce_uses = 1});
    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(run_request(*server, Method::POST)));
    EXPECT_EQ(resp.status_code, 200);
    for (const auto &req: server->received_requests())
        EXPECT_EQ(req.body, "go");
    EXPECT_THAT(accepted_bodies(*server), ElementsAre("go", "go"));
}

/// @brief it should send the login again for each new request.
TEST(DigestTest, EachRequestLogsIn) {
    const auto server = serve({run_route(Method::GET)});
    Processor proc;
    const auto req = run_request(*server, Method::GET);
    for (int i = 0; i < 3; i++)
        EXPECT_EQ(ASSERT_NIL_P(proc.execute(req)).status_code, 200);
    EXPECT_EQ(server->received_requests().size(), 6);
    EXPECT_EQ(accepted_bodies(*server).size(), 3);
}

/// @brief it should read from a device that asks for no login.
TEST(DigestTest, OpenDeviceRead) {
    auto route = run_route(Method::GET);
    route.open = true;
    const auto server = serve({route});
    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(run_request(*server, Method::GET)));
    EXPECT_EQ(resp.body, "ok");
    EXPECT_EQ(server->received_requests().size(), 1);
}

class OpenDeviceTest : public ::testing::TestWithParam<Method> {};

/// @brief it should fail a command that a device ran with no login, and say so. The
/// device gets the command once, whole.
TEST_P(OpenDeviceTest, FailsCommand) {
    auto route = run_route(GetParam());
    route.open = true;
    const auto server = serve({route});
    Processor proc;
    const auto req = run_request(*server, GetParam());
    const auto [resp, err] = proc.execute(req);
    ASSERT_MATCHES(err, errors::CRITICAL_ERROR);
    EXPECT_THAT(err.data(), HasSubstr("ran the request without a login"));
    EXPECT_TRUE(resp.sent);
    EXPECT_THAT(accepted_bodies(*server), ElementsAre(req.body));
}

INSTANTIATE_TEST_SUITE_P(
    DigestTest,
    OpenDeviceTest,
    ::testing::Values(Method::POST, Method::PUT, Method::PATCH, Method::DEL)
);

/// @brief it should return an error status that comes before the login as it is.
TEST(DigestTest, ErrorStatusBeforeLogin) {
    auto route = run_route(Method::POST);
    route.open = true;
    route.status_code = 503;
    const auto server = serve({route});
    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(run_request(*server, Method::POST)));
    EXPECT_EQ(resp.status_code, 503);
    EXPECT_EQ(server->received_requests().size(), 1);
}

/// @brief it should not send a command again when the device redirected it to a page
/// that asks for a login, since the device may have run it.
TEST(DigestTest, LoginAfterRedirectOfCommand) {
    auto route = run_route(Method::POST);
    route.open = true;
    route.status_code = 303;
    route.redirect_to = "/status";
    const auto server = serve({route, {.path = "/status", .response_body = "ok"}});
    Processor proc;
    const auto [resp, err] = proc.execute(run_request(*server, Method::POST));
    ASSERT_MATCHES(err, errors::CRITICAL_ERROR);
    EXPECT_THAT(err.data(), HasSubstr("may have run the request"));
    EXPECT_TRUE(resp.sent);
    EXPECT_THAT(accepted_bodies(*server), ElementsAre("go"));
}

/// @brief it should log in again from the start when an idempotent request got a
/// redirect before the login.
TEST(DigestTest, LoginAfterRedirectOfRead) {
    const auto server = serve(
        {{.path = "/run", .status_code = 302, .redirect_to = "/data", .open = true},
         {.path = "/data", .response_body = "ok"}}
    );
    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(run_request(*server, Method::GET)));
    EXPECT_EQ(resp.status_code, 200);
    EXPECT_EQ(resp.body, "ok");
}

/// @brief it should not send the login to another origin.
TEST(DigestTest, RedirectToAnotherOrigin) {
    const auto other = serve({run_route(Method::GET)});
    const auto server = serve({{
        .path = "/run",
        .status_code = 307,
        .redirect_to = other->base_url() + "/run",
    }});
    Processor proc;
    const auto [resp, err] = proc.execute(run_request(*server, Method::GET));
    ASSERT_MATCHES(err, errors::CRITICAL_ERROR);
    EXPECT_THAT(err.data(), HasSubstr("refused redirect"));
    EXPECT_THAT(other->received_requests(), IsEmpty());
}

/// @brief it should count the timeout of a request from its first try.
TEST(DigestTest, TimeoutCoversBothTries) {
    auto route = run_route(Method::GET);
    route.delay = 10 * x::telem::SECOND;
    const auto server = serve({route});
    Processor proc;
    auto req = run_request(*server, Method::GET);
    req.timeout = 200 * x::telem::MILLISECOND;
    const auto start = x::telem::Timestamp::now();
    const auto [resp, err] = proc.execute(req);
    ASSERT_MATCHES(err, errors::UNREACHABLE_ERROR);
    EXPECT_TRUE(resp.sent);
    EXPECT_LT(x::telem::Timestamp::now() - start, 5 * x::telem::SECOND);
}

/// @brief it should say what a device asks for when the Driver cannot log in to it.
TEST(DigestTest, ChallengeThatDriverCannotAnswer) {
    const auto basic = refused_challenge(R"(Basic realm="device")");
    ASSERT_MATCHES(basic, errors::CRITICAL_ERROR);
    EXPECT_THAT(basic.data(), HasSubstr("did not ask for a Digest login"));
    EXPECT_THAT(
        refused_challenge("").data(),
        HasSubstr("did not ask for a Digest login")
    );
    EXPECT_THAT(
        refused_challenge(R"(Digest realm="d", nonce="n", algorithm="SHA-1")").data(),
        HasSubstr("a Digest login with SHA-1, which the Driver does not support")
    );
    EXPECT_THAT(
        refused_challenge(R"(Digest realm="d", algorithm=MD5, qop="auth")").data(),
        HasSubstr("a Digest login with no nonce")
    );
}

/// @brief it should refuse a login with MD5 when OpenSSL gives only approved hashes, as
/// in FIPS mode, and send no login.
TEST(DigestTest, FIPSModeRefusesMD5) {
    const auto server = serve(
        {run_route(Method::POST)},
        {.algorithms = {DigestAlgorithm::MD5}}
    );
    Processor proc;
    ASSERT_EQ(EVP_set_default_properties(nullptr, "fips=yes"), 1);
    const x::defer::defer restore([] { EVP_set_default_properties(nullptr, ""); });
    const auto [resp, err] = proc.execute(run_request(*server, Method::POST));
    ASSERT_MATCHES(err, errors::CRITICAL_ERROR);
    EXPECT_THAT(err.data(), HasSubstr("with MD5, which FIPS mode refuses"));
    EXPECT_EQ(server->received_requests().size(), 1);
    EXPECT_THAT(accepted_bodies(*server), IsEmpty());
}
}
