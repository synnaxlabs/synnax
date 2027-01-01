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
#include <array>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <deque>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/frame.h"
#include "driver/can/port.h"
#include "driver/can/status.h"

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

/// @returns n bytes that differ from their neighbors.
inline std::vector<std::uint8_t> bytes(const std::size_t n) {
    std::vector<std::uint8_t> out(n);
    for (std::size_t i = 0; i < n; i++)
        out[i] = static_cast<std::uint8_t>(i * 7 + 1);
    return out;
}

/// @brief ALL is the J1939 address of every node.
constexpr std::uint8_t ALL = 0xFF;

/// @returns the J1939 connection management frame from source to destination that holds
/// head and the group pgn.
inline Frame control(
    const std::uint8_t source,
    const std::uint8_t destination,
    const std::array<std::uint8_t, 5> &head,
    const std::uint32_t pgn
) {
    std::vector<std::uint8_t> data(head.begin(), head.end());
    for (const auto shift: {0U, 8U, 16U})
        data.push_back(static_cast<std::uint8_t>(pgn >> shift));
    const std::uint32_t id = 0x1CEC0000U | std::uint32_t{destination} << 8 | source;
    return data_frame(id, data, x::telem::Timestamp(0), true);
}

/// @returns the frames that start a J1939 transfer of data in the group pgn and carry
/// it, from source to destination: a broadcast when destination is ALL, and else the
/// sender's half of a connection.
inline std::vector<Frame> transfer(
    const std::uint8_t source,
    const std::uint8_t destination,
    const std::uint32_t pgn,
    const std::vector<std::uint8_t> &data
) {
    const auto packets = static_cast<std::uint8_t>((data.size() + 6) / 7);
    const std::uint8_t action = destination == ALL ? 32 : 16;
    std::vector frames{control(
        source,
        destination,
        {action,
         static_cast<std::uint8_t>(data.size()),
         static_cast<std::uint8_t>(data.size() >> 8),
         packets,
         0xFF},
        pgn
    )};
    const std::uint32_t id = 0x1CEB0000U | std::uint32_t{destination} << 8 | source;
    for (std::size_t i = 0; i < packets; i++) {
        std::vector<std::uint8_t> part(8, 0xFF);
        part[0] = static_cast<std::uint8_t>(i + 1);
        const auto n = std::min<std::size_t>(7, data.size() - i * 7);
        std::copy_n(
            data.begin() + static_cast<std::ptrdiff_t>(i * 7),
            n,
            part.begin() + 1
        );
        frames.push_back(data_frame(id, part, x::telem::Timestamp(0), true));
    }
    return frames;
}

/// @returns the frames of the NMEA 2000 fast packet of data with the identifier id and
/// the sequence number sequence.
inline std::vector<Frame> fast_packet(
    const std::uint32_t id,
    const std::uint8_t sequence,
    const std::vector<std::uint8_t> &data
) {
    std::vector<Frame> frames;
    std::size_t at = 0;
    for (std::uint8_t number = 0; number == 0 || at < data.size(); number++) {
        std::vector part{static_cast<std::uint8_t>(sequence << 5 | number)};
        if (number == 0) part.push_back(static_cast<std::uint8_t>(data.size()));
        while (part.size() < 8)
            part.push_back(at < data.size() ? data[at++] : 0xFF);
        frames.push_back(data_frame(id, part, x::telem::Timestamp(0), true));
    }
    return frames;
}

/// @brief NO_REPORT drops the statuses of a session.
inline const Report NO_REPORT = [](const synnax::can::bus::Status &) {};

/// @brief Backend is a CAN backend that a spec drives. Each open gives a port onto one
/// shared bus: a read gives the next arrival that the spec pushed, whatever the filters
/// of the port, and a write keeps its frame and queues it for a read. A restart puts a
/// controller that is bus-off back on the bus. It is safe for concurrent use.
class Backend final : public can::Backend {
public:
    /// @brief Arrival is what one read of a port gives.
    struct Arrival {
        std::vector<Frame> frames;
        std::size_t dropped = 0;
        std::size_t overruns = 0;
        std::size_t error_frames = 0;
        /// @brief health is the health of the port from this read on, or nothing to
        /// keep its health.
        std::optional<Health> health;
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
        std::size_t restarts = 0;
        Health health;
        std::function<void()> on_close;
        std::function<void()> on_list;
        std::function<void()> on_verify;
        /// @brief err fails each open while it is set.
        x::errors::Error err;
        /// @brief verify_err is what each verify gives.
        x::errors::Error verify_err;
        /// @brief restart_err fails each restart while it is set.
        x::errors::Error restart_err;
        /// @brief listing is what each list gives.
        Listing listing;
        /// @brief write_err fails each write while it is set.
        x::errors::Error write_err;
    };

    class FakePort final : public Port {
        std::shared_ptr<State> state;

    public:
        explicit FakePort(std::shared_ptr<State> state): state(std::move(state)) {}

        x::errors::Error read(Batch &batch, const x::telem::TimeSpan timeout) override {
            std::unique_lock lock(this->state->mu);
            Arrival a;
            if (this->state->cv.wait_for(lock, timeout.chrono(), [this] {
                    return !this->state->pending.empty();
                })) {
                a = std::move(this->state->pending.front());
                this->state->pending.pop_front();
            }
            if (a.health.has_value()) this->state->health = *a.health;
            batch = {
                .frames = std::move(a.frames),
                .dropped = a.dropped,
                .overruns = a.overruns,
                .error_frames = a.error_frames,
                .health = this->state->health,
            };
            return a.err;
        }

        x::errors::Error restart() override {
            const std::lock_guard lock(this->state->mu);
            this->state->restarts++;
            if (!this->state->restart_err) this->state->health = {};
            return this->state->restart_err;
        }

        x::errors::Error write(const Frame &frame, x::telem::TimeSpan) override {
            {
                const std::lock_guard lock(this->state->mu);
                if (this->state->write_err) return this->state->write_err;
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
            std::function<void()> on_close;
            {
                const std::lock_guard lock(this->state->mu);
                this->state->closes++;
                on_close = this->state->on_close;
            }
            if (on_close) on_close();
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

    /// @brief makes each later verify give err.
    void fail_verify(const x::errors::Error &err) const {
        const std::lock_guard lock(this->state->mu);
        this->state->verify_err = err;
    }

    /// @brief makes each later restart fail with err, or put the controller back on
    /// the bus when err is NIL, as at first.
    void fail_restarts(const x::errors::Error &err) const {
        const std::lock_guard lock(this->state->mu);
        this->state->restart_err = err;
    }

    /// @brief makes each later list give listing.
    void set_listing(Listing listing) const {
        const std::lock_guard lock(this->state->mu);
        this->state->listing = std::move(listing);
    }

    /// @brief makes each later write fail with err, or succeed when err is NIL.
    void fail_writes(const x::errors::Error &err) const {
        const std::lock_guard lock(this->state->mu);
        this->state->write_err = err;
    }

    /// @brief calls fn at each later close of a port, before the close returns.
    void on_close(std::function<void()> fn) const {
        const std::lock_guard lock(this->state->mu);
        this->state->on_close = std::move(fn);
    }

    /// @brief calls fn at each later list, before the list returns.
    void on_list(std::function<void()> fn) const {
        const std::lock_guard lock(this->state->mu);
        this->state->on_list = std::move(fn);
    }

    /// @brief calls fn at each later verify, before the verify returns.
    void on_verify(std::function<void()> fn) const {
        const std::lock_guard lock(this->state->mu);
        this->state->on_verify = std::move(fn);
    }

    /// @returns the number of restarts, failed ones included.
    [[nodiscard]] std::size_t restarts() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->restarts;
    }

    /// @returns the frames of each write that did not fail, in order.
    [[nodiscard]] std::vector<Frame> sent() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->sent;
    }

    /// @returns the filters of each open that gave a port and each set_filters, in
    /// order.
    [[nodiscard]] std::vector<std::vector<Filter>> filters() const {
        const std::lock_guard lock(this->state->mu);
        return this->state->filters;
    }

    /// @returns the filters that the last open or set_filters set, or none before the
    /// first.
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

    Listing list() override {
        std::function<void()> on_list;
        {
            const std::lock_guard lock(this->state->mu);
            on_list = this->state->on_list;
        }
        if (on_list) on_list();
        const std::lock_guard lock(this->state->mu);
        return this->state->listing;
    }

    x::errors::Error verify(const synnax::can::bus::Bus &) override {
        std::function<void()> on_verify;
        {
            const std::lock_guard lock(this->state->mu);
            on_verify = this->state->on_verify;
        }
        if (on_verify) on_verify();
        const std::lock_guard lock(this->state->mu);
        return this->state->verify_err;
    }

    std::pair<std::unique_ptr<Port>, x::errors::Error> open(
        const synnax::can::bus::Bus &bus,
        const std::vector<Filter> &filters
    ) override {
        const std::lock_guard lock(this->state->mu);
        this->state->buses.push_back(bus);
        if (this->state->err) return {nullptr, this->state->err};
        this->state->opens++;
        this->state->filters.push_back(filters);
        return {std::make_unique<FakePort>(this->state), x::errors::NIL};
    }
};
}
