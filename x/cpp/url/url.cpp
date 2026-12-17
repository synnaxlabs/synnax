// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <charconv>
#include <stdexcept>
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
    if (this->ip.size() >= 2 && this->ip.front() == '[' && this->ip.back() == ']')
        this->ip = this->ip.substr(1, this->ip.size() - 2);
}

std::pair<URL, errors::Error> URL::parse(const std::string &address) {
    URL url;
    std::size_t host_end = address.find_first_of(":/");
    std::size_t rest = host_end;
    if (!address.empty() && address[0] == '[') {
        host_end = address.find(']');
        if (host_end == std::string::npos)
            return {URL(), errors::Error(INVALID, "unclosed bracket in " + address)};
        url.ip = address.substr(1, host_end - 1);
        rest = host_end + 1;
        if (rest < address.size() && address[rest] != ':' && address[rest] != '/')
            return {URL(), errors::Error(INVALID, "bad text after ] in " + address)};
    } else
        url.ip = address.substr(0, host_end);
    if (rest >= address.size()) return {url, errors::NIL};
    const auto path_start = address.find('/', rest);
    if (address[rest] == ':') {
        const auto port_str = address.substr(rest + 1, path_start - rest - 1);
        const auto *const end = port_str.data() + port_str.size();
        const auto [ptr, ec] = std::from_chars(port_str.data(), end, url.port);
        if (ec != std::errc() || ptr != end || url.port == 0)
            return {
                URL(),
                errors::Error(INVALID, "port must be 1 to 65535, got " + port_str)
            };
    }
    if (path_start != std::string::npos)
        url.path = join_paths("", address.substr(path_start));
    return {url, errors::NIL};
}

URL::URL(const std::string &address) {
    auto [url, err] = parse(address);
    if (err) throw std::invalid_argument(err.message());
    *this = std::move(url);
}

std::pair<URL, errors::Error> URL::child(const std::string &child_path) const {
    if (child_path.empty()) return {URL(ip, port, path), errors::NIL};
    if (ip.empty() && port == 0) return parse(child_path);
    return {URL(ip, port, join_paths(path, child_path)), errors::NIL};
}

std::string URL::to_string() const {
    return host_address() + path;
}

std::string URL::host_address() const {
    const auto host = ip.contains(':') ? "[" + ip + "]" : ip;
    if (port == 0) return host;
    return host + ":" + std::to_string(port);
}
}
