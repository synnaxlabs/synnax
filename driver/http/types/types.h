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
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/telem.h"

#include "driver/curl/curl.h"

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

/// @brief returns true if sending a request of the method twice has the same effect
/// as sending it once (RFC 9110 §9.2.2). POST and PATCH are not idempotent.
constexpr bool is_idempotent(const Method m) {
    return m != Method::POST && m != Method::PATCH;
}

/// @brief the name and the value of each query parameter of a request, in the order
/// that the request sends them. A name can repeat.
using QueryParams = std::vector<std::pair<std::string, std::string>>;

/// @brief static request configuration, set once at task setup time.
struct RequestConfig {
    /// @brief HTTP method.
    Method method = Method::GET;
    /// @brief URL path (appended to base_url).
    std::string path;
    /// @brief query parameters.
    QueryParams query_params;
    /// @brief per-request headers.
    std::map<std::string, std::string> headers;
    /// @brief request body Content-Type; omitted when empty.
    std::string request_content_type;
    /// @brief the idempotent flag of the request that device::build_request builds.
    bool idempotent = false;

    /// @returns the name of the endpoint that sends the request, as endpoint_name gives
    /// it for the method and the filled path, to name the endpoint in an error.
    [[nodiscard]] std::string name() const {
        return endpoint_name(to_string(this->method), this->path);
    }
};

/// @brief default cap on in-flight requests sharing a base URL.
constexpr std::size_t DEFAULT_MAX_CONCURRENT_REQUESTS = 6;

/// @brief default cap on the size of a response body in bytes.
constexpr std::int64_t DEFAULT_MAX_RESPONSE_SIZE = std::int64_t{16} * 1024 * 1024;

/// @brief a fully resolved HTTP request.
struct Request {
    /// @brief fully resolved URL (base + path + query params).
    std::string url;
    /// @brief url without the query parameters that carry the credentials.
    std::string public_url;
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
    curl::TLSConfig tls;
    /// @brief pre-formatted headers ("Key: Value"): the headers of the request, the
    /// auth header, and the Content-Type of the request when no header sets one.
    std::vector<std::string> headers;
    /// @brief request body.
    std::string body;
    /// @brief true when sending the request twice has the same effect as once, even
    /// though its method is not idempotent. The processor then follows a 301 or 302
    /// with the same method and body, and sends the request again when a connection
    /// that it reuses ends with no response.
    bool idempotent = false;

    /// @returns the method and public URL of the request, to name it in a status.
    [[nodiscard]] std::string describe() const {
        return std::string(to_string(this->method)) + " " + this->public_url;
    }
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

/// @brief a wait that a server asked for with a Retry-After header.
struct Hold {
    /// @brief what the server answered and how long the Driver waits, in full
    /// sentences. It stays the same until the server answers again.
    std::string description;
    /// @brief how long the server gets no requests from now.
    x::telem::TimeSpan remaining;
};

/// @brief an HTTP response.
struct Response {
    /// @brief HTTP status code.
    int status_code;
    /// @brief response body.
    std::string body;
    /// @brief time range spanning the request.
    x::telem::TimeRange time_range;
    /// @brief best estimate of when the server read the values in the body: halfway
    /// between the send of the last request, after any connect, TLS handshake, or
    /// redirect, and the start of its response. Always within time_range.
    x::telem::Timestamp sample_time;
    /// @brief true when any byte of the request reached the wire, so the server may
    /// have acted on it even when the request failed.
    bool sent = false;
    /// @brief the wait that the server asked for, in this response or in an earlier one
    /// that kept the request from being sent.
    std::optional<Hold> hold = std::nullopt;

    /// @brief returns the excerpt of the body.
    [[nodiscard]] std::string body_excerpt() const { return excerpt(this->body); }
};

/// @brief the request that sends a message of an ICD over HTTP.
struct MessageRequest {
    /// @brief the method, path, query parameters, headers, and idempotent flag of the
    /// request. When the method sends a body, it also holds the content type of the
    /// format of the message: application/json, text/plain, or
    /// application/octet-stream.
    RequestConfig config;
    /// @brief the bindings of the fields of the body: each binding of the message that
    /// fills no parameter.
    std::vector<synnax::icd::WriteBinding> payload;
};

/// @brief builds the request that sends msg with the values of bindings. A parameter
/// takes the string of its value binding, or else its default. A header or a query
/// parameter with neither is not sent. The query parameters keep the order of msg, and
/// a repeated name sends each value. A {name} in the path of a path parameter takes its
/// value as one encoded segment, and any other {name} stays.
/// A binding of a parameter that is not a string value is not read. The Core refuses
/// such a binding and the other problems of the parameters at save.
/// @returns CONFIGURATION_ERROR when msg has no HTTP request, which names msg. Returns
/// CONFIGURATION_ERROR that names the endpoint as endpoint_name does, with the path
/// that each path parameter with a value or a default fills, when the method is
/// unknown, when a parameter has an unknown location, and when a path parameter has no
/// value or an empty one.
[[nodiscard]] std::pair<MessageRequest, x::errors::Error> request_config(
    const synnax::icd::Message &msg,
    const std::vector<synnax::icd::WriteBinding> &bindings
);

}
