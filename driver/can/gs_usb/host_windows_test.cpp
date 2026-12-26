// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <string>
#include <system_error>
#include <vector>

#include "gtest/gtest.h"
#include <windows.h>

#include "x/cpp/testutil/testutil.h"

#include "driver/can/gs_usb/host.h"
#include "driver/can/gs_usb/usb.h"
#include "driver/transport/errors.h"

namespace driver::can::gs_usb {
/// @brief it should list the adapters of this host, each with a path of its own, or
/// none on a host without one.
TEST(WinUSBHostTest, ListsAdaptersOfHost) {
    auto found = ASSERT_NIL_P(create_host()->list());
    std::erase_if(found, [](const Listed &l) { return l.path.empty(); });
    std::ranges::sort(found, {}, &Listed::path);
    EXPECT_TRUE(std::ranges::adjacent_find(found, {}, &Listed::path) == found.end());
}

/// @brief it should not open an adapter that left the host, and not call it busy.
TEST(WinUSBHostTest, RefusesAdapterThatLeft) {
    const std::string path = R"(\\?\usb#vid_1d50&pid_606f#none)"
                             "#{c15b4308-04d3-11e6-b3ea-6057189e6443}";
    const auto [device, err] = create_host()->open(path);
    EXPECT_EQ(device, nullptr);
    ASSERT_OCCURRED_AS(err, transport::UNREACHABLE_ERROR);
    EXPECT_FALSE(err.matches(BUSY_ERROR));
    EXPECT_EQ(err.data(), std::system_category().message(ERROR_FILE_NOT_FOUND));
}
}
