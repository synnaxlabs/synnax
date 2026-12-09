// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/connection/versions.h"
#include "x/cpp/errors/errors.h"

namespace synnax::connection {
/// @brief it should add both versions to the data of a decode error and keep its type.
TEST(Versions, AddsBothVersionsToADecodeError) {
    Versions versions("0.63.0");
    versions.set_core("0.61.2");
    const auto err = versions.decode_error(
        x::errors::Error(x::errors::VALIDATION, "bad field")
    );
    EXPECT_TRUE(err.matches(x::errors::VALIDATION));
    EXPECT_EQ(
        err.data(),
        "bad field (the Core is at 0.61.2 and this client is at 0.63.0)"
    );
}

/// @brief it should keep the type of an error with no data, such as an unknown enum
/// value, which carries its text in its type.
TEST(Versions, KeepsTheTypeOfAnErrorWithNoData) {
    Versions versions("0.63.0");
    versions.set_core("0.61.2");
    const x::errors::Error cause("unrecognized Concurrency protobuf value");
    const auto err = versions.decode_error(cause);
    EXPECT_TRUE(err.matches(cause));
    EXPECT_EQ(err.data(), "the Core is at 0.61.2 and this client is at 0.63.0");
}

/// @brief it should say so when the Core has not reported its version.
TEST(Versions, SaysWhenTheCoreVersionIsNotKnown) {
    const Versions versions("0.63.0");
    const auto err = versions.decode_error(x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "the version of the Core is not known and this client is at 0.63.0"
    );
}

/// @brief it should return NIL for NIL.
TEST(Versions, ReturnsNilForNil) {
    const Versions versions("0.63.0");
    EXPECT_TRUE(versions.decode_error(x::errors::NIL).ok());
}
}
