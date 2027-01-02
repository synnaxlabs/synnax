// Copyright 2027 Synnax Labs, Inc.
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
#include <set>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/synnax.h"
#include "x/cpp/json/json.h"
#include "x/cpp/json/pointer.h"

#include "driver/codec/json.h"
#include "driver/common/status.h"
#include "driver/curl/secrets.h"
#include "driver/http/device/device.h"
#include "driver/http/errors/errors.h"
#include "driver/http/read_task.h"
#include "driver/http/scan_task.h"

namespace driver::http {
namespace srv = ::synnax::http::server;

namespace {
/// @brief describes a response the server rejected by its status code and the start of
/// its body.
std::string rejection_description(const Response &resp) {
    const auto description = "The server responded with HTTP " +
                             std::to_string(resp.status_code);
    if (resp.body.empty()) return description + ".";
    return description + ": " + resp.body_excerpt();
}

/// @returns the value that expected requires, as JSON.
x::json::json expected_value(const srv::Response &expected) {
    return std::visit(
        [](const auto &r) -> x::json::json {
            if constexpr (requires { r.expected_value; })
                return r.expected_value;
            else
                return nullptr;
        },
        expected
    );
}

/// @brief validates the response body against the response that a health check
/// expects.
/// @returns an empty string on success, or a description of the problem.
std::string
validate_response(const std::optional<srv::Response> &expected, const Response &resp) {
    if (!expected.has_value()) return "";
    const auto &pointer = std::visit(
        [](const auto &r) -> const std::string & { return r.pointer; },
        *expected
    );
    const auto [parsed, err] = x::json::Pointer::parse(pointer);
    if (err) return "The health check cannot read the response: " + err.data() + ".";
    x::json::json::json_pointer ptr;
    for (const auto &token: parsed.tokens)
        ptr.push_back(token);
    const auto value = expected_value(*expected);
    const auto [body, body_err] = x::json::parse_shallow(resp.body);
    if (body_err)
        return "The health check cannot read the response body as JSON: " +
               body_err.data() + ".";
    auto missing = "The response body has no value at '" + pointer + "'.";
    try {
        // contains throws when an array index token overflows size_t.
        if (!body.contains(ptr)) return missing;
    } catch (const x::json::json::out_of_range &) { return missing; }
    if (body[ptr] == value) return "";
    return "The value at '" + pointer + "' is " + excerpt(body[ptr].dump()) +
           ", but the health check expects " + value.dump() + ".";
}

/// @returns the health check request of server, or the error of a secret read or of
/// the method.
std::pair<Request, x::errors::Error> health_check_request(
    const srv::Server &server,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant = std::nullopt
) {
    auto [conn, conn_err] = device::read_connection(server, reader, grant);
    if (conn_err) return {Request{}, conn_err};
    const auto &hc = server.health_check;
    auto [method, method_err] = parse_method(hc.method);
    if (method_err) return {Request{}, method_err};
    RequestConfig cfg{.method = method, .path = hc.path};
    for (const auto &h: hc.headers)
        cfg.headers[h.name] = h.value;
    for (const auto &q: hc.query_params)
        cfg.query_params.emplace_back(q.parameter, q.value);
    const std::string body = has_request_body(method) ? hc.body : "";
    if (!body.empty()) cfg.request_content_type = "application/json";
    auto request = device::build_request(conn, cfg);
    request.body = body;
    // Every scan sends the same health check.
    request.idempotent = true;
    return {std::move(request), x::errors::NIL};
}

/// @returns the key of each enumeration that a JSON field of msg links.
std::vector<synnax::enumeration::Key>
linked_enumerations(const synnax::icd::Message &msg) {
    std::set<synnax::enumeration::Key> keys;
    if (const auto *p = std::get_if<synnax::icd::JSONPayload>(&msg.payload))
        for (const auto &f: p->fields)
            if (const auto *st = codec::states_of(f); st != nullptr)
                keys.insert(st->enumeration);
    return {keys.begin(), keys.end()};
}

/// @brief sets status from the reply to the health check of server.
void set_reply(
    srv::Status &status,
    const srv::Server &server,
    const Response &resp,
    const x::errors::Error &err
) {
    const auto fail = [&status](
                          const bool connected,
                          const std::string &variant,
                          const std::string &message,
                          const std::string &description
                      ) {
        status.details.connected = connected;
        status.variant = variant;
        status.message = message;
        status.description = description;
    };
    // A status code means the server answered before the transfer failed.
    if (err && resp.status_code != 0) {
        fail(true, synnax::status::VARIANT_ERROR, "Health check failed", err.data());
        return;
    }
    if (err) {
        fail(
            false,
            synnax::status::VARIANT_WARNING,
            "Failed to reach server",
            err.data()
        );
        return;
    }
    if (errors::from_status(resp.status_code)) {
        fail(
            true,
            synnax::status::VARIANT_ERROR,
            "Health check failed",
            rejection_description(resp)
        );
        return;
    }
    if (const auto problem = validate_response(server.health_check.response, resp);
        !problem.empty())
        fail(true, synnax::status::VARIANT_ERROR, "Health check failed", problem);
}
}

std::vector<srv::Status> check_health(
    Processor &processor,
    const secret::Reader &reader,
    const std::vector<srv::Server> &servers
) {
    std::vector<srv::Status> statuses;
    statuses.reserve(servers.size());
    std::vector<Request> requests;
    std::vector<std::size_t> sent;
    for (const auto &server: servers) {
        auto &status = statuses.emplace_back(
            srv::Status{
                .name = server.name,
                .variant = synnax::status::VARIANT_SUCCESS,
                .message = "Server connected",
                .details =
                    {.rack = server.rack, .server = server.key, .connected = true},
                .owner = srv::resource_id(server.key),
            }
        );
        auto [request, err] = health_check_request(server, reader);
        if (err) {
            status.variant = synnax::status::VARIANT_WARNING;
            status.message = "Failed to build health check";
            status.description = err.data();
            status.details.connected = false;
            continue;
        }
        sent.push_back(statuses.size() - 1);
        requests.push_back(std::move(request));
    }
    if (requests.empty()) return statuses;
    const auto replies = processor.execute(requests);
    for (std::size_t i = 0; i < sent.size(); i++) {
        const auto &[resp, err] = replies[i];
        set_reply(statuses[sent[i]], servers[sent[i]], resp, err);
    }
    return statuses;
}

Scanner::Scanner(
    std::shared_ptr<task::Context> ctx,
    synnax::task::Task task,
    std::shared_ptr<Processor> processor,
    std::shared_ptr<secret::Reader> reader
):
    ctx(std::move(ctx)),
    task(std::move(task)),
    processor(std::move(processor)),
    reader(std::move(reader)) {}

common::ScannerConfig Scanner::config() const {
    return common::ScannerConfig{.log_prefix = SCAN_LOG_PREFIX};
}

x::errors::Error Scanner::scan(const common::ScannerContext &) {
    auto [servers, err] = this->ctx->client->http.servers.retrieve(
        srv::Where{.rack = this->task.rack.value()}
    );
    if (err) return err;
    auto statuses = check_health(*this->processor, *this->reader, servers);
    if (const auto set_err = this->set_statuses(statuses))
        return x::errors::Error(
            common::PARTIAL_SCAN_ERROR,
            "Failed to set the statuses of the HTTP servers: " + set_err.data()
        );
    return x::errors::NIL;
}

x::errors::Error Scanner::set_statuses(std::vector<srv::Status> &statuses) const {
    if (statuses.empty()) return x::errors::NIL;
    // A health check can take a full request timeout, so a server may move or go away
    // first.
    auto [current, err] = this->ctx->client->http.servers.retrieve(
        srv::Where{.rack = this->task.rack.value()}
    );
    if (err) return err;
    return common::set_server_statuses(this->ctx->client->statuses, current, statuses);
}

bool Scanner::exec(
    synnax::task::Command &cmd,
    const synnax::task::Task &,
    const std::shared_ptr<task::Context> &
) {
    auto [grant, err] = this->reader->spend(cmd);
    if (err) {
        auto status = common::command_status(this->task, cmd);
        status.message = "Failed to spend grant";
        status.description = err.data();
        this->ctx->set_status(status);
        return true;
    }
    const auto &run = grant.has_value() ? grant->command : cmd;
    if (run.type == SAMPLE_CMD_TYPE) {
        this->sample(run);
        return true;
    }
    if (run.type == TEST_CONNECTION_CMD_TYPE) {
        this->test_connection(run, grant);
        return true;
    }
    return false;
}

void Scanner::test_connection(
    const synnax::task::Command &cmd,
    const std::optional<synnax::secret::Grant> &grant
) const {
    x::json::Parser parser(cmd.args);
    const auto server = srv::Server::parse(parser.child("server"));
    auto status = common::command_status(this->task, cmd);
    const auto fail = [&](const std::string &message, const std::string &description) {
        status.message = message;
        status.description = description;
        this->ctx->set_status(status);
    };
    if (!parser.ok()) {
        fail(
            "Failed to parse test command",
            common::config_err_description(parser.error())
        );
        return;
    }
    if (!grant.has_value() && curl::sends_secrets(server.auth, server.transport)) {
        fail(
            "Failed to connect to server",
            "The command sends a server with a secret or a client certificate, so it "
            "must carry a grant."
        );
        return;
    }
    auto [request, err] = health_check_request(server, *this->reader, grant);
    if (err) {
        fail("Failed to build health check", err.data());
        return;
    }
    const auto timeout = request.timeout;
    request.timeout = std::min(timeout, SAMPLE_MAX_TIMEOUT);
    const auto [resp, exec_err] = this->processor->execute(request);
    srv::Status health{
        .variant = synnax::status::VARIANT_SUCCESS,
        .message = "Connected to server",
    };
    set_reply(health, server, resp, name_cap(request, timeout, exec_err));
    if (health.variant != synnax::status::VARIANT_SUCCESS) {
        // A refused login is a problem of the login, not of the health check.
        const bool refused = resp.status_code == 401 || resp.status_code == 403;
        if (health.details.connected && !refused)
            status.details.data = x::json::json::object_t{
                {"health_check_failed", true}
            };
        fail(health.message, health.description);
        return;
    }
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = health.message;
    this->ctx->set_status(status);
}

std::pair<Request, x::errors::Error>
sample_request(const device::ConnectionConfig &conn, ReadRequest &req) {
    auto request = device::build_request(conn, req.config);
    if (req.body.has_value()) {
        std::vector<std::uint8_t> payload;
        if (const auto err = req.body->encode(payload)) return {Request{}, err};
        request.body.assign(payload.begin(), payload.end());
    }
    request.max_response_size = std::min(
        request.max_response_size,
        SAMPLE_MAX_RESPONSE_SIZE
    );
    request.timeout = std::min(request.timeout, SAMPLE_MAX_TIMEOUT);
    return {std::move(request), x::errors::NIL};
}

x::errors::Error name_cap(
    const Request &request,
    const x::telem::TimeSpan timeout,
    const x::errors::Error &err
) {
    if (timeout <= request.timeout || !err.matches(TIMED_OUT_ERROR) ||
        err.matches(CONNECT_TIMED_OUT_ERROR))
        return err;
    return x::errors::Error(
        err,
        "No response from the server within " + request.timeout.to_string() +
            ", the limit of a connection test or a sample. A task waits for the full "
            "timeout of the server."
    );
}

void Scanner::sample(const synnax::task::Command &cmd) const {
    x::json::Parser parser(cmd.args);
    const SampleCommandArgs args(parser);
    auto status = common::command_status(this->task, cmd);
    const auto fail = [&](const std::string &message, const std::string &description) {
        status.message = message;
        status.description = description;
        this->ctx->set_status(status);
    };
    if (!parser.ok()) {
        fail(
            "Failed to parse sample command",
            common::config_err_description(parser.error())
        );
        return;
    }
    codec::Enumerations enumerations;
    if (const auto keys = linked_enumerations(args.message); !keys.empty()) {
        auto [found, err] = this->ctx->client->enumerations.retrieve(keys);
        if (err) {
            fail("Failed to read the enumerations of the request", err.data());
            return;
        }
        for (auto &en: found)
            enumerations.emplace(en.key, std::move(en));
    }
    synnax::icd::ICD ic;
    ic.messages = {args.message};
    auto [req, req_err] = read_request(
        ic,
        ic.messages.front(),
        args.request.bindings,
        enumerations
    );
    if (req_err) {
        fail("Failed to build the request", req_err.data());
        return;
    }
    const auto [conn, conn_err] = device::retrieve_connection(
        *this->ctx->client,
        *this->reader,
        args.server
    );
    if (conn_err) {
        fail("Failed to read the server", conn_err.data());
        return;
    }
    const auto [request, encode_err] = sample_request(conn, req);
    if (encode_err) {
        fail("Failed to build the request", encode_err.data());
        return;
    }
    const auto [resp, err] = this->processor->execute(request);
    if (err.matches(errors::TOO_LARGE_ERROR)) {
        fail(
            "Response too large to sample",
            "The response body is larger than " +
                std::to_string(request.max_response_size) + " bytes."
        );
        return;
    }
    if (err) {
        fail(
            "Failed to connect to server",
            name_cap(request, conn.timeout, err).data()
        );
        return;
    }
    if (errors::from_status(resp.status_code)) {
        fail("Server rejected the request", rejection_description(resp));
        return;
    }
    const auto [shapes, shapes_err] = this->ctx->client->icds.shapes(
        synnax::icd::ShapesRequest{
            .documents = {
                std::vector<std::uint8_t>(resp.body.begin(), resp.body.end())
            },
        }
    );
    if (shapes_err) {
        fail("Failed to read the shape of the response", shapes_err.data());
        return;
    }
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Sampled endpoint";
    status.details.data = shapes.to_json().get<x::json::json::object_t>();
    this->ctx->set_status(status);
}
}
