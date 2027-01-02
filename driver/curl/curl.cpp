// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstdint>
#include <optional>
#include <string>
#include <string_view>

#include "driver/curl/curl.h"
#include "driver/version/version.h"

namespace driver::curl {
namespace {
/// @brief the bytes other than letters and digits that a path holds as they are: the
/// unreserved marks, the sub-delimiters, ':', '@', and '/'.
constexpr std::string_view PATH_MARKS = "-._~!$&'()*+,;=:@/";

/// @brief the bytes other than letters and digits that one path segment holds as they
/// are: PATH_MARKS without '/'.
constexpr std::string_view SEGMENT_MARKS = "-._~!$&'()*+,;=:@";

constexpr std::string_view HEX_DIGITS = "0123456789ABCDEF";

bool is_alphanumeric(const char c) {
    return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9');
}

bool is_hex(const char c) {
    return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F');
}

struct Global {
    Global() { curl_global_init(CURL_GLOBAL_DEFAULT); }
    ~Global() { curl_global_cleanup(); }
    Global(const Global &) = delete;
    Global &operator=(const Global &) = delete;
};

void set_blob(CURL *handle, const CURLoption option, std::string pem) {
    curl_blob blob{
        .data = pem.data(),
        .len = pem.size(),
        .flags = CURL_BLOB_COPY,
    };
    curl_easy_setopt(handle, option, &blob);
}
}

void init() {
    static const Global global;
}

void set_tls(CURL *handle, const TLSConfig &tls) {
    if (tls.verification_disabled) {
        curl_easy_setopt(handle, CURLOPT_SSL_VERIFYPEER, 0L);
        curl_easy_setopt(handle, CURLOPT_SSL_VERIFYHOST, 0L);
    }
    if (!tls.certificate_authority.empty()) {
        set_blob(handle, CURLOPT_CAINFO_BLOB, tls.certificate_authority);
        // The blob replaces the default CA file of curl, but not its default CA folder.
        curl_easy_setopt(handle, CURLOPT_CAPATH, nullptr);
    }
    if (!tls.certificate.empty()) {
        set_blob(handle, CURLOPT_SSLCERT_BLOB, tls.certificate);
        curl_easy_setopt(handle, CURLOPT_SSLCERTTYPE, "PEM");
        if (!tls.private_key.empty()) {
            set_blob(handle, CURLOPT_SSLKEY_BLOB, tls.private_key);
            curl_easy_setopt(handle, CURLOPT_SSLKEYTYPE, "PEM");
        }
    }
}

std::string
authority(const std::string &host, const std::optional<std::uint16_t> port) {
    std::string result = host.contains(':') && !host.starts_with('[') ? "[" + host + "]"
                                                                      : host;
    if (port.has_value()) result += ":" + std::to_string(*port);
    return result;
}

std::string encode_path(const std::string_view path) {
    std::string encoded;
    encoded.reserve(path.size());
    for (std::size_t i = 0; i < path.size(); i++) {
        const char c = path[i];
        const bool escape = c == '%' && i + 2 < path.size() && is_hex(path[i + 1]) &&
                            is_hex(path[i + 2]);
        if (escape || is_alphanumeric(c) || PATH_MARKS.contains(c)) {
            encoded += c;
            continue;
        }
        const auto byte = static_cast<unsigned char>(c);
        encoded += '%';
        encoded += HEX_DIGITS[byte >> 4];
        encoded += HEX_DIGITS[byte & 0x0F];
    }
    return encoded;
}

std::string encode_segment(const std::string_view value) {
    std::string encoded;
    encoded.reserve(value.size());
    for (const char c: value) {
        if (is_alphanumeric(c) || SEGMENT_MARKS.contains(c)) {
            encoded += c;
            continue;
        }
        const auto byte = static_cast<unsigned char>(c);
        encoded += '%';
        encoded += HEX_DIGITS[byte >> 4];
        encoded += HEX_DIGITS[byte & 0x0F];
    }
    return encoded;
}

std::string header(const std::string &name, const std::string &value) {
    if (value.empty()) return name + ";";
    return name + ": " + value;
}

std::string user_agent() {
    return std::string("synnax-driver/") + version::get();
}
}
