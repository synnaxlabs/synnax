// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <optional>

#include "gtest/gtest.h"

#include "driver/curl/curl.h"

namespace driver::curl {
/// @brief it should join a host and a port, and leave out an absent port.
TEST(Authority, JoinsHostAndPort) {
    EXPECT_EQ(authority("example.com", 8080), "example.com:8080");
    EXPECT_EQ(authority("10.0.0.5", std::nullopt), "10.0.0.5");
}

/// @brief it should put an IPv6 host in brackets once.
TEST(Authority, BracketsIPv6Host) {
    EXPECT_EQ(authority("::1", 9000), "[::1]:9000");
    EXPECT_EQ(authority("[::1]", 9000), "[::1]:9000");
    EXPECT_EQ(authority("fe80::1", std::nullopt), "[fe80::1]");
}

/// @brief it should join the name and the value of a header with a colon.
TEST(Header, JoinsNameAndValue) {
    EXPECT_EQ(header("Sec-WebSocket-Protocol", "v1"), "Sec-WebSocket-Protocol: v1");
}

/// @brief it should end a header with an empty value in a semicolon, so curl sends it.
TEST(Header, EndsEmptyValueInSemicolon) {
    EXPECT_EQ(header("X-Empty", ""), "X-Empty;");
}
}
