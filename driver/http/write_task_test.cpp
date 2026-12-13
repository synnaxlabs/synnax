// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <limits>
#include <map>
#include <memory>
#include <thread>
// Disable GCC 13 false positive warning in <regex> header
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wmaybe-uninitialized"
#endif
#include <regex>
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic pop
#endif
#
#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/payload/types.gen.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/http/device/device.h"
#include "driver/http/errors/errors.h"
#include "driver/http/testutil/server.h"
#include "driver/http/write_task.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::http {
using ::synnax::http::GeneratedWriteField;
using ::synnax::http::StaticWriteField;
using ::synnax::http::WriteEndpoint;

namespace {
/// @brief retries that never come due within a test.
const RetryConfig NO_RETRY{.initial_wait = 3600 * x::telem::SECOND};

/// @brief helper to build a WriteTaskSink from config and a mock server URL.
std::pair<std::unique_ptr<WriteTaskSink>, std::shared_ptr<Processor>> make_sink(
    WriteTaskConfig &cfg,
    const std::string &base_url,
    const RetryConfig &retry = NO_RETRY,
    const std::uint32_t timeout_ms = 1000
) {
    auto conn_json = x::json::json{
        {"base_url", base_url},
        {"timeout_ms", timeout_ms},
        {"verify_ssl", false},
    };
    auto conn_parser = x::json::Parser(conn_json);
    auto conn = device::ConnectionConfig(conn_parser);

    std::vector<Request> base_requests;
    base_requests.reserve(cfg.endpoints.size());
    for (const auto &ep: cfg.endpoints) {
        auto req_cfg = request_config(ep);
        req_cfg.request_content_type = "application/json";
        base_requests.push_back(device::build_request(conn, req_cfg));
    }

    auto processor = std::make_shared<Processor>();
    return {
        std::make_unique<WriteTaskSink>(
            WriteTaskConfig(cfg),
            processor,
            std::move(base_requests),
            retry
        ),
        std::move(processor),
    };
}

/// @brief helper to count requests matching a given path.
size_t count_requests_for_path(
    const std::vector<testutil::ReceivedRequest> &reqs,
    const std::string &path
) {
    size_t count = 0;
    for (const auto &r: reqs)
        if (r.path == path) count++;
    return count;
}

/// @brief config for one POST endpoint that writes channel 1 to /value as json_type.
WriteTaskConfig single_endpoint_cfg(const std::string &json_type) {
    WriteTaskConfig cfg;
    cfg.device = "test-device";
    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = json_type;
    ep.channel.channel = 1;
    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};
    cfg.cmd_names = {{1, "valve_cmd"}};
    return cfg;
}

/// @brief config for two POST endpoints that write channel 1 to path_a and channel 2
/// to path_b, each at /value as a number.
WriteTaskConfig two_endpoint_cfg(const std::string &path_a, const std::string &path_b) {
    auto cfg = single_endpoint_cfg("number");
    cfg.endpoints[0].path = path_a;
    auto ep = cfg.endpoints[0];
    ep.path = path_b;
    ep.channel.channel = 2;
    cfg.endpoints.push_back(ep);
    cfg.cmd_keys = {1, 2};
    cfg.cmd_names = {{1, "a_cmd"}, {2, "b_cmd"}};
    return cfg;
}

/// @returns the value of each request to path, in the order the server got them.
std::vector<double> values_for_path(
    const std::vector<testutil::ReceivedRequest> &reqs,
    const std::string &path
) {
    std::vector<double> values;
    for (const auto &r: reqs)
        if (r.path == path)
            values.push_back(x::json::json::parse(r.body)["value"].get<double>());
    return values;
}

/// @brief retries that end at the first retry that fails.
const RetryConfig SHORT_WINDOW{
    .initial_wait = x::telem::MILLISECOND,
    .max_wait = x::telem::MILLISECOND,
    .window = x::telem::MILLISECOND,
};

/// @brief asserts that the sink sends no request for invalid, warns with a
/// description that names the channel and value_text, then sends valid.
void assert_invalid_value_skipped(
    const std::string &json_type,
    const double invalid,
    const std::string &value_text,
    const double valid,
    const x::json::json &expected
) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg(json_type);
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame bad;
    bad.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector<double>{invalid})
    );
    ASSERT_NIL(sink->write(bad));
    const auto warning = sink->take_warning();
    EXPECT_EQ(warning.message, "Skipped invalid command");
    EXPECT_NE(warning.description.find("valve_cmd"), std::string::npos);
    EXPECT_NE(warning.description.find(value_text), std::string::npos);
    EXPECT_EQ(server.received_requests().size(), 0);

    x::telem::Frame good;
    good.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{valid}));
    ASSERT_NIL(sink->write(good));
    EXPECT_TRUE(sink->take_warning().empty());
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(x::json::json::parse(reqs[0].body)["value"], expected);
}
}

/// @brief it should fail to parse config when endpoints array is empty.
TEST(HTTPWriteTask, ParseConfigEmptyEndpoints) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints", x::json::json::array()},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(ctx, task), x::errors::VALIDATION);
}

/// @brief it should fail to parse config when all endpoints are disabled.
TEST(HTTPWriteTask, ParseConfigAllEndpointsDisabled) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"disabled", true},
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(ctx, task), x::errors::VALIDATION);
}

/// @brief it should fail when duplicate pointers exist across fields.
TEST(HTTPWriteTask, ParseConfigDuplicatePointers) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
             {"fields",
              {{
                  {"type", "static"},
                  {"pointer", "/value"},
                  {"json_type", "number"},
                  {"value", 42},
              }}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(ctx, task), x::errors::VALIDATION);
}

/// @brief it should fail when a field pointer sits inside the channel pointer.
TEST(HTTPWriteTask, ParseConfigNestedPointers) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
             {"fields",
              {{
                  {"type", "static"},
                  {"pointer", "/value/unit"},
                  {"json_type", "string"},
                  {"value", "psi"},
              }}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(ctx, task), x::errors::VALIDATION);
}

/// @brief it should fail when bare primitive has additional fields.
TEST(HTTPWriteTask, ParseConfigBarePrimitiveWithAdditionalFields) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel", {{"pointer", ""}, {"json_type", "number"}, {"channel", 1}}},
             {"fields",
              {{
                  {"type", "static"},
                  {"pointer", "/extra"},
                  {"json_type", "number"},
                  {"value", 42},
              }}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(ctx, task), x::errors::VALIDATION);
}

/// @brief it should fail when a static field has an empty pointer.
TEST(HTTPWriteTask, ParseConfigStaticFieldEmptyPointer) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
             {"fields",
              {{
                  {"type", "static"},
                  {"pointer", ""},
                  {"json_type", "number"},
                  {"value", 42},
              }}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(ctx, task), x::errors::VALIDATION);
}

/// @brief it should fail when a generated field has an empty pointer.
TEST(HTTPWriteTask, ParseConfigGeneratedFieldEmptyPointer) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
             {"fields",
              {{
                  {"type", "generated"},
                  {"pointer", ""},
                  {"generator", "uuid"},
              }}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(ctx, task), x::errors::VALIDATION);
}

/// @brief it should fail when a header entry is missing the name field.
TEST(HTTPWriteTask, ParseConfigHeaderMissingNameErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
             {"headers", {{{"value", "abc"}}}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto [_1, err1] = WriteTaskConfig::parse(ctx, task);
    ASSERT_TRUE(err1.matches(x::errors::VALIDATION));
    EXPECT_NE(err1.data.find("name"), std::string::npos);
}

/// @brief it should fail when duplicate header names exist.
TEST(HTTPWriteTask, ParseConfigDuplicateHeaderErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
             {"headers",
              {
                  {{"name", "X-Key"}, {"value", "a"}},
                  {{"name", "X-Key"}, {"value", "b"}},
              }},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto [_2, err2] = WriteTaskConfig::parse(ctx, task);
    ASSERT_TRUE(err2.matches(x::errors::VALIDATION));
    EXPECT_NE(err2.data.find("duplicate header"), std::string::npos);
}

/// @brief a header entry may omit the value field; it defaults to an empty string.
TEST(HTTPWriteTask, ParseConfigHeaderMissingValueDefaultsEmpty) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto cmd_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("cmd"),
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(cmd_ch));
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"},
               {"json_type", "number"},
               {"channel", cmd_ch.key}}},
             {"headers", {{{"name", "X-Key"}}}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(client);
    auto cfg = ASSERT_NIL_P(WriteTaskConfig::parse(ctx, task));
    ASSERT_EQ(cfg.endpoints[0].headers.size(), 1);
    EXPECT_EQ(cfg.endpoints[0].headers.at(0).name, "X-Key");
    EXPECT_EQ(cfg.endpoints[0].headers.at(0).value, "");
}

/// @brief it should accept a timestamp channel that has no time_format.
TEST(HTTPWriteTask, ParseConfigTimestampChannelWithoutTimeFormat) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto cmd_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("cmd"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(cmd_ch));
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"},
               {"json_type", "string"},
               {"channel", cmd_ch.key}}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(client);
    auto cfg = ASSERT_NIL_P(WriteTaskConfig::parse(ctx, task));
    EXPECT_FALSE(cfg.endpoints[0].channel.time_format.has_value());
}

/// @brief it should fail when a query_params entry is missing the parameter field.
TEST(HTTPWriteTask, ParseConfigQueryParamMissingParameterErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
             {"query_params", {{{"value", "10"}}}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto [_4, err4] = WriteTaskConfig::parse(ctx, task);
    ASSERT_TRUE(err4.matches(x::errors::VALIDATION));
    EXPECT_NE(err4.data.find("parameter"), std::string::npos);
}

/// @brief it should fail when a static field is missing the value field.
TEST(HTTPWriteTask, ParseConfigStaticFieldMissingValueErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
             {"fields", {{{"type", "static"}, {"pointer", "/extra"}}}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto [_, err] = WriteTaskConfig::parse(ctx, task);
    ASSERT_TRUE(err.matches(x::errors::VALIDATION));
    EXPECT_NE(err.data.find("value"), std::string::npos);
}

/// @brief a query_params entry may omit the value field; it defaults to an empty
/// string.
TEST(HTTPWriteTask, ParseConfigQueryParamMissingValueDefaultsEmpty) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto cmd_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("cmd"),
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(cmd_ch));
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"},
               {"json_type", "number"},
               {"channel", cmd_ch.key}}},
             {"query_params", {{{"parameter", "limit"}}}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(client);
    auto cfg = ASSERT_NIL_P(WriteTaskConfig::parse(ctx, task));
    ASSERT_EQ(cfg.endpoints[0].query_params.size(), 1);
    EXPECT_EQ(cfg.endpoints[0].query_params.at(0).parameter, "limit");
    EXPECT_EQ(cfg.endpoints[0].query_params.at(0).value, "");
}

/// @brief it should fail when duplicate query parameter names exist.
TEST(HTTPWriteTask, ParseConfigDuplicateQueryParamErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"}, {"json_type", "number"}, {"channel", 1}}},
             {"query_params",
              {
                  {{"parameter", "key"}, {"value", "a"}},
                  {{"parameter", "key"}, {"value", "b"}},
              }},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    auto [_6, err6] = WriteTaskConfig::parse(ctx, task);
    ASSERT_TRUE(err6.matches(x::errors::VALIDATION));
    EXPECT_NE(err6.data.find("duplicate query parameter"), std::string::npos);
}

/// @brief it should POST a numeric channel value to the server.
TEST(HTTPWriteTask, POSTNumericValue) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.5}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].method, Method::POST);

    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["value"].get<double>(), 42.5, 0.001);
}

/// @brief it should PUT a string channel value to the server.
TEST(HTTPWriteTask, PUTStringValue) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::PUT,
                .path = "/api/setpoint",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "PUT";
    ep.path = "/api/setpoint";
    ep.channel.pointer = "/state";
    ep.channel.json_type = "string";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::string("ON")));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_EQ(body["state"].get<std::string>(), "ON");
}

/// @brief it should send a bare primitive body when channel pointer is root.
TEST(HTTPWriteTask, BarePrimitiveBody) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::PUT,
                .path = "/api/setpoint",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "PUT";
    ep.path = "/api/setpoint";
    ep.channel.pointer = "";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{99.0}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, "99.0");
}

/// @brief it should include static fields in the request body.
TEST(HTTPWriteTask, StaticFields) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;
    StaticWriteField device_field;
    device_field.pointer = "/device_id";
    device_field.value = "sensor-01";
    ep.fields = {device_field};

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["value"].get<double>(), 10.0, 0.001);
    EXPECT_EQ(body["device_id"].get<std::string>(), "sensor-01");
}

/// @brief it should include a generated UUID field.
TEST(HTTPWriteTask, GeneratedUUIDField) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;
    GeneratedWriteField request_id_field;
    request_id_field.pointer = "/request_id";
    request_id_field.generator = "uuid";
    ep.fields = {request_id_field};

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{5.0}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_TRUE(body.contains("request_id"));
    // Validate UUID v4 format.
    std::regex uuid_re("[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}");
    EXPECT_TRUE(std::regex_match(body["request_id"].get<std::string>(), uuid_re));
}

/// @brief it should return an error on 4xx responses.
TEST(HTTPWriteTask, Error4xxResponse) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 400,
                .response_body = R"({"error":"bad request"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.0}));

    auto err = sink->write(frame);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
}

/// @brief it should hold a command that gets a 5xx response for a retry.
TEST(HTTPWriteTask, Error5xxResponse) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 500,
                .response_body = R"({"error":"internal error"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.0}));

    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief it should fire multiple endpoints independently.
TEST(HTTPWriteTask, MultipleEndpointsFireIndependently) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/temp",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                },
                {
                    .method = Method::PUT,
                    .path = "/api/pressure",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep1;
    ep1.method = "POST";
    ep1.path = "/api/temp";
    ep1.channel.pointer = "/value";
    ep1.channel.json_type = "number";
    ep1.channel.channel = 1;

    WriteEndpoint ep2;
    ep2.method = "PUT";
    ep2.path = "/api/pressure";
    ep2.channel.pointer = "/value";
    ep2.channel.json_type = "number";
    ep2.channel.channel = 2;

    cfg.endpoints = {ep1, ep2};
    cfg.cmd_keys = {1, 2};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    // Send command to only the first endpoint.
    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{25.0}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].path, "/api/temp");
}

/// @brief it should send requests to multiple endpoints in parallel when a single
/// frame contains commands for all of them.
TEST(HTTPWriteTask, ParallelMultipleEndpoints) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/temp",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                    .delay = 100 * x::telem::MILLISECOND,
                },
                {
                    .method = Method::POST,
                    .path = "/api/pressure",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                    .delay = 100 * x::telem::MILLISECOND,
                },
                {
                    .method = Method::POST,
                    .path = "/api/humidity",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                    .delay = 100 * x::telem::MILLISECOND,
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep1;
    ep1.method = "POST";
    ep1.path = "/api/temp";
    ep1.channel.pointer = "/value";
    ep1.channel.json_type = "number";
    ep1.channel.channel = 1;

    WriteEndpoint ep2;
    ep2.method = "POST";
    ep2.path = "/api/pressure";
    ep2.channel.pointer = "/value";
    ep2.channel.json_type = "number";
    ep2.channel.channel = 2;

    WriteEndpoint ep3;
    ep3.method = "POST";
    ep3.path = "/api/humidity";
    ep3.channel.pointer = "/value";
    ep3.channel.json_type = "number";
    ep3.channel.channel = 3;

    cfg.endpoints = {ep1, ep2, ep3};
    cfg.cmd_keys = {1, 2, 3};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{25.0}));
    frame.emplace(
        synnax::channel::Key(2),
        x::telem::Series(std::vector<double>{101.3})
    );
    frame.emplace(synnax::channel::Key(3), x::telem::Series(std::vector<double>{60.0}));

    // Each endpoint has a 100ms delay. If serial, total >= 300ms. If parallel, ~100ms.
    const auto before = std::chrono::steady_clock::now();
    ASSERT_NIL(sink->write(frame));
    const auto elapsed_ms = std::chrono::duration_cast<std::chrono::milliseconds>(
                                std::chrono::steady_clock::now() - before
    )
                                .count();

    // Parallel execution should complete well under 300ms.
    EXPECT_LT(elapsed_ms, 250);

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 3);

    // Verify all three endpoint bodies arrived with the correct values.
    std::map<std::string, double> path_values;
    for (const auto &r: reqs) {
        auto body = x::json::json::parse(r.body);
        path_values[r.path] = body["value"].get<double>();
    }
    EXPECT_NEAR(path_values["/api/temp"], 25.0, 0.001);
    EXPECT_NEAR(path_values["/api/pressure"], 101.3, 0.001);
    EXPECT_NEAR(path_values["/api/humidity"], 60.0, 0.001);
}

/// @brief when one endpoint in a parallel batch returns an error, the write should
/// still return that error with the failing endpoint's details.
TEST(HTTPWriteTask, ParallelBatchPartialFailure) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/good",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                },
                {
                    .method = Method::POST,
                    .path = "/api/bad",
                    .status_code = 500,
                    .response_body = R"({"error":"internal"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep1;
    ep1.method = "POST";
    ep1.path = "/api/good";
    ep1.channel.pointer = "/value";
    ep1.channel.json_type = "number";
    ep1.channel.channel = 1;

    WriteEndpoint ep2;
    ep2.method = "POST";
    ep2.path = "/api/bad";
    ep2.channel.pointer = "/value";
    ep2.channel.json_type = "number";
    ep2.channel.channel = 2;

    cfg.endpoints = {ep1, ep2};
    cfg.cmd_keys = {1, 2};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    ASSERT_NIL(sink->write(frame));
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Retrying command");
    EXPECT_NE(held.description.find("/api/bad"), std::string::npos)
        << "Expected failing endpoint path in warning. Got: " << held.description;

    // The good endpoint succeeds on round 1 (progress), so the bad endpoint is retried.
    // Round 2 has only the bad endpoint which fails again (no progress), so the retry
    // stops. Total: good=1, bad=2.
    auto reqs = server.received_requests();
    EXPECT_EQ(count_requests_for_path(reqs, "/api/good"), 1);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/bad"), 2);
}

/// @brief when multiple endpoints in a parallel batch return errors, the combined
/// error should contain details from all failing endpoints.
TEST(HTTPWriteTask, ParallelBatchAllFailures) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/client-err",
                    .status_code = 400,
                    .response_body = R"({"error":"bad request"})",
                },
                {
                    .method = Method::POST,
                    .path = "/api/server-err",
                    .status_code = 500,
                    .response_body = R"({"error":"internal"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep1;
    ep1.method = "POST";
    ep1.path = "/api/client-err";
    ep1.channel.pointer = "/value";
    ep1.channel.json_type = "number";
    ep1.channel.channel = 1;

    WriteEndpoint ep2;
    ep2.method = "POST";
    ep2.path = "/api/server-err";
    ep2.channel.pointer = "/value";
    ep2.channel.json_type = "number";
    ep2.channel.channel = 2;

    cfg.endpoints = {ep1, ep2};
    cfg.cmd_keys = {1, 2};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    auto err = sink->write(frame);
    // The critical error (400) is the first error type encountered.
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
    EXPECT_NE(err.data.find("/api/client-err"), std::string::npos)
        << "Expected critical endpoint in error. Got: " << err.data;
    EXPECT_NE(err.data.find("/api/server-err"), std::string::npos)
        << "Expected temporary endpoint in error. Got: " << err.data;

    // The critical error on client-err counts as progress, so server-err is retried
    // once. Round 2: server-err fails again (no progress), retry stops.
    auto reqs = server.received_requests();
    EXPECT_EQ(count_requests_for_path(reqs, "/api/client-err"), 1);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/server-err"), 2);
}

/// @brief it should use only the last sample value when a series has multiple
/// samples (last write wins).
TEST(HTTPWriteTask, LastWriteWins) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector<double>{1.0, 2.0, 3.0, 4.0, 5.0})
    );

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["value"].get<double>(), 5.0, 0.001);
}

/// @brief it should handle sequential writes correctly.
TEST(HTTPWriteTask, SequentialSends) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    for (int i = 1; i <= 5; i++) {
        x::telem::Frame frame;
        frame.emplace(
            synnax::channel::Key(1),
            x::telem::Series(std::vector<double>{static_cast<double>(i * 10)})
        );
        ASSERT_NIL(sink->write(frame));
    }

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 5);
    for (int i = 0; i < 5; i++) {
        auto body = x::json::json::parse(reqs[i].body);
        EXPECT_NEAR(body["value"].get<double>(), (i + 1) * 10.0, 0.001);
    }
}

/// @brief it should recover from a temporary error and continue writing.
TEST(HTTPWriteTask, RecoverFromError) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    // First write should succeed.
    x::telem::Frame frame1;
    frame1.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector<double>{10.0})
    );
    ASSERT_NIL(sink->write(frame1));

    // Stop the server to simulate an unreachable error.
    server.stop();

    x::telem::Frame frame2;
    frame2.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector<double>{20.0})
    );
    ASSERT_NIL(sink->write(frame2));

    // Restart the same server on the same port and verify recovery.
    server.clear_requests();
    ASSERT_NIL(server.start());

    x::telem::Frame frame3;
    frame3.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector<double>{30.0})
    );
    ASSERT_NIL(sink->write(frame3));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["value"].get<double>(), 30.0, 0.001);
}

/// @brief it should warn when a string value cannot be converted to a JSON number.
TEST(HTTPWriteTask, BadConversionStringToNumber) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};
    cfg.cmd_names = {{1, "cmd"}};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::string("not a number"))
    );

    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->take_warning().message, "Skipped invalid command");

    // No request should have been sent.
    EXPECT_EQ(server.received_requests().size(), 0);
}

/// @brief it should not send NaN to a JSON number field.
TEST(HTTPWriteTask, NaNToNumberNotSent) {
    assert_invalid_value_skipped(
        "number",
        std::numeric_limits<double>::quiet_NaN(),
        "NaN",
        1.5,
        1.5
    );
}

/// @brief it should not send positive infinity to a JSON number field.
TEST(HTTPWriteTask, InfinityToNumberNotSent) {
    assert_invalid_value_skipped(
        "number",
        std::numeric_limits<double>::infinity(),
        "Infinity",
        1.5,
        1.5
    );
}

/// @brief it should not send negative infinity to a JSON number field.
TEST(HTTPWriteTask, NegativeInfinityToNumberNotSent) {
    assert_invalid_value_skipped(
        "number",
        -std::numeric_limits<double>::infinity(),
        "-Infinity",
        1.5,
        1.5
    );
}

/// @brief it should not send NaN to a JSON boolean field.
TEST(HTTPWriteTask, NaNToBooleanNotSent) {
    assert_invalid_value_skipped(
        "boolean",
        std::numeric_limits<double>::quiet_NaN(),
        "NaN",
        1,
        true
    );
}

/// @brief it should send the other endpoints in a frame when one value is NaN.
TEST(HTTPWriteTask, NaNSkipsOnlyItsEndpoint) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/other",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto other = cfg.endpoints[0];
    other.path = "/api/other";
    other.channel.channel = 2;
    cfg.endpoints.push_back(other);
    cfg.cmd_keys.push_back(2);
    cfg.cmd_names[2] = "other_cmd";
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector{std::numeric_limits<double>::quiet_NaN()})
    );
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector{2.5}));
    ASSERT_NIL(sink->write(frame));
    EXPECT_NE(sink->take_warning().description.find("valve_cmd"), std::string::npos);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].path, "/api/other");
}

/// @brief it should report a NaN command as a task warning and keep running.
TEST(HTTPWriteTask, NaNReportsWarningAndKeepsRunning) {
    x::breaker::Breaker cancel;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame bad;
    bad.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector{std::numeric_limits<double>::quiet_NaN()})
    );
    reads->push_back(std::move(bad));
    x::telem::Frame good;
    good.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{3.5}));
    reads->push_back(std::move(good));

    synnax::task::Task task;
    task.key = x::uuid::create();
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    // A breaker wait would outlast the timeout below, so the test fails if the skipped
    // command engages the breaker.
    common::WriteTask write_task(
        task,
        ctx,
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));

    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return server.received_requests().size(); },
        size_t(1),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(x::json::json::parse(server.received_requests()[0].body)["value"], 3.5);
    const auto statuses = ctx->snapshot();
    const auto warning = std::ranges::find_if(statuses, [](const auto &s) {
        return s.variant == synnax::status::VARIANT_WARNING;
    });
    ASSERT_NE(warning, statuses.end());
    EXPECT_EQ(warning->message, "Skipped invalid command");
    EXPECT_NE(warning->description.find("valve_cmd"), std::string::npos);
    EXPECT_NE(warning->description.find("NaN"), std::string::npos);
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] {
            const auto statuses = ctx->snapshot();
            return statuses.empty() ? "" : statuses.back().message;
        },
        std::string("Task running"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    EXPECT_TRUE(ctx->snapshot().back().details.running);
    ASSERT_TRUE(write_task.stop("stop", true));
}

/// @brief it should PATCH with a boolean channel value.
TEST(HTTPWriteTask, PATCHBooleanValue) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::PATCH,
                .path = "/api/config",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "PATCH";
    ep.path = "/api/config";
    ep.channel.pointer = "/enabled";
    ep.channel.json_type = "boolean";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<uint8_t>{1}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_EQ(body["enabled"].get<bool>(), true);
}

/// @brief it should format a TIMESTAMP channel value as ISO 8601 when time_format
/// is unset.
TEST(HTTPWriteTask, TimeFormatDefaultsToISO8601) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/timestamp";
    ep.channel.json_type = "string";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    const auto ts = x::telem::TimeStamp(1736899200000000000LL);
    x::telem::Frame frame;
    frame.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector<x::telem::TimeStamp>{ts})
    );

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_EQ(body["timestamp"].get<std::string>(), ts.iso8601());
}

/// @brief it should format a TIMESTAMP channel value as unix seconds when
/// time_format is set.
TEST(HTTPWriteTask, TimeFormatUnixSeconds) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/ts";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;
    ep.channel.time_format = "unix_sec";

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(
        synnax::channel::Key(1),
        x::telem::Series(
            std::vector<x::telem::TimeStamp>{x::telem::TimeStamp(1736899200000000000LL)}
        )
    );

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["ts"].get<double>(), 1736899200.0, 1.0);
}

/// @brief it should include a generated timestamp field formatted as ISO8601.
TEST(HTTPWriteTask, GeneratedTimestampField) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;
    GeneratedWriteField created_at_field;
    created_at_field.pointer = "/created_at";
    created_at_field.generator = "timestamp";
    created_at_field.time_format = "iso8601";
    ep.fields = {created_at_field};

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{7.5}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["value"].get<double>(), 7.5, 0.001);
    ASSERT_TRUE(body.contains("created_at"));
    // ISO8601 timestamps contain 'T' and have at least 19 chars (YYYY-MM-DDTHH:MM:SS).
    const auto ts_str = body["created_at"].get<std::string>();
    EXPECT_GE(ts_str.size(), 19);
    EXPECT_NE(ts_str.find('T'), std::string::npos);
}

/// @brief it should construct deeply nested JSON bodies from pointers correctly.
TEST(HTTPWriteTask, DeeplyNestedPointer) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/data",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/data";
    ep.channel.pointer = "/payload/sensors/temperature/reading";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;
    StaticWriteField unit_field;
    unit_field.pointer = "/payload/sensors/temperature/unit";
    unit_field.value = "celsius";
    StaticWriteField source_field;
    source_field.pointer = "/metadata/source";
    source_field.value = "driver";
    ep.fields = {unit_field, source_field};

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{23.5}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);

    // Verify the deeply nested structure was constructed correctly.
    EXPECT_NEAR(
        body["payload"]["sensors"]["temperature"]["reading"].get<double>(),
        23.5,
        0.001
    );
    EXPECT_EQ(
        body["payload"]["sensors"]["temperature"]["unit"].get<std::string>(),
        "celsius"
    );
    EXPECT_EQ(body["metadata"]["source"].get<std::string>(), "driver");
}

/// @brief it should map a numeric channel value to a string label via enum_values.
TEST(HTTPWriteTask, EnumMappingNumericToString) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/state";
    ep.channel.json_type = "string";
    ep.channel.channel = 1;
    ep.channel.enum_values = std::vector<::x::payload::EnumEntry>{
        {"ON", 1.0},
        {"OFF", 0.0},
    };

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{1.0}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_EQ(body["state"].get<std::string>(), "ON");
}

/// @brief when the channel value doesn't match any enum entry, the normal conversion
/// should be used as a fallback.
TEST(HTTPWriteTask, EnumMappingUnmatchedFallsThrough) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.channel.pointer = "/state";
    ep.channel.json_type = "string";
    ep.channel.channel = 1;
    ep.channel.enum_values = std::vector<::x::payload::EnumEntry>{
        {"ON", 1.0},
        {"OFF", 0.0},
    };

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{99.0}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    // Unmatched — falls through to normal string conversion of the double.
    EXPECT_EQ(body["state"].get<std::string>(), "99");
}

/// @brief it should fail to parse config when enum_values contains duplicate values.
TEST(HTTPWriteTask, ParseConfigEnumDuplicateValue) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"},
               {"json_type", "string"},
               {"channel", 1},
               {"enum_values",
                {{{"value", 1}, {"label", "ON"}}, {{"value", 1}, {"label", "YES"}}}}}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(ctx, task), x::errors::VALIDATION);
}

/// @brief it should fail to parse config when enum_values is set with a non-string
/// json_type.
TEST(HTTPWriteTask, ParseConfigEnumWithNonStringType) {
    synnax::task::Task task;
    task.config = {
        {"device", "dev-001"},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"channel",
              {{"pointer", "/value"},
               {"json_type", "number"},
               {"channel", 1},
               {"enum_values",
                {{{"value", 1}, {"label", "ON"}}, {{"value", 0}, {"label", "OFF"}}}}}},
         }}},
    };
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(ctx, task), x::errors::VALIDATION);
}

/// @brief it should skip disabled endpoints and only send to enabled ones.
TEST(HTTPWriteTask, DisabledEndpointSkipped) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/active",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                },
                {
                    .method = Method::POST,
                    .path = "/api/inactive",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep1;
    ep1.disabled = false;
    ep1.method = "POST";
    ep1.path = "/api/active";
    ep1.channel.pointer = "/value";
    ep1.channel.json_type = "number";
    ep1.channel.channel = 1;

    WriteEndpoint ep2;
    ep2.disabled = true;
    ep2.method = "POST";
    ep2.path = "/api/inactive";
    ep2.channel.pointer = "/value";
    ep2.channel.json_type = "number";
    ep2.channel.channel = 2;

    cfg.endpoints = {ep1, ep2};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    // Send commands for both channels.
    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    ASSERT_NIL(sink->write(frame));

    // Only the enabled endpoint should have received a request.
    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].path, "/api/active");
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["value"].get<double>(), 10.0, 0.001);
}

/// @brief it should include per-endpoint headers in the HTTP request.
TEST(HTTPWriteTask, EndpointHeaders) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.headers = std::vector<::synnax::http::Header>{{"X-Custom", "test-val"}};
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.5}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto hdr = reqs[0].headers.find("X-Custom");
    ASSERT_NE(hdr, reqs[0].headers.end());
    EXPECT_EQ(hdr->second, "test-val");
}

/// @brief it should include per-endpoint query parameters in the HTTP request URL.
TEST(HTTPWriteTask, EndpointQueryParams) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 200,
                .response_body = R"({"status":"ok"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep;
    ep.method = "POST";
    ep.path = "/api/control";
    ep.query_params = std::vector<::synnax::http::QueryParam>{
        {"key", "abc"},
        {"verbose", "true"}
    };
    ep.channel.pointer = "/value";
    ep.channel.json_type = "number";
    ep.channel.channel = 1;

    cfg.endpoints = {ep};
    cfg.cmd_keys = {1};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.5}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto key_param = reqs[0].query_params.find("key");
    ASSERT_NE(key_param, reqs[0].query_params.end());
    EXPECT_EQ(key_param->second, "abc");
    auto verbose_param = reqs[0].query_params.find("verbose");
    ASSERT_NE(verbose_param, reqs[0].query_params.end());
    EXPECT_EQ(verbose_param->second, "true");
}

/// @brief when one endpoint always succeeds and another fails then succeeds, only the
/// failing endpoint should be retried.
TEST(HTTPWriteTask, PartialSuccessRetryOnly) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/good",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                },
                {
                    .method = Method::POST,
                    .path = "/api/flaky",
                    .status_code = 500,
                    .response_body = R"({"error":"internal"})",
                    .remaining_failures = 1,
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep1;
    ep1.method = "POST";
    ep1.path = "/api/good";
    ep1.channel.pointer = "/value";
    ep1.channel.json_type = "number";
    ep1.channel.channel = 1;

    WriteEndpoint ep2;
    ep2.method = "POST";
    ep2.path = "/api/flaky";
    ep2.channel.pointer = "/value";
    ep2.channel.json_type = "number";
    ep2.channel.channel = 2;

    cfg.endpoints = {ep1, ep2};
    cfg.cmd_keys = {1, 2};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    EXPECT_EQ(count_requests_for_path(reqs, "/api/good"), 1);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/flaky"), 2);
}

/// @brief when all endpoints fail with temporary errors and no progress is made, the
/// write should send each request once before its retry is due.
TEST(HTTPWriteTask, NoProgressStopsRetry) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/a",
                    .status_code = 500,
                    .response_body = R"({"error":"internal"})",
                },
                {
                    .method = Method::POST,
                    .path = "/api/b",
                    .status_code = 500,
                    .response_body = R"({"error":"internal"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep1;
    ep1.method = "POST";
    ep1.path = "/api/a";
    ep1.channel.pointer = "/value";
    ep1.channel.json_type = "number";
    ep1.channel.channel = 1;

    WriteEndpoint ep2;
    ep2.method = "POST";
    ep2.path = "/api/b";
    ep2.channel.pointer = "/value";
    ep2.channel.json_type = "number";
    ep2.channel.channel = 2;

    cfg.endpoints = {ep1, ep2};
    cfg.cmd_keys = {1, 2};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    EXPECT_EQ(reqs.size(), 2);
}

/// @brief progress-driven retry across multiple rounds: C always succeeds, A fails
/// once, B fails twice. Each round makes progress until all resolve.
TEST(HTTPWriteTask, ProgressDrivenMultipleRounds) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/a",
                    .status_code = 500,
                    .response_body = R"({"error":"internal"})",
                    .remaining_failures = 1,
                },
                {
                    .method = Method::POST,
                    .path = "/api/b",
                    .status_code = 500,
                    .response_body = R"({"error":"internal"})",
                    .remaining_failures = 2,
                },
                {
                    .method = Method::POST,
                    .path = "/api/c",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep_a;
    ep_a.method = "POST";
    ep_a.path = "/api/a";
    ep_a.channel.pointer = "/value";
    ep_a.channel.json_type = "number";
    ep_a.channel.channel = 1;

    WriteEndpoint ep_b;
    ep_b.method = "POST";
    ep_b.path = "/api/b";
    ep_b.channel.pointer = "/value";
    ep_b.channel.json_type = "number";
    ep_b.channel.channel = 2;

    WriteEndpoint ep_c;
    ep_c.method = "POST";
    ep_c.path = "/api/c";
    ep_c.channel.pointer = "/value";
    ep_c.channel.json_type = "number";
    ep_c.channel.channel = 3;

    cfg.endpoints = {ep_a, ep_b, ep_c};
    cfg.cmd_keys = {1, 2, 3};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));
    frame.emplace(synnax::channel::Key(3), x::telem::Series(std::vector<double>{30.0}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    EXPECT_EQ(count_requests_for_path(reqs, "/api/a"), 2);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/b"), 3);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/c"), 1);
}

/// @brief a critical error (400) on one endpoint should not prevent temporary failures
/// on other endpoints from being retried.
TEST(HTTPWriteTask, CriticalErrorDoesNotPreventTemporaryRetry) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/critical",
                    .status_code = 400,
                    .response_body = R"({"error":"bad request"})",
                },
                {
                    .method = Method::POST,
                    .path = "/api/flaky",
                    .status_code = 500,
                    .response_body = R"({"error":"internal"})",
                    .remaining_failures = 1,
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep1;
    ep1.method = "POST";
    ep1.path = "/api/critical";
    ep1.channel.pointer = "/value";
    ep1.channel.json_type = "number";
    ep1.channel.channel = 1;

    WriteEndpoint ep2;
    ep2.method = "POST";
    ep2.path = "/api/flaky";
    ep2.channel.pointer = "/value";
    ep2.channel.json_type = "number";
    ep2.channel.channel = 2;

    cfg.endpoints = {ep1, ep2};
    cfg.cmd_keys = {1, 2};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    auto err = sink->write(frame);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
    EXPECT_NE(err.data.find("/api/critical"), std::string::npos);

    auto reqs = server.received_requests();
    EXPECT_EQ(count_requests_for_path(reqs, "/api/critical"), 1);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/flaky"), 2);
}

/// @brief when all endpoints return critical errors, no retry should occur.
TEST(HTTPWriteTask, AllCriticalNoRetry) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/a",
                    .status_code = 400,
                    .response_body = R"({"error":"bad request"})",
                },
                {
                    .method = Method::POST,
                    .path = "/api/b",
                    .status_code = 404,
                    .response_body = R"({"error":"not found"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    WriteTaskConfig cfg;
    cfg.device = "test-device";
    cfg.auto_start = false;

    WriteEndpoint ep1;
    ep1.method = "POST";
    ep1.path = "/api/a";
    ep1.channel.pointer = "/value";
    ep1.channel.json_type = "number";
    ep1.channel.channel = 1;

    WriteEndpoint ep2;
    ep2.method = "POST";
    ep2.path = "/api/b";
    ep2.channel.pointer = "/value";
    ep2.channel.json_type = "number";
    ep2.channel.channel = 2;

    cfg.endpoints = {ep1, ep2};
    cfg.cmd_keys = {1, 2};

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    auto err = sink->write(frame);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);

    auto reqs = server.received_requests();
    EXPECT_EQ(reqs.size(), 2);
}

/// @brief it should send a command again after a 503, until the endpoint accepts it.
TEST(HTTPWriteTask, RetriesCommandAfterTemporaryFailure) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .response_body = R"({"error":"busy"})",
                .remaining_failures = 2,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{
            .initial_wait = x::telem::MILLISECOND,
            .max_wait = x::telem::MILLISECOND,
        }
    );

    // One command and no later ones, as an Arc sends when a stage starts.
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    reads->push_back(std::move(frame));

    x::breaker::Breaker cancel;
    synnax::task::Task task;
    task.key = x::uuid::create();
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    // A breaker wait would outlast the timeouts below, so the test fails if the
    // failed command engages the breaker.
    common::WriteTask write_task(
        task,
        ctx,
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop_task([&] { write_task.stop("stop", true); });

    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return server.received_requests().size(); },
        size_t(3),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto reqs = server.received_requests();
    for (const auto &r: reqs)
        EXPECT_EQ(x::json::json::parse(r.body)["value"], 1.0);
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] {
            const auto statuses = ctx->snapshot();
            return statuses.empty() ? "" : statuses.back().message;
        },
        std::string("Task running"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(ctx->snapshot().back().variant, synnax::status::VARIANT_SUCCESS);
    ASSERT_TRUE(write_task.stop("stop", true));
}

/// @brief a newer command for an endpoint should replace the command that waits for a
/// retry, so the endpoint never gets the older command after the newer one.
TEST(HTTPWriteTask, NewerCommandReplacesRetry) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .remaining_failures = 1,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame first;
    first.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(first));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");

    x::telem::Frame second;
    second.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{2.0}));
    ASSERT_NIL(sink->write(second));
    EXPECT_TRUE(sink->held_warning().empty());
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_EQ(x::json::json::parse(reqs[0].body)["value"], 1.0);
    EXPECT_EQ(x::json::json::parse(reqs[1].body)["value"], 2.0);
}

/// @brief a stop should drop a command that waits for a retry.
TEST(HTTPWriteTask, StopDropsWaitingRetry) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {.method = Method::POST, .path = "/api/control", .status_code = 503}
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
    ASSERT_NIL(sink->stop());
    EXPECT_TRUE(sink->held_warning().empty());
}

/// @brief a stop should wait for a retry that is on the wire, so the command never
/// lands after the task stops.
TEST(HTTPWriteTask, StopWaitsForRetryOnTheWire) {
    const auto delay = 400 * x::telem::MILLISECOND;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .delay = delay,
                .remaining_failures = 1,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return server.received_requests().size(); },
        size_t(2),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    const auto start = x::telem::TimeStamp::now();
    ASSERT_NIL(sink->stop());
    EXPECT_GE(x::telem::TimeStamp::now() - start, delay / 2);
}

/// @brief a retry that gets a 4xx should show the error, and the next write should
/// return it, without a send, so that the task stops.
TEST(HTTPWriteTask, RetryClientErrorFailsNextWrite) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .remaining_failures = 1,
                .recovered_status_code = 404,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    x::telem::Frame first;
    first.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(first));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return sink->held_warning().message; },
        std::string("Failed to write commands"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );

    x::telem::Frame second;
    second.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{2.0}));
    ASSERT_OCCURRED_AS(sink->write(second), errors::CRITICAL_ERROR);
    EXPECT_EQ(server.received_requests().size(), 2);
    EXPECT_TRUE(sink->held_warning().empty());
}

/// @brief a flush should return the error of a retry that got a 4xx, so the stop
/// status shows it.
TEST(HTTPWriteTask, FlushReturnsRetryClientError) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .remaining_failures = 1,
                .recovered_status_code = 404,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return server.received_requests().size(); },
        size_t(2),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    ASSERT_OCCURRED_AS(sink->flush(), errors::CRITICAL_ERROR);
    ASSERT_NIL(sink->flush());
}

/// @brief a stop after a retry got a 4xx should show an error status that names the
/// request.
TEST(HTTPWriteTask, StopShowsRetryClientError) {
    x::breaker::Breaker cancel;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .remaining_failures = 1,
                .recovered_status_code = 404,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    reads->push_back(std::move(frame));

    synnax::task::Task task;
    task.key = x::uuid::create();
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    common::WriteTask write_task(
        task,
        ctx,
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop_task([&] { write_task.stop("stop", true); });

    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return server.received_requests().size(); },
        size_t(2),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    ASSERT_TRUE(write_task.stop("stop", true));
    const auto stopped = ctx->snapshot().back();
    EXPECT_EQ(stopped.variant, synnax::status::VARIANT_ERROR);
    EXPECT_FALSE(stopped.details.running);
    EXPECT_EQ(stopped.message, "Failed to write commands");
    const auto prefix = "POST " + server.base_url() + "/api/control returned 404";
    EXPECT_EQ(stopped.description.rfind(prefix, 0), 0) << stopped.description;
}

/// @brief a dropped command should show until the endpoint accepts a later command.
TEST(HTTPWriteTask, AcceptedCommandClearsDroppedCommand) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .remaining_failures = 2,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(cfg, server.base_url(), SHORT_WINDOW);

    x::telem::Frame first;
    first.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(first));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return sink->held_warning().message; },
        std::string("Dropped command"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    x::telem::Frame second;
    second.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{2.0}));
    ASSERT_NIL(sink->write(second));
    EXPECT_TRUE(sink->held_warning().empty());
}

/// @brief a start should clear the dropped command of the last run.
TEST(HTTPWriteTask, StartClearsDroppedCommand) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {.method = Method::POST, .path = "/api/control", .status_code = 503}
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(cfg, server.base_url(), SHORT_WINDOW);

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return sink->held_warning().message; },
        std::string("Dropped command"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    ASSERT_NIL(sink->stop());
    x::breaker::Breaker cancel;
    ASSERT_NIL(sink->start("start", cancel));
    EXPECT_TRUE(sink->held_warning().empty());
}

/// @brief a new temporary failure of an endpoint should replace its dropped command
/// with a retry.
TEST(HTTPWriteTask, NewFailureReplacesDroppedCommand) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .delay = 300 * x::telem::MILLISECOND,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(cfg, server.base_url(), SHORT_WINDOW);

    x::telem::Frame first;
    first.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(first));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return sink->held_warning().message; },
        std::string("Dropped command"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    x::telem::Frame second;
    second.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{2.0}));
    ASSERT_NIL(sink->write(second));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief a dropped command of one endpoint should not hide the retry of another.
TEST(HTTPWriteTask, DroppedCommandShowsRetryOfOtherEndpoint) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/a",
                    .status_code = 503,
                    .remaining_failures = 2,
                },
                {
                    .method = Method::POST,
                    .path = "/api/b",
                    .status_code = 503,
                    .delay = 300 * x::telem::MILLISECOND,
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = two_endpoint_cfg("/api/a", "/api/b");
    auto [sink, processor] = make_sink(cfg, server.base_url(), SHORT_WINDOW);

    x::telem::Frame a;
    a.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(a));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return sink->held_warning().message; },
        std::string("Dropped command"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    x::telem::Frame b;
    b.emplace(synnax::channel::Key(2), x::telem::Series(std::vector{2.0}));
    ASSERT_NIL(sink->write(b));
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Dropped command");
    EXPECT_TRUE(held.description.ends_with(
        "POST " + server.base_url() +
        "/api/b returned 503. The task sends the command again until the device "
        "accepts it."
    )) << held.description;
}

/// @brief a write should wait for a retry of an endpoint that is on the wire before it
/// sends that endpoint a newer command, and the other endpoints should send at once.
TEST(HTTPWriteTask, WriteWaitsOnlyForRetryOfSameEndpoint) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/a",
                    .status_code = 503,
                    .delay = 400 * x::telem::MILLISECOND,
                    .remaining_failures = 1,
                },
                {.method = Method::POST, .path = "/api/b"},
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = two_endpoint_cfg("/api/a", "/api/b");
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    x::telem::Frame first;
    first.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(first));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return count_requests_for_path(server.received_requests(), "/api/a"); },
        size_t(2),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );

    x::telem::Frame second;
    second.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{2.0}));
    second.emplace(synnax::channel::Key(2), x::telem::Series(std::vector{3.0}));
    x::errors::Error write_err;
    std::thread writer([&] { write_err = sink->write(second); });
    x::defer::defer join_writer([&] {
        if (writer.joinable()) writer.join();
    });
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return count_requests_for_path(server.received_requests(), "/api/b"); },
        size_t(1),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    EXPECT_EQ(count_requests_for_path(server.received_requests(), "/api/a"), 2);
    writer.join();
    ASSERT_NIL(write_err);
    EXPECT_EQ(
        values_for_path(server.received_requests(), "/api/a"),
        (std::vector{1.0, 1.0, 2.0})
    );
}

/// @brief a command that times out for the whole retry window should show a status
/// that names the endpoint, and the task should keep running.
TEST(HTTPWriteTask, ReportsCommandDroppedAfterRetryWindow) {
    x::breaker::Breaker cancel;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .delay = 500 * x::telem::MILLISECOND,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg("number");
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{
            .initial_wait = 10 * x::telem::MILLISECOND,
            .max_wait = 10 * x::telem::MILLISECOND,
            .window = 100 * x::telem::MILLISECOND,
        },
        20
    );

    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    reads->push_back(std::move(frame));

    synnax::task::Task task;
    task.key = x::uuid::create();
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    common::WriteTask write_task(
        task,
        ctx,
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop_task([&] { write_task.stop("stop", true); });

    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] {
            const auto statuses = ctx->snapshot();
            return statuses.empty() ? "" : statuses.back().message;
        },
        std::string("Dropped command"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto dropped = ctx->snapshot().back();
    EXPECT_EQ(dropped.variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(dropped.details.running);
    const auto prefix = "POST " + server.base_url() + "/api/control: ";
    EXPECT_EQ(dropped.description.rfind(prefix, 0), 0) << dropped.description;
    EXPECT_TRUE(dropped.description.ends_with(
        " The task stopped sending the command. Check the device, then send the "
        "command again."
    )) << dropped.description;
    ASSERT_TRUE(write_task.stop("stop", true));
}
}
