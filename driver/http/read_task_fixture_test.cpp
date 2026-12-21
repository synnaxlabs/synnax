// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <filesystem>
#include <map>
#include <optional>
#include <string>
#include <type_traits>
#include <variant>
#include <vector>

#include "absl/strings/match.h"
#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/channel/json.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/http/json.gen.h"
#include "client/cpp/http/types.gen.h"
#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/codec/testutil/fixture.h"
#include "driver/errors/errors.h"
#include "driver/http/device/device.h"
#include "driver/http/read_task.h"
#include "driver/http/testutil/server.h"
#include "driver/icd/retrieve.h"

namespace driver::http {
namespace {
/// @brief the read task fixtures. Each holds the config of a stored HTTP read task
/// after its migration, with the ICDs and the channels it reads.
const std::filesystem::path FIXTURES = "driver/http/testdata";

/// @brief the time that a read of a fixture receives its responses.
const x::telem::Timestamp RECEIVED(1600000000LL * 1000000000LL);

/// @brief returns each value of values, parsed as a T.
template<typename T>
std::vector<T> parse_all(const nlohmann::json &values) {
    std::vector<T> out;
    for (const auto &v: values) {
        x::json::Parser parser(v);
        out.push_back(T::parse(parser));
        EXPECT_TRUE(parser.ok()) << parser.error_json().dump();
    }
    return out;
}

/// @brief returns the value that a body writes for the timestamp field f, which is
/// seconds after the Unix epoch, in the time format of f.
nlohmann::json
timestamp_value(const synnax::icd::TimestampJSONField &f, const std::int64_t seconds) {
    if (f.time_format == "unix_sec") return seconds;
    if (f.time_format == "unix_ms") return seconds * 1000;
    if (f.time_format == "unix_us") return seconds * 1000000;
    if (f.time_format == "unix_ns") return seconds * 1000000000;
    return x::telem::Timestamp(seconds * 1000000000LL).iso8601();
}

/// @brief Body is a response of an endpoint, and the time in nanoseconds that each
/// timestamp field of its message gives.
struct Body {
    std::string text;
    std::map<synnax::icd::FieldKey, std::int64_t> times;
};

/// @brief returns a response for the JSON message msg that holds a value for each of
/// its fields. Each timestamp field gives its own whole second, from first on.
Body body(const synnax::icd::Message &msg, std::int64_t &first) {
    Body b;
    nlohmann::json doc = nlohmann::json::object();
    for (const auto &f: std::get<synnax::icd::JSONPayload>(msg.payload).fields) {
        const auto &base = synnax::icd::base(f);
        const nlohmann::json::json_pointer at(base.pointer);
        std::visit(
            [&]<typename F>(const F &v) {
                if constexpr (std::is_same_v<F, synnax::icd::TimestampJSONField>) {
                    const auto seconds = first++;
                    doc[at] = timestamp_value(v, seconds);
                    b.times[base.key] = seconds * 1000000000;
                } else if constexpr (std::is_same_v<F, synnax::icd::StringJSONField>)
                    doc[at] = "a";
                else if constexpr (std::is_same_v<F, synnax::icd::BooleanJSONField>)
                    doc[at] = true;
                else
                    doc[at] = 1;
            },
            f
        );
    }
    b.text = doc.dump();
    return b;
}

/// @brief returns the time that the group on index channel index of the read rm takes
/// for a response with the field times of b, by the time rule: the field that writes
/// index, or else the time field when it writes no index channel, or else arrival.
std::int64_t expected_time(
    const synnax::icd::ReadMessage &rm,
    const std::map<synnax::channel::Key, synnax::channel::Channel> &channels,
    const Body &b,
    const synnax::channel::Key index
) {
    for (const auto &binding: rm.bindings)
        if (binding.channel == index) return b.times.at(binding.field);
    if (!rm.time.has_value()) return RECEIVED.nanoseconds();
    for (const auto &binding: rm.bindings)
        if (binding.field == *rm.time && channels.at(binding.channel).is_index)
            return RECEIVED.nanoseconds();
    return b.times.at(*rm.time);
}

/// @returns the message of ic with key.
const synnax::icd::Message &
message_of(const synnax::icd::ICD &ic, const synnax::icd::MessageKey &key) {
    return *std::ranges::find(ic.messages, key, &synnax::icd::Message::key);
}

/// @brief points the request of ep at a copy of its request message in ic that sends
/// to path.
void send_to(
    ::synnax::http::ReadEndpoint &ep,
    synnax::icd::ICD &ic,
    const std::string &path
) {
    auto request = message_of(ic, ep.request.value().message);
    request.key = x::uuid::create();
    request.http.value().path = path;
    ep.request.value().message = request.key;
    ic.messages.push_back(std::move(request));
}

/// @returns the request that the read task of the fixture named name sends on its first
/// poll, as a test server with route receives it.
testutil::ReceivedRequest
first_request(const std::string &name, testutil::Route route) {
    const auto doc = nlohmann::json::parse(
        codec::testutil::read_fixture(FIXTURES / name)
    );
    x::json::Parser parser(doc.at("config"));
    ReadTaskConfig cfg{::synnax::http::ReadConfig::parse(parser)};
    EXPECT_TRUE(parser.ok()) << parser.error_json().dump();
    cfg.rate = x::telem::Rate(1000);
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;
    for (auto &ch: parse_all<synnax::channel::Channel>(doc.at("channels")))
        channels.emplace(ch.key, std::move(ch));
    auto endpoints = ASSERT_NIL_P(build_endpoints(
        icd::Resources{
            .icds = parse_all<synnax::icd::ICD>(doc.at("icds")),
            .channels = channels,
        },
        cfg.endpoints
    ));
    route.response_body = R"({"time": 1600000000, "value": 1.5})";
    testutil::Server server(testutil::ServerConfig{.routes = {std::move(route)}});
    EXPECT_NIL(server.start());
    auto requests = device::build_requests(
        device::ConnectionConfig{.base_url = server.base_url()},
        request_configs(endpoints)
    );
    ReadTaskSource source(
        std::move(cfg),
        std::make_shared<Processor>(),
        [requests = std::move(requests)] {
            return std::make_pair(requests, x::errors::NIL);
        },
        std::move(endpoints)
    );
    x::breaker::Breaker cancel;
    EXPECT_NIL(source.start("", cancel));
    x::breaker::Breaker breaker(x::breaker::Config{.name = "fixture"});
    breaker.start();
    x::telem::Frame fr;
    const auto res = source.read(breaker, fr);
    breaker.stop();
    server.stop();
    EXPECT_NIL(res.error);
    auto received = server.received_requests();
    EXPECT_EQ(received.size(), 1);
    return received.empty() ? testutil::ReceivedRequest{} : received[0];
}

/// @returns the value of each header of req named name, in any letter case.
std::vector<std::string>
header_values(const testutil::ReceivedRequest &req, const std::string &name) {
    std::vector<std::string> values;
    for (const auto &[k, v]: req.headers)
        if (absl::EqualsIgnoreCase(k, name)) values.push_back(v);
    return values;
}

/// @brief returns the times of the time group at position group in fr.
std::vector<std::int64_t> times(const x::telem::Frame &fr, const std::uint32_t group) {
    std::vector<std::int64_t> out;
    if (fr.times == nullptr) return out;
    for (const auto &t: *fr.times)
        if (t.group == group) {
            const auto v = t.series.values<std::int64_t>();
            out.insert(out.end(), v.begin(), v.end());
        }
    return out;
}
}

/// @brief it should read each endpoint of each stored task fixture into a time group
/// for each index channel, timed by the time rule, and open its writer on each index
/// channel.
TEST(ReadTaskFixtures, TimeEachIndexByTheTimeRule) {
    const auto paths = codec::testutil::fixture_paths(FIXTURES);
    ASSERT_FALSE(paths.empty());
    for (const auto &path: paths) {
        SCOPED_TRACE(path.filename().string());
        const auto doc = nlohmann::json::parse(codec::testutil::read_fixture(path));
        EXPECT_FALSE(doc.at("description").get<std::string>().empty());
        x::json::Parser parser(doc.at("config"));
        const auto cfg = ::synnax::http::ReadConfig::parse(parser);
        ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
        std::map<synnax::channel::Key, synnax::channel::Channel> channels;
        for (auto &ch: parse_all<synnax::channel::Channel>(doc.at("channels")))
            channels.emplace(ch.key, std::move(ch));
        const auto icds = parse_all<synnax::icd::ICD>(doc.at("icds"));
        auto endpoints = ASSERT_NIL_P(build_endpoints(
            icd::Resources{.icds = icds, .channels = channels},
            cfg.endpoints
        ));
        std::uint32_t group = 0;
        std::int64_t seconds = 1700000000;
        for (std::size_t i = 0; i < cfg.endpoints.size(); i++) {
            const auto &ep = cfg.endpoints[i];
            auto &reader = endpoints.readers[i];
            const auto &ic = *std::ranges::find(icds, *ep.icd, &synnax::icd::ICD::key);
            const auto groups = reader.time_groups();
            for (const auto &rm: ep.messages) {
                const auto b = body(message_of(ic, rm.message), seconds);
                x::telem::Frame fr;
                ASSERT_TRUE(
                    ASSERT_NIL_P(reader.read(x::testutil::bytes(b.text), RECEIVED, fr))
                        .has_value()
                );
                EXPECT_TRUE(reader.failures().empty());
                for (std::size_t g = 0; g < groups.size(); g++) {
                    const auto index = channels.at(groups[g].front()).index;
                    const bool of_message = std::ranges::any_of(
                        rm.bindings,
                        [&](const synnax::icd::ReadBinding &binding) {
                            return binding.channel == groups[g].front();
                        }
                    );
                    if (!of_message) continue;
                    EXPECT_EQ(
                        times(fr, group + static_cast<std::uint32_t>(g)),
                        (std::vector{expected_time(rm, channels, b, index)})
                    ) << "index channel "
                      << index;
                    EXPECT_TRUE(std::ranges::contains(reader.indexes(), index));
                }
            }
            group += static_cast<std::uint32_t>(groups.size());
        }
    }
}

/// @brief it should give the time groups of each endpoint the positions after the
/// groups of the endpoints before it.
TEST(ReadTaskFixtures, NumbersGroupsOfEachEndpointAfterTheLast) {
    const auto doc = nlohmann::json::parse(
        codec::testutil::read_fixture(FIXTURES / "v4_two_time_fields.json")
    );
    x::json::Parser parser(doc.at("config"));
    auto cfg = ::synnax::http::ReadConfig::parse(parser);
    ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;
    for (auto &ch: parse_all<synnax::channel::Channel>(doc.at("channels")))
        channels.emplace(ch.key, std::move(ch));
    auto icds = parse_all<synnax::icd::ICD>(doc.at("icds"));
    auto second = cfg.endpoints[0];
    send_to(second, icds[0], "/api/other");
    for (auto &rm: second.messages)
        for (auto &binding: rm.bindings)
            binding.channel += 10;
    for (const auto &[key, ch]: std::map(channels)) {
        auto copy = ch;
        copy.key = key + 10;
        if (!copy.is_index) copy.index += 10;
        channels.emplace(copy.key, copy);
    }
    cfg.endpoints.push_back(second);
    auto endpoints = ASSERT_NIL_P(build_endpoints(
        icd::Resources{.icds = icds, .channels = channels},
        cfg.endpoints
    ));
    std::int64_t seconds = 1700000000;
    const auto b = body(message_of(icds[0], second.messages[0].message), seconds);
    x::telem::Frame fr;
    ASSERT_NIL_P(endpoints.readers[1].read(x::testutil::bytes(b.text), RECEIVED, fr));
    const auto first = endpoints.readers[0].time_groups().size();
    ASSERT_EQ(fr.times->size(), endpoints.readers[1].time_groups().size());
    for (const auto &t: *fr.times)
        EXPECT_GE(t.group, first);
}

/// @brief it should refuse two endpoints whose channels share one index channel, and
/// name both endpoints.
TEST(ReadTaskFixtures, RejectsIndexOfTwoEndpoints) {
    const auto doc = nlohmann::json::parse(
        codec::testutil::read_fixture(FIXTURES / "v4_two_time_fields.json")
    );
    x::json::Parser parser(doc.at("config"));
    auto cfg = ::synnax::http::ReadConfig::parse(parser);
    ASSERT_TRUE(parser.ok()) << parser.error_json().dump();
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;
    for (auto &ch: parse_all<synnax::channel::Channel>(doc.at("channels")))
        channels.emplace(ch.key, std::move(ch));
    synnax::channel::Channel beside;
    beside.key = 20;
    beside.name = "beside";
    beside.data_type = x::telem::FLOAT64_T;
    beside.index = 3;
    channels.emplace(beside.key, beside);
    auto icds = parse_all<synnax::icd::ICD>(doc.at("icds"));
    auto second = cfg.endpoints[0];
    send_to(second, icds[0], "/api/other");
    auto &rm = second.messages[0];
    rm.time.reset();
    std::erase_if(rm.bindings, [&](const synnax::icd::ReadBinding &binding) {
        return binding.channel != 4;
    });
    rm.bindings[0].channel = beside.key;
    cfg.endpoints.push_back(second);
    const auto err = build_endpoints(
                         icd::Resources{.icds = icds, .channels = channels},
                         cfg.endpoints
    )
                         .second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(
        err.data(),
        "endpoint GET /api/status and endpoint GET /api/other write to the same "
        "channel 3"
    );
}

/// @brief it should send the request of a v0.62.1 endpoint that posts a JSON body with
/// a header and a query parameter as v0.62.1 sent it: the same method, path, query,
/// headers, and body, whose members may differ only in order and spacing.
TEST(ReadTaskFixtures, SendsJSONBodyOfV0621) {
    const auto req = first_request(
        "v4_post_json_body.json",
        {.method = Method::POST, .path = "/api/query"}
    );
    EXPECT_EQ(req.method, Method::POST);
    EXPECT_EQ(req.path, "/api/query");
    EXPECT_EQ(
        req.query_params,
        (std::multimap<std::string, std::string>{{"units", "si"}})
    );
    EXPECT_EQ(header_values(req, "X-Unit"), std::vector<std::string>{"bar"});
    EXPECT_EQ(
        header_values(req, "Content-Type"),
        std::vector<std::string>{"application/json"}
    );
    EXPECT_EQ(
        nlohmann::json::parse(req.body),
        nlohmann::json::parse(R"({"sensor": "pump 1", "window": 5, "raw": false})")
    );
}

/// @brief it should send the request of a v0.62.1 endpoint that posts a text body as
/// v0.62.1 sent it: the same method, path, and Content-Type, and the same body, byte
/// for byte.
TEST(ReadTaskFixtures, SendsTextBodyOfV0621) {
    const auto req = first_request(
        "v4_post_text_body.json",
        {.method = Method::POST, .path = "/scpi"}
    );
    EXPECT_EQ(req.method, Method::POST);
    EXPECT_EQ(req.path, "/scpi");
    EXPECT_TRUE(req.query_params.empty());
    EXPECT_EQ(
        header_values(req, "Content-Type"),
        std::vector<std::string>{"application/json"}
    );
    EXPECT_EQ(req.body, "MEAS:VOLT? (@1)");
}
}
