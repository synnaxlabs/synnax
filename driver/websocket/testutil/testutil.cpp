// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <cctype>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <future>
#include <istream>
#include <stdexcept>
#include <string>
#include <string_view>
#include <system_error>
#include <vector>

#include "asio/buffer.hpp"
#include "asio/error.hpp"
#include "asio/ip/address.hpp"
#include "asio/read.hpp"
#include "asio/read_until.hpp"
#include "asio/streambuf.hpp"
#include "asio/write.hpp"

#include "driver/websocket/testutil/testutil.h"

namespace driver::websocket::testutil {
namespace {
const std::string LOOPBACK = "127.0.0.1";

/// @returns s in lower case.
std::string lower(std::string s) {
    for (auto &c: s)
        c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
    return s;
}
}

Server::Server(const bool secure): secure(secure) {
    if (!secure) {
        this->svr = std::make_unique<httplib::Server>();
        return;
    }
    this->svr = std::make_unique<httplib::SSLServer>(httplib::SSLServer::PemMemory{
        .cert_pem = CERTIFICATE.data(),
        .cert_pem_len = CERTIFICATE.size(),
        .key_pem = KEY.data(),
        .key_pem_len = KEY.size(),
        .client_ca_pem = nullptr,
        .client_ca_pem_len = 0,
        .private_key_password = nullptr,
    });
}

Server::~Server() {
    this->stop();
}

void Server::start() {
    this->listen_port = this->svr->bind_to_any_port(LOOPBACK);
    this->thread = std::thread([this] { this->svr->listen_after_bind(); });
    this->svr->wait_until_ready();
}

void Server::stop() {
    this->svr->stop();
    if (this->thread.joinable()) this->thread.join();
}

std::string Server::url(const std::string &path) const {
    return (this->secure ? "wss://" : "ws://") + LOOPBACK + ":" +
           std::to_string(this->listen_port) + path;
}

RawServer::RawServer():
    acceptor(this->ctx, asio::ip::tcp::endpoint(asio::ip::make_address(LOOPBACK), 0)) {}

std::string RawServer::url(const std::string &path) const {
    return "ws://" + LOOPBACK + ":" +
           std::to_string(this->acceptor.local_endpoint().port()) + path;
}

void RawServer::wait(
    const std::function<void(std::function<void(asio::error_code)>)> &start,
    const std::string &what
) {
    asio::error_code result = asio::error::would_block;
    this->ctx.restart();
    start([&result](const asio::error_code ec) { result = ec; });
    this->ctx.run_for(TIMEOUT);
    if (result == asio::error::would_block) {
        // Cancels the operation, whose handler must run before result goes out of
        // scope.
        this->acceptor.cancel();
        this->peer.close();
        this->ctx.restart();
        this->ctx.run();
        throw std::runtime_error(
            "timed out after " + std::to_string(TIMEOUT.count()) + " s waiting for " +
            what
        );
    }
    if (result) throw std::system_error(result, what);
}

std::future<void> RawServer::accept() {
    std::promise<void> waiting;
    auto ready = waiting.get_future();
    auto done = std::async(std::launch::async, [this, &waiting] {
        if (this->peer.is_open()) this->peer.close();
        waiting.set_value();
        this->answer();
    });
    ready.wait();
    return done;
}

void RawServer::answer() {
    this->wait(
        [this](const auto &done) { this->acceptor.async_accept(this->peer, done); },
        "a connection"
    );
    asio::streambuf buf;
    this->wait(
        [this, &buf](const auto &done) {
            asio::async_read_until(
                this->peer,
                buf,
                "\r\n\r\n",
                [done](const asio::error_code ec, std::size_t) { done(ec); }
            );
        },
        "the upgrade request"
    );
    std::istream in(&buf);
    std::string line;
    std::string key;
    const std::string header = "sec-websocket-key:";
    while (std::getline(in, line)) {
        if (!lower(line).starts_with(header)) continue;
        key = line.substr(header.size());
        const auto first = key.find_first_not_of(' ');
        const auto last = key.find_last_not_of(" \r");
        key = key.substr(first, last - first + 1);
    }
    const auto response = "HTTP/1.1 101 Switching Protocols\r\n"
                          "Upgrade: websocket\r\n"
                          "Connection: Upgrade\r\n"
                          "Sec-WebSocket-Accept: " +
                          httplib::detail::websocket_accept_key(key) + "\r\n\r\n";
    asio::write(this->peer, asio::buffer(response));
}

void RawServer::send(
    const std::uint8_t opcode,
    const bool fin,
    const std::string_view payload
) {
    std::vector<std::uint8_t> frame;
    frame.push_back(static_cast<std::uint8_t>((fin ? 0x80 : 0x00) | opcode));
    const auto size = payload.size();
    if (size < 126)
        frame.push_back(static_cast<std::uint8_t>(size));
    else if (size <= 0xFFFF) {
        frame.push_back(126);
        frame.push_back(static_cast<std::uint8_t>(size >> 8));
        frame.push_back(static_cast<std::uint8_t>(size));
    } else {
        frame.push_back(127);
        for (int shift = 56; shift >= 0; shift -= 8)
            frame.push_back(static_cast<std::uint8_t>(size >> shift));
    }
    frame.insert(frame.end(), payload.begin(), payload.end());
    asio::write(this->peer, asio::buffer(frame));
}

void RawServer::read_exactly(const asio::mutable_buffer buf) {
    this->wait(
        [this, buf](const auto &done) {
            asio::async_read(
                this->peer,
                buf,
                [done](const asio::error_code ec, std::size_t) { done(ec); }
            );
        },
        "a frame"
    );
}

RawServer::Frame RawServer::read() {
    std::array<std::uint8_t, 2> head{};
    this->read_exactly(asio::buffer(head));
    Frame f{
        .opcode = static_cast<std::uint8_t>(head[0] & 0x0F),
        .fin = (head[0] & 0x80) != 0,
    };
    std::uint64_t size = head[1] & 0x7F;
    if (size >= 126) {
        std::vector<std::uint8_t> ext(size == 126 ? 2 : 8);
        this->read_exactly(asio::buffer(ext));
        size = 0;
        for (const auto b: ext)
            size = (size << 8) | b;
    }
    std::array<std::uint8_t, 4> mask{};
    if ((head[1] & 0x80) != 0) this->read_exactly(asio::buffer(mask));
    f.payload.resize(size);
    this->read_exactly(asio::buffer(f.payload));
    for (std::size_t i = 0; i < f.payload.size(); i++)
        f.payload[i] = static_cast<char>(f.payload[i] ^ mask[i % 4]);
    return f;
}
}
