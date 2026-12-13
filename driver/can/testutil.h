// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <cstring>
#include <deque>
#include <memory>
#include <mutex>
#include <span>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/can.h"
#include "driver/can/frame.h"
#include "driver/transport/transport.h"

namespace driver::can::testutil {
/// @returns the bytes of a data frame with id and data, in the layout of frame.h.
inline std::vector<std::uint8_t> frame(
    const std::uint32_t id,
    const std::vector<std::uint8_t> &data,
    const bool extended = false
) {
    std::vector<std::uint8_t> out(CLASSIC_SIZE, 0);
    const std::uint32_t word = extended ? id | EXTENDED_FLAG : id;
    std::memcpy(out.data(), &word, sizeof(word));
    out[LENGTH_OFFSET] = static_cast<std::uint8_t>(data.size());
    std::ranges::copy(data, out.begin() + DATA_OFFSET);
    return out;
}

/// @brief Socket is a CAN socket that a spec drives. A read gives the next arrival
/// that the spec pushed, and a write keeps its bytes. It is safe for concurrent use.
class Socket final : public transport::Transport {
public:
    /// @brief Arrival is what one read gives.
    struct Arrival {
        std::vector<std::uint8_t> data;
        x::telem::Timestamp time;
        std::size_t overruns = 0;
        /// @brief err is the error of the read, which then gives no bytes.
        x::errors::Error err;
    };

private:
    mutable std::mutex mu;
    std::condition_variable cv;
    std::deque<Arrival> pending;
    /// @brief last holds the bytes of the last read until the next one.
    Arrival last;
    std::vector<std::vector<std::uint8_t>> sent;

public:
    /// @brief queues a for a read.
    void push(Arrival a) {
        {
            const std::lock_guard lock(this->mu);
            this->pending.push_back(std::move(a));
        }
        this->cv.notify_all();
    }

    /// @returns the bytes of each write, in order.
    [[nodiscard]] std::vector<std::vector<std::uint8_t>> writes() const {
        const std::lock_guard lock(this->mu);
        return this->sent;
    }

    std::pair<transport::Chunk, x::errors::Error>
    read(const x::telem::TimeSpan timeout) override {
        std::unique_lock lock(this->mu);
        if (!this->cv.wait_for(lock, timeout.chrono(), [this] {
                return !this->pending.empty();
            }))
            return {{}, x::errors::NIL};
        this->last = std::move(this->pending.front());
        this->pending.pop_front();
        if (this->last.err) return {{}, this->last.err};
        return {
            transport::Chunk{
                .data = this->last.data,
                .time = this->last.time,
                .overruns = this->last.overruns,
            },
            x::errors::NIL,
        };
    }

    x::errors::Error write(
        const std::span<const std::uint8_t> data,
        transport::FrameKind,
        x::telem::TimeSpan
    ) override {
        const std::lock_guard lock(this->mu);
        this->sent.emplace_back(data.begin(), data.end());
        return x::errors::NIL;
    }
};

/// @brief Bus is a CAN bus that the Open of a spec opens. Each open gives a transport
/// onto one shared socket. It is safe for concurrent use.
class Bus {
    struct State {
        std::mutex mu;
        std::vector<std::vector<Filter>> opens;
        std::vector<synnax::can::bus::Bus> buses;
        x::errors::Error err;
    };
    /// @brief Handle is a transport onto the socket of the bus.
    class Handle final : public transport::Transport {
        std::shared_ptr<Socket> socket;

    public:
        explicit Handle(std::shared_ptr<Socket> socket): socket(std::move(socket)) {}

        std::pair<transport::Chunk, x::errors::Error>
        read(const x::telem::TimeSpan timeout) override {
            return this->socket->read(timeout);
        }

        x::errors::Error write(
            const std::span<const std::uint8_t> data,
            const transport::FrameKind kind,
            const x::telem::TimeSpan timeout
        ) override {
            return this->socket->write(data, kind, timeout);
        }
    };
    std::shared_ptr<State> state = std::make_shared<State>();

public:
    /// @brief socket is the socket that each open reaches.
    std::shared_ptr<Socket> socket = std::make_shared<Socket>();

    /// @returns an Open that records the bus and the filters of each open, and returns
    /// err when one is set.
    [[nodiscard]] Open open() const {
        return [state = this->state, socket = this->socket](
                   const synnax::can::bus::Bus &bus,
                   const std::vector<Filter> &filters
               ) -> std::pair<std::unique_ptr<transport::Transport>, x::errors::Error> {
            const std::lock_guard lock(state->mu);
            state->opens.push_back(filters);
            state->buses.push_back(bus);
            if (state->err) return {nullptr, state->err};
            return {std::make_unique<Handle>(socket), x::errors::NIL};
        };
    }

    /// @brief makes each later open fail with err, or succeed when err is NIL.
    void fail(const x::errors::Error &err) const {
        const std::lock_guard lock(this->state->mu);
        this->state->err = err;
    }

    /// @returns the filters of each open, in order.
    [[nodiscard]] std::vector<std::vector<Filter>> opens() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->opens;
    }

    /// @returns the bus of each open, in order.
    [[nodiscard]] std::vector<synnax::can::bus::Bus> buses() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->buses;
    }
};
}
