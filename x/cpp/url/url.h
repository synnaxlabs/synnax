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
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"

namespace x::url {
/// @brief Error returned when an address is not a valid URL.
inline const errors::Error INVALID = errors::SY.sub("url.invalid");

/// @brief A simple URL builder.
struct URL {
    /// @brief The IP address of the target. An IPv6 address has no brackets.
    std::string ip;
    /// @brief The port of the target.
    std::uint16_t port = 0;
    /// @brief Supplementary path information.
    std::string path;

    URL() = default;

    /// @brief Creates a URL with the given IP, port, and path. Brackets around an
    /// IPv6 IP are removed.
    URL(std::string ip, std::uint16_t port, const std::string &path);

    /// @brief Parses an address in the form host[:port][/path], where an IPv6 host
    /// is in brackets, such as [::1]:9090. A port-less host has port 0.
    /// @returns the URL, or INVALID if the brackets are not closed or the port is
    /// not a number from 1 to 65535.
    static std::pair<URL, errors::Error> parse(const std::string &address);

    /// @brief Parses the given address into a URL. See parse for the format.
    /// @throws std::invalid_argument if the address is not a valid URL.
    explicit URL(const std::string &address);

    /// @brief Creates a child URL by appending the given path to the current path.
    /// If this URL has no IP and no port, the child path is parsed as an address.
    /// @returns the child URL, which has a single slash between the current path and
    /// child path and a trailing slash, or INVALID if the address does not parse.
    [[nodiscard]] std::pair<URL, errors::Error>
    child(const std::string &child_path) const;

    /// @brief Converts the URL to a string.
    /// @returns the URL as a string.
    [[nodiscard]] std::string to_string() const;

    /// @returns the host:port portion of the address, with no port if the port is 0.
    /// An IPv6 host is in brackets. parse accepts the output.
    /// @example localhost:9090/api/v1 would return localhost:9090
    [[nodiscard]] std::string host_address() const;
};
}
