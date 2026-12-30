// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <cstring>
#include <memory>
#include <stdexcept>
#include <string>
#include <string_view>
#include <thread>

#include "gtest/gtest.h"
#include <arpa/inet.h>
#include <netinet/in.h>
#include <sys/socket.h>
#include <unistd.h>

#include "freighter/cpp/freighter.h"
#include "freighter/cpp/grpc/grpc.h"
#include "freighter/cpp/grpc/testutil/freighter/cpp/grpc/testutil/service.grpc.pb.h"
#include "x/cpp/testutil/testutil.h"

namespace freighter::grpc {
using namespace std::chrono_literals;

/// @brief answers the first call of one connection with the start of a message of size
/// bytes, and sends no byte of the message itself.
class AnnouncingServer {
    static constexpr std::uint8_t DATA = 0, HEADERS = 1, SETTINGS = 4;

    int listener = -1;
    std::thread thread;

    static bool read(const int fd, char *data, const std::size_t n) {
        return recv(fd, data, n, MSG_WAITALL) == static_cast<ssize_t>(n);
    }

    static void write(
        const int fd,
        const std::uint8_t type,
        const std::uint8_t flags,
        const std::uint8_t stream,
        const std::string_view payload
    ) {
        std::string frame = {
            0,
            0,
            static_cast<char>(payload.size()),
            static_cast<char>(type),
            static_cast<char>(flags),
            0,
            0,
            0,
            static_cast<char>(stream)
        };
        frame += payload;
        send(fd, frame.data(), frame.size(), 0);
    }

    void run(const std::uint32_t size) const {
        const int fd = accept(this->listener, nullptr, nullptr);
        if (fd < 0) return;
        write(fd, SETTINGS, 0, 0, "");
        // The preface that a client sends before its first frame.
        char preface[24];
        std::uint8_t head[9];
        if (read(fd, preface, sizeof(preface)))
            while (read(fd, reinterpret_cast<char *>(head), sizeof(head))) {
                std::string payload((head[0] << 16) | (head[1] << 8) | head[2], '\0');
                if (!payload.empty() && !read(fd, payload.data(), payload.size()))
                    break;
                if (head[3] != HEADERS) continue;
                // Status 200, then the content type, in the HPACK static table.
                write(
                    fd,
                    HEADERS,
                    4,
                    head[8],
                    "\x88\x5f\x10"
                    "application/grpc"
                );
                std::string message(5, '\0');
                const std::uint32_t length = htonl(size);
                memcpy(message.data() + 1, &length, sizeof(length));
                write(fd, DATA, 0, head[8], message);
            }
        close(fd);
    }

public:
    std::string target;

    explicit AnnouncingServer(const std::uint32_t size):
        listener(socket(AF_INET, SOCK_STREAM, 0)) {
        sockaddr_in addr{};
        addr.sin_family = AF_INET;
        addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        socklen_t len = sizeof(addr);
        auto *sock = reinterpret_cast<sockaddr *>(&addr);
        if (bind(this->listener, sock, len) != 0 ||
            getsockname(this->listener, sock, &len) != 0 ||
            listen(this->listener, 1) != 0)
            throw std::runtime_error("failed to open the listener");
        this->target = "127.0.0.1:" + std::to_string(ntohs(addr.sin_port));
        this->thread = std::thread([this, size] { this->run(size); });
    }

    /// @brief waits for the client to close its connection.
    ~AnnouncingServer() {
        this->thread.join();
        close(this->listener);
    }

    AnnouncingServer(const AnnouncingServer &) = delete;
    AnnouncingServer &operator=(const AnnouncingServer &) = delete;
};

/// @returns the error of a unary call that gets a message of size bytes announced and
/// ends after timeout.
x::errors::Error
announce(const std::uint32_t size, const std::chrono::milliseconds timeout) {
    const AnnouncingServer server(size);
    const auto pool = std::make_shared<Pool>(
        ::grpc::InsecureChannelCredentials(),
        Keepalive{},
        timeout
    );
    UnaryClient<test::Message, test::Message, test::UnaryMessageService> client(
        pool,
        server.target
    );
    test::Message msg;
    return client.send("", msg).second;
}

/// @brief it should refuse a message over the limit from its announced length.
TEST(MessageLimit, RefusesAMessageOverTheLimit) {
    ASSERT_OCCURRED_AS(announce(MAX_RECEIVE_SIZE + 1, 20s), RESOURCE_EXHAUSTED);
}

/// @brief it should wait for the bytes of a message at the limit.
TEST(MessageLimit, TakesAMessageAtTheLimit) {
    ASSERT_OCCURRED_AS(announce(MAX_RECEIVE_SIZE, 1s), TIMEOUT);
}
}
