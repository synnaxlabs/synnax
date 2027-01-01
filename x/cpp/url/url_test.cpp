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
#include "x/cpp/url/url.h"

namespace x::url {
/// @brief it should default construct a URL with empty fields.
TEST(URLTest, DefaultConstruction) {
    const URL url;
    EXPECT_TRUE(url.ip.empty());
    EXPECT_EQ(url.port, 0);
    EXPECT_TRUE(url.path.empty());
}

/// @brief it should construct a URL with explicit ip, port, and path.
TEST(URLTest, ExplicitConstruction) {
    const URL url("127.0.0.1", 8080, "/api/v1");
    EXPECT_EQ(url.ip, "127.0.0.1");
    EXPECT_EQ(url.port, 8080);
    EXPECT_EQ(url.path, "/api/v1/"); // Note: join_paths adds trailing slash
}

/// @brief it should parse a URL string into ip, port, and path components.
TEST(URLTest, StringParsing) {
    URL url("localhost:8080/api/v1");
    EXPECT_EQ(url.ip, "localhost");
    EXPECT_EQ(url.port, 8080);
    EXPECT_EQ(url.path, "/api/v1/");

    URL simple("127.0.0.1:8080");
    EXPECT_EQ(simple.ip, "127.0.0.1");
    EXPECT_EQ(simple.port, 8080);
    EXPECT_TRUE(simple.path.empty());
}

/// @brief it should handle parsing an empty string gracefully.
TEST(URLTest, EmptyStringParsing) {
    const URL url("");
    EXPECT_TRUE(url.ip.empty());
    EXPECT_EQ(url.port, 0);
    EXPECT_TRUE(url.path.empty());
}

/// @brief it should create child URLs by appending path segments.
TEST(URLTest, ChildURLs) {
    URL parent("api.example.com", 443, "/v1");

    // Test adding child path
    auto child1 = ASSERT_NIL_P(parent.child("users"));
    EXPECT_EQ(child1.ip, "api.example.com");
    EXPECT_EQ(child1.port, 443);
    EXPECT_EQ(child1.path, "/v1/users/");

    // Test adding child with leading slash
    auto child2 = ASSERT_NIL_P(parent.child("/posts"));
    EXPECT_EQ(child2.path, "/v1/posts/");

    // Test adding child to empty parent path
    URL parent2("api.example.com", 443, "");
    auto child3 = ASSERT_NIL_P(parent2.child("users"));
    EXPECT_EQ(child3.path, "/users/");

    // Test adding empty child path
    auto child4 = ASSERT_NIL_P(parent.child(""));
    EXPECT_EQ(child4.path, "/v1/");
}

/// @brief it should convert a URL to its string representation.
TEST(URLTest, ToString) {
    const URL url("example.com", 8080, "/api/v1");
    EXPECT_EQ(url.to_string(), "example.com:8080/api/v1/");

    const URL simple("localhost", 80, "");
    EXPECT_EQ(simple.to_string(), "localhost:80/");
}

/// @brief it should return the host address as ip:port.
TEST(URLTest, HostAddress) {
    const URL url("example.com", 8080, "/api/v1");
    EXPECT_EQ(url.host_address(), "example.com:8080");
}

/// @brief it should normalize paths with leading and trailing slashes.
TEST(URLTest, PathNormalization) {
    // Test that paths are properly normalized with slashes
    URL url1("localhost", 8080, "api/v1");
    EXPECT_EQ(url1.path, "/api/v1/");

    URL url2("localhost", 8080, "/api/v1/");
    EXPECT_EQ(url2.path, "/api/v1/");

    URL url3("localhost", 8080, "/api/v1");
    EXPECT_EQ(url3.path, "/api/v1/");
}

/// @brief it should parse a host with no port as port 0.
TEST(URLTest, PortlessHost) {
    const auto url = ASSERT_NIL_P(URL::parse("localhost"));
    EXPECT_EQ(url.ip, "localhost");
    EXPECT_EQ(url.port, 0);
    EXPECT_TRUE(url.path.empty());
}

/// @brief it should parse a bracketed IPv6 host with a port.
TEST(URLTest, IPv6WithPort) {
    const auto url = ASSERT_NIL_P(URL::parse("[::1]:9090"));
    EXPECT_EQ(url.ip, "::1");
    EXPECT_EQ(url.port, 9090);
    EXPECT_TRUE(url.path.empty());
}

/// @brief it should parse a bracketed IPv6 host with a port and a path.
TEST(URLTest, IPv6WithPath) {
    const auto url = ASSERT_NIL_P(URL::parse("[fe80::1]:9090/api/v1"));
    EXPECT_EQ(url.ip, "fe80::1");
    EXPECT_EQ(url.port, 9090);
    EXPECT_EQ(url.path, "/api/v1/");
}

/// @brief it should bracket an IPv6 host in to_string and host_address.
TEST(URLTest, IPv6RoundTrip) {
    const URL url("::1", 9090, "/api");
    EXPECT_EQ(url.host_address(), "[::1]:9090");
    EXPECT_EQ(url.to_string(), "[::1]:9090/api/");
    const auto parsed = ASSERT_NIL_P(URL::parse(url.to_string()));
    EXPECT_EQ(parsed.ip, "::1");
    EXPECT_EQ(parsed.port, 9090);
    EXPECT_EQ(parsed.path, "/api/");
}

/// @brief it should reject an IPv6 host with no closing bracket.
TEST(URLTest, IPv6UnclosedBracket) {
    ASSERT_OCCURRED_AS_P(URL::parse("[::1:9090"), INVALID);
    ASSERT_OCCURRED_AS_P(URL::parse("[::1]9090"), INVALID);
}

/// @brief it should reject a port that is not a number.
TEST(URLTest, NonNumericPort) {
    ASSERT_OCCURRED_AS_P(URL::parse("localhost:abc"), INVALID);
    ASSERT_OCCURRED_AS_P(URL::parse("localhost:80abc"), INVALID);
    ASSERT_OCCURRED_AS_P(URL::parse("localhost:"), INVALID);
    ASSERT_OCCURRED_AS_P(URL::parse("localhost:+80"), INVALID);
    ASSERT_OCCURRED_AS_P(URL::parse("localhost: 80"), INVALID);
}

/// @brief it should accept ports from 1 to 65535 and reject others.
TEST(URLTest, PortBounds) {
    EXPECT_EQ(ASSERT_NIL_P(URL::parse("localhost:1")).port, 1);
    EXPECT_EQ(ASSERT_NIL_P(URL::parse("localhost:65535")).port, 65535);
    ASSERT_OCCURRED_AS_P(URL::parse("localhost:0"), INVALID);
    ASSERT_OCCURRED_AS_P(URL::parse("localhost:65536"), INVALID);
    ASSERT_OCCURRED_AS_P(URL::parse("localhost:70000/api"), INVALID);
}

/// @brief it should throw from the string constructor on an invalid address.
TEST(URLTest, ConstructorThrows) {
    EXPECT_THROW(URL("localhost:99999"), std::invalid_argument);
}

/// @brief it should parse the child path as an address when the URL has no host.
TEST(URLTest, ChildOfEmptyURL) {
    const auto child = ASSERT_NIL_P(URL().child("[::1]:9090/api"));
    EXPECT_EQ(child.ip, "::1");
    EXPECT_EQ(child.port, 9090);
    EXPECT_EQ(child.path, "/api/");
    ASSERT_OCCURRED_AS_P(URL().child("localhost:0"), INVALID);
}

/// @brief it should leave out port 0 so that parse accepts the output.
TEST(URLTest, PortZeroRoundTrip) {
    const URL url("localhost", 0, "/api");
    EXPECT_EQ(url.host_address(), "localhost");
    EXPECT_EQ(url.to_string(), "localhost/api/");
    const auto parsed = ASSERT_NIL_P(URL::parse(url.to_string()));
    EXPECT_EQ(parsed.ip, "localhost");
    EXPECT_EQ(parsed.port, 0);
    EXPECT_EQ(parsed.path, "/api/");
}

/// @brief it should remove brackets from an IPv6 IP given to the constructor.
TEST(URLTest, BracketedIPv6Constructor) {
    const URL url("[::1]", 9090, "");
    EXPECT_EQ(url.ip, "::1");
    EXPECT_EQ(url.host_address(), "[::1]:9090");
}
}
