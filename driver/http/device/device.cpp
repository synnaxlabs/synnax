// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cctype>
#include <map>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <variant>
#include <vector>

#ifdef _WIN32
#include <winsock2.h>
#endif
#include <curl/curl.h>

#include "client/cpp/synnax.h"

#include "driver/curl/curl.h"
#include "driver/curl/secrets.h"
#include "driver/http/device/device.h"

namespace driver::http::device {

/// @brief returns true if name is the header name that lower gives in lower case, in
/// any letter case.
static bool is_header(const std::string_view name, const std::string_view lower) {
    return std::ranges::equal(name, lower, [](const char a, const char b) {
        return std::tolower(static_cast<unsigned char>(a)) == b;
    });
}

/// @brief builds a full URL from base_url + path + query params. A '?' in path starts
/// a query that goes before query_params, and a '#' starts a fragment that is not
/// sent. The Core leaves in path a query that it cannot move to query_params.
static std::string build_url(
    const std::string &base_url,
    const std::string &path,
    const std::map<std::string, std::string> &query_params
) {
    const auto path_end = path.find_first_of("?#");
    const auto request_path = std::string_view(path).substr(0, path_end);
    CURLU *u = curl_url();
    curl_url_set(u, CURLUPART_URL, base_url.c_str(), 0);
    if (!request_path.empty()) {
        char *base_path = nullptr;
        curl_url_get(u, CURLUPART_PATH, &base_path, 0);
        std::string joined = base_path == nullptr ? "" : base_path;
        curl_free(base_path);
        if (joined.ends_with('/')) joined.pop_back();
        if (!request_path.starts_with('/')) joined += '/';
        joined += curl::encode_path(request_path);
        curl_url_set(u, CURLUPART_PATH, joined.c_str(), 0);
    }
    if (path_end != std::string::npos && path[path_end] == '?') {
        const auto query_end = path.find('#', path_end);
        const auto query = path.substr(path_end + 1, query_end - path_end - 1);
        if (!query.empty()) curl_url_set(u, CURLUPART_QUERY, query.c_str(), 0);
    }
    for (const auto &[k, v]: query_params) {
        const auto param = k + "=" + v;
        curl_url_set(
            u,
            CURLUPART_QUERY,
            param.c_str(),
            CURLU_APPENDQUERY | CURLU_URLENCODE
        );
    }
    char *url = nullptr;
    curl_url_get(u, CURLUPART_URL, &url, 0);
    std::string result = url == nullptr ? "" : url;
    curl_free(url);
    curl_url_cleanup(u);
    return result;
}

Request build_request(const ConnectionConfig &conn, const RequestConfig &req) {
    std::map<std::string, std::string> public_params = req.query_params;
    for (const auto &param: conn.auth_query_params)
        public_params.erase(param.first);
    std::map<std::string, std::string> query_params = public_params;
    for (const auto &[k, v]: conn.auth_query_params)
        query_params[k] = v;

    Request r;
    r.url = build_url(conn.base_url, req.path, query_params);
    r.public_url = build_url(conn.base_url, req.path, public_params);
    r.base_url = conn.base_url;
    r.max_concurrent_requests = conn.max_concurrent_requests;
    r.max_response_size = conn.max_response_size;
    r.method = req.method;
    r.timeout = conn.timeout;
    r.tls = conn.tls;
    r.idempotent = req.idempotent;

    // Merge headers into a map first to handle deduplication, then format.
    std::map<std::string, std::string> headers = req.headers;

    for (const auto &[k, v]: conn.auth_headers)
        headers[k] = v;
    r.digest = conn.digest;
    if (r.digest.has_value())
        std::erase_if(headers, [](const auto &h) {
            return is_header(h.first, "authorization");
        });

    if (!req.request_content_type.empty() &&
        std::ranges::none_of(headers, [](const auto &h) {
            return is_header(h.first, "content-type");
        }))
        headers["Content-Type"] = req.request_content_type;

    r.headers.reserve(headers.size());
    for (const auto &[k, v]: headers)
        r.headers.push_back(curl::header(k, v));

    return r;
}

std::vector<Request>
build_requests(const ConnectionConfig &conn, const std::vector<RequestConfig> &reqs) {
    std::vector<Request> out;
    out.reserve(reqs.size());
    for (const auto &req: reqs)
        out.push_back(build_request(conn, req));
    return out;
}

namespace srv = ::synnax::http::server;

std::string base_url(const srv::Server &server) {
    const bool secure = std::holds_alternative<synnax::tls::TLSTransport>(
        server.transport
    );
    std::string url = secure ? "https://" : "http://";
    url += curl::authority(server.address.host, server.address.port);
    return url + curl::encode_path(server.base_path);
}

std::pair<ConnectionConfig, x::errors::Error> read_connection(
    const srv::Server &server,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant
) {
    ConnectionConfig conn{
        .base_url = base_url(server),
        .timeout = server.timeout,
        .max_concurrent_requests = server.max_concurrent_requests,
    };
    auto [creds, auth_err] = curl::read_auth(server.auth, reader, grant);
    if (auth_err) return {ConnectionConfig{}, auth_err};
    conn.auth_headers = std::move(creds.headers);
    conn.auth_query_params = std::move(creds.query_params);
    conn.digest = std::move(creds.digest);
    if (const auto *tls = std::get_if<synnax::tls::TLSTransport>(&server.transport)) {
        auto [cfg, tls_err] = curl::read_tls(*tls, reader, grant);
        if (tls_err) return {ConnectionConfig{}, tls_err};
        conn.tls = std::move(cfg);
    }
    return {std::move(conn), x::errors::NIL};
}

std::pair<ConnectionConfig, x::errors::Error> retrieve_connection(
    const synnax::Synnax &client,
    const secret::Reader &reader,
    const srv::Key &key
) {
    auto [server, err] = client.http.servers.retrieve(key);
    if (err) return {ConnectionConfig{}, err};
    return read_connection(server, reader);
}
}
