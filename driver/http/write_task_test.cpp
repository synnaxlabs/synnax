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

#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "client/cpp/http/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/fs/fs.h"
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
#include "driver/secret/testutil/testutil.h"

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

/// @brief Command is a write endpoint and the ICD that holds its message.
struct Command {
    WriteEndpoint endpoint;
    synnax::icd::ICD ic;
};

/// @returns an endpoint that sends the commands of float64 channel ch to the first
/// field of the message of ic. Its ICD is a copy of ic whose message sends a request
/// of method to path.
Command endpoint(
    const std::string &method,
    const std::string &path,
    const synnax::channel::Key ch,
    const synnax::icd::ICD &ic = command_icd()
) {
    Command c{.ic = ic};
    c.ic.key = x::uuid::create();
    auto &m = c.ic.messages[0];
    m.key = x::uuid::create();
    m.http = synnax::icd::HTTPRequest{.method = method, .path = path};
    synnax::icd::ChannelWriteBinding b;
    b.field = std::visit(
        [](const auto &p) { return synnax::icd::base(p.fields[0]).key; },
        m.payload
    );
    b.channel = ch;
    c.endpoint.key = path;
    c.endpoint.icd = c.ic.key;
    c.endpoint.message = synnax::icd::WriteMessage{.message = m.key, .bindings = {b}};
    return c;
}

/// @brief Config is the config of a write task and the ICD of each of its endpoints.
struct Config {
    WriteTaskConfig task;
    std::vector<synnax::icd::ICD> icds;

    /// @brief adds the endpoint and the ICD of c.
    void add(Command c) {
        this->task.endpoints.push_back(std::move(c.endpoint));
        this->icds.push_back(std::move(c.ic));
    }
};

/// @returns the config of a write task on a new device that sends commands.
Config write_config(std::vector<Command> commands) {
    Config cfg;
    cfg.task.device = x::uuid::create();
    for (auto &c: commands)
        cfg.add(std::move(c));
    return cfg;
}

/// @brief adds a parameter named name in location to the message of c, and a binding
/// of c that gives it value.
void bind(
    Command &c,
    const std::string &name,
    const std::string &location,
    const std::string &value
) {
    synnax::icd::HTTPParameter p;
    p.key = x::uuid::create();
    p.name = name;
    p.location = location;
    c.ic.messages[0].http.value().parameters.push_back(p);
    synnax::icd::ValueWriteBinding b;
    b.field = p.key;
    b.value = synnax::icd::StringWriteValue{.value = value};
    c.endpoint.message.value().bindings.emplace_back(b);
}

/// @brief retries that never come due within a test.
const RetryConfig NO_RETRY{.initial_wait = 3600 * x::telem::SECOND};

/// @brief the note that a dropped command was not sent again because of its method.
const std::string NOT_RESENT = "the endpoint is not idempotent.";

/// @returns a frame that holds the values of each float64 command channel.
x::telem::Frame commands(
    const std::vector<std::pair<synnax::channel::Key, std::vector<double>>> &values
) {
    x::telem::Frame fr;
    for (const auto &[key, v]: values)
        fr.emplace(key, x::telem::Series(v));
    return fr;
}

/// @brief sends v on channel ch.
void send(WriteTaskSink &sink, const synnax::channel::Key ch, const double v) {
    x::telem::Frame fr(ch, x::telem::Series(v));
    ASSERT_NIL(sink.write(fr));
}

/// @brief sends v on channel 1 and expects the endpoint to refuse it: the task goes on,
/// and the held warning starts with refusal.
void expect_refused(WriteTaskSink &sink, const double v, const std::string &refusal) {
    ASSERT_NO_FATAL_FAILURE(send(sink, 1, v));
    const auto held = sink.held_warning();
    EXPECT_EQ(held.message, "Dropped command");
    EXPECT_TRUE(held.description.starts_with(
        refusal + " The task stopped sending the last command on setpoint_1."
    )) << held.description;
}

/// @brief waits until the held warning of sink has message.
void wait_for_warning(WriteTaskSink &sink, const std::string &message) {
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return sink.held_warning().message; },
        message,
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
}

/// @brief waits until server has received count requests.
void wait_for_requests(const testutil::Server &server, const size_t count) {
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return server.received_requests().size(); },
        count,
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
}

/// @brief waits until the last status of ctx has message.
void wait_for_status(task::MockContext &ctx, const std::string &message) {
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return ctx.last_status().message; },
        message,
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );
}

/// @brief builds and starts a WriteTaskSink that sends the enabled endpoints of cfg
/// to the server at base_url, as configure_write builds it. Each command channel is a
/// float64 channel.
std::pair<std::unique_ptr<WriteTaskSink>, std::shared_ptr<Processor>> make_sink(
    const Config &cfg,
    const std::string &base_url,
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
    driver::icd::Resources resources{.icds = cfg.icds};
    for (const auto &ep: cfg.task.endpoints)
        for (const auto &b: ep.message.value().bindings)
            if (const auto *cb = std::get_if<synnax::icd::ChannelWriteBinding>(&b))
                resources.channels[cb->channel] = {
                    .key = cb->channel,
                    .name = "setpoint_" + std::to_string(cb->channel),
                    .data_type = x::telem::FLOAT64_T,
                };
    auto built = ASSERT_NIL_P(build_writers(resources, cfg.task.endpoints));
    auto processor = std::make_shared<Processor>();
    auto sink = std::make_unique<WriteTaskSink>(
        built.commands,
        processor,
        [requests = device::build_requests(conn, built.requests)] {
            return std::make_pair(requests, x::errors::NIL);
        },
        std::move(built.writers),
        idempotent_endpoints(built.requests),
        retry
    );
    x::breaker::Breaker cancel;
    EXPECT_NIL(sink->start("", cancel));
    return {std::move(sink), std::move(processor)};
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
    auto cfg = write_config({endpoint("POST", "/api/control", 1, ic)});
    auto [sink, processor] = make_sink(cfg, server.base_url());
    auto frame = commands({{1, {42.5}}});
    EXPECT_NIL(sink->write(frame));
    const auto reqs = server.received_requests();
    EXPECT_EQ(reqs.size(), 1);
    return reqs.at(0);
}

/// @returns a POST route at path that answers with status_code and body.
testutil::Route post_route(
    const std::string &path,
    const int status_code = 200,
    const std::string &body = R"({"status":"ok"})"
) {
    return {
        .method = Method::POST,
        .path = path,
        .status_code = status_code,
        .response_body = body,
    };
}

/// @brief a server with one POST route at /api/control. route sets how it answers,
/// and by default it answers with an ok status.
testutil::ServerConfig
control_server(testutil::Route route = {.response_body = R"({"status":"ok"})"}) {
    route.method = Method::POST;
    route.path = "/api/control";
    return testutil::ServerConfig{.routes = {std::move(route)}};
}

/// @brief config for one POST endpoint at /api/control that sends channel 1.
Config single_endpoint_cfg() {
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

        x::errors::Error set_channels(
            const std::vector<synnax::channel::Key> &,
            const synnax::framer::Units &
        ) override {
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

/// @brief a route that fails the first request with 503, then refuses each request
/// with 404.
const testutil::Route RETRY_CLIENT_ERROR{
    .status_code = 503,
    .remaining_failures = 1,
    .recovered_status_code = 404,
};

/// @brief returns a streamer factory that gives one command of value on channel 1.
std::shared_ptr<pipeline::StreamerFactory> command_streamer(const double value) {
    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->emplace_back(synnax::channel::Key(1), x::telem::Series(value));
    return pipeline::testutil::simple_streamer_factory({1}, reads);
}

/// @brief creates a write task on ctx that sends the commands of streamers to sink.
std::unique_ptr<common::WriteTask> create_write_task(
    const std::shared_ptr<task::MockContext> &ctx,
    std::unique_ptr<WriteTaskSink> sink,
    const std::shared_ptr<pipeline::StreamerFactory> &streamers,
    const x::breaker::Config &breaker = {.name = "test"}
) {
    return std::make_unique<common::WriteTask>(
        synnax::task::Task{.key = x::uuid::create()},
        ctx,
        breaker,
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        streamers
    );
}

/// @brief starts a write task on sink that gets one command of value on channel 1.
std::unique_ptr<common::WriteTask> start_task(
    std::unique_ptr<WriteTaskSink> sink,
    const double value,
    x::breaker::Breaker &cancel
) {
    auto write_task = create_write_task(
        std::make_shared<task::MockContext>(nullptr),
        std::move(sink),
        command_streamer(value)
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
             {"key", "a"},
             {"disabled", true},
         }}},
    };
    ASSERT_OCCURRED_AS_P(WriteTaskConfig::parse(task), x::errors::VALIDATION);
}

/// @brief it should read the message of an endpoint and the values that it binds.
TEST(HTTPWriteTask, ParseConfigReadsMessage) {
    const auto message = x::uuid::create();
    const auto field = x::uuid::create();
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints",
         {{
             {"key", "a"},
             {"message",
              {{"message", message.to_string()},
               {"bindings",
                {{{"type", "value"},
                  {"field", field.to_string()},
                  {"value", {{"type", "string"}, {"value", "pump"}}}}}}}},
         }}},
    };
    const auto cfg = ASSERT_NIL_P(WriteTaskConfig::parse(task));
    ASSERT_EQ(cfg.endpoints.size(), 1);
    const auto &wm = cfg.endpoints[0].message.value();
    EXPECT_EQ(wm.message, message);
    ASSERT_EQ(wm.bindings.size(), 1);
    const auto &b = std::get<synnax::icd::ValueWriteBinding>(wm.bindings[0]);
    EXPECT_EQ(b.field, field);
    EXPECT_EQ(std::get<synnax::icd::StringWriteValue>(b.value).value, "pump");
}

/// @brief it should POST a numeric channel value to the server.
TEST(HTTPWriteTask, POSTNumericValue) {
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());

    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    send(*sink, 1, 42.5);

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

/// @brief it should warn about a command that got a 4xx response, quoting the start of
/// the body on one line.
TEST(HTTPWriteTask, Error4xxResponse) {
    const auto body = "bad\nrequest" + std::string(MAX_BODY_EXCERPT_SIZE, 'x');
    testutil::Server server(control_server({
        .status_code = 400,
        .response_body = body,
    }));
    ASSERT_NIL(server.start());

    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());
    expect_refused(
        *sink,
        42.0,
        "POST " + server.base_url() + "/api/control returned 400: bad\\nrequest" +
            std::string(MAX_BODY_EXCERPT_SIZE - 11, 'x') + "..."
    );
}

/// @brief it should go on after each status code that is not temporary, and send the
/// refused command only once.
TEST(HTTPWriteTask, KeepsRunningAfterEachRefusalCode) {
    for (const auto code: {400, 401, 403, 404, 405, 409, 422, 501, 505}) {
        SCOPED_TRACE(code);
        testutil::Server server(
            control_server({.status_code = code, .remaining_failures = 1})
        );
        ASSERT_NIL(server.start());
        auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());
        expect_refused(
            *sink,
            1.0,
            "POST " + server.base_url() + "/api/control returned " +
                std::to_string(code) + "."
        );
        send(*sink, 1, 2.0);
        EXPECT_TRUE(sink->held_warning().empty());
        EXPECT_EQ(
            bodies_for_path(server.received_requests(), "/api/control"),
            (std::vector<std::string>{R"({"value":1})", R"({"value":2})"})
        );
    }
}

/// @brief it should go on after a command whose response is too large to read.
TEST(HTTPWriteTask, KeepsRunningAfterResponseThatIsTooLarge) {
    testutil::Server server(control_server({
        .response_body = std::string(DEFAULT_MAX_RESPONSE_SIZE + 1, 'a'),
    }));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        single_endpoint_cfg(),
        server.base_url(),
        NO_RETRY,
        30 * x::telem::SECOND
    );
    send(*sink, 1, 1.0);
    const auto warning = sink->held_warning();
    EXPECT_EQ(warning.message, "Could not read answer");
    EXPECT_EQ(
        warning.description,
        "POST " + server.base_url() +
            "/api/control: response body is larger than the max_response_size of the "
            "device. The device accepted the command, so do not send it again."
    );
    send(*sink, 1, 2.0);
    EXPECT_EQ(server.received_requests().size(), 2);
}

/// @brief it should go on after a command that failed because the server refused the
/// TLS connection, which has no client certificate.
TEST(HTTPWriteTask, KeepsRunningAfterTLSFailure) {
    const std::string cert_path = "driver/http/testutil/test_cert.pem";
    auto cfg = control_server();
    cfg.secure = true;
    cfg.cert_path = cert_path;
    cfg.key_path = "driver/http/testutil/test_key.pem";
    cfg.client_ca_path = cert_path;
    testutil::Server server(cfg);
    ASSERT_NIL(server.start());
    const auto url = server.base_url();
    auto [sink, processor] = make_sink(single_endpoint_cfg(), url);
    for (const auto v: {1.0, 2.0}) {
        send(*sink, 1, v);
        const auto held = sink->held_warning();
        EXPECT_EQ(held.message, "Dropped command");
        EXPECT_TRUE(held.description.starts_with("POST " + url + "/api/control: "))
            << held.description;
    }
    EXPECT_TRUE(server.received_requests().empty());
}

/// @brief it should count a 4xx whose response ends early as a refusal: drop the
/// command, warn with the status code, and send the next command, also to an idempotent
/// endpoint.
TEST(HTTPWriteTask, KeepsRunningAfterCutRefusal) {
    for (const std::string method: {"POST", "PUT"}) {
        SCOPED_TRACE(method);
        testutil::HangupServer server(
            testutil::Hangup::CLOSE,
            {.cut_answer = "HTTP/1.1 400 Bad Request\r\nContent-Length: 10\r\n\r\nabc"}
        );
        ASSERT_NIL(server.start());
        auto cfg = write_config({endpoint(method, "/api/control", 1)});
        auto [sink, processor] = make_sink(cfg, server.base_url());
        for (const std::size_t count: {1, 2}) {
            expect_refused(
                *sink,
                static_cast<double>(count),
                method + " " + server.base_url() + "/api/control returned 400: abc."
            );
            EXPECT_EQ(server.requests(), count);
        }
    }
}

/// @brief it should count a 4xx whose body does not come in time as a refusal: drop the
/// command and never send it again, also to an idempotent endpoint.
TEST(HTTPWriteTask, KeepsRunningAfterRefusalWhoseAnswerTimesOut) {
    for (const auto method: {Method::POST, Method::PUT}) {
        const std::string name = method == Method::POST ? "POST" : "PUT";
        SCOPED_TRACE(name);
        testutil::Server server(
            testutil::ServerConfig{
                .routes = {{
                    .method = method,
                    .path = "/api/control",
                    .status_code = 400,
                    .response_body = "denied",
                    .body_delay = 30 * x::telem::SECOND,
                }}
            }
        );
        ASSERT_NIL(server.start());
        auto cfg = write_config({endpoint(name, "/api/control", 1)});
        auto [sink, processor] = make_sink(cfg, server.base_url());
        for (const std::size_t count: {1, 2}) {
            expect_refused(
                *sink,
                static_cast<double>(count),
                name + " " + server.base_url() + "/api/control returned 400."
            );
            EXPECT_EQ(server.received_requests().size(), count);
        }
    }
}

/// @brief it should hold a command for a retry when a 503 arrives and the HTTPS
/// connection ends partway through the body, as after a whole 503.
TEST(HTTPWriteTask, RetriesAfterCut503OverHTTPS) {
    for (const std::string method: {"POST", "PUT"}) {
        SCOPED_TRACE(method);
        testutil::HangupServer server(
            testutil::Hangup::CLOSE,
            {
                .cut_answer = "HTTP/1.1 503 Service Unavailable\r\n"
                              "Content-Length: 10\r\n\r\nabc",
                .cert_path = "driver/http/testutil/test_cert.pem",
                .key_path = "driver/http/testutil/test_key.pem",
            }
        );
        ASSERT_NIL(server.start());
        auto cfg = write_config({endpoint(method, "/api/control", 1)});
        auto [sink, processor] = make_sink(cfg, server.base_url());
        send(*sink, 1, 1.0);
        EXPECT_EQ(sink->held_warning().message, "Retrying command");
        EXPECT_EQ(server.requests(), 1);
    }
}

/// @brief it should log the status code and the body that the device answered to a
/// command it accepted.
TEST(HTTPWriteTask, LogsAnswerOfAcceptedCommand) {
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());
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
    testutil::Server server(control_server({
        .status_code = 400,
        .response_body = "bad request",
    }));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());
    common::InfoSink log;
    x::breaker::Breaker cancel;
    const auto write_task = start_task(std::move(sink), 42.0, cancel);
    ASSERT_EVENTUALLY_EQ(log.count("sent setpoint_1=42: Dropped command: "), 1);
    EXPECT_EQ(
        log.count(
            "; device answered: POST " + server.base_url() +
            "/api/control 400 bad request"
        ),
        1
    );
    write_task->stop("stop", true);
}

/// @brief it should show both warnings when the device refuses one command of a write
/// and another has a unit that does not convert, and send no request for the second.
TEST(HTTPWriteTask, ShowsRefusedAndForeignCommands) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {.method = Method::POST, .path = "/api/a", .status_code = 400},
                {.method = Method::POST, .path = "/api/b"},
            }
        }
    );
    ASSERT_NIL(server.start());
    auto cfg = write_config({
        endpoint("POST", "/api/a", 1),
        endpoint("POST", "/api/b", 2),
    });
    auto [sink, processor] = make_sink(cfg, server.base_url());
    const auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(commands({{1, {1.0}}}));
    x::telem::Series volts(2.0);
    volts.unit_key = 6;
    reads->back().emplace(2, std::move(volts));
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    common::WriteTask write_task(
        synnax::task::Task{
            .key = x::uuid::create(),
            .channel_slots = std::vector<
                synnax::task::ChannelSlot>{{.channel = 2, .unit = "bar"}},
        },
        ctx,
        x::breaker::Config{.name = "test"},
        std::move(sink),
        std::make_shared<pipeline::testutil::WriterFactory>(),
        pipeline::testutil::simple_streamer_factory({1, 2}, reads)
    );
    x::breaker::Breaker cancel;
    ASSERT_TRUE(write_task.start("start", cancel));
    x::defer::defer stop([&] { write_task.stop("", false); });
    ASSERT_NO_FATAL_FAILURE(wait_for_status(*ctx, "Dropped command"));
    const auto description = ctx->last_status().description;
    EXPECT_TRUE(
        description.starts_with("POST " + server.base_url() + "/api/a returned 400")
    ) << description;
    EXPECT_TRUE(description.ends_with(
        " The unit of the last command on setpoint_2 does not convert to bar."
    )) << description;
    ASSERT_EQ(server.received_requests().size(), 1);
    EXPECT_EQ(server.received_requests().front().path, "/api/a");
}

/// @brief it should name a rejected request without the API key in its query.
TEST(HTTPWriteTask, RejectionLeavesOutQueryAPIKey) {
    testutil::Server server(control_server({
        .status_code = 401,
        .response_body = "denied",
    }));
    ASSERT_NIL(server.start());
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        NO_RETRY,
        x::telem::SECOND,
        {{"api_key", "hunter2"}}
    );
    expect_refused(
        *sink,
        42.0,
        "POST " + server.base_url() + "/api/control returned 401: denied."
    );
}

/// @brief it should name a failed request without the API key in its query.
TEST(HTTPWriteTask, FailureLeavesOutQueryAPIKey) {
    testutil::Server server(control_server({.delay = 2 * x::telem::SECOND}));
    ASSERT_NIL(server.start());
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        NO_RETRY,
        100 * x::telem::MILLISECOND,
        {{"api_key", "hunter2"}}
    );
    send(*sink, 1, 42.0);
    const auto description = sink->held_warning().description;
    EXPECT_NE(
        description.find("POST " + server.base_url() + "/api/control: "),
        std::string::npos
    );
    EXPECT_EQ(description.find("hunter2"), std::string::npos);
}

/// @brief it should hold a command that gets a 503 response for a retry.
TEST(HTTPWriteTask, Error5xxResponse) {
    testutil::Server server(control_server({
        .status_code = 503,
        .response_body = R"({"error":"internal error"})",
    }));
    ASSERT_NIL(server.start());

    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    send(*sink, 1, 42.0);
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief it should fire multiple endpoints independently.
TEST(HTTPWriteTask, MultipleEndpointsFireIndependently) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                post_route("/api/temp"),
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

    auto ep1 = endpoint("POST", "/api/temp", 1);
    auto ep2 = endpoint("PUT", "/api/pressure", 2);
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    // Send command to only the first endpoint.
    send(*sink, 1, 25.0);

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

    auto ep1 = endpoint("POST", "/api/temp", 1);
    auto ep2 = endpoint("POST", "/api/pressure", 2);
    auto ep3 = endpoint("POST", "/api/humidity", 3);
    auto cfg = write_config({ep1, ep2, ep3});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto frame = commands({{1, {25.0}}, {2, {101.3}}, {3, {60.0}}});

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
                post_route("/api/good"),
                post_route("/api/bad", 503, R"({"error":"internal"})"),
            },
        }
    );
    ASSERT_NIL(server.start());

    auto ep1 = endpoint("POST", "/api/good", 1);
    auto ep2 = endpoint("POST", "/api/bad", 2);
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto frame = commands({{1, {10.0}}, {2, {20.0}}});

    ASSERT_NIL(sink->write(frame));
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Retrying command");
    EXPECT_NE(held.description.find("/api/bad"), std::string::npos)
        << "Expected failing endpoint path in warning. Got: " << held.description;

    auto reqs = server.received_requests();
    EXPECT_EQ(count_requests_for_path(reqs, "/api/good"), 1);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/bad"), 1);
}

/// @brief it should name each failed request and each dropped channel in the warning
/// when each endpoint of a parallel batch fails.
TEST(HTTPWriteTask, ParallelBatchAllFailures) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                post_route("/api/client-err", 400, R"({"error":"bad request"})"),
                post_route("/api/server-err", 500, R"({"error":"internal"})"),
            },
        }
    );
    ASSERT_NIL(server.start());

    auto ep1 = endpoint("POST", "/api/client-err", 1);
    auto ep2 = endpoint("POST", "/api/server-err", 2);
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto frame = commands({{1, {10.0}}, {2, {20.0}}});
    ASSERT_NIL(sink->write(frame));
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Dropped commands");
    for (const std::string part:
         {"/api/client-err returned 400",
          "/api/server-err returned 500",
          "on setpoint_1, setpoint_2."})
        EXPECT_NE(held.description.find(part), std::string::npos) << held.description;

    auto reqs = server.received_requests();
    EXPECT_EQ(count_requests_for_path(reqs, "/api/client-err"), 1);
    EXPECT_EQ(count_requests_for_path(reqs, "/api/server-err"), 1);
}

/// @brief it should send one request per sample of a series, in sample order.
TEST(HTTPWriteTask, OneRequestPerSampleInOrder) {
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());

    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    auto frame = commands({{1, {1.0, 2.0, 3.0, 4.0, 5.0}}});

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

    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    for (int i = 1; i <= 5; i++) {
        auto frame = commands({{1, {static_cast<double>(i * 10)}}});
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

    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    // First write should succeed.
    send(*sink, 1, 10.0);

    // Stop the server to simulate an unreachable error.
    server.stop();

    send(*sink, 1, 20.0);

    // Restart the same server on the same port and verify recovery.
    server.clear_requests();
    ASSERT_NIL(server.start());

    send(*sink, 1, 30.0);

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["value"].get<double>(), 30.0, 0.001);
}

/// @brief it should send the other endpoints in a frame when one value is NaN.
TEST(HTTPWriteTask, NaNSkipsOnlyItsEndpoint) {
    testutil::Server server({.routes = {post_route("/api/other")}});
    ASSERT_NIL(server.start());
    auto cfg = single_endpoint_cfg();
    cfg.add(endpoint("POST", "/api/other", 2));
    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto frame = commands(
        {{1, {std::numeric_limits<double>::quiet_NaN()}}, {2, {2.5}}}
    );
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
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    auto bad = commands({{1, {std::numeric_limits<double>::quiet_NaN()}}});
    reads->push_back(std::move(bad));
    auto good = commands({{1, {3.5}}});
    reads->push_back(std::move(good));

    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    // A breaker wait would outlast the timeout below, so the test fails if the skipped
    // command engages the breaker.
    const auto write_task = create_write_task(
        ctx,
        std::move(sink),
        pipeline::testutil::simple_streamer_factory({1}, reads),
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND}
    );
    ASSERT_TRUE(write_task->start("start", cancel));
    x::defer::defer stop_task([&] { write_task->stop("stop", true); });

    ASSERT_NO_FATAL_FAILURE(wait_for_requests(server, 1));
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
    ASSERT_TRUE(write_task->stop("stop", true));
}

/// @brief it should skip disabled endpoints and only send to enabled ones.
TEST(HTTPWriteTask, DisabledEndpointSkipped) {
    testutil::Server server(
        {.routes = {post_route("/api/active"), post_route("/api/inactive")}}
    );
    ASSERT_NIL(server.start());

    auto ep1 = endpoint("POST", "/api/active", 1);
    auto ep2 = endpoint("POST", "/api/inactive", 2);
    ep2.endpoint.disabled = true;
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    // Send commands for both channels.
    auto frame = commands({{1, {10.0}}, {2, {20.0}}});

    ASSERT_NIL(sink->write(frame));

    // Only the enabled endpoint should have received a request.
    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].path, "/api/active");
    auto body = x::json::json::parse(reqs[0].body);
    EXPECT_NEAR(body["value"].get<double>(), 10.0, 0.001);
}

/// @brief it should send the value of each header parameter of the message.
TEST(HTTPWriteTask, EndpointHeaders) {
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());

    auto ep = endpoint("POST", "/api/control", 1);
    bind(ep, "X-Custom", synnax::icd::HTTP_PARAMETER_LOCATION_HEADER, "test-val");
    auto cfg = write_config({ep});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    send(*sink, 1, 42.5);

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    auto hdr = reqs[0].headers.find("X-Custom");
    ASSERT_NE(hdr, reqs[0].headers.end());
    EXPECT_EQ(hdr->second, "test-val");
}

/// @brief it should send the value of each query parameter of the message: the value
/// of its binding, or else its default. A repeated name sends each value.
TEST(HTTPWriteTask, EndpointQueryParams) {
    testutil::Server server(control_server());
    ASSERT_NIL(server.start());

    auto ep = endpoint("POST", "/api/control", 1);
    bind(ep, "key", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY, "b");
    bind(ep, "key", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY, "a");
    ep.ic.messages[0].http.value().parameters.push_back({
        .key = x::uuid::create(),
        .name = "verbose",
        .location = synnax::icd::HTTP_PARAMETER_LOCATION_QUERY,
        .default_ = "true",
    });

    auto cfg = write_config({ep});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    send(*sink, 1, 42.5);

    auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(
        reqs[0].query_params,
        (std::multimap<std::string, std::string>{
            {"key", "b"},
            {"key", "a"},
            {"verbose", "true"},
        })
    );
}

/// @brief an endpoint that fails for a moment should send its first command once and
/// hold its latest command for a retry, while the other endpoints send each command
/// once.
TEST(HTTPWriteTask, FailingEndpointHoldsItsLatestCommand) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                post_route("/api/good"),
                post_route("/api/bad", 503, R"({"error":"busy"})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    auto cfg = write_config({
        endpoint("POST", "/api/good", 1),
        endpoint("POST", "/api/bad", 2),
    });
    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto frame = commands({{1, {1.0, 2.0, 3.0}}, {2, {4.0, 5.0, 6.0}}});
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
                post_route("/api/a", 503, R"({"error":"internal"})"),
                post_route("/api/b", 503, R"({"error":"internal"})"),
            },
        }
    );
    ASSERT_NIL(server.start());

    auto ep1 = endpoint("POST", "/api/a", 1);
    auto ep2 = endpoint("POST", "/api/b", 2);
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto frame = commands({{1, {10.0}}, {2, {20.0}}});

    ASSERT_NIL(sink->write(frame));

    auto reqs = server.received_requests();
    EXPECT_EQ(reqs.size(), 2);
}

/// @brief it should send a command again after a 503, until the endpoint accepts it.
TEST(HTTPWriteTask, RetriesCommandAfterTemporaryFailure) {
    testutil::Server server(control_server({
        .status_code = 503,
        .response_body = R"({"error":"busy"})",
        .remaining_failures = 2,
    }));
    ASSERT_NIL(server.start());
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{
            .initial_wait = x::telem::MILLISECOND,
            .max_wait = x::telem::MILLISECOND,
        }
    );

    x::breaker::Breaker cancel;
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    // One command and no later ones, as an Arc sends when a stage starts.
    const auto write_task = create_write_task(
        ctx,
        std::move(sink),
        command_streamer(1.0)
    );
    common::InfoSink log;
    ASSERT_TRUE(write_task->start("start", cancel));
    x::defer::defer stop_task([&] { write_task->stop("stop", true); });

    ASSERT_NO_FATAL_FAILURE(wait_for_requests(server, 3));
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
    ASSERT_TRUE(write_task->stop("stop", true));
}

/// @brief a newer command for an endpoint should replace the command that waits for a
/// retry, so the endpoint never gets the older command after the newer one.
TEST(HTTPWriteTask, NewerCommandReplacesRetry) {
    testutil::Server server(control_server({
        .status_code = 503,
        .remaining_failures = 1,
    }));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    send(*sink, 1, 1.0);
    EXPECT_EQ(sink->held_warning().message, "Retrying command");

    send(*sink, 1, 2.0);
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
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    send(*sink, 1, 1.0);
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
    auto cfg = write_config({
        endpoint("POST", "/api/a", 1),
        endpoint("POST", "/api/b", 2),
    });
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    x::telem::Frame frame(2);
    frame.emplace(synnax::channel::Key(1), x::telem::Series(1.0));
    frame.emplace(synnax::channel::Key(2), x::telem::Series(1.0));
    ASSERT_NIL(sink->write(frame));
    ASSERT_NO_FATAL_FAILURE(wait_for_requests(server, 3));
    const auto start = x::telem::Timestamp::now();
    ASSERT_NIL(sink->stop());
    EXPECT_GE(x::telem::Timestamp::now() - start, delay / 2);
    EXPECT_EQ(server.received_requests().size(), 3);
}

/// @brief it should drop a command whose retry gets a 4xx, warn, and send the next
/// command.
TEST(HTTPWriteTask, RetryClientErrorDropsCommand) {
    testutil::Server server(control_server(RETRY_CLIENT_ERROR));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        single_endpoint_cfg(),
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    send(*sink, 1, 1.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*sink, "Dropped command"));
    EXPECT_TRUE(sink->held_warning().description.starts_with(
        "POST " + server.base_url() + "/api/control returned 404"
    )) << sink->held_warning().description;
    send(*sink, 1, 2.0);
    EXPECT_EQ(
        bodies_for_path(server.received_requests(), "/api/control"),
        (std::vector<std::string>{
            R"({"value":1})",
            R"({"value":1})",
            R"({"value":2})",
        })
    );
}

/// @brief it should log a retry that the device refused as a dropped command, and send
/// the next command.
TEST(HTTPWriteTask, LogsRetryClientErrorAsDroppedCommand) {
    testutil::Server server(control_server(RETRY_CLIENT_ERROR));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        single_endpoint_cfg(),
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );
    common::InfoSink log;
    const auto commands = std::make_shared<Commands>();
    const auto write_task = create_write_task(
        std::make_shared<task::MockContext>(nullptr),
        std::move(sink),
        Commands::factory(commands)
    );
    x::breaker::Breaker cancel;
    ASSERT_TRUE(write_task->start("start", cancel));
    x::defer::defer stop_task([&] { write_task->stop("stop", true); });
    commands->send(1.0);
    ASSERT_EVENTUALLY_EQ(log.count("dropped a command: "), 1);
    commands->send(2.0);
    ASSERT_EVENTUALLY_EQ(log.count("sent setpoint_1=2: Dropped command: "), 1);
    EXPECT_EQ(server.received_requests().size(), 3);
}

/// @brief it should return no error from a flush after a retry got a 4xx, since the
/// task already warned about the dropped command.
TEST(HTTPWriteTask, FlushAfterRetryClientErrorSucceeds) {
    testutil::Server server(control_server(RETRY_CLIENT_ERROR));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        single_endpoint_cfg(),
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    send(*sink, 1, 1.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_requests(server, 2));
    ASSERT_NIL(sink->flush());
}

/// @brief it should show a warning that names the request while the task runs after a
/// retry gets a 4xx, and then stop with no error.
TEST(HTTPWriteTask, RetryClientErrorShowsWarningUntilStop) {
    x::breaker::Breaker cancel;
    testutil::Server server(control_server(RETRY_CLIENT_ERROR));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        single_endpoint_cfg(),
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto write_task = create_write_task(
        ctx,
        std::move(sink),
        command_streamer(1.0),
        x::breaker::Config{.name = "test", .base_interval = 30 * x::telem::SECOND}
    );
    ASSERT_TRUE(write_task->start("start", cancel));
    x::defer::defer stop_task([&] { write_task->stop("stop", true); });

    ASSERT_NO_FATAL_FAILURE(wait_for_status(*ctx, "Dropped command"));
    const auto dropped = ctx->last_status();
    EXPECT_EQ(dropped.variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(dropped.details.running);
    const auto prefix = "POST " + server.base_url() + "/api/control returned 404";
    EXPECT_TRUE(dropped.description.starts_with(prefix)) << dropped.description;
    ASSERT_TRUE(write_task->stop("stop", true));
    const auto stopped = ctx->snapshot().back();
    EXPECT_EQ(stopped.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_FALSE(stopped.details.running);
}

/// @brief retries that end at the first retry that fails.
const RetryConfig SHORT_WINDOW{
    .initial_wait = x::telem::MILLISECOND,
    .max_wait = x::telem::MILLISECOND,
    .window = x::telem::MILLISECOND,
};

/// @brief a dropped command should show until the endpoint accepts a later command.
TEST(HTTPWriteTask, AcceptedCommandClearsDroppedCommand) {
    testutil::Server server(control_server({
        .status_code = 503,
        .remaining_failures = 2,
    }));
    ASSERT_NIL(server.start());
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url(), SHORT_WINDOW);

    send(*sink, 1, 1.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*sink, "Dropped command"));
    send(*sink, 1, 2.0);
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

/// @returns the config of an endpoint at /api/control whose message of ic holds a
/// heater on channel 1 and a pump on channel 2.
Config heater_pump(const synnax::icd::ICD &ic) {
    auto ep = endpoint("POST", "/api/control", 1, ic);
    synnax::icd::ChannelWriteBinding pump;
    pump.field = synnax::icd::base(
                     std::get<synnax::icd::JSONPayload>(ic.messages[0].payload)
                         .fields[1]
    )
                     .key;
    pump.channel = 2;
    ep.endpoint.message.value().bindings.emplace_back(pump);
    return write_config({ep});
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
        auto cfg = heater_pump(ic);
        std::tie(
            this->sink,
            this->processor
        ) = make_sink(cfg, this->server.base_url(), retry);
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
};

/// @brief a later message of an endpoint should not hold a command that the task
/// dropped, and the drop should show until the endpoint accepts a new command of that
/// channel. A command that its field refuses is not one.
TEST(HTTPWriteTask, DroppedCommandStaysOutOfLaterMessages) {
    const HeaterPump t(SHORT_WINDOW);
    *t.answer = 503;
    t.heater(1);
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*t.sink, "Dropped command"));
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
/// accepted message, a refusal, or a stop.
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
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*t.sink, ""));
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":5})");

    *t.answer = 503;
    t.heater(2);
    EXPECT_EQ(t.bodies().back(), R"({"heater":2,"pump":5})");
    *t.answer = 404;
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*t.sink, "Dropped command"));
    t.pump(6);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":6})");
    EXPECT_EQ(t.warning(), "Dropped commands");
    *t.answer = 200;
    t.pump(7);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":7})");
    EXPECT_EQ(t.warning(), "Dropped command");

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
    t.pump(5);
    std::this_thread::sleep_for(std::chrono::milliseconds(1010));
    *t.answer = 503;
    t.pump(6);
    t.heater(2);
    EXPECT_EQ(t.warning(), "Retrying command");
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
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*t.sink, "Dropped commands"));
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
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url(), SHORT_WINDOW);

    send(*sink, 1, 1.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*sink, "Dropped command"));
    ASSERT_NIL(sink->stop());
    x::breaker::Breaker cancel;
    ASSERT_NIL(sink->start("start", cancel));
    EXPECT_TRUE(sink->held_warning().empty());
}

/// @brief a new temporary failure of an endpoint should replace its dropped command
/// with a retry.
TEST(HTTPWriteTask, NewFailureReplacesDroppedCommand) {
    testutil::Server server(control_server({
        .status_code = 503,
        .delay = 300 * x::telem::MILLISECOND,
    }));
    ASSERT_NIL(server.start());
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(cfg, server.base_url(), SHORT_WINDOW);

    send(*sink, 1, 1.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*sink, "Dropped command"));
    send(*sink, 1, 2.0);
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
    auto cfg = write_config({
        endpoint("POST", "/api/a", 1),
        endpoint("POST", "/api/b", 2),
    });
    auto [sink, processor] = make_sink(cfg, server.base_url(), SHORT_WINDOW);

    send(*sink, 1, 1.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*sink, "Dropped command"));
    auto b = commands({{2, {2.0}}});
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
    auto cfg = write_config({
        endpoint("POST", "/api/a", 1),
        endpoint("POST", "/api/b", 2),
    });
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );

    send(*sink, 1, 1.0);
    ASSERT_EVENTUALLY_EQ_F_WITH_TIMEOUT(
        [&] { return count_requests_for_path(server.received_requests(), "/api/a"); },
        size_t(2),
        std::chrono::seconds(5),
        std::chrono::milliseconds(1)
    );

    auto second = commands({{1, {2.0}}, {2, {3.0}}});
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
    auto cfg = write_config({
        endpoint("POST", "/api/a", 1),
        endpoint("POST", "/api/b", 2),
    });
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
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
    auto cfg = write_config({endpoint("PUT", "/api/control", 1)});
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{
            .initial_wait = 10 * x::telem::MILLISECOND,
            .max_wait = 10 * x::telem::MILLISECOND,
            .window = 100 * x::telem::MILLISECOND,
        },
        20 * x::telem::MILLISECOND
    );

    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto write_task = create_write_task(
        ctx,
        std::move(sink),
        command_streamer(1.0)
    );
    ASSERT_TRUE(write_task->start("start", cancel));
    x::defer::defer stop_task([&] { write_task->stop("stop", true); });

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
    ASSERT_TRUE(write_task->stop("stop", true));
}

/// @brief it should drop a POST command that times out after it reached the device,
/// not send it again, since the device may have run it.
TEST(HTTPWriteTask, POSTTimeoutAfterSendIsNotResent) {
    testutil::Server server(control_server({.delay = 500 * x::telem::MILLISECOND}));
    ASSERT_NIL(server.start());
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        NO_RETRY,
        20 * x::telem::MILLISECOND
    );

    send(*sink, 1, 1.0);
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Dropped command");
    EXPECT_NE(held.description.find(NOT_RESENT), std::string::npos) << held.description;
}

/// @brief it should drop a POST command that gets a 500, not send it again.
TEST(HTTPWriteTask, POST500IsNotResent) {
    testutil::Server server(control_server({.status_code = 500}));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    send(*sink, 1, 1.0);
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
    auto cfg = write_config({endpoint("PUT", "/api/control", 1)});
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        NO_RETRY,
        20 * x::telem::MILLISECOND
    );

    send(*sink, 1, 1.0);
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief it should hold a POST command of an idempotent endpoint that gets a 500 for
/// a retry.
TEST(HTTPWriteTask, IdempotentPOSTIsResent) {
    testutil::Server server(control_server({.status_code = 500}));
    ASSERT_NIL(server.start());
    auto ep = endpoint("POST", "/api/control", 1);
    ep.ic.messages[0].http.value().idempotent = true;
    auto cfg = write_config({ep});
    auto [sink, processor] = make_sink(cfg, server.base_url());

    send(*sink, 1, 1.0);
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
    auto ep = endpoint("POST", "/old", 1);
    ep.ic.messages[0].http.value().idempotent = true;
    auto cfg = write_config({ep});
    auto [sink, processor] = make_sink(cfg, server.base_url());

    send(*sink, 1, 1.0);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_EQ(reqs[1].path, "/new");
    EXPECT_EQ(reqs[1].method, Method::POST);
    EXPECT_EQ(reqs[1].body, reqs[0].body);
}

/// @brief it should drop a command to a POST endpoint that the device moved with a 301,
/// and name the new path, without sending the command again.
TEST(HTTPWriteTask, POSTToMovedEndpointIsDropped) {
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
    auto cfg = write_config({endpoint("POST", "/old", 1)});
    auto [sink, processor] = make_sink(cfg, server.base_url());

    expect_refused(
        *sink,
        1.0,
        "POST " + server.base_url() +
            "/old: the device moved the endpoint to /new (301 Moved Permanently). Set "
            "the endpoint path to it."
    );
    ASSERT_EQ(server.received_requests().size(), 1);
}

/// @brief it should mark a request idempotent when its method is, or when its message
/// says so.
TEST(HTTPWriteTask, IdempotentEndpoints) {
    const auto idempotent = idempotent_endpoints({
        {.method = Method::POST},
        {.method = Method::PATCH},
        {.method = Method::PUT},
        {.method = Method::DEL},
        {.method = Method::PATCH, .idempotent = true},
    });
    EXPECT_EQ(idempotent, (std::vector{false, false, true, true, true}));
}

/// @brief it should take the request of each enabled endpoint from its message, mark
/// it idempotent as its message says, and skip a disabled endpoint.
TEST(HTTPWriteTask, BuildWritersTakesRequestOfMessage) {
    auto marked = endpoint("POST", "/marked/{id}", 1);
    marked.ic.messages[0].http.value().idempotent = true;
    bind(marked, "id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH, "pump");
    auto disabled = endpoint("PUT", "/disabled", 2);
    disabled.endpoint.disabled = true;
    const auto cfg = write_config({endpoint("PUT", "/put", 3), marked, disabled});
    driver::icd::Resources resources{.icds = cfg.icds};
    for (const synnax::channel::Key key: {1, 2, 3})
        resources.channels[key] = {.key = key, .data_type = x::telem::FLOAT64_T};
    const auto built = ASSERT_NIL_P(build_writers(resources, cfg.task.endpoints));
    ASSERT_EQ(built.requests.size(), 2);
    EXPECT_EQ(built.requests[0].method, Method::PUT);
    EXPECT_EQ(built.requests[0].path, "/put");
    EXPECT_FALSE(built.requests[0].idempotent);
    EXPECT_EQ(built.requests[1].method, Method::POST);
    EXPECT_EQ(built.requests[1].path, "/marked/pump");
    EXPECT_TRUE(built.requests[1].idempotent);
    EXPECT_EQ(built.requests[1].request_content_type, "application/json");
    EXPECT_EQ(built.writers.size(), 2);
}

/// @brief it should hold a POST command that gets a 408 or a 429 for a retry, since
/// the server did not act on it.
TEST(HTTPWriteTask, POST408And429AreResent) {
    for (const int code: {408, 429}) {
        testutil::Server server(control_server({.status_code = code}));
        ASSERT_NIL(server.start());
        auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

        send(*sink, 1, 1.0);
        EXPECT_EQ(sink->held_warning().message, "Retrying command") << code;
    }
}

/// @brief it should hold a POST command that gets a 425 for a retry, since the server
/// did not act on it.
TEST(HTTPWriteTask, POST425IsResent) {
    testutil::Server server(control_server({.status_code = 425}));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    send(*sink, 1, 1.0);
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
        NO_RETRY,
        50 * x::telem::MILLISECOND
    );

    send(*sink, 1, 1.0);
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief it should drop a POST command whose connection resets after the device got
/// it, not stop the task or send it again, since the device may have run it.
TEST(HTTPWriteTask, POSTResetAfterSendIsNotResent) {
    testutil::HangupServer server(testutil::Hangup::RESET);
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    send(*sink, 1, 1.0);
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Dropped command");
    EXPECT_NE(held.description.find(NOT_RESENT), std::string::npos) << held.description;
    EXPECT_EQ(server.requests(), 1);
}

/// @brief it should send a POST command once and drop it when the connection of an
/// earlier command closes with no response, since the device may have run it.
TEST(HTTPWriteTask, POSTOnReusedConnectionThatClosesIsNotResent) {
    testutil::HangupServer server(
        testutil::Hangup::CLOSE,
        {.answers = {testutil::OK_ANSWER}}
    );
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());

    send(*sink, 1, 1.0);
    ASSERT_EQ(sink->held_warning().message, "");
    send(*sink, 1, 2.0);
    const auto held = sink->held_warning();
    EXPECT_EQ(held.message, "Dropped command");
    EXPECT_NE(held.description.find(NOT_RESENT), std::string::npos) << held.description;
    EXPECT_EQ(server.requests(), 2);
}

/// @brief a part of a 200 response, for HangupConfig::cut_answer.
const std::string CUT_ANSWER = "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nabc";

/// @brief it should count a command as accepted when its 200 arrives and the rest of
/// the response does not, however the connection ends: send it only once, also to an
/// idempotent endpoint.
TEST(HTTPWriteTask, KeepsCommandWhoseAnswerIsCut) {
    const std::string cert = "driver/http/testutil/test_cert.pem";
    const std::string key = "driver/http/testutil/test_key.pem";
    const std::vector<testutil::HangupConfig> configs{
        {.cut_answer = CUT_ANSWER},
        {.cut_answer = CUT_ANSWER, .cert_path = cert, .key_path = key},
        {
            .cut_answer = CUT_ANSWER,
            .cert_path = cert,
            .key_path = key,
            .tls_close = true,
        },
    };
    for (const auto &config: configs)
        for (const std::string method: {"POST", "PUT"}) {
            testutil::HangupServer server(testutil::Hangup::CLOSE, config);
            ASSERT_NIL(server.start());
            SCOPED_TRACE(
                method + " " + server.base_url() +
                (config.tls_close ? " with a TLS close" : "")
            );
            auto cfg = write_config({endpoint(method, "/api/control", 1)});
            auto [sink, processor] = make_sink(cfg, server.base_url());
            for (const std::size_t count: {1, 2}) {
                send(*sink, 1, static_cast<double>(count));
                EXPECT_EQ(sink->held_warning().message, "Could not read answer");
                EXPECT_EQ(server.requests(), count);
            }
        }
}

/// @brief it should count a command as accepted when its 200 arrives and the body does
/// not come in time, and hold it in the next message.
TEST(HTTPWriteTask, KeepsCommandWhoseAnswerTimesOut) {
    testutil::Server server(
        control_server({.response_body = "ok", .body_delay = 30 * x::telem::SECOND})
    );
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        heater_pump(heater_pump_icd()),
        server.base_url()
    );
    send(*sink, 1, 2.0);
    EXPECT_EQ(sink->held_warning().message, "Could not read answer");
    send(*sink, 2, 6.0);
    EXPECT_EQ(
        bodies_for_path(server.received_requests(), "/api/control"),
        (std::vector<std::string>{
            R"({"heater":2,"pump":0})",
            R"({"heater":2,"pump":6})"
        })
    );
}

/// @brief it should count a command as accepted when the 200 of its retry arrives and
/// the rest of the response does not.
TEST(HTTPWriteTask, KeepsRetriedCommandWhoseAnswerIsCut) {
    testutil::HangupServer server(
        testutil::Hangup::CLOSE,
        {
            .answers = {{
                .bytes = "HTTP/1.1 503 Service Unavailable\r\n"
                         "Content-Length: 0\r\n\r\n",
            }},
            .cut_answer = CUT_ANSWER,
        }
    );
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        single_endpoint_cfg(),
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND}
    );
    send(*sink, 1, 1.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*sink, "Could not read answer"));
    const auto held = sink->held_warning().description;
    EXPECT_EQ(held.find(NOT_RESENT), std::string::npos) << held;
    EXPECT_TRUE(held.ends_with("so do not send it again.")) << held;
    EXPECT_EQ(server.requests(), 2);
}

/// @brief it should hold a PUT command that gets an empty reply for a retry, since PUT
/// is idempotent.
TEST(HTTPWriteTask, PUTEmptyReplyIsResent) {
    testutil::HangupServer server(testutil::Hangup::CLOSE);
    ASSERT_NIL(server.start());
    auto cfg = write_config({endpoint("PUT", "/api/control", 1)});
    auto [sink, processor] = make_sink(cfg, server.base_url());

    send(*sink, 1, 1.0);
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
}

/// @brief it should drop a POST command whose retry gets a 500, not send it a third
/// time.
TEST(HTTPWriteTask, POSTRetryThat500sIsDropped) {
    testutil::Server server(control_server({
        .status_code = 503,
        .remaining_failures = 1,
        .recovered_status_code = 500,
    }));
    ASSERT_NIL(server.start());
    auto cfg = single_endpoint_cfg();
    auto [sink, processor] = make_sink(
        cfg,
        server.base_url(),
        RetryConfig{
            .initial_wait = x::telem::MILLISECOND,
            .max_wait = x::telem::MILLISECOND,
        }
    );

    send(*sink, 1, 1.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*sink, "Dropped command"));
    EXPECT_NE(sink->held_warning().description.find(NOT_RESENT), std::string::npos);
    EXPECT_EQ(server.received_requests().size(), 2);
}

/// @brief it should keep running after a 4xx on one endpoint, and send the later
/// commands of that endpoint and the commands of another endpoint in the same frame.
TEST(HTTPWriteTask, ClientErrorKeepsEachEndpointRunning) {
    x::breaker::Breaker cancel;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                post_route("/api/rejected", 400, R"({"error":"bad request"})"),
                post_route("/api/good"),
            },
        }
    );
    ASSERT_NIL(server.start());
    auto cfg = write_config({
        endpoint("POST", "/api/rejected", 1),
        endpoint("POST", "/api/good", 2),
    });
    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto reads = std::make_shared<std::vector<x::telem::Frame>>();
    reads->push_back(commands({{1, {1.0, 2.0}}, {2, {3.0, 4.0}}}));
    reads->push_back(commands({{2, {5.0}}}));

    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto write_task = create_write_task(
        ctx,
        std::move(sink),
        pipeline::testutil::simple_streamer_factory({1, 2}, reads)
    );
    ASSERT_TRUE(write_task->start("start", cancel));
    x::defer::defer stop_task([&] { write_task->stop("stop", true); });

    ASSERT_NO_FATAL_FAILURE(wait_for_requests(server, 5));
    ASSERT_NO_FATAL_FAILURE(wait_for_status(*ctx, "Dropped command"));
    const auto status = ctx->last_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(status.details.running);
    EXPECT_TRUE(status.description.starts_with(
        "POST " + server.base_url() +
        R"(/api/rejected returned 400: {"error":"bad request"}.)"
    )) << status.description;
    const auto reqs = server.received_requests();
    EXPECT_EQ(
        bodies_for_path(reqs, "/api/rejected"),
        (std::vector<std::string>{R"({"value":1})", R"({"value":2})"})
    );
    EXPECT_EQ(
        bodies_for_path(reqs, "/api/good"),
        (std::vector<std::string>{
            R"({"value":3})",
            R"({"value":4})",
            R"({"value":5})",
        })
    );
}

/// @brief it should send the commands after a refused one, such as the one that turns
/// an output off, and keep the task running.
TEST(HTTPWriteTask, SendsOffCommandAfterRefusedCommand) {
    testutil::Server server(
        control_server({.status_code = 400, .remaining_failures = 1})
    );
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());
    const auto ctx = std::make_shared<task::MockContext>(nullptr);
    const auto commands = std::make_shared<Commands>();
    const auto write_task = create_write_task(
        ctx,
        std::move(sink),
        Commands::factory(commands)
    );
    x::breaker::Breaker cancel;
    ASSERT_TRUE(write_task->start("start", cancel));
    x::defer::defer stop_task([&] { write_task->stop("stop", true); });
    commands->send(1.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_status(*ctx, "Dropped command"));
    commands->send(2.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_requests(server, 2));
    commands->send(0.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_requests(server, 3));
    EXPECT_EQ(
        bodies_for_path(server.received_requests(), "/api/control"),
        (std::vector<std::string>{
            R"({"value":1})",
            R"({"value":2})",
            R"({"value":0})",
        })
    );
    EXPECT_TRUE(ctx->last_status().details.running);
}

/// @brief it should send a later command in the same frame after a refused one, and
/// warn about the refused one.
TEST(HTTPWriteTask, SendsLaterCommandOfFrameAfterRefusedCommand) {
    testutil::Server server(
        control_server({.status_code = 400, .remaining_failures = 1})
    );
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());
    auto frame = commands({{1, {1.0, 0.0}}});
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(
        bodies_for_path(server.received_requests(), "/api/control"),
        (std::vector<std::string>{R"({"value":1})", R"({"value":0})"})
    );
    EXPECT_TRUE(sink->held_warning().empty());
    const auto warning = sink->take_warning();
    EXPECT_EQ(warning.message, "Dropped command");
    EXPECT_EQ(
        warning.description,
        "POST " + server.base_url() +
            "/api/control returned 400. The task dropped the command and sent the next "
            "one."
    );
}

/// @brief it should name each command of a refused message, and hold none of them in a
/// later message until a new command sets the field.
TEST(HTTPWriteTask, RefusedCommandsStayOutOfLaterMessages) {
    const HeaterPump t(NO_RETRY);
    t.heater(1);
    *t.answer = 400;
    auto both = commands({{1, {2.0}}, {2, {5.0}}});
    ASSERT_NIL(t.sink->write(both));
    const auto held = t.sink->held_warning();
    EXPECT_EQ(held.message, "Dropped commands");
    EXPECT_TRUE(held.description.starts_with(
        "POST " + t.server.base_url() +
        "/api/control returned 400. The task stopped sending the last commands on "
        "setpoint_1, setpoint_2."
    )) << held.description;
    *t.answer = 200;
    t.pump(6);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":6})");
    EXPECT_EQ(t.warning(), "Dropped command");
    t.heater(3);
    EXPECT_EQ(t.bodies().back(), R"({"heater":3,"pump":6})");
    EXPECT_EQ(t.warning(), "");
}

/// @brief it should not send a later message of the same frame that still holds a
/// command of a refused message.
TEST(HTTPWriteTask, SkipsLaterMessageThatHoldsRefusedCommand) {
    const HeaterPump t(NO_RETRY);
    *t.answer = 400;
    constexpr auto NONE = std::numeric_limits<double>::quiet_NaN();
    auto held = commands({{1, {1.0, 2.0}}, {2, {5.0, NONE}}});
    ASSERT_NIL(t.sink->write(held));
    EXPECT_EQ(t.bodies(), (std::vector<std::string>{R"({"heater":1,"pump":5})"}));
    EXPECT_EQ(t.warning(), "Dropped commands");
    auto replaced = commands({{1, {3.0, 4.0, NONE}}, {2, {6.0, NONE, 7.0}}});
    ASSERT_NIL(t.sink->write(replaced));
    EXPECT_EQ(
        t.bodies(),
        (std::vector<std::string>{
            R"({"heater":1,"pump":5})",
            R"({"heater":3,"pump":6})",
            R"({"heater":4,"pump":7})",
        })
    );
    EXPECT_EQ(t.warning(), "Dropped commands");
}

/// @brief it should also drop the command that waited for a retry in a refused message.
TEST(HTTPWriteTask, RefusalDropsWaitingCommand) {
    const HeaterPump t(NO_RETRY);
    *t.answer = 503;
    t.heater(1);
    *t.answer = 400;
    t.pump(5);
    EXPECT_EQ(t.bodies().back(), R"({"heater":1,"pump":5})");
    EXPECT_EQ(t.warning(), "Dropped commands");
    *t.answer = 200;
    t.pump(6);
    EXPECT_EQ(t.bodies().back(), R"({"heater":0,"pump":6})");
    EXPECT_EQ(t.warning(), "Dropped command");
}

/// @brief it should keep a command in the later messages of its endpoint when the
/// device accepted it and only the answer was too large to read.
TEST(HTTPWriteTask, KeepsCommandWhoseAnswerIsTooLarge) {
    testutil::Server server(control_server({
        .response_body = std::string(DEFAULT_MAX_RESPONSE_SIZE + 1, 'a'),
        .remaining_failures = 1,
    }));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        heater_pump(heater_pump_icd()),
        server.base_url(),
        NO_RETRY,
        30 * x::telem::SECOND
    );
    send(*sink, 1, 2.0);
    EXPECT_EQ(sink->held_warning().message, "Could not read answer");
    send(*sink, 2, 6.0);
    EXPECT_EQ(
        bodies_for_path(server.received_requests(), "/api/control").back(),
        R"({"heater":2,"pump":6})"
    );
    EXPECT_TRUE(sink->held_warning().empty());
}

/// @brief it should keep a command that the device accepted on a retry when only the
/// answer of the retry was too large to read.
TEST(HTTPWriteTask, KeepsRetriedCommandWhoseAnswerIsTooLarge) {
    testutil::Server server(control_server({
        .status_code = 503,
        .remaining_failures = 1,
        .recovered_response_body = std::string(DEFAULT_MAX_RESPONSE_SIZE + 1, 'a'),
    }));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        heater_pump(heater_pump_icd()),
        server.base_url(),
        RetryConfig{.initial_wait = x::telem::MILLISECOND},
        30 * x::telem::SECOND
    );
    send(*sink, 1, 2.0);
    ASSERT_NO_FATAL_FAILURE(wait_for_warning(*sink, "Could not read answer"));
    send(*sink, 2, 6.0);
    EXPECT_EQ(
        bodies_for_path(server.received_requests(), "/api/control").back(),
        R"({"heater":2,"pump":6})"
    );
}

/// @brief it should name more than one dropped command in the warning when it replaced
/// a refused message and the device then refused the newer one too.
TEST(HTTPWriteTask, WarnsOfEachCommandAfterReplacedMessage) {
    const HeaterPump t(NO_RETRY);
    *t.answer = 400;
    auto frame = commands({{1, {1.0, 2.0}}, {2, {5.0, 6.0}}});
    ASSERT_NIL(t.sink->write(frame));
    EXPECT_EQ(t.bodies().size(), 2);
    EXPECT_EQ(t.sink->take_warning().message, "Dropped commands");
}

/// @brief it should count a replaced command and the refused command after it as more
/// than one in the warning.
TEST(HTTPWriteTask, WarnsOfReplacedAndRefusedCommands) {
    testutil::Server server(control_server({.status_code = 400}));
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(single_endpoint_cfg(), server.base_url());
    auto frame = commands({{1, {1.0, 2.0}}});
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(server.received_requests().size(), 2);
    EXPECT_EQ(sink->take_warning().message, "Dropped commands");
    EXPECT_EQ(sink->held_warning().message, "Dropped command");
}

/// @brief it should name more than one command in the warning when the newer commands
/// of a frame replace a refused message that held several.
TEST(HTTPWriteTask, WarnsOfEachReplacedCommand) {
    testutil::Server server(
        control_server({.status_code = 400, .remaining_failures = 1})
    );
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        heater_pump(heater_pump_icd()),
        server.base_url()
    );
    auto frame = commands({{1, {1.0, 2.0}}, {2, {5.0, 6.0}}});
    ASSERT_NIL(sink->write(frame));
    EXPECT_TRUE(sink->held_warning().empty());
    const auto warning = sink->take_warning();
    EXPECT_EQ(warning.message, "Dropped commands");
    EXPECT_TRUE(warning.description.ends_with(
        "The task dropped the commands and sent the next ones."
    )) << warning.description;
}

/// @brief it should not count a command of a skipped message as dropped, since the next
/// message sends it.
TEST(HTTPWriteTask, SkippedMessageDropsNoCommand) {
    testutil::Server server(
        control_server({.status_code = 400, .remaining_failures = 1})
    );
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        heater_pump(heater_pump_icd()),
        server.base_url()
    );
    constexpr auto NONE = std::numeric_limits<double>::quiet_NaN();
    auto frame = commands({{1, {1.0, NONE, 3.0}}, {2, {NONE, 5.0, NONE}}});
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(
        bodies_for_path(server.received_requests(), "/api/control"),
        (std::vector<std::string>{
            R"({"heater":1,"pump":0})",
            R"({"heater":3,"pump":5})",
        })
    );
    EXPECT_EQ(sink->take_warning().message, "Dropped command");
}

/// @brief it should show a dropped command before a command that waits on another
/// endpoint.
TEST(HTTPWriteTask, WarnsOfReplacedCommandBeforeWaitingCommand) {
    auto refuses_first = post_route("/api/a", 400);
    refuses_first.remaining_failures = 1;
    testutil::Server server({.routes = {refuses_first, post_route("/api/b", 503)}});
    ASSERT_NIL(server.start());
    auto [sink, processor] = make_sink(
        write_config({endpoint("POST", "/api/a", 1), endpoint("POST", "/api/b", 2)}),
        server.base_url(),
        RetryConfig{.initial_wait = 30 * x::telem::SECOND}
    );
    auto frame = commands({{1, {1.0, 2.0}}, {2, {3.0, 4.0}}});
    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->held_warning().message, "Retrying command");
    EXPECT_EQ(sink->take_warning().message, "Dropped command");
}

/// @brief it should not retry when each endpoint refuses its command.
TEST(HTTPWriteTask, AllCriticalNoRetry) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                post_route("/api/a", 400, R"({"error":"bad request"})"),
                post_route("/api/b", 404, R"({"error":"not found"})"),
            },
        }
    );
    ASSERT_NIL(server.start());

    auto ep1 = endpoint("POST", "/api/a", 1);
    auto ep2 = endpoint("POST", "/api/b", 2);
    auto cfg = write_config({ep1, ep2});

    auto [sink, processor] = make_sink(cfg, server.base_url());

    auto frame = commands({{1, {10.0}}, {2, {20.0}}});

    ASSERT_NIL(sink->write(frame));
    EXPECT_EQ(sink->held_warning().message, "Dropped commands");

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

/// @brief creates an ICD whose message Setpoint holds a float field v at /v, and sends
/// a POST request to path with parameters.
/// @returns an endpoint that sends the commands of ch as v, with the bindings of
/// values.
::synnax::http::WriteEndpoint create_icd_endpoint(
    const synnax::Synnax &client,
    const std::string &path,
    const synnax::channel::Channel &ch,
    const std::vector<synnax::icd::HTTPParameter> &parameters = {},
    const std::vector<synnax::icd::WriteBinding> &values = {}
) {
    synnax::icd::FloatJSONField v;
    v.key = x::uuid::create();
    v.name = "v";
    v.pointer = "/v";
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "Setpoint";
    m.payload = synnax::icd::JSONPayload{.fields = {v}};
    m.http = synnax::icd::HTTPRequest{
        .method = "POST",
        .path = path,
        .parameters = parameters,
    };
    synnax::icd::ICD ic;
    ic.key = x::uuid::create();
    ic.name = "Plant " + ic.key.to_string();
    ic.messages = {m};
    EXPECT_NIL(client.icds.create(ic));
    synnax::icd::ChannelWriteBinding b;
    b.field = v.key;
    b.channel = ch.key;
    std::vector<synnax::icd::WriteBinding> bindings{b};
    bindings.insert(bindings.end(), values.begin(), values.end());
    ::synnax::http::WriteEndpoint ep;
    ep.key = path;
    ep.icd = ic.key;
    ep.message = synnax::icd::WriteMessage{
        .message = m.key,
        .bindings = std::move(bindings),
    };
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

/// @brief it should reject an endpoint with no ICD or no message.
TEST(HTTPWriteTask, BuildWritersRejectsEndpointWithNoMessage) {
    ::synnax::http::WriteEndpoint no_icd;
    no_icd.message = synnax::icd::WriteMessage{.message = x::uuid::create()};
    auto no_message = endpoint("POST", "/a", 1);
    no_message.endpoint.message.reset();
    for (const auto &ep: {no_icd, no_message.endpoint}) {
        const auto err = build_writers(driver::icd::Resources{}, {ep}).second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_EQ(
            err.data(),
            "An endpoint sends no message. Open the task and pick a message for it."
        );
    }
}

/// @brief it should refuse to configure a task with an endpoint that sends no message.
TEST(HTTPWriteTask, ConfigureRejectsEndpointWithNoMessage) {
    synnax::task::Task task;
    task.config = {
        {"device", x::uuid::create().to_string()},
        {"endpoints", {{{"key", "a"}}}},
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
        "An endpoint sends no message. Open the task and pick a message for it."
    );
}

/// @brief it should reject an endpoint whose ICD does not exist.
TEST(HTTPWriteTask, BuildWritersRejectsMissingICD) {
    ::synnax::http::WriteEndpoint ep;
    ep.icd = x::uuid::create();
    ep.message = synnax::icd::WriteMessage{.message = x::uuid::create()};
    const auto err = build_writers(driver::icd::Resources{}, {ep}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "The ICD " + ep.icd->to_string() + " of an endpoint does not exist"
    );
}

/// @brief it should reject an endpoint whose ICD does not have its message.
TEST(HTTPWriteTask, BuildWritersRejectsMissingMessage) {
    auto c = endpoint("POST", "/a", 1);
    c.endpoint.message.value().message = x::uuid::create();
    const auto err = build_writers(driver::icd::Resources{.icds = {c.ic}}, {c.endpoint})
                         .second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(err.data(), "The ICD Plant does not have the message of an endpoint");
}

/// @brief it should reject a message with no HTTP request, and a request that the
/// request config refuses, such as a parameter with no value.
TEST(HTTPWriteTask, BuildWritersRejectsMessageThatRequestRefuses) {
    auto no_request = endpoint("POST", "/a", 1);
    no_request.ic.messages[0].http.reset();
    auto open = endpoint("POST", "/a/{id}", 1);
    open.ic.messages[0].http.value().parameters.push_back(
        {.key = x::uuid::create(),
         .name = "id",
         .location = synnax::icd::HTTP_PARAMETER_LOCATION_PATH}
    );
    for (const auto &[c, want]:
         {std::pair{no_request, "message Command: it has no HTTP request"},
          std::pair{open, "endpoint POST /a/{id}: parameter id needs a value"}}) {
        const auto err = build_writers(
                             driver::icd::Resources{.icds = {c.ic}},
                             {c.endpoint}
        )
                             .second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_EQ(err.data(), want);
    }
}

/// @brief it should give the writer of a message only the bindings of its fields, so a
/// binding of a parameter does not reach the body.
TEST(HTTPWriteTask, BuildWritersKeepsParametersOutOfBody) {
    auto c = endpoint("POST", "/a/{id}", 1);
    bind(c, "id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH, "pump");
    bind(c, "X-Key", synnax::icd::HTTP_PARAMETER_LOCATION_HEADER, "k");
    auto built = ASSERT_NIL_P(build_writers(
        driver::icd::Resources{
            .icds = {c.ic},
            .channels = {{1, {.key = 1, .data_type = x::telem::FLOAT64_T}}},
        },
        {c.endpoint}
    ));
    EXPECT_EQ(built.requests[0].path, "/a/pump");
    EXPECT_EQ(built.requests[0].headers.at("X-Key"), "k");
    EXPECT_EQ(
        sent(built.writers[0], x::telem::Frame(1, x::telem::Series(2.5))),
        (std::vector<std::string>{R"({"value":2.5})"})
    );
}

/// @brief it should name an endpoint with an empty path as a new endpoint in an error.
TEST(HTTPWriteTask, BuildWritersNamesEndpointWithEmptyPath) {
    const auto c = endpoint("POST", "", 1);
    const auto err = build_writers(driver::icd::Resources{.icds = {c.ic}}, {c.endpoint})
                         .second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "new POST endpoint: message Command: channel 1 does not exist"
    );
}

/// @brief it should name the endpoint by its filled path in an error that the writer of
/// its message returns, such as for a channel that does not exist.
TEST(HTTPWriteTask, BuildWritersNamesEndpointOfMessageError) {
    const auto client = new_test_client();
    synnax::channel::Channel missing;
    missing.key = 1;
    synnax::icd::HTTPParameter id;
    id.key = x::uuid::create();
    id.name = "id";
    id.location = synnax::icd::HTTP_PARAMETER_LOCATION_PATH;
    synnax::icd::ValueWriteBinding value;
    value.field = id.key;
    value.value = synnax::icd::StringWriteValue{.value = "3"};
    const auto
        err = build_writers(
                  client,
                  {create_icd_endpoint(client, "/a/{id}", missing, {id}, {value})}
        )
                  .second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint POST /a/3: message Setpoint: channel 1 does not exist"
    );
}

/// @brief it should give the name of each command channel, and nothing for another
/// channel.
TEST(HTTPWriteTask, NamesItsCommandChannels) {
    const WriteTaskSink sink(
        {{.key = 7, .name = "heater_cmd"}},
        std::make_shared<Processor>(),
        nullptr,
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

/// @brief it should send the login in a file that changed while the task was stopped.
TEST(HTTPWriteTask, StartReadsLoginFileAgain) {
    testutil::Server peer({.routes = {{.method = Method::POST, .path = "/a"}}});
    ASSERT_NIL(peer.start());
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_write_test_rack"))
    );
    const secret::testutil::FileSecret token(rack.key, "old");
    const auto server = ASSERT_NIL_P(
        testutil::create_server(
            *client,
            rack.key,
            peer.base_url(),
            ::synnax::http::auth::BearerAuth{.token = token.key}
        )
    );
    const auto cmd = create_command_channel(*client);
    synnax::task::Task task;
    task.config = {
        {"device", server.key.to_string()},
        {"endpoints",
         x::json::json::array({create_icd_endpoint(*client, "/a", cmd).to_json()})},
    };
    const auto ctx = std::make_shared<task::MockContext>(client);
    const auto res = ASSERT_NIL_P(
        configure_write(ctx, task, std::make_shared<Processor>(), token.reader(*client))
    );
    auto commands = ASSERT_NIL_P(client->telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = {cmd.key},
            .start = x::telem::Timestamp::now(),
            .mode = synnax::framer::WriterMode::StreamOnly,
        }
    ));
    x::breaker::Breaker cancel;
    synnax::task::Command start{.type = synnax::task::START_CMD_TYPE, .key = "start"};
    for (const std::string value: {"old", "new"}) {
        token.write(value);
        ctx->clear();
        res.task->exec(start, cancel);
        ASSERT_EVENTUALLY_EQ(
            ctx->last_status().variant,
            synnax::status::VARIANT_SUCCESS
        );
        ASSERT_NIL(commands.write(x::telem::Frame(cmd.key, x::telem::Series(1.0))));
        ASSERT_EVENTUALLY_FALSE(peer.received_requests().empty());
        res.task->stop(false);
        const auto headers = peer.received_requests().front().headers;
        EXPECT_EQ(headers.find("Authorization")->second, "Bearer " + value);
        peer.clear_requests();
    }
    ASSERT_NIL(commands.close());
}

/// @brief it should fail a deploy and a start while the login file is missing.
TEST(HTTPWriteTask, FailsOnMissingLoginFile) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_write_test_rack"))
    );
    const secret::testutil::FileSecret token(rack.key, "old");
    const auto server = ASSERT_NIL_P(
        testutil::create_server(
            *client,
            rack.key,
            "http://localhost:1",
            ::synnax::http::auth::BearerAuth{.token = token.key}
        )
    );
    const auto cmd = create_command_channel(*client);
    synnax::task::Task task;
    task.config = {
        {"device", server.key.to_string()},
        {"endpoints",
         x::json::json::array({create_icd_endpoint(*client, "/a", cmd).to_json()})},
    };
    const auto ctx = std::make_shared<task::MockContext>(client);
    const auto configure = [&] {
        return configure_write(
            ctx,
            task,
            std::make_shared<Processor>(),
            token.reader(*client)
        );
    };
    const auto res = ASSERT_NIL_P(configure());
    token.remove();
    ASSERT_OCCURRED_AS_P(configure(), x::fs::NOT_FOUND);
    x::breaker::Breaker cancel;
    synnax::task::Command start{.type = synnax::task::START_CMD_TYPE, .key = "start"};
    res.task->exec(start, cancel);
    const auto status = ctx->last_status();
    EXPECT_EQ(status.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(status.message, "Failed to start task");
    EXPECT_THAT(status.description, ::testing::StartsWith("Failed to read secret \""));
    EXPECT_FALSE(status.details.running);
}
}
