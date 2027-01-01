// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <map>
#include <memory>
#include <optional>
#include <string>
#include <tuple>
#include <utility>
#include <variant>
#include <vector>

#include "absl/strings/match.h"
#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "client/cpp/http/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/scale/testutil/testutil.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bypass/bypass.h"
#include "driver/common/tare.h"
#include "driver/control/state.h"
#include "driver/errors/errors.h"
#include "driver/http/device/device.h"
#include "driver/http/errors/errors.h"
#include "driver/http/read_task.h"
#include "driver/http/testutil/server.h"
#include "driver/http/testutil/testutil.h"
#include "driver/secret/testutil/testutil.h"
#include "driver/task/status_cache.h"
#include "driver/task/task.h"

namespace driver::http {
using ::synnax::http::ReadEndpoint;
using x::testutil::bytes;

namespace {
/// @brief returns a JSON field of kind F at pointer, named after it.
template<typename F>
F field(const std::string &pointer) {
    F f;
    f.key = x::uuid::create();
    f.name = pointer.substr(1);
    f.pointer = pointer;
    return f;
}

/// @brief returns sample i of the time of the time group at position group in fr, in
/// nanoseconds, or 0 when fr has no time for it.
std::int64_t
group_time(const x::telem::Frame &fr, const std::uint32_t group, const int i = 0) {
    if (fr.times == nullptr) return 0;
    for (const auto &t: *fr.times)
        if (t.group == group) return t.series.at<std::int64_t>(i);
    return 0;
}

/// @brief Endpoint is a read endpoint, the ICD of its messages, and the channel of
/// each field of its reply.
struct Endpoint {
    ReadEndpoint endpoint;
    synnax::icd::ICD ic;
    std::vector<synnax::channel::Channel> channels;
};

/// @brief Sent is the request message of an endpoint: its method, parameters, body,
/// and idempotent flag, and the bindings that give their values.
struct Sent {
    std::string method = "GET";
    std::vector<synnax::icd::HTTPParameter> parameters;
    synnax::icd::Payload body = synnax::icd::TextPayload{};
    std::vector<synnax::icd::WriteBinding> bindings;
    bool idempotent = false;
};

/// @returns an endpoint at path that sends sent and reads one reply, Status, of
/// payload. Field i of payload writes channels[i]. Its ICD holds the request message
/// and the reply.
Endpoint message_endpoint(
    const std::string &path,
    synnax::icd::Payload payload,
    std::vector<synnax::channel::Channel> channels,
    const Sent &sent
) {
    Endpoint ep{.channels = std::move(channels)};
    synnax::icd::Message reply;
    reply.key = x::uuid::create();
    reply.name = "Status";
    synnax::icd::ReadMessage rm{.message = reply.key};
    std::visit(
        [&](const auto &p) {
            for (std::size_t i = 0; i < p.fields.size(); i++)
                rm.bindings.push_back(
                    {.field = synnax::icd::base(p.fields[i]).key,
                     .channel = ep.channels.at(i).key}
                );
        },
        payload
    );
    reply.payload = std::move(payload);
    synnax::icd::Message request;
    request.key = x::uuid::create();
    request.name = sent.method + " " + path;
    request.payload = sent.body;
    request.replies = {reply.key};
    request.http = synnax::icd::HTTPRequest{
        .method = sent.method,
        .path = path,
        .parameters = sent.parameters,
        .idempotent = sent.idempotent,
    };
    ep.ic.key = x::uuid::create();
    ep.ic.name = "Plant";
    ep.ic.messages = {request, reply};
    ep.endpoint.key = path;
    ep.endpoint.icd = ep.ic.key;
    ep.endpoint.request = synnax::icd::WriteMessage{
        .message = request.key,
        .bindings = sent.bindings,
    };
    ep.endpoint.messages = {rm};
    return ep;
}

/// @brief creates an endpoint at path that sends sent and reads one reply of payload.
/// Field i of payload writes a new channel of data_types[i].
Endpoint create_message_endpoint(
    const synnax::Synnax &client,
    const std::string &path,
    synnax::icd::Payload payload,
    const std::vector<x::telem::DataType> &data_types,
    const Sent &sent = {}
) {
    std::vector<synnax::channel::Channel> channels;
    std::visit(
        [&](const auto &p) {
            for (std::size_t i = 0; i < p.fields.size(); i++)
                channels.push_back(create_stored_channel(client, data_types.at(i)));
        },
        payload
    );
    auto ep = message_endpoint(path, std::move(payload), std::move(channels), sent);
    ep.ic.name += " " + ep.ic.key.to_string();
    EXPECT_NIL(client.icds.create(ep.ic));
    return ep;
}

/// @brief creates a GET endpoint at path whose ICD holds one JSON message of fields.
/// Each field writes a new channel of the data type beside it.
Endpoint create_endpoint(
    const synnax::Synnax &client,
    const std::string &path,
    const std::vector<std::pair<synnax::icd::JSONField, x::telem::DataType>> &fields,
    const std::optional<synnax::icd::JSONMatch> &match = std::nullopt,
    const Sent &sent = {}
) {
    synnax::icd::JSONPayload payload{.match = match};
    std::vector<x::telem::DataType> data_types;
    for (const auto &[f, data_type]: fields) {
        payload.fields.push_back(f);
        data_types.push_back(data_type);
    }
    return create_message_endpoint(client, path, std::move(payload), data_types, sent);
}

/// @brief creates an endpoint at path that sends sent and reads the float at pointer.
Endpoint create_float_endpoint(
    const synnax::Synnax &client,
    const std::string &path,
    const std::string &pointer = "/value",
    const Sent &sent = {}
) {
    return create_endpoint(
        client,
        path,
        {{field<synnax::icd::FloatJSONField>(pointer), x::telem::FLOAT64_T}},
        std::nullopt,
        sent
    );
}

/// @returns an endpoint at path that sends sent and reads the float at /value, with no
/// Core: the float writes channel 2.
Endpoint local_endpoint(const std::string &path, const Sent &sent = {}) {
    return message_endpoint(
        path,
        synnax::icd::JSONPayload{
            .fields = {field<synnax::icd::FloatJSONField>("/value")},
        },
        {{.key = 2, .name = "value", .data_type = x::telem::FLOAT64_T}},
        sent
    );
}

/// @returns the ICD and the channels of ep.
driver::icd::Resources resources_of(const Endpoint &ep) {
    driver::icd::Resources r{.icds = {ep.ic}};
    for (const auto &ch: ep.channels)
        r.channels.emplace(ch.key, ch);
    return r;
}

/// @returns a POST request whose JSON body holds the string field query at /query,
/// which sends "latest".
Sent post_query() {
    auto query = field<synnax::icd::StringJSONField>("/query");
    query.default_ = "latest";
    return {.method = "POST", .body = synnax::icd::JSONPayload{.fields = {query}}};
}

/// @brief the body that post_query sends.
const std::string QUERY_BODY = R"({"query":"latest"})";

/// @brief creates a GET endpoint at path whose message reads the float at /value, and
/// stamps it with the Unix seconds at /time.
Endpoint create_timed_endpoint(const synnax::Synnax &client, const std::string &path) {
    auto time = field<synnax::icd::TimestampJSONField>("/time");
    time.time_format = "unix_sec";
    auto ep = create_endpoint(
        client,
        path,
        {{field<synnax::icd::FloatJSONField>("/value"), x::telem::FLOAT64_T},
         {time, x::telem::TIMESTAMP_T}}
    );
    auto &rm = ep.endpoint.messages[0];
    rm.bindings.pop_back();
    rm.time = time.key;
    ep.channels.pop_back();
    return ep;
}

/// @brief returns the config of a task that reads endpoints at rate.
ReadTaskConfig create_config(
    const std::vector<Endpoint> &endpoints,
    const x::telem::Rate rate = x::telem::Rate(10000)
) {
    ReadTaskConfig cfg;
    cfg.device = x::uuid::create();
    cfg.data_saving_disabled = true;
    cfg.rate = rate;
    for (const auto &ep: endpoints)
        cfg.endpoints.push_back(ep.endpoint);
    return cfg;
}

/// @returns a parameter named name in location, with def as its default.
synnax::icd::HTTPParameter parameter(
    const std::string &name,
    const std::string &location,
    const std::optional<std::string> &def = std::nullopt
) {
    return {
        .key = x::uuid::create(),
        .name = name,
        .location = location,
        .default_ = def,
    };
}

/// @returns a binding that gives field the string value.
synnax::icd::WriteBinding
text(const synnax::icd::FieldKey &field, const std::string &value) {
    synnax::icd::ValueWriteBinding b;
    b.field = field;
    b.value = synnax::icd::StringWriteValue{.value = value};
    return b;
}

/// @returns the value of each Content-Type header of req, in any letter case.
std::vector<std::string> content_types(const testutil::ReceivedRequest &req) {
    std::vector<std::string> types;
    for (const auto &[name, value]: req.headers)
        if (absl::EqualsIgnoreCase(name, "Content-Type")) types.push_back(value);
    return types;
}

/// @returns the Content-Type of req, or an empty string when it has not one.
std::string content_type(const testutil::ReceivedRequest &req) {
    const auto types = content_types(req);
    return types.size() == 1 ? types[0] : "";
}

/// @brief Options sets the timeout and request cap of the connection of a source.
struct Options {
    x::telem::TimeSpan timeout = x::telem::SECOND;
    std::size_t max_concurrent_requests = DEFAULT_MAX_CONCURRENT_REQUESTS;
    std::map<std::string, std::string> auth_query_params;
    x::telem::TimeSpan stalled_warning_delay = driver::icd::STALL_WARNING_DELAY;
};

/// @brief builds and starts the source of endpoints and cfg against the server at
/// base_url the way configure_read does. Each call creates its own Processor.
std::pair<std::unique_ptr<ReadTaskSource>, std::shared_ptr<Processor>> make_source(
    Endpoints endpoints,
    ReadTaskConfig cfg,
    const std::string &base_url,
    const Options &opts = {}
) {
    auto requests = device::build_requests(
        device::ConnectionConfig{
            .base_url = base_url,
            .timeout = opts.timeout,
            .max_concurrent_requests = opts.max_concurrent_requests,
            .auth_query_params = opts.auth_query_params,
            .tls = {.verification_disabled = true},
        },
        request_configs(endpoints)
    );
    auto processor = std::make_shared<Processor>();
    auto source = std::make_unique<ReadTaskSource>(
        std::move(cfg),
        processor,
        [requests = std::move(requests)] {
            return std::make_pair(requests, x::errors::NIL);
        },
        std::move(endpoints),
        opts.stalled_warning_delay
    );
    x::breaker::Breaker cancel;
    EXPECT_NIL(source->start("", cancel));
    return {std::move(source), std::move(processor)};
}

/// @brief builds and starts the source of cfg, whose ICDs and channels client
/// retrieves, as make_source with endpoints does.
std::pair<std::unique_ptr<ReadTaskSource>, std::shared_ptr<Processor>> make_source(
    const synnax::Synnax &client,
    ReadTaskConfig cfg,
    const std::string &base_url,
    const Options &opts = {}
) {
    auto endpoints = ASSERT_NIL_P(build_endpoints(client, cfg.endpoints));
    return make_source(std::move(endpoints), std::move(cfg), base_url, opts);
}

/// @brief reads from source once.
std::pair<x::telem::Frame, common::ReadResult> read_from(ReadTaskSource &source) {
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    x::telem::Frame fr;
    auto res = source.read(breaker, fr);
    breaker.stop();
    return {std::move(fr), std::move(res)};
}

/// @brief polls cfg once against the server at base_url.
std::pair<x::telem::Frame, common::ReadResult> read_once(
    const synnax::Synnax &client,
    ReadTaskConfig cfg,
    const std::string &base_url,
    const Options &opts = {}
) {
    auto [source, processor] = make_source(client, std::move(cfg), base_url, opts);
    return read_from(*source);
}

/// @brief polls ep, which needs no Core, once against the server at base_url.
std::pair<x::telem::Frame, common::ReadResult>
read_local(const Endpoint &ep, const std::string &base_url) {
    ReadTaskConfig cfg;
    cfg.device = x::uuid::create();
    cfg.rate = x::telem::Rate(10000);
    cfg.endpoints = {ep.endpoint};
    auto endpoints = ASSERT_NIL_P(build_endpoints(resources_of(ep), cfg.endpoints));
    auto [source, processor] = make_source(std::move(endpoints), cfg, base_url);
    return read_from(*source);
}

/// @brief returns a GET route at path that answers with status_code and body after
/// delay.
testutil::Route route(
    const std::string &path,
    const std::string &body,
    const int status_code = 200,
    const x::telem::TimeSpan delay = x::telem::TimeSpan::ZERO()
) {
    return {
        .method = Method::GET,
        .path = path,
        .status_code = status_code,
        .response_body = body,
        .delay = delay,
    };
}

/// @brief returns a POST route at /api/query that answers with body.
testutil::Route query_route(const std::string &body = R"({"value": 42.0})") {
    auto r = route("/api/query", body);
    r.method = Method::POST;
    return r;
}

/// @brief returns a GET route at /api/data that answers a value with a time field.
testutil::Route timed_route() {
    return route("/api/data", R"({"value": 1.5, "time": 1700000000})");
}

/// @brief returns a GET route at path that answers {"value": 1.0} after delay.
testutil::Route value_route(const std::string &path, const x::telem::TimeSpan delay) {
    return route(path, R"({"value": 1.0})", 200, delay);
}

/// @brief returns a task whose config reads endpoints from device.
synnax::task::Task create_task(
    const x::json::json &endpoints,
    const std::string &device = x::uuid::create().to_string()
) {
    synnax::task::Task task;
    task.name = "read";
    task.config = {{"device", device}, {"rate", 1.0}, {"endpoints", endpoints}};
    return task;
}
}

/// @brief it should fail to parse config when endpoints array is empty.
TEST(HTTPReadTask, ParseConfigEmptyEndpoints) {
    auto [_, err] = ReadTaskConfig::parse(create_task(x::json::json::array()));
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(
        err.data().find("at least one enabled endpoint is required"),
        std::string::npos
    ) << err.data();
}

/// @brief it should fail to parse config when device field is missing.
TEST(HTTPReadTask, ParseConfigMissingDevice) {
    auto task = create_task({{{"key", "a"}}});
    task.config.erase("device");
    ASSERT_OCCURRED_AS_P(ReadTaskConfig::parse(task), x::errors::VALIDATION);
}

/// @brief it should drop a disabled endpoint.
TEST(HTTPReadTask, ParseConfigDisabledEndpointSkipped) {
    const auto cfg = ASSERT_NIL_P(
        ReadTaskConfig::parse(create_task({
            {{"key", "temp"}},
            {{"key", "off"}, {"disabled", true}},
        }))
    );
    ASSERT_EQ(cfg.endpoints.size(), 1);
    EXPECT_EQ(cfg.endpoints[0].key, "temp");
}

/// @brief it should fail to parse config when every endpoint is disabled.
TEST(HTTPReadTask, ParseConfigAllEndpointsDisabled) {
    auto [_, err] = ReadTaskConfig::parse(
        create_task({{{"key", "off"}, {"disabled", true}}})
    );
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(
        err.data().find("at least one enabled endpoint is required"),
        std::string::npos
    ) << err.data();
}

/// @brief it should read the request message of an endpoint and the values that it
/// binds.
TEST(HTTPReadTask, ParseConfigReadsRequest) {
    const auto message = x::uuid::create();
    const auto field = x::uuid::create();
    const auto cfg = ASSERT_NIL_P(
        ReadTaskConfig::parse(create_task({{
            {"key", "a"},
            {"request",
             {{"message", message.to_string()},
              {"bindings",
               {{{"type", "value"},
                 {"field", field.to_string()},
                 {"value", {{"type", "string"}, {"value", "pump"}}}}}}}},
        }}))
    );
    const auto &wm = cfg.endpoints[0].request.value();
    EXPECT_EQ(wm.message, message);
    ASSERT_EQ(wm.bindings.size(), 1);
    const auto &b = std::get<synnax::icd::ValueWriteBinding>(wm.bindings[0]);
    EXPECT_EQ(b.field, field);
    EXPECT_EQ(std::get<synnax::icd::StringWriteValue>(b.value).value, "pump");
}

/// @brief it should read the fields of a message from a single GET endpoint.
TEST(HTTPReadTask, SingleEndpointGETNumericField) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {route("/api/data", R"({"temperature": 23.5, "humidity": 80})")},
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_endpoint(
        client,
        "/api/data",
        {
            {field<synnax::icd::FloatJSONField>("/temperature"), x::telem::FLOAT64_T},
            {field<synnax::icd::FloatJSONField>("/humidity"), x::telem::FLOAT64_T},
        }
    );
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty());
    EXPECT_EQ(fr.size(), 2);
    EXPECT_NEAR(fr.at<double>(ep.channels[0].key, 0), 23.5, 0.001);
    EXPECT_NEAR(fr.at<double>(ep.channels[1].key, 0), 80.0, 0.001);
}

/// @brief it should read a text message from the body of a response.
TEST(HTTPReadTask, TextMessage) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .path = "/api/data",
                .response_body = "T,21.5",
                .content_type = "text/plain",
            }},
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    synnax::icd::DelimitedTextField value;
    value.key = x::uuid::create();
    value.name = "value";
    value.position = 1;
    const auto ep = create_message_endpoint(
        client,
        "/api/data",
        synnax::icd::TextPayload{.prefix = "T", .fields = {value}},
        {x::telem::FLOAT64_T}
    );
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty());
    EXPECT_EQ(fr.size(), 1);
    EXPECT_EQ(fr.at<double>(ep.channels[0].key, 0), 21.5);
}

/// @brief it should read a binary message from a response body that holds zero bytes.
TEST(HTTPReadTask, BinaryMessage) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .path = "/api/data",
                .response_body = std::string("\x00\x00\x00\x00\x00\x40\x45\x40", 8),
                .content_type = "application/octet-stream",
            }},
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    synnax::icd::FloatBinaryField value;
    value.key = x::uuid::create();
    value.name = "value";
    value.bit_length = 64;
    const auto ep = create_message_endpoint(
        client,
        "/api/data",
        synnax::icd::BinaryPayload{.fields = {value}},
        {x::telem::FLOAT64_T}
    );
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty());
    EXPECT_EQ(fr.size(), 1);
    EXPECT_EQ(fr.at<double>(ep.channels[0].key, 0), 42.5);
}

/// @brief it should name each text field that is missing or does not convert, and
/// write nothing for their message.
TEST(HTTPReadTask, TextFieldFailures) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .path = "/api/data",
                .response_body = "T,abc,21.5",
                .content_type = "text/plain",
            }},
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    synnax::icd::TextPayload payload{.prefix = "T"};
    const auto add = [&payload](const std::string &name, const std::uint32_t position) {
        synnax::icd::DelimitedTextField f;
        f.key = x::uuid::create();
        f.name = name;
        f.position = position;
        payload.fields.emplace_back(f);
    };
    add("bad", 1);
    add("good", 2);
    add("gone", 3);
    const auto ep = create_message_endpoint(
        client,
        "/api/data",
        payload,
        {x::telem::FLOAT64_T, x::telem::FLOAT64_T, x::telem::FLOAT64_T}
    );
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Failed to read some data");
    EXPECT_EQ(
        res.warning.description,
        "Failed to convert bad for channel " + ep.channels[0].name +
            R"(: field bad: invalid number "abc"; )" +
            "Field gone not found in response from /api/data"
    );
    EXPECT_EQ(fr.size(), 0);
}

/// @brief it should name a binary field that the response body is too short for, and
/// write nothing for its message.
TEST(HTTPReadTask, BinaryFieldMissing) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .path = "/api/data",
                .response_body = std::string("\x07", 1),
                .content_type = "application/octet-stream",
            }},
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    synnax::icd::UnsignedBinaryField first;
    first.key = x::uuid::create();
    first.name = "first";
    first.bit_length = 8;
    synnax::icd::UnsignedBinaryField second;
    second.key = x::uuid::create();
    second.name = "second";
    second.start_bit = 8;
    second.bit_length = 8;
    const auto ep = create_message_endpoint(
        client,
        "/api/data",
        synnax::icd::BinaryPayload{.fields = {first, second}},
        {x::telem::UINT8_T, x::telem::UINT8_T}
    );
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Failed to read some data");
    EXPECT_EQ(
        res.warning.description,
        "Field second not found in response from /api/data"
    );
    EXPECT_EQ(fr.size(), 0);
}

/// @brief it should time a message with no time field by the request that read it, not
/// by a slow redirect before it.
TEST(HTTPReadTask, TimesMessageAfterRedirect) {
    const auto delay = 200 * x::telem::MILLISECOND;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .path = "/api/data",
                    .status_code = 302,
                    .delay = delay,
                    .redirect_to = "/api/new",
                },
                route("/api/new", R"({"value": 42.0})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_float_endpoint(client, "/api/data");
    const auto before = x::telem::Timestamp::now();
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_GE(group_time(fr, 0), (before + delay).nanoseconds());
}

/// @brief it should time a message with no time field within the request.
TEST(HTTPReadTask, TimesMessageWithinRequest) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 42.0})")}}
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_float_endpoint(client, "/api/data");
    const auto before = x::telem::Timestamp::now();
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    const auto after = x::telem::Timestamp::now();
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 1);
    const auto ts = group_time(fr, 0);
    EXPECT_GE(ts, before.nanoseconds());
    EXPECT_LE(ts, after.nanoseconds());
}

/// @brief it should poll multiple endpoints in parallel.
TEST(HTTPReadTask, MultipleEndpoints) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/api/temp", R"({"temp": 25.0})"),
                route("/api/pressure", R"({"pressure": 1013.25})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto temp = create_float_endpoint(client, "/api/temp", "/temp");
    const auto pressure = create_float_endpoint(client, "/api/pressure", "/pressure");
    const auto [fr, res] = read_once(
        client,
        create_config({temp, pressure}),
        server.base_url()
    );
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 2);
    EXPECT_NEAR(fr.at<double>(temp.channels[0].key, 0), 25.0, 0.001);
    EXPECT_NEAR(fr.at<double>(pressure.channels[0].key, 0), 1013.25, 0.001);
}

/// @brief it should send POST body and read the response.
TEST(HTTPReadTask, POSTWithBody) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {query_route(R"({"result": 99.9})")}}
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/api/query", "/result", post_query());
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_NEAR(fr.at<double>(ep.channels[0].key, 0), 99.9, 0.001);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, QUERY_BODY);
}

/// @brief it should follow a 301 of an idempotent POST endpoint with its body and read
/// the data.
TEST(HTTPReadTask, IdempotentPOSTFollowsMovedEndpoint) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/old",
                    .status_code = 301,
                    .redirect_to = "/api/query",
                },
                query_route(R"({"result": 99.9})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    auto query = post_query();
    query.idempotent = true;
    auto ep = create_float_endpoint(client, "/api/old", "/result", query);
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_NEAR(fr.at<double>(ep.channels[0].key, 0), 99.9, 0.001);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 2);
    EXPECT_EQ(reqs[1].path, "/api/query");
    EXPECT_EQ(reqs[1].method, Method::POST);
    EXPECT_EQ(reqs[1].body, QUERY_BODY);
}

/// @brief it should fail a read of a POST endpoint that is not idempotent and that the
/// device moved with a 301, without sending the request again.
TEST(HTTPReadTask, POSTToMovedEndpointFails) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                {
                    .method = Method::POST,
                    .path = "/api/old",
                    .status_code = 301,
                    .redirect_to = "/api/query",
                },
                query_route(R"({"value": 99.9})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto [fr, res] = read_local(
        local_endpoint("/api/old", post_query()),
        server.base_url()
    );
    ASSERT_OCCURRED_AS(res.error, errors::TEMPORARY_ERROR);
    EXPECT_NE(
        res.error.data().find("the device moved the endpoint to /api/query"),
        std::string::npos
    );
    EXPECT_EQ(server.received_requests().size(), 1);
}

/// @brief it should successfully read 10 times in succession from the same endpoint.
TEST(HTTPReadTask, RepeatedReads) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 42.0})")}}
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_float_endpoint(client, "/api/data");
    auto [source, processor] = make_source(
        client,
        create_config({ep}),
        server.base_url()
    );
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    for (int i = 0; i < 10; i++) {
        x::telem::Frame fr;
        auto res = source->read(breaker, fr);
        ASSERT_NIL(res.error);
        EXPECT_EQ(fr.size(), 1);
        EXPECT_NEAR(fr.at<double>(ep.channels[0].key, 0), 42.0, 0.001);
    }
    breaker.stop();
}

/// @brief it should drop the samples of a poll whose time field repeats the Unix
/// seconds of the last poll, and not warn before the time stalls.
TEST(HTTPReadTask, DropsRepeatedTimestamp) {
    testutil::Server server(testutil::ServerConfig{.routes = {timed_route()}});
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_timed_endpoint(client, "/api/data");
    auto [source, processor] = make_source(
        client,
        create_config({ep}, x::telem::Rate(2)),
        server.base_url()
    );
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    x::defer::defer stop_breaker([&breaker] { breaker.stop(); });
    x::telem::Frame first;
    const auto first_res = source->read(breaker, first);
    ASSERT_NIL(first_res.error);
    ASSERT_EQ(first.size(), 1);
    EXPECT_EQ(group_time(first, 0), 1700000000000000000LL);
    EXPECT_EQ(first.at<double>(ep.channels[0].key, 0), 1.5);
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 0);
    EXPECT_TRUE(res.warning.empty());
}

/// @brief it should warn when the time field of an endpoint stops increasing for the
/// stall delay.
TEST(HTTPReadTask, WarnsWhenTheTimestampStalls) {
    testutil::Server server(testutil::ServerConfig{.routes = {timed_route()}});
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_timed_endpoint(client, "/api/data");
    auto [source, processor] = make_source(
        client,
        create_config({ep}),
        server.base_url(),
        {.stalled_warning_delay = x::telem::TimeSpan::ZERO()}
    );
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    x::defer::defer stop_breaker([&breaker] { breaker.stop(); });
    x::telem::Frame first;
    ASSERT_TRUE(source->read(breaker, first).warning.empty());
    x::telem::Frame fr;
    const auto res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 0);
    EXPECT_EQ(res.warning.message, "Failed to read some data");
    EXPECT_EQ(
        res.warning.description,
        "The timestamps of time have not increased for 0s or more, so the Driver drops their samples. "
        "Check that the device updates its clock (/api/data)"
    );
}

/// @brief it should keep the last timestamp of a time field across a stop and a
/// start, so it never writes a timestamp that the Core already holds.
TEST(HTTPReadTask, KeepsLastTimestampAcrossRestart) {
    testutil::Server server(testutil::ServerConfig{.routes = {timed_route()}});
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_timed_endpoint(client, "/api/data");
    auto [source, processor] = make_source(
        client,
        create_config({ep}),
        server.base_url()
    );
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    x::defer::defer stop_breaker([&breaker] { breaker.stop(); });
    x::telem::Frame first;
    ASSERT_NIL(source->read(breaker, first).error);
    ASSERT_EQ(first.size(), 1);
    ASSERT_NIL(source->stop());
    ASSERT_NIL(source->start("", breaker));
    x::telem::Frame fr;
    ASSERT_NIL(source->read(breaker, fr).error);
    EXPECT_EQ(fr.size(), 0);
}

/// @brief it should name a time field that writes no channel when the response lacks
/// it or it fails to convert, and write nothing for the group that it times.
TEST(HTTPReadTask, UnboundTimeFieldFailures) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/api/bad", R"({"value": 1.5, "time": "soon"})"),
                route("/api/gone", R"({"value": 1.5})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto bad = create_timed_endpoint(client, "/api/bad");
    const auto gone = create_timed_endpoint(client, "/api/gone");
    const auto [fr, res] = read_once(
        client,
        create_config({bad, gone}),
        server.base_url()
    );
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Failed to read some data");
    EXPECT_EQ(
        res.warning.description,
        "Failed to convert /time: field time: invalid number \"soon\"; "
        "Field /time not found in response from /api/gone"
    );
    EXPECT_EQ(fr.size(), 0);
}

/// @brief it should write each channel of each endpoint, time each endpoint in its own
/// group from the first group on, and tare the channels of the bindings.
TEST(HTTPReadTask, WriterConfigHoldsEachChannelOfEachEndpoint) {
    const auto client = new_test_client();
    const auto a = create_float_endpoint(client, "/a");
    const auto b = create_float_endpoint(client, "/b");
    auto [source, processor] = make_source(
        client,
        create_config({a, b}),
        "http://localhost:0"
    );
    EXPECT_EQ(
        source->writer_config().channels,
        std::vector<synnax::channel::Key>({a.channels[0].key, b.channels[0].key})
    );
    EXPECT_EQ(
        source->writer_config().time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{
            {a.channels[0].key},
            {b.channels[0].key},
        })
    );
    std::vector<synnax::channel::Key> tared;
    for (const auto &input: source->inputs())
        tared.push_back(input.ch.key);
    std::ranges::sort(tared);
    EXPECT_EQ(
        tared,
        std::vector<synnax::channel::Key>({a.channels[0].key, b.channels[0].key})
    );
}

/// @brief it should end the tare of a channel when the device, the request, or where
/// the reply holds the value changes, and keep it for a new name or rate.
TEST(HTTPReadTask, TareEndsWithTheSettings) {
    const auto hash_of = [](const Endpoint &ep, const ReadTaskConfig &cfg) {
        auto endpoints = ASSERT_NIL_P(build_endpoints(resources_of(ep), cfg.endpoints));
        const auto [source, _] = make_source(
            std::move(endpoints),
            cfg,
            "http://localhost:0"
        );
        return common::hash(source->inputs().at(0));
    };
    const auto ep = local_endpoint(
        "/a",
        {.parameters = {parameter("unit", "query", "kPa")}}
    );
    const auto cfg = create_config({ep});
    const auto before = hash_of(ep, cfg);
    auto moved = cfg;
    moved.device = x::uuid::create();
    EXPECT_NE(hash_of(ep, moved), before);
    auto asks = ep;
    asks.ic.messages[0].http.value().parameters[0].default_ = "psi";
    EXPECT_NE(hash_of(asks, cfg), before);
    const auto edit_field =
        [&](const std::function<void(synnax::icd::FloatJSONField &)> &edit) {
            auto out = ep;
            auto &payload = std::get<synnax::icd::JSONPayload>(
                out.ic.messages[1].payload
            );
            edit(std::get<synnax::icd::FloatJSONField>(payload.fields[0]));
            return out;
        };
    const auto other = edit_field([](auto &f) { f.pointer = "/other"; });
    EXPECT_NE(hash_of(other, cfg), before);
    const auto renamed = edit_field([](auto &f) { f.name = "PT-1"; });
    auto faster = cfg;
    faster.rate = x::telem::Rate(5000);
    EXPECT_EQ(hash_of(renamed, faster), before);
}

namespace {
/// @brief creates an endpoint at each path that reads the float at /value.
std::vector<Endpoint> create_value_endpoints(
    const synnax::Synnax &client,
    const std::vector<std::string> &paths
) {
    std::vector<Endpoint> eps;
    eps.reserve(paths.size());
    for (const auto &path: paths)
        eps.push_back(create_float_endpoint(client, path));
    return eps;
}

/// @brief polls an endpoint at each of paths, as create_value_endpoints creates them,
/// once against server.
std::pair<x::telem::Frame, common::ReadResult> read_paths(
    const testutil::Server &server,
    const std::vector<std::string> &paths,
    const Options &opts = {},
    const x::telem::Rate rate = x::telem::Rate(10000)
) {
    const auto client = new_test_client();
    return read_once(
        client,
        create_config(create_value_endpoints(client, paths), rate),
        server.base_url(),
        opts
    );
}
}

/// @brief every endpoint rejected with a 4xx status should return a temporary error
/// naming each status, so the pipeline backs off instead of stopping the task.
TEST(HTTPReadTask, AllEndpoints4xxBacksOff) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/a", "unauthorized", 401),
                route("/b", "forbidden", 403),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto [fr, res] = read_paths(server, {"/a", "/b"});
    ASSERT_OCCURRED_AS(res.error, errors::TEMPORARY_ERROR);
    EXPECT_FALSE(res.error.matches(errors::UNREACHABLE_ERROR));
    EXPECT_FALSE(res.error.matches(errors::CRITICAL_ERROR));
    EXPECT_EQ(fr.size(), 0);
    EXPECT_NE(res.error.data().find("GET"), std::string::npos);
    EXPECT_NE(
        res.error.data().find("/a returned 401: unauthorized"),
        std::string::npos
    );
    EXPECT_NE(res.error.data().find("/b returned 403: forbidden"), std::string::npos);
}

/// @brief it should stop the task with a critical error when an endpoint gets a 501 or
/// a 505, whether the other endpoint fails or succeeds, since the server does not
/// support the request.
TEST(HTTPReadTask, UnsupportedRequestStopsTask) {
    for (const auto &[code, other]: std::vector<std::pair<int, int>>{
             {501, 503},
             {505, 503},
             {501, 200},
             {505, 200},
         }) {
        SCOPED_TRACE(std::to_string(code) + " " + std::to_string(other));
        testutil::Server server(
            testutil::ServerConfig{
                .routes = {
                    route("/a", "unsupported", code),
                    route("/b", R"({"value": 1.0})", other),
                },
            }
        );
        ASSERT_NIL(server.start());
        const auto [fr, res] = read_paths(server, {"/a", "/b"});
        ASSERT_OCCURRED_AS(res.error, errors::UNSUPPORTED_ERROR);
        EXPECT_TRUE(res.error.matches(errors::CRITICAL_ERROR));
        EXPECT_NE(
            res.error.data().find("/a returned " + std::to_string(code)),
            std::string::npos
        );
    }
}

/// @brief a rejected request should be named without the API key in its query.
TEST(HTTPReadTask, RejectionLeavesOutQueryAPIKey) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/a", "unauthorized", 401)}}
    );
    ASSERT_NIL(server.start());
    const auto [fr, res] = read_paths(
        server,
        {"/a"},
        Options{.auth_query_params = {{"api_key", "hunter2"}}}
    );
    ASSERT_OCCURRED_AS(res.error, errors::TEMPORARY_ERROR);
    EXPECT_NE(
        res.error.data().find("GET " + server.base_url() + "/a returned 401"),
        std::string::npos
    );
    EXPECT_EQ(res.error.data().find("hunter2"), std::string::npos);
}

/// @brief a failed request should be named without the API key in its query.
TEST(HTTPReadTask, FailureLeavesOutQueryAPIKey) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {value_route("/slow", 2 * x::telem::SECOND)}}
    );
    ASSERT_NIL(server.start());
    const auto [fr, res] = read_paths(
        server,
        {"/slow"},
        Options{
            .timeout = 100 * x::telem::MILLISECOND,
            .auth_query_params = {{"api_key", "hunter2"}}
        }
    );
    ASSERT_OCCURRED_AS(res.error, errors::UNREACHABLE_ERROR);
    EXPECT_NE(
        res.error.data().find("GET " + server.base_url() + "/slow failed"),
        std::string::npos
    );
    EXPECT_EQ(res.error.data().find("hunter2"), std::string::npos);
}

/// @brief every endpoint rejected with a 5xx status should return a temporary error,
/// so the pipeline breaker backs off.
TEST(HTTPReadTask, AllEndpoints5xxBacksOff) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/a", "unavailable", 503),
                route("/b", "unavailable", 503),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto [fr, res] = read_paths(server, {"/a", "/b"});
    ASSERT_OCCURRED_AS(res.error, errors::TEMPORARY_ERROR);
    EXPECT_FALSE(res.error.matches(errors::UNREACHABLE_ERROR));
    EXPECT_EQ(fr.size(), 0);
    EXPECT_NE(res.error.data().find("/a returned 503"), std::string::npos);
    EXPECT_NE(res.error.data().find("/b returned 503"), std::string::npos);
}

/// @brief a mix of 4xx and 5xx rejections on every endpoint should return a temporary
/// error carrying each code.
TEST(HTTPReadTask, MixedStatusFailuresBackOff) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/a", "unauthorized", 401),
                route("/b", "unavailable", 503),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto [fr, res] = read_paths(server, {"/a", "/b"});
    ASSERT_OCCURRED_AS(res.error, errors::TEMPORARY_ERROR);
    EXPECT_EQ(fr.size(), 0);
    EXPECT_NE(res.error.data().find("401"), std::string::npos);
    EXPECT_NE(res.error.data().find("503"), std::string::npos);
}

/// @brief a rejected endpoint beside a working one should stay a warning carrying the
/// start of the body with its line breaks escaped, and the working endpoint's data
/// should come through.
TEST(HTTPReadTask, PartialStatusFailureWarnsWithOneLineBody) {
    std::string body = "<html>\n  <body>\n";
    for (int i = 0; i < 40; i++)
        body += "    <p>line " + std::to_string(i) + "</p>\n";
    body += "  </body>\n</html>";
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/a", body, 401),
                value_route("/b", x::telem::TimeSpan::ZERO()),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto eps = create_value_endpoints(client, {"/a", "/b"});
    const auto [fr, res] = read_once(client, create_config(eps), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 1);
    EXPECT_NEAR(fr.at<double>(eps[1].channels[0].key, 0), 1.0, 0.001);
    EXPECT_NE(
        res.warning.description.find(
            "/a returned 401: <html>\\n  <body>\\n    <p>line 0</p>"
        ),
        std::string::npos
    );
    EXPECT_EQ(res.warning.description.find("line 39"), std::string::npos);
    EXPECT_TRUE(res.warning.description.ends_with("..."));
    EXPECT_EQ(res.warning.description.find('\n'), std::string::npos);
}

/// @brief endpoints not sent because the device was unreachable should collapse into
/// one line of the unreachable error.
TEST(HTTPReadTask, SkippedEndpointsCollapseIntoOneLine) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                value_route("/slow", 2 * x::telem::SECOND),
                value_route("/a", x::telem::TimeSpan::ZERO()),
                value_route("/b", x::telem::TimeSpan::ZERO()),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto [fr, res] = read_paths(
        server,
        {"/slow", "/a", "/b"},
        Options{.timeout = 100 * x::telem::MILLISECOND, .max_concurrent_requests = 1}
    );
    ASSERT_OCCURRED_AS(res.error, errors::UNREACHABLE_ERROR);
    EXPECT_EQ(fr.size(), 0);
    EXPECT_NE(res.error.data().find("/slow"), std::string::npos);
    EXPECT_NE(res.error.data().find("did not send 2 requests"), std::string::npos);
    EXPECT_EQ(res.error.data().find("/a"), std::string::npos);
    EXPECT_EQ(res.error.data().find("at a time"), std::string::npos);
}

/// @brief more endpoints than slots overrunning the period should warn about the
/// cap.
TEST(HTTPReadTask, CapWarningWhenPollOverrunsPeriod) {
    const auto delay = 30 * x::telem::MILLISECOND;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                value_route("/a", delay),
                value_route("/b", delay),
                value_route("/c", delay),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto [fr, res] = read_paths(
        server,
        {"/a", "/b", "/c"},
        Options{.max_concurrent_requests = 1},
        x::telem::Rate(100)
    );
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 3);
    EXPECT_EQ(res.warning.message, "Falling behind poll rate");
    EXPECT_EQ(
        res.warning.description,
        "Polling 3 endpoints 1 at a time takes longer than the 10ms read period. "
        "Lower the rate or raise the max concurrent requests of the server."
    );
}

/// @brief more endpoints than slots finishing within the period should not warn.
TEST(HTTPReadTask, NoCapWarningWithinPeriod) {
    const auto delay = 30 * x::telem::MILLISECOND;
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                value_route("/a", delay),
                value_route("/b", delay),
                value_route("/c", delay),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto [fr, res] = read_paths(
        server,
        {"/a", "/b", "/c"},
        Options{.max_concurrent_requests = 1},
        x::telem::Rate(2)
    );
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 3);
    EXPECT_TRUE(res.warning.empty());
}

namespace {
/// @brief returns the config of an HTTPS test server with routes.
testutil::ServerConfig secure(std::vector<testutil::Route> routes) {
    return {
        .routes = std::move(routes),
        .secure = true,
        .cert_path = "driver/http/testutil/test_cert.pem",
        .key_path = "driver/http/testutil/test_key.pem",
    };
}
}

/// @brief it should read from an HTTPS server with SSL verification disabled.
TEST(HTTPReadTask, HTTPSReadSingleEndpoint) {
    testutil::Server server(secure({route("/api/data", R"({"value": 77.7})")}));
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_float_endpoint(client, "/api/data");
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 1);
    EXPECT_NEAR(fr.at<double>(ep.channels[0].key, 0), 77.7, 0.001);
}

/// @brief it should read multiple endpoints over HTTPS.
TEST(HTTPReadTask, HTTPSMultipleEndpoints) {
    testutil::Server server(secure({
        route("/api/temp", R"({"temp": 22.5})"),
        route("/api/pressure", R"({"pressure": 1015.0})"),
    }));
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto temp = create_float_endpoint(client, "/api/temp", "/temp");
    const auto pressure = create_float_endpoint(client, "/api/pressure", "/pressure");
    const auto [fr, res] = read_once(
        client,
        create_config({temp, pressure}),
        server.base_url()
    );
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 2);
    EXPECT_NEAR(fr.at<double>(temp.channels[0].key, 0), 22.5, 0.001);
    EXPECT_NEAR(fr.at<double>(pressure.channels[0].key, 0), 1015.0, 0.001);
}

/// @brief it should read repeated times from HTTPS endpoints.
TEST(HTTPReadTask, HTTPSRepeatedReads) {
    testutil::Server server(secure({route("/api/data", R"({"value": 55.5})")}));
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_float_endpoint(client, "/api/data");
    auto [source, processor] = make_source(
        client,
        create_config({ep}),
        server.base_url()
    );
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    for (int i = 0; i < 5; i++) {
        x::telem::Frame fr;
        auto res = source->read(breaker, fr);
        ASSERT_NIL(res.error);
        EXPECT_EQ(fr.size(), 1);
        EXPECT_NEAR(fr.at<double>(ep.channels[0].key, 0), 55.5, 0.001);
    }
    breaker.stop();
}

/// @brief it should POST to an HTTPS endpoint and read the response.
TEST(HTTPReadTask, HTTPSPostWithBody) {
    testutil::Server server(secure({query_route(R"({"result": 88.8})")}));
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/api/query", "/result", post_query());
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_EQ(fr.size(), 1);
    EXPECT_NEAR(fr.at<double>(ep.channels[0].key, 0), 88.8, 0.001);
}

/// @brief a timeout on every endpoint should return an unreachable error with the full
/// URL, so the pipeline backs off.
TEST(HTTPReadTask, TransportErrorTimeoutUnreachable) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {value_route("/api/slow", 2 * x::telem::SECOND)},
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto [fr, res] = read_once(
        client,
        create_config({create_float_endpoint(client, "/api/slow")}),
        server.base_url(),
        Options{.timeout = 100 * x::telem::MILLISECOND}
    );
    ASSERT_OCCURRED_AS(res.error, errors::UNREACHABLE_ERROR);
    EXPECT_NE(res.error.data().find("GET"), std::string::npos);
    EXPECT_NE(res.error.data().find("/api/slow"), std::string::npos);
    EXPECT_NE(res.error.data().find("failed"), std::string::npos);
    EXPECT_EQ(fr.size(), 0);
}

/// @brief when one endpoint times out but another responds, the successful endpoint's
/// data should come through with a warning for the timeout.
TEST(HTTPReadTask, TransportErrorPartialTimeout) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/api/fast", R"({"value": 42.0})"),
                value_route("/api/slow", 2 * x::telem::SECOND),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto eps = create_value_endpoints(client, {"/api/fast", "/api/slow"});
    const auto [fr, res] = read_once(
        client,
        create_config(eps),
        server.base_url(),
        Options{.timeout = 500 * x::telem::MILLISECOND}
    );
    ASSERT_NIL(res.error);
    EXPECT_NE(res.warning.description.find("/api/slow"), std::string::npos);
    EXPECT_NE(res.warning.description.find("failed"), std::string::npos);
    EXPECT_EQ(fr.size(), 1);
    EXPECT_NEAR(fr.at<double>(eps[0].channels[0].key, 0), 42.0, 0.001);
}

/// @brief when the first endpoint returns 5xx, it should write nothing, but the
/// second endpoint's data should still come through.
TEST(HTTPReadTask, PartialFailureFirstEndpoint5xx) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/api/failing", R"({"error":"internal"})", 500),
                route("/api/ok", R"({"value": 42.0})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto failing = create_endpoint(
        client,
        "/api/failing",
        {{field<synnax::icd::StringJSONField>("/error"), x::telem::STRING_T}}
    );
    const auto ok = create_float_endpoint(client, "/api/ok");
    const auto [fr, res] = read_once(
        client,
        create_config({failing, ok}),
        server.base_url()
    );
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Failed to read some data");
    EXPECT_NE(res.warning.description.find("GET"), std::string::npos);
    EXPECT_NE(res.warning.description.find("/api/failing"), std::string::npos);
    EXPECT_NE(res.warning.description.find("500"), std::string::npos);
    EXPECT_NE(
        res.warning.description.find(R"({"error":"internal"})"),
        std::string::npos
    );
    EXPECT_EQ(fr.size(), 1);
    EXPECT_NEAR(fr.at<double>(ok.channels[0].key, 0), 42.0, 0.001);
}

/// @brief when the second endpoint returns 4xx, it should write nothing, but the
/// first endpoint's data should still come through.
TEST(HTTPReadTask, PartialFailureSecondEndpointCritical4xx) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/api/ok", R"({"value": 42.0})"),
                route("/api/failing", R"({"error":"bad request"})", 400),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ok = create_float_endpoint(client, "/api/ok");
    const auto failing = create_endpoint(
        client,
        "/api/failing",
        {{field<synnax::icd::StringJSONField>("/error"), x::telem::STRING_T}}
    );
    const auto [fr, res] = read_once(
        client,
        create_config({ok, failing}),
        server.base_url()
    );
    ASSERT_NIL(res.error);
    EXPECT_NE(res.warning.description.find("GET"), std::string::npos);
    EXPECT_NE(res.warning.description.find("/api/failing"), std::string::npos);
    EXPECT_NE(res.warning.description.find("400"), std::string::npos);
    EXPECT_NE(
        res.warning.description.find(R"({"error":"bad request"})"),
        std::string::npos
    );
    EXPECT_EQ(fr.size(), 1);
    EXPECT_NEAR(fr.at<double>(ok.channels[0].key, 0), 42.0, 0.001);
}

/// @brief when the response of one endpoint lacks a field, that endpoint should write
/// nothing and warn, and the other endpoint's data should still come through.
TEST(HTTPReadTask, PartialFailureMissingFieldInSecondEndpoint) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/api/temp", R"({"temp": 25.0})"),
                route("/api/pressure", R"({"psi": 14.7})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto temp = create_float_endpoint(client, "/api/temp", "/temp");
    const auto pressure = create_float_endpoint(client, "/api/pressure", "/pressure");
    const auto [fr, res] = read_once(
        client,
        create_config({temp, pressure}),
        server.base_url()
    );
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Failed to read some data");
    EXPECT_EQ(
        res.warning.description,
        "Field /pressure not found in response from /api/pressure"
    );
    EXPECT_EQ(fr.size(), 1);
    EXPECT_NEAR(fr.at<double>(temp.channels[0].key, 0), 25.0, 0.001);
}

/// @brief when one endpoint returns invalid JSON, the other endpoint's data should
/// still come through with a warning.
TEST(HTTPReadTask, PartialFailureInvalidJSONInOneEndpoint) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/api/ok", R"({"value": 42.0})"),
                route("/api/broken", "not valid json{{{"),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ok = create_float_endpoint(client, "/api/ok");
    const auto broken = create_float_endpoint(client, "/api/broken", "/data");
    const auto [fr, res] = read_once(
        client,
        create_config({ok, broken}),
        server.base_url()
    );
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.description.starts_with(
        "Failed to read the response from /api/broken: "
    )) << res.warning.description;
    EXPECT_EQ(fr.size(), 1);
    EXPECT_NEAR(fr.at<double>(ok.channels[0].key, 0), 42.0, 0.001);
}

/// @brief when one endpoint has a value that does not convert, the other endpoint's
/// data should still come through with a warning.
TEST(HTTPReadTask, PartialFailureTypeConversionError) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/api/good", R"({"value": 42.0})"),
                route("/api/bad", R"({"count": 3.7})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto good = create_float_endpoint(client, "/api/good");
    const auto bad = create_endpoint(
        client,
        "/api/bad",
        {{field<synnax::icd::IntegerJSONField>("/count"), x::telem::INT32_T}}
    );
    const auto [fr, res] = read_once(
        client,
        create_config({good, bad}),
        server.base_url()
    );
    ASSERT_NIL(res.error);
    EXPECT_EQ(
        res.warning.description,
        "Failed to convert /count for channel " + bad.channels[0].name +
            ": field count: 3.7 is not an integer"
    );
    EXPECT_EQ(fr.size(), 1);
    EXPECT_NEAR(fr.at<double>(good.channels[0].key, 0), 42.0, 0.001);
}

/// @brief the sample clock should regulate the read rate so that multiple reads
/// take at least the expected duration.
TEST(HTTPReadTask, SampleClockRegulatesRate) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 1.0})")}}
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    auto [source, processor] = make_source(
        client,
        create_config({create_float_endpoint(client, "/api/data")}, x::telem::Rate(20)),
        server.base_url()
    );
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    const auto start = x::telem::Timestamp::now();
    for (int i = 0; i < 5; i++) {
        x::telem::Frame fr;
        ASSERT_NIL(source->read(breaker, fr).error);
    }
    const auto elapsed = x::telem::Timestamp::now() - start;
    breaker.stop();
    // 5 reads at 20 Hz take at least 250ms. Allow some tolerance.
    EXPECT_GE(elapsed, 200 * x::telem::MILLISECOND);
}

/// @brief the sample clock should not prevent data from being read correctly.
TEST(HTTPReadTask, SampleClockDoesNotAffectData) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 99.9})")}}
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    const auto ep = create_float_endpoint(client, "/api/data");
    auto [source, processor] = make_source(
        client,
        create_config({ep}, x::telem::Rate(50)),
        server.base_url()
    );
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    for (int i = 0; i < 3; i++) {
        x::telem::Frame fr;
        ASSERT_NIL(source->read(breaker, fr).error);
        EXPECT_EQ(fr.size(), 1);
        EXPECT_NEAR(fr.at<double>(ep.channels[0].key, 0), 99.9, 0.001);
    }
    breaker.stop();
}

/// @brief it should send the value of each query parameter of the request message:
/// the value of its binding, or else its default. A repeated name sends each value.
TEST(HTTPReadTask, EndpointQueryParams) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 42.0})")}}
    );
    ASSERT_NIL(server.start());
    const auto key = parameter("api_key", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY);
    const auto format = parameter(
        "format",
        synnax::icd::HTTP_PARAMETER_LOCATION_QUERY,
        "json"
    );
    const auto pump = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY, "p");
    const auto fan = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY, "f");
    const auto ep = local_endpoint(
        "/api/data",
        {.parameters = {key, pump, format, fan}, .bindings = {text(key.key, "abc123")}}
    );
    const auto [fr, res] = read_local(ep, server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_NEAR(fr.at<double>(2, 0), 42.0, 0.001);
    const auto requests = server.received_requests();
    ASSERT_EQ(requests.size(), 1);
    EXPECT_EQ(
        requests[0].query_params,
        (std::multimap<std::string, std::string>{
            {"api_key", "abc123"},
            {"format", "json"},
            {"id", "p"},
            {"id", "f"},
        })
    );
}

/// @brief it should send the value of each header parameter of the request message.
TEST(HTTPReadTask, EndpointHeaders) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 1.0})")}}
    );
    ASSERT_NIL(server.start());
    const auto accept = parameter(
        "Accept",
        synnax::icd::HTTP_PARAMETER_LOCATION_HEADER
    );
    const auto ep = local_endpoint(
        "/api/data",
        {.parameters = {accept}, .bindings = {text(accept.key, "application/json")}}
    );
    ASSERT_NIL(read_local(ep, server.base_url()).second.error);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    const auto it = reqs[0].headers.find("Accept");
    ASSERT_NE(it, reqs[0].headers.end());
    EXPECT_EQ(it->second, "application/json");
}

/// @brief it should leave out a header or a query parameter with no binding and no
/// default: no such header goes out, and no name= goes in the query.
TEST(HTTPReadTask, LeavesOutOpenHeaderAndQueryParameter) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 1.0})")}}
    );
    ASSERT_NIL(server.start());
    const auto token = parameter(
        "X-Token",
        synnax::icd::HTTP_PARAMETER_LOCATION_HEADER
    );
    const auto scale = parameter("scale", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY);
    const auto ep = local_endpoint("/api/data", {.parameters = {token, scale}});
    ASSERT_NIL(read_local(ep, server.base_url()).second.error);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].headers.count("X-Token"), 0);
    EXPECT_EQ(reqs[0].query_params.count("scale"), 0);
}

/// @brief it should put the value of a path parameter in the path, and name that path
/// in a warning about the response.
TEST(HTTPReadTask, FillsPathParameter) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/devices/pump-1/status", "{}")}}
    );
    ASSERT_NIL(server.start());
    const auto id = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH);
    const auto ep = local_endpoint(
        "/devices/{id}/status",
        {.parameters = {id}, .bindings = {text(id.key, "pump-1")}}
    );
    const auto [fr, res] = read_local(ep, server.base_url());
    ASSERT_NIL(res.error);
    ASSERT_EQ(server.received_requests().size(), 1);
    EXPECT_EQ(
        res.warning.description,
        "Field /value not found in response from /devices/pump-1/status"
    );
}

/// @brief it should send the body of a POST request with the Content-Type of its JSON
/// format.
TEST(HTTPReadTask, POSTSetsContentTypeJSON) {
    testutil::Server server(testutil::ServerConfig{.routes = {query_route()}});
    ASSERT_NIL(server.start());
    ASSERT_NIL(read_local(local_endpoint("/api/query", post_query()), server.base_url())
                   .second.error);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, QUERY_BODY);
    EXPECT_EQ(content_type(reqs[0]), "application/json");
}

/// @brief it should send a text body with the Content-Type text/plain.
TEST(HTTPReadTask, POSTSetsContentTypeText) {
    testutil::Server server(testutil::ServerConfig{.routes = {query_route()}});
    ASSERT_NIL(server.start());
    synnax::icd::DelimitedTextField level;
    level.key = x::uuid::create();
    level.name = "level";
    level.default_ = 3;
    const auto ep = local_endpoint(
        "/api/query",
        {.method = "POST", .body = synnax::icd::TextPayload{.fields = {level}}}
    );
    ASSERT_NIL(read_local(ep, server.base_url()).second.error);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, "3");
    EXPECT_EQ(content_type(reqs[0]), "text/plain");
}

/// @brief it should send no body for a POST request whose message encodes to no bytes,
/// with the form Content-Type that libcurl gives a POST, as v0.62.1 sent it.
TEST(HTTPReadTask, EmptyBodySendsTheContentTypeOfV0621) {
    testutil::Server server(testutil::ServerConfig{.routes = {query_route()}});
    ASSERT_NIL(server.start());
    const auto ep = local_endpoint(
        "/api/query",
        {.method = "POST", .body = synnax::icd::TextPayload{}}
    );
    ASSERT_NIL(read_local(ep, server.base_url()).second.error);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, "");
    EXPECT_EQ(
        content_types(reqs[0]),
        std::vector<std::string>{"application/x-www-form-urlencoded"}
    );
}

/// @brief it should send no body and no Content-Type for a GET request, even when its
/// message holds fields.
TEST(HTTPReadTask, GETSendsNoBody) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 42.0})")}}
    );
    ASSERT_NIL(server.start());
    const auto ep = local_endpoint(
        "/api/data",
        {.method = "GET", .body = post_query().body}
    );
    ASSERT_NIL(read_local(ep, server.base_url()).second.error);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, "");
    EXPECT_TRUE(content_types(reqs[0]).empty());
}

/// @brief it should send a Content-Type header parameter in place of the type of the
/// format, whatever its letter case.
TEST(HTTPReadTask, ContentTypeParameterWins) {
    testutil::Server server(testutil::ServerConfig{.routes = {query_route()}});
    ASSERT_NIL(server.start());
    auto sent = post_query();
    sent.parameters = {parameter(
        "content-type",
        synnax::icd::HTTP_PARAMETER_LOCATION_HEADER,
        "application/vnd.plant+json"
    )};
    ASSERT_NIL(
        read_local(local_endpoint("/api/query", sent), server.base_url()).second.error
    );
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(
        content_types(reqs[0]),
        std::vector<std::string>{"application/vnd.plant+json"}
    );
}

/// @brief it should encode the body again for each poll, so a random default sends a
/// new value each time.
TEST(HTTPReadTask, EncodesBodyOnEachPoll) {
    testutil::Server server(testutil::ServerConfig{.routes = {query_route()}});
    ASSERT_NIL(server.start());
    auto id = field<synnax::icd::UUIDJSONField>("/id");
    id.default_ = synnax::icd::RandomUUIDDefault{};
    const auto ep = local_endpoint(
        "/api/query",
        {.method = "POST", .body = synnax::icd::JSONPayload{.fields = {id}}}
    );
    ReadTaskConfig cfg;
    cfg.device = x::uuid::create();
    cfg.rate = x::telem::Rate(10000);
    cfg.endpoints = {ep.endpoint};
    auto [source, processor] = make_source(
        ASSERT_NIL_P(build_endpoints(resources_of(ep), cfg.endpoints)),
        cfg,
        server.base_url()
    );
    for (int i = 0; i < 2; i++)
        ASSERT_NIL(read_from(*source).second.error);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 2);
    const auto first = x::json::json::parse(reqs[0].body).at("id").get<std::string>();
    const auto second = x::json::json::parse(reqs[1].body).at("id").get<std::string>();
    EXPECT_NE(first, second);
}

namespace {
/// @brief Pressures is one read of an endpoint whose message holds a field p2 and a
/// float field p3.
struct Pressures {
    Endpoint endpoint;
    x::telem::Frame frame;
    common::ReadResult result;
};

/// @brief reads body once from /api/pressures, where p2 is the field beside /p3, which
/// skips its invalid values when invalid_skipped is true.
Pressures read_pressures(
    const std::string &body,
    const std::pair<synnax::icd::JSONField, x::telem::DataType> &p2,
    const bool nan_filled,
    const bool invalid_skipped = false
) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/pressures", body)}}
    );
    if (const auto err = server.start(); err)
        return {.result = common::ReadResult{.error = err}};
    const auto client = new_test_client();
    auto ep = create_endpoint(
        client,
        "/api/pressures",
        {p2, {field<synnax::icd::FloatJSONField>("/p3"), x::telem::FLOAT64_T}}
    );
    auto cfg = create_config({ep});
    cfg.nan_fill_enabled = nan_filled;
    cfg.endpoints[0].messages[0].bindings[0].invalid_skipped = invalid_skipped;
    auto [fr, res] = read_once(client, std::move(cfg), server.base_url());
    return {
        .endpoint = std::move(ep),
        .frame = std::move(fr),
        .result = std::move(res)
    };
}

/// @brief returns a float field at /p2 on a channel of data_type.
std::pair<synnax::icd::JSONField, x::telem::DataType>
float_p2(const x::telem::DataType &data_type = x::telem::FLOAT64_T) {
    return {field<synnax::icd::FloatJSONField>("/p2"), data_type};
}
}

/// @brief it should write nothing for the message of a float field that the
/// response lacks when NaN fill is off.
TEST(HTTPReadTask, MissingFloatDropsGroupByDefault) {
    const auto p = read_pressures(
        R"({"p3": 1.5})",
        float_p2(x::telem::FLOAT32_T),
        false
    );
    ASSERT_NIL(p.result.error);
    EXPECT_EQ(
        p.result.warning.description,
        "Field /p2 not found in response from /api/pressures"
    );
    EXPECT_EQ(p.frame.size(), 0);
}

/// @brief it should write NaN for a missing float field and keep the rest of the
/// message when NaN fill is on.
TEST(HTTPReadTask, MissingFloatFilledWithNaN) {
    const auto p = read_pressures(
        R"({"p3": 1.5})",
        float_p2(x::telem::FLOAT32_T),
        true
    );
    ASSERT_NIL(p.result.error);
    EXPECT_EQ(p.result.warning.message, "Failed to read some data");
    EXPECT_EQ(
        p.result.warning.description,
        "Field /p2 not found in response from /api/pressures"
    );
    const auto &chs = p.endpoint.channels;
    ASSERT_EQ(p.frame.size(), 2);
    EXPECT_TRUE(std::isnan(p.frame.at<float>(chs[0].key, 0)));
    EXPECT_EQ(p.frame.at<double>(chs[1].key, 0), 1.5);
    EXPECT_GT(group_time(p.frame, 0), 0);
}

/// @brief it should write NaN for a float field that fails to convert when NaN fill
/// is on, and name the field and its channel.
TEST(HTTPReadTask, UnconvertibleFloatFilledWithNaN) {
    const auto p = read_pressures(R"({"p2": "INVALID", "p3": 1.5})", float_p2(), true);
    ASSERT_NIL(p.result.error);
    const auto &chs = p.endpoint.channels;
    EXPECT_EQ(
        p.result.warning.description,
        "Failed to convert /p2 for channel " + chs[0].name +
            R"(: field p2: invalid number "INVALID")"
    );
    ASSERT_EQ(p.frame.size(), 2);
    EXPECT_TRUE(std::isnan(p.frame.at<double>(chs[0].key, 0)));
    EXPECT_EQ(p.frame.at<double>(chs[1].key, 0), 1.5);
}

/// @brief it should write the default of a missing field with no warning.
TEST(HTTPReadTask, FieldWithDefaultDoesNotWarn) {
    auto p2 = field<synnax::icd::FloatJSONField>("/p2");
    p2.default_ = 5.0;
    const auto p = read_pressures(R"({"p3": 1.5})", {p2, x::telem::FLOAT64_T}, true);
    ASSERT_NIL(p.result.error);
    EXPECT_TRUE(p.result.warning.empty());
    EXPECT_EQ(p.frame.at<double>(p.endpoint.channels[0].key, 0), 5.0);
}

/// @brief it should write nothing for the message of a non-float field that fails
/// to convert, even when NaN fill is on.
TEST(HTTPReadTask, InvalidIntegerDropsGroupWhenFilled) {
    const auto p = read_pressures(
        R"({"p2": "INVALID", "p3": 1.5})",
        {field<synnax::icd::IntegerJSONField>("/p2"), x::telem::INT32_T},
        true
    );
    ASSERT_NIL(p.result.error);
    EXPECT_EQ(
        p.result.warning.description,
        "Failed to convert /p2 for channel " + p.endpoint.channels[0].name +
            R"(: field p2: invalid number "INVALID")"
    );
    EXPECT_EQ(p.frame.size(), 0);
}

/// @brief it should write nothing and send no warning for an invalid value of a field
/// that skips them, write the other field, and note that the field had no value yet.
TEST(HTTPReadTask, SkipsInvalidValueWithNoWarning) {
    for (const std::string body:
         {R"({"p3": 1.5})",
          R"({"p2": null, "p3": 1.5})",
          R"({"p2": {}, "p3": 1.5})",
          R"({"p2": "INVALID", "p3": 1.5})",
          R"({"p2": "NaN", "p3": 1.5})"})
        for (const bool nan_filled: {false, true}) {
            SCOPED_TRACE(body + (nan_filled ? " with NaN fill" : ""));
            const auto p = read_pressures(body, float_p2(), nan_filled, true);
            ASSERT_NIL(p.result.error);
            EXPECT_TRUE(p.result.warning.empty()) << p.result.warning.description;
            EXPECT_EQ(
                p.result.note,
                "Waiting for the first valid value of /p2 (/api/pressures)."
            );
            ASSERT_EQ(p.frame.size(), 1);
            EXPECT_EQ(p.frame.at<double>(p.endpoint.channels[1].key, 0), 1.5);
        }
}

/// @brief it should write a valid value of a field that skips invalid ones, with no
/// note.
TEST(HTTPReadTask, WritesValidValueOfSkippingField) {
    const auto p = read_pressures(R"({"p2": 2.5, "p3": 1.5})", float_p2(), false, true);
    ASSERT_NIL(p.result.error);
    EXPECT_TRUE(p.result.warning.empty());
    EXPECT_EQ(p.result.note, "");
    EXPECT_EQ(p.frame.at<double>(p.endpoint.channels[0].key, 0), 2.5);
    EXPECT_EQ(p.frame.at<double>(p.endpoint.channels[1].key, 0), 1.5);
}

/// @brief it should name the skipped fields of all endpoints in one sentence.
TEST(HTTPReadTask, NamesSkippedFieldsOfAllEndpointsInOneSentence) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                route("/api/a", R"({"value": null})"),
                route("/api/b", R"({"value": null})"),
            },
        }
    );
    ASSERT_NIL(server.start());
    ReadTaskConfig cfg;
    cfg.device = x::uuid::create();
    cfg.rate = x::telem::Rate(10000);
    driver::icd::Resources resources;
    synnax::channel::Key key = 2;
    for (const std::string path: {"/api/a", "/api/b"}) {
        auto ep = message_endpoint(
            path,
            synnax::icd::JSONPayload{
                .fields = {field<synnax::icd::FloatJSONField>("/value")},
            },
            {{.key = key++, .name = path, .data_type = x::telem::FLOAT64_T}},
            Sent{}
        );
        ep.endpoint.messages[0].bindings[0].invalid_skipped = true;
        cfg.endpoints.push_back(ep.endpoint);
        resources.icds.push_back(ep.ic);
        resources.channels.emplace(ep.channels[0].key, ep.channels[0]);
    }
    auto endpoints = ASSERT_NIL_P(build_endpoints(resources, cfg.endpoints));
    auto [source, processor] = make_source(
        std::move(endpoints),
        cfg,
        server.base_url()
    );
    EXPECT_EQ(
        read_from(*source).second.note,
        "Waiting for the first valid value of /value (/api/a) and /value (/api/b)."
    );
    ASSERT_NIL(source->stop());
}

/// @brief it should skip a value with decimals that an integer channel cannot hold,
/// with no warning, and write the other fields.
TEST(HTTPReadTask, SkipsDecimalsOfIntegerChannelWithNoWarning) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {route("/api/data", R"({"count": 1.5, "value": 2.5})")},
        }
    );
    ASSERT_NIL(server.start());
    auto ep = message_endpoint(
        "/api/data",
        synnax::icd::JSONPayload{
            .fields =
                {
                    field<synnax::icd::FloatJSONField>("/count"),
                    field<synnax::icd::FloatJSONField>("/value"),
                },
        },
        {
            {.key = 2, .name = "count", .data_type = x::telem::INT32_T},
            {.key = 3, .name = "value", .data_type = x::telem::FLOAT64_T},
        },
        Sent{}
    );
    ep.endpoint.messages[0].bindings[0].invalid_skipped = true;
    const auto [fr, res] = read_local(ep, server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_TRUE(res.truncated.empty());
    EXPECT_EQ(res.note, "Waiting for the first valid value of /count (/api/data).");
    EXPECT_FALSE(fr.contains(2));
    EXPECT_EQ(fr.at<double>(3, 0), 2.5);
}

/// @brief it should start each run with no note of the run before.
TEST(HTTPReadTask, ForgetsSkippedFieldsOnRestart) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": "off"})")}}
    );
    ASSERT_NIL(server.start());
    auto ep = local_endpoint("/api/data");
    ep.endpoint.messages[0].bindings[0].invalid_skipped = true;
    ReadTaskConfig cfg;
    cfg.device = x::uuid::create();
    cfg.rate = x::telem::Rate(10000);
    cfg.endpoints = {ep.endpoint};
    auto endpoints = ASSERT_NIL_P(build_endpoints(resources_of(ep), cfg.endpoints));
    auto [source, processor] = make_source(
        std::move(endpoints),
        cfg,
        server.base_url()
    );
    EXPECT_EQ(
        read_from(*source).second.note,
        "Waiting for the first valid value of /value (/api/data)."
    );
    ASSERT_NIL(source->stop());
    server.stop();
    x::breaker::Breaker cancel;
    ASSERT_NIL(source->start("", cancel));
    EXPECT_EQ(read_from(*source).second.note, "");
}

/// @brief it should write no NaN when a request fails, so an outage can never look
/// like a real reading.
TEST(HTTPReadTask, FailedRequestWritesNothingWhenFilled) {
    for (const auto &[status, body]: std::vector<std::pair<int, std::string>>{
             {500, "{}"},
             {200, "not json"},
         }) {
        testutil::Server server(
            testutil::ServerConfig{
                .routes = {
                    route("/api/down", body, status),
                    route("/api/up", R"({"up": 1.5})"),
                },
            }
        );
        ASSERT_NIL(server.start());
        const auto client = new_test_client();
        const auto down = create_float_endpoint(client, "/api/down", "/speed");
        const auto up = create_float_endpoint(client, "/api/up", "/up");
        auto cfg = create_config({down, up});
        cfg.nan_fill_enabled = true;
        const auto [fr, res] = read_once(client, std::move(cfg), server.base_url());
        ASSERT_NIL(res.error);
        EXPECT_EQ(res.warning.message, "Failed to read some data");
        EXPECT_THAT(res.warning.description, ::testing::HasSubstr("/api/down"));
        EXPECT_FALSE(fr.contains(down.channels[0].key));
        ASSERT_EQ(fr.times->size(), 1U);
        EXPECT_EQ(fr.times->at(0).group, 1U);
        EXPECT_EQ(fr.at<double>(up.channels[0].key, 0), 1.5);
    }
}

/// @brief it should warn and write nothing for a response that matches no message.
TEST(HTTPReadTask, ResponseMatchingNoMessageWarns) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {route("/api/data", R"({"type": "other", "value": 1.0})")},
        }
    );
    ASSERT_NIL(server.start());
    const auto client = new_test_client();
    synnax::icd::StringJSONMatch match;
    match.pointer = "/type";
    match.value = "status";
    const auto ep = create_endpoint(
        client,
        "/api/data",
        {{field<synnax::icd::FloatJSONField>("/value"), x::telem::FLOAT64_T}},
        match
    );
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_EQ(res.warning.message, "Failed to read some data");
    EXPECT_EQ(
        res.warning.description,
        "The response from /api/data matches no message"
    );
    EXPECT_EQ(fr.size(), 0);
}

/// @brief it should build the reader of each endpoint from the messages of its ICD.
TEST(HTTPReadTask, BuildEndpointsReadsEachEndpoint) {
    const auto client = new_test_client();
    const auto a = create_float_endpoint(client, "/a", "/v");
    const auto b = create_float_endpoint(client, "/b", "/v");
    auto endpoints = ASSERT_NIL_P(build_endpoints(client, {a.endpoint, b.endpoint}));
    ASSERT_EQ(endpoints.readers.size(), 2);
    EXPECT_EQ(endpoints.inputs.at(b.channels[0].key).ch.name, b.channels[0].name);
    const x::telem::Timestamp received(1000);
    x::telem::Frame fr;
    ASSERT_EQ(
        ASSERT_NIL_P(endpoints.readers[1].read(bytes(R"({"v": 2.5})"), received, fr)),
        0U
    );
    EXPECT_EQ(fr.at<double>(b.channels[0].key, 0), 2.5);
    EXPECT_EQ(group_time(fr, 1), received.nanoseconds());
    EXPECT_FALSE(fr.contains(a.channels[0].key));
    ASSERT_EQ(endpoints.requests.size(), 2);
    EXPECT_EQ(endpoints.requests[1].config.path, "/b");
}

/// @brief it should read a field with a scale as float64 and bind the curve of the
/// scale to its channel, and refuse a scale that the Core does not hold.
TEST(HTTPReadTask, BuildEndpointsBindsScales) {
    auto client = new_test_client();
    const auto scale = synnax::scale::testutil::line(2);
    auto ep = create_endpoint(
        client,
        "/a",
        {{field<synnax::icd::FloatJSONField>("/v"), x::telem::INT16_T}}
    );
    ep.endpoint.messages[0].bindings[0].scale = scale.key;
    client.scales = synnax::scale::testutil::client({});
    ASSERT_OCCURRED_AS_P(
        build_endpoints(client, {ep.endpoint}),
        driver::errors::CONFIGURATION_ERROR
    );
    client.scales = synnax::scale::testutil::client({scale});
    auto endpoints = ASSERT_NIL_P(build_endpoints(client, {ep.endpoint}));
    const auto key = ep.channels[0].key;
    EXPECT_TRUE(endpoints.inputs.at(key).curve.has_value());
    x::telem::Frame fr;
    ASSERT_NIL_P(
        endpoints.readers[0].read(bytes(R"({"v": 2.5})"), x::telem::Timestamp(1000), fr)
    );
    EXPECT_EQ(fr.at<double>(key, 0), 2.5);
}

/// @brief it should build the request of an endpoint from its request message, with
/// the idempotent flag of the message.
TEST(HTTPReadTask, BuildEndpointsBuildsRequest) {
    for (const bool idempotent: {false, true}) {
        auto query = post_query();
        query.idempotent = idempotent;
        const auto ep = local_endpoint("/a", query);
        const auto endpoints = ASSERT_NIL_P(
            build_endpoints(resources_of(ep), {ep.endpoint})
        );
        const auto &req = endpoints.requests.at(0);
        EXPECT_EQ(req.config.method, Method::POST);
        EXPECT_EQ(req.config.path, "/a");
        EXPECT_EQ(req.config.request_content_type, "application/json");
        EXPECT_EQ(req.config.idempotent, idempotent);
        EXPECT_TRUE(req.body.has_value());
    }
}

/// @brief it should reject an endpoint with no ICD or no request.
TEST(HTTPReadTask, BuildEndpointsRejectsEndpointWithNoRequest) {
    ReadEndpoint no_icd;
    no_icd.request = synnax::icd::WriteMessage{.message = x::uuid::create()};
    auto no_request = local_endpoint("/a");
    no_request.endpoint.request.reset();
    for (const auto &ep: {no_icd, no_request.endpoint}) {
        const auto err = build_endpoints(resources_of(no_request), {ep}).second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_EQ(
            err.data(),
            "An endpoint sends no request. Open the task and pick a request for it."
        );
    }
}

/// @brief it should reject an endpoint that reads no messages, and name it by its
/// request.
TEST(HTTPReadTask, BuildEndpointsRejectsEndpointWithNoMessages) {
    auto ep = local_endpoint("/a");
    ep.endpoint.messages.clear();
    const auto err = build_endpoints(resources_of(ep), {ep.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /a reads no messages. Open the task and pick a message for it."
    );
}

/// @brief it should reject two endpoints that write to one channel, and name both.
TEST(HTTPReadTask, BuildEndpointsRejectsChannelOfTwoEndpoints) {
    const auto client = new_test_client();
    const auto a = create_float_endpoint(client, "/a");
    auto b = create_float_endpoint(client, "/b");
    b.endpoint.messages[0].bindings[0].channel = a.channels[0].key;
    const auto err = build_endpoints(client, {a.endpoint, b.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /a and endpoint GET /b write to the same channel " +
            std::to_string(a.channels[0].key)
    );
}

/// @brief it should name each of two endpoints that send one request by the path that
/// its path parameter fills, so that a clash of their channels names both apart.
TEST(HTTPReadTask, BuildEndpointsNamesEndpointsByFilledPath) {
    const auto unit = parameter("unit", synnax::icd::HTTP_PARAMETER_LOCATION_PATH);
    const auto three = local_endpoint(
        "/units/{unit}/readings",
        {.parameters = {unit}, .bindings = {text(unit.key, "3")}}
    );
    auto seven = three.endpoint;
    seven.key = "seven";
    seven.request = synnax::icd::WriteMessage{
        .message = three.ic.messages[0].key,
        .bindings = {text(unit.key, "7")},
    };
    const auto err = build_endpoints(resources_of(three), {three.endpoint, seven})
                         .second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /units/3/readings and endpoint GET /units/7/readings write to "
        "the same channel 2"
    );
}

/// @brief it should reject an endpoint whose ICD does not exist.
TEST(HTTPReadTask, BuildEndpointsRejectsMissingICD) {
    const auto ep = local_endpoint("/a");
    const auto err = build_endpoints(driver::icd::Resources{}, {ep.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "The ICD " + ep.ic.key.to_string() + " of an endpoint does not exist"
    );
}

/// @brief it should reject an endpoint whose ICD does not have its request message.
TEST(HTTPReadTask, BuildEndpointsRejectsMissingRequest) {
    auto ep = local_endpoint("/a");
    ep.endpoint.request.value().message = x::uuid::create();
    const auto err = build_endpoints(resources_of(ep), {ep.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(err.data(), "The ICD Plant does not have the request of an endpoint");
}

/// @brief it should reject a request message with no HTTP request, a request that the
/// request config refuses, and a body that its encoder refuses. The error of the body
/// names the endpoint by its filled path.
TEST(HTTPReadTask, BuildEndpointsRejectsRequestThatRefuses) {
    auto no_http = local_endpoint("/a");
    no_http.ic.messages[0].http.reset();
    const auto open = local_endpoint(
        "/a/{id}",
        {.parameters = {parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH)}}
    );
    const auto id = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH);
    auto unknown = post_query();
    unknown.parameters = {id};
    unknown.bindings = {text(id.key, "3"), text(x::uuid::create(), "x")};
    const auto bad_body = local_endpoint("/a/{id}", unknown);
    for (const auto &[ep, want]: {
             std::pair{no_http, std::string("message GET /a: it has no HTTP request")},
             std::pair{
                 open,
                 std::string("endpoint GET /a/{id}: parameter id needs a value")
             },
             std::pair{
                 bad_body,
                 std::string("endpoint POST /a/3: message POST /a/{id}: ")
             },
         }) {
        const auto err = build_endpoints(resources_of(ep), {ep.endpoint}).second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_TRUE(err.data().starts_with(want)) << err.data();
    }
}

/// @brief it should name an endpoint with an empty path as a new endpoint in an error.
TEST(HTTPReadTask, BuildEndpointsNamesEndpointWithEmptyPath) {
    const auto ep = local_endpoint("");
    const auto err = build_endpoints(
                         driver::icd::Resources{.icds = {ep.ic}},
                         {ep.endpoint}
    )
                         .second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(err.data(), "new GET endpoint: message Status: channel 2 does not exist");
}

/// @brief it should name the endpoint in an error that the reader of its messages
/// returns, and reject a binding to a channel that does not exist.
TEST(HTTPReadTask, BuildEndpointsNamesEndpointOfMessageError) {
    const auto client = new_test_client();
    for (const synnax::channel::Key key: {0U, 1U}) {
        auto ep = create_float_endpoint(client, "/a").endpoint;
        ep.messages[0].bindings[0].channel = key;
        const auto err = build_endpoints(client, {ep}).second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_EQ(
            err.data(),
            "endpoint GET /a: message Status: channel " + std::to_string(key) +
                " does not exist"
        );
    }
}

/// @brief it should fail to configure a task whose endpoint sends no request, one from
/// before ICDs included, and tell the user what to do.
TEST(HTTPReadTask, ConfigureRejectsEndpointWithNoRequest) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_read_test_rack"))
    );
    const auto server = ASSERT_NIL_P(
        testutil::create_server(*client, rack.key, "http://localhost:1")
    );
    const x::json::json bare = {{"method", "GET"}, {"path", "/a"}};
    auto before_icds = bare;
    before_icds["index"] = "f";
    before_icds["fields"] = {{{"key", "f"}, {"pointer", "/v"}, {"channel", 1}}};
    for (const auto &ep: {bare, before_icds}) {
        const auto err = configure_read(
                             std::make_shared<task::MockContext>(client),
                             create_task(
                                 x::json::json::array({ep}),
                                 server.key.to_string()
                             ),
                             std::make_shared<Processor>(),
                             secret::Reader(client, secret::Config{})
        )
                             .second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_EQ(
            err.data(),
            "An endpoint sends no request. Open the task and pick a request for it."
        );
    }
}

/// @brief it should configure a task that reads from a stored server.
TEST(HTTPReadTask, ConfigureReadsStoredServer) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_read_test_rack"))
    );
    const auto server = ASSERT_NIL_P(
        testutil::create_server(*client, rack.key, "http://localhost:1")
    );
    const auto ep = create_float_endpoint(*client, "/a");
    const auto res = ASSERT_NIL_P(configure_read(
        std::make_shared<task::MockContext>(client),
        create_task(
            x::json::json::array({ep.endpoint.to_json()}),
            server.key.to_string()
        ),
        std::make_shared<Processor>(),
        secret::Reader(client, secret::Config{})
    ));
    EXPECT_NE(res.task, nullptr);
}

/// @brief it should send the login in a file that changed while the task was stopped.
TEST(HTTPReadTask, StartReadsLoginFileAgain) {
    testutil::Server peer({.routes = {value_route("/a", x::telem::TimeSpan::ZERO())}});
    ASSERT_NIL(peer.start());
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_read_test_rack"))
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
    const auto ep = create_float_endpoint(*client, "/a");
    auto task = create_task(
        x::json::json::array({ep.endpoint.to_json()}),
        server.key.to_string()
    );
    task.config["rate"] = 100.0;
    const auto res = ASSERT_NIL_P(configure_read(
        std::make_shared<task::MockContext>(client),
        task,
        std::make_shared<Processor>(),
        token.reader(*client)
    ));
    x::breaker::Breaker cancel;
    synnax::task::Command start{.type = synnax::task::START_CMD_TYPE, .key = "start"};
    for (const std::string value: {"old", "new"}) {
        token.write(value);
        res.task->exec(start, cancel);
        ASSERT_EVENTUALLY_FALSE(peer.received_requests().empty());
        res.task->stop(false);
        const auto headers = peer.received_requests().front().headers;
        EXPECT_EQ(headers.find("Authorization")->second, "Bearer " + value);
        peer.clear_requests();
    }
}

/// @brief it should store the samples of every endpoint when the responses of one read
/// fit in a message to the Core alone and not together, also when the channels of the
/// endpoints took one time in an earlier write.
TEST(HTTPReadTask, StoresResponsesThatAreTooLargeTogether) {
    // Three texts of this length are over the 32 MiB that the Core receives.
    constexpr std::size_t length = 12'000'000;
    const std::vector<std::string> paths{"/a", "/b", "/c"};
    std::vector<testutil::Route> routes;
    for (const auto &path: paths) {
        std::string value;
        value.resize(length, path[1]);
        routes.push_back(route(path, R"({"value": ")" + value + R"("})"));
    }
    testutil::Server peer({.routes = std::move(routes)});
    ASSERT_NIL(peer.start());
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_read_test_rack"))
    );
    const auto server = ASSERT_NIL_P(
        testutil::create_server(*client, rack.key, peer.base_url())
    );
    std::vector<synnax::channel::Channel> channels;
    std::vector<synnax::channel::Key> keys;
    auto endpoints = x::json::json::array();
    for (const auto &path: paths) {
        const auto ep = create_endpoint(
            *client,
            path,
            {{field<synnax::icd::StringJSONField>("/value"), x::telem::STRING_T}}
        );
        endpoints.push_back(ep.endpoint.to_json());
        channels.push_back(ep.channels[0]);
        keys.push_back(ep.channels[0].key);
    }
    const auto start = x::telem::Timestamp::now();
    auto writer = ASSERT_NIL_P(
        client->telem.open_writer(timed_writer_config(keys, start - x::telem::MINUTE))
    );
    x::telem::Frame shared;
    for (const auto key: keys)
        shared.emplace(key, x::telem::Series(std::string("shared")));
    shared.emplace_time(0, x::telem::Series(start - x::telem::MINUTE));
    ASSERT_NIL(writer.write(shared));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());

    const auto res = ASSERT_NIL_P(configure_read(
        std::make_shared<task::SynnaxContext>(
            client,
            std::make_shared<task::StatusCache>(client->statuses),
            std::make_shared<task::DeviceStatusCache>(client, 0),
            std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error>{
                nullptr,
                x::errors::NIL
            },
            std::make_shared<bypass::Bus>(),
            std::make_shared<control::States>()
        ),
        create_task(endpoints, server.key.to_string()),
        std::make_shared<Processor>(),
        secret::Reader(client, secret::Config{})
    ));
    // Returns the first text that the Core stored on ch since the start.
    const auto stored = [&](const synnax::channel::Channel &ch) {
        std::string text;
        auto iter = ASSERT_NIL_P(client->telem.open_iterator({
            .channels = {ch.key},
            .bounds = {start, x::telem::TIMESTAMP_MAX},
        }));
        if (ASSERT_NIL_P(iter.seek_ge(start)) && ASSERT_NIL_P(iter.next()))
            for (const auto &[key, series]: iter.value)
                if (key == ch.key && !series.empty()) text = series.strings()[0];
        EXPECT_NIL(iter.close());
        return text;
    };
    x::breaker::Breaker cancel;
    synnax::task::Command cmd{.type = synnax::task::START_CMD_TYPE, .key = "start"};
    res.task->exec(cmd, cancel);
    for (std::size_t i = 0; i < channels.size(); i++) {
        SCOPED_TRACE(paths[i]);
        ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
            stored(channels[i]).size(),
            length,
            std::chrono::seconds(20),
            std::chrono::milliseconds(100)
        );
        EXPECT_EQ(stored(channels[i]).front(), paths[i][1]);
    }
    res.task->stop(false);
}

/// @brief it should fail a deploy and a start while the login file is missing.
TEST(HTTPReadTask, FailsOnMissingLoginFile) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_read_test_rack"))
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
    const auto ep = create_float_endpoint(*client, "/a");
    const auto ctx = std::make_shared<task::MockContext>(client);
    const auto configure = [&] {
        return configure_read(
            ctx,
            create_task(
                x::json::json::array({ep.endpoint.to_json()}),
                server.key.to_string()
            ),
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

/// @brief it should fail to configure a task whose server does not exist.
TEST(HTTPReadTask, ConfigureRejectsMissingServer) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto ep = create_float_endpoint(*client, "/a");
    ASSERT_OCCURRED_AS_P(
        configure_read(
            std::make_shared<task::MockContext>(client),
            create_task(x::json::json::array({ep.endpoint.to_json()})),
            std::make_shared<Processor>(),
            secret::Reader(client, secret::Config{})
        ),
        x::errors::NOT_FOUND
    );
}
}
