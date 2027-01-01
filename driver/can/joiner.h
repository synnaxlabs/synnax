// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <bitset>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <list>
#include <memory>
#include <span>
#include <unordered_map>
#include <variant>
#include <vector>

#include "x/cpp/telem/telem.h"

#include "driver/can/frame.h"

namespace driver::can {
/// @brief MAX_TRANSFERS is the most transfers that a Joiner holds open.
constexpr std::size_t MAX_TRANSFERS = 1024;

/// @brief MAX_J1939_LENGTH is the largest message that the J1939-21 transport protocol
/// carries: 255 frames of 7 bytes.
constexpr std::size_t MAX_J1939_LENGTH = 1785;

/// @brief MAX_FAST_PACKET_LENGTH is the largest NMEA 2000 fast packet: 6 bytes in its
/// first frame, and 7 in each of 31 more.
constexpr std::size_t MAX_FAST_PACKET_LENGTH = 223;

/// @brief BROADCAST_TIMEOUT is the longest wait for the next frame of a J1939 broadcast
/// or of a fast packet, as T1 of J1939-21.
inline constexpr x::telem::TimeSpan BROADCAST_TIMEOUT = 750 * x::telem::MILLISECOND;

/// @brief CONNECTION_TIMEOUT is the longest wait for the next frame of a J1939
/// connection, from its sender or its receiver, as T2 and T3 of J1939-21.
inline constexpr x::telem::TimeSpan CONNECTION_TIMEOUT = 1250 * x::telem::MILLISECOND;

/// @brief Joined is a message that a transport protocol carried in its own frames.
struct Joined {
    /// @brief extended is true, since each transport protocol uses 29-bit identifiers.
    static constexpr bool extended = true;
    /// @brief id is the identifier of the message, not of the frames that carried it.
    /// The priority of a J1939 message is 0.
    std::uint32_t id = 0;
    /// @brief data is the payload of the message.
    std::shared_ptr<const std::vector<std::uint8_t>> data;
    /// @brief time is the time of the last frame of the message.
    x::telem::Timestamp time;

    /// @returns the payload, valid while the message is.
    [[nodiscard]] std::span<const std::uint8_t> payload() const { return *this->data; }

    bool operator==(const Joined &) const = default;
};

/// @brief Message is what a subscription reads.
using Message = std::variant<Frame, Joined>;

/// @brief Ended is a transfer that ended: the message that it carried, or a message
/// that did not arrive whole.
struct Ended {
    /// @brief at is the index of the frame that ended the transfer, or the number of
    /// frames for a transfer that timed out.
    std::size_t at = 0;
    Transport transport = Transport::J1939;
    /// @brief message has no data when the message was lost.
    Joined message;

    /// @returns true when the message did not arrive whole.
    [[nodiscard]] bool lost() const { return this->message.data == nullptr; }
};

/// @returns the filters that a port needs to read the frames of the messages that
/// selectors select, each once.
std::vector<Filter> port_filters(const std::vector<Selector> &selectors);

/// @brief Joiner joins the frames of J1939 transfers and NMEA 2000 fast packets into
/// messages. It only listens, so it also joins a transfer between two other nodes. It
/// holds one open transfer for each J1939 sender and destination, and for each sender,
/// group, and sequence number of fast packets. It opens a transfer only for a message
/// that a selector selects. It is not safe for concurrent use.
class Joiner {
    using Time = std::chrono::steady_clock::time_point;

    struct Transfer {
        std::uint64_t key = 0;
        Transport transport = Transport::J1939;
        std::uint32_t id = 0;
        /// @brief ordered is true when no frame is sent again, so a gap loses the
        /// message.
        bool ordered = true;
        /// @brief began is true after a frame that follows the start.
        bool began = false;
        /// @brief last is the number of the last frame.
        std::uint8_t last = 0;
        /// @brief got holds the number of each frame that arrived.
        std::bitset<256> got;
        /// @brief missing is the number of bytes that did not arrive yet.
        std::size_t missing = 0;
        std::vector<std::uint8_t> data;
        /// @brief active is when the last frame arrived.
        Time active;
    };

    using Transfers = std::list<Transfer>;

    /// @brief groups and packets are the filters of the J1939 and the fast packet
    /// selectors.
    std::vector<Filter> groups;
    std::vector<Filter> packets;
    /// @brief transfers holds the open transfers, the one that waits longest first.
    Transfers transfers;
    std::unordered_map<std::uint64_t, Transfers::iterator> by_key;
    /// @brief ended holds the transfers that the frames of the last join ended.
    std::vector<Ended> ended;

    /// @brief handles frame f at index at, a J1939 connection management frame.
    void control(const Frame &f, std::size_t at, Time now);
    /// @brief handles frame f at index at, a J1939 data transfer frame.
    void transfer(const Frame &f, std::size_t at, Time now);
    /// @brief handles frame f at index at, a frame of a fast packet.
    void packet(const Frame &f, std::size_t at, Time now);

    /// @returns the open transfer with key, or the end of transfers.
    Transfers::iterator find(std::uint64_t key);
    /// @brief ends the open transfer that t replaces, and opens t. When the joiner is
    /// full, it loses the transfer that waits longest.
    Transfers::iterator open(Transfer t, std::size_t at, Time now);
    /// @brief ends the open transfer with the key of a start that announces size bytes
    /// of message id. The message is lost, unless the start repeats the open one.
    void replace(std::uint64_t key, std::uint32_t id, std::size_t size, std::size_t at);
    /// @brief puts bytes, the data of frame number of t, at offset of the message, and
    /// ends t when the message is whole.
    void place(
        Transfers::iterator t,
        const Frame &f,
        std::uint8_t number,
        std::size_t offset,
        std::span<const std::uint8_t> bytes,
        std::size_t at,
        Time now
    );
    /// @brief moves t behind the transfers that wait longer.
    void touch(Transfers::iterator t, Time now);
    /// @brief ends t with its message lost.
    void lose(Transfers::iterator t, std::size_t at);
    void erase(Transfers::iterator t);

public:
    /// @brief joins the messages that selectors select from now on. With no selector of
    /// a J1939 or a fast packet message, it drops the open transfers.
    void select(const std::vector<Selector> &selectors);

    /// @returns true when no selector needs a join.
    [[nodiscard]] bool idle() const {
        return this->groups.empty() && this->packets.empty();
    }

    /// @brief adds frames, the batch that one read of a port gave at now. It then loses
    /// the transfers that waited too long, unless the batch is full, since the port may
    /// then hold their next frames.
    /// @returns the transfers that ended, in the order of the frames, valid until the
    /// next call.
    const std::vector<Ended> &join(const std::vector<Frame> &frames, Time now);

    /// @brief drops the open transfers, as when the port fails.
    void clear();

    /// @returns the number of open transfers.
    [[nodiscard]] std::size_t size() const { return this->transfers.size(); }
};
}
