// Copyright 2026 Synnax Labs, Inc.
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
#include <map>
#include <memory>
#include <optional>
#include <stdexcept>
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
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/fs/fs.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/errors/errors.h"
#include "driver/http/device/device.h"
#include "driver/http/errors/errors.h"
#include "driver/http/read_task.h"
#include "driver/http/testutil/server.h"
#include "driver/http/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/secret/testutil/testutil.h"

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
    /// @brief index indexes every channel of the reply.
    synnax::channel::Channel index;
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
/// payload. Field i of payload writes channels[i], which index indexes. Its ICD holds
/// the request message and the reply.
Endpoint message_endpoint(
    const std::string &path,
    synnax::icd::Payload payload,
    synnax::channel::Channel index,
    std::vector<synnax::channel::Channel> channels,
    const Sent &sent
) {
    Endpoint ep{.index = std::move(index), .channels = std::move(channels)};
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
/// Field i of payload writes a new channel of data_types[i], and one new index channel
/// indexes them all.
Endpoint create_message_endpoint(
    const synnax::Synnax &client,
    const std::string &path,
    synnax::icd::Payload payload,
    const std::vector<x::telem::DataType> &data_types,
    const Sent &sent = {}
) {
    auto index = create_index_channel(client, "idx");
    std::vector<synnax::channel::Channel> channels;
    std::visit(
        [&](const auto &p) {
            for (std::size_t i = 0; i < p.fields.size(); i++)
                channels.push_back(create_indexed_channel(
                    client,
                    synnax::icd::base(p.fields[i]).name,
                    data_types.at(i),
                    index.key
                ));
        },
        payload
    );
    auto ep = message_endpoint(
        path,
        std::move(payload),
        std::move(index),
        std::move(channels),
        sent
    );
    EXPECT_NIL(client.icds.create(ep.ic));
    return ep;
}

/// @brief creates a GET endpoint at path whose ICD holds one JSON message of fields.
/// Each field writes a new channel of the data type beside it, and one new index
/// channel indexes them all.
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
/// Core: the float writes channel 2, which index channel 1 indexes.
Endpoint local_endpoint(const std::string &path, const Sent &sent = {}) {
    return message_endpoint(
        path,
        synnax::icd::JSONPayload{
            .fields = {field<synnax::icd::FloatJSONField>("/value")},
        },
        {.key = 1,
         .name = "time",
         .data_type = x::telem::TIMESTAMP_T,
         .is_index = true},
        {{.key = 2, .name = "value", .data_type = x::telem::FLOAT64_T, .index = 1}},
        sent
    );
}

/// @returns the ICD and the channels of ep.
driver::icd::Resources resources_of(const Endpoint &ep) {
    driver::icd::Resources r{.icds = {ep.ic}};
    r.channels.emplace(ep.index.key, ep.index);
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
    rm.bindings[1].channel = ep.index.key;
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
/// write nothing for their index group.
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
/// write nothing for its index group.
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
    x::defer::defer stop_server([&server] { server.stop(); });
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

/// @brief it should write the midpoint of the request to the index channel of a
/// message with no index field.
TEST(HTTPReadTask, SoftwareTimingIndex) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 42.0})")}}
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/query",
                .status_code = 200,
                .response_body = R"({"result": 99.9})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
                {
                    .method = Method::POST,
                    .path = "/api/query",
                    .status_code = 200,
                    .response_body = R"({"result": 99.9})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
                {
                    .method = Method::POST,
                    .path = "/api/query",
                    .status_code = 200,
                    .response_body = R"({"value": 99.9})",
                },
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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

/// @brief it should drop the samples of a poll whose index field repeats the Unix
/// seconds of the last poll, and not warn before the index stalls.
TEST(HTTPReadTask, DropsRepeatedIndexTimestamp) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {route("/api/data", R"({"value": 1.5, "time": 1700000000})")}
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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

/// @brief it should warn when the index field of an endpoint stops increasing for the
/// stall delay.
TEST(HTTPReadTask, WarnsWhenIndexTimestampStalls) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {route("/api/data", R"({"value": 1.5, "time": 1700000000})")}
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
        "The timestamps of " + ep.index.name +
            " have not increased for 0ns or more, so the Driver drops their samples. "
            "Check that the device updates its clock (/api/data)"
    );
}

/// @brief it should keep the last timestamp of an index field across a stop and a
/// start, so it never writes a timestamp that the Core already holds.
TEST(HTTPReadTask, KeepsLastIndexTimestampAcrossRestart) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {route("/api/data", R"({"value": 1.5, "time": 1700000000})")}
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    const auto unbound = [&client](const std::string &path) {
        auto ep = create_timed_endpoint(client, path);
        ep.endpoint.messages[0].bindings.pop_back();
        return ep;
    };
    const auto bad = unbound("/api/bad");
    const auto gone = unbound("/api/gone");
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
/// group from the first group on, open the writer on each index channel, and tare
/// only the channels of the bindings.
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
        std::vector<synnax::channel::Key>(
            {a.channels[0].key, b.channels[0].key, a.index.key, b.index.key}
        )
    );
    EXPECT_EQ(
        source->writer_config().time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{
            {a.channels[0].key},
            {b.channels[0].key},
        })
    );
    std::vector<synnax::channel::Key> tared;
    for (const auto &ch: source->channels())
        tared.push_back(ch.key);
    std::ranges::sort(tared);
    EXPECT_EQ(
        tared,
        std::vector<synnax::channel::Key>({a.channels[0].key, b.channels[0].key})
    );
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
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    const auto [fr, res] = read_once(
        client,
        create_config(create_value_endpoints(client, {"/a", "/b"})),
        server.base_url()
    );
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
        x::defer::defer stop_server([&server] { server.stop(); });
        const auto client = new_test_client();
        const auto [fr, res] = read_once(
            client,
            create_config(create_value_endpoints(client, {"/a", "/b"})),
            server.base_url()
        );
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
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    const auto [fr, res] = read_once(
        client,
        create_config(create_value_endpoints(client, {"/a"})),
        server.base_url(),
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
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    const auto [fr, res] = read_once(
        client,
        create_config(create_value_endpoints(client, {"/slow"})),
        server.base_url(),
        Options{
            .timeout = 100 * x::telem::MILLISECOND,
            .auth_query_params = {{"api_key", "hunter2"}},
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
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    const auto [fr, res] = read_once(
        client,
        create_config(create_value_endpoints(client, {"/a", "/b"})),
        server.base_url()
    );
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
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    const auto [fr, res] = read_once(
        client,
        create_config(create_value_endpoints(client, {"/a", "/b"})),
        server.base_url()
    );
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    const auto [fr, res] = read_once(
        client,
        create_config(create_value_endpoints(client, {"/slow", "/a", "/b"})),
        server.base_url(),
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
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    const auto [fr, res] = read_once(
        client,
        create_config(
            create_value_endpoints(client, {"/a", "/b", "/c"}),
            x::telem::Rate(100)
        ),
        server.base_url(),
        Options{.max_concurrent_requests = 1}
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
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    const auto [fr, res] = read_once(
        client,
        create_config(
            create_value_endpoints(client, {"/a", "/b", "/c"}),
            x::telem::Rate(2)
        ),
        server.base_url(),
        Options{.max_concurrent_requests = 1}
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
TEST(HTTPReadTask, HTTPSPOSTWithBody) {
    testutil::Server server(secure({{
        .method = Method::POST,
        .path = "/api/query",
        .status_code = 200,
        .response_body = R"({"result": 88.8})",
    }}));
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
/// the value of its binding, or else its default.
TEST(HTTPReadTask, EndpointQueryParams) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 42.0})")}}
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto key = parameter("api_key", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY);
    const auto format = parameter(
        "format",
        synnax::icd::HTTP_PARAMETER_LOCATION_QUERY,
        "json"
    );
    const auto ep = local_endpoint(
        "/api/data",
        {.parameters = {key, format}, .bindings = {text(key.key, "abc123")}}
    );
    const auto [fr, res] = read_local(ep, server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_NEAR(fr.at<double>(2, 0), 42.0, 0.001);
    const auto requests = server.received_requests();
    ASSERT_EQ(requests.size(), 1);
    const auto &params = requests[0].query_params;
    EXPECT_EQ(params.find("api_key")->second, "abc123");
    EXPECT_EQ(params.find("format")->second, "json");
}

/// @brief it should send the value of each header parameter of the request message.
TEST(HTTPReadTask, EndpointHeaders) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/data", R"({"value": 1.0})")}}
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/query",
                .status_code = 200,
                .response_body = R"({"value": 42.0})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    ASSERT_NIL(read_local(local_endpoint("/api/query", post_query()), server.base_url())
                   .second.error);
    const auto reqs = server.received_requests();
    ASSERT_EQ(reqs.size(), 1);
    EXPECT_EQ(reqs[0].body, QUERY_BODY);
    EXPECT_EQ(content_type(reqs[0]), "application/json");
}

/// @brief it should send a text body with the Content-Type text/plain.
TEST(HTTPReadTask, POSTSetsContentTypeText) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/query",
                .response_body = R"({"value": 42.0})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/query",
                .response_body = R"({"value": 42.0})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/query",
                .response_body = R"({"value": 42.0})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {{
                .method = Method::POST,
                .path = "/api/query",
                .response_body = R"({"value": 42.0})",
            }},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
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
/// float field p3 on one index channel.
struct Pressures {
    Endpoint endpoint;
    x::telem::Frame frame;
    common::ReadResult result;
};

/// @brief reads body once from /api/pressures, where p2 is the field beside it.
Pressures read_pressures(
    const std::string &body,
    const std::pair<synnax::icd::JSONField, x::telem::DataType> &p2,
    const bool nan_filled
) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/api/pressures", body)}}
    );
    if (const auto err = server.start(); err)
        return {.result = common::ReadResult{.error = err}};
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_endpoint(
        client,
        "/api/pressures",
        {p2, {field<synnax::icd::FloatJSONField>("/p3"), x::telem::FLOAT64_T}}
    );
    auto cfg = create_config({ep});
    cfg.nan_fill_enabled = nan_filled;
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

/// @brief it should write nothing for the index group of a float field that the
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

/// @brief it should write nothing for the index group of a non-float field that fails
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
        x::defer::defer stop_server([&server] { server.stop(); });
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
    x::defer::defer stop_server([&server] { server.stop(); });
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
    EXPECT_EQ(endpoints.channels.at(b.channels[0].key).name, b.channels[0].name);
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

/// @brief it should reject an endpoint that reads no messages and writes no response
/// value, and name it by its request.
TEST(HTTPReadTask, BuildEndpointsRejectsEndpointWithNoMessages) {
    auto ep = local_endpoint("/a");
    ep.endpoint.messages.clear();
    const auto err = build_endpoints(resources_of(ep), {ep.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /a reads no messages. Open the task and pick a message or a "
        "response channel for it."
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

/// @brief it should reject two endpoints whose channels share one index channel, since
/// each would write it with its own arrival time.
TEST(HTTPReadTask, BuildEndpointsRejectsIndexOfTwoEndpoints) {
    const auto client = new_test_client();
    const auto a = create_float_endpoint(client, "/a");
    const auto beside = create_indexed_channel(
        client,
        "value",
        x::telem::FLOAT64_T,
        a.index.key
    );
    auto b = create_float_endpoint(client, "/b");
    b.endpoint.messages[0].bindings[0].channel = beside.key;
    const auto err = build_endpoints(client, {a.endpoint, b.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /a and endpoint GET /b write to the same channel " +
            std::to_string(a.index.key)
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

namespace {
/// @brief creates a channel of data_type on a new index channel, and returns both.
std::pair<synnax::channel::Channel, synnax::channel::Channel> create_response_pair(
    const synnax::Synnax &client,
    const x::telem::DataType &data_type
) {
    auto idx = create_index_channel(client, "response_idx");
    auto ch = create_indexed_channel(client, "response", data_type, idx.key);
    return {std::move(ch), std::move(idx)};
}

/// @brief returns the series of key in fr.
const x::telem::Series &
series_of(const x::telem::Frame &fr, const synnax::channel::Key key) {
    for (const auto &[k, s]: fr)
        if (k == key) return s;
    throw std::out_of_range("no series for channel " + std::to_string(key));
}

/// @brief returns a route at path that answers with status_code, body, and headers.
testutil::Route header_route(
    const std::string &path,
    const int status_code,
    std::map<std::string, std::string> headers
) {
    auto r = route(path, R"({"value": 1.0})", status_code);
    r.headers = std::move(headers);
    return r;
}
}

/// @brief it should write the status code of a 2xx response and its time.
TEST(HTTPReadTask, StatusChannelWrites2xx) {
    testutil::Server server(testutil::ServerConfig{.routes = {value_route("/a", {})}});
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [status, idx] = create_response_pair(client, x::telem::UINT16_T);
    ep.endpoint.status_channel = status.key;
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty());
    EXPECT_EQ(fr.size(), 2);
    EXPECT_EQ(fr.at<std::uint16_t>(status.key, 0), 200);
    EXPECT_GT(group_time(fr, 1), 0);
}

/// @brief it should keep the status code of a 500 response in the frame and return a
/// temporary error, so that the pipeline writes the frame and backs off.
TEST(HTTPReadTask, StatusChannelWrites5xxWithTemporaryError) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/a", "overheated", 500)}}
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [status, idx] = create_response_pair(client, x::telem::INT32_T);
    ep.endpoint.status_channel = status.key;
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_OCCURRED_AS(res.error, errors::TEMPORARY_ERROR);
    EXPECT_NE(res.error.data().find("/a returned 500: overheated"), std::string::npos)
        << res.error.data();
    EXPECT_EQ(fr.size(), 1);
    EXPECT_EQ(fr.at<std::int32_t>(status.key, 0), 500);
    EXPECT_GT(group_time(fr, 1), 0);
}

/// @brief it should write a header that holds a number to a number channel, and a
/// header that holds text to a string channel, matching names without regard to case.
TEST(HTTPReadTask, ResponseHeadersWriteNumbersAndText) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {header_route(
                "/a",
                200,
                {{"X-Temperature", "21.5"}, {"X-Mode", "heating"}}
            )},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [temp, idx] = create_response_pair(client, x::telem::FLOAT32_T);
    const auto
        mode = create_indexed_channel(client, "response", x::telem::STRING_T, idx.key);
    ep.endpoint.response_headers = {
        {.name = "x-temperature", .channel = temp.key},
        {.name = "X-Mode", .channel = mode.key},
    };
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_EQ(fr.size(), 3);
    EXPECT_FLOAT_EQ(fr.at<float>(temp.key, 0), 21.5F);
    EXPECT_EQ(series_of(fr, mode.key).strings(), std::vector<std::string>{"heating"});
    EXPECT_GT(group_time(fr, 1), 0);
}

/// @brief it should warn about a header that the response does not hold, and write no
/// sample to the channels that share its index.
TEST(HTTPReadTask, MissingResponseHeaderSkipsIndexGroup) {
    testutil::Server server(testutil::ServerConfig{.routes = {value_route("/a", {})}});
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [status, idx] = create_response_pair(client, x::telem::INT32_T);
    const auto header = create_indexed_channel(
        client,
        "response",
        x::telem::FLOAT64_T,
        idx.key
    );
    ep.endpoint.status_channel = status.key;
    ep.endpoint.response_headers = {{.name = "X-Missing", .channel = header.key}};
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_NE(
        res.warning.description.find("The response has no header X-Missing"),
        std::string::npos
    ) << res.warning.description;
    EXPECT_EQ(fr.size(), 1);
    EXPECT_FALSE(fr.contains(status.key));
    EXPECT_EQ(fr.time(1), nullptr);
}

/// @brief it should warn about a header that does not hold a number for a number
/// channel.
TEST(HTTPReadTask, NonNumericResponseHeaderWarns) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {header_route("/a", 200, {{"X-Temperature", "warm"}})},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [temp, idx] = create_response_pair(client, x::telem::FLOAT64_T);
    ep.endpoint.response_headers = {{.name = "X-Temperature", .channel = temp.key}};
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_NE(
        res.warning.description.find(
            "Header X-Temperature holds 'warm', which is not a number for channel " +
            temp.name
        ),
        std::string::npos
    ) << res.warning.description;
    EXPECT_FALSE(fr.contains(temp.key));
}

/// @brief it should warn about a status code that its channel cannot hold, and write no
/// sample to the channels that share its index.
TEST(HTTPReadTask, StatusCodeOutOfRangeWarns) {
    testutil::Server server(testutil::ServerConfig{.routes = {value_route("/a", {})}});
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [status, idx] = create_response_pair(client, x::telem::INT8_T);
    ep.endpoint.status_channel = status.key;
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_NE(
        res.warning.description.find(
            "Failed to convert the value for channel " + status.name
        ),
        std::string::npos
    ) << res.warning.description;
    EXPECT_FALSE(fr.contains(status.key));
    EXPECT_EQ(fr.time(1), nullptr);
}

/// @brief it should reject an endpoint that writes a status code but names no ICD, or
/// sends no request.
TEST(HTTPReadTask, BuildEndpointsRejectsStatusWithNoRequest) {
    auto no_icd = local_endpoint("/a");
    no_icd.endpoint.status_channel = 2;
    no_icd.endpoint.messages.clear();
    auto no_request = no_icd;
    no_icd.endpoint.icd.reset();
    no_request.endpoint.request.reset();
    for (const auto &ep: {no_icd, no_request}) {
        const auto err = build_endpoints(resources_of(ep), {ep.endpoint}).second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_EQ(
            err.data(),
            "An endpoint sends no request. Open the task and pick a request for it."
        );
    }
}

/// @brief it should build an endpoint that sends the request of its ICD, reads no
/// messages, and writes a status code, and ask for the headers that it writes.
TEST(HTTPReadTask, BuildEndpointsAcceptsEndpointWithOnlyResponseChannels) {
    auto ep = local_endpoint("/health");
    ep.endpoint.messages.clear();
    ep.endpoint.status_channel = 2;
    auto resources = resources_of(ep);
    const synnax::channel::Channel mode{
        .key = 3,
        .name = "mode",
        .data_type = x::telem::STRING_T,
        .index = 1,
    };
    resources.channels.emplace(mode.key, mode);
    ep.endpoint.response_headers = {{.name = "X-Mode", .channel = mode.key}};
    const auto endpoints = ASSERT_NIL_P(build_endpoints(resources, {ep.endpoint}));
    ASSERT_EQ(endpoints.requests.size(), 1);
    EXPECT_EQ(endpoints.requests[0].config.path, "/health");
    EXPECT_EQ(
        endpoints.requests[0].config.response_headers,
        std::vector<std::string>{"X-Mode"}
    );
    ASSERT_EQ(endpoints.readers.size(), 1);
    EXPECT_TRUE(endpoints.readers[0].channels().empty());
    ASSERT_EQ(endpoints.responses.size(), 1);
    ASSERT_EQ(endpoints.responses[0].groups.size(), 1);
    EXPECT_EQ(
        endpoints.responses[0].groups[0].channels,
        (std::vector<synnax::channel::Key>{2, 3})
    );
}

/// @brief it should open the writer on each status and header channel and its index
/// channel, and time them in a group after the group of the messages.
TEST(HTTPReadTask, WriterConfigHoldsResponseChannels) {
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [status, idx] = create_response_pair(client, x::telem::INT32_T);
    const auto header = create_indexed_channel(
        client,
        "response",
        x::telem::STRING_T,
        idx.key
    );
    ep.endpoint.status_channel = status.key;
    ep.endpoint.response_headers = {{.name = "X-Mode", .channel = header.key}};
    const auto [source, _] = make_source(
        client,
        create_config({ep}),
        "http://127.0.0.1:1"
    );
    const auto cfg = source->writer_config();
    EXPECT_EQ(
        cfg.channels,
        (std::vector{
            ep.channels[0].key,
            status.key,
            header.key,
            ep.index.key,
            idx.key,
        })
    );
    EXPECT_EQ(
        cfg.time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{
            {ep.channels[0].key},
            {status.key, header.key},
        })
    );
}

/// @brief it should reject a status channel that holds strings.
TEST(HTTPReadTask, BuildEndpointsRejectsStringStatusChannel) {
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [status, _] = create_response_pair(client, x::telem::STRING_T);
    ep.endpoint.status_channel = status.key;
    const auto err = build_endpoints(client, {ep.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_NE(err.data().find("cannot hold a status code"), std::string::npos)
        << err.data();
}

/// @brief it should reject a status channel that is an index channel.
TEST(HTTPReadTask, BuildEndpointsRejectsIndexStatusChannel) {
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [_, idx] = create_response_pair(client, x::telem::INT32_T);
    ep.endpoint.status_channel = idx.key;
    const auto err = build_endpoints(client, {ep.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_NE(err.data().find("is an index channel"), std::string::npos) << err.data();
}

/// @brief it should reject a status channel on the index of the message channels, since
/// a response that matches no message would leave the index without a sample.
TEST(HTTPReadTask, BuildEndpointsRejectsStatusOnMessageIndex) {
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto status = create_indexed_channel(
        client,
        "response",
        x::telem::INT32_T,
        ep.index.key
    );
    ep.endpoint.status_channel = status.key;
    const auto err = build_endpoints(client, {ep.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /a: channel " + status.name +
            " shares its index channel with the message channels of this endpoint. "
            "Pick a channel with another index."
    );
}

/// @brief it should name a status channel that does not exist.
TEST(HTTPReadTask, BuildEndpointsRejectsMissingStatusChannel) {
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    ep.endpoint.status_channel = 999999;
    const auto err = build_endpoints(client, {ep.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(err.data(), "endpoint GET /a: channel 999999 does not exist");
}

/// @brief it should fail to parse a response header with no name.
TEST(HTTPReadTask, ParseConfigResponseHeaderMissingNameErrors) {
    auto [_, err] = ReadTaskConfig::parse(create_task({{
        {"key", "a"},
        {"response_headers", {{{"name", ""}, {"channel", 12}}}},
    }}));
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("response_headers"), std::string::npos) << err.data();
}

/// @brief it should fail to parse a response header with no channel.
TEST(HTTPReadTask, ParseConfigResponseHeaderMissingChannelErrors) {
    auto [_, err] = ReadTaskConfig::parse(create_task({{
        {"key", "a"},
        {"response_headers", {{{"name", "X-Mode"}}}},
    }}));
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("response_headers.channel"), std::string::npos)
        << err.data();
    EXPECT_NE(err.data().find("this field is required"), std::string::npos)
        << err.data();
}

/// @brief it should fail to parse a response header with channel 0.
TEST(HTTPReadTask, ParseConfigResponseHeaderZeroChannelErrors) {
    auto [_, err] = ReadTaskConfig::parse(create_task({{
        {"key", "a"},
        {"response_headers", {{{"name", "X-Mode"}, {"channel", 0}}}},
    }}));
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_NE(err.data().find("channel"), std::string::npos) << err.data();
    EXPECT_NE(err.data().find("greater than or equal to 1"), std::string::npos)
        << err.data();
}

namespace {
/// @brief creates an endpoint at path that sends sent and reads no messages.
Endpoint create_response_endpoint(
    const synnax::Synnax &client,
    const std::string &path,
    const Sent &sent = {}
) {
    auto ep = message_endpoint(path, synnax::icd::JSONPayload{}, {}, {}, sent);
    ep.endpoint.messages.clear();
    auto &messages = ep.ic.messages;
    messages.pop_back();
    messages[0].replies.clear();
    EXPECT_NIL(client.icds.create(ep.ic));
    return ep;
}
}

/// @brief it should write the status code of an endpoint that reads no messages, and
/// not read its body.
TEST(HTTPReadTask, EndpointWithNoMessagesWritesStatus) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/health", "not json")}}
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_response_endpoint(client, "/health");
    const auto [status, idx] = create_response_pair(client, x::telem::UINT16_T);
    ep.endpoint.status_channel = status.key;
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_EQ(fr.size(), 1);
    EXPECT_EQ(fr.at<std::uint16_t>(status.key, 0), 200);
    EXPECT_GT(group_time(fr, 0), 0);
}

/// @brief it should configure a task whose only endpoint writes a header and reads no
/// messages.
TEST(HTTPReadTask, ConfigureAcceptsEndpointWithOnlyResponseHeaders) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("http_read_test_rack"))
    );
    const auto server = ASSERT_NIL_P(
        testutil::create_server(*client, rack.key, "http://localhost:1")
    );
    auto ep = create_response_endpoint(*client, "/a");
    const auto [mode, _] = create_response_pair(*client, x::telem::STRING_T);
    ep.endpoint.response_headers = {{.name = "X-Mode", .channel = mode.key}};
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

/// @brief it should back off from an endpoint that writes only headers when every
/// response is rejected, and write no header that the response does not hold.
TEST(HTTPReadTask, HeaderOnlyEndpointBacksOffOnRejection) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/a", "unauthorized", 401)}}
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_response_endpoint(client, "/a");
    const auto [mode, idx] = create_response_pair(client, x::telem::STRING_T);
    ep.endpoint.response_headers = {{.name = "X-Mode", .channel = mode.key}};
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_OCCURRED_AS(res.error, errors::TEMPORARY_ERROR);
    EXPECT_NE(res.error.data().find("401"), std::string::npos) << res.error.data();
    EXPECT_FALSE(fr.contains(mode.key));
    EXPECT_EQ(fr.time(0), nullptr);
}

/// @brief it should write each digit of an integer header above 2^53 to an integer
/// channel.
TEST(HTTPReadTask, IntegerHeaderKeepsPrecision) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {header_route(
                "/a",
                200,
                {{"X-Time", "1765929600123456789"}, {"X-Count", "18446744073709551615"}}
            )},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_response_endpoint(client, "/a");
    const auto [time, idx] = create_response_pair(client, x::telem::TIMESTAMP_T);
    const auto
        count = create_indexed_channel(client, "response", x::telem::UINT64_T, idx.key);
    ep.endpoint.response_headers = {
        {.name = "X-Time", .channel = time.key},
        {.name = "X-Count", .channel = count.key},
    };
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_EQ(fr.at<std::int64_t>(time.key, 0), 1765929600123456789);
    EXPECT_EQ(fr.at<std::uint64_t>(count.key, 0), 18446744073709551615ULL);
}

/// @brief it should reject a status channel that does not hold numbers, and a header
/// channel that holds neither text, numbers, nor timestamps.
TEST(HTTPReadTask, BuildEndpointsRejectsResponseChannelOfWrongType) {
    const auto client = new_test_client();
    for (const auto &dt: {x::telem::UUID_T, x::telem::JSON_T, x::telem::TIMESTAMP_T}) {
        auto ep = create_float_endpoint(client, "/a");
        const auto [status, _] = create_response_pair(client, dt);
        ep.endpoint.status_channel = status.key;
        const auto err = build_endpoints(client, {ep.endpoint}).second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_EQ(
            err.data(),
            "endpoint GET /a: channel " + status.name + " holds " + dt.name() +
                " values, so it cannot hold a status code. Pick a number channel."
        );
    }
    for (const auto &dt: {x::telem::UUID_T, x::telem::JSON_T, x::telem::BYTES_T}) {
        auto ep = create_float_endpoint(client, "/a");
        const auto [header, _] = create_response_pair(client, dt);
        ep.endpoint.response_headers = {{.name = "X-Mode", .channel = header.key}};
        const auto err = build_endpoints(client, {ep.endpoint}).second;
        ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
        EXPECT_EQ(
            err.data(),
            "endpoint GET /a: channel " + header.name + " holds " + dt.name() +
                " values, so it cannot hold a header value. Pick a string, number, or "
                "timestamp channel."
        );
    }
}

/// @brief it should reject a header channel that is an index channel.
TEST(HTTPReadTask, BuildEndpointsRejectsIndexHeaderChannel) {
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [_, idx] = create_response_pair(client, x::telem::INT32_T);
    ep.endpoint.response_headers = {{.name = "X-Time", .channel = idx.key}};
    const auto err = build_endpoints(client, {ep.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /a: channel " + idx.name +
            " is an index channel, so it cannot hold a response value"
    );
}

/// @brief it should reject a header channel that another endpoint also writes.
TEST(HTTPReadTask, BuildEndpointsRejectsHeaderChannelOfTwoEndpoints) {
    const auto client = new_test_client();
    auto a = create_response_endpoint(client, "/a");
    auto b = create_response_endpoint(client, "/b");
    const auto [mode, _] = create_response_pair(client, x::telem::STRING_T);
    a.endpoint.response_headers = {{.name = "X-Mode", .channel = mode.key}};
    b.endpoint.response_headers = {{.name = "X-Mode", .channel = mode.key}};
    const auto err = build_endpoints(client, {a.endpoint, b.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /b: channel " + mode.name + " is also written by endpoint GET /a"
    );
}

/// @brief it should reject two endpoints whose response channels share one index
/// channel, since each would write it with its own arrival time.
TEST(HTTPReadTask, BuildEndpointsRejectsResponseIndexOfTwoEndpoints) {
    const auto client = new_test_client();
    auto a = create_response_endpoint(client, "/a");
    auto b = create_response_endpoint(client, "/b");
    const auto [status_a, idx] = create_response_pair(client, x::telem::INT32_T);
    const auto status_b = create_indexed_channel(
        client,
        "response",
        x::telem::INT32_T,
        idx.key
    );
    a.endpoint.status_channel = status_a.key;
    b.endpoint.status_channel = status_b.key;
    const auto err = build_endpoints(client, {a.endpoint, b.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /b: channel " + status_b.name +
            " shares its index channel with the response channels of endpoint GET "
            "/a. Pick a channel with another index."
    );
}

/// @brief it should return no error once a request succeeds after a read in which every
/// request failed.
TEST(HTTPReadTask, StatusChannelRecoversAfterFailure) {
    auto failing = route("/a", "", 500);
    failing.remaining_failures = 1;
    testutil::Server server(testutil::ServerConfig{.routes = {failing}});
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_response_endpoint(client, "/a");
    const auto [status, idx] = create_response_pair(client, x::telem::INT32_T);
    ep.endpoint.status_channel = status.key;
    auto [source, _] = make_source(client, create_config({ep}), server.base_url());
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    x::defer::defer stop_breaker([&breaker] { breaker.stop(); });
    x::telem::Frame fr;
    auto res = source->read(breaker, fr);
    ASSERT_OCCURRED_AS(res.error, errors::TEMPORARY_ERROR);
    EXPECT_EQ(fr.at<std::int32_t>(status.key, 0), 500);

    fr.clear();
    res = source->read(breaker, fr);
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_EQ(fr.at<std::int32_t>(status.key, 0), 200);
}

/// @brief it should write the status code of a 500 to the Core through the read task
/// pipeline when every request of a poll fails.
TEST(HTTPReadTask, ReadTaskWritesStatusOfFailedPoll) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/a", "overheated", 500)}}
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto [status, idx] = create_response_pair(client, x::telem::INT32_T);
    ep.endpoint.status_channel = status.key;
    auto [source, _] = make_source(client, create_config({ep}), server.base_url());
    const auto factory = std::make_shared<pipeline::testutil::WriterFactory>();
    synnax::task::Task task;
    task.key = x::uuid::create();
    auto breaker_cfg = x::breaker::default_config("read");
    breaker_cfg.base_interval = x::telem::MILLISECOND;
    common::ReadTask read_task(
        task,
        std::make_shared<task::MockContext>(nullptr),
        breaker_cfg,
        std::move(source),
        factory
    );
    x::breaker::Breaker cancel;
    ASSERT_TRUE(read_task.start("start", cancel));
    x::defer::defer stop([&] { read_task.stop("", false); });
    ASSERT_EVENTUALLY_GE(factory->writes->size(), 1);
    read_task.stop("stop", true);
    const auto &fr = factory->writes->at(0);
    EXPECT_EQ(fr.size(), 1);
    EXPECT_EQ(fr.at<std::int32_t>(status.key, 0), 500);
    EXPECT_GT(group_time(fr, 1), 0);
}

/// @brief it should name the other endpoint, not this one, when two endpoints with the
/// same method and path share the index of their response channels.
TEST(HTTPReadTask, BuildEndpointsNamesOtherEndpointOfSameName) {
    const auto client = new_test_client();
    const auto create = [&client](const std::string &unit) {
        return create_response_endpoint(
            client,
            "/status",
            {.parameters = {
                 parameter("unit", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY, unit)
             }}
        );
    };
    auto a = create("1");
    auto b = create("2");
    const auto [mode, idx] = create_response_pair(client, x::telem::STRING_T);
    const auto
        status = create_indexed_channel(client, "response", x::telem::INT32_T, idx.key);
    a.endpoint.response_headers = {{.name = "X-Mode", .channel = mode.key}};
    b.endpoint.status_channel = status.key;
    const auto err = build_endpoints(client, {a.endpoint, b.endpoint}).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /status: channel " + status.name +
            " shares its index channel with the response channels of endpoint GET "
            "/status. Pick a channel with another index."
    );
}

/// @brief it should write the status code and the headers of a response to stored
/// channels with no index channel, each in its own time group after the group of the
/// messages.
TEST(HTTPReadTask, StoredResponseChannelsTakeTheirOwnTime) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {header_route(
                "/a",
                200,
                {{"X-Temperature", "21.5"}, {"X-Mode", "heating"}}
            )},
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_float_endpoint(client, "/a");
    const auto status = create_stored_channel(client, x::telem::UINT16_T);
    const auto temp = create_stored_channel(client, x::telem::FLOAT32_T);
    const auto mode = create_stored_channel(client, x::telem::STRING_T);
    ep.endpoint.status_channel = status.key;
    ep.endpoint.response_headers = {
        {.name = "X-Temperature", .channel = temp.key},
        {.name = "X-Mode", .channel = mode.key},
    };
    const auto [source, _] = make_source(
        client,
        create_config({ep}),
        server.base_url()
    );
    const auto cfg = source->writer_config();
    EXPECT_EQ(
        cfg.channels,
        (std::vector{
            ep.channels[0].key,
            status.key,
            temp.key,
            mode.key,
            ep.index.key,
        })
    );
    EXPECT_EQ(
        cfg.time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{
            {ep.channels[0].key},
            {status.key},
            {temp.key},
            {mode.key},
        })
    );
    auto breaker = x::breaker::Breaker(x::breaker::Config{.name = "test"});
    breaker.start();
    x::defer::defer stop_breaker([&breaker] { breaker.stop(); });
    x::telem::Frame fr;
    const auto before = x::telem::Timestamp::now();
    const auto res = source->read(breaker, fr);
    const auto after = x::telem::Timestamp::now();
    ASSERT_NIL(res.error);
    EXPECT_TRUE(res.warning.empty()) << res.warning.description;
    EXPECT_EQ(fr.size(), 4);
    EXPECT_EQ(fr.at<std::uint16_t>(status.key, 0), 200);
    EXPECT_FLOAT_EQ(fr.at<float>(temp.key, 0), 21.5F);
    EXPECT_EQ(series_of(fr, mode.key).strings(), std::vector<std::string>{"heating"});
    ASSERT_NE(fr.times, nullptr);
    EXPECT_EQ(fr.times->size(), 4);
    for (const std::uint32_t group: {1, 2, 3}) {
        EXPECT_GE(group_time(fr, group), before.nanoseconds());
        EXPECT_LE(group_time(fr, group), after.nanoseconds());
    }
}

/// @brief it should write the status code and the other header when a header on a
/// channel with no index channel is missing or does not convert, and write no sample
/// and no time for that header.
TEST(HTTPReadTask, SkippedHeaderWithNoIndexKeepsOtherChannels) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                header_route("/missing", 200, {{"X-Mode", "idle"}}),
                header_route("/text", 200, {{"X-Mode", "idle"}, {"X-Level", "low"}}),
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    for (const std::string path: {"/missing", "/text"}) {
        SCOPED_TRACE(path);
        auto ep = create_response_endpoint(client, path);
        const auto status = create_stored_channel(client, x::telem::INT32_T);
        const auto level = create_stored_channel(client, x::telem::FLOAT64_T);
        const auto mode = create_stored_channel(client, x::telem::STRING_T);
        ep.endpoint.status_channel = status.key;
        ep.endpoint.response_headers = {
            {.name = "X-Level", .channel = level.key},
            {.name = "X-Mode", .channel = mode.key},
        };
        const auto [fr, res] = read_once(
            client,
            create_config({ep}),
            server.base_url()
        );
        ASSERT_NIL(res.error);
        EXPECT_THAT(res.warning.description, ::testing::HasSubstr("X-Level"));
        ASSERT_TRUE(fr.contains(status.key));
        EXPECT_EQ(fr.at<std::int32_t>(status.key, 0), 200);
        EXPECT_GT(group_time(fr, 0), 0);
        EXPECT_FALSE(fr.contains(level.key));
        EXPECT_EQ(fr.time(1), nullptr);
        ASSERT_TRUE(fr.contains(mode.key));
        EXPECT_EQ(series_of(fr, mode.key).strings(), std::vector<std::string>{"idle"});
        EXPECT_GT(group_time(fr, 2), 0);
    }
}

/// @brief it should write the other channels when the header of a virtual channel is
/// missing.
TEST(HTTPReadTask, SkippedVirtualHeaderKeepsGroup) {
    testutil::Server server(testutil::ServerConfig{.routes = {value_route("/a", {})}});
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto ep = create_response_endpoint(client, "/a");
    const auto status = create_stored_channel(client, x::telem::INT32_T);
    const auto mode = create_virtual_channel(client, x::telem::STRING_T);
    ep.endpoint.status_channel = status.key;
    ep.endpoint.response_headers = {{.name = "X-Mode", .channel = mode.key}};
    const auto [fr, res] = read_once(client, create_config({ep}), server.base_url());
    ASSERT_NIL(res.error);
    EXPECT_THAT(res.warning.description, ::testing::HasSubstr("X-Mode"));
    EXPECT_EQ(fr.size(), 1);
    EXPECT_EQ(fr.at<std::int32_t>(status.key, 0), 200);
    EXPECT_GT(group_time(fr, 0), 0);
}

/// @brief it should number the groups of each endpoint after those of the endpoint
/// before it, its messages before its response channels.
TEST(HTTPReadTask, NumbersResponseGroupsInEndpointOrder) {
    testutil::Server server(
        testutil::ServerConfig{
            .routes = {
                value_route("/a", {}),
                route("/b", "busy", 503),
                value_route("/c", {}),
            },
        }
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = new_test_client();
    auto a = create_float_endpoint(client, "/a");
    auto b = create_float_endpoint(client, "/b");
    const auto c = create_float_endpoint(client, "/c");
    const auto status_a = create_stored_channel(client, x::telem::INT32_T);
    const auto status_b = create_stored_channel(client, x::telem::INT32_T);
    a.endpoint.status_channel = status_a.key;
    b.endpoint.status_channel = status_b.key;
    const auto config = create_config({a, b, c});
    const auto [source, _] = make_source(client, config, server.base_url());
    EXPECT_EQ(
        source->writer_config().time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{
            {a.channels[0].key},
            {status_a.key},
            {b.channels[0].key},
            {status_b.key},
            {c.channels[0].key},
        })
    );
    const auto [fr, res] = read_once(client, config, server.base_url());
    ASSERT_NIL(res.error);
    ASSERT_NE(fr.times, nullptr);
    std::vector<std::uint32_t> groups;
    for (const auto &time: *fr.times)
        groups.push_back(time.group);
    EXPECT_THAT(groups, ::testing::UnorderedElementsAre(0, 1, 3, 4));
    EXPECT_EQ(fr.at<std::int32_t>(status_b.key, 0), 503);
}

namespace {
/// @brief polls ep on server with a read task that writes to a live Core until the
/// first poll is stored.
/// @returns an iterator at the first sample that the task stored for the channel key.
synnax::framer::Iterator store_polls(
    const std::shared_ptr<synnax::Synnax> &client,
    const Endpoint &ep,
    testutil::Server &server,
    const synnax::channel::Key key
) {
    server.clear_requests();
    auto config = create_config({ep});
    config.data_saving_disabled = false;
    auto [source, _] = make_source(*client, config, server.base_url());
    synnax::task::Task task;
    task.key = x::uuid::create();
    auto breaker_cfg = x::breaker::default_config("read");
    breaker_cfg.base_interval = x::telem::MILLISECOND;
    const auto before = x::telem::Timestamp::now();
    common::ReadTask read_task(
        task,
        std::make_shared<task::MockContext>(client),
        breaker_cfg,
        std::move(source)
    );
    x::breaker::Breaker cancel;
    EXPECT_TRUE(read_task.start("start", cancel));
    // The second poll starts after the write of the first.
    EXPECT_EVENTUALLY_GE(server.received_requests().size(), 2);
    read_task.stop("stop", true);
    auto iter = ASSERT_NIL_P(client->telem.open_iterator(
        synnax::framer::IteratorConfig{
            .channels = {key},
            .bounds = {before, x::telem::Timestamp::now()},
        }
    ));
    EXPECT_TRUE(ASSERT_NIL_P(iter.seek_ge(before)));
    return iter;
}
}

/// @brief it should store the status code and a header of a response on the Core, in
/// channels with no index channel and at the time of the response, when the poll
/// succeeds and when it fails.
TEST(HTTPReadTask, StoresResponseChannelsWithNoIndex) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    for (const int code: {200, 503}) {
        SCOPED_TRACE(code);
        testutil::Server server(
            testutil::ServerConfig{
                .routes = {header_route("/a", code, {{"X-Level", "4.5"}})},
            }
        );
        ASSERT_NIL(server.start());
        x::defer::defer stop_server([&server] { server.stop(); });
        auto ep = create_response_endpoint(*client, "/a");
        const auto status = create_stored_channel(*client, x::telem::INT32_T);
        const auto level = create_stored_channel(*client, x::telem::FLOAT64_T);
        ep.endpoint.status_channel = status.key;
        ep.endpoint.response_headers = {{.name = "X-Level", .channel = level.key}};
        auto statuses = store_polls(client, ep, server, status.key);
        ASSERT_TRUE(ASSERT_NIL_P(statuses.next()));
        EXPECT_EQ(statuses.value.at<std::int32_t>(status.key, 0), code);
        ASSERT_NIL(statuses.close());
        auto levels = store_polls(client, ep, server, level.key);
        ASSERT_TRUE(ASSERT_NIL_P(levels.next()));
        EXPECT_EQ(levels.value.at<double>(level.key, 0), 4.5);
        ASSERT_NIL(levels.close());
    }
}

/// @brief it should store the status code of a 503 that lacks a header, when the
/// channels of both have no index channel.
TEST(HTTPReadTask, StoresStatusOfFailedPollWithMissingHeader) {
    testutil::Server server(
        testutil::ServerConfig{.routes = {route("/a", "overheated", 503)}}
    );
    ASSERT_NIL(server.start());
    x::defer::defer stop_server([&server] { server.stop(); });
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto ep = create_response_endpoint(*client, "/a");
    const auto status = create_stored_channel(*client, x::telem::INT32_T);
    const auto level = create_stored_channel(*client, x::telem::FLOAT64_T);
    ep.endpoint.status_channel = status.key;
    ep.endpoint.response_headers = {{.name = "X-Level", .channel = level.key}};
    auto iter = store_polls(client, ep, server, status.key);
    ASSERT_TRUE(ASSERT_NIL_P(iter.next()));
    EXPECT_EQ(iter.value.at<std::int32_t>(status.key, 0), 503);
    ASSERT_NIL(iter.close());
}
}
