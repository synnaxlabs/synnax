// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cctype>
#include <chrono>
#include <cstdint>
#include <future>
#include <map>
#include <memory>
#include <string>
#include <string_view>
#include <thread>
#include <utility>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/enumeration/json.gen.h"
#include "client/cpp/enumeration/types.gen.h"
#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/base64/base64.h"
#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/testutil/testutil.h"

#include "driver/http/scan_task.h"
#include "driver/http/testutil/server.h"
#include "driver/http/testutil/testutil.h"
#include "driver/secret/testutil/testutil.h"

namespace driver::http {
namespace srv = ::synnax::http::server;
namespace http_auth = ::synnax::http::auth;

namespace {
/// @returns a plain text server at the host and port of base_url whose health check
/// sends GET /health.
srv::Server make_server(
    const std::string &base_url,
    const x::telem::TimeSpan timeout = x::telem::SECOND
) {
    const auto authority = base_url.substr(base_url.find("://") + 3);
    const auto colon = authority.rfind(':');
    return srv::Server{
        .key = x::uuid::create(),
        .rack = 1,
        .name = "server",
        .transport = synnax::tls::PlaintextTransport{},
        .address =
            {
                .host = authority.substr(0, colon),
                .port = static_cast<std::uint16_t>(
                    std::stoi(authority.substr(colon + 1))
                ),
            },
        .timeout = timeout,
        .health_check = {.method = "GET", .path = "/health"},
    };
}

/// @returns a reader that no read reaches the Core through.
secret::Reader offline_reader() {
    return secret::Reader(nullptr, secret::Config{});
}

/// @brief checks the health of server once.
srv::Status check(const srv::Server &server) {
    Processor processor;
    auto statuses = check_health(processor, offline_reader(), {server});
    EXPECT_EQ(statuses.size(), 1);
    return statuses.at(0);
}

/// @returns a mock server whose GET /health answers body with status_code.
std::unique_ptr<testutil::Server>
start_server(const std::string &body, const int status_code = 200) {
    auto server = std::make_unique<testutil::Server>(testutil::ServerConfig{
        .routes = {{
            .method = Method::GET,
            .path = "/health",
            .status_code = status_code,
            .response_body = body,
        }},
    });
    EXPECT_NIL(server->start());
    return server;
}

/// @brief creates a server on rack whose health check sends GET /health.
std::pair<srv::Server, x::errors::Error> create_rack_server(
    const synnax::Synnax &client,
    const synnax::rack::Key rack,
    const std::string &base_url
) {
    auto server = make_server(base_url);
    server.rack = rack;
    server.name = "HTTP Server " + x::uuid::create().to_string();
    auto err = client.http.servers.create(server);
    return {std::move(server), err};
}

/// @returns the status of a server whose health check expects expected at pointer,
/// from a mock server that answers body.
srv::Status check_response(const std::string &body, srv::Response expected) {
    const auto mock = start_server(body);
    auto server = make_server(mock->base_url());
    server.health_check.response = std::move(expected);
    auto status = check(server);
    mock->stop();
    return status;
}
}

/// @brief it should report a server that answers its health check as connected.
TEST(HTTPScanTask, CheckHealthyServer) {
    const auto mock = start_server("anything");
    const auto server = make_server(mock->base_url());
    const auto status = check(server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Server connected");
    EXPECT_EQ(status.name, server.name);
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(status.details.server, server.key);
    EXPECT_EQ(status.details.rack, server.rack);
    EXPECT_EQ(status.owner, srv::resource_id(server.key));
    mock->stop();
}

/// @brief it should fail the health check of a server that answers with an error.
TEST(HTTPScanTask, CheckFailsOnNon2xxStatus) {
    const auto mock = start_server("Service Unavailable", 503);
    const auto status = check(make_server(mock->base_url()));
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Health check failed");
    EXPECT_TRUE(status.details.connected);
    EXPECT_EQ(
        status.description,
        "The server responded with HTTP 503: Service Unavailable"
    );
    mock->stop();
}

/// @brief it should report a server that stops answering as unreachable.
TEST(HTTPScanTask, CheckRepeatedAfterServerStops) {
    const auto mock = start_server("{}");
    const auto server = make_server(mock->base_url());
    Processor processor;
    for (int i = 0; i < 3; i++)
        EXPECT_EQ(
            check_health(processor, offline_reader(), {server}).at(0).variant,
            synnax::status::VARIANT_SUCCESS
        );
    mock->stop();
    const auto status = check_health(processor, offline_reader(), {server}).at(0);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to reach server");
    EXPECT_FALSE(status.details.connected);
}

/// @brief it should keep a server that answers and then stalls connected.
TEST(HTTPScanTask, CheckServerThatStallsAfterHeaders) {
    testutil::Server mock(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = "{}",
                .body_delay = x::telem::SECOND * 5,
            }},
        }
    );
    ASSERT_NIL(mock.start());
    const auto status = check(
        make_server(mock.base_url(), 500 * x::telem::MILLISECOND)
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Health check failed");
    EXPECT_TRUE(status.details.connected);
    mock.stop();
}

/// @brief it should report a server that refuses connections as unreachable.
TEST(HTTPScanTask, CheckUnreachableServer) {
    const auto status = check(
        make_server("http://127.0.0.1:1", 500 * x::telem::MILLISECOND)
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to reach server");
    EXPECT_NE(
        status.description.find("Could not connect to server"),
        std::string::npos
    );
}

/// @brief it should fail the health check when the value differs from the expected
/// one.
TEST(HTTPScanTask, CheckResponseValueMismatch) {
    srv::StringResponse expected;
    expected.pointer = "/status";
    expected.expected_value = "ok";
    const auto status = check_response(R"({"status": "degraded"})", expected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Health check failed");
    EXPECT_EQ(
        status.description,
        "The value at '/status' is \"degraded\", but the health check expects \"ok\"."
    );
}

/// @brief it should pass the health check when each kind of expected value matches.
TEST(HTTPScanTask, CheckResponseValueMatches) {
    srv::StringResponse str;
    str.pointer = "/status";
    str.expected_value = "ok";
    srv::NumberResponse number;
    number.pointer = "/count";
    number.expected_value = 3;
    srv::BooleanResponse boolean;
    boolean.pointer = "/alive";
    boolean.expected_value = true;
    srv::NullResponse null;
    null.pointer = "/error";
    const auto *const
        body = R"({"status": "ok", "count": 3, "alive": true, "error": null})";
    for (const srv::Response &expected: {
             srv::Response{str},
             srv::Response{number},
             srv::Response{boolean},
             srv::Response{null},
         })
        EXPECT_EQ(
            check_response(body, expected).variant,
            synnax::status::VARIANT_SUCCESS
        );
}

/// @brief it should compare the whole response body when the response pointer is
/// empty.
TEST(HTTPScanTask, CheckResponseEmptyPointerComparesWholeBody) {
    srv::StringResponse expected;
    expected.pointer = "";
    expected.expected_value = "ok";
    EXPECT_EQ(
        check_response(R"("ok")", expected).variant,
        synnax::status::VARIANT_SUCCESS
    );
    const auto status = check_response(R"({"status": "degraded"})", expected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(
        status.description,
        "The value at '' is {\"status\":\"degraded\"}, but the health check "
        "expects \"ok\"."
    );
}

/// @brief it should quote at most MAX_BODY_EXCERPT_SIZE bytes of a mismatched value.
TEST(HTTPScanTask, CheckResponseCapsTheMismatchedValue) {
    const std::string long_value(MAX_BODY_EXCERPT_SIZE * 2, 'a');
    srv::StringResponse expected;
    expected.pointer = "";
    expected.expected_value = "ok";
    const auto status = check_response(x::json::json(long_value).dump(), expected);
    EXPECT_EQ(
        status.description,
        "The value at '' is \"" + std::string(MAX_BODY_EXCERPT_SIZE - 1, 'a') +
            "..., but the health check expects \"ok\"."
    );
}

/// @brief it should fail the health check when the body is not JSON.
TEST(HTTPScanTask, CheckResponseNotJSON) {
    srv::StringResponse expected;
    expected.pointer = "/status";
    expected.expected_value = "ok";
    const auto status = check_response("not json", expected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_TRUE(status.description.starts_with(
        "The health check cannot read the response body as JSON: "
    ));
    EXPECT_TRUE(status.description.ends_with('.'));
}

/// @brief it should not quote a body that is not JSON, which can hold a secret.
TEST(HTTPScanTask, CheckResponseNotJSONHidesTheBody) {
    srv::StringResponse expected;
    expected.pointer = "/status";
    expected.expected_value = "ok";
    for (const std::string body: {R"({"token": "hunter2)", R"({"token": 72e999})"}) {
        const auto status = check_response(body, expected);
        EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
        EXPECT_TRUE(status.description.starts_with(
            "The health check cannot read the response body as JSON: "
        ));
        EXPECT_FALSE(status.description.contains("hunter2")) << status.description;
        EXPECT_FALSE(status.description.contains("72e999")) << status.description;
    }
}

/// @brief it should fail the health check when the body nests deeper than the limit.
TEST(HTTPScanTask, CheckResponseNestedTooDeep) {
    srv::StringResponse expected;
    expected.pointer = "";
    expected.expected_value = "ok";
    constexpr auto depth = x::json::MAX_NESTING + 1;
    const auto status = check_response(
        std::string(depth, '[') + std::string(depth, ']'),
        expected
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(
        status.description,
        "The health check cannot read the response body as JSON: nests deeper than 256 "
        "levels."
    );
}

/// @brief it should fail the health check when the body has no value at the pointer.
TEST(HTTPScanTask, CheckResponseMissingPointer) {
    srv::StringResponse expected;
    expected.pointer = "/status";
    expected.expected_value = "ok";
    const auto status = check_response(R"({"other": "value"})", expected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.description, "The response body has no value at '/status'.");
}

/// @brief it should fail the health check when an array index in the pointer
/// overflows.
TEST(HTTPScanTask, CheckResponseArrayIndexOverflow) {
    srv::StringResponse expected;
    expected.pointer = "/items/99999999999999999999";
    expected.expected_value = "ok";
    const auto status = check_response(R"({"items": [1]})", expected);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(
        status.description,
        "The response body has no value at '/items/99999999999999999999'."
    );
}

/// @brief it should fail the health check when the response pointer is malformed.
TEST(HTTPScanTask, CheckResponseMalformedPointer) {
    srv::StringResponse expected;
    expected.expected_value = "ok";
    const auto description = [&expected](const std::string &pointer) {
        expected.pointer = pointer;
        const auto status = check_response(R"({"status": "ok"})", expected);
        EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
        EXPECT_EQ(status.message, "Health check failed");
        return status.description;
    };
    EXPECT_EQ(
        description("status"),
        "The health check cannot read the response: json pointer \"status\" must be "
        "empty or start with \"/\"."
    );
    EXPECT_EQ(
        description("/~3"),
        "The health check cannot read the response: json pointer \"/~3\" is "
        "malformed: \"~\" must be followed by \"0\" or \"1\"."
    );
}

/// @brief it should send the method, body, headers, and query parameters of the
/// health check.
TEST(HTTPScanTask, CheckSendsHealthCheckRequest) {
    testutil::Server mock(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/ping",
                .response_body = "{}",
            }},
        }
    );
    ASSERT_NIL(mock.start());
    auto server = make_server(mock.base_url());
    server.health_check = {
        .method = "POST",
        .path = "/ping",
        .headers = {{.name = "X-Probe", .value = "1"}},
        .query_params =
            {
                {.parameter = "part", .value = "pump"},
                {.parameter = "deep", .value = "true"},
                {.parameter = "part", .value = "fan"},
            },
        .body = R"({"check": "heartbeat"})",
    };
    EXPECT_EQ(check(server).variant, synnax::status::VARIANT_SUCCESS);
    const auto received = mock.received_requests();
    ASSERT_EQ(received.size(), 1);
    EXPECT_EQ(received[0].method, Method::POST);
    EXPECT_EQ(received[0].body, R"({"check": "heartbeat"})");
    EXPECT_EQ(received[0].headers.find("X-Probe")->second, "1");
    EXPECT_EQ(
        received[0].query_params,
        (std::multimap<std::string, std::string>{
            {"deep", "true"},
            {"part", "pump"},
            {"part", "fan"},
        })
    );
    mock.stop();
}

/// @brief it should send a POST health check again with its body after a 301 to the
/// same origin.
TEST(HTTPScanTask, CheckFollowsMovedRedirectWithBody) {
    testutil::Server mock(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/ping",
                    .status_code = 301,
                    .redirect_to = "/v2/ping",
                },
                {
                    .method = Method::POST,
                    .path = "/v2/ping",
                    .response_body = "{}",
                },
            },
        }
    );
    ASSERT_NIL(mock.start());
    auto server = make_server(mock.base_url());
    server.health_check = {
        .method = "POST",
        .path = "/ping",
        .body = R"({"check": "heartbeat"})",
    };
    const auto status = check(server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(status.details.connected);
    const auto received = mock.received_requests();
    ASSERT_EQ(received.size(), 2);
    EXPECT_EQ(received[1].path, "/v2/ping");
    EXPECT_EQ(received[1].method, Method::POST);
    EXPECT_EQ(received[1].body, R"({"check": "heartbeat"})");
    mock.stop();
}

namespace {
/// @returns the request that a mock server got from a health check of method with
/// body and headers.
testutil::ReceivedRequest receive_health_check(
    const Method method,
    const std::string &body,
    const std::vector<::x::http::Header> &headers = {}
) {
    testutil::Server mock(
        testutil::ServerConfig{
            .routes = {{.method = method, .path = "/ping", .response_body = "{}"}},
        }
    );
    EXPECT_NIL(mock.start());
    auto server = make_server(mock.base_url());
    server.health_check = {
        .method = to_string(method),
        .path = "/ping",
        .headers = headers,
        .body = body,
    };
    EXPECT_EQ(check(server).variant, synnax::status::VARIANT_SUCCESS);
    const auto received = mock.received_requests();
    mock.stop();
    if (received.size() != 1) {
        ADD_FAILURE() << "the server got " << received.size() << " requests";
        return {};
    }
    return received[0];
}

/// @returns the values of the Content-Type headers of req, in any letter case.
std::vector<std::string> content_types(const testutil::ReceivedRequest &req) {
    constexpr std::string_view CONTENT_TYPE = "content-type";
    std::vector<std::string> types;
    for (const auto &[k, v]: req.headers)
        if (std::ranges::equal(k, CONTENT_TYPE, [](const char a, const char b) {
                return std::tolower(static_cast<unsigned char>(a)) == b;
            }))
            types.push_back(v);
    return types;
}
}

/// @brief it should send a health check body as JSON.
TEST(HTTPScanTask, CheckSendsBodyAsJSON) {
    const auto req = receive_health_check(Method::POST, R"({"check": "heartbeat"})");
    EXPECT_EQ(content_types(req), std::vector<std::string>{"application/json"});
}

/// @brief it should keep a Content-Type header of the health check, in any letter
/// case.
TEST(HTTPScanTask, CheckKeepsHeaderContentType) {
    const auto req = receive_health_check(
        Method::POST,
        "check=heartbeat",
        {{.name = "content-type", .value = "text/plain"}}
    );
    EXPECT_EQ(content_types(req), std::vector<std::string>{"text/plain"});
}

/// @brief it should send no body and no Content-Type for a GET health check with a
/// body.
TEST(HTTPScanTask, CheckDropsBodyOfBodilessMethod) {
    const auto req = receive_health_check(Method::GET, R"({"check": "heartbeat"})");
    EXPECT_TRUE(req.body.empty());
    EXPECT_TRUE(content_types(req).empty());
}

/// @brief it should warn about a health check that it cannot build, and check the
/// other servers.
TEST(HTTPScanTask, CheckInvalidMethod) {
    const auto mock = start_server("{}");
    auto bad = make_server(mock->base_url());
    bad.health_check.method = "BREW";
    const auto good = make_server(mock->base_url());
    Processor processor;
    const auto statuses = check_health(processor, offline_reader(), {bad, good});
    ASSERT_EQ(statuses.size(), 2);
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(statuses[0].message, "Failed to build health check");
    EXPECT_EQ(statuses[0].description, "unknown HTTP method 'BREW'");
    EXPECT_FALSE(statuses[0].details.connected);
    EXPECT_EQ(statuses[1].variant, synnax::status::VARIANT_SUCCESS);
    mock->stop();
}

/// @brief it should return no statuses for no servers.
TEST(HTTPScanTask, CheckNoServers) {
    Processor processor;
    EXPECT_TRUE(check_health(processor, offline_reader(), {}).empty());
}

/// @brief it should send the health checks of all servers at once.
TEST(HTTPScanTask, CheckExecutesHealthChecksInParallel) {
    // Each server has a 300ms delay. With 5 servers, serial execution would take
    // ~1500ms. Parallel execution should complete well under 1000ms.
    constexpr int NUM_SERVERS = 5;
    const auto DELAY = x::telem::MILLISECOND * 300;
    constexpr int MAX_PARALLEL_MS = 1000;
    std::vector<std::unique_ptr<testutil::Server>> mocks;
    std::vector<srv::Server> servers;
    for (int i = 0; i < NUM_SERVERS; i++) {
        auto mock = std::make_unique<testutil::Server>(testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = "{}",
                .delay = DELAY,
            }},
        });
        ASSERT_NIL(mock->start());
        servers.push_back(make_server(mock->base_url()));
        mocks.push_back(std::move(mock));
    }
    Processor processor;
    const auto start = x::telem::Timestamp::now();
    const auto statuses = check_health(processor, offline_reader(), servers);
    const auto elapsed = x::telem::Timestamp::now() - start;
    ASSERT_EQ(statuses.size(), NUM_SERVERS);
    for (const auto &status: statuses)
        EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_LT(elapsed, x::telem::MILLISECOND * MAX_PARALLEL_MS)
        << "Check took " << elapsed.milliseconds()
        << "ms — requests are likely executing in series";
    for (auto &m: mocks)
        m->stop();
}

/// @brief it should keep no devices in the device table.
TEST(HTTPScanTask, ScannerConfig) {
    synnax::task::Task task;
    Scanner scanner(
        std::make_shared<task::MockContext>(nullptr),
        task,
        std::make_shared<Processor>(),
        std::make_shared<secret::Reader>(offline_reader())
    );
    const auto cfg = scanner.config();
    EXPECT_EQ(cfg.log_prefix, SCAN_LOG_PREFIX);
}

/// @brief it should set the status of each server on the rack of the task, and of no
/// server on another rack.
TEST(HTTPScanTask, ScanSetsStatusesOfRackServers) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto mock = start_server("{}");
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_scan_test_rack"))
    );
    const auto other = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_scan_test_rack"))
    );
    const auto healthy = ASSERT_NIL_P(
        create_rack_server(*client, rack.key, mock->base_url())
    );
    const auto down = ASSERT_NIL_P(
        create_rack_server(*client, rack.key, "http://127.0.0.1:1")
    );
    const auto elsewhere = ASSERT_NIL_P(
        create_rack_server(*client, other.key, mock->base_url())
    );
    const auto status_of = [&](const srv::Server &server) {
        return ASSERT_NIL_P(
                   client->http.servers.retrieve(server.key, {.include_status = true})
        )
            .status;
    };
    const auto elsewhere_before = status_of(elsewhere);
    synnax::task::Task task;
    task.rack = rack.key;
    Scanner scanner(
        std::make_shared<task::MockContext>(client),
        task,
        std::make_shared<Processor>(),
        std::make_shared<secret::Reader>(client, secret::Config{})
    );
    ASSERT_NIL(scanner.scan(common::ScannerContext{}));
    const auto healthy_status = status_of(healthy);
    ASSERT_TRUE(healthy_status.has_value());
    EXPECT_EQ(healthy_status.value().variant, synnax::status::VARIANT_SUCCESS);
    const auto down_status = status_of(down);
    ASSERT_TRUE(down_status.has_value());
    EXPECT_EQ(down_status.value().message, "Failed to reach server");
    const auto elsewhere_after = status_of(elsewhere);
    ASSERT_EQ(elsewhere_after.has_value(), elsewhere_before.has_value());
    if (elsewhere_after.has_value()) {
        EXPECT_EQ(elsewhere_after.value().time, elsewhere_before.value().time);
    }
    mock->stop();
}

/// @brief it should report a partial scan when it cannot set the server statuses.
TEST(HTTPScanTask, ScanReportsFailedStatusWrite) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto mock = std::make_unique<testutil::Server>(testutil::ServerConfig{
        .routes = {{
            .method = Method::GET,
            .path = "/health",
            .response_body = "{}",
            .delay = x::telem::SECOND,
        }},
    });
    ASSERT_NIL(mock->start());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_scan_test_rack"))
    );
    auto server = make_server(mock->base_url(), 5 * x::telem::SECOND);
    server.rack = rack.key;
    server.name = "HTTP Server " + x::uuid::create().to_string();
    ASSERT_NIL(client->http.servers.create(server));
    CorePipe pipe(test_client_config().port);
    auto conn = test_client_config();
    conn.host = "127.0.0.1";
    conn.port = pipe.port;
    synnax::task::Task task;
    task.rack = rack.key;
    Scanner scanner(
        std::make_shared<task::MockContext>(std::make_shared<synnax::Synnax>(conn)),
        task,
        std::make_shared<Processor>(),
        std::make_shared<secret::Reader>(client, secret::Config{})
    );
    auto scan = std::async(std::launch::async, [&] {
        return scanner.scan(common::ScannerContext{});
    });
    while (mock->received_requests().empty())
        std::this_thread::sleep_for(std::chrono::milliseconds(10));
    pipe.pause();
    ASSERT_OCCURRED_AS(scan.get(), common::PARTIAL_SCAN_ERROR);
    pipe.resume();
    mock->stop();
}

/// @brief it should warn about a server whose secret it cannot read.
TEST(HTTPScanTask, CheckUnreadableSecret) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto server = make_server("http://127.0.0.1:1");
    server.auth = http_auth::BearerAuth{.token = x::uuid::create()};
    Processor processor;
    const auto status = check_health(
                            processor,
                            secret::Reader(client, secret::Config{}),
                            {server}
    )
                            .at(0);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status.message, "Failed to build health check");
    EXPECT_FALSE(status.details.connected);
}

namespace {
/// @brief runs a sample command with args on a new scanner, and returns its status.
synnax::task::Status
sample_once(const std::shared_ptr<synnax::Synnax> &client, const x::json::json &args) {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";
    const auto ctx = std::make_shared<task::MockContext>(client);
    Scanner scanner(
        ctx,
        task,
        std::make_shared<Processor>(),
        std::make_shared<secret::Reader>(client, secret::Config{})
    );
    synnax::task::Command cmd;
    cmd.type = SAMPLE_CMD_TYPE;
    cmd.key = "cmd-1";
    cmd.args = args;
    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    EXPECT_EQ(ctx->snapshot().size(), 1);
    return ctx->last_status();
}

/// @returns a draft request message that sends method to path, with no body.
synnax::icd::Message draft_message(const std::string &method, const std::string &path) {
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = method + " " + path;
    m.payload = synnax::icd::TextPayload{};
    m.http = synnax::icd::HTTPRequest{.method = method, .path = path};
    return m;
}

/// @returns the arguments of a sample of msg on server, with bindings.
x::json::json sample_args(
    const srv::Key &server,
    const synnax::icd::Message &msg,
    const std::vector<synnax::icd::WriteBinding> &bindings = {}
) {
    return {
        {"server", server.to_string()},
        {"message", msg.to_json()},
        {"request",
         synnax::icd::WriteMessage{.message = msg.key, .bindings = bindings}.to_json()},
    };
}

/// @returns the arguments of a sample of a GET of path on server.
x::json::json sample_args(const srv::Key &server, const std::string &path) {
    return sample_args(server, draft_message("GET", path));
}

/// @brief samples a GET of /data on a new server whose mock answers with route.
synnax::task::Status sample_route(testutil::Route route) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    route.method = Method::GET;
    route.path = "/data";
    testutil::Server mock(testutil::ServerConfig{.routes = {std::move(route)}});
    EXPECT_NIL(mock.start());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_scan_test_rack"))
    );
    const auto server = ASSERT_NIL_P(
        create_rack_server(*client, rack.key, mock.base_url())
    );
    auto status = sample_once(client, sample_args(server.key, "/data"));
    mock.stop();
    return status;
}
}

/// @brief it should send the request of a read endpoint once, and answer with the
/// response as a person reads it and the shapes of its JSON documents.
TEST(HTTPScanTask, SampleReturnsShapes) {
    const auto status = sample_route(
        {.response_body = R"({"pressure":1.5,"tags":[]})"}
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status.message, "Sampled endpoint");
    EXPECT_EQ(status.details.cmd, "cmd-1");
    ASSERT_TRUE(status.details.data.has_value());
    const x::json::json data = status.details.data.value();
    EXPECT_EQ(
        data["samples"],
        x::json::json::array({{
            {"format", "json"},
            {"payload", R"({"pressure":1.5,"tags":[]})"},
            {"truncated", false},
        }})
    );
    ASSERT_EQ(data["shapes"].size(), 1);
    ASSERT_EQ(data["shapes"][0]["fields"].size(), 1);
    EXPECT_EQ(data["shapes"][0]["fields"][0]["pointer"], "/pressure");
    EXPECT_EQ(
        data["shapes"][0]["containers"],
        x::json::json::array({{{"pointer", "/tags"}, {"optional", false}}})
    );
}

/// @brief it should answer a sample that the server rejects with its status code and
/// the start of its body.
TEST(HTTPScanTask, SampleNon2xxStatus) {
    const auto status = sample_route(
        {.status_code = 503, .response_body = "Service Unavailable"}
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Server rejected the request");
    EXPECT_EQ(
        status.description,
        "The server responded with HTTP 503: Service Unavailable"
    );
}

/// @brief it should refuse to sample a response body larger than
/// SAMPLE_MAX_RESPONSE_SIZE.
TEST(HTTPScanTask, SampleResponseTooLarge) {
    const auto status = sample_route(
        {.response_body = std::string(SAMPLE_MAX_RESPONSE_SIZE + 1, 'a')}
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Response too large to sample");
    EXPECT_EQ(status.description, "The response body is larger than 1048576 bytes.");
}

/// @brief it should answer a sample of a server it cannot reach with an error.
TEST(HTTPScanTask, SampleUnreachable) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_scan_test_rack"))
    );
    const auto server = ASSERT_NIL_P(
        create_rack_server(*client, rack.key, "http://127.0.0.1:1")
    );
    const auto status = sample_once(client, sample_args(server.key, "/data"));
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to connect to server");
    EXPECT_FALSE(status.details.data.has_value());
}

/// @brief it should answer a sample of a server that does not exist with an error.
TEST(HTTPScanTask, SampleMissingServer) {
    const auto status = sample_once(
        std::make_shared<synnax::Synnax>(new_test_client()),
        sample_args(x::uuid::create(), "/data")
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to read the server");
}

/// @brief it should refuse to sample a request that a read task refuses, and name the
/// problem.
TEST(HTTPScanTask, SampleInvalidRequest) {
    auto msg = draft_message("GET", "/data/{id}");
    msg.http.value().parameters.push_back(
        {.key = x::uuid::create(),
         .name = "id",
         .location = synnax::icd::HTTP_PARAMETER_LOCATION_PATH}
    );
    const auto status = sample_once(nullptr, sample_args(x::uuid::create(), msg));
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to build the request");
    EXPECT_EQ(
        status.description,
        "endpoint GET /data/{id}: parameter id needs a value"
    );
}

/// @brief it should send a draft request message with the values of its bindings, as
/// a read task sends it.
TEST(HTTPScanTask, SampleSendsDraftMessage) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    testutil::Server mock(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/devices/pump/data",
                .response_body = R"({"pressure":1.5})",
            }},
        }
    );
    ASSERT_NIL(mock.start());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_scan_test_rack"))
    );
    const auto server = ASSERT_NIL_P(
        create_rack_server(*client, rack.key, mock.base_url())
    );
    auto msg = draft_message("POST", "/devices/{id}/data");
    const auto id = x::uuid::create();
    msg.http.value().parameters.push_back(
        {.key = id, .name = "id", .location = synnax::icd::HTTP_PARAMETER_LOCATION_PATH}
    );
    synnax::icd::StringJSONField query;
    query.key = x::uuid::create();
    query.name = "query";
    query.pointer = "/query";
    msg.payload = synnax::icd::JSONPayload{.fields = {query}};
    synnax::icd::ValueWriteBinding id_value;
    id_value.field = id;
    id_value.value = synnax::icd::StringWriteValue{.value = "pump"};
    synnax::icd::ValueWriteBinding query_value;
    query_value.field = query.key;
    query_value.value = synnax::icd::StringWriteValue{.value = "latest"};
    const auto status = sample_once(
        client,
        sample_args(server.key, msg, {id_value, query_value})
    );
    mock.stop();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const auto reqs = mock.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, R"({"query":"latest"})");
    EXPECT_EQ(reqs[0].headers.find("Content-Type")->second, "application/json");
}

namespace {
/// @returns a POST /valve message whose JSON field pos links enumeration with the
/// words SHUT and OPEN.
synnax::icd::Message valve_message(const synnax::enumeration::Key &enumeration) {
    auto msg = draft_message("POST", "/valve");
    synnax::icd::IntegerJSONField pos;
    pos.key = x::uuid::create();
    pos.name = "pos";
    pos.pointer = "/pos";
    pos.states = synnax::icd::States{
        .enumeration = enumeration,
        .words = {
            {.text = "SHUT", .entry = "closed"},
            {.text = "OPEN", .entry = "open"}
        },
    };
    msg.payload = synnax::icd::JSONPayload{.fields = {pos}};
    return msg;
}

/// @returns a binding that gives the only field of msg the value of an entry.
synnax::icd::ValueWriteBinding
entry_value(const synnax::icd::Message &msg, const std::int64_t value) {
    synnax::icd::ValueWriteBinding b;
    b.field = std::visit(
        [](const auto &f) { return f.key; },
        std::get<synnax::icd::JSONPayload>(msg.payload).fields.at(0)
    );
    b.value = synnax::icd::IntegerWriteValue{.value = value};
    return b;
}

/// @brief samples msg with bindings on a new server whose mock takes POST /valve, and
/// returns the status and the requests that the mock received.
std::pair<synnax::task::Status, std::vector<testutil::ReceivedRequest>> sample_valve(
    const synnax::icd::Message &msg,
    const std::vector<synnax::icd::WriteBinding> &bindings
) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    testutil::Server mock(
        testutil::ServerConfig{.routes = {{.method = Method::POST, .path = "/valve"}}}
    );
    EXPECT_NIL(mock.start());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_scan_test_rack"))
    );
    const auto server = ASSERT_NIL_P(
        create_rack_server(*client, rack.key, mock.base_url())
    );
    auto status = sample_once(client, sample_args(server.key, msg, bindings));
    auto received = mock.received_requests();
    mock.stop();
    return {std::move(status), std::move(received)};
}
}

/// @brief it should read the enumeration that a field of the request links, and send
/// the word of the field's value.
TEST(HTTPScanTask, SampleSendsWordOfEnumeration) {
    const synnax::enumeration::Enumeration valve{
        .key = x::uuid::create(),
        .name = "Valve " + x::uuid::create().to_string(),
        .entries = {
            {.key = "closed", .value = 0, .name = "Closed"},
            {.key = "open", .value = 1, .name = "Open"},
        },
    };
    (void) secret::testutil::post_as_admin(
        "/enumeration/create",
        {{"enumerations", {valve.to_json()}}}
    );
    const auto msg = valve_message(valve.key);
    const auto [status, received] = sample_valve(msg, {entry_value(msg, 1)});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    ASSERT_EQ(received.size(), 1);
    EXPECT_EQ(received[0].body, R"({"pos":"OPEN"})");
}

/// @brief it should answer with an error that names the enumeration, and send nothing,
/// when a field of the request links an enumeration that does not exist.
TEST(HTTPScanTask, SampleMissingEnumeration) {
    const auto missing = x::uuid::create();
    const auto msg = valve_message(missing);
    const auto [status, received] = sample_valve(msg, {entry_value(msg, 1)});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to build the request");
    EXPECT_NE(
        status.description.find(
            "enumeration " + missing.to_string() + " does not exist"
        ),
        std::string::npos
    ) << status.description;
    EXPECT_TRUE(received.empty());
}

/// @brief it should answer a sample command whose arguments do not parse with an
/// error that names the bad fields.
TEST(HTTPScanTask, SampleInvalidArgs) {
    const auto status = sample_once(nullptr, x::json::json::object());
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to parse sample command");
    EXPECT_NE(status.description.find("server"), std::string::npos);
}

/// @brief it should send a sample with the timeout and response size of the server,
/// capped at SAMPLE_MAX_TIMEOUT and SAMPLE_MAX_RESPONSE_SIZE.
TEST(HTTPScanTask, SampleRequestCaps) {
    ReadRequest req{.config = {.method = Method::GET, .path = "/data"}};
    device::ConnectionConfig conn{.base_url = "http://127.0.0.1:1"};
    auto request = ASSERT_NIL_P(sample_request(conn, req));
    EXPECT_EQ(request.timeout, x::telem::SECOND);
    EXPECT_EQ(request.max_response_size, SAMPLE_MAX_RESPONSE_SIZE);
    conn.timeout = 60 * x::telem::SECOND;
    conn.max_response_size = 1024;
    request = ASSERT_NIL_P(sample_request(conn, req));
    EXPECT_EQ(request.timeout, SAMPLE_MAX_TIMEOUT);
    EXPECT_EQ(request.max_response_size, 1024);
}

/// @brief it should encode the body of a sample once, with the Content-Type of its
/// format.
TEST(HTTPScanTask, SampleRequestEncodesBody) {
    synnax::icd::ICD ic;
    ic.messages = {draft_message("PUT", "/data")};
    synnax::icd::StringJSONField query;
    query.key = x::uuid::create();
    query.name = "query";
    query.pointer = "/query";
    query.default_ = "latest";
    ic.messages[0].payload = synnax::icd::JSONPayload{.fields = {query}};
    auto req = ASSERT_NIL_P(read_request(ic, ic.messages[0], {}, {}));
    const auto request = ASSERT_NIL_P(
        sample_request(device::ConnectionConfig{.base_url = "http://127.0.0.1:1"}, req)
    );
    EXPECT_EQ(request.method, Method::PUT);
    EXPECT_EQ(request.url, "http://127.0.0.1:1/data");
    EXPECT_EQ(request.body, R"({"query":"latest"})");
    EXPECT_EQ(
        request.headers,
        (std::vector<std::string>{"Content-Type: application/json"})
    );
}

namespace {
/// @brief runs cmd on a new scanner of task that reads secrets through reader, and
/// returns its status.
synnax::task::Status exec_once(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::shared_ptr<secret::Reader> &reader,
    const synnax::task::Task &task,
    synnax::task::Command cmd
) {
    const auto ctx = std::make_shared<task::MockContext>(client);
    Scanner scanner(ctx, task, std::make_shared<Processor>(), reader);
    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    EXPECT_EQ(ctx->snapshot().size(), 1);
    return ctx->last_status();
}

/// @brief runs a test connection command with args on a scanner that reaches no Core.
synnax::task::Status test_connection_once(const x::json::json &args) {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";
    return exec_once(
        nullptr,
        std::make_shared<secret::Reader>(offline_reader()),
        task,
        synnax::task::Command{
            .type = TEST_CONNECTION_CMD_TYPE,
            .key = "cmd-1",
            .args = args,
        }
    );
}
}

/// @brief it should send the health check of a server that is not saved, and answer
/// that it connected.
TEST(HTTPScanTask, TestConnectionReachesServer) {
    const auto mock = start_server("{}");
    const auto status = test_connection_once(
        {{"server", make_server(mock->base_url()).to_json()}}
    );
    mock->stop();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    EXPECT_EQ(status.message, "Connected to server");
    EXPECT_EQ(status.details.cmd, "cmd-1");
}

/// @brief it should answer with the failure of a health check that the server
/// rejects.
TEST(HTTPScanTask, TestConnectionRejected) {
    const auto mock = start_server("unauthorized", 401);
    const auto status = test_connection_once(
        {{"server", make_server(mock->base_url()).to_json()}}
    );
    mock->stop();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Health check failed");
    EXPECT_EQ(status.description, "The server responded with HTTP 401: unauthorized");
}

/// @brief it should not mark the health check as failed when the server refuses the
/// login.
TEST(HTTPScanTask, TestConnectionLoginRefused) {
    for (const int status_code: {401, 403}) {
        const auto mock = start_server("refused", status_code);
        const auto status = test_connection_once(
            {{"server", make_server(mock->base_url()).to_json()}}
        );
        mock->stop();
        EXPECT_EQ(status.message, "Health check failed") << status_code;
        EXPECT_FALSE(status.details.data.has_value()) << status_code;
    }
}

/// @brief it should mark the health check as failed when the server has no such path.
TEST(HTTPScanTask, TestConnectionHealthCheckFailed) {
    const auto mock = start_server("not found", 404);
    const auto status = test_connection_once(
        {{"server", make_server(mock->base_url()).to_json()}}
    );
    mock->stop();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Health check failed");
    ASSERT_TRUE(status.details.data.has_value());
    EXPECT_EQ(
        x::json::json(status.details.data.value()),
        x::json::json({{"health_check_failed", true}})
    );
}

/// @brief it should answer with an error when the response pointer is malformed.
TEST(HTTPScanTask, TestConnectionMalformedPointer) {
    const auto mock = start_server(R"({"status": "ok"})");
    auto server = make_server(mock->base_url());
    srv::StringResponse expected;
    expected.pointer = "status";
    expected.expected_value = "ok";
    server.health_check.response = expected;
    const auto status = test_connection_once({{"server", server.to_json()}});
    mock->stop();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Health check failed");
    EXPECT_EQ(
        status.description,
        "The health check cannot read the response: json pointer \"status\" must be "
        "empty or start with \"/\"."
    );
}

/// @brief it should answer with an error for a server that it cannot reach.
TEST(HTTPScanTask, TestConnectionUnreachable) {
    const auto status = test_connection_once(
        {{"server", make_server("http://127.0.0.1:1").to_json()}}
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to reach server");
    EXPECT_FALSE(status.details.data.has_value());
}

/// @brief it should answer a test command whose arguments do not parse with an error.
TEST(HTTPScanTask, TestConnectionInvalidArgs) {
    const auto status = test_connection_once(x::json::json::object());
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to parse test command");
    EXPECT_NE(status.description.find("server"), std::string::npos);
}

/// @brief it should refuse a command that sends a server with a secret and no grant,
/// so that a command cannot send a saved secret to any server.
TEST(HTTPScanTask, TestConnectionSecretNeedsGrant) {
    auto server = make_server("http://127.0.0.1:1");
    server.auth = http_auth::BearerAuth{.token = x::uuid::create()};
    const auto status = test_connection_once({{"server", server.to_json()}});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to connect to server");
    EXPECT_EQ(
        status.description,
        "The command sends a server with a secret or a client certificate, so it "
        "must carry a grant."
    );
}

/// @brief it should refuse a command that sends a server with a client certificate and
/// no grant, so that a command cannot present a saved certificate to any server.
TEST(HTTPScanTask, TestConnectionClientCertificateNeedsGrant) {
    auto server = make_server("https://127.0.0.1:1");
    synnax::tls::TLSTransport tls;
    tls.client_certificate = x::uuid::create();
    server.transport = tls;
    const auto status = test_connection_once({{"server", server.to_json()}});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to connect to server");
    EXPECT_EQ(
        status.description,
        "The command sends a server with a secret or a client certificate, so it "
        "must carry a grant."
    );
}

/// @brief it should answer a command whose grant argument is not the key of a grant
/// with an error.
TEST(HTTPScanTask, TestConnectionInvalidGrant) {
    const auto status = test_connection_once({{"grant", 12}});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to spend grant");
    EXPECT_EQ(status.description, "The grant argument must be the key of a grant.");
}

/// @brief it should send a basic login with no password without a grant.
TEST(HTTPScanTask, TestConnectionBasicWithNoPassword) {
    testutil::Server mock(testutil::ServerConfig{.routes = {{.path = "/health"}}});
    ASSERT_NIL(mock.start());
    auto server = make_server(mock.base_url());
    server.auth = http_auth::BasicAuth{.username = "user"};
    const auto status = test_connection_once({{"server", server.to_json()}});
    const auto received = mock.received_requests();
    mock.stop();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    ASSERT_EQ(received.size(), 1);
    EXPECT_EQ(
        received[0].headers.find("Authorization")->second,
        "Basic " + x::base64::encode("user:")
    );
}

/// @brief it should connect to a server that requires a Digest login, and say why when
/// the server refuses the login.
TEST(HTTPScanTask, TestConnectionDigestLogin) {
    testutil::Server mock(
        testutil::ServerConfig{
            .routes = {{.path = "/health"}},
            .digest = testutil::DigestLogin{.username = "user"},
        }
    );
    ASSERT_NIL(mock.start());
    auto server = make_server(mock.base_url());
    server.auth = http_auth::DigestAuth{.username = "user"};
    const auto status = test_connection_once({{"server", server.to_json()}});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    EXPECT_EQ(status.message, "Connected to server");

    server.auth = http_auth::DigestAuth{.username = "wrong"};
    const auto refused = test_connection_once({{"server", server.to_json()}});
    EXPECT_EQ(refused.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(refused.message, "Health check failed");
    EXPECT_EQ(refused.description, "The server responded with HTTP 401.");
    EXPECT_FALSE(refused.details.data.has_value());
}

/// @brief it should say that a server refuses the request but asks for no Digest login.
TEST(HTTPScanTask, TestConnectionDigestLoginOfBasicServer) {
    const auto mock = start_server("unauthorized", 401);
    auto server = make_server(mock->base_url());
    server.auth = http_auth::DigestAuth{.username = "user"};
    const auto status = test_connection_once({{"server", server.to_json()}});
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Health check failed");
    EXPECT_EQ(
        status.description,
        "the device refused the request with HTTP 401 and did not ask for a Digest "
        "login"
    );
    EXPECT_FALSE(status.details.data.has_value());
}

/// @brief it should mark the health check as failed when the server takes the Digest
/// login but has no such path.
TEST(HTTPScanTask, TestConnectionHealthCheckFailedAfterDigestLogin) {
    testutil::Server mock(
        testutil::ServerConfig{
            .routes = {{.path = "/health", .status_code = 404}},
            .digest = testutil::DigestLogin{.username = "user"},
        }
    );
    ASSERT_NIL(mock.start());
    auto server = make_server(mock.base_url());
    server.auth = http_auth::DigestAuth{.username = "user"};
    const auto status = test_connection_once({{"server", server.to_json()}});
    EXPECT_EQ(status.message, "Health check failed");
    ASSERT_TRUE(status.details.data.has_value());
    EXPECT_EQ(
        x::json::json(status.details.data.value()),
        x::json::json({{"health_check_failed", true}})
    );
}

/// @brief it should log in with the secret of the grant that a test command spends.
TEST(HTTPScanTask, TestConnectionSpendsGrant) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_scan_test_rack"))
    );
    synnax::task::Task task{
        .name = make_unique_channel_name("HTTP Scanner"),
        .type = SCAN_TASK_TYPE,
    };
    ASSERT_NIL(rack.tasks.create(task));
    testutil::Server mock(testutil::ServerConfig{.routes = {{.path = "/health"}}});
    ASSERT_NIL(mock.start());
    const auto key = secret::testutil::create_secret(*client);
    auto server = make_server(mock.base_url());
    server.rack = rack.key;
    server.auth = http_auth::BasicAuth{.username = "user", .password = key};
    const auto grant = secret::testutil::create_grant(
        rack.key,
        synnax::task::Command{
            .task = task.key,
            .type = TEST_CONNECTION_CMD_TYPE,
            .key = "granted",
            .args = {{"server", server.to_json()}},
        },
        {key}
    );
    const auto status = exec_once(
        client,
        std::make_shared<secret::Reader>(
            std::make_shared<synnax::Synnax>(rack_client_config(*client, rack.key)),
            secret::Config{.rack = rack.key}
        ),
        task,
        synnax::task::Command{
            .task = task.key,
            .type = TEST_CONNECTION_CMD_TYPE,
            .key = "carrier",
            .args = {{"grant", grant.to_string()}},
        }
    );
    const auto received = mock.received_requests();
    mock.stop();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    EXPECT_EQ(status.details.cmd, "carrier");
    ASSERT_EQ(received.size(), 1);
    EXPECT_EQ(
        received[0].headers.find("Authorization")->second,
        "Basic " + x::base64::encode("user:" + std::string(x::x509::testutil::KEY))
    );
}

/// @brief it should check a server that requires a Digest login, with each algorithm.
TEST(HTTPScanTask, CheckDigestLogin) {
    for (const auto algorithm:
         {testutil::DigestAlgorithm::MD5, testutil::DigestAlgorithm::SHA256}) {
        testutil::Server mock(
            testutil::ServerConfig{
                .routes = {{.path = "/health"}},
                .digest = testutil::DigestLogin{
                    .username = "user",
                    .algorithms = {algorithm},
                },
            }
        );
        ASSERT_NIL(mock.start());
        auto server = make_server(mock.base_url());
        server.auth = http_auth::DigestAuth{.username = "user"};
        const auto status = check(server);
        EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS)
            << status.description;
        server.auth = http_auth::DigestAuth{.username = "wrong"};
        const auto refused = check(server);
        EXPECT_EQ(refused.variant, synnax::status::VARIANT_ERROR);
        EXPECT_EQ(refused.message, "Health check failed");
        EXPECT_EQ(refused.description, "The server responded with HTTP 401.");
        EXPECT_TRUE(refused.details.connected);
    }
}

/// @brief it should say that the health check failed, not that the server is
/// unreachable, when the server redirects the check and then gives no answer.
TEST(HTTPScanTask, CheckRedirectWithNoAnswer) {
    testutil::HangupServer mock(
        testutil::Hangup::CLOSE,
        {.answers = {{
             .bytes = "HTTP/1.1 307 Temporary Redirect\r\nLocation: /moved\r\n"
                      "Content-Length: 0\r\n\r\n",
         }}}
    );
    ASSERT_NIL(mock.start());
    const auto status = check(make_server(mock.base_url()));
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Health check failed");
    EXPECT_TRUE(status.details.connected);
}

/// @brief it should pass a POST health check of a path that needs no login on a server
/// with a Digest login.
TEST(HTTPScanTask, CheckOpenPOSTOfDigestServer) {
    testutil::Server mock(
        testutil::ServerConfig{
            .routes = {{.method = Method::POST, .path = "/health", .open = true}},
            .digest = testutil::DigestLogin{.username = "user"},
        }
    );
    ASSERT_NIL(mock.start());
    auto server = make_server(mock.base_url());
    server.auth = http_auth::DigestAuth{.username = "user"};
    server.health_check.method = "POST";
    server.health_check.body = "{}";
    const auto status = check(server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS) << status.description;
    const auto received = mock.received_requests();
    ASSERT_EQ(received.size(), 1);
    EXPECT_EQ(received.at(0).body, "{}");
}

/// @brief it should say why it cannot log in to a server that wants a Basic login.
TEST(HTTPScanTask, CheckDigestLoginOfBasicServer) {
    const auto mock = start_server("unauthorized", 401);
    auto server = make_server(mock->base_url());
    server.auth = http_auth::DigestAuth{.username = "user"};
    const auto status = check(server);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Health check failed");
    EXPECT_EQ(
        status.description,
        "the device refused the request with HTTP 401 and did not ask for a Digest "
        "login"
    );
    EXPECT_TRUE(status.details.connected);
}
}
