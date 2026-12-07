// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/http/scan_task.h"
#include "driver/http/testutil/server.h"

namespace driver::http {
namespace {
/// @brief extracts the host:port portion from a URL like "http://127.0.0.1:8080".
std::string host_port_from_url(const std::string &url) {
    auto pos = url.find("://");
    if (pos == std::string::npos) return url;
    return url.substr(pos + 3);
}

/// @brief builds a synnax device with an auto-generated unique key.
/// check_device_health constructs base_url from "http://" + dev.location, so set
/// location to the mock server's host:port.
synnax::device::Device make_device(
    const std::string &location,
    const x::json::json &extra_props = x::json::json::object()
) {
    synnax::device::Device dev;
    dev.key = make_unique_channel_name("dev");
    dev.name = dev.key;
    dev.make = INTEGRATION_NAME;
    dev.location = location;
    auto props = x::json::json{
        {"timeout_ms", 1000},
        {"verify_ssl", false},
        {"secure", false},
    };
    if (!extra_props.contains("health_check"))
        props["health_check"] = {{"method", "GET"}, {"path", "/health"}};
    props.update(extra_props);
    dev.properties = props;
    return dev;
}

/// @brief scans dev once with a new scanner on a mock context.
auto scan_once(const synnax::device::Device &dev) {
    const std::unordered_map<std::string, synnax::device::Device> devices{
        {dev.key, dev}
    };
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";
    Scanner scanner(
        std::make_shared<task::MockContext>(nullptr),
        task,
        std::make_shared<Processor>()
    );
    return scanner.scan(common::ScannerContext{.devices = &devices});
}
}

TEST(HTTPScanTask, ExpectedResponseConfigParsesFields) {
    auto j = x::json::json{{"pointer", "/data/ok"}, {"expected_value", 42}};
    auto parser = x::json::Parser(j);
    const ExpectedResponseConfig cfg(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_EQ(cfg.pointer, "/data/ok");
    EXPECT_EQ(cfg.expected_value, 42);
}

TEST(HTTPScanTask, ExpectedResponseConfigBooleanValue) {
    auto j = x::json::json{{"pointer", "/alive"}, {"expected_value", true}};
    auto parser = x::json::Parser(j);
    const ExpectedResponseConfig cfg(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_EQ(cfg.expected_value, true);
}

TEST(HTTPScanTask, ExpectedResponseConfigObjectValue) {
    auto expected = x::json::json{{"nested", "value"}};
    auto j = x::json::json{{"pointer", "/obj"}, {"expected_value", expected}};
    auto parser = x::json::Parser(j);
    const ExpectedResponseConfig cfg(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_EQ(cfg.expected_value, expected);
}

TEST(HTTPScanTask, ExpectedResponseConfigNullValue) {
    auto j = x::json::json{{"pointer", "/status"}, {"expected_value", nullptr}};
    auto parser = x::json::Parser(j);
    const ExpectedResponseConfig cfg(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_TRUE(cfg.expected_value.is_null());
}

TEST(HTTPScanTask, ExpectedResponseConfigIgnoresExpectedValueType) {
    auto j = x::json::json{
        {"pointer", "/count"},
        {"expected_value_type", "number"},
        {"expected_value", 42},
    };
    auto parser = x::json::Parser(j);
    const ExpectedResponseConfig cfg(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_EQ(cfg.expected_value, 42);
}

TEST(HTTPScanTask, ExpectedResponseConfigMissingPointer) {
    auto j = x::json::json{{"expected_value", "ok"}};
    auto parser = x::json::Parser(j);
    const ExpectedResponseConfig cfg(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, ExpectedResponseConfigMissingExpectedValue) {
    auto j = x::json::json{{"pointer", "/status"}};
    auto parser = x::json::Parser(j);
    const ExpectedResponseConfig cfg(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, ExpectedResponseConfigMissingBoth) {
    auto j = x::json::json::object();
    auto parser = x::json::Parser(j);
    const ExpectedResponseConfig cfg(parser);
    EXPECT_FALSE(parser.ok());
}

/// @brief it should reject a response pointer that is not a valid JSON Pointer.
TEST(HTTPScanTask, ExpectedResponseConfigMalformedPointer) {
    auto j = x::json::json{{"pointer", "status"}, {"expected_value", "ok"}};
    auto parser = x::json::Parser(j);
    const ExpectedResponseConfig cfg(parser);
    ASSERT_FALSE(parser.ok());
    const auto errors = parser.error_json()["errors"];
    ASSERT_EQ(errors.size(), 1);
    EXPECT_EQ(errors[0]["path"], "pointer");
}

TEST(HTTPScanTask, HealthCheckConfigParsesAllFields) {
    auto j = x::json::json{
        {"method", "POST"},
        {"path", "/api/status"},
        {"query_params", {{{"parameter", "key"}, {"value", "val"}}}},
        {"headers", {{{"name", "X-Custom"}, {"value", "abc"}}}},
        {"body", R"({"ping": true})"},
        {"response",
         {
             {"pointer", "/status"},
             {"expected_value", "ok"},
         }},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_EQ(hc.request.method, Method::POST);
    EXPECT_EQ(hc.request.path, "/api/status");
    EXPECT_EQ(hc.request.query_params.at("key"), "val");
    EXPECT_EQ(hc.request.headers.at("X-Custom"), "abc");
    EXPECT_EQ(hc.body, R"({"ping": true})");
    ASSERT_TRUE(hc.expected_response.has_value());
    EXPECT_EQ(hc.expected_response.value().pointer, "/status");
    EXPECT_EQ(hc.expected_response.value().expected_value, "ok");
}

TEST(HTTPScanTask, HealthCheckConfigDefaults) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_EQ(hc.request.method, Method::GET);
    EXPECT_EQ(hc.request.path, "/health");
    EXPECT_TRUE(hc.request.query_params.empty());
    EXPECT_TRUE(hc.request.headers.empty());
    EXPECT_TRUE(hc.body.empty());
    EXPECT_FALSE(hc.expected_response.has_value());
}

TEST(HTTPScanTask, HealthCheckConfigValidateResponseTrueUsesResponse) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"validate_response", true},
        {"response", {{"pointer", "/status"}, {"expected_value", "ok"}}},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    ASSERT_TRUE(parser.ok());
    ASSERT_TRUE(hc.expected_response.has_value());
    EXPECT_EQ(hc.expected_response.value().pointer, "/status");
}

TEST(HTTPScanTask, HealthCheckConfigValidateResponseFalseHasNoResponse) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"validate_response", false},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_FALSE(hc.expected_response.has_value());
}

TEST(HTTPScanTask, HealthCheckConfigValidateResponseTrueWithoutResponse) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"validate_response", true},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_FALSE(hc.expected_response.has_value());
}

TEST(HTTPScanTask, HealthCheckConfigHeaderMissingNameErrors) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"headers", {{{"value", "abc"}}}},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_EQ(
        parser.error().data(),
        R"({"errors":[{"message":"this field is required","path":"headers.0.name"}]})"
    );
}

TEST(HTTPScanTask, HealthCheckConfigHeaderMissingValueErrors) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"headers", {{{"name", "X-Custom"}}}},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_EQ(
        parser.error().data(),
        R"({"errors":[{"message":"this field is required","path":"headers.0.value"}]})"
    );
}

/// @brief it should reject a health check header with an empty value.
TEST(HTTPScanTask, HealthCheckConfigHeaderEmptyValueErrors) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"headers", {{{"name", "X-Key"}, {"value", ""}}}},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_EQ(
        parser.error().data(),
        R"({"errors":[{"message":"this field is required","path":"headers.0.value"}]})"
    );
}

/// @brief it should reject a health check header with an empty name.
TEST(HTTPScanTask, HealthCheckConfigHeaderEmptyNameErrors) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"headers", {{{"name", ""}, {"value", "abc"}}}},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_EQ(
        parser.error().data(),
        R"({"errors":[{"message":"this field is required","path":"headers.0.name"}]})"
    );
}

TEST(HTTPScanTask, HealthCheckConfigQueryParamMissingParameterErrors) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"query_params", {{{"value", "10"}}}},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_FALSE(parser.ok());
    EXPECT_NE(parser.error().data().find("parameter"), std::string::npos);
}

TEST(HTTPScanTask, HealthCheckConfigDuplicateHeaderErrors) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"headers",
         {
             {{"name", "X-Key"}, {"value", "a"}},
             {{"name", "X-Key"}, {"value", "b"}},
         }},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_FALSE(parser.ok());
    EXPECT_NE(parser.error().data().find("duplicate header"), std::string::npos);
}

TEST(HTTPScanTask, HealthCheckConfigDuplicateQueryParamErrors) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"query_params",
         {
             {{"parameter", "key"}, {"value", "a"}},
             {{"parameter", "key"}, {"value", "b"}},
         }},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_FALSE(parser.ok());
    EXPECT_NE(
        parser.error().data().find("duplicate query parameter"),
        std::string::npos
    );
}

TEST(HTTPScanTask, HealthCheckConfigQueryParamMissingValueErrors) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"query_params", {{{"parameter", "limit"}}}},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_FALSE(parser.ok());
    EXPECT_NE(parser.error().data().find("value"), std::string::npos);
}

TEST(HTTPScanTask, HealthCheckConfigMissingMethod) {
    auto j = x::json::json{{"path", "/health"}};
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, HealthCheckConfigMissingPath) {
    auto j = x::json::json{{"method", "GET"}};
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, HealthCheckConfigInvalidExpectedResponse) {
    auto j = x::json::json{
        {"method", "GET"},
        {"path", "/health"},
        {"response", {{"pointer", "/status"}}},
    };
    auto parser = x::json::Parser(j);
    const HealthCheckConfig hc(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, ScanCommandArgsParsesValid) {
    auto j = x::json::json{
        {"connection",
         {
             {"base_url", "http://127.0.0.1:8080"},
             {"timeout_ms", 2000},
             {"verify_ssl", false},
         }},
        {"health_check",
         {
             {"method", "GET"},
             {"path", "/health"},
         }},
    };
    auto parser = x::json::Parser(j);
    const ScanCommandArgs args(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_EQ(args.connection.base_url, "http://127.0.0.1:8080");
    EXPECT_EQ(args.health_check.request.method, Method::GET);
    EXPECT_EQ(args.health_check.request.path, "/health");
}

TEST(HTTPScanTask, ScanCommandArgsMissingConnection) {
    auto j = x::json::json{
        {"health_check", {{"method", "GET"}, {"path", "/health"}}},
    };
    auto parser = x::json::Parser(j);
    const ScanCommandArgs args(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, ScanCommandArgsMissingHealthCheck) {
    auto j = x::json::json{
        {"connection",
         {
             {"base_url", "http://127.0.0.1:8080"},
             {"timeout_ms", 1000},
             {"verify_ssl", false},
         }},
    };
    auto parser = x::json::Parser(j);
    const ScanCommandArgs args(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, ScanCommandArgsInvalidConnection) {
    auto j = x::json::json{
        {"connection", x::json::json::object()},
        {"health_check", {{"method", "GET"}, {"path", "/health"}}},
    };
    auto parser = x::json::Parser(j);
    const ScanCommandArgs args(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, ScanCommandArgsInvalidHealthCheck) {
    auto j = x::json::json{
        {"connection",
         {
             {"base_url", "http://127.0.0.1:8080"},
             {"timeout_ms", 1000},
             {"verify_ssl", false},
         }},
        {"health_check", x::json::json::object()},
    };
    auto parser = x::json::Parser(j);
    const ScanCommandArgs args(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, ScanCommandArgsEmptyArgs) {
    auto j = x::json::json::object();
    auto parser = x::json::Parser(j);
    const ScanCommandArgs args(parser);
    EXPECT_FALSE(parser.ok());
}

TEST(HTTPScanTask, ScannerConfig) {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    auto cfg = scanner.config();
    EXPECT_EQ(cfg.make, INTEGRATION_NAME);
    EXPECT_EQ(cfg.log_prefix, SCAN_LOG_PREFIX);
}

TEST(HTTPScanTask, ScanHealthyDevice) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {.method = Method::GET, .path = "/health", .response_body = "{}"}
            },
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(host_port_from_url(server.base_url()));

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(result[0].status.value().message, "Device connected");
    EXPECT_TRUE(result[0].status.value().details.connected);

    server.stop();
}

TEST(HTTPScanTask, ScanSuccessOnHTTP200) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .status_code = 200,
                .response_body = "anything",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(host_port_from_url(server.base_url()));

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(result[0].status.value().message, "Device connected");

    server.stop();
}

TEST(HTTPScanTask, ScanFailsOnNon2xxStatus) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .status_code = 503,
                .response_body = "Service Unavailable",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(host_port_from_url(server.base_url()));

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(result[0].status.value().message, "Health check failed");
    EXPECT_TRUE(result[0].status.value().details.connected);
    EXPECT_EQ(
        result[0].status.value().description,
        "The server responded with HTTP 503: Service Unavailable"
    );

    server.stop();
}

TEST(HTTPScanTask, ScanRepeatedScans) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {.method = Method::GET, .path = "/health", .response_body = "{}"}
            },
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(host_port_from_url(server.base_url()));

    std::unordered_map<std::string, synnax::device::Device> devices;
    devices[dev.key] = dev;
    common::ScannerContext scan_ctx{.devices = &devices};

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    for (int i = 0; i < 3; i++) {
        const auto result = ASSERT_NIL_P(scanner.scan(scan_ctx));
        ASSERT_EQ(result.size(), 1);
        EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_SUCCESS);
        EXPECT_EQ(result[0].status.value().message, "Device connected");
    }

    // Stop server and verify device becomes unreachable on next scan.
    server.stop();

    const auto result = ASSERT_NIL_P(scanner.scan(scan_ctx));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(result[0].status.value().message, "Failed to reach server");
    EXPECT_FALSE(result[0].status.value().details.connected);
}

/// @brief it should keep a server that answers and then stalls connected.
TEST(HTTPScanTask, ScanServerThatStallsAfterHeaders) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = "{}",
                .body_delay = x::telem::SECOND * 5,
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {{"timeout_ms", 500}}
    );

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(result[0].status.value().message, "Health check failed");
    EXPECT_TRUE(result[0].status.value().details.connected);

    server.stop();
}

TEST(HTTPScanTask, ScanUnreachableDevice) {
    auto dev = make_device("127.0.0.1:1", {{"timeout_ms", 500}});

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(result[0].status.value().message, "Failed to reach server");
    EXPECT_NE(
        result[0].status.value().description.find("Could not connect to server"),
        std::string::npos
    );
}

TEST(HTTPScanTask, ScanHealthCheckValidationFailure) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = R"({"status": "degraded"})",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {
            {"health_check",
             {
                 {"method", "GET"},
                 {"path", "/health"},
                 {"response",
                  {
                      {"pointer", "/status"},
                      {"expected_value", "ok"},
                  }},
             }},
        }
    );

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(result[0].status.value().message, "Health check failed");
    EXPECT_EQ(
        result[0].status.value().description,
        "The value at '/status' is \"degraded\", but the health check expects \"ok\"."
    );

    server.stop();
}

/// @brief it should compare the whole response body when the response pointer is
/// empty.
TEST(HTTPScanTask, ScanHealthCheckEmptyPointerComparesWholeBody) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = R"({"status": "degraded"})",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {
            {"health_check",
             {
                 {"method", "GET"},
                 {"path", "/health"},
                 {"response",
                  {
                      {"pointer", ""},
                      {"expected_value", {{"status", "ok"}}},
                  }},
             }},
        }
    );

    std::unordered_map<std::string, synnax::device::Device> devices;
    devices[dev.key] = dev;
    common::ScannerContext scan_ctx{.devices = &devices};

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    const auto result = ASSERT_NIL_P(scanner.scan(scan_ctx));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(result[0].status.value().message, "Health check failed");
    EXPECT_EQ(
        result[0].status.value().description,
        "The value at '' is {\"status\":\"degraded\"}, but the health check expects "
        "{\"status\":\"ok\"}."
    );

    server.stop();
}

/// @brief it should quote at most MAX_BODY_EXCERPT_SIZE bytes of a mismatched value.
TEST(HTTPScanTask, ScanHealthCheckCapsTheMismatchedValue) {
    const std::string long_value(MAX_BODY_EXCERPT_SIZE * 2, 'a');
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = x::json::json(long_value).dump(),
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {
            {"health_check",
             {
                 {"method", "GET"},
                 {"path", "/health"},
                 {"response", {{"pointer", ""}, {"expected_value", "ok"}}},
             }},
        }
    );

    std::unordered_map<std::string, synnax::device::Device> devices;
    devices[dev.key] = dev;
    common::ScannerContext scan_ctx{.devices = &devices};

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    const auto result = ASSERT_NIL_P(scanner.scan(scan_ctx));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(
        result[0].status.value().description,
        "The value at '' is \"" + std::string(MAX_BODY_EXCERPT_SIZE - 1, 'a') +
            "..., but the health check expects \"ok\"."
    );

    server.stop();
}

TEST(HTTPScanTask, ScanHealthCheckValidationSuccess) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = R"({"status": "ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {
            {"health_check",
             {
                 {"method", "GET"},
                 {"path", "/health"},
                 {"response",
                  {
                      {"pointer", "/status"},
                      {"expected_value", "ok"},
                  }},
             }},
        }
    );

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(result[0].status.value().message, "Device connected");

    server.stop();
}

TEST(HTTPScanTask, ScanConsoleSavedHealthCheckWithNullExpectedValue) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = R"({"error": null})",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {
            {"max_concurrent_requests", 6},
            {"health_check",
             {
                 {"method", "GET"},
                 {"path", "/health"},
                 {"validate_response", true},
                 {"response",
                  {
                      {"pointer", "/error"},
                      {"expected_value_type", "null"},
                      {"expected_value", nullptr},
                  }},
             }},
        }
    );

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(result[0].status.value().message, "Device connected");

    server.stop();
}

TEST(HTTPScanTask, ScanNoDevices) {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    common::ScannerContext scan_ctx{.devices = nullptr};
    const auto result = ASSERT_NIL_P(scanner.scan(scan_ctx));
    EXPECT_TRUE(result.empty());
}

TEST(HTTPScanTask, ScanMultipleDevices) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {.method = Method::GET, .path = "/health", .response_body = "{}"}
            },
        }
    );
    ASSERT_NIL(server.start());

    auto healthy_dev = make_device(host_port_from_url(server.base_url()));
    auto bad_dev = make_device("127.0.0.1:1", {{"timeout_ms", 500}});

    std::unordered_map<std::string, synnax::device::Device> devices;
    devices[healthy_dev.key] = healthy_dev;
    devices[bad_dev.key] = bad_dev;
    common::ScannerContext scan_ctx{.devices = &devices};

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    const auto result = ASSERT_NIL_P(scanner.scan(scan_ctx));
    ASSERT_EQ(result.size(), 2);

    for (const auto &dev: result) {
        if (dev.key == healthy_dev.key) {
            EXPECT_EQ(dev.status.value().variant, synnax::status::VARIANT_SUCCESS);
        } else if (dev.key == bad_dev.key) {
            EXPECT_EQ(dev.status.value().variant, synnax::status::VARIANT_WARNING);
        } else {
            FAIL() << "Unexpected device key: " << dev.key;
        }
    }

    server.stop();
}

TEST(HTTPScanTask, ScanInvalidHealthCheck) {
    synnax::device::Device dev;
    dev.key = make_unique_channel_name("dev");
    dev.name = dev.key;
    dev.make = INTEGRATION_NAME;
    dev.location = "127.0.0.1:8080";
    dev.properties = x::json::json{
        {"timeout_ms", 1000},
        {"verify_ssl", false},
        {"secure", false},
        {"base_url", "http://127.0.0.1:8080"},
        {"health_check", x::json::json::object()},
    };

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(result[0].status.value().message, "Invalid device properties");
    EXPECT_FALSE(result[0].status.value().details.connected);
    EXPECT_NE(
        result[0].status.value().description.find("health_check"),
        std::string::npos
    );
}

TEST(HTTPScanTask, ScanInvalidDeviceProperties) {
    synnax::device::Device dev;
    dev.key = make_unique_channel_name("dev");
    dev.name = dev.key;
    dev.make = INTEGRATION_NAME;
    dev.properties = x::json::json{{"secure", false}};

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(result[0].status.value().message, "Invalid device properties");
    EXPECT_NE(result[0].status.value().description.find("base_url"), std::string::npos);
}

TEST(HTTPScanTask, ScanWithPOSTHealthCheck) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/ping",
                .response_body = R"({"alive": true})",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {
            {"health_check",
             {
                 {"method", "POST"},
                 {"path", "/ping"},
                 {"body", R"({"check": "heartbeat"})"},
                 {"response",
                  {
                      {"pointer", "/alive"},
                      {"expected_value", true},
                  }},
             }},
        }
    );

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_SUCCESS);

    auto received = server.received_requests();
    ASSERT_FALSE(received.empty());
    EXPECT_EQ(received[0].method, Method::POST);
    EXPECT_EQ(received[0].body, R"({"check": "heartbeat"})");

    server.stop();
}

TEST(HTTPScanTask, ScanHealthCheckNonJSONResponse) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = "not json",
                .content_type = "text/plain",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {
            {"health_check",
             {
                 {"method", "GET"},
                 {"path", "/health"},
                 {"response",
                  {
                      {"pointer", "/status"},
                      {"expected_value", "ok"},
                  }},
             }},
        }
    );

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(result[0].status.value().message, "Health check failed");
    const auto &description = result[0].status.value().description;
    EXPECT_TRUE(description.starts_with("The response body is not valid JSON: "));
    EXPECT_TRUE(description.ends_with('.'));

    server.stop();
}

TEST(HTTPScanTask, ScanHealthCheckMissingPointer) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = R"({"other": "value"})",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {
            {"health_check",
             {
                 {"method", "GET"},
                 {"path", "/health"},
                 {"response",
                  {
                      {"pointer", "/status"},
                      {"expected_value", "ok"},
                  }},
             }},
        }
    );

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(result[0].status.value().message, "Health check failed");
    EXPECT_EQ(
        result[0].status.value().description,
        "The response body has no value at '/status'."
    );

    server.stop();
}

/// @brief it should fail the health check when an array index in the pointer
/// overflows.
TEST(HTTPScanTask, ScanHealthCheckArrayIndexOverflow) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = R"({"items": [1]})",
            }},
        }
    );
    ASSERT_NIL(server.start());

    auto dev = make_device(
        host_port_from_url(server.base_url()),
        {
            {"health_check",
             {
                 {"method", "GET"},
                 {"path", "/health"},
                 {"response",
                  {
                      {"pointer", "/items/99999999999999999999"},
                      {"expected_value", "ok"},
                  }},
             }},
        }
    );

    const auto result = ASSERT_NIL_P(scan_once(dev));
    ASSERT_EQ(result.size(), 1);
    EXPECT_EQ(result[0].status.value().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(result[0].status.value().message, "Health check failed");
    EXPECT_EQ(
        result[0].status.value().description,
        "The response body has no value at '/items/99999999999999999999'."
    );

    server.stop();
}

TEST(HTTPScanTask, TestConnectionSuccess) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {.method = Method::GET, .path = "/health", .response_body = "{}"}
            },
        }
    );
    ASSERT_NIL(server.start());

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    synnax::task::Command cmd;
    cmd.type = TEST_CONNECTION_CMD_TYPE;
    cmd.key = "cmd-1";
    cmd.args = {
        {"connection",
         {
             {"base_url", server.base_url()},
             {"timeout_ms", 1000},
             {"verify_ssl", false},
         }},
        {"health_check",
         {
             {"method", "GET"},
             {"path", "/health"},
         }},
    };

    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_FALSE(ctx->statuses.empty());
    EXPECT_EQ(ctx->statuses.back().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(ctx->statuses.back().message, "Connected to server");

    server.stop();
}

TEST(HTTPScanTask, TestConnectionUnreachable) {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    synnax::task::Command cmd;
    cmd.type = TEST_CONNECTION_CMD_TYPE;
    cmd.key = "cmd-1";
    cmd.args = {
        {"connection",
         {
             {"base_url", "http://127.0.0.1:1"},
             {"timeout_ms", 500},
             {"verify_ssl", false},
         }},
        {"health_check",
         {
             {"method", "GET"},
             {"path", "/health"},
         }},
    };

    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_FALSE(ctx->statuses.empty());
    EXPECT_EQ(ctx->statuses.back().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->statuses.back().message, "Failed to connect to server");
    EXPECT_NE(
        ctx->statuses.back().description.find("Could not connect to server"),
        std::string::npos
    );
}

TEST(HTTPScanTask, TestConnectionValidationFailure) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = R"({"status": "bad"})",
            }},
        }
    );
    ASSERT_NIL(server.start());

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    synnax::task::Command cmd;
    cmd.type = TEST_CONNECTION_CMD_TYPE;
    cmd.key = "cmd-1";
    cmd.args = {
        {"connection",
         {
             {"base_url", server.base_url()},
             {"timeout_ms", 1000},
             {"verify_ssl", false},
         }},
        {"health_check",
         {
             {"method", "GET"},
             {"path", "/health"},
             {"response",
              {
                  {"pointer", "/status"},
                  {"expected_value", "ok"},
              }},
         }},
    };

    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_FALSE(ctx->statuses.empty());
    EXPECT_EQ(ctx->statuses.back().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->statuses.back().message, "Health check failed");
    EXPECT_EQ(
        ctx->statuses.back().description,
        "The value at '/status' is \"bad\", but the health check expects \"ok\"."
    );

    server.stop();
}

TEST(HTTPScanTask, TestConnectionNon2xxStatus) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .status_code = 503,
                .response_body = "Service Unavailable",
            }},
        }
    );
    ASSERT_NIL(server.start());

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    synnax::task::Command cmd;
    cmd.type = TEST_CONNECTION_CMD_TYPE;
    cmd.key = "cmd-1";
    cmd.args = {
        {"connection",
         {
             {"base_url", server.base_url()},
             {"timeout_ms", 1000},
             {"verify_ssl", false},
         }},
        {"health_check",
         {
             {"method", "GET"},
             {"path", "/health"},
         }},
    };

    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_FALSE(ctx->statuses.empty());
    EXPECT_EQ(ctx->statuses.back().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->statuses.back().message, "Health check failed");
    EXPECT_EQ(
        ctx->statuses.back().description,
        "The server responded with HTTP 503: Service Unavailable"
    );

    server.stop();
}

TEST(HTTPScanTask, ExecUnknownCommand) {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    synnax::task::Command cmd;
    cmd.type = "unknown_command";
    EXPECT_FALSE(scanner.exec(cmd, task, ctx));
}

TEST(HTTPScanTask, ScanExecutesHealthChecksInParallel) {
    // Each server has a 300ms delay. With 5 servers, serial execution would take
    // ~1500ms. Parallel execution should complete well under 1000ms.
    constexpr int NUM_SERVERS = 5;
    const auto DELAY = x::telem::MILLISECOND * 300;
    constexpr int MAX_PARALLEL_MS = 1000;

    std::vector<std::unique_ptr<testutil::Server>> servers;
    std::unordered_map<std::string, synnax::device::Device> devices;

    for (int i = 0; i < NUM_SERVERS; i++) {
        auto server = std::make_unique<testutil::Server>(testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/health",
                .response_body = "{}",
                .delay = DELAY,
            }},
        });
        ASSERT_NIL(server->start());
        auto dev = make_device(host_port_from_url(server->base_url()));
        devices[dev.key] = dev;
        servers.push_back(std::move(server));
    }

    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    common::ScannerContext scan_ctx{.devices = &devices};

    const auto start = x::telem::TimeStamp::now();
    const auto result = ASSERT_NIL_P(scanner.scan(scan_ctx));
    const auto elapsed = x::telem::TimeStamp::now() - start;

    ASSERT_EQ(result.size(), NUM_SERVERS);
    for (const auto &dev: result)
        EXPECT_EQ(dev.status.value().variant, synnax::status::VARIANT_SUCCESS);

    EXPECT_LT(elapsed, x::telem::MILLISECOND * MAX_PARALLEL_MS)
        << "Scan took " << elapsed.milliseconds()
        << "ms — requests are likely executing in series";

    for (auto &s: servers)
        s->stop();
}

TEST(HTTPScanTask, TestConnectionInvalidArgs) {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";

    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto processor = std::make_shared<Processor>();
    Scanner scanner(ctx, task, processor);

    synnax::task::Command cmd;
    cmd.type = TEST_CONNECTION_CMD_TYPE;
    cmd.key = "cmd-1";
    cmd.args = x::json::json::object();

    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    ASSERT_FALSE(ctx->statuses.empty());
    EXPECT_EQ(ctx->statuses.back().variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(ctx->statuses.back().message, "Failed to parse test command");
    EXPECT_NE(ctx->statuses.back().description.find("connection"), std::string::npos);
    EXPECT_NE(ctx->statuses.back().description.find("health_check"), std::string::npos);
}

namespace {
/// @brief runs a sample command with args on a new scanner, and returns its status.
synnax::task::Status
sample_once(const std::shared_ptr<task::MockContext> &ctx, const x::json::json &args) {
    synnax::task::Task task;
    task.key = x::uuid::create();
    task.rack = 1;
    task.name = "HTTP Scanner";
    Scanner scanner(ctx, task, std::make_shared<Processor>());
    synnax::task::Command cmd;
    cmd.type = SAMPLE_CMD_TYPE;
    cmd.key = "cmd-1";
    cmd.args = args;
    EXPECT_TRUE(scanner.exec(cmd, task, ctx));
    EXPECT_EQ(ctx->statuses.size(), 1);
    return ctx->statuses.back();
}

/// @brief returns the arguments of a sample of a GET of path on base_url.
x::json::json sample_args(const std::string &base_url, const std::string &path) {
    return {
        {"connection",
         {{"base_url", base_url}, {"timeout_ms", 1000}, {"verify_ssl", false}}},
        {"endpoint", {{"method", "GET"}, {"path", path}}},
    };
}
}

/// @brief it should answer a sample of a server it cannot reach with an error.
TEST(HTTPScanTask, SampleUnreachable) {
    const auto status = sample_once(
        std::make_shared<task::MockContext>(nullptr),
        sample_args("http://127.0.0.1:1", "/data")
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to connect to server");
    EXPECT_EQ(status.details.cmd, "cmd-1");
    EXPECT_FALSE(status.details.data.has_value());
}

/// @brief it should answer a sample that the server rejects with its status code and
/// the start of its body.
TEST(HTTPScanTask, SampleNon2xxStatus) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/data",
                .status_code = 503,
                .response_body = "Service Unavailable",
            }},
        }
    );
    ASSERT_NIL(server.start());
    const auto status = sample_once(
        std::make_shared<task::MockContext>(nullptr),
        sample_args(server.base_url(), "/data")
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Server rejected the request");
    EXPECT_EQ(
        status.description,
        "The server responded with HTTP 503: Service Unavailable"
    );
    server.stop();
}

/// @brief it should refuse to sample a response body larger than
/// SAMPLE_MAX_RESPONSE_SIZE.
TEST(HTTPScanTask, SampleResponseTooLarge) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/data",
                .response_body = std::string(SAMPLE_MAX_RESPONSE_SIZE + 1, 'a'),
            }},
        }
    );
    ASSERT_NIL(server.start());
    const auto status = sample_once(
        std::make_shared<task::MockContext>(nullptr),
        sample_args(server.base_url(), "/data")
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Response too large to sample");
    EXPECT_EQ(status.description, "The response body is larger than 1048576 bytes.");
    server.stop();
}

/// @brief it should refuse to sample with the max_response_size of the device when it
/// is smaller than SAMPLE_MAX_RESPONSE_SIZE.
TEST(HTTPScanTask, SampleResponseLargerThanDeviceMax) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::GET,
                .path = "/data",
                .response_body = std::string(2048, 'a'),
            }},
        }
    );
    ASSERT_NIL(server.start());
    auto args = sample_args(server.base_url(), "/data");
    args["connection"]["max_response_size"] = 1024;
    const auto status = sample_once(std::make_shared<task::MockContext>(nullptr), args);
    EXPECT_EQ(status.message, "Response too large to sample");
    EXPECT_EQ(status.description, "The response body is larger than 1024 bytes.");
    server.stop();
}

/// @brief it should refuse to sample an endpoint that a read task refuses.
TEST(HTTPScanTask, SampleInvalidEndpoint) {
    auto args = sample_args("http://127.0.0.1:1", "/data");
    args["endpoint"]["headers"] = {{{"name", "X-Key"}, {"value", ""}}};
    const auto status = sample_once(std::make_shared<task::MockContext>(nullptr), args);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to parse sample command");
    EXPECT_NE(status.description.find("headers"), std::string::npos);
}

/// @brief it should send a sample with the timeout of the device, or with
/// SAMPLE_MAX_TIMEOUT when the timeout of the device is longer.
TEST(HTTPScanTask, SampleRequestCapsTimeout) {
    auto args = sample_args("http://127.0.0.1:1", "/data");
    x::json::Parser short_parser(args);
    EXPECT_EQ(
        sample_request(SampleCommandArgs(short_parser)).timeout,
        x::telem::SECOND
    );
    args["connection"]["timeout_ms"] = 60000;
    x::json::Parser long_parser(args);
    EXPECT_EQ(
        sample_request(SampleCommandArgs(long_parser)).timeout,
        SAMPLE_MAX_TIMEOUT
    );
}

/// @brief it should answer a sample command whose arguments do not parse with an
/// error that names the bad fields.
TEST(HTTPScanTask, SampleInvalidArgs) {
    const auto status = sample_once(
        std::make_shared<task::MockContext>(nullptr),
        x::json::json::object()
    );
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to parse sample command");
    EXPECT_NE(status.description.find("connection"), std::string::npos);
}

}
