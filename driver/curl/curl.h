// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <optional>
#include <string>
#include <string_view>

#ifdef _WIN32
#include <winsock2.h>
#endif
#include <curl/curl.h>

namespace driver::curl {
/// @brief initializes libcurl on the first call, and cleans it up when the process
/// exits. Call it before any other curl call. It is safe for concurrent use.
void init();

/// @brief TLSConfig is the TLS settings of a connection, with its certificates read.
struct TLSConfig {
    /// @brief accepts any server certificate and host name.
    bool verification_disabled = false;
    /// @brief the PEM certificates that the server certificate must chain to, in place
    /// of the system roots. Empty trusts the system roots.
    std::string certificate_authority;
    /// @brief the PEM certificate chain that the Driver presents. Empty presents none.
    std::string certificate;
    /// @brief the PEM private key of certificate. Empty reads the key from certificate.
    std::string private_key;
};

/// @brief DigestLogin is the login of an HTTP Digest exchange, with its password read.
struct DigestLogin {
    std::string username;
    std::string password;
};

/// @brief sets the TLS options of tls on handle. curl copies the certificates, so tls
/// need not outlive handle.
void set_tls(CURL *handle, const TLSConfig &tls);

/// @returns the host and port part of a URL, with an IPv6 host in brackets to set it
/// apart from the port. An absent port leaves the default port of the scheme.
std::string authority(const std::string &host, std::optional<std::uint16_t> port);

/// @returns path as the path of a URL. A byte that RFC 3986 §3.3 allows in a path
/// stays, as does a valid escape such as %20, so an encoded path does not change. Each
/// other byte becomes %XX: a space, '?', '#', a '%' that starts no escape, and each
/// UTF-8 byte of a non-ASCII character. This is the WHATWG URL pathname setter and Go's
/// url.JoinPath, except that a lone '%' becomes %25, as RFC 3986 §2.4 requires.
std::string encode_path(std::string_view path);

/// @returns value as one segment of a URL path, so it reaches the server whole. A
/// letter, a digit, an unreserved mark, a sub-delimiter, ':', and '@' stay. Each other
/// byte becomes %XX, '/' and '%' included, so a '/' does not split the segment and a
/// '%' is not read as an escape. encode_path keeps the result as it is.
std::string encode_segment(std::string_view value);

/// @returns the request header with name and value, as CURLOPT_HTTPHEADER takes it. A
/// header with an empty value ends in a semicolon, since curl drops a header with
/// nothing after its colon.
std::string header(const std::string &name, const std::string &value);

/// @returns the User-Agent that names the Driver and its version, as
/// CURLOPT_USERAGENT takes it. curl sends a User-Agent of CURLOPT_HTTPHEADER, in any
/// letter case, in its place.
std::string user_agent();
}
