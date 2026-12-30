// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "driver/fips/fips.h"

namespace driver::fips {
/// @brief it should know the Linux systems that the validation covers by their ID line.
TEST(SystemTest, TestedOn) {
    EXPECT_TRUE(tested_on("NAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\n"));
    EXPECT_TRUE(tested_on("ID=\"debian\""));
    EXPECT_FALSE(tested_on("NAME=\"Linux Mint\"\nID=linuxmint\nID_LIKE=ubuntu\n"));
    EXPECT_FALSE(tested_on("ID=\"rhel\"\n"));
    EXPECT_FALSE(tested_on(""));
}
}
