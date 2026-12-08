// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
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
}
