// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/common/block.h"
#include "driver/modbus/block.h"
#include "driver/modbus/device/device.h"

namespace driver::modbus::block {
/// @brief it should print one address or a range.
TEST(Addresses, Format) {
    EXPECT_EQ(addresses(common::Block{.start = 5, .count = 1}), "5");
    EXPECT_EQ(addresses(common::Block{.start = 5, .count = 4}), "5-8");
}

/// @brief it should name the channels and addresses and keep the error type.
TEST(Wrap, NamesChannelsAndAddresses) {
    const x::errors::Error err(device::CRITICAL_ERROR, "Illegal data address");
    const auto wrapped = wrap(
        err,
        "holding registers",
        common::Block{.start = 100, .count = 25},
        {"pump_speed", "flow"}
    );
    ASSERT_OCCURRED_AS(wrapped, device::CRITICAL_ERROR);
    EXPECT_EQ(
        wrapped.data(),
        "Channels pump_speed, flow (holding registers 100-124): Illegal data address"
    );
}
}
