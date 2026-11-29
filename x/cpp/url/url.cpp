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
    ip(std::move(ip)), port(port), path(join_paths("", path)) {
    if (this->ip.size() >= 2 && this->ip.starts_with('[') && this->ip.ends_with(']'))
        this->ip = this->ip.substr(1, this->ip.size() - 2);
}

URL::URL(const std::string &address) {
    const auto slash = address.find('/');
    const std::string_view authority = std::string_view(address).substr(0, slash);
    if (slash != std::string::npos) path = join_paths("", address.substr(slash));
    std::string_view port_str;
    const auto close = authority.find(']');
    if (authority.starts_with('[') && close != std::string_view::npos) {
        ip = authority.substr(1, close - 1);
        const auto after = authority.substr(close + 1);
        if (after.starts_with(':')) port_str = after.substr(1);
    } else if (
        const auto colon = authority.find(':');
        colon == std::string_view::npos ||
        authority.find(':', colon + 1) != std::string_view::npos
    ) {
        ip = authority;
    } else {
        ip = authority.substr(0, colon);
        port_str = authority.substr(colon + 1);
    }
    std::from_chars(port_str.data(), port_str.data() + port_str.size(), port);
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
    const auto host = ip.contains(':') && !ip.starts_with('[') ? "[" + ip + "]" : ip;
    return host + ":" + std::to_string(port);
}
}
