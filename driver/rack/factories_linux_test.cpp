// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <memory>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/thread/rt/rt.h"

#include "driver/can/can.h"
#include "driver/rack/rack.h"
#include "driver/task/task.h"

namespace driver::rack {
/// @brief it should build CAN into the Driver on Linux, and configure its read and
/// write tasks when a config runs CAN.
TEST(RackFactoriesTest, ConfiguresCANTasks) {
    const auto built = built_integrations();
    EXPECT_NE(std::ranges::find(built, can::INTEGRATION_NAME), built.end());
    const Config cfg{.integrations = {can::INTEGRATION_NAME}};
    const auto factory = cfg.new_factory(
        nullptr,
        std::make_shared<x::thread::rt::Manager>()
    );
    const std::vector<std::pair<std::string, std::string>> tasks = {
        {can::READ_TASK_TYPE, "entries: at least one entry must be enabled"},
        {can::WRITE_TASK_TYPE, "targets: at least one target must be enabled"},
    };
    for (const auto &[type, field]: tasks) {
        const auto ctx = std::make_shared<task::MockContext>(nullptr);
        x::breaker::Breaker cancel;
        cancel.start();
        const auto [tsk, handled] = factory->configure_task(
            ctx,
            synnax::task::Task{.name = "t", .type = type},
            "start-cmd",
            cancel
        );
        cancel.stop();
        EXPECT_TRUE(handled) << type;
        EXPECT_EQ(tsk, nullptr) << type;
        const auto statuses = ctx->snapshot();
        ASSERT_EQ(statuses.size(), 1) << type;
        EXPECT_EQ(statuses.front().variant, synnax::status::VARIANT_ERROR) << type;
        EXPECT_EQ(statuses.front().message, "Failed to configure task") << type;
        EXPECT_EQ(
            statuses.front().description,
            "device: this field is required\n" + field
        ) << type;
    }
}
}
