// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstddef>
#include <fstream>
#include <iterator>
#include <map>
#include <memory>
#include <ostream>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "absl/strings/match.h"
#include "gmock/gmock.h"
#include "gtest/gtest.h"
#include <openssl/evp.h>

#include "x/cpp/defer/defer.h"
#include "x/cpp/env/env.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/curl/curl.h"
#include "driver/http/device/device.h"
#include "driver/http/errors/errors.h"
#include "driver/http/processor/processor.h"
#include "driver/http/testutil/server.h"
#include "driver/http/types/types.h"

namespace driver::http {
namespace {
using ::testing::Contains;
using ::testing::ElementsAre;
using ::testing::HasSubstr;
using ::testing::IsEmpty;
using ::testing::Not;
using ::testing::Pair;
using testutil::DigestAlgorithm;

// Only bounds a hang. A loaded runner can stall a loopback request for seconds, so a
// test that wants a timeout sets a short one itself.
const auto TIMEOUT = 5 * x::telem::SECOND;
const std::string CERT_PATH = "driver/http/testutil/test_cert.pem";
/// Names localhost in its Common Name only. It has the key of CERT_PATH.
const std::string COMMON_NAME_CERT_PATH = "driver/http/testutil/"
                                          "test_common_name_cert.pem";
const std::string KEY_PATH = "driver/http/testutil/test_key.pem";

std::string read_file(const std::string &path) {
    std::ifstream file(path);
    return {std::istreambuf_iterator<char>(file), std::istreambuf_iterator<char>()};
}

/// @brief starts a mock server with routes. The server stops when it is destroyed.
std::unique_ptr<testutil::Server> serve(std::vector<testutil::Route> routes) {
    auto server = std::make_unique<testutil::Server>(
        testutil::ServerConfig{.routes = std::move(routes)}
    );
    EXPECT_NIL(server->start());
    return server;
}

/// @brief returns a GET route on path that answers 200 "ok" after delay.
testutil::Route
route(const std::string &path, const x::telem::TimeSpan delay = x::telem::TimeSpan()) {
    return {
        .path = path,
        .response_body = "ok",
        .content_type = "text/plain",
        .delay = delay,
    };
}

/// @returns a started TLS server with a route at "/r" that answers 200 "ok".
/// @param client_cert_required whether the server asks for a client certificate.
std::unique_ptr<testutil::Server> serve_tls(const bool client_cert_required = false) {
    auto server = std::make_unique<testutil::Server>(testutil::ServerConfig{
        .routes = {route("/r")},
        .secure = true,
        .cert_path = CERT_PATH,
        .key_path = KEY_PATH,
        .client_ca_path = client_cert_required ? CERT_PATH : "",
    });
    EXPECT_NIL(server->start());
    return server;
}

Request make_request(
    const std::string &base_url,
    const std::string &path = "",
    Method method = Method::GET
) {
    return Request{
        .url = base_url + path,
        .method = method,
        .timeout = TIMEOUT,
    };
}

Request make_gated_request(
    const std::string &base_url,
    const std::string &path,
    const std::size_t cap
) {
    auto req = make_request(base_url, path);
    req.base_url = base_url;
    req.max_concurrent_requests = cap;
    return req;
}
}

struct MethodCase {
    Method method;
    /// @brief body of the request.
    std::string body;
    /// @brief body that the server receives.
    std::string received;
};

class MethodTest : public ::testing::TestWithParam<MethodCase> {};

/// @brief it should send each method, and a body only with a method that takes one.
TEST_P(MethodTest, SendsMethodAndBody) {
    const auto &[method, body, received] = GetParam();
    const auto server = serve({{
        .method = method,
        .path = "/r",
        .status_code = 201,
        .response_body = "ok",
    }});
    auto req = make_request(server->base_url(), "/r", method);
    req.body = body;

    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.status_code, 201);
    EXPECT_EQ(resp.body, "ok");
    EXPECT_GT(resp.time_range.end, resp.time_range.start);
    const auto reqs = server->received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].method, method);
    EXPECT_EQ(reqs[0].body, received);
}

INSTANTIATE_TEST_SUITE_P(
    Methods,
    MethodTest,
    ::testing::Values(
        MethodCase{Method::GET, "{}", ""},
        MethodCase{Method::DEL, "{}", ""},
        MethodCase{Method::POST, "{}", "{}"},
        MethodCase{Method::POST, "", ""},
        MethodCase{Method::PUT, "{}", "{}"},
        MethodCase{Method::PATCH, "{}", "{}"},
        MethodCase{Method::OPTIONS, "", ""}
    )
);

/// @brief it should send the headers and the URL query as given.
TEST(ProcessorTest, SendsHeadersAndQueryAsGiven) {
    const auto server = serve({route("/r")});
    auto req = make_request(server->base_url(), "/r?key=secret&q=a%20b&tag=a%26b%3Dc");
    req.headers = {"Authorization: Bearer token", "X-API-Key: secret"};

    Processor proc;
    ASSERT_NIL_P(proc.execute(req));
    const auto reqs = server->received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_THAT(reqs[0].headers, Contains(Pair("Authorization", "Bearer token")));
    EXPECT_THAT(reqs[0].headers, Contains(Pair("X-API-Key", "secret")));
    EXPECT_EQ(
        reqs[0].query_params,
        (std::multimap<std::string, std::string>{
            {"key", "secret"},
            {"q", "a b"},
            {"tag", "a&b=c"},
        })
    );
}

/// @brief it should name the Driver and its version in the User-Agent header.
TEST(ProcessorTest, SendsDriverUserAgent) {
    const auto server = serve({route("/r")});

    Processor proc;
    ASSERT_NIL_P(proc.execute(make_request(server->base_url(), "/r")));
    const auto reqs = server->received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_THAT(reqs[0].headers, Contains(Pair("User-Agent", curl::user_agent())));
}

/// @brief it should send only the User-Agent header of the request when it has one, in
/// any letter case.
TEST(ProcessorTest, RequestUserAgentReplacesDefault) {
    for (const std::string name: {"User-Agent", "user-agent", "USER-AGENT"}) {
        const auto server = serve({route("/r")});
        auto req = make_request(server->base_url(), "/r");
        req.headers = {name + ": custom/1.0"};

        Processor proc;
        ASSERT_NIL_P(proc.execute(req));
        const auto reqs = server->received_requests();
        ASSERT_EQ(reqs.size(), 1);
        std::vector<std::string> agents;
        for (const auto &[key, value]: reqs[0].headers)
            if (absl::EqualsIgnoreCase(key, "User-Agent")) agents.push_back(value);
        EXPECT_EQ(agents, std::vector<std::string>{"custom/1.0"});
    }
}

/// @brief it should fail a request that runs past its timeout as unreachable.
TEST(ProcessorTest, TimeoutError) {
    const auto server = serve({route("/slow", 2 * x::telem::SECOND)});
    auto req = make_request(server->base_url(), "/slow");
    req.timeout = x::telem::MILLISECOND;

    Processor proc;
    ASSERT_OCCURRED_AS_P(proc.execute(req), errors::UNREACHABLE_ERROR);
}

/// @brief it should fail a request to a host that does not answer as unreachable.
TEST(ProcessorTest, UnreachableError) {
    const Request req{
        .url = "http://192.0.2.1:1/",
        .timeout = 100 * x::telem::MILLISECOND,
    };

    Processor proc;
    ASSERT_OCCURRED_AS_P(proc.execute(req), errors::UNREACHABLE_ERROR);
}

/// @brief it should fail a sent request that gets an empty reply as temporary, not as
/// unreachable.
TEST(ProcessorTest, EmptyReplyIsTemporary) {
    testutil::HangupServer server(testutil::Hangup::CLOSE);
    ASSERT_NIL(server.start());
    Processor proc;
    const auto [resp, err] = proc.execute(make_request(server.base_url(), "/"));
    ASSERT_OCCURRED_AS(err, errors::TEMPORARY_ERROR);
    EXPECT_FALSE(err.matches(errors::UNREACHABLE_ERROR));
    EXPECT_TRUE(resp.sent);
}

/// @brief it should fail a sent request whose connection resets as temporary, not as
/// unreachable.
TEST(ProcessorTest, ConnectionResetIsTemporary) {
    testutil::HangupServer server(testutil::Hangup::RESET);
    ASSERT_NIL(server.start());
    Processor proc;
    const auto [resp, err] = proc.execute(make_request(server.base_url(), "/"));
    ASSERT_OCCURRED_AS(err, errors::TEMPORARY_ERROR);
    EXPECT_FALSE(err.matches(errors::UNREACHABLE_ERROR));
    EXPECT_TRUE(resp.sent);
}

/// @brief it should still send the queued requests to a device that reset an earlier
/// connection, since the device was reached.
TEST(ProcessorTest, ConnectionResetDoesNotSkipQueue) {
    testutil::HangupServer server(testutil::Hangup::RESET);
    ASSERT_NIL(server.start());
    const std::vector reqs{
        make_gated_request(server.base_url(), "/a", 1),
        make_gated_request(server.base_url(), "/b", 1),
    };
    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 2);
    for (const auto &[resp, err]: results) {
        ASSERT_OCCURRED_AS(err, errors::TEMPORARY_ERROR);
        EXPECT_FALSE(err.matches(errors::SKIPPED_ERROR));
    }
    EXPECT_EQ(server.requests(), 2);
}

/// @brief it should fail a request whose response ends early as temporary, not as
/// unreachable, and send it only once.
TEST(ProcessorTest, CutResponseIsTemporary) {
    for (const std::string cut:
         {"HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nabc",
          "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\n",
          "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n",
          "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 10\r\n\r\nabc"}) {
        SCOPED_TRACE(cut);
        testutil::HangupServer server(testutil::Hangup::CLOSE, {.cut_answer = cut});
        ASSERT_NIL(server.start());
        Processor proc;
        const auto req = make_request(server.base_url(), "/", Method::POST);
        const auto [resp, err] = proc.execute(req);
        ASSERT_OCCURRED_AS(err, errors::TEMPORARY_ERROR);
        EXPECT_FALSE(err.matches(errors::UNREACHABLE_ERROR));
        EXPECT_TRUE(resp.sent);
        EXPECT_EQ(server.requests(), 1);
    }
}

/// @brief parts of a 200 response, one of a known length and one in chunks.
const std::vector<std::string> CUT_ANSWERS{
    "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nabc",
    "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n",
};

/// @returns the result of a request to an HTTPS server that sends cut and then ends the
/// connection, with a TLS close when tls_close is true.
std::pair<Response, x::errors::Error>
execute_cut_over_tls(const std::string &cut, const bool tls_close) {
    testutil::HangupServer server(
        testutil::Hangup::CLOSE,
        {
            .cut_answer = cut,
            .cert_path = CERT_PATH,
            .key_path = KEY_PATH,
            .tls_close = tls_close,
        }
    );
    EXPECT_NIL(server.start());
    auto req = make_request(server.base_url(), "/", Method::POST);
    req.tls.verification_disabled = true;
    Processor proc;
    auto result = proc.execute(req);
    EXPECT_EQ(server.requests(), 1);
    return result;
}

/// @brief it should fail a request over TLS whose response ends early with a TLS close
/// as temporary.
TEST(ProcessorTest, CutResponseWithTLSCloseIsTemporary) {
    for (const auto &cut: CUT_ANSWERS) {
        SCOPED_TRACE(cut);
        const auto [resp, err] = execute_cut_over_tls(cut, true);
        ASSERT_OCCURRED_AS(err, errors::TEMPORARY_ERROR);
        EXPECT_FALSE(err.matches(errors::UNREACHABLE_ERROR));
        EXPECT_TRUE(resp.sent);
    }
}

/// @brief it should fail a request over TLS whose response ends early with no TLS close
/// as critical, since a refused client certificate can give the same error.
TEST(ProcessorTest, CutResponseWithNoTLSCloseIsCritical) {
    for (const auto &cut: CUT_ANSWERS) {
        SCOPED_TRACE(cut);
        const auto resp = ASSERT_OCCURRED_AS_P(
            execute_cut_over_tls(cut, false),
            errors::CRITICAL_ERROR
        );
        EXPECT_TRUE(resp.sent);
    }
}

/// @brief it should keep the error class and name the status code of a refusal whose
/// response ends early.
TEST(ProcessorTest, CutRefusalKeepsItsErrorClass) {
    testutil::HangupServer server(
        testutil::Hangup::CLOSE,
        {.cut_answer = "HTTP/1.1 400 Bad Request\r\nContent-Length: 10\r\n\r\nabc"}
    );
    ASSERT_NIL(server.start());
    Processor proc;
    const auto [resp, err] = proc.execute(make_request(server.base_url(), "/"));
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
    EXPECT_EQ(err.data(), "returned 400, and the connection closed mid-response");
    EXPECT_EQ(resp.status_code, 400);
}

struct ReusedHangupCase {
    testutil::Hangup hangup;
    bool secure;

    friend std::ostream &operator<<(std::ostream &os, const ReusedHangupCase &c) {
        return os << (c.secure ? "HTTPS " : "HTTP ")
                  << (c.hangup == testutil::Hangup::CLOSE ? "close" : "reset");
    }
};

/// @brief requests on a connection that the server keeps open for the first ones, and
/// then ends with no response.
class ReusedHangupTest : public ::testing::TestWithParam<ReusedHangupCase> {
protected:
    /// @returns a started server that gives answers and then hangs up.
    static std::unique_ptr<testutil::HangupServer>
    serve(std::vector<testutil::RawResponse> answers) {
        const auto [hangup, secure] = GetParam();
        auto server = std::make_unique<testutil::HangupServer>(
            hangup,
            testutil::HangupConfig{
                .answers = std::move(answers),
                .cert_path = secure ? CERT_PATH : "",
                .key_path = secure ? KEY_PATH : "",
            }
        );
        EXPECT_NIL(server->start());
        return server;
    }

    /// @returns the error of a new connection that ends with no response. A reset of a
    /// new TLS connection can mean a refused client certificate, so it is critical.
    static x::errors::Error new_connection_error() {
        return GetParam().secure ? errors::CRITICAL_ERROR : errors::TEMPORARY_ERROR;
    }

    static Request request(const testutil::HangupServer &server, const Method method) {
        auto req = make_request(server.base_url(), "/r", method);
        req.tls.verification_disabled = true;
        return req;
    }
};

/// @brief it should send a request that is not idempotent once when the connection
/// that it reuses ends with no response, since the server may have acted on it.
TEST_P(ReusedHangupTest, SendsRequestThatIsNotIdempotentOnce) {
    const auto server = serve({testutil::OK_ANSWER});
    Processor proc;
    const auto req = request(*server, Method::POST);
    ASSERT_NIL_P(proc.execute(req));
    const auto resp = ASSERT_OCCURRED_AS_P(proc.execute(req), errors::TEMPORARY_ERROR);
    EXPECT_TRUE(resp.sent);
    EXPECT_EQ(server->requests(), 2);
}

/// @brief it should send an idempotent request again on a new connection when the
/// connection that it reuses ends with no response.
TEST_P(ReusedHangupTest, ResendsIdempotentRequest) {
    const auto server = serve({testutil::OK_ANSWER});
    Processor proc;
    auto req = request(*server, Method::POST);
    req.idempotent = true;
    ASSERT_NIL_P(proc.execute(req));
    ASSERT_OCCURRED_AS_P(proc.execute(req), new_connection_error());
    EXPECT_EQ(server->requests(), 3);
}

/// @brief it should send a request that is not idempotent to the target of a 307 once
/// when the connection of the redirect ends with no response.
TEST_P(ReusedHangupTest, SendsRedirectedRequestThatIsNotIdempotentOnce) {
    const auto server = serve({{
        .bytes = "HTTP/1.1 307 Temporary Redirect\r\nLocation: /moved\r\n"
                 "Content-Length: 0\r\n\r\n",
    }});
    Processor proc;
    const auto resp = ASSERT_OCCURRED_AS_P(
        proc.execute(request(*server, Method::POST)),
        errors::TEMPORARY_ERROR
    );
    EXPECT_TRUE(resp.sent);
    EXPECT_EQ(resp.status_code, 307);
    EXPECT_EQ(server->requests(), 2);
}

/// @brief it should send the GET that follows a 303 again, since the command itself
/// got its response.
TEST_P(ReusedHangupTest, ResendsGETAfterSeeOther) {
    const auto server = serve({{
        .bytes = "HTTP/1.1 303 See Other\r\nLocation: /status\r\n"
                 "Content-Length: 0\r\n\r\n",
    }});
    Processor proc;
    ASSERT_OCCURRED_AS_P(
        proc.execute(request(*server, Method::POST)),
        new_connection_error()
    );
    EXPECT_EQ(server->requests(), 3);
}

INSTANTIATE_TEST_SUITE_P(
    ProcessorTest,
    ReusedHangupTest,
    ::testing::Values(
        ReusedHangupCase{testutil::Hangup::CLOSE, false},
        ReusedHangupCase{testutil::Hangup::RESET, false},
        ReusedHangupCase{testutil::Hangup::CLOSE, true},
        ReusedHangupCase{testutil::Hangup::RESET, true}
    ),
    [](const ::testing::TestParamInfo<ReusedHangupCase> &info) {
        return std::string(info.param.secure ? "HTTPS" : "HTTP") +
               (info.param.hangup == testutil::Hangup::CLOSE ? "Close" : "Reset");
    }
);

/// @brief it should send a request that is not idempotent once when the proxy tunnel
/// that it reuses ends with no response. The response of the proxy that opens a new
/// tunnel is not a response of the server.
TEST(ProcessorTest, SendsRequestThatIsNotIdempotentOnceThroughProxy) {
    testutil::HangupServer server(
        testutil::Hangup::CLOSE,
        {
            .answers = {testutil::OK_ANSWER},
            .cert_path = CERT_PATH,
            .key_path = KEY_PATH,
            .tunnel = true,
        }
    );
    ASSERT_NIL(server.start());
    auto req = make_request(server.base_url(), "/r", Method::POST);
    req.tls.verification_disabled = true;
    ASSERT_EQ(x::env::set("https_proxy", "http" + server.base_url().substr(5)), 0);
    const x::defer::defer restore([] { x::env::unset("https_proxy"); });

    Processor proc;
    ASSERT_NIL_P(proc.execute(req));
    const auto resp = ASSERT_OCCURRED_AS_P(proc.execute(req), errors::TEMPORARY_ERROR);
    EXPECT_TRUE(resp.sent);
    EXPECT_EQ(server.requests(), 2);
}

/// @brief it should mark a request that times out after it reached the server as sent.
TEST(ProcessorTest, TimeoutAfterSendIsSent) {
    const auto server = serve({route("/slow", 2 * x::telem::SECOND)});
    auto req = make_request(server->base_url(), "/slow");
    req.timeout = x::telem::SECOND;

    Processor proc;
    const auto resp = ASSERT_OCCURRED_AS_P(
        proc.execute(req),
        errors::UNREACHABLE_ERROR
    );
    EXPECT_TRUE(resp.sent);
}

/// @brief it should mark an in-flight request that the processor fails on shutdown as
/// sent.
TEST(ProcessorTest, ShutdownAfterSendIsSent) {
    const auto server = serve({route("/slow", 10 * x::telem::SECOND)});
    auto req = make_request(server->base_url(), "/slow");
    req.timeout = 10 * x::telem::SECOND;

    auto proc = std::make_unique<Processor>();
    std::pair<Response, x::errors::Error> result;
    std::thread caller([&] { result = proc->execute(req); });
    ASSERT_EVENTUALLY_TRUE(!server->received_requests().empty());
    proc.reset();
    caller.join();
    ASSERT_OCCURRED_AS(result.second, errors::CRITICAL_ERROR);
    EXPECT_TRUE(result.first.sent);
}

/// @brief it should mark a request to a host that does not answer as not sent.
TEST(ProcessorTest, UnreachableIsNotSent) {
    const Request req{
        .url = "http://192.0.2.1:1/",
        .timeout = 100 * x::telem::MILLISECOND,
    };

    Processor proc;
    const auto resp = ASSERT_OCCURRED_AS_P(
        proc.execute(req),
        errors::UNREACHABLE_ERROR
    );
    EXPECT_FALSE(resp.sent);
}

/// @brief it should return the results of a batch in order, and an error status as a
/// response.
TEST(ProcessorTest, BatchReturnsResultsInOrder) {
    const auto server = serve({
        {.path = "/ok", .status_code = 200, .response_body = "A"},
        {.path = "/missing", .status_code = 404, .response_body = "B"},
        {.path = "/error", .status_code = 500, .response_body = "C"},
    });
    const std::vector<Request> reqs = {
        make_request(server->base_url(), "/ok"),
        make_request(server->base_url(), "/missing"),
        make_request(server->base_url(), "/error"),
    };
    const std::vector<std::pair<int, std::string>> expected = {
        {200, "A"},
        {404, "B"},
        {500, "C"},
    };

    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), expected.size());
    for (std::size_t i = 0; i < expected.size(); i++) {
        const auto &resp = ASSERT_NIL_P(results[i]);
        EXPECT_EQ(resp.status_code, expected[i].first);
        EXPECT_EQ(resp.body, expected[i].second);
    }
}

/// @brief it should return the other results of a batch when one request times out.
TEST(ProcessorTest, ParallelFirstTimesOutSecondSucceeds) {
    const auto server = serve({route("/slow", 2 * x::telem::SECOND), route("/fast")});
    auto slow = make_request(server->base_url(), "/slow");
    slow.timeout = 100 * x::telem::MILLISECOND;
    const std::vector<Request> reqs = {slow, make_request(server->base_url(), "/fast")};

    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 2);
    const auto &slow_resp = ASSERT_OCCURRED_AS_P(results[0], errors::UNREACHABLE_ERROR);
    EXPECT_EQ(slow_resp.status_code, 0);
    const auto &fast_resp = ASSERT_NIL_P(results[1]);
    EXPECT_EQ(fast_resp.status_code, 200);
    EXPECT_EQ(fast_resp.body, "ok");
}

/// @brief it should stay usable after a server error and send the body of each request.
TEST(ProcessorTest, SerialRequestsAfterServerError) {
    const auto server = serve({{
        .method = Method::POST,
        .path = "/r",
        .status_code = 500,
        .response_body = "broken",
    }});
    auto req = make_request(server->base_url(), "/r", Method::POST);
    const std::vector<std::string> bodies = {"1", "2", "3"};

    Processor proc;
    for (const auto &body: bodies) {
        req.body = body;
        const auto resp = ASSERT_NIL_P(proc.execute(req));
        EXPECT_EQ(resp.status_code, 500);
        EXPECT_EQ(resp.body, "broken");
    }
    const auto received = server->received_requests();
    ASSERT_EQ(received.size(), bodies.size());
    for (std::size_t i = 0; i < bodies.size(); i++)
        EXPECT_EQ(received[i].body, bodies[i]);
}

/// @brief longer than the one second after which curl may close an idle connection
/// when the pool holds more connections than it guesses it needs.
const auto POLL_PERIOD = 1500 * x::telem::MILLISECOND;

class ConnectionReuseTest : public ::testing::TestWithParam<bool> {};

/// @brief it should send the next poll on the connection of the last one.
TEST_P(ConnectionReuseTest, ReusesConnectionBetweenPolls) {
    const bool secure = GetParam();
    const auto server = secure ? serve_tls() : serve({route("/r")});
    auto req = make_request(server->base_url(), "/r");
    req.tls.verification_disabled = true;

    Processor proc;
    ASSERT_NIL_P(proc.execute(req));
    std::this_thread::sleep_for(POLL_PERIOD.chrono());
    ASSERT_NIL_P(proc.execute(req));
    const auto received = server->received_requests();
    ASSERT_EQ(received.size(), 2);
    EXPECT_EQ(received[0].remote_port, received[1].remote_port);
}

INSTANTIATE_TEST_SUITE_P(
    ProcessorTest,
    ConnectionReuseTest,
    ::testing::Bool(),
    [](const ::testing::TestParamInfo<bool> &info) {
        return info.param ? "HTTPS" : "HTTP";
    }
);

/// @brief it should keep the idle connection of each device while it polls another
/// device.
TEST(ProcessorTest, KeepsIdleConnectionsWhilePollingAnotherDevice) {
    std::vector<std::unique_ptr<testutil::Server>> servers;
    std::vector<Request> reqs;
    for (int i = 0; i < 3; i++) {
        servers.push_back(serve({route("/r")}));
        reqs.push_back(make_request(servers.back()->base_url(), "/r"));
    }

    Processor proc;
    for (const auto &result: proc.execute(reqs))
        ASSERT_NIL_P(result);
    std::this_thread::sleep_for(POLL_PERIOD.chrono());
    ASSERT_NIL_P(proc.execute(reqs[0]));
    for (const auto &result: proc.execute(reqs))
        ASSERT_NIL_P(result);
    for (std::size_t i = 0; i < servers.size(); i++) {
        const auto received = servers[i]->received_requests();
        ASSERT_EQ(received.size(), i == 0 ? 3U : 2U);
        EXPECT_EQ(received.front().remote_port, received.back().remote_port)
            << "device " << i;
    }
}

/// @brief it should refuse a self-signed certificate unless verification is disabled.
TEST(ProcessorTest, VerificationDisabled) {
    const auto server = serve_tls();
    auto req = make_request(server->base_url(), "/r");

    Processor proc;
    ASSERT_OCCURRED_AS_P(proc.execute(req), errors::CRITICAL_ERROR);
    req.tls.verification_disabled = true;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.body, "ok");
}

/// @brief it should trust a server certificate that chains to the certificate
/// authority of the request.
TEST(ProcessorTest, CertificateAuthority) {
    const auto server = serve_tls();
    auto req = make_request(server->base_url(), "/r");
    req.tls.certificate_authority = read_file(CERT_PATH);
    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.body, "ok");
}

/// @brief it should refuse a trusted server certificate that names the host only in its
/// Common Name, unless verification is disabled.
TEST(ProcessorTest, CommonNameIgnored) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {route("/r")},
            .secure = true,
            .cert_path = COMMON_NAME_CERT_PATH,
            .key_path = KEY_PATH,
        }
    );
    ASSERT_NIL(server.start());
    const auto port = server.base_url().substr(server.base_url().rfind(':'));
    auto req = make_request("https://localhost" + port, "/r");
    req.tls.certificate_authority = read_file(COMMON_NAME_CERT_PATH);

    Processor proc;
    ASSERT_OCCURRED_AS_P(proc.execute(req), errors::CRITICAL_ERROR);
    req.tls.verification_disabled = true;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.body, "ok");
}

/// @brief it should present the client certificate of the request to a server that
/// requires one.
TEST(ProcessorTest, ClientCertificate) {
    const auto server = serve_tls(true);
    auto req = make_request(server->base_url(), "/r");
    req.tls.certificate_authority = read_file(CERT_PATH);

    Processor proc;
    ASSERT_OCCURRED_AS_P(proc.execute(req), errors::CRITICAL_ERROR);
    req.tls.certificate = read_file(CERT_PATH);
    req.tls.private_key = read_file(KEY_PATH);
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.body, "ok");
}

/// @brief it should read the client private key from the certificate PEM when the
/// request has no separate key.
TEST(ProcessorTest, ClientCertificateWithKey) {
    const auto server = serve_tls(true);
    auto req = make_request(server->base_url(), "/r");
    req.tls.certificate_authority = read_file(CERT_PATH);
    req.tls.certificate = read_file(CERT_PATH) + read_file(KEY_PATH);
    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.body, "ok");
}

/// @brief it should give each response of a batch its own time range.
TEST(ProcessorTest, ParallelPerResponseTimeRanges) {
    const auto server = serve(
        {route("/fast"), route("/slow", 50 * x::telem::MILLISECOND)}
    );
    const std::vector<Request> reqs = {
        make_request(server->base_url(), "/fast"),
        make_request(server->base_url(), "/slow"),
    };

    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 2);
    const auto &fast_resp = ASSERT_NIL_P(results[0]);
    const auto &slow_resp = ASSERT_NIL_P(results[1]);
    // The Processor creates handles one at a time, so the starts differ a little.
    const auto start_diff = slow_resp.time_range.start > fast_resp.time_range.start
                              ? slow_resp.time_range.start - fast_resp.time_range.start
                              : fast_resp.time_range.start - slow_resp.time_range.start;
    EXPECT_LT(start_diff, 10 * x::telem::MILLISECOND);
    EXPECT_GT(slow_resp.time_range.end, fast_resp.time_range.end);
}

/// @brief it should put the sample time after a slow TLS handshake, on the first
/// request of a connection.
TEST(ProcessorTest, SampleTimeExcludesHandshake) {
    const auto delay = 200 * x::telem::MILLISECOND;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {route("/r")},
            .secure = true,
            .cert_path = CERT_PATH,
            .key_path = KEY_PATH,
            .handshake_delay = delay,
        }
    );
    ASSERT_NIL(server.start());
    auto req = make_request(server.base_url(), "/r");
    req.tls.verification_disabled = true;

    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_GE(resp.sample_time, resp.time_range.start + delay);
    EXPECT_LE(resp.sample_time, resp.time_range.end);
}

/// @brief it should put the sample time after a slow redirect, since the redirect
/// target gives the values.
TEST(ProcessorTest, SampleTimeExcludesRedirect) {
    const auto delay = 200 * x::telem::MILLISECOND;
    const auto server = serve({
        {
            .path = "/old",
            .status_code = 302,
            .delay = delay,
            .redirect_to = "/new",
        },
        route("/new"),
    });

    Processor proc;
    const auto resp = ASSERT_NIL_P(
        proc.execute(make_request(server->base_url(), "/old"))
    );
    EXPECT_GE(resp.sample_time, resp.time_range.start + delay);
    EXPECT_LE(resp.sample_time, resp.time_range.end);
}

/// @brief it should find the start of a response whose status line is in lower case, as
/// curl does, also after a redirect.
TEST(ProcessorTest, SampleTimeReadsLowerCaseStatusLine) {
    const auto delay = 200 * x::telem::MILLISECOND;
    const testutil::RawResponse redirect{
        .bytes = "HTTP/1.1 302 Found\r\nLocation: /new\r\nContent-Length: 0\r\n"
                 "Connection: close\r\n\r\n",
    };
    const testutil::RawResponse answer{
        .bytes = "http/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok",
        .delay = delay,
    };
    for (const auto &responses: {std::vector{answer}, std::vector{redirect, answer}}) {
        testutil::HangupServer server(testutil::Hangup::CLOSE, {.answers = responses});
        ASSERT_NIL(server.start());

        Processor proc;
        const auto resp = ASSERT_NIL_P(
            proc.execute(make_request(server.base_url(), "/old"))
        );
        EXPECT_EQ(resp.body, "ok");
        EXPECT_EQ(server.requests(), responses.size());
        // The answer comes after delay, so its midpoint with any send is past half.
        EXPECT_GE(resp.sample_time, resp.time_range.start + delay / 2);
        EXPECT_LE(resp.sample_time, resp.time_range.end);
    }
}

/// @brief it should time a request that curl sends again on a new connection by the
/// last send, since the first one got no answer.
TEST(ProcessorTest, SampleTimeOfResentRequestIsAfterLastSend) {
    const auto delay = 200 * x::telem::MILLISECOND;
    testutil::HangupServer server(
        testutil::Hangup::CLOSE,
        {.answers = {testutil::OK_ANSWER, {.delay = delay}, testutil::OK_ANSWER}}
    );
    ASSERT_NIL(server.start());
    const auto req = make_request(server.base_url(), "/r");

    Processor proc;
    ASSERT_NIL_P(proc.execute(req));
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    ASSERT_EQ(server.requests(), 3);
    EXPECT_GE(resp.sample_time, resp.time_range.start + delay);
    EXPECT_LE(resp.sample_time, resp.time_range.end);
}

/// @brief it should not put the sample time of a request with no answer before its
/// send.
TEST(ProcessorTest, SampleTimeWithNoAnswerIsNotBeforeSend) {
    const auto delay = 200 * x::telem::MILLISECOND;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {route("/slow", 10 * x::telem::SECOND)},
            .secure = true,
            .cert_path = CERT_PATH,
            .key_path = KEY_PATH,
            .handshake_delay = delay,
        }
    );
    ASSERT_NIL(server.start());
    auto req = make_request(server.base_url(), "/slow");
    req.tls.verification_disabled = true;

    req.timeout = x::telem::SECOND;

    Processor proc;
    const auto resp = ASSERT_OCCURRED_AS_P(
        proc.execute(req),
        errors::UNREACHABLE_ERROR
    );
    ASSERT_TRUE(resp.sent);
    EXPECT_GE(resp.sample_time, resp.time_range.start + delay);
}

/// @brief it should keep the sample time within the time range on a reused connection,
/// for a request with a body, and for a request that fails.
TEST(ProcessorTest, SampleTimeIsWithinTimeRange) {
    const auto server = serve({
        route("/r"),
        {.method = Method::POST, .path = "/r"},
        route("/slow", 10 * x::telem::SECOND),
    });
    auto post = make_request(server->base_url(), "/r", Method::POST);
    post.body = "{}";
    auto slow = make_request(server->base_url(), "/slow");
    slow.timeout = 50 * x::telem::MILLISECOND;
    const auto get = make_request(server->base_url(), "/r");

    Processor proc;
    for (const auto &req: {get, get, post, slow}) {
        const auto resp = proc.execute(req).first;
        EXPECT_GE(resp.sample_time, resp.time_range.start);
        EXPECT_LE(resp.sample_time, resp.time_range.end);
    }
}

/// @brief it should return no results for an empty batch.
TEST(ProcessorTest, EmptyBatchExecute) {
    Processor proc;
    EXPECT_TRUE(proc.execute(std::vector<Request>{}).empty());
}

/// @brief it should keep every byte of a body that spans several reads, null bytes
/// included.
TEST(ProcessorTest, ResponseBodyKeepsEveryByte) {
    // Spans several curl write callbacks (16 KiB each) but fits the 128 KiB loopback
    // send buffer, so the mock server never blocks mid-body on flow control.
    std::string body(std::size_t{64} * 1024, 'X');
    body[100] = '\0';
    body.back() = '\0';
    const auto server = serve({{
        .path = "/r",
        .response_body = body,
        .content_type = "application/octet-stream",
    }});

    Processor proc;
    const auto resp = ASSERT_NIL_P(
        proc.execute(make_request(server->base_url(), "/r"))
    );
    EXPECT_EQ(resp.body, body);
}

/// @brief it should follow redirects within one origin and keep the headers.
TEST(ProcessorTest, RedirectFollowsSameOrigin) {
    const auto server = serve({
        {
            .path = "/hop1",
            .status_code = 301,
            .redirect_to = "/hop2",
        },
        {
            .path = "/hop2",
            .status_code = 302,
            .redirect_to = "/hop3",
        },
        route("/hop3"),
    });
    auto req = make_request(server->base_url(), "/hop1");
    req.headers = {"X-API-Key: secret"};

    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.status_code, 200);
    EXPECT_EQ(resp.body, "ok");
    const auto reqs = server->received_requests();
    ASSERT_EQ(reqs.size(), 3);
    for (std::size_t i = 0; i < reqs.size(); i++) {
        EXPECT_EQ(reqs[i].path, "/hop" + std::to_string(i + 1));
        EXPECT_THAT(reqs[i].headers, Contains(Pair("X-API-Key", "secret")));
    }
}

struct RedirectCase {
    /// @brief method of the request.
    Method method;
    /// @brief body of the request.
    std::string body;
    /// @brief status code of the redirect.
    int status_code;
    /// @brief method that the redirect target receives.
    Method received_method;
    /// @brief body that the redirect target receives.
    std::string received_body;
    /// @brief whether the request is marked idempotent.
    bool idempotent = false;
};

void PrintTo(const RedirectCase &c, std::ostream *os) {
    *os << to_string(c.method) << " " << c.status_code << " body=" << c.body
        << " idempotent=" << c.idempotent;
}

class RedirectTest : public ::testing::TestWithParam<RedirectCase> {};

/// @brief it should send the method and body again to the redirect target, except
/// that a 303, or a 302 after a request that is not idempotent, sends a GET with no
/// body.
TEST_P(RedirectTest, SendsMethodAndBodyToTarget) {
    const auto
        &[method,
          body,
          status_code,
          received_method,
          received_body,
          idempotent] = GetParam();
    const auto server = serve({
        {
            .method = method,
            .path = "/old",
            .status_code = status_code,
            .redirect_to = "/new",
        },
        {
            .method = received_method,
            .path = "/new",
            .response_body = "ok",
        },
    });
    auto req = make_request(server->base_url(), "/old", method);
    req.body = body;
    req.idempotent = idempotent;

    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.status_code, 200);
    const auto reqs = server->received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_EQ(reqs[0].body, body);
    EXPECT_EQ(reqs[1].path, "/new");
    EXPECT_EQ(reqs[1].method, received_method);
    EXPECT_EQ(reqs[1].body, received_body);
}

std::vector<RedirectCase> redirect_cases() {
    std::vector<RedirectCase> cases;
    for (const std::string body: {R"({"on":1})", ""}) {
        for (const auto code: {301, 302, 307, 308}) {
            cases.push_back({Method::PUT, body, code, Method::PUT, body});
            for (const auto method: {Method::POST, Method::PATCH}) {
                cases.push_back({method, body, code, method, body, true});
                // A 301 fails a request that is not idempotent: see
                // RedirectMovedFailsRequestThatIsNotIdempotent.
                if (code == 302)
                    cases.push_back({method, body, code, Method::GET, ""});
                else if (code != 301)
                    cases.push_back({method, body, code, method, body});
            }
        }
        for (const auto method: {Method::POST, Method::PUT, Method::PATCH}) {
            cases.push_back({method, body, 303, Method::GET, ""});
            cases.push_back({method, body, 303, Method::GET, "", true});
        }
    }
    for (const auto code: {301, 302, 307, 308})
        cases.push_back({Method::DEL, "", code, Method::DEL, ""});
    cases.push_back({Method::DEL, "", 303, Method::GET, ""});
    cases.push_back(
        {Method::OPTIONS, R"({"on":1})", 302, Method::OPTIONS, R"({"on":1})"}
    );
    return cases;
}

INSTANTIATE_TEST_SUITE_P(
    Redirects,
    RedirectTest,
    ::testing::ValuesIn(redirect_cases())
);

/// @brief it should send a command once to a device that answers a POST with a 302
/// to a status page.
TEST(ProcessorTest, RedirectPostRedirectGetSendsCommandOnce) {
    const auto server = serve({
        {
            .method = Method::POST,
            .path = "/command",
            .status_code = 302,
            .redirect_to = "/status",
        },
        route("/status"),
    });
    auto req = make_request(server->base_url(), "/command", Method::POST);
    req.body = R"({"on":1})";

    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.status_code, 200);
    EXPECT_EQ(resp.body, "ok");
    const auto reqs = server->received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_EQ(reqs[0].path, "/command");
    EXPECT_EQ(reqs[0].method, Method::POST);
    EXPECT_EQ(reqs[0].body, R"({"on":1})");
    EXPECT_EQ(reqs[1].path, "/status");
    EXPECT_EQ(reqs[1].method, Method::GET);
    EXPECT_EQ(reqs[1].body, "");
}

/// @brief it should follow a 301 of the status page after a 302 turned a command into
/// a GET, and send the command once.
TEST(ProcessorTest, RedirectMovedStatusPageAfterPostRedirectGet) {
    for (const auto method: {Method::POST, Method::PATCH}) {
        const auto server = serve({
            {
                .method = method,
                .path = "/command",
                .status_code = 302,
                .redirect_to = "/status",
            },
            {
                .path = "/status",
                .status_code = 301,
                .redirect_to = "/status/",
            },
            route("/status/"),
        });
        auto req = make_request(server->base_url(), "/command", method);
        req.body = R"({"on":1})";

        Processor proc;
        const auto resp = ASSERT_NIL_P(proc.execute(req));
        EXPECT_EQ(resp.status_code, 200);
        EXPECT_EQ(resp.body, "ok");
        const auto reqs = server->received_requests();
        ASSERT_EQ(reqs.size(), 3);
        EXPECT_EQ(reqs[0].method, method);
        EXPECT_EQ(reqs[0].body, R"({"on":1})");
        for (std::size_t i = 1; i < reqs.size(); i++) {
            EXPECT_EQ(reqs[i].method, Method::GET);
            EXPECT_EQ(reqs[i].body, "");
        }
        EXPECT_EQ(reqs[2].path, "/status/");
    }
}

/// @brief it should fail a command that a 307 kept as a POST when a later hop answers
/// 301.
TEST(ProcessorTest, RedirectMovedAfterTemporaryRedirectFails) {
    const auto server = serve({
        {
            .method = Method::POST,
            .path = "/old",
            .status_code = 307,
            .redirect_to = "/mid",
        },
        {
            .method = Method::POST,
            .path = "/mid",
            .status_code = 301,
            .redirect_to = "/new",
        },
        {.method = Method::POST, .path = "/new"},
        route("/new"),
    });
    auto req = make_request(server->base_url(), "/old", Method::POST);
    req.body = R"({"on":1})";

    Processor proc;
    ASSERT_OCCURRED_AS_P(proc.execute(req), errors::CRITICAL_ERROR);
    const auto reqs = server->received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_EQ(reqs[1].path, "/mid");
}

/// @brief it should fail a request that is not idempotent on a 301, name the new path
/// without its query, and send nothing to it.
TEST(ProcessorTest, RedirectMovedFailsRequestThatIsNotIdempotent) {
    for (const auto method: {Method::POST, Method::PATCH}) {
        for (const std::string body: {R"({"on":1})", ""}) {
            const auto server = serve({
                {
                    .method = method,
                    .path = "/old",
                    .status_code = 301,
                    .redirect_to = "/new?api_key=secret",
                },
                {.method = method, .path = "/new"},
                route("/new"),
            });
            auto req = make_request(server->base_url(), "/old", method);
            req.body = body;

            Processor proc;
            const auto [resp, err] = proc.execute(req);
            ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
            EXPECT_EQ(
                err.data(),
                "the device moved the endpoint to /new (301 Moved Permanently). Set "
                "the endpoint path to it."
            );
            EXPECT_TRUE(resp.sent);
            const auto reqs = server->received_requests();
            ASSERT_EQ(reqs.size(), 1);
            EXPECT_EQ(reqs[0].path, "/old");
        }
    }
}

/// @brief it should refuse a redirect to another origin without sending the API key.
TEST(ProcessorTest, RedirectToAnotherOriginDoesNotSendAPIKey) {
    const auto target = serve({route("/steal")});
    // curl follows a Location with a space in it, which a strict URL parse rejects.
    const std::vector<std::string> locations = {"/steal?api_key=secret123", "/a b"};
    std::vector<testutil::Route> routes;
    routes.reserve(locations.size());
    for (std::size_t i = 0; i < locations.size(); i++)
        routes.push_back({
            .path = "/old" + std::to_string(i),
            .status_code = 302,
            .redirect_to = target->base_url() + locations[i],
        });
    const auto server = serve(routes);

    Processor proc;
    for (std::size_t i = 0; i < locations.size(); i++) {
        auto req = make_request(
            server->base_url(),
            "/old" + std::to_string(i) + "?api_key=secret123"
        );
        req.headers.emplace_back("X-API-Key: secret123");
        const auto [resp, err] = proc.execute(req);
        ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
        EXPECT_EQ(
            err.data(),
            "refused redirect to " + target->base_url() +
                ", a different scheme, host, or port than " + server->base_url()
        );
    }
    EXPECT_EQ(server->received_requests().size(), locations.size());
    EXPECT_TRUE(target->received_requests().empty());
}

/// @brief it should refuse a redirect to another origin before it looks up the name or
/// connects, so a target that does not resolve or listen gives the same error.
TEST(ProcessorTest, RedirectToAnotherOriginDoesNotConnect) {
    // Port 9 of the loopback addresses has no listener.
    const std::vector<std::string> targets = {
        "http://device.invalid:80",
        "http://127.0.0.1:9",
        "http://[::1]:9",
    };
    std::vector<testutil::Route> routes;
    routes.reserve(targets.size());
    for (std::size_t i = 0; i < targets.size(); i++)
        routes.push_back({
            .path = "/old" + std::to_string(i),
            .status_code = 302,
            .redirect_to = targets[i] + "/new",
        });
    const auto server = serve(routes);

    Processor proc;
    for (std::size_t i = 0; i < targets.size(); i++) {
        const auto req = make_request(server->base_url(), "/old" + std::to_string(i));
        const auto err = proc.execute(req).second;
        ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
        EXPECT_EQ(
            err.data(),
            "refused redirect to " + targets[i] +
                ", a different scheme, host, or port than " + server->base_url()
        );
    }
}

/// @brief it should refuse a redirect to another origin that it has an open connection
/// to.
TEST(ProcessorTest, RedirectToAnotherOriginDoesNotReuseConnection) {
    const auto target = serve({route("/ok"), route("/new")});
    const auto server = serve({{
        .path = "/old",
        .status_code = 302,
        .redirect_to = target->base_url() + "/new",
    }});

    Processor proc;
    ASSERT_NIL_P(proc.execute(make_request(target->base_url(), "/ok")));
    ASSERT_OCCURRED_AS_P(
        proc.execute(make_request(server->base_url(), "/old")),
        errors::CRITICAL_ERROR
    );
    EXPECT_EQ(target->received_requests().size(), 1);
}

/// @brief it should serve single and batch calls from many threads at once.
TEST(ProcessorTest, ConcurrentExecuteFromManyThreads) {
    const auto server = serve({
        route("/a"),
        {
            .method = Method::POST,
            .path = "/b",
            .status_code = 201,
            .response_body = "B",
        },
    });
    const auto base_url = server->base_url();

    Processor proc;
    constexpr int num_threads = 6;
    constexpr int iters_per_thread = 10;
    std::atomic<int> success_count{0};
    std::vector<std::thread> threads;
    threads.reserve(num_threads);
    for (int t = 0; t < num_threads; t++) {
        threads.emplace_back([&, t] {
            for (int i = 0; i < iters_per_thread; i++) {
                if (t % 3 == 0) {
                    const std::vector<Request> reqs = {
                        make_request(base_url, "/a"),
                        make_request(base_url, "/a"),
                    };
                    for (const auto &[resp, err]: proc.execute(reqs))
                        if (!err && resp.status_code == 200) success_count++;
                } else if (t % 3 == 1) {
                    auto req = make_request(base_url, "/b", Method::POST);
                    req.body = std::to_string(i);
                    const auto [resp, err] = proc.execute(req);
                    if (!err && resp.status_code == 201) success_count++;
                } else {
                    const auto [resp, err] = proc.execute(make_request(base_url, "/a"));
                    if (!err && resp.status_code == 200) success_count++;
                }
            }
        });
    }
    for (auto &t: threads)
        t.join();
    // Batch threads send 2 requests per iteration, single threads 1.
    EXPECT_EQ(success_count.load(), 80);
}

/// @brief it should send requests over the cap of a base URL one after another, in
/// order.
TEST(ProcessorTest, GateRunsRequestsAboveCapInOrder) {
    const auto delay = 30 * x::telem::MILLISECOND;
    const auto server = serve(
        {route("/a", delay), route("/b", delay), route("/c", delay)}
    );
    const std::vector<Request> reqs = {
        make_gated_request(server->base_url(), "/a", 1),
        make_gated_request(server->base_url(), "/b", 1),
        make_gated_request(server->base_url(), "/c", 1),
    };

    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 3);
    for (const auto &result: results)
        ASSERT_NIL(result.second);
    EXPECT_GE(results[1].first.time_range.start, results[0].first.time_range.end);
    EXPECT_GE(results[2].first.time_range.start, results[1].first.time_range.end);
    const auto received = server->received_requests();
    ASSERT_EQ(received.size(), 3);
    EXPECT_EQ(received[0].path, "/a");
    EXPECT_EQ(received[1].path, "/b");
    EXPECT_EQ(received[2].path, "/c");
}

/// @brief it should send up to the cap of a base URL at once.
TEST(ProcessorTest, GateRunsUpToCapInParallel) {
    const auto delay = 50 * x::telem::MILLISECOND;
    const auto server = serve(
        {route("/a", delay), route("/b", delay), route("/c", delay)}
    );
    const std::vector<Request> reqs = {
        make_gated_request(server->base_url(), "/a", 2),
        make_gated_request(server->base_url(), "/b", 2),
        make_gated_request(server->base_url(), "/c", 2),
    };

    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 3);
    for (const auto &result: results)
        ASSERT_NIL(result.second);
    const auto &a = results[0].first.time_range;
    const auto &b = results[1].first.time_range;
    const auto &c = results[2].first.time_range;
    EXPECT_LT(b.start, a.end);
    EXPECT_GE(c.start, std::min(a.end, b.end));
}

/// @brief it should keep a separate cap for each base URL.
TEST(ProcessorTest, GateIsPerBaseURL) {
    const auto delay = 50 * x::telem::MILLISECOND;
    const auto server_a = serve({route("/a", delay)});
    const auto server_b = serve({route("/b", delay)});
    const std::vector<Request> reqs = {
        make_gated_request(server_a->base_url(), "/a", 1),
        make_gated_request(server_b->base_url(), "/b", 1),
    };

    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 2);
    ASSERT_NIL(results[0].second);
    ASSERT_NIL(results[1].second);
    EXPECT_LT(results[1].first.time_range.start, results[0].first.time_range.end);
}

/// @brief it should keep the cap of the first request to a base URL.
TEST(ProcessorTest, GateKeepsCapOfFirstRequest) {
    const auto delay = 50 * x::telem::MILLISECOND;
    const auto server = serve(
        {route("/a", delay), route("/b", delay), route("/c", delay)}
    );
    const std::vector<Request> reqs = {
        make_gated_request(server->base_url(), "/a", 1),
        make_gated_request(server->base_url(), "/b", 3),
        make_gated_request(server->base_url(), "/c", 3),
    };

    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 3);
    for (const auto &result: results)
        ASSERT_NIL(result.second);
    const auto &a = results[0].first.time_range;
    const auto &b = results[1].first.time_range;
    const auto &c = results[2].first.time_range;
    EXPECT_GE(b.start, a.end);
    EXPECT_GE(c.start, b.end);
}

/// @brief it should fill every slot of a gate that frees in one batch of completions.
TEST(ProcessorTest, GateRefillsEverySlotFreedInOneBatch) {
    const auto delay = 50 * x::telem::MILLISECOND;
    const auto server = serve({
        route("/a", delay),
        route("/b", delay),
        route("/c", delay),
        route("/d", delay),
    });
    const std::vector<Request> reqs = {
        make_gated_request(server->base_url(), "/a", 2),
        make_gated_request(server->base_url(), "/b", 2),
        make_gated_request(server->base_url(), "/c", 2),
        make_gated_request(server->base_url(), "/d", 2),
    };

    Processor proc;
    const auto start = std::chrono::steady_clock::now();
    const auto results = proc.execute(reqs);
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(300));
    ASSERT_EQ(results.size(), 4);
    for (const auto &result: results)
        ASSERT_NIL(result.second);
    const auto first_end = std::min(
        results[0].first.time_range.end,
        results[1].first.time_range.end
    );
    EXPECT_GE(results[2].first.time_range.start, first_end);
    EXPECT_GE(results[3].first.time_range.start, first_end);
}

/// @brief it should skip the waiting requests of a base URL that is unreachable.
TEST(ProcessorTest, UnreachableSkipsWaitingRequests) {
    const auto server = serve(
        {route("/slow", 2 * x::telem::SECOND), route("/a"), route("/b")}
    );
    std::vector<Request> reqs = {
        make_gated_request(server->base_url(), "/slow", 1),
        make_gated_request(server->base_url(), "/a", 1),
        make_gated_request(server->base_url(), "/b", 1),
    };
    reqs[0].timeout = 100 * x::telem::MILLISECOND;

    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 3);
    ASSERT_OCCURRED_AS_P(results[0], errors::UNREACHABLE_ERROR);
    ASSERT_OCCURRED_AS_P(results[1], errors::SKIPPED_ERROR);
    ASSERT_OCCURRED_AS_P(results[2], errors::SKIPPED_ERROR);
    EXPECT_EQ(server->received_requests().size(), 1);
    const auto resp = ASSERT_NIL_P(
        proc.execute(make_gated_request(server->base_url(), "/a", 1))
    );
    EXPECT_EQ(resp.status_code, 200);
}

/// @brief it should keep the waiting requests when the device answers another request.
TEST(ProcessorTest, UnreachableKeepsWaitingRequestsWhenDeviceResponds) {
    const auto server = serve({
        route("/slow", 2 * x::telem::SECOND),
        route("/fast", 50 * x::telem::MILLISECOND),
    });
    auto slow = make_gated_request(server->base_url(), "/slow", 2);
    slow.timeout = 300 * x::telem::MILLISECOND;
    std::vector<Request> reqs = {slow};
    for (int i = 0; i < 10; i++)
        reqs.push_back(make_gated_request(server->base_url(), "/fast", 2));

    Processor proc;
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 11);
    ASSERT_OCCURRED_AS_P(results[0], errors::UNREACHABLE_ERROR);
    for (std::size_t i = 1; i < results.size(); i++) {
        const auto &resp = ASSERT_NIL_P(results[i]);
        EXPECT_EQ(resp.status_code, 200);
    }
    EXPECT_EQ(server->received_requests().size(), 11);
}

/// @brief it should fail the active and the waiting requests when it shuts down.
TEST(ProcessorTest, ShutdownFailsActiveAndWaitingRequests) {
    const auto server = serve({route("/slow", 2 * x::telem::SECOND)});
    const std::vector<Request> reqs(
        3,
        make_gated_request(server->base_url(), "/slow", 1)
    );

    auto proc = std::make_unique<Processor>();
    std::vector<std::pair<Response, x::errors::Error>> results;
    std::thread caller([&, p = proc.get()] { results = p->execute(reqs); });
    x::defer::defer join([&] {
        if (caller.joinable()) caller.join();
    });
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        server->received_requests().size(),
        1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(1)
    );
    proc.reset();
    caller.join();

    ASSERT_EQ(results.size(), 3);
    for (const auto &result: results)
        ASSERT_OCCURRED_AS_P(result, errors::CRITICAL_ERROR);
}

/// @brief it should end the poll wait when it shuts down.
TEST(ProcessorTest, ShutdownWakesActivePoll) {
    const auto server = serve({route("/slow", 500 * x::telem::MILLISECOND)});
    const auto req = make_request(server->base_url(), "/slow");

    auto proc = std::make_unique<Processor>(1 * x::telem::SECOND);
    std::pair<Response, x::errors::Error> result;
    std::thread caller([&, p = proc.get()] { result = p->execute(req); });
    x::defer::defer join([&] {
        if (caller.joinable()) caller.join();
    });
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        server->received_requests().size(),
        1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(1)
    );
    const auto start = std::chrono::steady_clock::now();
    proc.reset();
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(300));

    caller.join();
    ASSERT_OCCURRED_AS_P(result, errors::CRITICAL_ERROR);
}

/// @brief it should time out a request without waiting for the poll timeout.
TEST(ProcessorTest, PollTimeoutDoesNotDelayRequestTimeout) {
    const auto server = serve({route("/slow", 500 * x::telem::MILLISECOND)});
    auto req = make_request(server->base_url(), "/slow");
    req.timeout = 100 * x::telem::MILLISECOND;

    Processor proc(1 * x::telem::SECOND);
    const auto start = std::chrono::steady_clock::now();
    ASSERT_OCCURRED_AS_P(proc.execute(req), errors::UNREACHABLE_ERROR);
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(500));
}

/// @brief it should return a response without waiting for the poll timeout.
TEST(ProcessorTest, PollTimeoutDoesNotDelayCompletion) {
    const auto server = serve({route("/fast", 50 * x::telem::MILLISECOND)});

    Processor proc(1 * x::telem::SECOND);
    const auto start = std::chrono::steady_clock::now();
    ASSERT_NIL_P(proc.execute(make_request(server->base_url(), "/fast")));
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(500));
}

/// @brief it should send a new request while another is in flight without waiting for
/// the poll timeout.
TEST(ProcessorTest, PollTimeoutDoesNotDelaySubmissionWhileActive) {
    const auto server = serve(
        {route("/slow", 500 * x::telem::MILLISECOND), route("/fast")}
    );
    const auto slow = make_request(server->base_url(), "/slow");

    Processor proc(1 * x::telem::SECOND);
    std::pair<Response, x::errors::Error> slow_result;
    std::thread caller([&] { slow_result = proc.execute(slow); });
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    const auto start = std::chrono::steady_clock::now();
    ASSERT_NIL_P(proc.execute(make_request(server->base_url(), "/fast")));
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(300));

    caller.join();
    ASSERT_NIL(slow_result.second);
}

/// @brief it should send the next request of a gate without waiting for the poll
/// timeout.
TEST(ProcessorTest, PollTimeoutDoesNotDelayGateDispatch) {
    const auto delay = 50 * x::telem::MILLISECOND;
    const auto server = serve({route("/a", delay), route("/b", delay)});
    const std::vector<Request> reqs = {
        make_gated_request(server->base_url(), "/a", 1),
        make_gated_request(server->base_url(), "/b", 1),
    };

    Processor proc(1 * x::telem::SECOND);
    const auto start = std::chrono::steady_clock::now();
    const auto results = proc.execute(reqs);
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(500));
    ASSERT_EQ(results.size(), 2);
    for (const auto &result: results)
        ASSERT_NIL(result.second);
    EXPECT_GE(results[1].first.time_range.start, results[0].first.time_range.end);
}

/// @brief it should skip the waiting requests without waiting for the poll timeout.
TEST(ProcessorTest, PollTimeoutDoesNotDelaySkip) {
    const auto server = serve({route("/slow", 500 * x::telem::MILLISECOND)});
    std::vector<Request> reqs(2, make_gated_request(server->base_url(), "/slow", 1));
    reqs[0].timeout = 100 * x::telem::MILLISECOND;

    Processor proc(1 * x::telem::SECOND);
    const auto start = std::chrono::steady_clock::now();
    const auto results = proc.execute(reqs);
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(500));
    ASSERT_EQ(results.size(), 2);
    ASSERT_OCCURRED_AS_P(results[0], errors::UNREACHABLE_ERROR);
    ASSERT_OCCURRED_AS_P(results[1], errors::SKIPPED_ERROR);
}

/// @brief it should return the response of a fast server before a slow one ends.
TEST(ProcessorTest, PollTimeoutDoesNotDelayFasterServer) {
    const auto slow_server = serve({route("/slow", 500 * x::telem::MILLISECOND)});
    const auto fast_server = serve({route("/fast")});
    const std::vector<Request> reqs = {
        make_request(slow_server->base_url(), "/slow"),
        make_request(fast_server->base_url(), "/fast"),
    };

    Processor proc(1 * x::telem::SECOND);
    const auto start = x::telem::Timestamp::now();
    const auto results = proc.execute(reqs);
    ASSERT_EQ(results.size(), 2);
    for (const auto &result: results)
        ASSERT_NIL(result.second);
    EXPECT_LT(results[1].first.time_range.end - start, 300 * x::telem::MILLISECOND);
    EXPECT_GE(results[0].first.time_range.end - start, 500 * x::telem::MILLISECOND);
}

/// @brief it should wake the idle event loop when a request comes in.
TEST(ProcessorTest, SubmissionWakesIdleLoop) {
    const auto server = serve({route("/fast")});
    const auto req = make_request(server->base_url(), "/fast");

    Processor proc(1 * x::telem::SECOND);
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    const auto start = std::chrono::steady_clock::now();
    for (int i = 0; i < 5; i++)
        ASSERT_NIL_P(proc.execute(req));
    EXPECT_LT(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(500));
}

/// @brief it should fail a body larger than max_response_size, chunked or not.
TEST(ProcessorTest, ResponseLargerThanMaxResponseSizeErrors) {
    const std::string body(2048, 'a');
    const auto server = serve({
        {
            .path = "/sized",
            .response_body = body,
        },
        {
            .path = "/chunked",
            .response_body = body,
            .body_delay = x::telem::MILLISECOND,
        },
    });

    Processor proc;
    for (const auto *path: {"/sized", "/chunked"}) {
        auto req = make_request(server->base_url(), path);
        req.max_response_size = 1024;
        const auto [resp, err] = proc.execute(req);
        ASSERT_OCCURRED_AS(err, errors::TOO_LARGE_ERROR);
        EXPECT_EQ(
            err.data(),
            "response body is larger than the max_response_size of the device"
        );
    }
}

/// @brief it should accept a body exactly max_response_size bytes long.
TEST(ProcessorTest, ResponseAtMaxResponseSizeSucceeds) {
    const auto server = serve({{
        .path = "/exact",
        .response_body = std::string(1024, 'a'),
    }});
    auto req = make_request(server->base_url(), "/exact");
    req.max_response_size = 1024;

    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.body.size(), 1024);
}

namespace {
const std::string USERNAME = "operator";
const std::string PASSWORD = "launch-code";

/// @brief starts a server that requires a Digest login on each route that is not open.
std::unique_ptr<testutil::Server>
serve_digest(std::vector<testutil::Route> routes, testutil::DigestLogin login = {}) {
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
    const auto server = serve_digest({route});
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
    const auto server = serve_digest({run_route(method)}, {.algorithms = {algorithm}});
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
        LoginCase{Method::GET, DigestAlgorithm::MD5_SESS},
        LoginCase{Method::GET, DigestAlgorithm::SHA256},
        LoginCase{Method::GET, DigestAlgorithm::SHA256_SESS},
        LoginCase{Method::GET, DigestAlgorithm::SHA512_256},
        LoginCase{Method::GET, DigestAlgorithm::SHA512_256_SESS},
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
    const auto server = serve_digest({run_route(Method::POST)});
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
    const auto server = serve_digest(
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
    const auto server = serve_digest({first, moved}, {.nonce_uses = 1});
    Processor proc;
    const auto resp = ASSERT_NIL_P(proc.execute(run_request(*server, Method::POST)));
    EXPECT_EQ(resp.status_code, 200);
    for (const auto &req: server->received_requests())
        EXPECT_EQ(req.body, "go");
    EXPECT_THAT(accepted_bodies(*server), ElementsAre("go", "go"));
}

/// @brief it should send a repeated query parameter in the same order with and without
/// the login, since the login covers the query.
TEST(DigestTest, KeepsRepeatedQueryParams) {
    const auto server = serve_digest({run_route(Method::GET)});
    const auto req = device::build_request(
        {
            .base_url = server->base_url(),
            .timeout = 5 * x::telem::SECOND,
            .digest = curl::DigestLogin{.username = USERNAME, .password = PASSWORD},
        },
        {
            .path = "/run",
            .query_params = {{"webId", "b"}, {"time", "now"}, {"webId", "a&c"}},
        }
    );
    Processor proc;
    EXPECT_EQ(ASSERT_NIL_P(proc.execute(req)).status_code, 200);
    const auto received = server->received_requests();
    ASSERT_EQ(received.size(), 2);
    EXPECT_FALSE(received[0].accepted);
    EXPECT_TRUE(received[1].accepted);
    for (const auto &r: received)
        EXPECT_EQ(r.target, "/run?webId=b&time=now&webId=a%26c");
}

/// @brief it should send the login again for each new request.
TEST(DigestTest, EachRequestLogsIn) {
    const auto server = serve_digest({run_route(Method::GET)});
    Processor proc;
    const auto req = run_request(*server, Method::GET);
    for (int i = 0; i < 3; i++)
        EXPECT_EQ(ASSERT_NIL_P(proc.execute(req)).status_code, 200);
    EXPECT_EQ(server->received_requests().size(), 6);
    EXPECT_EQ(accepted_bodies(*server).size(), 3);
}

class OpenEndpointTest : public ::testing::TestWithParam<Method> {};

/// @brief it should send an idempotent request once, whole, to an endpoint that asks
/// for no login, and return the answer.
TEST_P(OpenEndpointTest, AcceptsIdempotentRequest) {
    auto route = run_route(GetParam());
    route.open = true;
    const auto server = serve_digest({route});
    Processor proc;
    auto req = run_request(*server, GetParam());
    req.idempotent = !is_idempotent(GetParam());
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.status_code, 200);
    EXPECT_EQ(resp.body, "ok");
    EXPECT_EQ(server->received_requests().size(), 1);
    EXPECT_THAT(accepted_bodies(*server), ElementsAre(req.body));
}

INSTANTIATE_TEST_SUITE_P(
    DigestTest,
    OpenEndpointTest,
    ::testing::Values(
        Method::GET,
        Method::POST,
        Method::PUT,
        Method::PATCH,
        Method::DEL
    )
);

class OpenDeviceTest : public ::testing::TestWithParam<Method> {};

/// @brief it should fail a command that is not idempotent and that a device ran with no
/// login, and say so. The device gets the command once, whole.
TEST_P(OpenDeviceTest, FailsCommand) {
    auto route = run_route(GetParam());
    route.open = true;
    const auto server = serve_digest({route});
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
    ::testing::Values(Method::POST, Method::PATCH)
);

/// @brief it should return an error status that comes before the login as it is.
TEST(DigestTest, ErrorStatusBeforeLogin) {
    auto route = run_route(Method::POST);
    route.open = true;
    route.status_code = 503;
    const auto server = serve_digest({route});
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
    const auto server = serve_digest(
        {route, {.path = "/status", .response_body = "ok"}}
    );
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
    const auto server = serve_digest(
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
    const auto other = serve_digest({run_route(Method::GET)});
    const auto server = serve_digest({{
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

/// @brief it should take the sample time from the request with the login, not from the
/// challenge before it.
TEST(DigestTest, SampleTimeExcludesChallenge) {
    const auto challenge_delay = 200 * x::telem::MILLISECOND;
    const auto answer_delay = 400 * x::telem::MILLISECOND;
    testutil::HangupServer server(
        testutil::Hangup::CLOSE,
        {.answers = {
             {
                 .bytes = "HTTP/1.1 401 Unauthorized\r\n"
                          "WWW-Authenticate: Digest realm=\"d\", nonce=\"n\", "
                          "algorithm=SHA-256, qop=\"auth\"\r\n"
                          "Content-Length: 0\r\nConnection: close\r\n\r\n",
                 .delay = challenge_delay,
             },
             {
                 .bytes = "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok",
                 .delay = answer_delay,
             }
         }}
    );
    ASSERT_NIL(server.start());
    auto req = make_request(server.base_url(), "/r");
    req.digest = curl::DigestLogin{.username = USERNAME, .password = PASSWORD};

    Processor proc;
    const auto before = x::telem::Timestamp::now();
    const auto resp = ASSERT_NIL_P(proc.execute(req));
    EXPECT_EQ(resp.body, "ok");
    EXPECT_EQ(server.requests(), 2);
    // The sample is half of answer_delay from each end of the request with the login.
    // A quarter leaves room for the clock of curl.
    EXPECT_GE(resp.sample_time, before + challenge_delay + answer_delay / 4);
    EXPECT_LE(resp.sample_time, resp.time_range.end - answer_delay / 4);
}

/// @returns the keep-alive response of a device that asks for a Digest login, with the
/// headers of a body of length bytes.
testutil::RawResponse challenge_answer(const int length = 0) {
    return {
        .bytes = "HTTP/1.1 401 Unauthorized\r\n"
                 "WWW-Authenticate: Digest realm=\"d\", nonce=\"n\", "
                 "algorithm=SHA-256, qop=\"auth\"\r\n"
                 "Content-Length: " +
                 std::to_string(length) + "\r\n\r\n",
    };
}

/// @brief it should send a command with its login once when the connection ends with no
/// response, since the device may have run it.
TEST_P(ReusedHangupTest, SendsCommandWithDigestLoginOnce) {
    const auto server = serve({challenge_answer()});
    Processor proc;
    auto req = request(*server, Method::POST);
    req.digest = curl::DigestLogin{.username = USERNAME, .password = PASSWORD};
    const auto resp = ASSERT_OCCURRED_AS_P(proc.execute(req), errors::TEMPORARY_ERROR);
    EXPECT_TRUE(resp.sent);
    EXPECT_EQ(server->requests(), 2);
}

/// @brief it should log in to a device that closes the connection after its challenge
/// with no notice, for a command and for an idempotent request.
TEST(DigestTest, LoginAfterUnannouncedClose) {
    for (const bool idempotent: {false, true}) {
        testutil::HangupServer server(
            testutil::Hangup::CLOSE,
            {
                .answers = {challenge_answer(), testutil::OK_ANSWER},
                .single_use = true,
            }
        );
        ASSERT_NIL(server.start());
        auto req = make_request(server.base_url(), "/r", Method::POST);
        req.idempotent = idempotent;
        req.digest = curl::DigestLogin{.username = USERNAME, .password = PASSWORD};
        Processor proc;
        EXPECT_EQ(ASSERT_NIL_P(proc.execute(req)).status_code, 200);
        EXPECT_EQ(server.requests(), 2);
    }
}

/// @brief it should log in when the body of the challenge ends early, since a device
/// that refuses a command does not run it.
TEST(DigestTest, LoginAfterCutChallenge) {
    auto challenge = challenge_answer(10);
    challenge.bytes += "abc";
    challenge.hangs_up = true;
    for (const bool secure: {false, true}) {
        testutil::HangupServer server(
            testutil::Hangup::CLOSE,
            {
                .answers = {challenge, testutil::OK_ANSWER},
                .cert_path = secure ? CERT_PATH : "",
                .key_path = secure ? KEY_PATH : "",
                .tls_close = true,
            }
        );
        ASSERT_NIL(server.start());
        auto req = make_request(server.base_url(), "/r", Method::POST);
        req.tls.verification_disabled = true;
        req.digest = curl::DigestLogin{.username = USERNAME, .password = PASSWORD};
        Processor proc;
        EXPECT_EQ(ASSERT_NIL_P(proc.execute(req)).status_code, 200);
        EXPECT_EQ(server.requests(), 2);
    }
}

/// @brief it should fail a command as temporary when the response to its login ends
/// early, and send it only once. Over TLS this holds with no TLS close too, since the
/// challenge shows that the device took the client certificate.
TEST(DigestTest, CutResponseAfterLoginIsTemporary) {
    for (const bool secure: {false, true})
        for (const bool tls_close: {false, true})
            for (const auto &cut: CUT_ANSWERS) {
                testutil::HangupServer server(
                    testutil::Hangup::CLOSE,
                    {
                        .answers = {challenge_answer()},
                        .cut_answer = cut,
                        .cert_path = secure ? CERT_PATH : "",
                        .key_path = secure ? KEY_PATH : "",
                        .tls_close = tls_close,
                    }
                );
                ASSERT_NIL(server.start());
                auto req = make_request(server.base_url(), "/r", Method::POST);
                req.tls.verification_disabled = true;
                req.digest = curl::DigestLogin{
                    .username = USERNAME,
                    .password = PASSWORD,
                };
                Processor proc;
                const auto resp = ASSERT_OCCURRED_AS_P(
                    proc.execute(req),
                    errors::TEMPORARY_ERROR
                );
                EXPECT_TRUE(resp.sent);
                EXPECT_EQ(server.requests(), 2);
            }
}

/// @brief it should give no status code when the last request with the login gets no
/// answer, since the 401 of an earlier request is not its answer.
TEST(DigestTest, NoStatusWithNoAnswerToLogin) {
    testutil::RawResponse stale{
        .bytes = "HTTP/1.1 401 Unauthorized\r\n"
                 "WWW-Authenticate: Digest realm=\"d\", nonce=\"n2\", "
                 "algorithm=SHA-256, qop=\"auth\", stale=true\r\n"
                 "Content-Length: 0\r\n\r\n",
    };
    for (const auto &answers:
         {std::vector{challenge_answer()}, std::vector{challenge_answer(), stale}})
        for (const bool idempotent: {false, true}) {
            SCOPED_TRACE(std::to_string(answers.size()) + " answers");
            testutil::HangupServer server(
                testutil::Hangup::CLOSE,
                {.answers = answers}
            );
            ASSERT_NIL(server.start());
            auto req = make_request(server.base_url(), "/r", Method::POST);
            req.idempotent = idempotent;
            req.digest = curl::DigestLogin{.username = USERNAME, .password = PASSWORD};
            Processor proc;
            const auto resp = ASSERT_OCCURRED_AS_P(
                proc.execute(req),
                errors::TEMPORARY_ERROR
            );
            EXPECT_TRUE(resp.sent);
            EXPECT_EQ(resp.status_code, 0);
        }
}

/// @brief it should give no status code when the request with the login times out.
TEST(DigestTest, NoStatusWhenLoginTimesOut) {
    auto route = run_route(Method::POST);
    route.delay = 10 * x::telem::SECOND;
    const auto server = serve_digest({route});
    auto req = run_request(*server, Method::POST);
    req.timeout = 300 * x::telem::MILLISECOND;
    Processor proc;
    const auto resp = ASSERT_OCCURRED_AS_P(
        proc.execute(req),
        errors::UNREACHABLE_ERROR
    );
    EXPECT_TRUE(resp.sent);
    EXPECT_EQ(resp.status_code, 0);
}

/// @brief it should count the timeout of a request from its first try.
TEST(DigestTest, TimeoutCoversBothTries) {
    auto route = run_route(Method::GET);
    route.delay = 10 * x::telem::SECOND;
    const auto server = serve_digest({route});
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
    const auto server = serve_digest(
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

/// @brief it should cut a long algorithm that a device names, in each error that quotes
/// it.
TEST(DigestTest, LongAlgorithmIsCut) {
    const std::string name(5'000, 'x');
    const auto expect_cut = [&](const std::string &challenge) {
        const auto err = refused_challenge(challenge);
        ASSERT_MATCHES(err, errors::CRITICAL_ERROR);
        EXPECT_THAT(
            err.data(),
            HasSubstr(std::string(MAX_BODY_EXCERPT_SIZE, 'x') + "...")
        );
        EXPECT_LT(err.data().size(), MAX_BODY_EXCERPT_SIZE + 100);
    };
    expect_cut(R"(Digest realm="d", nonce="n", algorithm=)" + name);
    ASSERT_EQ(EVP_set_default_properties(nullptr, "fips=yes"), 1);
    const x::defer::defer restore([] { EVP_set_default_properties(nullptr, ""); });
    expect_cut(R"(Digest realm="algorithm=)" + name + R"(", nonce="n", algorithm=MD5)");
}
}
