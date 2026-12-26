// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "x/cpp/lib/lib.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/can/canlib/api.h"

namespace driver::can::canlib {
/// @brief it should tell the user where to get a library that the host does not have.
TEST(LoadTest, NamesDownloadOfMissingLibrary) {
    const auto [api, err] = load("no_such_library");
    EXPECT_EQ(api, nullptr);
    ASSERT_OCCURRED_AS(err, x::lib::LOAD_ERROR);
    EXPECT_EQ(
        err.data(),
        "Kvaser CANlib library is not installed. Download here: "
        "https://kvaser.com/downloads."
    );
}

/// @brief it should refuse a library without every function, such as an old CANlib.
TEST(LoadTest, RefusesLibraryWithoutEveryFunction) {
#if defined(_WIN32)
    const auto [api, err] = load("kernel32.dll");
#elif defined(__APPLE__)
    const auto [api, err] = load("/usr/lib/libSystem.B.dylib");
#else
    const auto [api, err] = load("libc.so.6");
#endif
    EXPECT_EQ(api, nullptr);
    ASSERT_OCCURRED_AS(err, x::lib::LOAD_ERROR);
    EXPECT_EQ(
        err.data(),
        "The Kvaser CANlib library on this host is too old. Download the latest Kvaser "
        "driver here: https://kvaser.com/downloads."
    );
}
}
