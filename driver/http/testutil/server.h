// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <cstddef>
#include <cstdint>
#include <map>
#include <memory>
#include <optional>
#include <string>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/http/types/types.h"

namespace driver::http::testutil {
/// @brief a single route to register on the mock server.
struct Route {
    /// @brief HTTP method.
    Method method = Method::GET;
    /// @brief URL path pattern (e.g., "/api/data").
    std::string path;
    /// @brief HTTP status code to respond with.
    int status_code = 200;
    /// @brief response body content.
    std::string response_body;
    /// @brief Content-Type header.
    std::string content_type = "application/json";
    /// @brief other response headers.
    std::map<std::string, std::string> headers;
    /// @brief delay before responding.
    x::telem::TimeSpan delay;
    /// @brief delay after the headers are sent and before the body.
    x::telem::TimeSpan body_delay;
    /// @brief if non-empty, respond with a redirect to this URL instead of the
    /// configured body. status_code should be 301, 302, 307, etc.
    std::string redirect_to;
    /// @brief when greater than zero, the route returns the configured status_code for
    /// this many requests, then switches to recovered_status_code for subsequent
    /// requests. Zero (default)
    /// means the route always uses status_code.
    int remaining_failures = 0;
    /// @brief the status code the route returns once remaining_failures runs out.
    int recovered_status_code = 200;
    /// @brief when set, the status code of each response in place of status_code, which
    /// a test can change while the server runs.
    std::shared_ptr<std::atomic<int>> live_status_code;
    /// @brief true when the route accepts a request with no login, on a server that has
    /// a digest login.
    bool open = false;
};

/// @brief a received request logged by the mock server.
struct ReceivedRequest {
    /// @brief HTTP method.
    Method method;
    /// @brief request path.
    std::string path;
    /// @brief the path and query exactly as the client sent them.
    std::string target;
    /// @brief request body.
    std::string body;
    /// @brief request headers.
    std::multimap<std::string, std::string> headers;
    /// @brief decoded query params.
    std::multimap<std::string, std::string> query_params;
    /// @brief port of the client end of the connection. Requests on the same port came
    /// on the same connection.
    int remote_port = 0;
    /// @brief false when the server refused the login of the request with a 401.
    bool accepted = true;
};

/// @brief the hash of an HTTP Digest login (RFC 7616).
enum class DigestAlgorithm {
    MD5,
    MD5_SESS,
    SHA256,
    SHA256_SESS,
    SHA512_256,
    SHA512_256_SESS,
};

/// @brief the HTTP Digest login that a mock server requires.
struct DigestLogin {
    std::string username;
    std::string password;
    std::string realm = "device";
    /// @brief the algorithm of each challenge in a 401, in order.
    std::vector<DigestAlgorithm> algorithms = {DigestAlgorithm::SHA256};
    /// @brief the number of requests that each nonce is good for. The next request gets
    /// a 401 with a new nonce that says the old one is stale. Zero sets no limit.
    std::uint32_t nonce_uses = 0;
};

/// @brief configuration for the mock HTTP server.
struct ServerConfig {
    /// @brief bind address.
    std::string host = "127.0.0.1";
    /// @brief routes to register.
    std::vector<Route> routes;
    /// @brief use HTTPS with self-signed certificate.
    bool secure = false;
    /// @brief path to TLS certificate (when secure).
    std::string cert_path;
    /// @brief path to TLS private key (when secure).
    std::string key_path;
    /// @brief path to the CA that client certificates must chain to (when secure).
    /// Empty accepts clients without a certificate.
    std::string client_ca_path;
    /// @brief delay before the server answers a TLS handshake (when secure).
    x::telem::TimeSpan handshake_delay;
    /// @brief the login that each route requires, except an open one. Absent requires
    /// none.
    std::optional<DigestLogin> digest;
};

/// @brief a mock HTTP server for testing, backed by cpp-httplib.
class Server {
public:
    explicit Server(const ServerConfig &config);
    ~Server();

    Server(const Server &) = delete;
    Server &operator=(const Server &) = delete;

    /// @brief starts the server in a background thread.
    x::errors::Error start();

    /// @brief stops the server and joins the background thread.
    void stop();

    /// @brief returns the base URL of the running server.
    [[nodiscard]] std::string base_url() const;

    /// @brief returns all requests received by the server.
    [[nodiscard]] std::vector<ReceivedRequest> received_requests() const;

    /// @brief clears all recorded requests.
    void clear_requests();

private:
    struct Impl;
    std::unique_ptr<Impl> impl;
};

/// @brief how a HangupServer ends a connection after it reads a request.
enum class Hangup {
    /// @brief closes the connection, so the client gets an empty reply.
    CLOSE,
    /// @brief resets the connection.
    RESET,
};

/// @brief the exact bytes of a response, such as a status line that httplib cannot
/// send.
struct RawResponse {
    /// @brief status line, headers, and body. Empty ends the connection instead.
    std::string bytes;
    /// @brief delay before the bytes are sent, or before the connection ends.
    x::telem::TimeSpan delay;
    /// @brief when true, the connection ends after the bytes.
    bool hangs_up = false;
};

/// @brief a keep-alive response with no body, for HangupConfig::answers.
inline const RawResponse OK_ANSWER{
    .bytes = "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n",
};

/// @brief what a HangupServer does before it hangs up, and its TLS settings.
struct HangupConfig {
    /// @brief the responses to the first requests. The connection stays open after each
    /// one that is not empty, so stop the client before the server.
    std::vector<RawResponse> answers;
    /// @brief the raw bytes sent for each later request before the hangup, such as a
    /// part of a response. Empty sends nothing.
    std::string cut_answer;
    /// @brief path to the TLS certificate. Empty serves plain HTTP.
    std::string cert_path;
    /// @brief path to the TLS private key.
    std::string key_path;
    /// @brief when true, each TLS connection ends with a TLS close. Otherwise it just
    /// ends, as when a device loses power.
    bool tls_close = false;
    /// @brief when true, each connection starts with a CONNECT request, as if the
    /// server were its own HTTP proxy. The server answers it and does not count it.
    bool tunnel = false;
    /// @brief when true, a connection answers one request, and hangs up on the next one
    /// without counting it, like a device that closes after each response but whose
    /// close reaches the client too late.
    bool single_use = false;
};

/// @brief a server that reads each request and then ends the connection with no
/// response or a part of one, like a device that reboots.
class HangupServer {
public:
    explicit HangupServer(Hangup hangup, HangupConfig config = {});
    ~HangupServer();

    HangupServer(const HangupServer &) = delete;
    HangupServer &operator=(const HangupServer &) = delete;

    /// @brief starts the server in a background thread.
    x::errors::Error start();

    /// @brief stops the server and joins the background thread.
    void stop();

    /// @brief returns the base URL of the running server.
    [[nodiscard]] std::string base_url() const;

    /// @brief returns the number of requests that the server read in full.
    [[nodiscard]] std::size_t requests() const;

private:
    struct Impl;
    std::unique_ptr<Impl> impl;
};
}
