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

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/rack/gate/gate.h"

namespace driver::rack::gate {
/// @brief it should hold unary calls and stream opens while it is closed, and let them
/// reach the Core once it opens.
TEST(GateTest, HoldsCallsWhileClosed) {
    const auto gate = std::make_shared<Gate>();
    const synnax::Synnax client(test_client_config(), {gate});
    gate->close();
    ASSERT_TRUE(gate->closed());
    const auto [ch, err] = client.channels.retrieve("gate_test_missing");
    ASSERT_MATCHES(err, freighter::UNREACHABLE);
    ASSERT_EQ(err.data(), HELD.data());
    ASSERT_OCCURRED_AS_P(client.telem.open_streamer({}), HELD);
    gate->open();
    ASSERT_FALSE(gate->closed());
    ASSERT_OCCURRED_AS_P(
        client.channels.retrieve("gate_test_missing"),
        x::errors::NOT_FOUND
    );
    ASSERT_NIL_P(client.telem.open_streamer({}));
}

/// @brief it should hold calls before the client logs in, so that a closed gate sends
/// nothing to an unreachable Core.
TEST(GateTest, HoldsCallsBeforeLogin) {
    const auto gate = std::make_shared<Gate>();
    gate->close();
    auto cfg = test_client_config();
    cfg.port = 1;
    const synnax::Synnax client(cfg, {gate});
    const auto [ch, err] = client.channels.retrieve("gate_test_missing");
    ASSERT_EQ(err.data(), HELD.data());
}
}
