// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <future>
#include <memory>

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

/// @brief it should end a call that waits on a silent connection, and refuse later
/// ones, once the canceler of the config cancels.
TEST(ConfigCanceler, EndsACallToASilentCore) {
    CorePipe pipe(test_client_config().port);
    auto cfg = test_client_config();
    cfg.host = "127.0.0.1";
    cfg.port = pipe.port;
    cfg.canceler = std::make_shared<freighter::Canceler>();
    const synnax::Synnax client(cfg);
    const auto rack = ASSERT_NIL_P(client.racks.create("canceler rack"));
    pipe.stall();
    auto waiting = std::async(std::launch::async, [&] {
        return client.racks.retrieve(rack.key);
    });
    ASSERT_EVENTUALLY_GE(pipe.lost(), 1);
    cfg.canceler->cancel();
    const auto status = waiting.wait_for(std::chrono::seconds(5));
    // Ends a call that the canceler did not end.
    pipe.pause();
    EXPECT_EQ(status, std::future_status::ready);
    ASSERT_OCCURRED_AS_P(waiting.get(), x::errors::CANCELLED);
    ASSERT_OCCURRED_AS_P(client.racks.retrieve(rack.key), x::errors::CANCELLED);
}
