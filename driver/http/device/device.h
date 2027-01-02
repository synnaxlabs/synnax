// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <functional>
#include <map>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/http/server/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/curl/curl.h"
#include "driver/http/types/types.h"
#include "driver/secret/secret.h"

namespace synnax {
class Synnax;
}

namespace driver::http::device {
/// @brief the settings that every request to an HTTP server shares, with the
/// credentials of the server read.
struct ConnectionConfig {
    /// @brief the scheme, host, port, and base path of the server.
    std::string base_url;
    /// @brief the timeout of each request.
    x::telem::TimeSpan timeout = x::telem::SECOND;
    /// @brief the longest wait for a connection.
    x::telem::TimeSpan connect_timeout = DEFAULT_CONNECT_TIMEOUT;
    /// @brief the largest number of requests in flight to the server.
    std::size_t max_concurrent_requests = DEFAULT_MAX_CONCURRENT_REQUESTS;
    /// @brief the largest response body in bytes.
    std::int64_t max_response_size = DEFAULT_MAX_RESPONSE_SIZE;
    /// @brief the headers that carry the credentials.
    std::map<std::string, std::string> auth_headers;
    /// @brief the query parameters that carry the credentials.
    std::map<std::string, std::string> auth_query_params;
    /// @brief the TLS settings, which a plain text server ignores.
    curl::TLSConfig tls;
};

/// @brief returns the scheme, host, port, and encoded base path of server.
[[nodiscard]] std::string base_url(const ::synnax::http::server::Server &server);

/// @brief returns the connection settings of server, and reads its secrets and
/// certificates.
/// @param grant a spent grant that gives the secrets of a server that a command sends.
/// @returns the error of a read.
[[nodiscard]] std::pair<ConnectionConfig, x::errors::Error> read_connection(
    const ::synnax::http::server::Server &server,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant = std::nullopt
);

/// @brief retrieves the HTTP server with the given key and reads its connection as
/// read_connection does.
/// @returns NOT_FOUND when no server has the key, or the error of a read.
[[nodiscard]] std::pair<ConnectionConfig, x::errors::Error> retrieve_connection(
    const synnax::Synnax &client,
    const secret::Reader &reader,
    const ::synnax::http::server::Key &key
);

/// @brief merges a ConnectionConfig and RequestConfig into a fully resolved Request. A
/// Content-Type header in req.headers, in any letter case, wins over
/// req.request_content_type. The query parameters of req go out in order, before those
/// of conn.auth_query_params, which replace each one of req with the same name.
/// @param conn the server-level connection configuration.
/// @param req the per-endpoint request configuration.
/// @returns the resolved request.
[[nodiscard]] Request
build_request(const ConnectionConfig &conn, const RequestConfig &req);

/// @returns the request of each of reqs on conn, as build_request builds it, in order.
[[nodiscard]] std::vector<Request>
build_requests(const ConnectionConfig &conn, const std::vector<RequestConfig> &reqs);

/// @brief reads the credentials of the server of a task, and builds the request of each
/// endpoint with them. A task calls it on each start, so a start sends credentials that
/// changed while the task was stopped.
/// @returns one request per endpoint, in order, or the error of a read.
using RequestBuilder = std::function<
    std::pair<std::vector<Request>, x::errors::Error>()>;
}
