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
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <deque>
#include <memory>
#include <mutex>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/frame.h"
#include "driver/can/port.h"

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

/// @returns a classic data frame with id and data that arrived at time.
inline Frame data_frame(
    const std::uint32_t id,
    const std::vector<std::uint8_t> &data,
    const x::telem::Timestamp time = x::telem::Timestamp(0),
    const bool extended = false
) {
    Frame f;
    f.id = id;
    f.extended = extended;
    f.length = static_cast<std::uint8_t>(data.size());
    std::ranges::copy(data, f.data.begin());
    f.time = time;
    return f;
}

/// @brief Backend is a CAN backend that a spec drives. Each open gives a port onto one
/// shared bus: a read gives the next arrival that the spec pushed, whatever the filters
/// of the port, and a write keeps its frame and queues it for a read. It is safe for
/// concurrent use.
class Backend final : public can::Backend {
public:
    /// @brief Arrival is what one read of a port gives.
    struct Arrival {
        std::vector<Frame> frames;
        std::size_t dropped = 0;
        /// @brief err is the error of the read, after its frames.
        x::errors::Error err;
    };

private:
    struct State {
        std::mutex mu;
        std::condition_variable cv;
        std::deque<Arrival> pending;
        std::vector<Frame> sent;
        std::vector<std::vector<Filter>> filters;
        std::vector<synnax::can::bus::Bus> buses;
        std::size_t opens = 0;
        std::size_t closes = 0;
        /// @brief err fails each open while it is set.
        x::errors::Error err;
    };

    class FakePort final : public Port {
        std::shared_ptr<State> state;

    public:
        explicit FakePort(std::shared_ptr<State> state): state(std::move(state)) {}

        x::errors::Error read(Batch &batch, const x::telem::TimeSpan timeout) override {
            batch.frames.clear();
            batch.dropped = 0;
            std::unique_lock lock(this->state->mu);
            if (!this->state->cv.wait_for(lock, timeout.chrono(), [this] {
                    return !this->state->pending.empty();
                }))
                return x::errors::NIL;
            auto a = std::move(this->state->pending.front());
            this->state->pending.pop_front();
            batch.frames = std::move(a.frames);
            batch.dropped = a.dropped;
            return a.err;
        }

        x::errors::Error write(const Frame &frame, x::telem::TimeSpan) override {
            {
                const std::lock_guard lock(this->state->mu);
                this->state->sent.push_back(frame);
                this->state->pending.push_back({.frames = {frame}});
            }
            this->state->cv.notify_all();
            return x::errors::NIL;
        }

        x::errors::Error set_filters(const std::vector<Filter> &filters) override {
            const std::lock_guard lock(this->state->mu);
            this->state->filters.push_back(filters);
            return x::errors::NIL;
        }

        void close() override {
            const std::lock_guard lock(this->state->mu);
            this->state->closes++;
        }
    };

    std::shared_ptr<State> state = std::make_shared<State>();

public:
    /// @brief queues a for a read.
    void push(Arrival a) const {
        {
            const std::lock_guard lock(this->state->mu);
            this->state->pending.push_back(std::move(a));
        }
        this->state->cv.notify_all();
    }

    /// @brief queues frames for one read.
    void push(std::vector<Frame> frames) const {
        this->push(Arrival{.frames = std::move(frames)});
    }

    /// @brief makes each later open fail with err, or succeed when err is NIL.
    void fail(const x::errors::Error &err) const {
        const std::lock_guard lock(this->state->mu);
        this->state->err = err;
    }

    /// @returns the frames of each write, in order.
    [[nodiscard]] std::vector<Frame> sent() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->sent;
    }

    /// @returns the filters of each set_filters, in order.
    [[nodiscard]] std::vector<std::vector<Filter>> filters() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->filters;
    }

    /// @returns the filters that the last set_filters set, or none before the first.
    [[nodiscard]] std::vector<Filter> current_filters() const {
        const std::lock_guard lock(this->state->mu);
        if (this->state->filters.empty()) return {};
        return this->state->filters.back();
    }

    /// @returns the bus of each open, in order.
    [[nodiscard]] std::vector<synnax::can::bus::Bus> buses() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->buses;
    }

    /// @returns the number of opens that gave a port.
    [[nodiscard]] std::size_t opens() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->opens;
    }

    /// @returns the number of ports that closed.
    [[nodiscard]] std::size_t closes() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->closes;
    }

    std::pair<std::unique_ptr<Port>, x::errors::Error>
    open(const synnax::can::bus::Bus &bus) override {
        const std::lock_guard lock(this->state->mu);
        this->state->buses.push_back(bus);
        if (this->state->err) return {nullptr, this->state->err};
        this->state->opens++;
        return {std::make_unique<FakePort>(this->state), x::errors::NIL};
    }
};
}
