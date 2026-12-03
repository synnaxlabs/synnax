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
#include <string>
#include <string_view>
#include <utility>
#include <variant>

#ifdef _WIN32
#include <winsock2.h>
#endif
#include <curl/curl.h>

#include "x/cpp/base64/base64.h"

#include "driver/http/device/device.h"

namespace driver::http::device {

/// @brief returns true if name is the Content-Type header name, in any letter case.
static bool is_content_type(const std::string_view name) {
    constexpr std::string_view CONTENT_TYPE = "content-type";
    return std::ranges::equal(name, CONTENT_TYPE, [](const char a, const char b) {
        return std::tolower(static_cast<unsigned char>(a)) == b;
    });
}

/// @brief builds a full URL from base_url + path + query params.
static std::string build_url(
    const std::string &base_url,
    const std::string &path,
    const std::map<std::string, std::string> &query_params
) {
    CURLU *u = curl_url();
    curl_url_set(u, CURLUPART_URL, base_url.c_str(), 0);
    if (!path.empty()) {
        char *base_path = nullptr;
        curl_url_get(u, CURLUPART_PATH, &base_path, 0);
        std::string joined = base_path == nullptr ? "" : base_path;
        curl_free(base_path);
        if (joined.ends_with('/')) joined.pop_back();
        if (!path.starts_with('/')) joined += '/';
        joined += path;
        curl_url_set(u, CURLUPART_PATH, joined.c_str(), 0);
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
    std::string result(url);
    curl_free(url);
    curl_url_cleanup(u);
    return result;
}

Request build_request(const ConnectionConfig &conn, const RequestConfig &req) {
    std::map<std::string, std::string> query_params = req.query_params;
    for (const auto &[k, v]: conn.auth_query_params)
        query_params[k] = v;

    Request r;
    r.url = build_url(conn.base_url, req.path, query_params);
    r.base_url = conn.base_url;
    r.max_concurrent_requests = conn.max_concurrent_requests;
    r.max_response_size = conn.max_response_size;
    r.method = req.method;
    r.timeout = conn.timeout;
    r.tls = conn.tls;

    // Merge headers into a map first to handle deduplication, then format.
    std::map<std::string, std::string> headers = req.headers;

    for (const auto &[k, v]: conn.auth_headers)
        headers[k] = v;

    if (!req.request_content_type.empty() &&
        std::ranges::none_of(headers, [](const auto &h) {
            return is_content_type(h.first);
        }))
        headers["Content-Type"] = req.request_content_type;

    r.headers.reserve(headers.size());
    for (const auto &[k, v]: headers)
        r.headers.push_back(k + ": " + v);

    return r;
}

namespace srv = ::synnax::http::server;

namespace {
/// @returns the value of the secret with the given key.
std::pair<std::string, x::errors::Error>
read_secret(const secret::Reader &reader, const synnax::secret::Key &key) {
    auto [values, err] = reader.read({key});
    if (err) return {"", err};
    return {std::move(values.at(key)), x::errors::NIL};
}

/// @brief reads the credentials of auth into conn.
x::errors::Error
read_auth(const srv::Auth &auth, const secret::Reader &reader, ConnectionConfig &conn) {
    if (const auto *bearer = std::get_if<srv::BearerAuth>(&auth)) {
        auto [token, err] = read_secret(reader, bearer->token);
        if (err) return err;
        conn.auth_headers["Authorization"] = "Bearer " + token;
    } else if (const auto *basic = std::get_if<srv::BasicAuth>(&auth)) {
        auto [password, err] = read_secret(reader, basic->password);
        if (err) return err;
        conn.auth_headers["Authorization"] = "Basic " +
                                             x::base64::encode(
                                                 basic->username + ":" + password
                                             );
    } else if (const auto *header = std::get_if<srv::APIKeyHeaderAuth>(&auth)) {
        auto [key, err] = read_secret(reader, header->key);
        if (err) return err;
        conn.auth_headers[header->header] = std::move(key);
    } else if (const auto *query = std::get_if<srv::APIKeyQueryParamAuth>(&auth)) {
        auto [key, err] = read_secret(reader, query->key);
        if (err) return err;
        conn.auth_query_params[query->parameter] = std::move(key);
    }
    return x::errors::NIL;
}

/// @brief reads the server trust and client certificate of tls into conn.
x::errors::Error read_tls(
    const synnax::tls::TLSTransport &tls,
    const secret::Reader &reader,
    ConnectionConfig &conn
) {
    if (std::holds_alternative<synnax::tls::ValidationDisabledServerTrust>(
            tls.server_trust
        ))
        conn.tls.verification_disabled = true;
    else if (
        const auto *ca = std::get_if<synnax::tls::CertificateAuthorityServerTrust>(
            &tls.server_trust
        )
    ) {
        auto [pem, err] = reader.read_chain(ca->certificate);
        if (err) return err;
        conn.tls.certificate_authority = std::move(pem);
    }
    if (!tls.client_certificate.has_value()) return x::errors::NIL;
    auto [cert, err] = reader.read_certificate(*tls.client_certificate);
    if (err) return err;
    conn.tls.certificate = std::move(cert.pem);
    conn.tls.private_key = std::move(cert.private_key);
    return x::errors::NIL;
}
}

std::string base_url(const srv::Server &server) {
    const bool secure = std::holds_alternative<synnax::tls::TLSTransport>(
        server.transport
    );
    std::string url = secure ? "https://" : "http://";
    const auto &host = server.address.host;
    // An IPv6 address needs brackets to set it apart from the port.
    if (host.find(':') != std::string::npos && !host.starts_with('['))
        url += "[" + host + "]";
    else
        url += host;
    if (server.address.port.has_value())
        url += ":" + std::to_string(*server.address.port);
    return url + server.base_path;
}

std::pair<ConnectionConfig, x::errors::Error>
read_connection(const srv::Server &server, const secret::Reader &reader) {
    ConnectionConfig conn{
        .base_url = base_url(server),
        .timeout = server.timeout,
        .max_concurrent_requests = server.max_concurrent_requests,
    };
    if (const auto err = read_auth(server.auth, reader, conn))
        return {ConnectionConfig{}, err};
    if (const auto *tls = std::get_if<synnax::tls::TLSTransport>(&server.transport))
        if (const auto err = read_tls(*tls, reader, conn))
            return {ConnectionConfig{}, err};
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
