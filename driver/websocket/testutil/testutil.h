// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <future>
#include <memory>
#include <string>
#include <string_view>
#include <thread>

#include "asio/io_context.hpp"
#include "asio/ip/tcp.hpp"

// Disable GCC 13 false positive warning in <regex> header (included by httplib.h)
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wmaybe-uninitialized"
#endif
#include "httplib.h"
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic pop
#endif

namespace driver::websocket::testutil {
/// @brief CERTIFICATE is a self-signed certificate for localhost and 127.0.0.1, which
/// also serves as the certificate authority that trusts it.
inline const std::string CERTIFICATE = R"(-----BEGIN CERTIFICATE-----
MIIBejCCASCgAwIBAgIUWdqVkx6T1TZlyVoWOWXT+PMqgHowCgYIKoZIzj0EAwIw
FDESMBAGA1UEAwwJbG9jYWxob3N0MCAXDTI2MTIxMjIwNTEzMFoYDzIxMjYxMTE4
MjA1MTMwWjAUMRIwEAYDVQQDDAlsb2NhbGhvc3QwWTATBgcqhkjOPQIBBggqhkjO
PQMBBwNCAARxgQr6Ju9bCJkgYdIA0sGyNshaDjzWUbdlOjoe5iYccLEWSQOYD/bJ
syZ7TasnAdfRVw+6hbBbBmjO6YpJODHMo04wTDAdBgNVHQ4EFgQUUwu7ilnIpjBQ
weKLL5IMlHPzsVowDwYDVR0TAQH/BAUwAwEB/zAaBgNVHREEEzARgglsb2NhbGhv
c3SHBH8AAAEwCgYIKoZIzj0EAwIDSAAwRQIhAIAC7Tekw8SgZlAj7CW2LHcb2ixC
HJQnL/EakUy454fHAiAzaykAOt64ZmUFzsnZFsVyuB8NxwdVl+JvKDOVWX6R8A==
-----END CERTIFICATE-----
)";

/// @brief KEY is the private key of CERTIFICATE.
inline const std::string KEY = R"(-----BEGIN PRIVATE KEY-----
MIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQgc5uGaNkeT1Nn/vPu
rTj740AlC4HNFE+++zkmh/RUv66hRANCAARxgQr6Ju9bCJkgYdIA0sGyNshaDjzW
UbdlOjoe5iYccLEWSQOYD/bJsyZ7TasnAdfRVw+6hbBbBmjO6YpJODHM
-----END PRIVATE KEY-----
)";

/// @brief Server is a cpp-httplib WebSocket server on the loopback interface that
/// plays the device. Register routes and settings on http() before start. Declare
/// any state a route captures before the server, so the server stops its handler
/// threads before that state is destroyed.
class Server {
    bool secure;
    std::unique_ptr<httplib::Server> svr;
    std::thread thread;
    int listen_port = 0;

public:
    /// @param secure whether the server takes wss:// connections with CERTIFICATE.
    explicit Server(bool secure = false);
    ~Server();
    Server(const Server &) = delete;
    Server &operator=(const Server &) = delete;
    Server(Server &&) = delete;
    Server &operator=(Server &&) = delete;

    /// @returns the server, to register routes and settings on.
    httplib::Server &http() { return *this->svr; }

    /// @brief listens on a free port of 127.0.0.1, and returns once it accepts.
    void start();

    /// @brief stops the server, which closes its connections.
    void stop();

    /// @returns the ws:// or wss:// URL of path on the server.
    [[nodiscard]] std::string url(const std::string &path = "/") const;

    /// @returns the port that the server listens on, once it starts.
    [[nodiscard]] std::uint16_t port() const {
        return static_cast<std::uint16_t>(this->listen_port);
    }
};

/// @brief RawServer is a WebSocket server on the loopback interface that reads and
/// writes single frames, for frames that cpp-httplib does not send, such as the
/// fragments of a message or a ping with a payload. Each accept and read fails after
/// TIMEOUT, so a client that never connects or never sends fails the test instead of
/// hanging it. It is not safe for concurrent use.
class RawServer {
    asio::io_context ctx;
    asio::ip::tcp::acceptor acceptor;
    asio::ip::tcp::socket peer{ctx};

    /// @brief runs the asynchronous operation that start begins until it completes.
    /// @throws std::runtime_error naming what when TIMEOUT elapses first, and
    /// std::system_error when the operation fails.
    void wait(
        const std::function<void(std::function<void(asio::error_code)>)> &start,
        const std::string &what
    );

    /// @brief accepts the next connection and answers its upgrade request.
    void answer();

    /// @brief fills buf from the client.
    void read_exactly(asio::mutable_buffer buf);

public:
    /// @brief TIMEOUT bounds each accept and read. Only a hang reaches it.
    static constexpr std::chrono::seconds TIMEOUT{30};

    /// @brief Frame is one frame that the server read.
    struct Frame {
        std::uint8_t opcode = 0;
        bool fin = false;
        std::string payload;
    };

    RawServer();

    /// @returns the ws:// URL of path on the server.
    [[nodiscard]] std::string url(const std::string &path = "/") const;

    /// @brief starts to accept the next connection and answer its upgrade request, on
    /// a thread that waits for the client as soon as accept returns.
    /// @returns a future that holds the error of the accept, and whose destructor
    /// waits for it.
    [[nodiscard]] std::future<void> accept();

    /// @brief sends payload in one unmasked frame of opcode, the last of its message
    /// when fin.
    void send(std::uint8_t opcode, bool fin, std::string_view payload);

    /// @returns the next frame from the client, unmasked.
    /// @throws std::runtime_error when TIMEOUT elapses first.
    Frame read();
};
}
