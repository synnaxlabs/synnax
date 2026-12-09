// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <memory>

#include "gtest/gtest.h"

#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/bypass/pipeline/factory.h"
#include "driver/control/state.h"
#include "driver/task/status_cache.h"

namespace driver::bypass::pipeline {
/// @brief it should open a writer through the bus when the context has a bus.
TEST(CreateWriterFactory, OpensWriterThroughBus) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::channel::Channel index{
        .name = make_unique_channel_name("bypass_factory_idx"),
        .data_type = x::telem::TIMESTAMP_T,
        .is_index = true,
    };
    ASSERT_NIL(client->channels.create(index));
    const auto ctx = std::make_shared<task::SynnaxContext>(
        client,
        std::make_shared<task::StatusCache>(client->statuses),
        std::make_shared<task::DeviceStatusCache>(client, 0),
        std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error>{
            nullptr,
            x::errors::NIL
        },
        std::make_shared<Bus>(),
        std::make_shared<control::States>()
    );
    const auto factory = create_writer_factory(ctx, x::uuid::create());
    auto writer = ASSERT_NIL_P(
        factory->open_writer({.channels = {index.key}}, nullptr)
    );
    ASSERT_NIL(writer->close());
}

/// @brief it should spool the frames that the Core cannot take in segments with the
/// spool header of the context and the key of the task.
TEST(CreateWriterFactory, SpoolsWithTheHeaderOfTheContext) {
    auto direct = new_test_client();
    const auto [index, data] = create_indexed_pair(direct);
    const auto cluster = ASSERT_NIL_P(
        x::uuid::UUID::parse(direct.connectivity->check().cluster_key)
    );
    CorePipe pipe(test_client_config().port);
    auto cfg = test_client_config();
    cfg.port = pipe.port;
    const auto client = std::make_shared<synnax::Synnax>(cfg);
    const auto dir = std::filesystem::temp_directory_path() /
                     ("factory_test_" + x::uuid::create().to_string());
    x::defer::defer cleanup([&dir] { std::filesystem::remove_all(dir); });
    const std::shared_ptr<spool::Spool> spool = ASSERT_NIL_P(
        spool::Spool::open({.dir = dir})
    );
    constexpr synnax::rack::Key rack = 7;
    const auto ctx = std::make_shared<task::SynnaxContext>(
        client,
        std::make_shared<task::StatusCache>(client->statuses),
        std::make_shared<task::DeviceStatusCache>(client, 0),
        std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error>{
            nullptr,
            x::errors::NIL
        },
        std::make_shared<Bus>(),
        std::make_shared<control::States>(),
        rack,
        OutageConfig{.drain_timeout = 100 * x::telem::MILLISECOND},
        task::DEFAULT_CORE_WARNING_DELAY,
        spool,
        spool::Header{.cluster = cluster, .rack = rack, .version = "0.0.0-test"}
    );
    const auto task = x::uuid::create();
    const auto factory = create_writer_factory(ctx, task);
    auto writer = ASSERT_NIL_P(
        factory->open_writer({.channels = {index.key, data.key}}, nullptr)
    );
    pipe.pause();
    // A write that reaches the stream before the client sees the cut leaves the
    // forwarder as sent. A call on the same connection returns only once the client
    // sees it, so the writes after it go to the spool.
    ASSERT_OCCURRED_AS_P(client->channels.retrieve(index.key), freighter::UNREACHABLE);
    const auto start = x::telem::TimeStamp::now();
    for (int i = 0; i < 3; i++) {
        x::telem::Frame fr;
        fr.emplace(index.key, x::telem::Series(start + i * x::telem::MILLISECOND));
        fr.emplace(data.key, x::telem::Series(static_cast<float>(i)));
        ASSERT_NIL(writer->write(fr));
    }
    ASSERT_NIL(writer->close());
    const auto keys = spool->segments();
    ASSERT_FALSE(keys.empty());
    const auto reader = ASSERT_NIL_P(spool->open_reader(keys.front()));
    EXPECT_EQ(reader->header.cluster, cluster);
    EXPECT_EQ(reader->header.rack, rack);
    EXPECT_EQ(reader->header.version, "0.0.0-test");
    EXPECT_EQ(reader->header.task, task);
}
}
