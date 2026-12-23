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
#include <cstddef>
#include <cstdint>
#include <optional>
#include <span>
#include <utility>
#include <vector>

#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/bus/device.h"
#include "driver/bus/sender.h"

namespace driver::can {
/// @brief CLASSIC_SIZE is the size of a classic frame in the SocketCAN layout, as the
/// Linux CAN_MTU.
constexpr std::size_t CLASSIC_SIZE = 16;
/// @brief FD_SIZE is the size of a CAN FD frame in the SocketCAN layout, as the Linux
/// CANFD_MTU.
constexpr std::size_t FD_SIZE = 72;
/// @brief LENGTH_OFFSET is the offset of the payload length in a frame.
constexpr std::size_t LENGTH_OFFSET = 4;
/// @brief FLAGS_OFFSET is the offset of the CAN FD flags in a frame.
constexpr std::size_t FLAGS_OFFSET = 5;
/// @brief DATA_OFFSET is the offset of the payload in a frame.
constexpr std::size_t DATA_OFFSET = 8;
/// @brief MAX_CLASSIC_LENGTH is the largest payload of a classic frame.
constexpr std::size_t MAX_CLASSIC_LENGTH = 8;
/// @brief MAX_FD_LENGTH is the largest payload of a CAN FD frame.
constexpr std::size_t MAX_FD_LENGTH = 64;
/// @brief FD_LENGTHS are the payload lengths above MAX_CLASSIC_LENGTH that a CAN FD
/// frame can hold. The first has the length code 9 on the bus, and each next one more.
constexpr std::array<std::size_t, 7> FD_LENGTHS = {12, 16, 20, 24, 32, 48, 64};

/// @brief EXTENDED_FLAG marks a 29-bit identifier in the first word of a frame.
constexpr std::uint32_t EXTENDED_FLAG = 0x80000000U;
/// @brief REMOTE_FLAG marks a remote frame in the first word of a frame.
constexpr std::uint32_t REMOTE_FLAG = 0x40000000U;
/// @brief ERROR_FLAG marks an error frame in the first word of a frame.
constexpr std::uint32_t ERROR_FLAG = 0x20000000U;
/// @brief STANDARD_MASK holds the bits of an 11-bit identifier.
constexpr std::uint32_t STANDARD_MASK = 0x7FFU;
/// @brief EXTENDED_MASK holds the bits of a 29-bit identifier.
constexpr std::uint32_t EXTENDED_MASK = 0x1FFFFFFFU;
/// @brief PRIORITY_MASK holds the bits of a J1939 or NMEA 2000 identifier that give
/// the priority of its frame.
constexpr std::uint32_t PRIORITY_MASK = 0x1C000000U;
/// @brief BITRATE_SWITCH_FLAG marks a CAN FD frame that sends its payload at the data
/// bitrate.
constexpr std::uint8_t BITRATE_SWITCH_FLAG = 0x01;
/// @brief FD_FLAG marks a CAN FD frame.
constexpr std::uint8_t FD_FLAG = 0x04;

/// @brief Frame is a data or remote frame on a CAN bus.
struct Frame {
    /// @brief id is the arbitration identifier, with no flags.
    std::uint32_t id = 0;
    /// @brief extended is true when id is a 29-bit identifier.
    bool extended = false;
    /// @brief fd is true for a CAN FD frame.
    bool fd = false;
    /// @brief bitrate_switched is true for a CAN FD frame that sends its payload at the
    /// data bitrate.
    bool bitrate_switched = false;
    /// @brief remote is true for a remote frame, which has no payload.
    bool remote = false;
    /// @brief length is the number of bytes of data that the payload holds.
    std::uint8_t length = 0;
    /// @brief data holds the payload in its first length bytes.
    std::array<std::uint8_t, MAX_FD_LENGTH> data{};
    /// @brief time is the host time at which the frame arrived. It is zero for a frame
    /// to send.
    x::telem::Timestamp time;
    /// @brief adapter_time is the time at which the adapter received the frame, or sent
    /// a frame of this host, on its own clock. It is nothing when the adapter gives
    /// none.
    std::optional<x::telem::Timestamp> adapter_time;

    /// @returns the payload, valid while the frame is.
    [[nodiscard]] std::span<const std::uint8_t> payload() const {
        return {this->data.data(), this->length};
    }

    bool operator==(const Frame &) const = default;
};

/// @brief parses a frame from bytes in the SocketCAN layout: the identifier and its
/// flags as a host-order word, the payload length at LENGTH_OFFSET, the CAN FD flags at
/// FLAGS_OFFSET, and the payload at DATA_OFFSET. A frame of FD_SIZE bytes is a CAN FD
/// frame. The frame has no time.
/// @returns VALIDATION when bytes is not CLASSIC_SIZE or FD_SIZE long, or its payload
/// length does not fit the frame.
std::pair<Frame, x::errors::Error> parse(std::span<const std::uint8_t> bytes);

/// @brief writes f into out in the SocketCAN layout that parse reads, with zeros after
/// the payload.
/// @returns the size of the frame: FD_SIZE for a CAN FD frame, and CLASSIC_SIZE
/// otherwise.
std::size_t encode(const Frame &f, std::span<std::uint8_t, FD_SIZE> out);

/// @returns the CAN identifier of msg, or nullptr when msg has none.
const synnax::icd::CANIdentifier *identifier(const synnax::icd::Message &msg);

/// @brief checks that the CAN device dev can carry the frames of message msg of ic.
/// @returns CONFIGURATION_ERROR when msg is a CAN FD frame and dev has no CAN FD.
x::errors::Error check_fd(
    const bus::Device<synnax::can::bus::Bus> &dev,
    const synnax::icd::ICD &ic,
    const synnax::icd::Message &msg
);

/// @brief returns the frame that carries each payload of message msg of ic: the CAN
/// identifier and the frame kind of msg, with no data.
/// @returns CONFIGURATION_ERROR when msg has no CAN identifier, or when it can take
/// more than one frame.
std::pair<Frame, x::errors::Error>
carrier(const synnax::icd::ICD &ic, const synnax::icd::Message &msg);

/// @brief puts payload in f, in place of its data. A CAN FD payload pads with zeros to
/// the next length that a CAN FD frame can hold.
/// @returns VALIDATION when payload does not fit in f, which leaves f as it was.
x::errors::Error fill(Frame &f, std::span<const std::uint8_t> payload);

/// @brief header is the bus::Header of a CAN bus: it puts each payload of message msg
/// of ic in a frame with the CAN identifier of msg, in the layout that parse reads. A
/// CAN FD payload pads with zeros to the next length that a CAN FD frame can hold.
/// @returns CONFIGURATION_ERROR when msg has no CAN identifier, or when it can take
/// more than one frame. The Encode returns VALIDATION when a payload does not fit one
/// frame.
std::pair<bus::Encode, x::errors::Error>
header(const synnax::icd::ICD &ic, const synnax::icd::Message &msg);

/// @brief Filter selects the frames whose first word in the SocketCAN layout, masked
/// with mask, equals id masked with mask, as the Linux can_filter does.
struct Filter {
    /// @brief id is the identifier and the flags to match.
    std::uint32_t id = 0;
    /// @brief mask is the bits of id to compare.
    std::uint32_t mask = 0;

    /// @returns true when the filter selects f.
    [[nodiscard]] bool matches(const Frame &f) const;

    /// @returns true when the filter selects a data frame with the extended identifier
    /// extended_id.
    [[nodiscard]] bool matches(std::uint32_t extended_id) const;

    bool operator==(const Filter &) const = default;
};

/// @returns true when one of filters selects f.
bool selects(const std::vector<Filter> &filters, const Frame &f);

/// @brief returns the filter of the data frames that match can. The filter of a J1939
/// message ignores the priority, since the J1939-21 transport protocol does not carry
/// it.
Filter filter(const synnax::icd::CANIdentifier &can);

/// @brief Transport is how a message crosses the bus.
enum class Transport : std::uint8_t {
    /// @brief FRAME is one frame.
    FRAME,
    /// @brief J1939 is one frame, or several that the J1939-21 transport protocol
    /// joins.
    J1939,
    /// @brief FAST_PACKET is an NMEA 2000 fast packet of one or more frames.
    FAST_PACKET,
};

/// @brief Selector selects the messages whose identifier filter selects, and that cross
/// the bus by transport.
struct Selector {
    Filter filter;
    Transport transport = Transport::FRAME;

    bool operator==(const Selector &) const = default;
};

/// @brief returns the selector of the messages that match can.
Selector selector(const synnax::icd::CANIdentifier &can);

/// @brief returns the selector of message msg of ic.
/// @returns CONFIGURATION_ERROR when msg has no CAN identifier, with the text that
/// header gives.
std::pair<Selector, x::errors::Error>
selector(const synnax::icd::ICD &ic, const synnax::icd::Message &msg);
}
