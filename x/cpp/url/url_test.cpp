// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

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
    auto child1 = parent.child("users");
    EXPECT_EQ(child1.ip, "api.example.com");
    EXPECT_EQ(child1.port, 443);
    EXPECT_EQ(child1.path, "/v1/users/");

    // Test adding child with leading slash
    auto child2 = parent.child("/posts");
    EXPECT_EQ(child2.path, "/v1/posts/");

    // Test adding child to empty parent path
    URL parent2("api.example.com", 443, "");
    auto child3 = parent2.child("users");
    EXPECT_EQ(child3.path, "/users/");

    // Test adding empty child path
    auto child4 = parent.child("");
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

/// @brief it should handle empty and invalid string construction gracefully.
TEST(URLTest, EmptyAndInvalidStringConstruction) {
    URL empty("");
    EXPECT_TRUE(empty.ip.empty());
    EXPECT_EQ(empty.port, 0);
    EXPECT_TRUE(empty.path.empty());

    URL no_port("localhost");
    EXPECT_EQ(no_port.ip, "localhost");
    EXPECT_EQ(no_port.port, 0);
    EXPECT_TRUE(no_port.path.empty());

    URL invalid_port("localhost:abc");
    EXPECT_EQ(invalid_port.ip, "localhost");
    EXPECT_EQ(invalid_port.port, 0);
    EXPECT_TRUE(invalid_port.path.empty());
}

/// @brief it should parse the largest port and leave a larger one at zero.
TEST(URLTest, PortBounds) {
    EXPECT_EQ(URL("localhost:65535").port, 65535);
    EXPECT_EQ(URL("localhost:65536").port, 0);
    const URL past_max("localhost:70000/api");
    EXPECT_EQ(past_max.port, 0);
    EXPECT_EQ(past_max.path, "/api/");
}

/// @brief it should leave a port with a sign or a leading space at zero.
TEST(URLTest, PortWithSignOrSpace) {
    EXPECT_EQ(URL("localhost:+80").port, 0);
    EXPECT_EQ(URL("localhost: 80").port, 0);
}

/// @brief it should parse a bracketed IPv6 host with a port and a path.
TEST(URLTest, BracketedIPv6) {
    const URL url("[2001:db8::7]:9090/api/v1");
    EXPECT_EQ(url.ip, "2001:db8::7");
    EXPECT_EQ(url.port, 9090);
    EXPECT_EQ(url.path, "/api/v1/");
    EXPECT_EQ(url.host_address(), "[2001:db8::7]:9090");
    EXPECT_EQ(url.to_string(), "[2001:db8::7]:9090/api/v1/");
}

/// @brief it should parse a bracketed IPv6 host with no port.
TEST(URLTest, BracketedIPv6WithoutPort) {
    const URL url("[::1]");
    EXPECT_EQ(url.ip, "::1");
    EXPECT_EQ(url.port, 0);
    EXPECT_TRUE(url.path.empty());
}

/// @brief it should read a bare IPv6 host as a host with no port.
TEST(URLTest, BareIPv6) {
    const URL url("fe80::1");
    EXPECT_EQ(url.ip, "fe80::1");
    EXPECT_EQ(url.port, 0);
    EXPECT_EQ(url.host_address(), "[fe80::1]:0");
}

/// @brief it should bracket an IPv6 host given to the explicit constructor.
TEST(URLTest, ExplicitIPv6) {
    const URL url("::1", 8080, "api");
    EXPECT_EQ(url.to_string(), "[::1]:8080/api/");
}

/// @brief it should not mistake a colon in the path for an IPv6 host.
TEST(URLTest, ColonInPath) {
    const URL url("localhost:8080/a:b");
    EXPECT_EQ(url.ip, "localhost");
    EXPECT_EQ(url.port, 8080);
    EXPECT_EQ(url.path, "/a:b/");
}

/// @brief it should keep the path of a bare IPv6 host or a host with no port.
TEST(URLTest, PathWithoutPort) {
    const URL ipv6("fe80::1/api");
    EXPECT_EQ(ipv6.ip, "fe80::1");
    EXPECT_EQ(ipv6.port, 0);
    EXPECT_EQ(ipv6.path, "/api/");
    const URL host("localhost/a:b");
    EXPECT_EQ(host.ip, "localhost");
    EXPECT_EQ(host.port, 0);
    EXPECT_EQ(host.path, "/a:b/");
}

/// @brief it should strip the brackets of an IPv6 host given to the explicit
/// constructor, so it never doubles them.
TEST(URLTest, ExplicitBracketedIPv6) {
    const URL url("[::1]", 9090, "");
    EXPECT_EQ(url.ip, "::1");
    EXPECT_EQ(url.host_address(), "[::1]:9090");
}

/// @brief it should not add brackets to a host with an unclosed bracket.
TEST(URLTest, UnclosedBracket) {
    const URL url("[::1");
    EXPECT_EQ(url.ip, "[::1");
    EXPECT_EQ(url.host_address(), "[::1:0");
}
}
