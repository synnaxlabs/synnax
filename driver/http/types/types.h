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
#include <map>
#include <set>
#include <string>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/telem.h"

namespace driver::http {
/// @brief supported HTTP methods. QUERY_METHOD is QUERY, renamed because a system
/// header defines QUERY as a macro.
enum class Method { GET, HEAD, POST, PUT, DEL, PATCH, OPTIONS, QUERY_METHOD };

/// @brief returns the HTTP method string (e.g., Method::DEL returns "DELETE").
/// @param m the method.
/// @returns the method string.
constexpr const char *to_string(const Method m) {
    switch (m) {
        case Method::GET:
            return "GET";
        case Method::HEAD:
            return "HEAD";
        case Method::POST:
            return "POST";
        case Method::PUT:
            return "PUT";
        case Method::DEL:
            return "DELETE";
        case Method::PATCH:
            return "PATCH";
        case Method::OPTIONS:
            return "OPTIONS";
        case Method::QUERY_METHOD:
            return "QUERY";
    }
    throw std::invalid_argument("unknown HTTP method");
}

/// @brief parses an HTTP method from its string form.
/// @param str the method string (e.g. "GET").
/// @returns the parsed method paired with an error when the string is unknown.
inline std::pair<Method, x::errors::Error> parse_method(const std::string &str) {
    if (str == "GET") return {Method::GET, x::errors::NIL};
    if (str == "HEAD") return {Method::HEAD, x::errors::NIL};
    if (str == "POST") return {Method::POST, x::errors::NIL};
    if (str == "PUT") return {Method::PUT, x::errors::NIL};
    if (str == "DELETE") return {Method::DEL, x::errors::NIL};
    if (str == "PATCH") return {Method::PATCH, x::errors::NIL};
    if (str == "OPTIONS") return {Method::OPTIONS, x::errors::NIL};
    if (str == "QUERY") return {Method::QUERY_METHOD, x::errors::NIL};
    return {
        Method::GET,
        x::errors::Error(x::errors::VALIDATION, "unknown HTTP method '" + str + "'"),
    };
}

/// @brief parses an HTTP method from a JSON string field.
/// @param parser the JSON parser to read from.
/// @param path the field path.
/// @returns the parsed method.
inline Method parse_method(x::json::Parser &parser, const std::string &path) {
    const auto str = parser.field<std::string>(path);
    auto [method, err] = parse_method(str);
    if (err) parser.field_err(path, err);
    return method;
}

/// @brief names an endpoint in an error as the task tree of the Console shows it.
/// @param method the HTTP method of the endpoint.
/// @param path the path of the endpoint, empty for the base URL of its device.
/// @returns "endpoint GET /a", or "new GET endpoint" for an empty path.
inline std::string endpoint_name(const std::string &method, const std::string &path) {
    if (path.empty()) return "new " + method + " endpoint";
    return "endpoint " + method + " " + path;
}

/// @brief returns true if the method allows a request body.
constexpr bool has_request_body(const Method m) {
    switch (m) {
        case Method::GET:
        case Method::HEAD:
        case Method::DEL:
            return false;
        default:
            return true;
    }
}

/// @brief returns true if the method produces a response body.
constexpr bool has_response_body(const Method m) {
    return m != Method::HEAD;
}

/// @brief static request configuration, set once at task setup time.
struct RequestConfig {
    /// @brief HTTP method.
    Method method = Method::GET;
    /// @brief URL path (appended to base_url).
    std::string path;
    /// @brief query parameters.
    std::map<std::string, std::string> query_params;
    /// @brief per-request headers.
    std::map<std::string, std::string> headers;
    /// @brief request body Content-Type; omitted when empty.
    std::string request_content_type;
};

/// @brief default cap on in-flight requests sharing a base URL.
constexpr std::size_t DEFAULT_MAX_CONCURRENT_REQUESTS = 6;

/// @brief default cap on the size of a response body in bytes.
constexpr std::int64_t DEFAULT_MAX_RESPONSE_SIZE = std::int64_t{16} * 1024 * 1024;

/// @brief the TLS settings of a request.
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

/// @brief a fully resolved HTTP request.
struct Request {
    /// @brief fully resolved URL (base + path + query params).
    std::string url;
    /// @brief device base URL, the key for the processor's in-flight cap.
    std::string base_url;
    /// @brief cap on in-flight requests sharing base_url.
    std::size_t max_concurrent_requests = DEFAULT_MAX_CONCURRENT_REQUESTS;
    /// @brief largest response body in bytes. A larger body fails the request.
    std::int64_t max_response_size = DEFAULT_MAX_RESPONSE_SIZE;
    /// @brief HTTP method.
    Method method = Method::GET;
    /// @brief request timeout.
    x::telem::TimeSpan timeout;
    /// @brief the TLS settings of an HTTPS request.
    TLSConfig tls;
    /// @brief pre-formatted headers ("Key: Value"): the headers of the request, the
    /// auth header, and the Content-Type of the request when no header sets one.
    std::vector<std::string> headers;
    /// @brief request body.
    std::string body;
};

/// @brief the most bytes of text that excerpt keeps.
constexpr std::size_t MAX_BODY_EXCERPT_SIZE = 500;

/// @brief returns the start of text on one line, for quoting in a status. Text over
/// MAX_BODY_EXCERPT_SIZE bytes is cut at a UTF-8 character boundary and ends in "...".
[[nodiscard]] inline std::string excerpt(const std::string &text) {
    if (text.size() <= MAX_BODY_EXCERPT_SIZE)
        return x::strings::escape_line_breaks(text);
    auto end = MAX_BODY_EXCERPT_SIZE;
    while (end > 0 && (static_cast<unsigned char>(text[end]) & 0xC0) == 0x80)
        end--;
    return x::strings::escape_line_breaks(text.substr(0, end)) + "...";
}

/// @brief an HTTP response.
struct Response {
    /// @brief HTTP status code.
    int status_code;
    /// @brief response body.
    std::string body;
    /// @brief time range spanning the request.
    x::telem::TimeRange time_range;

    /// @brief returns the excerpt of the body.
    [[nodiscard]] std::string body_excerpt() const { return excerpt(this->body); }
};

/// @brief validates that str is a well-formed JSON Pointer, accumulating an error
/// on parser at path when it is not.
inline void validate_pointer(
    const std::string &str,
    x::json::Parser &parser,
    const std::string &path
) {
    try {
        static_cast<void>(x::json::json::json_pointer(str));
    } catch (const x::json::json::parse_error &e) { parser.field_err(path, e.what()); }
}

/// @brief validates an endpoint's method, headers, and query parameters,
/// accumulating errors on parser. Header and query parameter names must be
/// non-empty and unique within the endpoint, and header values non-empty.
template<typename Endpoint>
void validate_request(const Endpoint &ep, x::json::Parser &parser) {
    if (auto [method, err] = parse_method(ep.method); err)
        parser.field_err("endpoints.method", err);
    std::set<std::string> names;
    for (const auto &h: ep.headers) {
        if (h.name.empty())
            parser.field_err("endpoints.headers.name", "this field is required");
        else if (!names.insert(h.name).second)
            parser.field_err(
                "endpoints.headers.name",
                "duplicate header '" + h.name + "'"
            );
        if (h.value.empty())
            parser.field_err("endpoints.headers.value", "this field is required");
    }
    std::set<std::string> params;
    for (const auto &qp: ep.query_params)
        if (qp.parameter.empty())
            parser.field_err(
                "endpoints.query_params.parameter",
                "this field is required"
            );
        else if (!params.insert(qp.parameter).second)
            parser.field_err(
                "endpoints.query_params.parameter",
                "duplicate query parameter '" + qp.parameter + "'"
            );
}

/// @brief derives the static request configuration from a read or write endpoint's
/// method, path, headers, and query parameters. Assumes the endpoint has already
/// been validated.
template<typename Endpoint>
[[nodiscard]] RequestConfig request_config(const Endpoint &ep) {
    RequestConfig req;
    req.method = parse_method(ep.method).first;
    req.path = ep.path;
    for (const auto &h: ep.headers)
        if (!h.name.empty()) req.headers.emplace(h.name, h.value);
    for (const auto &qp: ep.query_params)
        if (!qp.parameter.empty()) req.query_params.emplace(qp.parameter, qp.value);
    return req;
}

}
