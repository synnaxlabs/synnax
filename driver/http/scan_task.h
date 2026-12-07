// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/http/types.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/scan_task.h"
#include "driver/http/device/device.h"
#include "driver/http/http.h"
#include "driver/http/processor/processor.h"
#include "driver/http/types/types.h"
#include "driver/task/task.h"

namespace driver::http {
const std::string SCAN_TASK_TYPE = INTEGRATION_NAME + "_scan";
const std::string SCAN_LOG_PREFIX = "[" + INTEGRATION_NAME + ".scan_task]";
const std::string TEST_CONNECTION_CMD_TYPE = "test_connection";
const std::string SAMPLE_CMD_TYPE = "sample";
/// @brief the most bytes of a response body that a sample reads.
constexpr std::int64_t SAMPLE_MAX_RESPONSE_SIZE = std::int64_t{1} << 20;
/// @brief the longest that a sample waits for a response. The scan task runs one
/// command at a time, so a sample holds its other commands for at most this long.
const x::telem::TimeSpan SAMPLE_MAX_TIMEOUT = 10 * x::telem::SECOND;

/// @brief configuration for the HTTP scanner.
struct ScanTaskConfig : common::ScanTaskConfig {
    [[nodiscard]] explicit ScanTaskConfig(x::json::Parser &cfg):
        common::ScanTaskConfig(cfg) {}
};

/// @brief optional expected response validation config. When set, the health check
/// validates that the JSON value at the given pointer matches the expected value.
struct ExpectedResponseConfig {
    /// @brief JSON Pointer into the response body (e.g. "/status").
    std::string pointer;
    /// @brief expected JSON value at the pointer.
    x::json::json expected_value;

    [[nodiscard]] explicit ExpectedResponseConfig(x::json::Parser parser):
        pointer(parser.field<std::string>("pointer")),
        expected_value(parser.field<x::json::json>("expected_value")) {
        validate_pointer(this->pointer, parser, "pointer");
    }
};

/// @brief configurable health check request and optional response validation.
struct HealthCheckConfig {
    /// @brief request configuration (method, path, headers, query params).
    RequestConfig request;
    /// @brief optional request body.
    std::string body;
    /// @brief optional expected response validation.
    std::optional<ExpectedResponseConfig> expected_response;

    [[nodiscard]] explicit HealthCheckConfig(x::json::Parser parser):
        request{
            .method = parse_method(parser, "method"),
            .path = parser.field<std::string>("path"),
        },
        body(parser.field<std::string>("body", "")) {
        if (parser.has("query_params"))
            parser.iter("query_params", [&](x::json::Parser &qp) {
                auto param = qp.field<std::string>("parameter");
                auto val = qp.field<std::string>("value");
                if (!param.empty() && !request.query_params.emplace(param, val).second)
                    qp.field_err(
                        "parameter",
                        "duplicate query parameter '" + param + "'"
                    );
            });
        if (parser.has("headers"))
            parser.iter("headers", [&](x::json::Parser &h) {
                auto name = h.field<std::string>("name", "");
                auto val = h.field<std::string>("value", "");
                if (name.empty())
                    h.field_err("name", "this field is required");
                else if (!request.headers.emplace(name, val).second)
                    h.field_err("name", "duplicate header '" + name + "'");
                if (val.empty()) h.field_err("value", "this field is required");
            });
        auto resp = parser.optional_child("response");
        if (resp.ok()) expected_response.emplace(ExpectedResponseConfig(resp));
    }
};

/// @brief arguments for the test_connection command.
struct ScanCommandArgs {
    /// @brief connection configuration to test.
    device::ConnectionConfig connection;
    /// @brief health check configuration.
    HealthCheckConfig health_check;

    [[nodiscard]] explicit ScanCommandArgs(const x::json::Parser &parser):
        connection(device::ConnectionConfig(parser.child("connection"))),
        health_check(HealthCheckConfig(parser.child("health_check"))) {}
};

/// @brief arguments for the sample command.
struct SampleCommandArgs {
    /// @brief connection configuration of the device to sample.
    device::ConnectionConfig connection;
    /// @brief the read endpoint whose request the sample sends once.
    ::synnax::http::ReadEndpoint endpoint;

    [[nodiscard]] explicit SampleCommandArgs(const x::json::Parser &parser):
        connection(device::ConnectionConfig(parser.child("connection"))),
        endpoint(::synnax::http::ReadEndpoint::parse(parser.child("endpoint"))) {}
};

/// @brief returns the request that a sample sends: the request of the endpoint of args,
/// with a timeout of at most SAMPLE_MAX_TIMEOUT and a response body of at most
/// SAMPLE_MAX_RESPONSE_SIZE bytes.
/// @param args parsed arguments whose endpoint is valid.
[[nodiscard]] Request sample_request(const SampleCommandArgs &args);

/// @brief HTTP scanner implementing the common::Scanner interface. Handles device
/// health monitoring by pinging each HTTP device.
class Scanner final : public common::Scanner {
public:
    [[nodiscard]] Scanner(
        std::shared_ptr<task::Context> ctx,
        synnax::task::Task task,
        std::shared_ptr<Processor> processor
    );

    /// @brief returns scanner configuration for common::ScanTask.
    [[nodiscard]] common::ScannerConfig config() const override;

    /// @brief periodic scan method - checks health of all tracked devices.
    [[nodiscard]] std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    scan(const common::ScannerContext &scan_ctx) override;

    /// @brief handle HTTP-specific commands (test connection, sample).
    [[nodiscard]] bool exec(
        synnax::task::Command &cmd,
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx
    ) override;

private:
    std::shared_ptr<task::Context> ctx;
    synnax::task::Task task;
    std::shared_ptr<Processor> processor;

    /// @brief returns an error status that answers cmd.
    [[nodiscard]] synnax::task::Status
    command_status(const synnax::task::Command &cmd) const;

    /// @brief test connection to an HTTP server.
    void test_connection(const synnax::task::Command &cmd) const;

    /// @brief sends the request of a read endpoint once, and answers with each
    /// document as a person reads it and the shapes of its JSON documents in the
    /// details of the status.
    void sample(const synnax::task::Command &cmd) const;

    /// @brief holds a successfully built health check request along with the
    /// information needed to validate the response and update the device status.
    struct PreparedHealthCheck {
        /// @brief index into the devices_out vector.
        std::size_t device_index = 0;
        /// @brief optional expected response validation config.
        std::optional<ExpectedResponseConfig> expected_response;
        /// @brief the built HTTP request.
        Request request;
    };

    /// @brief sets the device status with fields derived from the device and task.
    /// @param connected is true when the server answered, even with a failed health
    /// check.
    void set_device_status(
        synnax::device::Device &dev,
        bool connected,
        const std::string &variant,
        const std::string &message,
        const std::string &description = ""
    ) const;

    /// @brief attempts to build a health check request for a device. If config parsing
    /// fails, sets the device status and returns nullopt.
    [[nodiscard]] std::optional<PreparedHealthCheck>
    prepare_health_check(synnax::device::Device &dev, std::size_t device_index) const;

    /// @brief processes a health check response and sets the device status.
    void process_health_response(
        synnax::device::Device &dev,
        const std::optional<ExpectedResponseConfig> &expected_response,
        const Response &resp,
        const x::errors::Error &err
    ) const;
};
}
