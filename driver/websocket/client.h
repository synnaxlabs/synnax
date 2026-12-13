// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <array>
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <memory>
#include <mutex>
#include <span>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/curl/curl.h"
#include "driver/transport/transport.h"

namespace driver::websocket {
/// @brief Config is how a Client connects, with the secrets of its login and its TLS
/// key read.
struct Config {
    /// @brief url is the ws:// or wss:// URL to connect to, with its query.
    std::string url;
    /// @brief address is url without its query, which errors name, so that they never
    /// show a key that the query carries.
    std::string address;
    /// @brief headers holds each header of the upgrade request as "Name: value".
    std::vector<std::string> headers;
    /// @brief tls is the TLS settings of a wss:// URL.
    curl::TLSConfig tls;
    /// @brief max_message_size is the largest message in bytes that the client reads,
    /// and the most bytes of messages that it holds before the reads take them.
    std::size_t max_message_size = 0;
    /// @brief connect_timeout bounds the connect and the upgrade together. The wait
    /// for the upgrade response can run up to a second past it.
    x::telem::TimeSpan connect_timeout;
    /// @brief ping_interval is the time between the pings that the client sends.
    x::telem::TimeSpan ping_interval;
    /// @brief pong_timeout is how long after a ping the client waits for a pong
    /// before it fails the connection.
    x::telem::TimeSpan pong_timeout;

    /// @returns every setting, so that two configs compare equal only when they
    /// connect the same way. It holds the secrets, so it is for comparison in memory
    /// and never for a log, a status, or the Core.
    [[nodiscard]] x::json::json to_json() const;
};

/// @brief Client is a WebSocket connection to a device. Each read returns one whole
/// message, and each write sends one. An I/O thread receives the messages into a
/// queue, answers each ping of the server, and pings the server, so the connection
/// stays up between reads. A failed connection stays closed, and each later read or
/// write returns the error that closed it, after the reads take the messages that
/// arrived before it. It is safe for one reader and one writer at a time.
class Client final : public transport::Transport {
    /// @brief Message is a whole message that the I/O thread received.
    struct Message {
        std::vector<std::uint8_t> data;
        x::telem::Timestamp time;
    };

    Config cfg;
    CURL *handle = nullptr;
    curl_slist *headers = nullptr;
    curl_socket_t socket = CURL_SOCKET_BAD;
    /// @brief recv_waiter waits for the socket to read on the I/O thread, and wakes
    /// when the client closes or fails.
    CURLM *recv_waiter = nullptr;
    /// @brief send_waiter waits for the socket to write, by whoever holds curl_mu.
    CURLM *send_waiter = nullptr;
    /// @brief detail holds the message of the last curl call that failed.
    std::array<char, CURL_ERROR_SIZE> detail{};

    /// @brief curl_mu is held for each call on handle, and for the whole of each
    /// message that the client sends, since curl holds a partly sent frame.
    std::mutex curl_mu;

    /// @brief mu guards the fields below.
    std::mutex mu;
    std::condition_variable cv;
    std::deque<Message> queue;
    /// @brief queued is the number of bytes in queue.
    std::size_t queued = 0;
    /// @brief dropped is the number of messages dropped since the last read.
    std::size_t dropped = 0;
    /// @brief failure is the error that closed the connection.
    x::errors::Error failure;
    bool stopping = false;

    /// @brief current is the message that the last read returned.
    std::vector<std::uint8_t> current;
    std::thread io;

    explicit Client(Config cfg);

    /// @brief closes the connection with err, unless it failed already.
    /// @returns the error that closed the connection.
    x::errors::Error fail(const x::errors::Error &err);

    /// @returns the error that closed the connection, or nil.
    x::errors::Error failed();

    /// @returns an error of the failed curl call that returned code, whose message is
    /// context followed by what went wrong. The caller holds curl_mu.
    x::errors::Error translate(CURLcode code, const std::string &context);

    /// @brief sends data as one frame with flags, waiting for the socket until
    /// deadline. The caller holds curl_mu.
    /// @returns UNREACHABLE_ERROR when the send fails or the deadline passes first.
    x::errors::Error send(
        std::span<const std::uint8_t> data,
        unsigned int flags,
        std::chrono::steady_clock::time_point deadline
    );

    /// @brief puts msg at the back of the queue, dropping the oldest messages that
    /// do not fit beside it.
    void push(Message msg);

    /// @brief receives messages, answers pings, and pings the server until the
    /// connection closes or fails.
    void receive();

public:
    /// @brief connects to cfg.url and upgrades the connection to WebSocket.
    /// @returns CONFIG_ERROR when the URL or the TLS settings are invalid, and
    /// UNREACHABLE_ERROR when the server cannot be reached, refuses the upgrade, or
    /// cfg.connect_timeout elapses first.
    static std::pair<std::unique_ptr<Client>, x::errors::Error>
    connect(const Config &cfg);

    ~Client() override;
    Client(const Client &) = delete;
    Client &operator=(const Client &) = delete;
    Client(Client &&) = delete;
    Client &operator=(Client &&) = delete;

    /// @brief returns the next whole message, or an empty chunk when timeout elapses
    /// first. The chunk counts the messages dropped since the last read.
    std::pair<transport::Chunk, x::errors::Error>
    read(x::telem::TimeSpan timeout) override;

    /// @brief sends data as one message, in a text frame or a binary frame by kind.
    /// @returns UNREACHABLE_ERROR, and fails the connection, when the send fails or
    /// timeout elapses first.
    x::errors::Error write(
        std::span<const std::uint8_t> data,
        transport::FrameKind kind,
        x::telem::TimeSpan timeout
    ) override;
};
}
