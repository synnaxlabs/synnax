// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <mutex>
#include <stdexcept>
#include <string>
#include <thread>
#include <vector>

#include "gtest/gtest.h"
#include <arpa/inet.h>
#include <netinet/in.h>
#include <poll.h>
#include <sys/socket.h>
#include <unistd.h>

#include "freighter/cpp/freighter.h"
#include "freighter/cpp/grpc/grpc.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/url/url.h"

namespace freighter::grpc {
using namespace std::chrono_literals;

/// @brief closes each connection as soon as it opens, and records when it opened.
class Refuser {
    int listener = -1;
    std::atomic<bool> closing = false;
    std::mutex mu;
    std::vector<std::chrono::steady_clock::time_point> dials;
    std::thread loop;

    void run() {
        pollfd listening{this->listener, POLLIN, 0};
        while (!this->closing) {
            if (poll(&listening, 1, 50) <= 0) continue;
            const int client = accept(this->listener, nullptr, nullptr);
            if (client < 0) continue;
            {
                std::lock_guard lock(this->mu);
                this->dials.push_back(std::chrono::steady_clock::now());
            }
            close(client);
        }
    }

public:
    std::string target;

    Refuser(): listener(socket(AF_INET, SOCK_STREAM, 0)) {
        sockaddr_in addr{};
        addr.sin_family = AF_INET;
        addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        socklen_t len = sizeof(addr);
        if (bind(this->listener, reinterpret_cast<sockaddr *>(&addr), len) != 0 ||
            getsockname(this->listener, reinterpret_cast<sockaddr *>(&addr), &len) !=
                0 ||
            listen(this->listener, 8) != 0)
            throw std::runtime_error("failed to open the listener");
        this->target = "127.0.0.1:" + std::to_string(ntohs(addr.sin_port));
        this->loop = std::thread([this] { this->run(); });
    }

    ~Refuser() {
        this->closing = true;
        this->loop.join();
        close(this->listener);
    }

    Refuser(const Refuser &) = delete;
    Refuser &operator=(const Refuser &) = delete;

    /// @brief returns the number of connections so far.
    std::size_t count() {
        std::lock_guard lock(this->mu);
        return this->dials.size();
    }

    /// @brief returns the time between connection i and the one after it.
    std::chrono::steady_clock::duration gap(const std::size_t i) {
        std::lock_guard lock(this->mu);
        return this->dials.at(i + 1) - this->dials.at(i);
    }
};

/// @brief it should not wait longer between its tries to connect as an outage goes on.
TEST(Reconnect, KeepsTryingAtTheSamePace) {
    Refuser refuser;
    Pool pool;
    const auto channel = ASSERT_NIL_P(pool.get_channel(x::url::URL(refuser.target)));
    channel->GetState(true);
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(refuser.count(), 5, 60s, 10ms);
    // The least of two gaps, so one late thread does not fail the spec.
    EXPECT_LT(std::min(refuser.gap(2), refuser.gap(3)), 2s);
}
}
