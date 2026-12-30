// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/fips/fips.h"

namespace driver::fips {
/// @brief it should refuse a system that has no module, and write nothing.
TEST(FIPSNoneTest, RefusesSystem) {
    const auto dir = std::filesystem::path(testing::TempDir()) / "fips_none";
    ASSERT_OCCURRED_AS_P(setup(dir, "program"), UNSUPPORTED);
    EXPECT_FALSE(std::filesystem::exists(dir));
}
}
