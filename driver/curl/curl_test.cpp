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

/// @brief it should encode a space, which curl refuses in a URL.
TEST(EncodePath, EncodesSpace) {
    EXPECT_EQ(encode_path("/live feed"), "/live%20feed");
}

/// @brief it should encode '?' and '#', so that neither starts a query or a fragment.
TEST(EncodePath, EncodesQueryAndFragmentMarks) {
    EXPECT_EQ(encode_path("/a?b"), "/a%3Fb");
    EXPECT_EQ(encode_path("/a#b"), "/a%23b");
}

/// @brief it should keep a valid escape in either case, so that it does not encode a
/// path twice.
TEST(EncodePath, KeepsEscapes) {
    EXPECT_EQ(encode_path("/a%20b"), "/a%20b");
    EXPECT_EQ(encode_path("/a%2fb%3F"), "/a%2fb%3F");
    EXPECT_EQ(encode_path(encode_path("/live feed")), "/live%20feed");
}

/// @brief it should encode a '%' that starts no escape, so that it reaches the server
/// as a '%'.
TEST(EncodePath, EncodesLonePercent) {
    EXPECT_EQ(encode_path("/100%"), "/100%25");
    EXPECT_EQ(encode_path("/a%2"), "/a%252");
    EXPECT_EQ(encode_path("/a%zz"), "/a%25zz");
}

/// @brief it should encode each UTF-8 byte of a non-ASCII character.
TEST(EncodePath, EncodesNonASCII) {
    EXPECT_EQ(encode_path("/caf\xC3\xA9"), "/caf%C3%A9");
}

/// @brief it should encode a control byte and each byte that RFC 3986 bars from a
/// path.
TEST(EncodePath, EncodesBarredBytes) {
    EXPECT_EQ(encode_path("/a\tb"), "/a%09b");
    EXPECT_EQ(encode_path("/\"<>[\\]^`{|}"), "/%22%3C%3E%5B%5C%5D%5E%60%7B%7C%7D");
}

/// @brief it should keep '/', the unreserved marks, the sub-delimiters, ':', and '@'.
TEST(EncodePath, KeepsPathCharacters) {
    EXPECT_EQ(encode_path("/a/b//c/"), "/a/b//c/");
    EXPECT_EQ(encode_path("/Az09-._~!$&'()*+,;=:@"), "/Az09-._~!$&'()*+,;=:@");
    EXPECT_EQ(encode_path(""), "");
}
/// @brief it should keep the scheme, host, port, and path of a URL.
TEST(WithoutSecrets, KeepsSchemeHostPortAndPath) {
    EXPECT_EQ(
        without_secrets("https://example.com:8443/a/b"),
        "https://example.com:8443/a/b"
    );
    EXPECT_EQ(without_secrets("http://[::1]/a"), "http://[::1]/a");
    EXPECT_EQ(without_secrets("http://example.com"), "http://example.com/");
}

/// @brief it should drop the user info, query, and fragment, which can hold
/// credentials.
TEST(WithoutSecrets, DropsCredentials) {
    EXPECT_EQ(
        without_secrets("https://me:hunter2@example.com/a?api_key=hunter2#hunter2"),
        "https://example.com/a"
    );
}

/// @brief it should return an empty string for a URL that curl cannot parse.
TEST(WithoutSecrets, EmptyForUnparsableURL) {
    EXPECT_EQ(without_secrets("not a url?api_key=hunter2"), "");
}
}
