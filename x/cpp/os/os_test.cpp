// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/os/os.h"

/// @brief it should resolve the hostname of the machine.
TEST(OSTest, GetHostname) {
    const auto [hostname, ok] = x::os::get_hostname();
    ASSERT_TRUE(ok);
    ASSERT_FALSE(hostname.empty());
}
