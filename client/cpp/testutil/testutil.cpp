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

std::pair<synnax::channel::Channel, synnax::channel::Channel>
create_indexed_pair(synnax::Synnax &client) {
    auto idx = ASSERT_NIL_P(
        client.channels
            .create(make_unique_channel_name("index"), x::telem::TIMESTAMP_T, 0, true)
    );
    auto data = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("data"),
        x::telem::FLOAT32_T,
        idx.key,
        false
    ));
    return {idx, data};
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

void assert_frames_equal(
    const x::telem::Frame &expected,
    const x::telem::Frame &actual
) {
    ASSERT_EQ(expected.size(), actual.size());

    for (size_t i = 0; i < expected.channels->size(); i++) {
        auto expected_key = expected.channels->at(i);

        auto it = std::find(
            actual.channels->begin(),
            actual.channels->end(),
            expected_key
        );
        ASSERT_NE(it, actual.channels->end())
            << "Channel key not found: " << expected_key;

        const size_t idx = std::distance(actual.channels->begin(), it);
        const auto &expected_series = expected.series->at(i);
        const auto &actual_series = actual.series->at(idx);

        ASSERT_EQ(expected_series.data_type(), actual_series.data_type());
        ASSERT_EQ(expected_series.size(), actual_series.size());
        ASSERT_EQ(expected_series.byte_size(), actual_series.byte_size());
        ASSERT_EQ(expected_series.alignment, actual_series.alignment);
        ASSERT_EQ(expected_series.time_range.start, actual_series.time_range.start);
        ASSERT_EQ(expected_series.time_range.end, actual_series.time_range.end);

        ASSERT_EQ(
            0,
            std::memcmp(
                expected_series.data(),
                actual_series.data(),
                expected_series.byte_size()
            )
        );
    }
}
