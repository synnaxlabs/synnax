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

#include "core/pkg/api/channel/pb/channel.pb.h"

namespace synnax::connection {
namespace {
/// @returns a retrieve reply that holds a channel whose concurrency is a value this
/// client does not know.
::api::channel::pb::RetrieveResponse unknown_concurrency() {
    ::api::channel::pb::RetrieveResponse res;
    res.add_channels()->set_concurrency(static_cast<::x::control::pb::Concurrency>(99));
    return res;
}
}

/// @brief it should add both versions to the data of a decode error and keep its type.
TEST(Versions, AddsBothVersionsToADecodeError) {
    Versions versions("0.63.0");
    versions.set_core("0.61.2");
    const auto err = versions.decode_error(
        x::errors::Error(x::errors::DECODE, "bad field")
    );
    EXPECT_TRUE(err.matches(x::errors::DECODE));
    EXPECT_EQ(
        err.data(),
        "bad field (the Core is at 0.61.2 and this client is at 0.63.0)"
    );
}

/// @brief it should say so when the Core has not reported its version.
TEST(Versions, SaysWhenTheCoreVersionIsNotKnown) {
    const Versions versions("0.63.0");
    const auto err = versions.decode_error(x::errors::DECODE);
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

/// @brief it should be skewed only when the Core reports another version.
TEST(Versions, SkewedOnlyWhenTheVersionsDiffer) {
    Versions versions("0.63.0");
    EXPECT_FALSE(versions.skewed());
    versions.set_core("0.63.0");
    EXPECT_FALSE(versions.skewed());
    versions.set_core("0.61.2");
    EXPECT_TRUE(versions.skewed());
}

/// @brief it should not read a reply when the versions match.
TEST(Versions, CheckPassesAnyReplyWhenTheVersionsMatch) {
    Versions versions("0.63.0");
    versions.set_core("0.63.0");
    EXPECT_TRUE(versions.check(unknown_concurrency()).ok());
}

/// @brief it should find an unknown enum value in a nested message when the versions
/// differ, and name the field and both versions.
TEST(Versions, CheckFindsAnUnknownEnumWhenTheVersionsDiffer) {
    Versions versions("0.63.0");
    versions.set_core("0.61.2");
    const auto err = versions.check(unknown_concurrency());
    EXPECT_TRUE(err.matches(x::errors::DECODE));
    EXPECT_NE(err.data().find("concurrency"), std::string::npos) << err.data();
    EXPECT_NE(
        err.data().find("the Core is at 0.61.2 and this client is at 0.63.0"),
        std::string::npos
    );
}

/// @brief it should pass a reply with only known enum values when the versions
/// differ.
TEST(Versions, CheckPassesAKnownReplyWhenTheVersionsDiffer) {
    Versions versions("0.63.0");
    versions.set_core("0.61.2");
    ::api::channel::pb::RetrieveResponse res;
    res.add_channels()->set_concurrency(::x::control::pb::CONCURRENCY_SHARED);
    EXPECT_TRUE(versions.check(res).ok());
}
}
