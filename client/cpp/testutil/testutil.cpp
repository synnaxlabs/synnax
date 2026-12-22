// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstring>
#include <memory>
#include <random>
#include <stdexcept>
#include <utility>

#include "httplib.h"

#include "client/cpp/testutil/testutil.h"
#include "client/cpp/transport.h"
#include "freighter/cpp/grpc/grpc.h"
#include "x/cpp/env/env.h"
#include "x/cpp/testutil/testutil.h"

synnax::Config test_client_config() {
    x::env::Parser env("SYNNAX_TEST");
    synnax::Config cfg;
    cfg.username = "synnax";
    cfg.password = "synnax-test-password";
    cfg.host = env.field("host", cfg.host);
    cfg.port = env.field("port", cfg.port);
    cfg.insecure = true;
    if (const auto err = env.error()) throw std::runtime_error(err.message());
    return cfg;
}

synnax::Synnax new_test_client() {
    return synnax::Synnax(test_client_config());
}

synnax::framer::Client unauthenticated_framer_client(const uint16_t port) {
    synnax::details::Transport t(
        port,
        "127.0.0.1",
        std::make_shared<freighter::grpc::Pool>(),
        std::make_shared<synnax::connection::Versions>(synnax::version::get())
    );
    return {
        std::move(t.frame_stream),
        std::move(t.frame_write),
        std::move(t.frame_iterate),
        synnax::channel::Client(t.chan_retrieve, t.chan_create)
    };
}

synnax::Config
rack_client_config(const synnax::Synnax &client, const synnax::rack::Key key) {
    const auto api_key = ASSERT_NIL_P(
        client.api_keys.create("test rack", {"rack", std::to_string(key)})
    );
    auto cfg = test_client_config();
    cfg.api_key = api_key.token;
    return cfg;
}

std::mt19937 random_generator(const std::string &suite_name) {
    std::random_device rd;
    const auto rand_seed = rd();
    std::cout << "Random seed for " << suite_name << " - " << rand_seed << std::endl;
    const std::mt19937 mt(rand_seed);
    return mt;
}

std::string make_unique_channel_name(const std::string &base_name) {
    // Many processes create thousands of channels on one Core, so a 64-bit suffix
    // keeps the chance that two names match negligible.
    static std::mt19937_64 gen = [] {
        std::random_device rd;
        std::seed_seq seed{rd(), rd(), rd(), rd()};
        return std::mt19937_64(seed);
    }();
    return base_name + "_" + std::to_string(gen());
}

synnax::channel::Channel create_virtual_channel(
    const synnax::Synnax &client,
    const x::telem::DataType &data_type
) {
    return ASSERT_NIL_P(
        client.channels.create(make_unique_channel_name("virtual"), data_type, true)
    );
}

synnax::channel::Channel create_stored_channel(
    const synnax::Synnax &client,
    const x::telem::DataType &data_type
) {
    return ASSERT_NIL_P(
        client.channels.create(make_unique_channel_name("stored"), data_type)
    );
}

synnax::channel::Channel
create_index_channel(const synnax::Synnax &client, const std::string &name) {
    synnax::channel::Channel ch{
        .name = make_unique_channel_name(name),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    EXPECT_NIL(client.channels.create(ch));
    return ch;
}

synnax::channel::Channel create_indexed_channel(
    const synnax::Synnax &client,
    const std::string &name,
    const x::telem::DataType &data_type,
    const synnax::channel::Key index
) {
    synnax::channel::Channel ch{
        .name = make_unique_channel_name(name),
        .data_type = data_type,
        .index = index,
    };
    EXPECT_NIL(client.channels.create(ch));
    return ch;
}

std::pair<synnax::channel::Channel, synnax::channel::Channel>
create_indexed_pair(const synnax::Synnax &client) {
    auto idx = create_index_channel(client);
    auto data = create_indexed_channel(client, "data", x::telem::FLOAT32_T, idx.key);
    return {std::move(idx), std::move(data)};
}

synnax::framer::WriterConfig absolute_writer_config(
    const std::vector<synnax::channel::Key> &keys,
    const x::telem::Timestamp start,
    const std::string &subject
) {
    return synnax::framer::WriterConfig{
        .channels = keys,
        .start = start,
        .authorities = std::vector(keys.size(), x::control::AUTHORITY_ABSOLUTE),
        .subject = x::control::Subject{subject},
    };
}

synnax::framer::WriterConfig timed_writer_config(
    const std::vector<synnax::channel::Key> &keys,
    const x::telem::Timestamp start,
    const std::string &subject
) {
    auto cfg = absolute_writer_config(keys, start, subject);
    cfg.time_groups = {keys};
    return cfg;
}

namespace {
void assert_series_equal(
    const x::telem::Series &expected,
    const x::telem::Series &actual
) {
    ASSERT_EQ(expected.data_type(), actual.data_type());
    ASSERT_EQ(expected.size(), actual.size());
    ASSERT_EQ(expected.byte_size(), actual.byte_size());
    ASSERT_EQ(expected.alignment, actual.alignment);
    ASSERT_EQ(expected.time_range.start, actual.time_range.start);
    ASSERT_EQ(expected.time_range.end, actual.time_range.end);
    ASSERT_EQ(0, std::memcmp(expected.data(), actual.data(), expected.byte_size()));
}

size_t times_size(const x::telem::Frame &f) {
    return f.times != nullptr ? f.times->size() : 0;
}
}

void assert_frames_equal(
    const x::telem::Frame &expected,
    const x::telem::Frame &actual
) {
    ASSERT_EQ(expected.size(), actual.size());
    for (size_t i = 0; i < expected.size(); i++) {
        auto expected_key = expected.channels->at(i);
        auto it = std::find(
            actual.channels->begin(),
            actual.channels->end(),
            expected_key
        );
        ASSERT_NE(it, actual.channels->end())
            << "Channel key not found: " << expected_key;
        const size_t idx = std::distance(actual.channels->begin(), it);
        assert_series_equal(expected.series->at(i), actual.series->at(idx));
    }
    ASSERT_EQ(times_size(expected), times_size(actual));
    for (size_t i = 0; i < times_size(expected); i++) {
        const auto &want = expected.times->at(i);
        auto it = std::find_if(
            actual.times->begin(),
            actual.times->end(),
            [&want](const x::telem::GroupTime &t) { return t.group == want.group; }
        );
        ASSERT_NE(it, actual.times->end()) << "Time group not found: " << want.group;
        assert_series_equal(want.series, it->series);
    }
}

std::pair<x::json::json, x::errors::Error>
post_api(const std::string &path, const x::json::json &body) {
    const auto cfg = test_client_config();
    httplib::Client http(cfg.host, cfg.port);
    const auto send = [&http](
                          const std::string &route,
                          const httplib::Headers &headers,
                          const x::json::json &req
                      ) -> std::pair<x::json::json, x::errors::Error> {
        const auto
            res = http.Post("/api/v1" + route, headers, req.dump(), "application/json");
        if (!res)
            return {
                {},
                x::errors::Error(
                    x::errors::UNEXPECTED,
                    "POST " + route + " failed: " + httplib::to_string(res.error())
                )
            };
        if (res->status != 200)
            return {
                {},
                x::errors::Error(
                    x::errors::UNEXPECTED,
                    "POST " + route + " answered " + std::to_string(res->status) +
                        ": " + res->body
                )
            };
        return {x::json::json::parse(res->body), x::errors::NIL};
    };
    httplib::Headers headers{{"Accept", "application/json"}};
    const x::json::json proof{
        {"method", "password"},
        {"username", cfg.username},
        {"password", cfg.password},
    };
    const auto [session, err] = send(
        "/auth/session/create",
        headers,
        x::json::json{{"proof", proof}}
    );
    if (err) return {{}, err};
    headers.emplace(
        "Authorization",
        "Bearer " + session.at("token").get<std::string>()
    );
    return send(path, headers, body);
}

std::pair<synnax::channel::Channel, x::errors::Error> create_calculated_channel(
    const synnax::Synnax &client,
    const std::string &name,
    const std::string &expression
) {
    const x::json::json input{
        {"name", name},
        {"calculation", {{"expression", expression}}},
    };
    const auto [res, err] = post_api(
        "/calculation/create",
        x::json::json{{"calculations", x::json::json::array({input})}}
    );
    if (err) return {{}, err};
    return client.channels.retrieve(
        res.at("calculations").at(0).at("output").get<synnax::channel::Key>()
    );
}
