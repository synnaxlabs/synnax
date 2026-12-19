// Copyright 2026 Synnax Labs, Inc.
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
#include <condition_variable>
#include <deque>
#include <limits>
#include <map>
#include <memory>
#include <mutex>
#include <set>
#include <span>
#include <string>
#include <thread>
#include <tuple>
#include <utility>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/http/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/common/testutil.h"
#include "driver/errors/errors.h"
#include "driver/http/device/device.h"
#include "driver/http/errors/errors.h"
#include "driver/http/testutil/server.h"
#include "driver/http/testutil/testutil.h"
#include "driver/http/write_task.h"
#include "driver/icd/writer.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::http {
using ::synnax::http::WriteEndpoint;

namespace {
/// @brief creates an ICD whose one message, Command, has payload.
synnax::icd::ICD create_icd(synnax::icd::Payload payload) {
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "Command";
    m.payload = std::move(payload);
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.name = "Plant";
    ic.messages = {m};
    return ic;
}

/// @brief the ICD of each endpoint that endpoint returns by default. Its one message,
/// Command, holds the float field value at /value.
const synnax::icd::ICD &command_icd() {
    static const synnax::icd::ICD ic = [] {
        synnax::icd::FloatJSONField value;
        value.key = x::uuid::create();
        value.name = "value";
        value.pointer = "/value";
        return create_icd(synnax::icd::JSONPayload{.fields = {value}});
    }();
    return ic;
}

/// @returns an endpoint that sends the commands of float64 channel ch to the first
/// field of the message of ic.
WriteEndpoint endpoint(
    const std::string &method,
    const std::string &path,
    const synnax::channel::Key ch,
    const synnax::icd::ICD &ic = command_icd()
) {
    const auto &m = ic.messages[0];
    synnax::icd::ChannelWriteBinding b;
    b.field = std::visit(
        [](const auto &p) { return synnax::icd::base(p.fields[0]).key; },
        m.payload
    );
    b.channel = ch;
    WriteEndpoint ep;
    ep.key = path;
    ep.method = method;
    ep.path = path;
    ep.icd = ic.key;
    ep.message = synnax::icd::WriteMessage{.message = m.key, .bindings = {b}};
    return ep;
}

/// @returns the config of a write task on a new device that sends endpoints.
WriteTaskConfig write_config(std::vector<WriteEndpoint> endpoints) {
    WriteTaskConfig cfg;
    cfg.device = x::uuid::create();
    cfg.endpoints = std::move(endpoints);
    return cfg;
}

/// @brief retries that never come due within a test.
const RetryConfig NO_RETRY{.initial_wait = 3600 * x::telem::SECOND};

/// @brief the note that a dropped command was not sent again because of its method.
const std::string NOT_RESENT = "the endpoint is not idempotent.";

/// @brief builds a WriteTaskSink that sends the enabled endpoints of cfg, each made by
/// endpoint with ic, to the server at base_url.
std::pair<std::unique_ptr<WriteTaskSink>, std::shared_ptr<Processor>> make_sink(
    WriteTaskConfig &cfg,
    const std::string &base_url,
    const synnax::icd::ICD &ic = command_icd(),
    const RetryConfig &retry = NO_RETRY,
    const x::telem::TimeSpan timeout = x::telem::SECOND,
    const std::map<std::string, std::string> &auth_query_params = {}
) {
    const device::ConnectionConfig conn{
        .base_url = base_url,
        .timeout = timeout,
        .auth_query_params = auth_query_params,
        .tls = {.verification_disabled = true},
    };

    std::vector<synnax::channel::Channel> commands;
    std::vector<driver::icd::Writer> writers;
    for (const auto &ep: cfg.endpoints) {
        if (ep.disabled) continue;
        const auto &wm = ep.message.value();
        std::map<synnax::channel::Key, synnax::channel::Channel> channels;
        for (const auto &b: wm.bindings) {
            const auto ch = std::get<synnax::icd::ChannelWriteBinding>(b).channel;
            channels[ch] = {
                .key = ch,
                .name = "setpoint_" + std::to_string(ch),
                .data_type = x::telem::FLOAT64_T,
            };
            commands.push_back(channels[ch]);
        }
        writers.push_back(
            ASSERT_NIL_P(driver::icd::Writer::create(wm, ic, channels, {}))
        );
    }
    auto requests = build_requests(conn, cfg.endpoints, writers);

    auto processor = std::make_shared<Processor>();
    return {
        std::make_unique<WriteTaskSink>(
            commands,
            processor,
            std::move(requests),
            std::move(writers),
            idempotent_endpoints(cfg.endpoints),
            retry
        ),
        std::move(processor),
    };
}

/// @brief counts the requests that match a given path.
size_t count_requests_for_path(
    const std::vector<testutil::ReceivedRequest> &reqs,
    const std::string &path
) {
    size_t count = 0;
    for (const auto &r: reqs)
        if (r.path == path) count++;
    return count;
}

/// @returns the body of each request to path, in the order the server got them.
std::vector<std::string> bodies_for_path(
    const std::vector<testutil::ReceivedRequest> &reqs,
    const std::string &path
) {
    std::vector<std::string> out;
    for (const auto &r: reqs)
        if (r.path == path) out.push_back(r.body);
    return out;
}

/// @returns the Content-Type header of req, or an empty string when it has none.
std::string content_type(const testutil::ReceivedRequest &req) {
    const auto it = req.headers.find("Content-Type");
    return it == req.headers.end() ? "" : it->second;
}

/// @brief sends 42.5 on channel 1 as the message of ic to a POST endpoint at
/// /api/control.
/// @returns the one request that the server got.
testutil::ReceivedRequest send_once(const synnax::icd::ICD &ic) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{.method = Method::POST, .path = "/api/control"}},
        }
    );
    EXPECT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = write_config({endpoint("POST", "/api/control", 1, ic)});
    auto [sink, processor] = make_sink(cfg, server.base_url(), ic);
    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.5}));
    EXPECT_NIL(sink->write(frame));
    const auto reqs = server.received_requests();
    EXPECT_EQ(reqs.size(), 1);
    return reqs.at(0);
}

/// @brief a server with one POST route at /api/control that answers with an ok
/// status.
testutil::ServerConfig control_server() {
    return testutil::ServerConfig{
        .routes = {{
            .method = Method::POST,
            .path = "/api/control",
            .status_code = 200,
            .response_body = R"({"status":"ok"})",
        }},
    };
}

/// @brief config for one POST endpoint at /api/control that sends channel 1.
WriteTaskConfig single_endpoint_cfg() {
    return write_config({endpoint("POST", "/api/control", 1)});
}

/// @brief the commands that a test sends to a write task while it runs.
class Commands {
    std::mutex mu;
    std::condition_variable cv;
    std::deque<x::telem::Frame> frames;
    bool closed = false;

    /// @brief a streamer that reads the commands of a test, one frame per read.
    class Streamer final : public pipeline::Streamer {
        std::shared_ptr<Commands> commands;

    public:
        explicit Streamer(std::shared_ptr<Commands> commands):
            commands(std::move(commands)) {}

        std::pair<x::telem::Frame, x::errors::Error> read() override {
            auto &c = *this->commands;
            std::unique_lock lock(c.mu);
            c.cv.wait_for(lock, std::chrono::milliseconds(5), [&c] {
                return c.closed || !c.frames.empty();
            });
            if (c.closed) return {x::telem::Frame(), freighter::STREAM_CLOSED};
            if (c.frames.empty()) return {x::telem::Frame(0), x::errors::NIL};
            auto fr = std::move(c.frames.front());
            c.frames.pop_front();
            return {std::move(fr), x::errors::NIL};
        }

        x::errors::Error close() override { return x::errors::NIL; }

        void close_send() override {
            std::lock_guard lock(this->commands->mu);
            this->commands->closed = true;
            this->commands->cv.notify_all();
        }

        x::errors::Error
        set_channels(const std::vector<synnax::channel::Key> &) override {
            return x::errors::NIL;
        }
    };

    /// @brief opens streamers that read the commands of a test.
    class Factory final : public pipeline::StreamerFactory {
        std::shared_ptr<Commands> commands;

    public:
        explicit Factory(std::shared_ptr<Commands> commands):
            commands(std::move(commands)) {}

        std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
            synnax::framer::StreamerConfig,
            const std::shared_ptr<freighter::Canceler> &
        ) override {
            {
                std::lock_guard lock(this->commands->mu);
                this->commands->closed = false;
            }
            return {std::make_unique<Streamer>(this->commands), x::errors::NIL};
        }
    };

public:
    /// @brief sends value on channel 1 to the task.
    void send(const double value) {
        std::lock_guard lock(this->mu);
        this->frames.emplace_back(synnax::channel::Key(1), x::telem::Series(value));
        this->cv.notify_all();
    }

    /// @returns a factory whose streamers read the commands of c.
    static std::shared_ptr<pipeline::StreamerFactory>
    factory(const std::shared_ptr<Commands> &c) {
        return std::make_shared<Factory>(c);
    }
};

/// @brief starts a write task on sink that gets one command of value on channel 1.
std::unique_ptr<common::WriteTask> start_task(
    std::unique_ptr<WriteTaskSink> sink,
    const double value,
    x::breaker::Breaker &cancel
) {
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->emplace_back(synnax::channel::Key(1), x::telem::Series(value));
    synnax::task::Task task;
    task.key = x::uuid::create();
    auto write_task = std::make_unique<common::WriteTask>(
        task,
        std::make_shared<task::MockContext>(nullptr),
        x::breaker::Config{.name = "test"},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    EXPECT_TRUE(write_task->start("start", cancel));
    return write_task;
}
}

/// @brief it should fail to parse config when endpoints array is empty.
TEST(HTTPWriteTask, ParseConfigEmptyEndpoints) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints", x::json::json::array()},
    };
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(task), x::errors::VALIDATION);
}

/// @brief it should fail to parse config when all endpoints are disabled.
TEST(HTTPWriteTask, ParseConfigAllEndpointsDisabled) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints",
         {{
             {"disabled", true},
             {"method", "POST"},
             {"path", "/api/data"},
         }}},
    };
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(task), x::errors::VALIDATION);
}

/// @brief it should fail when a header entry is missing the name field.
TEST(HTTPWriteTask, ParseConfigHeaderMissingNameErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"headers", {{{"value", "abc"}}}},
         }}},
    };
    auto [_1, err1] = WriteTaskConfig::parse(task);
    ASSERT_TRUE(err1.matches(x::errors::VALIDATION));
    EXPECT_NE(err1.data().find("name"), std::string::npos);
}

/// @brief it should fail when duplicate header names exist.
TEST(HTTPWriteTask, ParseConfigDuplicateHeaderErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"headers",
              {
                  {{"name", "X-Key"}, {"value", "a"}},
                  {{"name", "X-Key"}, {"value", "b"}},
              }},
         }}},
    };
    auto [_2, err2] = WriteTaskConfig::parse(task);
    ASSERT_TRUE(err2.matches(x::errors::VALIDATION));
    EXPECT_NE(err2.data().find("duplicate header"), std::string::npos);
}

/// @brief it should fail when a header entry has no value, since a blank header is
/// never what a user means.
TEST(HTTPWriteTask, ParseConfigHeaderMissingValueErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"headers", {{{"name", "X-Key"}}}},
         }}},
    };
    auto [_, err] = WriteTaskConfig::parse(task);
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        R"({"errors":[{"message":"this field is required","path":"endpoints.headers.value"}]})"
    );
}

/// @brief it should fail when a query_params entry is missing the parameter field.
TEST(HTTPWriteTask, ParseConfigQueryParamMissingParameterErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"query_params", {{{"value", "10"}}}},
         }}},
    };
    auto [_4, err4] = WriteTaskConfig::parse(task);
    ASSERT_TRUE(err4.matches(x::errors::VALIDATION));
    EXPECT_NE(err4.data().find("parameter"), std::string::npos);
}

/// @brief a query_params entry may omit the value field; it defaults to an empty
/// string.
TEST(HTTPWriteTask, ParseConfigQueryParamMissingValueDefaultsEmpty) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"query_params", {{{"parameter", "limit"}}}},
         }}},
    };
    auto cfg = ASSERT_NIL_P(WriteTaskConfig::parse(task));
    ASSERT_EQ(cfg.endpoints[0].query_params.size(), 1);
    EXPECT_EQ(cfg.endpoints[0].query_params.at(0).parameter, "limit");
    EXPECT_EQ(cfg.endpoints[0].query_params.at(0).value, "");
}

/// @brief it should fail when duplicate query parameter names exist.
TEST(HTTPWriteTask, ParseConfigDuplicateQueryParamErrors) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints",
         {{
             {"method", "POST"},
             {"path", "/api/data"},
             {"query_params",
              {
                  {{"parameter", "key"}, {"value", "a"}},
                  {{"parameter", "key"}, {"value", "b"}},
              }},
         }}},
    };
    auto [_6, err6] = WriteTaskConfig::parse(task);
    ASSERT_TRUE(err6.matches(x::errors::VALIDATION));
    EXPECT_NE(err6.data().find("duplicate query parameter"), std::string::npos);
}

/// @brief it should POST a numeric channel value to the server.
TEST(HTTPWriteTask, POSTNumericValue) {
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto cfg = single_endpoint_cfg();

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.5}));

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].method, Method::POST);
    EXPECT_EQ(content_type(reqs[0]), "application/json");

    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["value"].get<double>(), 42.5, 0.001);
}

/// @brief it should send a text message as a text/plain body.
TEST(HTTPWriteTask, TextMessage) {
    synnax::icd::DelimitedTextField value;
    value.key = x::uuid::create();
    value.name = "value";
    value.position = 1;
    const auto req = send_once(
        create_icd(synnax::icd::TextPayload{.prefix = "SET", .fields = {value}})
    );
    EXPECT_EQ(content_type(req), "text/plain");
    EXPECT_EQ(req.body, "SET,42.5");
}

/// @brief it should send a binary message, zero bytes included, as an
/// application/octet-stream body.
TEST(HTTPWriteTask, BinaryMessage) {
    synnax::icd::FloatBinaryField value;
    value.key = x::uuid::create();
    value.name = "value";
    value.bit_length = 64;
    const auto req = send_once(
        create_icd(synnax::icd::BinaryPayload{.fields = {value}})
    );
    EXPECT_EQ(content_type(req), "application/octet-stream");
    EXPECT_EQ(req.body, std::string("\x00\x00\x00\x00\x00\x40\x45\x40", 8));
}

/// @brief it should fail on a 4xx response, quoting the start of the body on one line.
TEST(HTTPWriteTask, Error4xxResponse) {
    const auto body = "bad\nrequest" + std::string(MAX_BODY_EXCERPT_SIZE, 'x');
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 400,
                .response_body = body,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto cfg = single_endpoint_cfg();

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.0}));

    auto err = sink->write(frame);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
    EXPECT_EQ(
        err.data(),
        "POST " + server.base_url() + "/api/control returned 400: bad\\nrequest" +
            std::string(MAX_BODY_EXCERPT_SIZE - 11, 'x') + "..."
    );
}

/// @brief it should log the status code and the body that the device answered to a
/// command it accepted.
TEST(HTTPWriteTask, LogsAnswerOfAcceptedCommand) {
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url());
    common::InfoSink log;
    x::breaker::Breaker cancel;
    const auto write_task = start_task(std::move(sink), 42.5, cancel);
    ASSERT_EVENTUALLY_EQ(
        log.count(
            "sent setpoint_1=42.5: ok; device answered: POST " + server.base_url() +
            R"(/api/control 200 {"status":"ok"})"
        ),
        1
    );
    write_task->stop("stop", true);
}

/// @brief it should log the status code and the body that the device answered to a
/// command it refused.
TEST(HTTPWriteTask, LogsAnswerOfRefusedCommand) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 400,
                .response_body = "bad request",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url());
    common::InfoSink log;
    x::breaker::Breaker cancel;
    const auto write_task = start_task(std::move(sink), 42.0, cancel);
    ASSERT_EVENTUALLY_EQ(log.count("sent setpoint_1=42: failed: "), 1);
    EXPECT_EQ(
        log.count(
            "; device answered: POST " + server.base_url() +
            "/api/control 400 bad request"
        ),
        1
    );
    write_task->stop("stop", true);
}

/// @brief it should name a rejected request without the API key in its query.
TEST(HTTPWriteTask, RejectionLeavesOutQueryAPIKey) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 401,
                .response_body = "denied",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        NO_RETRY,
        x::telem::SECOND,
        {{"api_key", "hunter2"}}
    );
    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.0}));
    const auto err = sink->write(frame);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
    EXPECT_EQ(
        err.data(),
        "POST " + server.base_url() + "/api/control returned 401: denied"
    );
}

/// @brief it should name a failed request without the API key in its query.
TEST(HTTPWriteTask, FailureLeavesOutQueryAPIKey) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .delay = 2 * x::telem::SECOND,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        NO_RETRY,
        100 * x::telem::MILLISECOND,
        {{"api_key", "hunter2"}}
    );
    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{42.0}));
    ASSERT_NIL(sink->write(frame));
    const auto description = sink->held_warning().description;
    EXPECT_NE(
        description.find("POST " + server.base_url() + "/api/control: "),
        std::string::npos
    );
    EXPECT_EQ(description.find("hunter2"), std::string::npos);
}

/// @brief it should hold a command that gets a 503 response for a retry.
TEST(HTTPWriteTask, Error5xxResponse) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .response_body = R"({"error":"internal error"})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto cfg = single_endpoint_cfg();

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

    auto ep1 = endpoint("POST", "/api/temp", 1);
    auto ep2 = endpoint("PUT", "/api/pressure", 2);
    auto cfg = write_config({ep1, ep2});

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

    auto ep1 = endpoint("POST", "/api/temp", 1);
    auto ep2 = endpoint("POST", "/api/pressure", 2);
    auto ep3 = endpoint("POST", "/api/humidity", 3);
    auto cfg = write_config({ep1, ep2, ep3});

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
                    .status_code = 503,
                    .response_body = R"({"error":"internal"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto ep1 = endpoint("POST", "/api/good", 1);
    auto ep2 = endpoint("POST", "/api/bad", 2);
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    ASSERT_NIL(sink->write(frame));
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Retrying command");
    EXPECT_NE(held.description.find("/api/bad"), std::string::npos)
        << "Expected failing endpoint path in warning. Got: " << held.description;

    auto reqs = server.received_requests();
    EXPECT_EQ(count_requests_for_path(reqs, "/api/good"), 1);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/bad"), 1);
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

    auto ep1 = endpoint("POST", "/api/client-err", 1);
    auto ep2 = endpoint("POST", "/api/server-err", 2);
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    auto err = sink->write(frame);
    // The critical error (400) is the first error type encountered.
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
    EXPECT_NE(err.data().find("/api/client-err"), std::string::npos)
        << "Expected critical endpoint in error. Got: " << err.data();
    EXPECT_NE(err.data().find("/api/server-err"), std::string::npos)
        << "Expected temporary endpoint in error. Got: " << err.data();

    auto reqs = server.received_requests();
    EXPECT_EQ(count_requests_for_path(reqs, "/api/client-err"), 1);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/server-err"), 1);
}

/// @brief it should send one request per sample of a series, in sample order.
TEST(HTTPWriteTask, OneRequestPerSampleInOrder) {
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto cfg = single_endpoint_cfg();

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector<double>{1.0, 2.0, 3.0, 4.0, 5.0})
    );

    ASSERT_NIL(sink->write(frame));

    std::vector<std::string> bodies;
    for (const auto &r: server.received_requests())
        bodies.push_back(r.body);
    EXPECT_EQ(
        bodies,
        (std::vector<std::string>{
            R"({"value":1})",
            R"({"value":2})",
            R"({"value":3})",
            R"({"value":4})",
            R"({"value":5})",
        })
    );
}

/// @brief it should handle sequential writes correctly.
TEST(HTTPWriteTask, SequentialSends) {
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto cfg = single_endpoint_cfg();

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
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto cfg = single_endpoint_cfg();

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
    auto cfg = single_endpoint_cfg();
    cfg.endpoints.push_back(endpoint("POST", "/api/other", 2));
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector{std::numeric_limits<double>::quiet_NaN()})
    );
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector{2.5}));
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(
        sink->take_warning().description,
        "Dropped a command for POST " + server.base_url() +
            "/api/control: message Command: field value: NaN is not a JSON number."
    );
    EXPECT_EQ(sink->take_refused(), (std::set<synnax::channel::Key>{1}));
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].path, "/api/other");
}

/// @brief it should report a NaN command as a task warning and keep running.
TEST(HTTPWriteTask, NaNReportsWarningAndKeepsRunning) {
    x::breaker::Breaker cancel;
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg();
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
    x::defer::defer stop_task([&] { write_task.stop("stop", true); });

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
    EXPECT_EQ(
        warning->description,
        "Dropped a command for POST " + server.base_url() +
            "/api/control: message Command: field value: NaN is not a JSON number."
    );
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return ctx->last_status().message; },
        std::string("Task running"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    EXPECT_TRUE(ctx->snapshot().back().details.running);
    ASSERT_TRUE(write_task.stop("stop", true));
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

    auto ep1 = endpoint("POST", "/api/active", 1);
    auto ep2 = endpoint("POST", "/api/inactive", 2);
    ep2.disabled = true;
    auto cfg = write_config({ep1, ep2});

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
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto ep = endpoint("POST", "/api/control", 1);
    ep.headers = std::vector<::x::http::Header>{{"X-Custom", "test-val"}};
    auto cfg = write_config({ep});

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
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto ep = endpoint("POST", "/api/control", 1);
    ep.query_params = std::vector<::x::http::QueryParam>{
        {"key", "abc"},
        {"verbose", "true"}
    };

    auto cfg = write_config({ep});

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

/// @brief an endpoint that fails for a moment should send its first command once and
/// hold its latest command for a retry, while the other endpoints send each command
/// once.
TEST(HTTPWriteTask, FailingEndpointHoldsItsLatestCommand) {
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
                    .status_code = 503,
                    .response_body = R"({"error":"busy"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = write_config({
        endpoint("POST", "/api/good", 1),
        endpoint("POST", "/api/bad", 2),
    });
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(
        synnax::channel::Key(1),
        x::telem::Series(std::vector{1.0, 2.0, 3.0})
    );
    frame.emplace(
        synnax::channel::Key(2),
        x::telem::Series(std::vector{4.0, 5.0, 6.0})
    );
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(
        sink->held_warning(),
        (common::Warning{
            .message = "Retrying command",
            .description = "POST " + server.base_url() +
                           R"(/api/bad returned 503: {"error":"busy"}. The task )"
                           "sends the command again until the device accepts it.",
        })
    );

    const auto reqs = server.received_requests();
    EXPECT_EQ(
        bodies_for_path(reqs, "/api/good"),
        (std::vector<std::string>{
            R"({"value":1})",
            R"({"value":2})",
            R"({"value":3})",
        })
    );
    EXPECT_EQ(
        bodies_for_path(reqs, "/api/bad"),
        (std::vector<std::string>{R"({"value":4})"})
    );
}

/// @brief when every endpoint fails for a moment, each should send one request before
/// its retry is due.
TEST(HTTPWriteTask, TemporaryFailuresSendOnce) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/a",
                    .status_code = 503,
                    .response_body = R"({"error":"internal"})",
                },
                {
                    .method = Method::POST,
                    .path = "/api/b",
                    .status_code = 503,
                    .response_body = R"({"error":"internal"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });

    auto ep1 = endpoint("POST", "/api/a", 1);
    auto ep2 = endpoint("POST", "/api/b", 2);
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    ASSERT_NIL(sink->write(frame));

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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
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
    common::WriteTask write_task(
        task,
        ctx,
        x::breaker::Config{.name = "test"},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    common::InfoSink log;
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop_task([&] { write_task.stop("stop", true); });

    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return server.received_requests().size(); },
        size_t(3),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(
        bodies_for_path(server.received_requests(), "/api/control"),
        (std::vector<std::string>{
            R"({"value":1})",
            R"({"value":1})",
            R"({"value":1})",
        })
    );
    const auto answer = "retried a command; device answered: POST " +
                        server.base_url() + "/api/control ";
    ASSERT_EVENTUALLY_EQ(log.count(answer + "200"), 1);
    EXPECT_EQ(log.count(answer + R"(503 {"error":"busy"})"), 1);
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return ctx->last_status().message; },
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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame first;
    first.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(first));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");

    x::telem::Frame second;
    second.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{2.0}));
    ASSERT_NIL(sink->write(second));
    EXPECT_TRUE(sink->held_warning().empty());
    EXPECT_EQ(
        bodies_for_path(server.received_requests(), "/api/control"),
        (std::vector<std::string>{R"({"value":1})", R"({"value":2})"})
    );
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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
    ASSERT_NIL(sink->stop());
    EXPECT_TRUE(sink->held_warning().empty());
}

/// @brief a stop should wait for a retry that is on the wire, so the command never
/// lands after the task stops, and the retry of another endpoint should not start.
TEST(HTTPWriteTask, StopWaitsForRetryOnTheWire) {
    const auto delay = 400 * x::telem::MILLISECOND;
    const testutil::Route route{
        .method = Method::POST,
        .path = "/api/a",
        .status_code = 503,
        .delay = delay,
    };
    auto other = route;
    other.path = "/api/b";
    testutil::Server server(testutil::ServerConfig{.routes = {route, other}});
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = write_config({
        endpoint("POST", "/api/a", 1),
        endpoint("POST", "/api/b", 2),
    });
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    x::telem::Frame frame(2);
    frame.emplace(synnax::channel::Key(1), x::telem::Series(1.0));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(1.0));
    ASSERT_NIL(sink->write(frame));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return server.received_requests().size(); },
        size_t(3),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    const auto start = x::telem::Timestamp::now();
    ASSERT_NIL(sink->stop());
    EXPECT_GE(x::telem::Timestamp::now() - start, delay / 2);
    EXPECT_EQ(server.received_requests().size(), 3);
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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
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

/// @brief it should log a retry that the device refused as a dropped command, and log
/// the next command, which the task does not send, as not sent.
TEST(HTTPWriteTask, LogsCommandNotSentAfterRetryClientError) {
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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );
    common::InfoSink log;
    const auto commands = std::make_shared<Commands>();
    synnax::task::Task task;
    task.key = x::uuid::create();
    common::WriteTask write_task(
        task,
        std::make_shared<task::MockContext>(nullptr),
        x::breaker::Config{.name = "test"},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        Commands::factory(commands)
    );
    x::breaker::Breaker cancel;
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop_task([&] { write_task.stop("stop", true); });
    commands->send(1.0);
    ASSERT_EVENTUALLY_EQ(log.count("dropped a command: "), 1);
    commands->send(2.0);
    ASSERT_EVENTUALLY_EQ(log.count("did not send setpoint_1=2: failed: "), 1);
    EXPECT_EQ(server.received_requests().size(), 2);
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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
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

/// @brief retries that end at the first retry that fails.
const RetryConfig SHORT_WINDOW{
    .initial_wait = x::telem::MILLISECOND,
    .max_wait = x::telem::MILLISECOND,
    .window = x::telem::MILLISECOND,
};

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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        SHORT_WINDOW
    );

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

/// @brief the ICD of heater_pump. Its one message holds a heater and a pump, which send
/// 0 before their first command.
const synnax::icd::ICD &heater_pump_icd() {
    static const synnax::icd::ICD ic = [] {
        synnax::icd::JSONPayload payload;
        for (const std::string name: {"heater", "pump"}) {
            synnax::icd::FloatJSONField f;
            f.key = x::uuid::create();
            f.name = name;
            f.pointer = "/" + name;
            f.default_ = 0;
            payload.fields.emplace_back(f);
        }
        return create_icd(payload);
    }();
    return ic;
}

/// @returns the config of an endpoint at /api/control whose message holds a heater on
/// channel 1 and a pump on channel 2.
WriteTaskConfig heater_pump() {
    const auto &ic = heater_pump_icd();
    auto ep = endpoint("POST", "/api/control", 1, ic);
    synnax::icd::ChannelWriteBinding pump;
    pump.field = synnax::icd::base(
                     std::get<synnax::icd::JSONPayload>(ic.messages[0].payload)
                         .fields[1]
    )
                     .key;
    pump.channel = 2;
    ep.message.value().bindings.emplace_back(pump);
    return write_config({ep});
}

/// @brief sends v on channel ch.
void send(WriteTaskSink &sink, const synnax::channel::Key ch, const double v) {
    x::telem::Frame fr(ch, x::telem::Series(v));
    ASSERT_NIL(sink.write(fr));
}

/// @brief a sink with the endpoint of heater_pump, on a device whose answer a test
/// sets.
struct HeaterPump {
    std::shared_ptr<std::atomic<int>> answer = std::make_shared<std::atomic<int>>(200);
    testutil::Server server;
    std::unique_ptr<WriteTaskSink> sink;
    std::shared_ptr<Processor> processor;

    explicit HeaterPump(
        const RetryConfig &retry,
        const synnax::icd::ICD &ic = heater_pump_icd()
    ):
        server(
            {.routes = {{
                 .method = Method::POST,
                 .path = "/api/control",
                 .live_status_code = this->answer,
             }}}
        ) {
        EXPECT_NIL(this->server.start());
        auto cfg = heater_pump();
        std::tie(
            this->sink,
            this->processor
        ) = make_sink(cfg, this->server.base_url(), ic, retry);
    }

    void heater(const double v) const { send(*this->sink, 1, v); }
    void pump(const double v) const { send(*this->sink, 2, v); }

    /// @returns the body of each request that the device got.
    [[nodiscard]] std::vector<std::string> bodies() const {
        return bodies_for_path(this->server.received_requests(), "/api/control");
    }

    [[nodiscard]] std::string warning() const {
        return this->sink->held_warning().message;
    }

    /// @brief waits until the sink holds a warning with message.
    void await_warning(const std::string &message) const {
        ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
            [&] { return this->warning(); },
            message,
            std::chrono::seconds(5),
            std::chrono::milliseconds(1)
        );
    }
};

/// @brief a later message of an endpoint should not hold a command that the task
/// dropped, and the drop should show until the endpoint accepts a new command of that
/// channel. A command that its field refuses is not one.
TEST(HTTPWriteTask, DroppedCommandStaysOutOfLaterMessages) {
    const HeaterPump t(SHORT_WINDOW);
    *t.answer = 503;
    t.heater(1);
    t.await_warning("Dropped command");
    *t.answer = 200;
    t.pump(5);
    EXPECT_EQ(t.bodies().back(), R"({"heater":0,"pump":5})");
    EXPECT_EQ(t.warning(), "Dropped command");
    x::telem::Frame both(2);
    both.emplace(1, x::telem::Series(std::numeric_limits<double>::quiet_NaN()));
    both.emplace(2, x::telem::Series(6.0));
    ASSERT_NIL(t.sink->write(both));
    EXPECT_EQ(t.bodies().back(), R"({"heater":0,"pump":6})");
    EXPECT_EQ(t.warning(), "Dropped command");
    t.heater(2);
    EXPECT_EQ(t.bodies().back(), R"({"heater":2,"pump":6})");
    EXPECT_EQ(t.warning(), "");
}

/// @brief a retry should go on after an invalid command, take in a command of another
/// field, and leave only accepted commands for later messages, whether it ends with an
/// accepted message, a fatal error, or a stop.
TEST(HTTPWriteTask, RetryThroughEachOrderOfCommands) {
    const HeaterPump t({
        .initial_wait = x::telem::MILLISECOND,
        .max_wait = x::telem::MILLISECOND,
        .window = 3600 * x::telem::SECOND,
    });
    *t.answer = 503;
    t.heater(1);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":0})");
    t.heater(std::numeric_limits<double>::quiet_NaN());
    EXPECT_EQ(t.sink->take_warning().message, "Skipped invalid command");
    EXPECT_EQ(t.warning(), "Retrying command");
    const auto sent = t.bodies().size();
    ASSERT_EVENTUALLY_GE(t.bodies().size(), sent + 2);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":0})");
    t.pump(5);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":5})");
    EXPECT_EQ(t.warning(), "Retrying command");
    *t.answer = 200;
    t.await_warning("");
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":5})");

    *t.answer = 503;
    t.heater(2);
    EXPECT_EQ(t.bodies().back(), R"({"heater":2,"pump":5})");
    *t.answer = 404;
    t.await_warning("Failed to write commands");
    x::telem::Frame refused(2, x::telem::Series(6.0));
    ASSERT_OCCURRED_AS(t.sink->write(refused), errors::CRITICAL_ERROR);
    *t.answer = 200;
    t.pump(7);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":7})");
    EXPECT_EQ(t.warning(), "");

    *t.answer = 503;
    t.heater(3);
    EXPECT_EQ(t.bodies().back(), R"({"heater":3,"pump":7})");
    t.heater(std::numeric_limits<double>::quiet_NaN());
    ASSERT_NIL(t.sink->stop());
    x::breaker::Breaker cancel;
    ASSERT_NIL(t.sink->start("", cancel));
    *t.answer = 200;
    t.pump(8);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":8})");
    EXPECT_EQ(t.warning(), "");
}

/// @brief retries that never come due within a test, and a window that can end in one.
const RetryConfig ONE_SECOND_WINDOW{
    .initial_wait = 3600 * x::telem::SECOND,
    .window = x::telem::SECOND,
};

/// @brief a message that fails for good should end the retry, so that the next failed
/// command gets a whole window of its own.
TEST(HTTPWriteTask, FatalFailureEndsWindow) {
    const HeaterPump t(ONE_SECOND_WINDOW);
    *t.answer = 503;
    t.heater(1);
    *t.answer = 404;
    x::telem::Frame fatal(2, x::telem::Series(5.0));
    ASSERT_OCCURRED_AS(t.sink->write(fatal), errors::CRITICAL_ERROR);
    std::this_thread::sleep_for(std::chrono::milliseconds(1010));
    *t.answer = 503;
    t.pump(6);
    EXPECT_EQ(t.warning(), "Retrying command");
    t.heater(2);
    EXPECT_EQ(t.bodies().back(), R"({"heater":2,"pump":6})");
}

/// @returns the ICD of heater_pump with no defaults, so that its message waits for the
/// first command of each field.
synnax::icd::ICD heater_pump_without_defaults() {
    auto ic = heater_pump_icd();
    for (auto &f: std::get<synnax::icd::JSONPayload>(ic.messages[0].payload).fields)
        std::get<synnax::icd::FloatJSONField>(f).default_ = std::nullopt;
    return ic;
}

/// @brief a drop of the first message of an endpoint should drop each command in it, so
/// that each of its fields waits for a new command again.
TEST(HTTPWriteTask, DropsEachCommandOfFirstMessage) {
    const HeaterPump t(SHORT_WINDOW, heater_pump_without_defaults());
    *t.answer = 503;
    t.heater(1);
    EXPECT_TRUE(t.bodies().empty());
    EXPECT_EQ(t.warning(), "");
    t.pump(5);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":5})");
    t.await_warning("Dropped commands");
    EXPECT_TRUE(t.sink->held_warning().description.ends_with(
        " The task stopped sending the last commands on setpoint_1, setpoint_2. Check "
        "the device and whether it ran the commands, then send the commands again if "
        "it did not. Until you send them again, the next request of each endpoint "
        "sends the earlier commands on these channels. A field with no earlier "
        "command sends its default. With no default, the request waits for a new "
        "command of the field."
    ));
    *t.answer = 200;
    const auto sent = t.bodies().size();
    t.pump(6);
    EXPECT_EQ(t.bodies().size(), sent);
    EXPECT_EQ(t.warning(), "Dropped commands");
    t.heater(2);
    EXPECT_EQ(t.bodies().back(), R"({"heater":2,"pump":6})");
    EXPECT_EQ(t.warning(), "");
}

/// @brief a newer message should hold each command of a first message that waits for a
/// retry, since the task has dropped none of them yet.
TEST(HTTPWriteTask, RetryKeepsEachCommandOfFirstMessage) {
    const HeaterPump t(NO_RETRY, heater_pump_without_defaults());
    *t.answer = 503;
    t.heater(1);
    t.pump(5);
    t.pump(6);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":6})");
    EXPECT_EQ(t.warning(), "Retrying command");
    *t.answer = 200;
    t.pump(7);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":7})");
    EXPECT_EQ(t.warning(), "");
}

/// @brief a message that the device may have run should drop each of its commands,
/// the commands that waited for a retry included, and send none of them again.
TEST(HTTPWriteTask, DropsEachCommandThatDeviceMayHaveRun) {
    const HeaterPump t(NO_RETRY, heater_pump_without_defaults());
    *t.answer = 503;
    t.heater(1);
    t.pump(5);
    EXPECT_EQ(t.warning(), "Retrying command");
    *t.answer = 500;
    t.pump(6);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":6})");
    const auto held = t.sink->held_warning();
    EXPECT_EQ(held.message, "Dropped commands");
    EXPECT_NE(held.description.find(NOT_RESENT), std::string::npos) << held.description;
    EXPECT_TRUE(held.description.ends_with(
        " The task stopped sending the last commands on setpoint_1, setpoint_2. Check "
        "the device and whether it ran the commands, then send the commands again if "
        "it did not. Until you send them again, the next request of each endpoint "
        "sends the earlier commands on these channels. A field with no earlier "
        "command sends its default. With no default, the request waits for a new "
        "command of the field."
    )) << held.description;
    *t.answer = 200;
    const auto sent = t.bodies().size();
    t.pump(7);
    EXPECT_EQ(t.bodies().size(), sent);
    t.heater(2);
    EXPECT_EQ(t.bodies().back(), R"({"heater":2,"pump":7})");
    EXPECT_EQ(t.warning(), "");
}

/// @brief a message that the device may have run should also drop and name the later
/// commands of its endpoint in the write.
TEST(HTTPWriteTask, DropsLaterCommandsOfMessageThatDeviceMayHaveRun) {
    const HeaterPump t(NO_RETRY);
    *t.answer = 500;
    x::telem::Frame fr(2);
    fr.emplace(1, x::telem::Series(std::vector{1.0, 2.0}));
    fr.emplace(
        2,
        x::telem::Series(std::vector{std::numeric_limits<double>::quiet_NaN(), 5.0})
    );
    ASSERT_NIL(t.sink->write(fr));
    EXPECT_EQ(t.bodies(), (std::vector<std::string>{R"({"heater":1,"pump":0})"}));
    EXPECT_TRUE(t.sink->held_warning().description.ends_with(
        " The task stopped sending the last commands on setpoint_1, setpoint_2. Check "
        "the device and whether it ran the commands, then send the commands again if "
        "it did not. Until you send them again, the next request of each endpoint "
        "sends the earlier commands on these channels. A field with no earlier "
        "command sends its default. With no default, the request waits for a new "
        "command of the field."
    )) << t.sink->held_warning().description;
    *t.answer = 200;
    t.pump(6);
    EXPECT_EQ(t.bodies().back(), R"({"heater":0,"pump":6})");
    EXPECT_EQ(t.warning(), "Dropped command");
}

/// @brief newer commands of another channel should not keep a command that waits for a
/// retry past its window.
TEST(HTTPWriteTask, NewerMessageKeepsWindowOfWaitingCommand) {
    const HeaterPump t(ONE_SECOND_WINDOW);
    *t.answer = 503;
    t.heater(1);
    std::this_thread::sleep_for(std::chrono::milliseconds(500));
    t.pump(5);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":5})");
    EXPECT_EQ(t.warning(), "Retrying command");
    std::this_thread::sleep_for(std::chrono::milliseconds(510));
    t.pump(6);
    EXPECT_EQ(t.bodies().back(), R"({"heater":0,"pump":6})");
    EXPECT_EQ(t.warning(), "Dropped command");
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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        SHORT_WINDOW
    );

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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        SHORT_WINDOW
    );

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
    auto cfg = write_config({
        endpoint("POST", "/api/a", 1),
        endpoint("POST", "/api/b", 2),
    });
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        SHORT_WINDOW
    );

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
    auto cfg = write_config({
        endpoint("POST", "/api/a", 1),
        endpoint("POST", "/api/b", 2),
    });
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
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
        bodies_for_path(server.received_requests(), "/api/a"),
        (std::vector<std::string>{
            R"({"value":1})",
            R"({"value":1})",
            R"({"value":2})",
        })
    );
}

/// @brief a retry on the wire that fails should not go out again after a write has a
/// newer command for its endpoint, even while the write still sends another endpoint.
TEST(HTTPWriteTask, NewerCommandEndsRetryWhileOtherEndpointSends) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/a",
                    .status_code = 503,
                    .delay = 100 * x::telem::MILLISECOND,
                    .remaining_failures = 1000,
                },
                {
                    .method = Method::POST,
                    .path = "/api/b",
                    .delay = 600 * x::telem::MILLISECOND,
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = write_config({
        endpoint("POST", "/api/a", 1),
        endpoint("POST", "/api/b", 2),
    });
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        RetryConfig{
            .initial_wait = x::telem::MILLISECOND,
            .max_wait = x::telem::MILLISECOND,
        }
    );

    send(*sink, 1, 1);
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return count_requests_for_path(server.received_requests(), "/api/a"); },
        size_t(2),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    x::telem::Frame newer(2);
    newer.emplace(synnax::channel::Key(1), x::telem::Series(2.0));
    newer.emplace(synnax::channel::Key(2), x::telem::Series(3.0));
    const auto before = count_requests_for_path(server.received_requests(), "/api/a");
    ASSERT_NIL(sink->write(newer));
    const auto bodies = bodies_for_path(server.received_requests(), "/api/a");
    // One more retry can start before the write does.
    EXPECT_LE(
        static_cast<size_t>(std::ranges::count(bodies, R"({"value":1})")),
        before + 1
    );
    EXPECT_EQ(bodies.back(), R"({"value":2})");
}

/// @brief a command that times out for the whole retry window should show a status
/// that names the endpoint, and the task should keep running.
TEST(HTTPWriteTask, ReportsCommandDroppedAfterRetryWindow) {
    x::breaker::Breaker cancel;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::PUT,
                .path = "/api/control",
                .delay = 500 * x::telem::MILLISECOND,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = write_config({endpoint("PUT", "/api/control", 1)});
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        RetryConfig{
            .initial_wait = 10 * x::telem::MILLISECOND,
            .max_wait = 10 * x::telem::MILLISECOND,
            .window = 100 * x::telem::MILLISECOND,
        },
        20 * x::telem::MILLISECOND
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
        x::breaker::Config{.name = "test"},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop_task([&] { write_task.stop("stop", true); });

    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return ctx->last_status().message; },
        std::string("Dropped command"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto dropped = ctx->snapshot().back();
    EXPECT_EQ(dropped.variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(dropped.details.running);
    const auto prefix = "PUT " + server.base_url() + "/api/control: ";
    EXPECT_EQ(dropped.description.rfind(prefix, 0), 0) << dropped.description;
    EXPECT_TRUE(dropped.description.ends_with(
        " The task stopped sending the last command on setpoint_1. Check the device "
        "and whether it ran the command, then send the command again if it did not. "
        "Until you send it again, the next request of the endpoint sends the earlier "
        "command on this channel. A field with no earlier command sends its "
        "default. With no default, the request waits for a new command of the "
        "field."
    )) << dropped.description;
    ASSERT_TRUE(write_task.stop("stop", true));
}

/// @brief it should drop a POST command that times out after it reached the device,
/// not send it again, since the device may have run it.
TEST(HTTPWriteTask, POSTTimeoutAfterSendIsNotResent) {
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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        NO_RETRY,
        20 * x::telem::MILLISECOND
    );

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Dropped command");
    EXPECT_NE(held.description.find(NOT_RESENT), std::string::npos) << held.description;
}

/// @brief it should drop a POST command that gets a 500, not send it again.
TEST(HTTPWriteTask, POST500IsNotResent) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 500,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Dropped command");
    EXPECT_NE(held.description.find(NOT_RESENT), std::string::npos) << held.description;
    EXPECT_EQ(server.received_requests().size(), 1);
}

/// @brief it should hold a PUT command that times out for a retry, since PUT is
/// idempotent.
TEST(HTTPWriteTask, PUTTimeoutIsResent) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::PUT,
                .path = "/api/control",
                .delay = 500 * x::telem::MILLISECOND,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = write_config({endpoint("PUT", "/api/control", 1)});
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        NO_RETRY,
        20 * x::telem::MILLISECOND
    );

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief it should hold a POST command of an idempotent endpoint that gets a 500 for
/// a retry.
TEST(HTTPWriteTask, IdempotentPOSTIsResent) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 500,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto ep = endpoint("POST", "/api/control", 1);
    ep.idempotent = true;
    auto cfg = write_config({ep});
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief it should send a command to an idempotent POST endpoint again, with its
/// body, when the device moved the endpoint with a 301.
TEST(HTTPWriteTask, IdempotentPOSTFollowsMovedEndpoint) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/old",
                    .status_code = 301,
                    .redirect_to = "/new",
                },
                {.method = Method::POST, .path = "/new"},
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto ep = endpoint("POST", "/old", 1);
    ep.idempotent = true;
    auto cfg = write_config({ep});
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_EQ(reqs[1].path, "/new");
    EXPECT_EQ(reqs[1].method, Method::POST);
    EXPECT_EQ(reqs[1].body, reqs[0].body);
}

/// @brief it should fail a command to a POST endpoint that the device moved with a
/// 301, and name the new path, without sending the command again.
TEST(HTTPWriteTask, POSTToMovedEndpointFails) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/old",
                    .status_code = 301,
                    .redirect_to = "/new",
                },
                {.method = Method::POST, .path = "/new"},
                {.method = Method::GET, .path = "/new"},
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = write_config({endpoint("POST", "/old", 1)});
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    const auto err = sink->write(frame);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);
    EXPECT_EQ(
        err.data(),
        "POST " + server.base_url() +
            "/old: the device moved the endpoint to /new (301 Moved Permanently). Set "
            "the endpoint path to it."
    );
    ASSERT_EQ(server.received_requests().size(), 1);
}

/// @brief it should mark an enabled endpoint idempotent when its method is, or when
/// the endpoint says so, and skip a disabled endpoint.
TEST(HTTPWriteTask, IdempotentEndpoints) {
    auto marked = endpoint("PATCH", "/marked", 5);
    marked.idempotent = true;
    auto disabled = endpoint("PUT", "/disabled", 6);
    disabled.disabled = true;
    const auto idempotent = idempotent_endpoints({
        endpoint("POST", "/post", 1),
        endpoint("PATCH", "/patch", 2),
        endpoint("PUT", "/put", 3),
        endpoint("DELETE", "/delete", 4),
        marked,
        disabled,
    });
    EXPECT_EQ(idempotent, (std::vector{false, false, true, true, true}));
}

/// @brief it should hold a POST command that gets a 408 or a 429 for a retry, since
/// the server did not act on it.
TEST(HTTPWriteTask, POST408And429AreResent) {
    for (const int code: {408, 429}) {
        testutil::Server server(
            testutil::ServerConfig{
                .routes = {{
                    .method = Method::POST,
                    .path = "/api/control",
                    .status_code = code,
                }},
            }
        );
        ASSERT_NIL(server.start());
        x::defer::defer stop_server([&server] { server.stop(); });
        auto cfg = single_endpoint_cfg();
        auto [sink, processor] = make_sink(cfg, server.base_url());

        x::telem::Frame frame;
        frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
        ASSERT_NIL(sink->write(frame));
        EXPECT_EQ(sink->held_warning().message, "Retrying command") << code;
    }
}

/// @brief it should hold a POST command that gets a 425 for a retry, since the server
/// did not act on it.
TEST(HTTPWriteTask, POST425IsResent) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 425,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Retrying command");
    EXPECT_EQ(held.description.find(NOT_RESENT), std::string::npos) << held.description;
}

/// @brief it should hold a POST command that never reached the device for a retry.
TEST(HTTPWriteTask, UnsentPOSTIsResent) {
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        "http://192.0.2.1:1",
        command_icd(),
        NO_RETRY,
        50 * x::telem::MILLISECOND
    );

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief it should drop a POST command whose connection resets after the device got
/// it, not stop the task or send it again, since the device may have run it.
TEST(HTTPWriteTask, POSTResetAfterSendIsNotResent) {
    testutil::HangupServer server(testutil::Hangup::RESET);
    ASSERT_NIL(server.start());
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Dropped command");
    EXPECT_NE(held.description.find(NOT_RESENT), std::string::npos) << held.description;
    EXPECT_EQ(server.requests(), 1);
}

/// @brief it should hold a PUT command that gets an empty reply for a retry, since PUT
/// is idempotent.
TEST(HTTPWriteTask, PUTEmptyReplyIsResent) {
    testutil::HangupServer server(testutil::Hangup::CLOSE);
    ASSERT_NIL(server.start());
    auto cfg = write_config({endpoint("PUT", "/api/control", 1)});
    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief it should drop a POST command whose retry gets a 500, not send it a third
/// time.
TEST(HTTPWriteTask, POSTRetryThat500sIsDropped) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/control",
                .status_code = 503,
                .remaining_failures = 1,
                .recovered_status_code = 500,
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        command_icd(),
        RetryConfig{
            .initial_wait = x::telem::MILLISECOND,
            .max_wait = x::telem::MILLISECOND,
        }
    );

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0}));
    ASSERT_NIL(sink->write(frame));
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return sink->held_warning().message; },
        std::string("Dropped command"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
    EXPECT_NE(sink->held_warning().description.find(NOT_RESENT), std::string::npos);
    EXPECT_EQ(server.received_requests().size(), 2);
}

/// @brief a 4xx should drop the later commands of its endpoint and stop the task once
/// the other endpoints send theirs.
TEST(HTTPWriteTask, ClientErrorStopsTaskAfterOtherEndpoints) {
    x::breaker::Breaker cancel;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/rejected",
                    .status_code = 400,
                    .response_body = R"({"error":"bad request"})",
                },
                {
                    .method = Method::POST,
                    .path = "/api/good",
                    .status_code = 200,
                    .response_body = R"({"status":"ok"})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    auto cfg = write_config({
        endpoint("POST", "/api/rejected", 1),
        endpoint("POST", "/api/good", 2),
    });
    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame first;
    first.emplace(synnax::channel::Key(1), x::telem::Series(std::vector{1.0, 2.0}));
    first.emplace(synnax::channel::Key(2), x::telem::Series(std::vector{3.0, 4.0}));
    reads->push_back(std::move(first));
    x::telem::Frame second;
    second.emplace(synnax::channel::Key(2), x::telem::Series(std::vector{5.0}));
    reads->push_back(std::move(second));

    synnax::task::Task task;
    task.key = x::uuid::create();
    auto ctx = std::make_shared<task::MockContext>(nullptr);
    common::WriteTask write_task(
        task,
        ctx,
        x::breaker::Config{.name = "test"},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1, 2}, reads)
    );
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop_task([&] { write_task.stop("stop", true); });

    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return ctx->last_status().message; },
        std::string("Failed to write commands"),
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto stopped = ctx->snapshot().back();
    EXPECT_EQ(stopped.variant, synnax::status::VARIANT_ERROR);
    EXPECT_FALSE(stopped.details.running);
    EXPECT_EQ(
        stopped.description,
        "POST " + server.base_url() +
            R"(/api/rejected returned 400: {"error":"bad request"})"
    );
    const auto reqs = server.received_requests();
    EXPECT_EQ(
        bodies_for_path(reqs, "/api/rejected"),
        (std::vector<std::string>{R"({"value":1})"})
    );
    EXPECT_EQ(
        bodies_for_path(reqs, "/api/good"),
        (std::vector<std::string>{R"({"value":3})", R"({"value":4})"})
    );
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

    auto ep1 = endpoint("POST", "/api/a", 1);
    auto ep2 = endpoint("POST", "/api/b", 2);
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    x::telem::Frame frame;
    frame.emplace(synnax::channel::Key(1), x::telem::Series(std::vector<double>{10.0}));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(std::vector<double>{20.0}));

    auto err = sink->write(frame);
    ASSERT_OCCURRED_AS(err, errors::CRITICAL_ERROR);

    auto reqs = server.received_requests();
    EXPECT_EQ(reqs.size(), 2);
}

namespace {
/// @brief creates a virtual float64 command channel.
synnax::channel::Channel create_command_channel(const synnax::Synnax &client) {
    synnax::channel::Channel ch{
        .name = make_unique_channel_name("cmd"),
        .data_type = x::telem::FLOAT64_T,
        .is_virtual = true,
    };
    EXPECT_NIL(client.channels.create(ch));
    return ch;
}

/// @brief creates an ICD whose message Setpoint holds a float field v at /v.
/// @returns a POST endpoint at path that sends the commands of ch as v.
::synnax::http::WriteEndpoint create_icd_endpoint(
    const synnax::Synnax &client,
    const std::string &path,
    const synnax::channel::Channel &ch
) {
    synnax::icd::FloatJSONField v;
    v.key = x::uuid::create();
    v.name = "v";
    v.pointer = "/v";
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "Setpoint";
    m.payload = synnax::icd::JSONPayload{.fields = {v}};
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.name = "Plant";
    ic.messages = {m};
    EXPECT_NIL(client.icds.create(ic));
    synnax::icd::ChannelWriteBinding b;
    b.field = v.key;
    b.channel = ch.key;
    ::synnax::http::WriteEndpoint ep;
    ep.key = path;
    ep.path = path;
    ep.icd = ic.key;
    ep.message = synnax::icd::WriteMessage{.message = m.key, .bindings = {b}};
    return ep;
}

/// @brief returns the payloads that w sends for fr.
std::vector<std::string> sent(driver::icd::Writer &w, const x::telem::Frame &fr) {
    std::vector<std::string> out;
    const auto [error, refused, _] = w.write(fr, [&](std::span<const std::uint8_t> p) {
        out.emplace_back(p.begin(), p.end());
        return x::errors::NIL;
    });
    EXPECT_NIL(error);
    EXPECT_NIL(refused);
    return out;
}
}

/// @brief it should build the writer of each endpoint from the message of its ICD.
TEST(HTTPWriteTask, BuildWritersSendsEachEndpoint) {
    const auto client = new_test_client();
    const auto first = create_command_channel(client);
    const auto second = create_command_channel(client);
    auto built = ASSERT_NIL_P(build_writers(
        client,
        {create_icd_endpoint(client, "/a", first),
         create_icd_endpoint(client, "/b", second)}
    ));
    std::vector<std::pair<synnax::channel::Key, std::string>> commands;
    commands.reserve(built.commands.size());
    for (const auto &ch: built.commands)
        commands.emplace_back(ch.key, ch.name);
    std::vector<std::pair<synnax::channel::Key, std::string>> want{
        {first.key, first.name},
        {second.key, second.name},
    };
    std::ranges::sort(want);
    EXPECT_EQ(commands, want);
    auto &writers = built.writers;
    ASSERT_EQ(writers.size(), 2);
    const x::telem::Frame fr(second.key, x::telem::Series(2.5));
    EXPECT_EQ(sent(writers[1], fr), (std::vector<std::string>{R"({"v":2.5})"}));
    EXPECT_TRUE(sent(writers[0], fr).empty());
}

/// @brief it should build no writer for a disabled endpoint and skip its checks.
TEST(HTTPWriteTask, BuildWritersSkipsDisabledEndpoint) {
    const auto client = new_test_client();
    const auto ch = create_command_channel(client);
    auto disabled = create_icd_endpoint(client, "/b", ch);
    disabled.disabled = true;
    disabled.icd = x::uuid::create();
    auto built = ASSERT_NIL_P(
        build_writers(client, {create_icd_endpoint(client, "/a", ch), disabled})
    );
    auto &writers = built.writers;
    ASSERT_EQ(writers.size(), 1);
    EXPECT_EQ(
        sent(writers[0], x::telem::Frame(ch.key, x::telem::Series(1.5))),
        (std::vector<std::string>{R"({"v":1.5})"})
    );
}

/// @brief it should reject an endpoint with no ICD or no message, and name it.
TEST(HTTPWriteTask, BuildWritersRejectsEndpointWithNoMessage) {
    const auto client = new_test_client();
    ::synnax::http::WriteEndpoint no_icd;
    no_icd.path = "/a";
    no_icd.message = synnax::icd::WriteMessage{.message = x::uuid::create()};
    auto no_message = create_icd_endpoint(client, "/a", create_command_channel(client));
    no_message.message.reset();
    for (const auto &ep: {no_icd, no_message}) {
        const auto err = build_writers(client, {ep}).second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_EQ(
            err.data(),
            "endpoint POST /a sends no message. Open the task and pick a message for "
            "it."
        );
    }
}

/// @brief it should refuse to configure a task with an endpoint that sends no message.
TEST(HTTPWriteTask, ConfigureRejectsEndpointWithNoMessage) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints", {{{"method", "PUT"}, {"path", "/api/setpoint"}}}},
    };
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto err = configure_write(
                         std::make_shared<task::MockContext>(client),
                         task,
                         std::make_shared<Processor>(),
                         secret::Reader(client, secret::Config{})
    )
                         .second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint PUT /api/setpoint sends no message. Open the task and pick a "
        "message for it."
    );
}

/// @brief it should reject an endpoint whose ICD does not exist.
TEST(HTTPWriteTask, BuildWritersRejectsMissingICD) {
    const auto client = new_test_client();
    ::synnax::http::WriteEndpoint ep;
    ep.path = "/a";
    ep.icd = x::uuid::create();
    ep.message = synnax::icd::WriteMessage{.message = x::uuid::create()};
    const auto err = build_writers(client, {ep}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint POST /a: ICD " + ep.icd->to_string() + " does not exist"
    );
}

/// @brief it should name an endpoint with an empty path as a new endpoint in an error.
TEST(HTTPWriteTask, BuildWritersNamesEndpointWithEmptyPath) {
    const auto client = new_test_client();
    ::synnax::http::WriteEndpoint ep;
    ep.icd = x::uuid::create();
    ep.message = synnax::icd::WriteMessage{.message = x::uuid::create()};
    const auto err = build_writers(client, {ep}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "new POST endpoint: ICD " + ep.icd->to_string() + " does not exist"
    );
}

/// @brief it should name the endpoint in an error that the writer of its message
/// returns, such as for a channel that does not exist.
TEST(HTTPWriteTask, BuildWritersNamesEndpointOfMessageError) {
    const auto client = new_test_client();
    synnax::channel::Channel missing;
    missing.key = 1;
    const auto err = build_writers(client, {create_icd_endpoint(client, "/a", missing)})
                         .second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint POST /a: message Setpoint: channel 1 does not exist"
    );
}

/// @brief it should give the name of each command channel, and nothing for another
/// channel.
TEST(HTTPWriteTask, NamesItsCommandChannels) {
    const WriteTaskSink sink(
        {{.key = 7, .name = "heater_cmd"}},
        std::make_shared<Processor>(),
        {},
        {},
        {}
    );
    EXPECT_EQ(sink.command_name(7), "heater_cmd");
    EXPECT_EQ(sink.command_name(8), std::nullopt);
}

/// @brief it should configure a task that writes to a stored server, and refuse one
/// whose server does not exist.
TEST(HTTPWriteTask, ConfigureResolvesServer) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_write_test_rack"))
    );
    const auto server = ASSERT_NIL_P(
        testutil::create_server(*client, rack.key, "http://localhost:1")
    );
    const auto ep = create_icd_endpoint(*client, "/a", create_command_channel(*client));
    const auto configure = [&](const x::uuid::UUID &key) {
        synnax::task::Task task;
        task.config = {
            {"device", key.to_string()},
            {"endpoints", x::json::json::array({ep.to_json()})},
        };
        return configure_write(
            std::make_shared<task::MockContext>(client),
            task,
            std::make_shared<Processor>(),
            secret::Reader(client, secret::Config{})
        );
    };
    auto [res, err] = configure(server.key);
    ASSERT_NIL(err);
    EXPECT_NE(res.task, nullptr);
    ASSERT_OCCURRED_AS_P(configure(x::uuid::create()), x::errors::NOT_FOUND);
}
}
