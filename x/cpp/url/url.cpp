// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <charconv>
#include <string_view>
#include <utility>

#include "x/cpp/url/url.h"

namespace x::url {
/// @brief joins the two paths together to form a valid url with a trailing slash.
std::string join_paths(const std::string &a, const std::string &b) {
    // Build result starting with "/" if a is empty, otherwise use a (adding "/" if
    // needed)
    std::string result;
    if (a.empty()) {
        result = "/";
    } else {
        result = (a[0] == '/') ? a : "/" + a;
    }

    // If b is empty, just ensure trailing slash
    if (b.empty()) {
        if (result.back() != '/') result += '/';
        return result;
    }

    // Add b to result (ensuring single slash between a and b)
    if (result.back() != '/') result += '/';
    result += (b[0] == '/') ? b.substr(1) : b;

    // Ensure trailing slash
    if (result.back() != '/') result += '/';
    return result;
}

URL::URL(std::string ip, const std::uint16_t port, const std::string &path):
    ip(std::move(ip)), port(port), path(join_paths("", path)) {}

URL::URL(const std::string &address) {
    std::string_view rest;
    if (address.starts_with('[')) {
        const auto close = address.find(']');
        if (close == std::string::npos) {
            ip = address;
            return;
        }
        ip = address.substr(1, close - 1);
        rest = std::string_view(address).substr(close + 1);
    } else {
        const auto colon = address.find(':');
        const auto slash = address.find('/');
        const auto bare_ipv6 = colon != std::string::npos &&
                               address.find(':', colon + 1) < slash;
        if (colon == std::string::npos || bare_ipv6) {
            ip = address;
            return;
        }
        ip = address.substr(0, colon);
        rest = std::string_view(address).substr(colon);
    }
    if (rest.starts_with(':')) {
        rest.remove_prefix(1);
        const auto slash = rest.find('/');
        const auto port_str = rest.substr(0, slash);
        std::from_chars(port_str.data(), port_str.data() + port_str.size(), port);
        rest = slash == std::string_view::npos ? "" : rest.substr(slash);
    }
    if (rest.starts_with('/')) path = join_paths("", std::string(rest));
}

URL URL::child(const std::string &child_path) const {
    if (child_path.empty()) return {ip, port, path};
    if (ip.empty() && port == 0) return URL(child_path);
    return {ip, port, join_paths(path, child_path)};
}

std::string URL::to_string() const {
    return host_address() + path;
}

std::string URL::host_address() const {
    const auto host = ip.find(':') == std::string::npos ? ip : "[" + ip + "]";
    return host + ":" + std::to_string(port);
}
}
