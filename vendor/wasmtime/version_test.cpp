// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <tuple>

#include "gtest/gtest.h"

#include "wasmtime.h"

/// @brief it should link a wasmtime release that has the fixes of 51.0.1 or later.
TEST(VersionTest, AtLeast51_0_1) {
    const auto version = std::make_tuple(
        WASMTIME_VERSION_MAJOR,
        WASMTIME_VERSION_MINOR,
        WASMTIME_VERSION_PATCH
    );
    EXPECT_GE(version, std::make_tuple(51, 0, 1)) << WASMTIME_VERSION;
}
